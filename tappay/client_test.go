package tappay

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 测试里用的假凭证，不是任何真实商户的值。
const (
	testPartnerKey = "partner_key_for_test"
	testMerchantID = "merchant_for_test"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// recorded 是服务端收到的一次请求。
type recorded struct {
	Method, Path, APIKey, ContentType string
	Body                              []byte
}

// newRecordingServer 返回固定状态码和响应体的服务端，并记录最后一次请求。
func newRecordingServer(t *testing.T, status int, body string) (*httptest.Server, *recorded) {
	t.Helper()
	rec := &recorded{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.Method, rec.Path = r.Method, r.URL.Path
		rec.APIKey = r.Header.Get("x-api-key")
		rec.ContentType = r.Header.Get("Content-Type")
		rec.Body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// callAny 用一个最简单的接口（操作历史）触发一次请求，用于错误分类测试。
func callAny(c *Client, ctx context.Context) error {
	_, err := c.TradeHistory(ctx, TradeHistoryRequest{RecTradeID: "D000000000000001"})
	return err
}

func assertNotConnected(t *testing.T, err error) {
	t.Helper()
	var ne *NotConnectedError
	if !errors.As(err, &ne) || !errors.Is(err, ErrNotConnected) {
		t.Fatalf("want *NotConnectedError, got %T %v", err, err)
	}
	if errors.Is(err, ErrOutcomeUnknown) || errors.Is(err, ErrServerError) {
		t.Fatalf("NotConnectedError must not match other sentinels: %v", err)
	}
}

func assertOutcomeUnknown(t *testing.T, err error) {
	t.Helper()
	var oe *OutcomeUnknownError
	if !errors.As(err, &oe) || !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("want *OutcomeUnknownError, got %T %v", err, err)
	}
	if errors.Is(err, ErrNotConnected) || errors.Is(err, ErrServerError) {
		t.Fatalf("OutcomeUnknownError must not match other sentinels: %v", err)
	}
}

func TestNewClient_EnvSelectsHost(t *testing.T) {
	if got := NewClient("k", "m", Sandbox).BaseURL(); got != HostSandbox {
		t.Fatalf("sandbox = %s", got)
	}
	if got := NewClient("k", "m", Production).BaseURL(); got != HostProduction {
		t.Fatalf("production = %s", got)
	}
	if got := NewClient("k", "m", Sandbox, WithBaseURL("http://127.0.0.1:1")).BaseURL(); got != "http://127.0.0.1:1" {
		t.Fatalf("WithBaseURL not applied: %s", got)
	}
	if HostSandbox != "https://sandbox.tappaysdk.com" || HostProduction != "https://prod.tappaysdk.com" {
		t.Fatalf("hosts changed: %s %s", HostSandbox, HostProduction)
	}
}

func TestNewClient_InvalidEnvPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatalf("want panic for zero Env")
		}
	}()
	NewClient("k", "m", 0)
}

func TestPost_SendsHeadersAndPartnerKeyInBody(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0,"msg":"Success","trade_history":[]}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	if err := callAny(c, context.Background()); err != nil {
		t.Fatalf("call: %v", err)
	}
	if rec.Method != http.MethodPost || rec.Path != PathTradeHistory {
		t.Fatalf("method/path = %s %s", rec.Method, rec.Path)
	}
	if rec.APIKey != testPartnerKey {
		t.Fatalf("x-api-key = %q", rec.APIKey)
	}
	if rec.ContentType != "application/json" {
		t.Fatalf("Content-Type = %q", rec.ContentType)
	}
	if !strings.Contains(string(rec.Body), `"partner_key":"`+testPartnerKey+`"`) {
		t.Fatalf("partner_key missing in body: %s", rec.Body)
	}
}

// ---- 没连上：请求确定没发出 ----

func TestError_ConnectionRefusedIsNotConnected(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // 端口已关闭
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL("http://"+addr))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	assertNotConnected(t, callAny(c, ctx))
}

func TestError_DNSFailureIsNotConnected(t *testing.T) {
	// 解析器本身连不上：真实的 *net.DNSError，不依赖外部网络。
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		return nil, errors.New("resolver unreachable")
	}}
	tr := &http.Transport{DialContext: (&net.Dialer{Resolver: resolver}).DialContext}
	c := NewClient(testPartnerKey, testMerchantID, Sandbox,
		WithBaseURL("http://tappay-test.invalid"), WithHTTPClient(&http.Client{Transport: tr}))
	err := callAny(c, context.Background())
	assertNotConnected(t, err)
	var dnsErr *net.DNSError
	if !errors.As(err, &dnsErr) {
		t.Fatalf("want underlying *net.DNSError, got %v", err)
	}
}

func TestError_TLSHandshakeFailureIsNotConnected(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // 握手失败时服务端会打日志，测试里静音
	srv.StartTLS()
	defer srv.Close()
	// 默认 http.Client 不信任测试服务器的自签证书 → 握手失败。
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	assertNotConnected(t, callAny(c, context.Background()))
	if hits.Load() != 0 {
		t.Fatalf("handler must not be reached")
	}
}

