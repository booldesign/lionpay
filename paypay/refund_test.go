package paypay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestRefund_FillsDefaultsAndDecodes(t *testing.T) {
	srv, rec := newRecordingServer(t, http.StatusCreated, `{"resultInfo":{"code":"SUCCESS"},
	  "data":{"status":"CREATED","acceptedAt":1700000500,"merchantRefundId":"rf-1","paymentId":"pp-9",
	          "amount":{"amount":300,"currency":"JPY"},"requestedAt":1700000499,"reason":"行程取消"}}`)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))

	before := time.Now().Unix()
	r, err := c.Refund(context.Background(), RefundRequest{MerchantRefundID: "rf-1", PaymentID: "pp-9", Amount: Money{Amount: 300}, Reason: "行程取消"})
	if err != nil {
		t.Fatalf("Refund: %v", err)
	}
	if rec.Method != http.MethodPost || rec.Path != "/v2/refunds" {
		t.Fatalf("method/path = %s %s", rec.Method, rec.Path)
	}
	var sent map[string]any
	_ = json.Unmarshal(rec.Body, &sent)
	if sent["paymentId"] != "pp-9" || sent["merchantRefundId"] != "rf-1" {
		t.Fatalf("ids not sent: %v", sent)
	}
	if sent["amount"].(map[string]any)["currency"] != "JPY" {
		t.Fatalf("currency default missing: %v", sent["amount"])
	}
	if ra, _ := sent["requestedAt"].(float64); int64(ra) < before {
		t.Fatalf("requestedAt not filled: %v", sent["requestedAt"])
	}
	if r.Status != RefundStatusCreated || r.Amount.Amount != 300 || r.AcceptedAt != 1700000500 {
		t.Fatalf("decoded: %+v", r)
	}
}

func TestRefund_RequiresPaymentID(t *testing.T) {
	srv, rec := newRecordingServer(t, http.StatusCreated, `{"resultInfo":{"code":"SUCCESS"},"data":{}}`)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	_, err := c.Refund(context.Background(), RefundRequest{MerchantRefundID: "rf-1", Amount: Money{Amount: 1}})
	if !errors.Is(err, ErrPaymentIDRequired) {
		t.Fatalf("want ErrPaymentIDRequired, got %v", err)
	}
	if rec.Method != "" {
		t.Fatalf("must not call the API without paymentId")
	}
}

func TestRefund_MultipleRefundRejectedIsRecognized(t *testing.T) {
	srv, _ := newRecordingServer(t, http.StatusForbidden, `{"resultInfo":{"code":"MERCHANT_MULTIPLE_REFUND_REJECTED","message":"Multiple refund not allowed","codeId":"08101017"}}`)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	_, err := c.Refund(context.Background(), RefundRequest{MerchantRefundID: "rf-2", PaymentID: "pp-9", Amount: Money{Amount: 1}})
	if !IsMultipleRefundRejected(err) {
		t.Fatalf("want IsMultipleRefundRejected true, got %v", err)
	}
	if IsRetryable(err) {
		t.Fatalf("403 must not be retryable")
	}
}

func TestGetRefundDetails_SendsPaymentIDQuery(t *testing.T) {
	srv, rec := newRecordingServer(t, http.StatusOK, `{"resultInfo":{"code":"SUCCESS"},
	  "data":{"status":"REFUNDED","merchantRefundId":"rf-1","paymentId":"pp-9","amount":{"amount":300,"currency":"JPY"}}}`)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	r, err := c.GetRefundDetails(context.Background(), "rf-1", "pp-9")
	if err != nil {
		t.Fatalf("GetRefundDetails: %v", err)
	}
	if rec.Method != http.MethodGet || rec.Path != "/v2/refunds/rf-1" || rec.RawQuery != "paymentId=pp-9" {
		t.Fatalf("method/path/query = %s %s %q", rec.Method, rec.Path, rec.RawQuery)
	}
	if r.Status != RefundStatusRefunded || r.MerchantRefundID != "rf-1" {
		t.Fatalf("decoded: %+v", r)
	}
}

func TestRefundStatusIsAccepted(t *testing.T) {
	if !RefundAccepted(RefundStatusCreated) || !RefundAccepted(RefundStatusRefunded) || RefundAccepted("FAILED") {
		t.Fatalf("RefundAccepted: CREATED and REFUNDED are both accepted, others are not")
	}
}

func TestRefund_RejectsNonJPYBeforeSending(t *testing.T) {
	srv, rec := newRecordingServer(t, http.StatusCreated, `{"resultInfo":{"code":"SUCCESS"},"data":{}}`)
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	_, err := c.Refund(context.Background(), RefundRequest{MerchantRefundID: "rf-1", PaymentID: "pp-9", Amount: Money{Amount: 1, Currency: "TWD"}})
	if !errors.Is(err, ErrCurrencyNotJPY) || rec.Method != "" {
		t.Fatalf("want ErrCurrencyNotJPY without calling the API, got %v (called=%q)", err, rec.Method)
	}
}
