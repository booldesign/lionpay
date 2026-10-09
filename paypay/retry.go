package paypay

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"time"
)

// backoffBase 是指数退避的起始延迟；测试可改小。
var backoffBase = 500 * time.Millisecond

const backoffMax = 8 * time.Second

// WithBackoff 指数退避重试：延迟从 backoffBase（0.5 秒）起每次翻倍、上限 8 秒、每次加随机抖动，
// 最多执行 maxAttempts 次。只对 IsRetryable 为真的错误重试；ctx 结束返回 ctx.Err()。
func WithBackoff(ctx context.Context, maxAttempts int, fn func() error) error {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	delay := backoffBase
	for attempt := 1; ; attempt++ {
		err := fn()
		if err == nil || !IsRetryable(err) || attempt >= maxAttempts {
			return err
		}
		jitter := time.Duration(rand.Int63n(int64(delay/2) + 1))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay + jitter):
		}
		if delay < backoffMax {
			delay *= 2
		}
	}
}

var (
	// ErrAlreadyPaid：回查发现这笔已经付款成功，不要再创建、不要换单号。
	ErrAlreadyPaid = errors.New("paypay: payment already completed")
	// ErrNeedNewMerchantPaymentID：回查发现这笔已 FAILED，同一单号不能再用，换新单号重试。
	ErrNeedNewMerchantPaymentID = errors.New("paypay: payment failed, retry with a new merchantPaymentId")
)

// CreateCodeWithRecovery 创建付款码，对失败「先回查再决定」而不是盲目重试：
//   - 429 / 5xx：退避后用同一个 merchantPaymentId 重试（PayPay 对同单号返回上一次结果，幂等）；
//   - 网络错误 / 超时（状态未知）：先查单。已 COMPLETED → ErrAlreadyPaid；已 FAILED → ErrNeedNewMerchantPaymentID；
//     查不到或仍是 CREATED → 用同一单号重试是安全的；
//   - 其他 4xx：直接返回，不重试。
//
// 最多尝试 3 次。
func (c *Client) CreateCodeWithRecovery(ctx context.Context, in CreateCodeRequest) (*CreateCodeResponse, error) {
	var out *CreateCodeResponse
	err := WithBackoff(ctx, 3, func() error {
		res, err := c.CreateCode(ctx, in)
		if err == nil {
			out = res
			return nil
		}
		var te *TransportError
		if !errors.As(err, &te) {
			return err // APIError：429/5xx 由 WithBackoff 决定是否重试，其余直接返回
		}
		d, qerr := c.GetPaymentDetails(ctx, in.MerchantPaymentID)
		switch {
		case qerr == nil && d.Status == StatusCompleted:
			return fmt.Errorf("%w: %s", ErrAlreadyPaid, in.MerchantPaymentID)
		case qerr == nil && d.Status == StatusFailed:
			return fmt.Errorf("%w: %s", ErrNeedNewMerchantPaymentID, in.MerchantPaymentID)
		default:
			return err // 仍是 TransportError → 可重试，同单号
		}
	})
	return out, err
}
