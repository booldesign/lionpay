package paypay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNewClient_EnvSelectsHost(t *testing.T) {
	if got := NewClient("k", "s", "m", Sandbox).BaseURL(); got != HostSandbox {
		t.Fatalf("sandbox base url = %s", got)
	}
	if got := NewClient("k", "s", "m", Production).BaseURL(); got != HostProduction {
		t.Fatalf("production base url = %s", got)
	}
	if got := NewClient("k", "s", "m", Sandbox, WithBaseURL("http://127.0.0.1:1")).BaseURL(); got != "http://127.0.0.1:1" {
		t.Fatalf("WithBaseURL not applied: %s", got)
	}
}

// 解析 Authorization 头：hmac OPA-Auth:{apiKey}:{sig}:{nonce}:{epoch}:{hash}
func parseAuth(t *testing.T, h string) (apiKey, nonce string, epoch int64) {
	t.Helper()
	const prefix = "hmac OPA-Auth:"
	if !strings.HasPrefix(h, prefix) {
		t.Fatalf("bad Authorization prefix: %q", h)
	}
	parts := strings.Split(strings.TrimPrefix(h, prefix), ":")
	if len(parts) != 5 {
		t.Fatalf("bad Authorization parts: %q", h)
	}
	e, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		t.Fatalf("bad epoch: %v", err)
	}
	return parts[0], parts[2], e
}

func TestDo_PostSendsSignedRequestWithMerchantHeader(t *testing.T) {
	var gotMethod, gotPath, gotCT, gotMerchant, gotAuth string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		gotCT = r.Header.Get("Content-Type")
		gotMerchant = r.Header.Get("X-ASSUME-MERCHANT")
		gotAuth = r.Header.Get("Authorization")
		b := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(b)
		gotBody = b
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"resultInfo":{"code":"SUCCESS","message":"Success","codeId":"08100001"},"data":{"codeId":"abc"}}`))
	}))
	defer srv.Close()

	c := NewClient("key1", "secret1", "merchant1", Sandbox, WithBaseURL(srv.URL))
	var out struct {
		CodeID string `json:"codeId"`
	}
	err := c.do(context.Background(), http.MethodPost, "/v2/codes", nil, map[string]string{"a": "b"}, &out, 5*time.Second)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	if out.CodeID != "abc" {
		t.Fatalf("data not decoded: %+v", out)
	}
	if gotMethod != http.MethodPost || gotPath != "/v2/codes" {
		t.Fatalf("method/path = %s %s", gotMethod, gotPath)
	}
	if gotMerchant != "merchant1" {
		t.Fatalf("X-ASSUME-MERCHANT = %q", gotMerchant)
	}
	if gotCT != contentTypeJSON {
		t.Fatalf("Content-Type = %q, want %q", gotCT, contentTypeJSON)
	}
	apiKey, nonce, epoch := parseAuth(t, gotAuth)
	if apiKey != "key1" {
		t.Fatalf("apiKey in header = %s", apiKey)
	}
	if d := time.Since(time.Unix(epoch, 0)); d < 0 || d > time.Minute {
		t.Fatalf("epoch not current: %d", epoch)
	}
	// 用服务端收到的字节重新计算签名，必须与客户端发出的一致
	want := Sign("key1", "secret1", "/v2/codes", http.MethodPost, gotCT, gotBody, nonce, epoch)
	if gotAuth != want {
		t.Fatalf("signature mismatch\n got %s\nwant %s", gotAuth, want)
	}
}

func TestDo_GetSignsPathOnlyAndSendsQuery(t *testing.T) {
	var gotAuth, gotCT, gotRawQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCT = r.Header.Get("Content-Type")
		gotRawQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(`{"resultInfo":{"code":"SUCCESS"},"data":{}}`))
	}))
	defer srv.Close()

	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	q := map[string][]string{"paymentId": {"p-1"}}
	if err := c.do(context.Background(), http.MethodGet, "/v2/refunds/r-1", q, nil, nil, 5*time.Second); err != nil {
		t.Fatalf("do: %v", err)
	}
	if gotCT != "" {
		t.Fatalf("GET must not send Content-Type, got %q", gotCT)
	}
	if gotRawQuery != "paymentId=p-1" {
		t.Fatalf("query = %q", gotRawQuery)
	}
	_, nonce, epoch := parseAuth(t, gotAuth)
	want := Sign("k", "s", "/v2/refunds/r-1", http.MethodGet, "", nil, nonce, epoch)
	if gotAuth != want {
		t.Fatalf("GET signature must cover path only (no query)\n got %s\nwant %s", gotAuth, want)
	}
}

func TestDo_MapsErrorResponseToAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-REQUEST-ID", "req-123")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"resultInfo":{"code":"INVALID_REQUEST_PARAMS","message":"Amount should be greater than 0","codeId":"08100006"}}`))
	}))
	defer srv.Close()

	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	err := c.do(context.Background(), http.MethodPost, "/v2/codes", nil, map[string]int{"x": 1}, nil, 5*time.Second)
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("want *APIError, got %T %v", err, err)
	}
	if ae.HTTPStatus != 400 || ae.Code != "INVALID_REQUEST_PARAMS" || ae.CodeID != "08100006" || ae.RequestID != "req-123" {
		t.Fatalf("APIError fields: %+v", ae)
	}
	if IsRetryable(err) {
		t.Fatalf("400 must not be retryable")
	}
}

