package paypay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// 退款状态值。
const (
	RefundStatusCreated  = "CREATED"  // 已受理，PayPay 异步处理中（官方：最终一定变成 REFUNDED）
	RefundStatusRefunded = "REFUNDED" // 已退款
)

// RefundAccepted 判断退款响应状态是否算受理成功：CREATED 与 REFUNDED 都算。
func RefundAccepted(status string) bool {
	return status == RefundStatusCreated || status == RefundStatusRefunded
}

// ErrPaymentIDRequired 表示退款请求缺少 PayPay 交易号（paymentId）。
// 注意退款要用 PayPay 的 paymentId（查单响应里的 paymentId），不是商户付款单号。
var ErrPaymentIDRequired = errors.New("paypay: refund requires paymentId")

// codeMultipleRefundRejected 是「多次退款」功能未开通时第二次退款的错误码（HTTP 403）。
const codeMultipleRefundRejected = "MERCHANT_MULTIPLE_REFUND_REJECTED"

// IsMultipleRefundRejected 判断错误是否为「多次退款未开通」。
// 同一笔付款要退第二次，必须先向 PayPay 申请开通多次退款（上限 50 次）。
func IsMultipleRefundRejected(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Code == codeMultipleRefundRejected
}

// RefundRequest 对应 POST /v2/refunds 的请求体。
type RefundRequest struct {
	MerchantRefundID string `json:"merchantRefundId"` // 商户退款单号，每次退款唯一（幂等键），≤64
	PaymentID        string `json:"paymentId"`        // PayPay 交易号（不是 merchantPaymentId）
	Amount           Money  `json:"amount"`           // 退款金额；Currency 留空填 JPY；部分退款填部分金额
	Reason           string `json:"reason,omitempty"` // ≤255，不展示给用户
	RequestedAt      int64  `json:"requestedAt"`      // Unix 秒；留 0 填当前时间
}

// RefundResponse 是退款 / 查退款响应；PaymentDetails.Refunds 里也用它。
type RefundResponse struct {
	Status           string `json:"status"` // RefundStatusCreated 或 RefundStatusRefunded，两者都算受理成功
	AcceptedAt       int64  `json:"acceptedAt"`
	MerchantRefundID string `json:"merchantRefundId"`
	PaymentID        string `json:"paymentId"`
	Amount           Money  `json:"amount"`
	RequestedAt      int64  `json:"requestedAt"`
	Reason           string `json:"reason"`
	AssumeMerchant   string `json:"assumeMerchant"`
}

// Refund 发起退款（POST /v2/refunds，官方超时 30 秒）。
// 规则：付款成功起 365 天内可退；支持部分退款；同一笔付款最多退 50 次，且多次退款需先向 PayPay 开通。
// 退款是异步的：返回 CREATED 或 REFUNDED 都算受理成功，最终状态用 GetRefundDetails 查。
func (c *Client) Refund(ctx context.Context, in RefundRequest) (*RefundResponse, error) {
	if in.PaymentID == "" {
		return nil, fmt.Errorf("%w: merchantRefundId=%s", ErrPaymentIDRequired, in.MerchantRefundID)
	}
	if in.Amount.Currency == "" {
		in.Amount.Currency = CurrencyJPY
	}
	if in.Amount.Currency != CurrencyJPY {
		return nil, fmt.Errorf("%w: got %q", ErrCurrencyNotJPY, in.Amount.Currency)
	}
	if in.RequestedAt == 0 {
		in.RequestedAt = time.Now().Unix()
	}
	var out RefundResponse
	if err := c.do(ctx, http.MethodPost, "/v2/refunds", nil, in, &out, 30*time.Second); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetRefundDetails 查退款状态（GET /v2/refunds/{merchantRefundId}?paymentId=...，官方超时 15 秒）。
// 文档把 paymentId 查询参数标为必填；查询串不参与签名。
func (c *Client) GetRefundDetails(ctx context.Context, merchantRefundID, paymentID string) (*RefundResponse, error) {
	q := url.Values{}
	q.Set("paymentId", paymentID)
	var out RefundResponse
	path := "/v2/refunds/" + url.PathEscape(merchantRefundID)
	if err := c.do(ctx, http.MethodGet, path, q, nil, &out, 15*time.Second); err != nil {
		return nil, err
	}
	return &out, nil
}
