package paypay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 官方交易通知样例：order_amount 是字符串。
const sampleWebhook = `{"notification_type":"Transaction","merchant_id":"123456789","store_id":"store-1","pos_id":"pos-1",
  "order_id":"04-abcdef","merchant_order_id":"mp-1","authorized_at":"2026-10-09T12:00:00Z","expires_at":null,
  "paid_at":"2026-10-09T12:00:05Z","order_amount":"12345","state":"COMPLETED"}`

func TestParseWebhook_OfficialSample(t *testing.T) {
	ev, err := ParseWebhook([]byte(sampleWebhook))
	if err != nil {
		t.Fatalf("ParseWebhook: %v", err)
	}
	if ev.NotificationType != "Transaction" || ev.MerchantOrderID != "mp-1" || ev.OrderID != "04-abcdef" || ev.State != StatusCompleted {
		t.Fatalf("parsed: %+v", ev)
	}
	amt, err := ev.OrderAmount.Int64()
	if err != nil || amt != 12345 {
		t.Fatalf("order_amount: %v %v", amt, err)
	}
}

func TestParseWebhook_NumericAmountAlsoAccepted(t *testing.T) {
	ev, err := ParseWebhook([]byte(`{"notification_type":"Transaction","merchant_order_id":"mp-2","order_amount":500,"state":"FAILED"}`))
	if err != nil {
		t.Fatalf("ParseWebhook: %v", err)
	}
	if amt, _ := ev.OrderAmount.Int64(); amt != 500 || ev.State != StatusFailed {
		t.Fatalf("parsed: %+v", ev)
	}
}

func TestParseWebhook_RejectsInvalidPayloads(t *testing.T) {
	for _, body := range []string{"not json", `{"notification_type":"Transaction","state":"COMPLETED"}`, ""} {
		if _, err := ParseWebhook([]byte(body)); err == nil {
			t.Fatalf("want error for %q", body)
		}
	}
}

func TestWebhookSourceIPs_And_IsTrustedSourceIP(t *testing.T) {
	if len(WebhookSourceIPs(Production)) != 6 || len(WebhookSourceIPs(Sandbox)) != 6 {
		t.Fatalf("official lists have 6 IPs each")
	}
	for _, ip := range WebhookSourceIPs(Production) {
		if !IsTrustedSourceIP(Production, ip) {
			t.Fatalf("production ip %s must be trusted", ip)
		}
		if IsTrustedSourceIP(Sandbox, ip) {
			t.Fatalf("production ip %s must not be trusted in sandbox", ip)
		}
	}
	for _, bad := range []string{"", "1.2.3.4", "52.68.128.84:443", " 52.68.128.84"} {
		if IsTrustedSourceIP(Production, bad) {
			t.Fatalf("%q must not be trusted", bad)
		}
	}
}

// 回查以查单结果为准：回调说 COMPLETED，查单说 FAILED → 返回 FAILED。
func TestConfirmWebhook_UsesPaymentDetailsNotPayload(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{"resultInfo":{"code":"SUCCESS"},"data":{"status":"FAILED","merchantPaymentId":"mp-1"}}`))
	}))
	defer srv.Close()
	c := NewClient("k", "s", "m", Sandbox, WithBaseURL(srv.URL))
	ev, _ := ParseWebhook([]byte(sampleWebhook))
	d, err := c.ConfirmWebhook(context.Background(), ev)
	if err != nil {
		t.Fatalf("ConfirmWebhook: %v", err)
	}
	if gotPath != "/v2/codes/payments/mp-1" {
		t.Fatalf("must query by merchant_order_id, got %s", gotPath)
	}
	if d.Status != StatusFailed {
		t.Fatalf("must trust the query result, got %s", d.Status)
	}
}
