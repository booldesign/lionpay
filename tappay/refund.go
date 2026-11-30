package tappay

import (
	"context"
	"fmt"
)

// RefundRequest 对应 POST /tpc/transaction/refund 的请求体。partner_key 由 Client 填。
type RefundRequest struct {
	RecTradeID string `json:"rec_trade_id"` // 要退的那笔交易
	// Amount 为 nil 时不发送金额字段，即全额退款（请款前只能全额退，官方建议全额退不传金额）；
	// 部分退款时填要退的金额，单位同扣款（新台币整数元）。
	Amount *int64 `json:"amount,omitempty"`
	// BankRefundID 是我们自己的退款号：最长 20 位、字母数字、不能重复。只有部分收单银行会转给银行；
	// TapPay 没有承诺它能防止重复退款。
	BankRefundID string `json:"bank_refund_id,omitempty"`
}

type refundBody struct {
	PartnerKey string `json:"partner_key"`
	RefundRequest
}

// RefundResponse 是退款响应。Status 为 0 只代表 TapPay 受理、当天会送给银行，不代表退款已成功，
// 结果要用 TradeHistory 确认。
type RefundResponse struct {
	Status                int        `json:"status"`
	Msg                   string     `json:"msg"`
	RefundID              string     `json:"refund_id"` // TapPay 的退款编号
	RefundAmount          int64      `json:"refund_amount"`
	IsCaptured            bool       `json:"is_captured"` // 退款时这笔交易是否已请款
	Currency              string     `json:"currency"`
	BankRefundOrderNumber string     `json:"bank_refund_order_number"` // 收单银行的退款单号（支持的银行才有）
	BankResultCode        FlexString `json:"bank_result_code"`
	BankResultMsg         string     `json:"bank_result_msg"`
}

// Refund 发起退款（POST /tpc/transaction/refund）。
// 返回码非 0 时 error 为 nil，返回码在 resp.Status；本方法不重试。
func (c *Client) Refund(ctx context.Context, req RefundRequest) (*RefundResponse, error) {
	if req.RecTradeID == "" {
		return nil, fmt.Errorf("%w: refund requires rec_trade_id", ErrInvalidRequest)
	}
	var resp RefundResponse
	if err := c.post(ctx, PathRefund, refundBody{PartnerKey: c.partnerKey, RefundRequest: req}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}
