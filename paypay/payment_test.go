package paypay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// 记录一次请求并返回固定响应的测试服务器。
func newRecordingServer(t *testing.T, status int, body string) (*httptest.Server, *recorded) {
	t.Helper()
	rec := &recorded{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.Method, rec.Path, rec.RawQuery = r.Method, r.URL.Path, r.URL.RawQuery
		rec.Body, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

type recorded struct {
	Method, Path, RawQuery string
	Body                   []byte
}

func TestCreateCode_FillsDefaultsAndDecodesResponse(t *testing.T) {
	srv, rec := newRecordingServer(t, http.StatusCreated, `{"resultInfo":{"code":"SUCCESS","message":"Success","codeId":"08100001"},
	  "data":{"codeId":"04-abc","url":"https://qr-stg.sandbox.paypay.ne.jp/28180104abc","deeplink":"paypay://payment?link_key=xyz",
	          "expiryDate":1700000300,"merchantPaymentId":"mp-1","amount":{"amount":1000,"currency":"JPY"},"codeType":"ORDER_QR"}}`)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))

	before := time.Now().Unix()
	resp, err := c.CreateCode(context.Background(), CreateCodeRequest{
		MerchantPaymentID: "mp-1",
		Amount:            Money{Amount: 1000},
		OrderDescription:  "东京五日游",
		RedirectURL:       "myapp://paypay/return",
		RedirectType:      RedirectTypeAppDeepLink,
	})
	if err != nil {
		t.Fatalf("CreateCode: %v", err)
	}
	if rec.Method != http.MethodPost || rec.Path != "/v2/codes" {
		t.Fatalf("method/path = %s %s", rec.Method, rec.Path)
	}
	var sent map[string]any
	if err := json.Unmarshal(rec.Body, &sent); err != nil {
		t.Fatalf("sent body not JSON: %v", err)
	}
	if sent["codeType"] != "ORDER_QR" {
		t.Fatalf("codeType default missing: %v", sent["codeType"])
	}
	if sent["amount"].(map[string]any)["currency"] != "JPY" {
		t.Fatalf("currency default missing: %v", sent["amount"])
	}
	if ra, _ := sent["requestedAt"].(float64); int64(ra) < before {
		t.Fatalf("requestedAt not filled: %v", sent["requestedAt"])
	}
	if sent["redirectType"] != "APP_DEEP_LINK" || sent["redirectUrl"] != "myapp://paypay/return" {
		t.Fatalf("redirect fields: %v %v", sent["redirectType"], sent["redirectUrl"])
	}
	if _, has := sent["userAgent"]; has {
		t.Fatalf("empty optional fields must be omitted, got userAgent")
	}
	if resp.CodeID != "04-abc" || resp.URL == "" || resp.Deeplink == "" || resp.ExpiryDate != 1700000300 || resp.Amount.Amount != 1000 {
		t.Fatalf("response not decoded: %+v", resp)
	}
}

func TestCreateCode_RejectsNonJPYBeforeSending(t *testing.T) {
	called := int32(0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&called, 1) }))
	defer srv.Close()
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	_, err := c.CreateCode(context.Background(), CreateCodeRequest{MerchantPaymentID: "mp-1", Amount: Money{Amount: 10, Currency: "USD"}})
	if !errors.Is(err, ErrCurrencyNotJPY) {
		t.Fatalf("want ErrCurrencyNotJPY, got %v", err)
	}
	if atomic.LoadInt32(&called) != 0 {
		t.Fatalf("must not call the API with a non-JPY currency")
	}
}

func TestGetPaymentDetails_UsesCodesPaymentsPathAndDecodes(t *testing.T) {
	srv, rec := newRecordingServer(t, http.StatusOK, `{"resultInfo":{"code":"SUCCESS"},
	  "data":{"paymentId":"pp-9","status":"COMPLETED","acceptedAt":1700000100,"merchantPaymentId":"mp 1",
	          "amount":{"amount":1000,"currency":"JPY"},"requestedAt":1700000000,
	          "refunds":{"data":[{"status":"REFUNDED","merchantRefundId":"rf-1","paymentId":"pp-9","amount":{"amount":300,"currency":"JPY"}}]}}}`)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	d, err := c.GetPaymentDetails(context.Background(), "mp 1")
	if err != nil {
		t.Fatalf("GetPaymentDetails: %v", err)
	}
	if rec.Method != http.MethodGet || rec.Path != "/v2/codes/payments/mp 1" {
		t.Fatalf("method/path = %s %q (path must be /v2/codes/payments/{id}, escaped)", rec.Method, rec.Path)
	}
	if d.PaymentID != "pp-9" || d.Status != StatusCompleted || d.Amount.Amount != 1000 || len(d.Refunds.Data) != 1 || d.Refunds.Data[0].Amount.Amount != 300 {
		t.Fatalf("decoded: %+v", d)
	}
}

func TestDeleteCode_UsesCodesPath(t *testing.T) {
	srv, rec := newRecordingServer(t, http.StatusOK, `{"resultInfo":{"code":"SUCCESS"}}`)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	if err := c.DeleteCode(context.Background(), "04-abc"); err != nil {
		t.Fatalf("DeleteCode: %v", err)
	}
	if rec.Method != http.MethodDelete || rec.Path != "/v2/codes/04-abc" {
		t.Fatalf("method/path = %s %s", rec.Method, rec.Path)
	}
}

