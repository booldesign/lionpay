//go:build sandbox

// 沙盒冒烟测试：对真实 PayPay 沙盒跑一遍「创建付款码 → 人工付款 → 轮询到成功 → 退款 → 查退款 → 二次退款 → 取消未付款码」。
//
// 不随普通 go test 运行（需要 -tags sandbox），凭证只从环境变量读，绝不打印密钥。
//
//	# 先导出 PAYMENT_PAYPAY_API_KEY / PAYMENT_PAYPAY_API_SECRET / PAYMENT_PAYPAY_MERCHANT_ID，并设 PAYMENT_PAYPAY_SANDBOX=true
//	  go test -tags sandbox -run TestSandboxSmoke -v -timeout 20m ./paypay/
//
// 可选环境变量：
//
//	PAYPAY_SMOKE_AMOUNT        付款金额（日元整数，默认 100）
//	PAYPAY_SMOKE_WAIT_SECONDS  等待付款的秒数（默认 300）
//	PAYPAY_SMOKE_REDIRECT_URL  回跳地址（默认不传；后台未配 Callback Domain 时传了可能被拒）
//	PAYPAY_SMOKE_DEBUG=1       打印完整请求与响应（不含密钥）
package paypay

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func smokeEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func smokeClient(t *testing.T) *Client {
	t.Helper()
	apiKey := smokeEnv("PAYMENT_PAYPAY_API_KEY", "PAYPAY_API_KEY")
	secret := smokeEnv("PAYMENT_PAYPAY_API_SECRET", "PAYPAY_API_SECRET")
	merchant := smokeEnv("PAYMENT_PAYPAY_MERCHANT_ID", "PAYPAY_MERCHANT_ID")
	if apiKey == "" || secret == "" || merchant == "" {
		t.Skip("需要 PAYMENT_PAYPAY_API_KEY / PAYMENT_PAYPAY_API_SECRET / PAYMENT_PAYPAY_MERCHANT_ID")
	}
	if sb := strings.ToLower(smokeEnv("PAYMENT_PAYPAY_SANDBOX", "PAYPAY_SANDBOX")); sb != "true" && sb != "1" {
		t.Fatalf("冒烟测试只允许打沙盒：请设置 PAYMENT_PAYPAY_SANDBOX=true（当前 %q）", sb)
	}
	opts := []Option{}
	if os.Getenv("PAYPAY_SMOKE_DEBUG") == "1" {
		opts = append(opts, WithDebugLogger(func(s string) { t.Log(s) }))
	}
	t.Logf("商户号 %s，Key Id 前 4 位 %s…，沙盒地址 %s", merchant, apiKey[:min(4, len(apiKey))], HostSandbox)
	return NewClient(apiKey, secret, merchant, Sandbox, opts...)
}

