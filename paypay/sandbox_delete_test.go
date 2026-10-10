//go:build sandbox

package paypay

// 沙盒语义验证（第三轮）：作废（DeleteCode）后的码还能不能付、作废后同单号能否再建。
//
//	# 先导出 PAYMENT_PAYPAY_API_KEY / PAYMENT_PAYPAY_API_SECRET / PAYMENT_PAYPAY_MERCHANT_ID，并设 PAYMENT_PAYPAY_SANDBOX=true
//	  PAYPAY_SMOKE_OPEN=1 go test -tags sandbox -run TestSandboxDeleteThenPay -v -timeout 10m ./paypay/

import (
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestSandboxDeleteThenPay(t *testing.T) {
	cli := smokeClient(t)
	ctx := context.Background()
	stamp := time.Now().Format("20060102-150405")
	wait := 90 * time.Second
	if v, err := strconv.Atoi(os.Getenv("PAYPAY_SMOKE_WAIT_SECONDS")); err == nil && v > 0 {
		wait = time.Duration(v) * time.Second
	}

	payNo := "smoke-del-" + stamp
	code, err := cli.CreateCode(ctx, CreateCodeRequest{MerchantPaymentID: payNo, Amount: Money{Amount: 100}, OrderDescription: "smoke delete-then-pay"})
	if err != nil {
		t.Fatalf("[1] 创建付款码失败: %v", err)
	}
	t.Logf("[1] 付款码 %s codeId=%s 过期=%s", payNo, code.CodeID, time.Unix(code.ExpiryDate, 0).Format(time.RFC3339))

	if err := cli.DeleteCode(ctx, code.CodeID); err != nil {
		t.Fatalf("[2] 作废失败: %v", err)
	}
	d, qerr := cli.GetPaymentDetails(ctx, payNo)
	t.Logf("[2] 作废后查单 status=%s err=%v", statusOf(d), qerr)

	t.Logf("========== 请现在扫码尝试付款（预期 App 提示无效/失败）==========")
	t.Logf("付款链接 : %s", code.URL)
	t.Logf("等待 %s，期间每 4 秒查一次单……", wait)
	openInBrowser(t, code.URL)
	deadline := time.Now().Add(wait)
	last := "<nil>"
	for time.Now().Before(deadline) {
		time.Sleep(4 * time.Second)
		q, err := cli.GetPaymentDetails(ctx, payNo)
		if err != nil {
			if isAPIErr(err, "DYNAMIC_QR_PAYMENT_NOT_FOUND") {
				continue // 作废后查无此单是预期
			}
			t.Logf("[3] 查单失败（继续等）: %v", err)
			continue
		}
		if q.Status != last {
			t.Logf("[3] 状态变化 %s → %s", last, q.Status)
			last = q.Status
		}
		if q.Status == StatusCompleted {
			t.Logf("[3] ✗ 作废没有挡住付款：paymentId=%s。做全额退款清理……", q.PaymentID)
			if r, err := cli.Refund(ctx, RefundRequest{MerchantRefundID: "smoke-del-rf-" + stamp, PaymentID: q.PaymentID, Amount: Money{Amount: 100}, Reason: "smoke cleanup"}); err != nil {
				t.Logf("[3] 清理退款失败: %v", err)
			} else {
				t.Logf("[3] 清理退款受理 status=%s", r.Status)
			}
			break
		}
	}
	if last == "<nil>" {
		t.Logf("[3] 等待期内查单一直是「查无此单」，没有收到钱。以 App 上的提示为准（预期：无效/失败）")
	}

	re, err := cli.CreateCode(ctx, CreateCodeRequest{MerchantPaymentID: payNo, Amount: Money{Amount: 100}, OrderDescription: "smoke after delete"})
	t.Logf("[4] 作废后同单号再建 → %s", describeCreate(re, err))
	if err == nil {
		q, qerr := cli.GetPaymentDetails(ctx, payNo)
		t.Logf("[4] 再建后查单 status=%s err=%v", statusOf(q), qerr)
		if derr := cli.DeleteCode(ctx, re.CodeID); derr != nil {
			t.Logf("[4] 作废新码失败: %v", derr)
		}
	}
	t.Logf("========== 作废验证完成 ==========")
}

func isAPIErr(err error, code string) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Code == code
}
