package tappay

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestRefund_FullRefundOmitsAmount(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0,"msg":"Success","refund_id":"RF1","refund_amount":1200,"is_captured":false,"currency":"TWD","bank_result_code":"00"}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	r, err := c.Refund(context.Background(), RefundRequest{RecTradeID: "D1", BankRefundID: "R0123456789ABCDEF01"})
	if err != nil {
		t.Fatalf("Refund: %v", err)
	}
	if rec.Path != PathRefund || rec.APIKey != testPartnerKey {
		t.Fatalf("path=%s key=%s", rec.Path, rec.APIKey)
	}
	var sent map[string]any
	_ = json.Unmarshal(rec.Body, &sent)
	if _, ok := sent["amount"]; ok {
		t.Fatalf("full refund must not send amount: %s", rec.Body)
	}
	if sent["rec_trade_id"] != "D1" || sent["bank_refund_id"] != "R0123456789ABCDEF01" || sent["partner_key"] != testPartnerKey {
		t.Fatalf("body = %s", rec.Body)
	}
	if _, ok := sent["merchant_id"]; ok {
		t.Fatalf("refund must not send merchant_id")
	}
	if r.Status != 0 || r.RefundID != "RF1" || r.RefundAmount != 1200 || r.IsCaptured || r.Currency != "TWD" || r.BankResultCode != "00" {
		t.Fatalf("decoded: %+v", r)
	}
}

func TestRefund_PartialRefundSendsAmount(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	amt := int64(300)
	if _, err := c.Refund(context.Background(), RefundRequest{RecTradeID: "D1", Amount: &amt}); err != nil {
		t.Fatalf("Refund: %v", err)
	}
	var sent map[string]any
	_ = json.Unmarshal(rec.Body, &sent)
	if sent["amount"] != float64(300) {
		t.Fatalf("amount = %v", sent["amount"])
	}
	if _, ok := sent["bank_refund_id"]; ok {
		t.Fatalf("empty bank_refund_id must be omitted")
	}
}

func TestRefund_NonZeroStatusIsNotGoError(t *testing.T) {
	srv, _ := newRecordingServer(t, 200, `{"status":10024,"msg":"Authorized transaction can not partial refund"}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	r, err := c.Refund(context.Background(), RefundRequest{RecTradeID: "D1"})
	if err != nil || r.Status != 10024 {
		t.Fatalf("got %+v, %v", r, err)
	}
}

func TestRefund_RequiresRecTradeID(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	if _, err := c.Refund(context.Background(), RefundRequest{}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("want ErrInvalidRequest, got %v", err)
	}
	if rec.Method != "" {
		t.Fatalf("must not call the API")
	}
}
