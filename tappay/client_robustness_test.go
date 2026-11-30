package tappay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 2xx 但没有 status 字段（或类型不对）不能当成 status 0 成功，四个接口都一样。
func TestError_2xxMissingStatusIsOutcomeUnknown(t *testing.T) {
	calls := map[string]func(*Client) error{
		"PayByPrime": func(c *Client) error {
			_, err := c.PayByPrime(context.Background(), PayByPrimeRequest{Prime: "p", Amount: 1})
			return err
		},
		"Refund": func(c *Client) error {
			_, err := c.Refund(context.Background(), RefundRequest{RecTradeID: "D1"})
			return err
		},
		"QueryRecords": func(c *Client) error {
			_, err := c.QueryRecords(context.Background(), QueryRecordsRequest{Filters: RecordFilters{Time: TimeRange{1, 2}}})
			return err
		},
		"QueryAllRecords": func(c *Client) error {
			_, err := c.QueryAllRecords(context.Background(), QueryRecordsRequest{Filters: RecordFilters{Time: TimeRange{1, 2}}}, 5)
			return err
		},
		"TradeHistory": func(c *Client) error {
			_, err := c.TradeHistory(context.Background(), TradeHistoryRequest{RecTradeID: "D1"})
			return err
		},
	}
	for _, body := range []string{`{}`, `null`, `{"message":"maintenance"}`, `{"status":"0"}`, `{"status":null}`} {
		for name, call := range calls {
			t.Run(name+"/"+body, func(t *testing.T) {
				srv, _ := newRecordingServer(t, 200, body)
				c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
				assertOutcomeUnknown(t, call(c))
			})
		}
	}
}

// 请求不带 GetBody：标准库无法在请求体写出后自动重发 POST。
func TestPost_RequestHasNoGetBody(t *testing.T) {
	var sawBody, sawGetBody atomic.Bool
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		sawBody.Store(r.Body != nil)
		sawGetBody.Store(r.GetBody != nil)
		rec := httptest.NewRecorder()
		_, _ = rec.WriteString(`{"status":0}`)
		return rec.Result(), nil
	})}
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithHTTPClient(hc))
	if err := callAny(c, context.Background()); err != nil {
		t.Fatalf("call: %v", err)
	}
	if !sawBody.Load() || sawGetBody.Load() {
		t.Fatalf("body=%v getBody=%v, want body set and GetBody nil", sawBody.Load(), sawGetBody.Load())
	}
}

// HTTP/1 复用 keep-alive 连接，写出请求后服务端断开：结果不明，且不自动重发。
func TestError_ReusedConnClosedAfterWriteIsOutcomeUnknown(t *testing.T) {
	var hits, newConns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		_, _ = io.ReadAll(r.Body)
		if n == 1 {
			_, _ = w.Write([]byte(`{"status":0}`))
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL),
		WithHTTPClient(&http.Client{Transport: &http.Transport{}}))
	if err := callAny(c, context.Background()); err != nil {
		t.Fatalf("first call: %v", err)
	}
	assertOutcomeUnknown(t, callAny(c, context.Background()))
	if hits.Load() != 2 || newConns.Load() != 1 {
		t.Fatalf("hits=%d newConns=%d, want 2 requests on 1 reused conn", hits.Load(), newConns.Load())
	}
}