func TestError_ProxyConnectRefusedIsNotConnected(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxyAddr := ln.Addr().String()
	_ = ln.Close()
	proxyURL, _ := url.Parse("http://" + proxyAddr)
	tr := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	c := NewClient(testPartnerKey, testMerchantID, Sandbox,
		WithBaseURL("https://tappay-test.invalid"), WithHTTPClient(&http.Client{Transport: tr}))
	assertNotConnected(t, callAny(c, context.Background()))
}

func TestError_ProxyConnectRejectedIsNotConnected(t *testing.T) {
	// 代理收到 CONNECT 后拒绝：请求没有到达目标。
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			connects.Add(1)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	tr := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	c := NewClient(testPartnerKey, testMerchantID, Sandbox,
		WithBaseURL("https://tappay-test.invalid"), WithHTTPClient(&http.Client{Transport: tr}))
	assertNotConnected(t, callAny(c, context.Background()))
	if connects.Load() != 1 {
		t.Fatalf("proxy CONNECT count = %d", connects.Load())
	}
}

func TestError_ConnectTimeoutIsNotConnected(t *testing.T) {
	// 建连阶段一直卡住直到超时（模拟对端不回 SYN）。
	tr := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	c := NewClient(testPartnerKey, testMerchantID, Sandbox,
		WithBaseURL("http://tappay-test.invalid"), WithHTTPClient(&http.Client{Transport: tr}))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := callAny(c, ctx)
	assertNotConnected(t, err)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want DeadlineExceeded in chain, got %v", err)
	}
}

func TestError_ContextDoneBeforeCallIsNotConnected(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	assertNotConnected(t, callAny(c, ctx))
	if hits.Load() != 0 {
		t.Fatalf("request must not be sent")
	}
}

// ---- 结果不明：请求可能已发出 ----

func TestError_ReadTimeoutIsOutcomeUnknown(t *testing.T) {
	var hits atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-release
	}))
	defer srv.Close()
	defer close(release)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := callAny(c, ctx)
	assertOutcomeUnknown(t, err)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want DeadlineExceeded in chain, got %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("server should have received the request, hits=%d", hits.Load())
	}
}

func TestError_DefaultTimeoutAppliesWithoutDeadline(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL), WithTimeout(80*time.Millisecond))
	start := time.Now()
	err := callAny(c, context.Background())
	assertOutcomeUnknown(t, err)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("default timeout not applied, took %s", d)
	}
}

func TestError_ServerClosesMidResponseIsOutcomeUnknown(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.ReadAll(r.Body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_ = conn.Close() // 读完请求后不回任何字节直接断开
	}))
	defer srv.Close()
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	assertOutcomeUnknown(t, callAny(c, context.Background()))
	if hits.Load() != 1 {
		t.Fatalf("hits = %d", hits.Load())
	}
}

func TestError_ServerClosesDuringBodyIsOutcomeUnknown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		// 声明 100 字节，只写一半就断开：状态行已收到，响应体读到一半失败。
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"status\":0,")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	defer srv.Close()
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	assertOutcomeUnknown(t, callAny(c, context.Background()))
}