func TestCancelPayment_UsesPaymentsPathAndAccepts202(t *testing.T) {
	srv, rec := newRecordingServer(t, http.StatusAccepted, `{"resultInfo":{"code":"REQUEST_ACCEPTED","message":"Request accepted"}}`)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	if err := c.CancelPayment(context.Background(), "mp-1"); err != nil {
		t.Fatalf("CancelPayment: %v", err)
	}
	if rec.Method != http.MethodDelete || rec.Path != "/v2/payments/mp-1" {
		t.Fatalf("method/path = %s %s", rec.Method, rec.Path)
	}
}

func TestIsFinal(t *testing.T) {
	for s, want := range map[string]bool{
		StatusCreated: false, StatusAuthorized: false, StatusReauthorizing: false,
		StatusCompleted: true, StatusRefunded: true, StatusFailed: true, StatusCanceled: true, StatusExpired: true,
	} {
		if got := IsFinal(s); got != want {
			t.Fatalf("IsFinal(%s) = %v, want %v", s, got, want)
		}
	}
}

// 轮询：前两次 CREATED，第三次 COMPLETED → 返回 COMPLETED 的详情。
func TestPollPayment_StopsAtFinalStatus(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st := "CREATED"
		if atomic.AddInt32(&n, 1) >= 3 {
			st = "COMPLETED"
		}
		_, _ = w.Write([]byte(`{"resultInfo":{"code":"SUCCESS"},"data":{"status":"` + st + `","merchantPaymentId":"mp-1","paymentId":"pp-1"}}`))
	}))
	defer srv.Close()
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	d, err := c.PollPayment(context.Background(), "mp-1", PollOptions{Interval: 5 * time.Millisecond, Deadline: time.Now().Add(2 * time.Second)})
	if err != nil {
		t.Fatalf("PollPayment: %v", err)
	}
	if d.Status != StatusCompleted || atomic.LoadInt32(&n) != 3 {
		t.Fatalf("status=%s calls=%d", d.Status, n)
	}
}

// 轮询到截止仍是 CREATED → ErrPollTimeout，并返回最后一次详情。
func TestPollPayment_TimesOutWithLastDetails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"resultInfo":{"code":"SUCCESS"},"data":{"status":"CREATED","merchantPaymentId":"mp-1"}}`))
	}))
	defer srv.Close()
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	d, err := c.PollPayment(context.Background(), "mp-1", PollOptions{Interval: 5 * time.Millisecond, Deadline: time.Now().Add(40 * time.Millisecond)})
	if !errors.Is(err, ErrPollTimeout) {
		t.Fatalf("want ErrPollTimeout, got %v", err)
	}
	if d == nil || d.Status != StatusCreated {
		t.Fatalf("want last details returned, got %+v", d)
	}
}

// 确定性错误（400 查无此单）不再等待，立即返回。
func TestPollPayment_ReturnsNonRetryableErrorImmediately(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"resultInfo":{"code":"DYNAMIC_QR_PAYMENT_NOT_FOUND","message":"not found"}}`))
	}))
	defer srv.Close()
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	_, err := c.PollPayment(context.Background(), "mp-x", PollOptions{Interval: 5 * time.Millisecond, Deadline: time.Now().Add(time.Second)})
	var ae *APIError
	if !errors.As(err, &ae) || ae.Code != "DYNAMIC_QR_PAYMENT_NOT_FOUND" {
		t.Fatalf("want APIError NOT_FOUND, got %v", err)
	}
	if atomic.LoadInt32(&n) != 1 {
		t.Fatalf("must stop after first deterministic error, calls=%d", n)
	}
}

// ctx 取消时立即退出。
func TestPollPayment_HonorsContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"resultInfo":{"code":"SUCCESS"},"data":{"status":"CREATED"}}`))
	}))
	defer srv.Close()
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	_, err := c.PollPayment(ctx, "mp-1", PollOptions{Interval: time.Second, Deadline: time.Now().Add(time.Hour)})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

// 截止前每次查询都是网络错误：仍返回 ErrPollTimeout，但要带上最后一次错误，别把原因吞掉。
func TestPollPayment_TimeoutWithoutDetailsWrapsLastError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(url))
	d, err := c.PollPayment(context.Background(), "mp-1", PollOptions{Interval: 5 * time.Millisecond, Deadline: time.Now().Add(30 * time.Millisecond)})
	if !errors.Is(err, ErrPollTimeout) {
		t.Fatalf("want ErrPollTimeout, got %v", err)
	}
	var te *TransportError
	if !errors.As(err, &te) {
		t.Fatalf("want the last transport error wrapped, got %v", err)
	}
	if d != nil {
		t.Fatalf("no details were ever fetched, got %+v", d)
	}
}

func TestPaymentDetails_RefundListIsNamedType(t *testing.T) {
	d := PaymentDetails{Refunds: RefundList{Data: []RefundResponse{{MerchantRefundID: "rf-1"}}}}
	if len(d.Refunds.Data) != 1 {
		t.Fatalf("RefundList not usable: %+v", d)
	}
}
