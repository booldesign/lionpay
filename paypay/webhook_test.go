package paypay

import (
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

func TestWebhookSourceIPs_OfficialListsAreCopies(t *testing.T) {
	if len(WebhookSourceIPs(Production)) != 6 || len(WebhookSourceIPs(Sandbox)) != 6 {
		t.Fatalf("official lists have 6 IPs each")
	}
	got := WebhookSourceIPs(Production)
	got[0] = "tampered"
	if WebhookSourceIPs(Production)[0] == "tampered" {
		t.Fatalf("WebhookSourceIPs must return a copy")
	}
}

// 客户端按自己的环境判断：生产 IP 在生产客户端可信、在沙盒客户端不可信；带端口、带空白、空串都不可信。
func TestClient_IsTrustedSourceIP_FollowsClientEnv(t *testing.T) {
	prod := NewClient("k", "s", "m", Production)
	sb := NewClient("k", "s", "m", Sandbox)
	for _, ip := range WebhookSourceIPs(Production) {
		if !prod.IsTrustedSourceIP(ip) {
			t.Fatalf("production ip %s must be trusted by a production client", ip)
		}
		if sb.IsTrustedSourceIP(ip) {
			t.Fatalf("production ip %s must not be trusted by a sandbox client", ip)
		}
	}
	for _, ip := range WebhookSourceIPs(Sandbox) {
		if !sb.IsTrustedSourceIP(ip) {
			t.Fatalf("sandbox ip %s must be trusted by a sandbox client", ip)
		}
	}
	for _, bad := range []string{"", "1.2.3.4", "52.68.128.84:443", " 52.68.128.84", "not-an-ip"} {
		if prod.IsTrustedSourceIP(bad) {
			t.Fatalf("%q must not be trusted", bad)
		}
	}
	// IPv4 映射的 IPv6 写法是同一个地址，应当可信。
	if !prod.IsTrustedSourceIP("::ffff:52.68.128.84") {
		t.Fatalf("ipv4-mapped form of an official ip must be trusted")
	}
}

// 追加名单与官方名单合并、不替换；条目去掉首尾空白、空条目忽略；只影响本客户端。
func TestWithTrustedSourceIPs_AppendsToOfficialList(t *testing.T) {
	c := NewClient("k", "s", "m", Production, WithTrustedSourceIPs("203.0.113.7", " 203.0.113.8 ", ""))
	for _, ip := range []string{"203.0.113.7", "203.0.113.8"} {
		if !c.IsTrustedSourceIP(ip) {
			t.Fatalf("appended ip %s must be trusted", ip)
		}
	}
	for _, ip := range WebhookSourceIPs(Production) {
		if !c.IsTrustedSourceIP(ip) {
			t.Fatalf("official ip %s must still be trusted after appending", ip)
		}
	}
	if got := c.TrustedSourceIPs(); len(got) != 8 {
		t.Fatalf("TrustedSourceIPs = %v, want 6 official + 2 appended", got)
	}
	other := NewClient("k", "s", "m", Production)
	if other.IsTrustedSourceIP("203.0.113.7") {
		t.Fatalf("appending on one client must not leak into another")
	}
}

// 多次传同一选项可累加；与官方名单或彼此重复的条目只算一次。
func TestWithTrustedSourceIPs_DedupAcrossOptions(t *testing.T) {
	c := NewClient("k", "s", "m", Production,
		WithTrustedSourceIPs("203.0.113.7", "52.68.128.84"),
		WithTrustedSourceIPs("203.0.113.7"),
	)
	if got := c.TrustedSourceIPs(); len(got) != 7 {
		t.Fatalf("TrustedSourceIPs = %v, want 6 official + 1 appended", got)
	}
}

// 非法 IP 是配置错误，构造期就 panic，与 NewClient 对错误 env 的处理一致。
func TestWithTrustedSourceIPs_PanicsOnInvalidIP(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatalf("want panic on invalid ip")
		}
	}()
	NewClient("k", "s", "m", Production, WithTrustedSourceIPs("52.68.128.84:443"))
}
