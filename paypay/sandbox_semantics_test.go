//go:build sandbox

package paypay

// 沙盒语义验证（第二轮）：取消后能否付款、整段相同请求是否幂等回放、取消/过期后同单号能否再建。
//
//	# 先导出 PAYMENT_PAYPAY_API_KEY / PAYMENT_PAYPAY_API_SECRET / PAYMENT_PAYPAY_MERCHANT_ID，并设 PAYMENT_PAYPAY_SANDBOX=true
//	  PAYPAY_SMOKE_OPEN=1 go test -tags sandbox -run TestSandboxSemantics -v -timeout 20m ./paypay/
//
// 需要人在 PayPay App（开发者模式、测试用户）里扫码付款一次。实测取消拦不住付款，付成功后测试会自动全额退款。

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// openInBrowser 在 macOS 上用默认浏览器打开付款链接（页面会显示二维码），省掉把链接传到手机的时间。
func openInBrowser(t *testing.T, u string) {
	t.Helper()
	if os.Getenv("PAYPAY_SMOKE_OPEN") != "1" || runtime.GOOS != "darwin" {
		return
	}
	if err := exec.Command("open", u).Start(); err != nil {
		t.Logf("自动打开浏览器失败（请手动打开链接）: %v", err)
	}
}

func describeCreate(res *CreateCodeResponse, err error) string {
	if err != nil {
		return "报错: " + err.Error()
	}
	return "成功 codeId=" + res.CodeID + " 过期=" + time.Unix(res.ExpiryDate, 0).Format(time.RFC3339)
}