func TestDo_RateLimitAndServerErrorsAreRetryable(t *testing.T) {
	for _, status := range []int{429, 500, 503} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"resultInfo":{"code":"RATE_LIMIT","message":"Too many requests"}}`))
		}))
		c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
		err := c.do(context.Background(), http.MethodGet, "/v2/codes/payments/x", nil, nil, nil, 5*time.Second)
		srv.Close()
		if !IsRetryable(err) {
			t.Fatalf("status %d must be retryable, err=%v", status, err)
		}
	}
}

func TestDo_NonJSONBodyBecomesAPIErrorWithStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>bad gateway</html>"))
	}))
	defer srv.Close()
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	err := c.do(context.Background(), http.MethodGet, "/v2/codes/payments/x", nil, nil, nil, 5*time.Second)
	var ae *APIError
	if !errors.As(err, &ae) || ae.HTTPStatus != 502 {
		t.Fatalf("want APIError 502, got %T %v", err, err)
	}
}

func TestDo_ConnectionFailureIsTransportError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // 端口已关闭
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(url))
	err := c.do(context.Background(), http.MethodGet, "/v2/codes/payments/x", nil, nil, nil, 2*time.Second)
	var te *TransportError
	if !errors.As(err, &te) {
		t.Fatalf("want *TransportError, got %T %v", err, err)
	}
	if !IsRetryable(err) {
		t.Fatalf("transport error must be retryable")
	}
}

func TestDo_TimeoutIsTransportError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	defer srv.Close()
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	err := c.do(context.Background(), http.MethodGet, "/v2/codes/payments/x", nil, nil, nil, 50*time.Millisecond)
	var te *TransportError
	if !errors.As(err, &te) {
		t.Fatalf("want *TransportError on timeout, got %T %v", err, err)
	}
}

func TestWithHTTPClient_IsUsed(t *testing.T) {
	called := false
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		called = true
		rec := httptest.NewRecorder()
		_ = json.NewEncoder(rec).Encode(map[string]any{"resultInfo": map[string]string{"code": "SUCCESS"}, "data": map[string]any{}})
		return rec.Result(), nil
	})}
	c := NewClient("k", "s", "m", Sandbox, WithHTTPClient(hc))
	if err := c.do(context.Background(), http.MethodGet, "/x", nil, nil, nil, time.Second); err != nil {
		t.Fatalf("do: %v", err)
	}
	if !called {
		t.Fatalf("custom http.Client not used")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// gopay 式调试开关：打开后每次请求把请求与响应交给日志函数；默认关闭不输出。
func TestWithDebugLogger_ReceivesRequestAndResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"resultInfo":{"code":"INVALID_REQUEST_PARAMS","message":"bad"}}`))
	}))
	defer srv.Close()

	var lines []string
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL), WithDebugLogger(func(s string) { lines = append(lines, s) }))
	_ = c.do(context.Background(), http.MethodPost, "/v2/codes", nil, map[string]string{"merchantPaymentId": "mp-1"}, nil, 5*time.Second)

	joined := strings.Join(lines, "\n")
	for _, want := range []string{"POST", "/v2/codes", `"merchantPaymentId":"mp-1"`, "400", "INVALID_REQUEST_PARAMS"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("debug log missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "hmac OPA-Auth") {
		t.Fatalf("debug log must not print the Authorization header:\n%s", joined)
	}
}

func TestDebugLogger_DefaultOff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"resultInfo":{"code":"SUCCESS"},"data":{}}`))
	}))
	defer srv.Close()
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	if err := c.do(context.Background(), http.MethodGet, "/x", nil, nil, nil, time.Second); err != nil {
		t.Fatalf("do: %v", err)
	}
	if c.debug != nil {
		t.Fatalf("debug logger must be nil by default")
	}
}

func TestNewClient_PanicsOnInvalidEnv(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("zero-value Env must panic, not silently pick production")
		}
	}()
	_ = NewClient("k", "s", "m", Env(0))
}

func TestWithHTTPClient_NilIsIgnored(t *testing.T) {
	c := NewClient("k", "s", "m", Sandbox, WithHTTPClient(nil))
	if c.httpClient == nil {
		t.Fatalf("nil http.Client must be ignored")
	}
}

func TestDo_SendsMerchantHeaderWithExactCase(t *testing.T) {
	var raw string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k := range r.Header {
			if strings.EqualFold(k, "X-ASSUME-MERCHANT") {
				raw = k
			}
		}
		_, _ = w.Write([]byte(`{"resultInfo":{"code":"SUCCESS"},"data":{}}`))
	}))
	defer srv.Close()
	// Go 的服务端会把收到的头规范化，所以这里只能验证客户端侧 map 里的键是原样大写。
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	req, _ := c.newRequest(context.Background(), http.MethodGet, "/x", nil, nil)
	if _, ok := req.Header["X-ASSUME-MERCHANT"]; !ok {
		t.Fatalf("header key must be exactly X-ASSUME-MERCHANT, got %v", req.Header)
	}
	_ = raw
}
