package paypay

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func fastBackoff(t *testing.T) {
	t.Helper()
	old := backoffBase
	backoffBase = time.Millisecond
	t.Cleanup(func() { backoffBase = old })
}

func TestWithBackoff_RetriesRetryableThenSucceeds(t *testing.T) {
	fastBackoff(t)
	calls := 0
	err := WithBackoff(context.Background(), 3, func() error {
		calls++
		if calls < 3 {
			return &APIError{HTTPStatus: 503, Code: "SERVICE_ERROR"}
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestWithBackoff_StopsOnNonRetryable(t *testing.T) {
	fastBackoff(t)
	calls := 0
	want := &APIError{HTTPStatus: 400, Code: "INVALID_REQUEST_PARAMS"}
	err := WithBackoff(context.Background(), 5, func() error { calls++; return want })
	if !errors.Is(err, want) || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestWithBackoff_GivesUpAfterMaxAttempts(t *testing.T) {
	fastBackoff(t)
	calls := 0
	err := WithBackoff(context.Background(), 2, func() error { calls++; return &TransportError{Err: errors.New("x")} })
	var te *TransportError
	if !errors.As(err, &te) || calls != 2 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestWithBackoff_HonorsContextCancel(t *testing.T) {
	old := backoffBase
	backoffBase = 10 * time.Second
	t.Cleanup(func() { backoffBase = old })
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	err := WithBackoff(ctx, 3, func() error { return &APIError{HTTPStatus: 429} })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

// 创建请求被服务端直接断开（模拟超时 / 网络错误）；查单返回给定状态。
func newRecoveryServer(t *testing.T, queryStatus string, createStatusCodes ...int) (*httptest.Server, *int32, *int32) {
	t.Helper()
	var creates, queries int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v2/codes":
			n := atomic.AddInt32(&creates, 1)
			if int(n) <= len(createStatusCodes) {
				code := createStatusCodes[n-1]
				if code == 0 { // 0 表示断开连接
					hj, ok := w.(http.Hijacker)
					if !ok {
						t.Fatalf("hijack unsupported")
					}
					conn, _, _ := hj.Hijack()
					_ = conn.(net.Conn).Close()
					return
				}
				w.WriteHeader(code)
				_, _ = w.Write([]byte(`{"resultInfo":{"code":"RATE_LIMIT","message":"Too many requests"}}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"resultInfo":{"code":"SUCCESS"},"data":{"codeId":"c-1","url":"https://x","merchantPaymentId":"mp-1","expiryDate":1}}`))
		case r.Method == http.MethodGet:
			atomic.AddInt32(&queries, 1)
			if queryStatus == "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"resultInfo":{"code":"DYNAMIC_QR_PAYMENT_NOT_FOUND"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"resultInfo":{"code":"SUCCESS"},"data":{"status":"` + queryStatus + `","merchantPaymentId":"mp-1","paymentId":"pp-1"}}`))
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &creates, &queries
}

func TestCreateCodeWithRecovery_TimeoutThenAlreadyPaid(t *testing.T) {
	fastBackoff(t)
	srv, creates, queries := newRecoveryServer(t, StatusCompleted, 0)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	_, err := c.CreateCodeWithRecovery(context.Background(), CreateCodeRequest{MerchantPaymentID: "mp-1", Amount: Money{Amount: 1}})
	if !errors.Is(err, ErrAlreadyPaid) {
		t.Fatalf("want ErrAlreadyPaid, got %v", err)
	}
	if *creates != 1 || *queries != 1 {
		t.Fatalf("creates=%d queries=%d (must not re-create after COMPLETED)", *creates, *queries)
	}
}

func TestCreateCodeWithRecovery_TimeoutThenFailed(t *testing.T) {
	fastBackoff(t)
	srv, creates, _ := newRecoveryServer(t, StatusFailed, 0)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	_, err := c.CreateCodeWithRecovery(context.Background(), CreateCodeRequest{MerchantPaymentID: "mp-1", Amount: Money{Amount: 1}})
	if !errors.Is(err, ErrNeedNewMerchantPaymentID) {
		t.Fatalf("want ErrNeedNewMerchantPaymentID, got %v", err)
	}
	if *creates != 1 {
		t.Fatalf("must not retry with the same id after FAILED, creates=%d", *creates)
	}
}

// 超时后查单说「查无此单」→ 请求没到 PayPay，用同一单号重试是安全的。
func TestCreateCodeWithRecovery_TimeoutThenNotFoundRetriesSameID(t *testing.T) {
	fastBackoff(t)
	srv, creates, queries := newRecoveryServer(t, "", 0)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	resp, err := c.CreateCodeWithRecovery(context.Background(), CreateCodeRequest{MerchantPaymentID: "mp-1", Amount: Money{Amount: 1}})
	if err != nil || resp.CodeID != "c-1" {
		t.Fatalf("err=%v resp=%+v", err, resp)
	}
	if *creates != 2 || *queries != 1 {
		t.Fatalf("creates=%d queries=%d", *creates, *queries)
	}
}

func TestCreateCodeWithRecovery_RateLimitedThenSuccessSameID(t *testing.T) {
	fastBackoff(t)
	srv, creates, queries := newRecoveryServer(t, StatusCreated, 429)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	resp, err := c.CreateCodeWithRecovery(context.Background(), CreateCodeRequest{MerchantPaymentID: "mp-1", Amount: Money{Amount: 1}})
	if err != nil || resp.MerchantPaymentID != "mp-1" {
		t.Fatalf("err=%v resp=%+v", err, resp)
	}
	if *creates != 2 || *queries != 0 {
		t.Fatalf("429 must retry directly without querying: creates=%d queries=%d", *creates, *queries)
	}
}

func TestCreateCodeWithRecovery_BadRequestNotRetried(t *testing.T) {
	fastBackoff(t)
	srv, rec := newRecordingServer(t, http.StatusBadRequest, `{"resultInfo":{"code":"INVALID_REQUEST_PARAMS"}}`)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	_, err := c.CreateCodeWithRecovery(context.Background(), CreateCodeRequest{MerchantPaymentID: "mp-1", Amount: Money{Amount: 1}})
	var ae *APIError
	if !errors.As(err, &ae) || ae.HTTPStatus != 400 || rec.Method != http.MethodPost {
		t.Fatalf("want 400 returned once, got %v", err)
	}
}