func TestSandboxSemantics(t *testing.T) {
	cli := smokeClient(t)
	ctx := context.Background()
	stamp := time.Now().Format("20060102-150405")
	wait := 120 * time.Second
	if v, err := strconv.Atoi(os.Getenv("PAYPAY_SMOKE_WAIT_SECONDS")); err == nil && v > 0 {
		wait = time.Duration(v) * time.Second
	}

	// ---- A. 先建一笔放着等过期，最后验证「过期后同单号能否再建」----
	expNo := "smoke-exp-" + stamp
	expCode, err := cli.CreateCode(ctx, CreateCodeRequest{MerchantPaymentID: expNo, Amount: Money{Amount: 10}, OrderDescription: "smoke expiry"})
	if err != nil {
		t.Fatalf("[A] 创建待过期付款码失败: %v", err)
	}
	expAt := time.Unix(expCode.ExpiryDate, 0)
	t.Logf("[A] 待过期付款码 %s codeId=%s，%s 过期", expNo, expCode.CodeID, expAt.Format(time.RFC3339))

	// ---- B. 整段请求完全相同（requestedAt 固定）地重复创建：验证 PayPay 的幂等到底按什么算 ----
	payNo := "smoke-cxl-" + stamp
	req := CreateCodeRequest{MerchantPaymentID: payNo, Amount: Money{Amount: 100}, OrderDescription: "smoke cancel-then-pay", RequestedAt: time.Now().Unix()}
	code, err := cli.CreateCode(ctx, req)
	if err != nil {
		t.Fatalf("[B] 创建付款码失败: %v", err)
	}
	t.Logf("[B] 付款码 %s codeId=%s 过期=%s", payNo, code.CodeID, time.Unix(code.ExpiryDate, 0).Format(time.RFC3339))
	again, err := cli.CreateCode(ctx, req)
	if err != nil {
		t.Logf("[B] 完全相同的请求重复创建 → 报错: %v", err)
	} else {
		t.Logf("[B] 完全相同的请求重复创建 → 成功 codeId=%s（与第一次相同=%v）", again.CodeID, again.CodeID == code.CodeID)
	}

	// ---- C. 取消这笔未付款的码 ----
	if err := cli.CancelPayment(ctx, payNo); err != nil {
		t.Fatalf("[C] 取消接口报错: %v", err)
	}
	time.Sleep(3 * time.Second)
	d, qerr := cli.GetPaymentDetails(ctx, payNo)
	t.Logf("[C] 取消受理；查单 status=%s err=%v", statusOf(d), qerr)

	// ---- D. 取消之后让人扫码试付：实测会付成功（取消不是关单），付成后自动全额退款 ----
	t.Logf("========== 请现在扫码付款（实测取消拦不住，付成后自动退款）==========")
	t.Logf("付款链接 : %s", code.URL)
	t.Logf("deeplink : %s", code.Deeplink)
	t.Logf("等待 %s，期间每 4 秒查一次单……", wait)
	openInBrowser(t, code.URL)
	deadline := time.Now().Add(wait)
	last := statusOf(d)
	for time.Now().Before(deadline) {
		time.Sleep(4 * time.Second)
		q, err := cli.GetPaymentDetails(ctx, payNo)
		if err != nil {
			t.Logf("[D] 查单失败（继续等）: %v", err)
			continue
		}
		if q.Status != last {
			t.Logf("[D] 状态变化 %s → %s", last, q.Status)
			last = q.Status
		}
		if q.Status != StatusCreated {
			d = q
			break
		}
	}
	switch last {
	case StatusCompleted:
		t.Logf("[D] ✗ 取消没有挡住付款：status=COMPLETED paymentId=%s。做全额退款清理……", d.PaymentID)
		if r, err := cli.Refund(ctx, RefundRequest{MerchantRefundID: "smoke-cxl-rf-" + stamp, PaymentID: d.PaymentID, Amount: Money{Amount: 100}, Reason: "smoke cleanup"}); err != nil {
			t.Logf("[D] 清理退款失败: %v", err)
		} else {
			t.Logf("[D] 清理退款受理 status=%s", r.Status)
		}
	case StatusCreated:
		t.Logf("[D] 等待期内查单一直是 CREATED，没有收到钱（可能没扫码；实测取消拦不住付款）")
	default:
		t.Logf("[D] 终态 %s", last)
	}

	// ---- E. 取消之后同单号再建 ----
	re, err := cli.CreateCode(ctx, CreateCodeRequest{MerchantPaymentID: payNo, Amount: Money{Amount: 100}, OrderDescription: "smoke after cancel"})
	t.Logf("[E] 取消后同单号再建 → %s", describeCreate(re, err))
	if err == nil {
		q, qerr := cli.GetPaymentDetails(ctx, payNo)
		t.Logf("[E] 再建后查单 status=%s err=%v", statusOf(q), qerr)
		if derr := cli.DeleteCode(ctx, re.CodeID); derr != nil {
			t.Logf("[E] 作废新码失败: %v", derr)
		}
	}

	// ---- F. 等 A 过期，再用同单号建 ----
	if until := time.Until(expAt.Add(5 * time.Second)); until > 0 {
		t.Logf("[F] 等待 %s 让 %s 过期……", until.Round(time.Second), expNo)
		time.Sleep(until)
	}
	q, qerr := cli.GetPaymentDetails(ctx, expNo)
	t.Logf("[F] 过期后查单 status=%s err=%v", statusOf(q), qerr)
	re2, err := cli.CreateCode(ctx, CreateCodeRequest{MerchantPaymentID: expNo, Amount: Money{Amount: 10}, OrderDescription: "smoke after expiry"})
	t.Logf("[F] 过期后同单号再建 → %s", describeCreate(re2, err))
	if err == nil {
		q2, qerr := cli.GetPaymentDetails(ctx, expNo)
		t.Logf("[F] 再建后查单 status=%s err=%v", statusOf(q2), qerr)
		if derr := cli.DeleteCode(ctx, re2.CodeID); derr != nil {
			t.Logf("[F] 作废新码失败: %v", derr)
		}
	}
	t.Logf("========== 语义验证完成 ==========")
}