func TestSandboxSmoke(t *testing.T) {
	cli := smokeClient(t)
	ctx := context.Background()

	amount := int64(100)
	if v, err := strconv.ParseInt(os.Getenv("PAYPAY_SMOKE_AMOUNT"), 10, 64); err == nil && v > 0 {
		amount = v
	}
	wait := 300 * time.Second
	if v, err := strconv.Atoi(os.Getenv("PAYPAY_SMOKE_WAIT_SECONDS")); err == nil && v > 0 {
		wait = time.Duration(v) * time.Second
	}
	stamp := time.Now().Format("20060102-150405")
	paymentNo := "smoke-" + stamp

	// ---- 1. 创建付款码 ----
	req := CreateCodeRequest{
		MerchantPaymentID: paymentNo,
		Amount:            Money{Amount: amount},
		OrderDescription:  "lionpay 沙盒冒烟 " + stamp,
	}
	if u := os.Getenv("PAYPAY_SMOKE_REDIRECT_URL"); u != "" {
		req.RedirectURL = u
		req.RedirectType = RedirectTypeWebLink
	}
	created := time.Now()
	code, err := cli.CreateCode(ctx, req)
	if err != nil {
		t.Fatalf("创建付款码失败: %v", err)
	}
	expiry := time.Unix(code.ExpiryDate, 0)
	validity := expiry.Sub(created).Round(time.Second)
	t.Logf("========== 付款码已创建 ==========")
	t.Logf("merchantPaymentId : %s", paymentNo)
	t.Logf("codeId            : %s", code.CodeID)
	t.Logf("付款链接           : %s", code.URL)
	t.Logf("deeplink          : %s", code.Deeplink)
	t.Logf("过期时刻           : %s（有效期约 %s）← 用这个值回填 PAYMENT_PAYPAY_MAX_EXPIRE_SECONDS，要比它小", expiry.Format(time.RFC3339), validity)
	t.Logf("请在付款码过期前（约 %s 内）用测试用户在 PayPay App 里打开上面的链接付款 %d 日元……", validity, amount)
	openInBrowser(t, code.URL)

	// ---- 1b. 同单号重复创建应幂等回放 ----
	again, err := cli.CreateCode(ctx, req)
	if err != nil {
		t.Logf("[幂等] 同单号重复创建报错: %v", err)
	} else {
		t.Logf("[幂等] 同单号重复创建 → codeId=%s url 相同=%v expiryDate 相同=%v", again.CodeID, again.URL == code.URL, again.ExpiryDate == code.ExpiryDate)
	}

	// ---- 2. 轮询到终态 ----
	deadline := time.Now().Add(wait)
	if expiry.Before(deadline) {
		deadline = expiry.Add(8 * time.Second)
	}
	details, err := pollUntilFinal(ctx, cli, paymentNo, 4*time.Second, deadline)
	if err != nil {
		if errors.Is(err, errPollTimeout) {
			t.Fatalf("等待付款超时，最后状态 %v。请重跑并在时限内完成付款。", statusOf(details))
		}
		t.Fatalf("查单失败: %v", err)
	}
	t.Logf("========== 付款终态 ==========")
	t.Logf("status=%s paymentId=%s amount=%d acceptedAt=%s", details.Status, details.PaymentID, details.Amount.Amount, time.Unix(details.AcceptedAt, 0).Format(time.RFC3339))
	if details.Status != StatusCompleted {
		t.Fatalf("付款没有成功（%s），后面的退款步骤跳过", details.Status)
	}

	// ---- 3. 部分退款 ----
	refundNo := "smoke-rf1-" + stamp
	refundAmt := amount / 3
	if refundAmt < 1 {
		refundAmt = 1
	}
	r1, err := cli.Refund(ctx, RefundRequest{MerchantRefundID: refundNo, PaymentID: details.PaymentID, Amount: Money{Amount: refundAmt}, Reason: "smoke partial"})
	if err != nil {
		t.Fatalf("退款失败: %v", err)
	}
	t.Logf("[退款1] 受理 status=%s amount=%d acceptedAt=%d", r1.Status, r1.Amount.Amount, r1.AcceptedAt)
	final := r1
	for i := 0; i < 15 && final.Status != RefundStatusRefunded; i++ {
		time.Sleep(4 * time.Second)
		q, qerr := cli.GetRefundDetails(ctx, refundNo, details.PaymentID)
		if qerr != nil {
			t.Logf("[退款1] 查询失败（继续等）: %v", qerr)
			continue
		}
		final = q
	}
	t.Logf("[退款1] 最终 status=%s", final.Status)

	// ---- 4. 第二次退款：验证「多次退款」是否开通 ----
	r2, err := cli.Refund(ctx, RefundRequest{MerchantRefundID: "smoke-rf2-" + stamp, PaymentID: details.PaymentID, Amount: Money{Amount: 1}, Reason: "smoke second"})
	switch {
	case err == nil:
		t.Logf("[退款2] 多次退款已开通 → status=%s", r2.Status)
	case IsMultipleRefundRejected(err):
		t.Logf("[退款2] 多次退款未开通（MERCHANT_MULTIPLE_REFUND_REJECTED）→ 正式申请时记得一并申请开通")
	default:
		t.Logf("[退款2] 其他错误: %v", err)
	}

	// ---- 5. 付款后再查一次：应为 REFUNDED，退款列表有记录 ----
	after, err := cli.GetPaymentDetails(ctx, paymentNo)
	if err != nil {
		t.Logf("[复查] 查单失败: %v", err)
	} else {
		t.Logf("[复查] status=%s 退款记录数=%d", after.Status, len(after.Refunds.Data))
	}

	// ---- 6. 新建一个付款码并直接取消（不付款）----
	cancelNo := "smoke-cancel-" + stamp
	c2, err := cli.CreateCode(ctx, CreateCodeRequest{MerchantPaymentID: cancelNo, Amount: Money{Amount: 50}, OrderDescription: "smoke cancel"})
	if err != nil {
		t.Logf("[取消] 创建失败: %v", err)
		return
	}
	if err := cli.CancelPayment(ctx, cancelNo); err != nil {
		t.Logf("[取消] 取消接口报错: %v", err)
	} else {
		time.Sleep(3 * time.Second)
		d2, qerr := cli.GetPaymentDetails(ctx, cancelNo)
		t.Logf("[取消] 取消受理后查单 status=%v err=%v（取消接口不是关单，这里只记录受理后的查单结果）", statusOf(d2), qerr)
	}
	if err := cli.DeleteCode(ctx, c2.CodeID); err != nil {
		t.Logf("[作废] DeleteCode 报错: %v", err)
	} else {
		d3, qerr := cli.GetPaymentDetails(ctx, cancelNo)
		t.Logf("[作废] DeleteCode 后查单 status=%v err=%v", statusOf(d3), qerr)
	}
	t.Logf("========== 冒烟完成 ==========")
}

func statusOf(d *PaymentDetails) string {
	if d == nil {
		return "<nil>"
	}
	return d.Status
}

// errPollTimeout 表示 pollUntilFinal 到截止时间仍未到终态。
var errPollTimeout = errors.New("sandbox: poll timeout, payment still not final")

// pollUntilFinal 每隔 interval 查一次单，直到终态、截止或 ctx 结束；超时时同时返回最后一次查到的详情。
// 轮询节奏是调用方的策略，SDK 不提供，所以只在沙盒测试里放一个最简实现。
func pollUntilFinal(ctx context.Context, cli *Client, merchantPaymentID string, interval time.Duration, deadline time.Time) (*PaymentDetails, error) {
	var last *PaymentDetails
	for {
		d, err := cli.GetPaymentDetails(ctx, merchantPaymentID)
		switch {
		case err == nil:
			last = d
			if IsFinal(d.Status) {
				return d, nil
			}
		case !IsRetryable(err):
			return last, err
		}
		if time.Now().After(deadline) {
			return last, errPollTimeout
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-time.After(interval):
		}
	}
}
