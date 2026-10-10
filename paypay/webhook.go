package paypay

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
)

// PayPay 公布的回调来源 IP（开发者问答 4414062832143，2026-05-29 版）。
// PayPay 的回调没有签名、Basic Auth 已弃用，来源 IP 白名单是唯一的入口控制手段；
// 列表变更需同步更新此处并发版。
var (
	webhookSourceIPsSandbox = []string{
		"13.112.237.64", "52.199.148.9", "54.199.212.149",
		"13.208.106.122", "13.208.115.200", "13.208.152.196",
	}
	webhookSourceIPsProduction = []string{
		"52.68.128.84", "52.192.112.175", "13.115.29.37",
		"13.208.67.224", "13.208.235.224", "13.208.127.89",
	}
)

// WebhookSourceIPs 返回指定环境的官方回调来源 IP 列表（副本）。
func WebhookSourceIPs(env Env) []string {
	src := webhookSourceIPsProduction
	if env == Sandbox {
		src = webhookSourceIPsSandbox
	}
	return append([]string(nil), src...)
}

// TrustedSourceIPs 返回本客户端环境的官方来源名单与 WithTrustedSourceIPs 追加名单合并、去重后的副本。
func (c *Client) TrustedSourceIPs() []string {
	out := WebhookSourceIPs(c.env)
	seen := make(map[string]bool, len(out)+len(c.extraSourceIPs))
	for _, ip := range out {
		seen[ip] = true
	}
	for _, ip := range c.extraSourceIPs {
		if !seen[ip] {
			seen[ip] = true
			out = append(out, ip)
		}
	}
	return out
}

// IsTrustedSourceIP 判断 ip 是否在 TrustedSourceIPs 里。
// 传入的应是纯 IP（不带端口、不带空白），否则一律不可信；经负载均衡时请先从可信代理写入的 X-Forwarded-For 取出真实来源。
// IPv4 映射的 IPv6 写法（::ffff:a.b.c.d）按同一地址处理。
func (c *Client) IsTrustedSourceIP(ip string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	want := parsed.String()
	for _, allowed := range c.TrustedSourceIPs() {
		if want == allowed {
			return true
		}
	}
	return false
}

// NotificationTypeTransaction 是交易通知的 notification_type 值。
const NotificationTypeTransaction = "Transaction"

// WebhookTransaction 是交易通知（notification_type=Transaction）的载荷。
// 载荷没有签名，其中的状态与金额只能作为「去查一下」的信号，不能作为落账依据。
type WebhookTransaction struct {
	NotificationType string      `json:"notification_type"` // "Transaction"
	MerchantID       string      `json:"merchant_id"`
	StoreID          string      `json:"store_id"`
	PosID            string      `json:"pos_id"`
	OrderID          string      `json:"order_id"`          // PayPay 交易号（paymentId）
	MerchantOrderID  string      `json:"merchant_order_id"` // 商户付款单号（merchantPaymentId）
	AuthorizedAt     string      `json:"authorized_at"`
	ExpiresAt        *string     `json:"expires_at"`
	PaidAt           string      `json:"paid_at"`      // 失败事件没有这个字段
	OrderAmount      json.Number `json:"order_amount"` // 官方样例是字符串 "12345"，json.Number 同时兼容字符串与数字
	State            string      `json:"state"`        // COMPLETED / FAILED / ...
}

// ErrWebhookInvalid 表示回调载荷无法解析或缺少商户付款单号。
var ErrWebhookInvalid = errors.New("paypay: invalid webhook payload")

// ParseWebhook 解析交易通知载荷。
func ParseWebhook(body []byte) (*WebhookTransaction, error) {
	var ev WebhookTransaction
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWebhookInvalid, err)
	}
	if ev.MerchantOrderID == "" {
		return nil, fmt.Errorf("%w: missing merchant_order_id", ErrWebhookInvalid)
	}
	return &ev, nil
}