// 空闲连接被服务端关掉、再拨号被拒：请求没发出。
func TestError_IdleConnClosedThenDialRefusedIsNotConnected(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"status":0}`))
	}))
	defer srv.Close()
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL),
		WithHTTPClient(&http.Client{Transport: &http.Transport{}}))
	if err := callAny(c, context.Background()); err != nil {
		t.Fatalf("first call: %v", err)
	}
	_ = srv.Listener.Close()     // 之后拨号被拒
	srv.CloseClientConnections() // 关掉空闲连接
	time.Sleep(200 * time.Millisecond)
	assertNotConnected(t, callAny(c, context.Background()))
	if hits.Load() != 1 {
		t.Fatalf("hits = %d", hits.Load())
	}
}

func newH2Server(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.EnableHTTP2 = true
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

// HTTP/2：服务端读完请求体后中止流（首次连接和复用连接）都是结果不明，且不重发。
func TestError_HTTP2StreamAbortIsOutcomeUnknown(t *testing.T) {
	var hits, h2 atomic.Int32
	srv := newH2Server(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.ProtoMajor == 2 {
			h2.Add(1)
		}
		_, _ = io.ReadAll(r.Body)
		panic(http.ErrAbortHandler)
	})
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	assertOutcomeUnknown(t, callAny(c, context.Background()))
	assertOutcomeUnknown(t, callAny(c, context.Background()))
	if hits.Load() != 2 || h2.Load() != 2 {
		t.Fatalf("hits=%d h2=%d, want 2 HTTP/2 requests", hits.Load(), h2.Load())
	}
}

func TestError_HTTP2ReadTimeoutIsOutcomeUnknown(t *testing.T) {
	release := make(chan struct{})
	var h2 atomic.Int32
	srv := newH2Server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor == 2 {
			h2.Add(1)
		}
		<-release
	})
	defer close(release)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := callAny(c, ctx)
	assertOutcomeUnknown(t, err)
	if !errors.Is(err, context.DeadlineExceeded) || h2.Load() != 1 {
		t.Fatalf("err=%v h2=%d", err, h2.Load())
	}
}

func TestError_HTTP2SuccessAndServerError(t *testing.T) {
	var n atomic.Int32
	srv := newH2Server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		if n.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"status":0}`))
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	})
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	if err := callAny(c, context.Background()); err != nil {
		t.Fatalf("h2 success: %v", err)
	}
	if err := callAny(c, context.Background()); !errors.Is(err, ErrServerError) {
		t.Fatalf("want ErrServerError over h2, got %v", err)
	}
}

// HTTPError.Body 不带出 partner_key、prime 等。
func TestError_HTTPErrorBodyRedacted(t *testing.T) {
	cases := []string{
		`{"echo":{"partner_key":"` + testPartnerKey + `","prime":"prime_secret_value"},"msg":"bad key ` + testPartnerKey + `"}`,
		`<html>bad request x-api-key=` + testPartnerKey + `</html>`,
	}
	for _, body := range cases {
		srv, _ := newRecordingServer(t, 500, body)
		c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
		err := callAny(c, context.Background())
		var he *HTTPError
		if !errors.As(err, &he) {
			t.Fatalf("want *HTTPError, got %v", err)
		}
		for _, secret := range []string{testPartnerKey, "prime_secret_value"} {
			if strings.Contains(he.Body, secret) || strings.Contains(err.Error(), secret) {
				t.Fatalf("HTTPError leaks %q: %s", secret, he.Body)
			}
		}
		if !strings.Contains(he.Body, "***") {
			t.Fatalf("expected redaction marker: %s", he.Body)
		}
	}
}

func TestQueryAllRecords_DedupesByRecTradeID(t *testing.T) {
	srv, _ := pagedServer(t, map[int]string{
		0: `{"status":0,"trade_records":[` + recJSON("D1") + `,` + recJSON("D2") + `]}`,
		1: `{"status":2,"trade_records":[` + recJSON("D2") + `,` + recJSON("D3") + `,{"rec_trade_id":""},{"rec_trade_id":""}]}`,
	})
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	r, err := c.QueryAllRecords(context.Background(), QueryRecordsRequest{Filters: RecordFilters{Time: TimeRange{1, 2}}}, 5)
	if err != nil {
		t.Fatalf("QueryAllRecords: %v", err)
	}
	var ids []string
	for _, x := range r.TradeRecords {
		ids = append(ids, x.RecTradeID)
	}
	if got := strings.Join(ids, ","); got != "D1,D2,D3,," {
		t.Fatalf("ids = %q", got)
	}
}

// maxPages <= 0 时也有硬上限：对端一直返回新页不会无限循环。
func TestQueryAllRecords_HardCapWhenUnlimited(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		_, _ = fmt.Fprintf(w, `{"status":0,"trade_records":[%s]}`, recJSON(fmt.Sprintf("D%d", n)))
	}))
	defer srv.Close()
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	_, err := c.QueryAllRecords(context.Background(), QueryRecordsRequest{Filters: RecordFilters{Time: TimeRange{1, 2}}}, 0)
	if !errors.Is(err, ErrTooManyPages) || calls.Load() != MaxQueryPages {
		t.Fatalf("err=%v calls=%d, want ErrTooManyPages after %d pages", err, calls.Load(), MaxQueryPages)
	}
}