func TestError_NonJSON2xxIsOutcomeUnknown(t *testing.T) {
	srv, _ := newRecordingServer(t, 200, `<html>maintenance</html>`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	assertOutcomeUnknown(t, callAny(c, context.Background()))
}

func TestError_TooLargeResponseIsOutcomeUnknown(t *testing.T) {
	big := strings.Repeat("x", maxResponseBytes+10)
	srv, _ := newRecordingServer(t, 200, `{"status":0,"msg":"`+big+`"}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	err := callAny(c, context.Background())
	assertOutcomeUnknown(t, err)
	if !errors.Is(err, errResponseTooLarge) {
		t.Fatalf("want errResponseTooLarge, got %v", err)
	}
}

// ---- HTTP 非 2xx ----

func TestError_5xxIsServerError(t *testing.T) {
	for _, status := range []int{500, 502, 503, 504} {
		srv, _ := newRecordingServer(t, status, `<html>bad gateway</html>`)
		c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
		err := callAny(c, context.Background())
		var he *HTTPError
		if !errors.As(err, &he) || he.StatusCode != status || he.Path != PathTradeHistory {
			t.Fatalf("status %d: want *HTTPError, got %T %v", status, err, err)
		}
		if !errors.Is(err, ErrServerError) {
			t.Fatalf("status %d: must match ErrServerError", status)
		}
		if errors.Is(err, ErrNotConnected) || errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("status %d: must not match other sentinels", status)
		}
		if !strings.Contains(he.Body, "bad gateway") {
			t.Fatalf("body not kept: %q", he.Body)
		}
	}
}

func TestError_4xxIsHTTPErrorButNotServerError(t *testing.T) {
	srv, _ := newRecordingServer(t, 403, `forbidden`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	err := callAny(c, context.Background())
	var he *HTTPError
	if !errors.As(err, &he) || he.StatusCode != 403 {
		t.Fatalf("want *HTTPError 403, got %T %v", err, err)
	}
	if errors.Is(err, ErrServerError) || errors.Is(err, ErrNotConnected) || errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("4xx must not match any sentinel: %v", err)
	}
}

func TestError_RedirectIsNotFollowed(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { targetHits.Add(1) }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer srv.Close()
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	var he *HTTPError
	if err := callAny(c, context.Background()); !errors.As(err, &he) || he.StatusCode != 302 {
		t.Fatalf("want *HTTPError 302, got %v", err)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect must not be followed")
	}
}

func TestError_LongErrorBodyTruncatedOnRuneBoundary(t *testing.T) {
	body := strings.Repeat("错", 400) // 每个字 3 字节，共 1200 字节
	srv, _ := newRecordingServer(t, 500, body)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	var he *HTTPError
	if err := callAny(c, context.Background()); !errors.As(err, &he) {
		t.Fatalf("want *HTTPError, got %v", err)
	}
	if len(he.Body) > maxErrorBodyBytes || len(he.Body)%3 != 0 || strings.ContainsRune(he.Body, '\uFFFD') {
		t.Fatalf("bad truncation: len=%d", len(he.Body))
	}
}

// ---- 注入的 RoundTripper 不触发 httptrace 时，只认错误类型 ----

func TestError_CustomRoundTripperFallsBackToErrorType(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		notSent bool
	}{
		{"dns", &net.DNSError{Err: "no such host", Name: "x"}, true},
		// trace 没回调时无法排除「自带重试、前一次已写出」，dial / proxyconnect / TLS 记录头错误都判结果不明。
		{"dial", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, false},
		{"proxyconnect", &net.OpError{Op: "proxyconnect", Net: "tcp", Err: errors.New("refused")}, false},
		{"tls-record-header", tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}, false},
		{"read", &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}, false},
		{"eof", io.ErrUnexpectedEOF, false},
		{"deadline", context.DeadlineExceeded, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hc := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, tc.err })}
			c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithHTTPClient(hc))
			err := callAny(c, context.Background())
			if tc.notSent {
				assertNotConnected(t, err)
			} else {
				assertOutcomeUnknown(t, err)
			}
		})
	}
}

func TestWithHTTPClient_IsUsed(t *testing.T) {
	var called atomic.Bool
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		called.Store(true)
		rec := httptest.NewRecorder()
		_, _ = rec.WriteString(`{"status":0,"trade_history":[]}`)
		return rec.Result(), nil
	})}
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithHTTPClient(hc))
	if err := callAny(c, context.Background()); err != nil {
		t.Fatalf("call: %v", err)
	}
	if !called.Load() {
		t.Fatalf("custom http.Client not used")
	}
}

func TestWithDebugLogger_RedactsSecrets(t *testing.T) {
	srv, _ := newRecordingServer(t, 200, `{"status":0,"msg":"ok","rec_trade_id":"D1",
	  "trade_records":[{"rec_trade_id":"D1","cardholder":{"name":"持卡人甲","email":"someone@example.com"}}]}`)
	var lines []string
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL),
		WithDebugLogger(func(s string) { lines = append(lines, s) }))
	_, err := c.PayByPrime(context.Background(), PayByPrimeRequest{
		Prime: "prime_secret_value", Amount: 100, OrderNumber: "P0001",
		Cardholder:        Cardholder{PhoneNumber: "+886900000000", Name: "持卡人甲", Email: "someone@example.com"},
		ThreeDomainSecure: true,
		ResultURL: &ResultURL{FrontendRedirectURL: "https://example.com/return",
			BackendNotifyURL: "https://example.com/notify?t=checksum_value"},
	})
	if err != nil {
		t.Fatalf("PayByPrime: %v", err)
	}
	joined := strings.Join(lines, "\n")
	for _, secret := range []string{testPartnerKey, "prime_secret_value", "持卡人甲", "someone@example.com", "+886900000000", "checksum_value", "example.com/return"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("debug log leaks %q:\n%s", secret, joined)
		}
	}
	for _, want := range []string{PathPayByPrime, "P0001", "200", `"rec_trade_id":"D1"`} {
		if !strings.Contains(joined, want) {
			t.Fatalf("debug log missing %q:\n%s", want, joined)
		}
	}
}

func TestTruncateUTF8(t *testing.T) {
	if got := truncateUTF8("abc", 10); got != "abc" {
		t.Fatalf("short = %q", got)
	}
	if got := truncateUTF8("ab错", 4); got != "ab" {
		t.Fatalf("must not cut inside rune: %q", got)
	}
	if got := truncateUTF8("a\xffb", 10); got != "a\uFFFDb" {
		t.Fatalf("invalid utf8 not replaced: %q", got)
	}
}
