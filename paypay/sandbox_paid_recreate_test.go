//go:build sandbox

package paypay

// 沙盒语义验证（第四轮）：付款完成、未退款的单号再建码会怎样，会不会盖掉已完成的付款。
//
//	# 先导出 PAYMENT_PAYPAY_API_KEY / PAYMENT_PAYPAY_API_SECRET / PAYMENT_PAYPAY_MERCHANT_ID，并设 PAYMENT_PAYPAY_SANDBOX=true
//	  PAYPAY_SMOKE_OPEN=1 go test -tags sandbox -run TestSandboxPaidThenRecreate -v -timeout 10m ./paypay/

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSandboxPaidThenRecreate(t *testing.T) {
	cli := smokeClient(t)
	ctx := context.Background()
	stamp := time.Now().Format("20060102-150405")
	payNo := "smoke-paid-" + stamp

	code, err := cli.CreateCode(ctx, CreateCodeRequest{MerchantPaymentID: payNo, Amount: Money{Amount: 100}, OrderDescription: "smoke paid-then-recreate"})
	if err != nil {
		t.Fatalf("[1] 创建付款码失败: %v", err)
	}
	expiry := time.Unix(code.ExpiryDate, 0)
	t.Logf("[1] 付款码 %s codeId=%s 过期=%s", payNo, code.CodeID, expiry.Format(time.RFC3339))
	t.Logf("========== 请扫码正常付款 100 日元（这次要付成）==========")
	t.Logf("付款链接 : %s", code.URL)
	openInBrowser(t, code.URL)

	paid, err := pollUntilFinal(ctx, cli, payNo, 4*time.Second, expiry.Add(8*time.Second))
	if err != nil {
		if errors.Is(err, errPollTimeout) {
			t.Fatalf("[2] 等待付款超时，最后状态 %s，请重跑", statusOf(paid))
		}
		t.Fatalf("[2] 查单失败: %v", err)
	}
	if paid.Status != StatusCompleted {
		t.Fatalf("[2] 付款没有成功（%s）", paid.Status)
	}
	t.Logf("[2] 已付款 status=%s paymentId=%s（不退款，直接往下）", paid.Status, paid.PaymentID)

	re, err := cli.CreateCode(ctx, CreateCodeRequest{MerchantPaymentID: payNo, Amount: Money{Amount: 100}, OrderDescription: "smoke after paid"})
	t.Logf("[3] 已付款、未退款的单号再建 → %s", describeCreate(re, err))

	q, qerr := cli.GetPaymentDetails(ctx, payNo)
	if qerr != nil {
		t.Logf("[4] 再建后查单失败: %v", qerr)
	} else {
		t.Logf("[4] 再建后查单 status=%s paymentId=%s（与已付款那笔相同=%v）", q.Status, q.PaymentID, q.PaymentID == paid.PaymentID)
	}

	if err == nil {
		if derr := cli.DeleteCode(ctx, re.CodeID); derr != nil {
			t.Logf("[5] 作废新码失败: %v", derr)
		} else {
			q2, qerr := cli.GetPaymentDetails(ctx, payNo)
			if qerr != nil {
				t.Logf("[5] 作废新码后查单失败: %v", qerr)
			} else {
				t.Logf("[5] 作废新码后查单 status=%s paymentId=%s（已付款那笔回来了=%v）", q2.Status, q2.PaymentID, q2.PaymentID == paid.PaymentID)
			}
		}
	}

	if r, err := cli.Refund(ctx, RefundRequest{MerchantRefundID: "smoke-paid-rf-" + stamp, PaymentID: paid.PaymentID, Amount: Money{Amount: 100}, Reason: "smoke cleanup"}); err != nil {
		t.Logf("[6] 清理退款失败: %v", err)
	} else {
		t.Logf("[6] 清理退款受理 status=%s", r.Status)
	}
	t.Logf("========== 已付款再建验证完成 ==========")
}
