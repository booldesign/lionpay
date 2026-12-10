package tappay

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// 交易状态 record_status（官方枚举）。这里只给出常量，怎么归类由调用方决定。
const (
	RecordStatusError           = -1 // 交易错误
	RecordStatusAuth            = 0  // 银行已授权，还没请款
	RecordStatusOK              = 1  // 交易完成（已请款）
	RecordStatusPartialRefunded = 2  // 部分退款
	RecordStatusRefunded        = 3  // 全额退款
	RecordStatusPending         = 4  // 待付款（3D 验证没完成）
	RecordStatusCancel          = 5  // 已取消
)

// 操作历史 action（官方枚举，没有 2）。注意它和 record_status 是两套码。
const (
	ActionAuth         = 0 // 授权
	ActionCapture      = 1 // 请款
	ActionRefund       = 3 // 退款
	ActionPending      = 4 // 待付款
	ActionCancel       = 5 // 取消
	ActionCancelRefund = 6 // 取消退款
)

// MaxRecordsPerPage 是交易查询每页条数的上限（默认 50）。
const MaxRecordsPerPage = 200

// TimeRange 是交易查询的时间范围，毫秒时间戳。官方要求跨度不超过 90 天（超限报 822）。
type TimeRange struct {
	StartTime int64 `json:"start_time"`
	EndTime   int64 `json:"end_time"`
}

// TimeRangeOf 用两个时刻构造 TimeRange。
func TimeRangeOf(start, end time.Time) TimeRange {
	return TimeRange{StartTime: start.UnixMilli(), EndTime: end.UnixMilli()}
}

// AmountRange 是金额过滤条件。
type AmountRange struct {
	UpperLimit int64 `json:"upper_limit"`
	LowerLimit int64 `json:"lower_limit"`
}

// RecordFilters 是交易查询的过滤条件。Time 实际必填。
type RecordFilters struct {
	Time              TimeRange `json:"time"`
	RecTradeID        string    `json:"rec_trade_id,omitempty"`
	OrderNumber       string    `json:"order_number,omitempty"` // 精确匹配还是模糊匹配，官方没写
	BankTransactionID string    `json:"bank_transaction_id,omitempty"`
	// MerchantID 为 nil 时 Client 填入构造时的商户号（同一个 partner_key 下可能有多个商户，避免查到别的商户的交易）。
	MerchantID   []string     `json:"merchant_id,omitempty"`
	RecordStatus *int         `json:"record_status,omitempty"` // 用 RecordStatus* 常量；nil 表示不过滤
	Amount       *AmountRange `json:"amount,omitempty"`
}

// OrderBy 是交易查询的排序。Attribute 取 "time"（默认）或 "amount"。
type OrderBy struct {
	Attribute    string `json:"attribute"`
	IsDescending bool   `json:"is_descending"`
}

// QueryRecordsRequest 对应 POST /tpc/transaction/query 的请求体。partner_key 由 Client 填。
type QueryRecordsRequest struct {
	RecordsPerPage int           `json:"records_per_page,omitempty"` // 0 时不发送，TapPay 默认 50；最大 200
	Page           int           `json:"page"`                       // 从 0 开始
	Filters        RecordFilters `json:"filters"`
	OrderBy        *OrderBy      `json:"order_by,omitempty"`
}

type queryRecordsBody struct {
	PartnerKey string `json:"partner_key"`
	QueryRecordsRequest
}

// TradeRecord 是交易查询返回的一笔交易。持卡人信息（cardholder）故意不解析。
type TradeRecord struct {
	RecTradeID        string     `json:"rec_trade_id"`
	MerchantID        string     `json:"merchant_id"`
	OrderNumber       string     `json:"order_number"`
	BankTransactionID string     `json:"bank_transaction_id"`
	BankOrderNumber   string     `json:"bank_order_number"`
	RecordStatus      int        `json:"record_status"`   // 用 RecordStatus* 常量比较
	Amount            int64      `json:"amount"`          // 会随退款减少
	OriginalAmount    int64      `json:"original_amount"` // 原金额，不变
	RefundedAmount    int64      `json:"refunded_amount"` // 已退金额（官方说有滞后）
	Currency          string     `json:"currency"`
	IsCaptured        bool       `json:"is_captured"`
	CapMillis         int64      `json:"cap_millis"` // 请款时间
	Time              int64      `json:"time"`       // 交易建立时间（毫秒）
	PaymentMethod     string     `json:"payment_method"`
	ThreeDomainSecure bool       `json:"three_domain_secure"`
	AuthCode          string     `json:"auth_code"`
	Details           string     `json:"details"`
	CardInfo          CardInfo   `json:"card_info"`
	BankResultCode    FlexString `json:"bank_result_code"`
	BankResultMsg     string     `json:"bank_result_msg"`

	// TransactionCompleteMillis 是交易完成时间（毫秒）。走 3D 验证的交易是验证通过、授权完成的时间，
	// 比 Time 晚出验证所花的时间；还没完成的交易为 0。沙盒实测（2026-12-09）：
	// 当场成功、没走验证页的交易也可能是 0，取付款时间时要退回 Time。
	TransactionCompleteMillis int64 `json:"transaction_complete_millis"`
}

// QueryRecordsResponse 是交易查询响应。Status 为 StatusSuccess 或 StatusNoMoreRecords 都是正常结果，
// 后者表示当前条件下没有更多记录，这时 TradeRecords 仍可能有内容；其余值是查询失败的错误码。
type QueryRecordsResponse struct {
	Status               int           `json:"status"`
	Msg                  string        `json:"msg"`
	RecordsPerPage       int           `json:"records_per_page"`
	Page                 int           `json:"page"`
	TotalPageCount       int           `json:"total_page_count"`
	NumberOfTransactions int           `json:"number_of_transactions"`
	TradeRecords         []TradeRecord `json:"trade_records"`
}

// QueryRecords 交易查询（POST /tpc/transaction/query），只查一页。
// 返回码非 0 时 error 为 nil，返回码在 resp.Status（注意 2 不是错误）。
func (c *Client) QueryRecords(ctx context.Context, req QueryRecordsRequest) (*QueryRecordsResponse, error) {
	if req.Filters.Time.StartTime <= 0 || req.Filters.Time.EndTime <= 0 {
		return nil, fmt.Errorf("%w: query requires filters.time start_time and end_time", ErrInvalidRequest)
	}
	if req.Filters.MerchantID == nil && c.merchantID != "" {
		req.Filters.MerchantID = []string{c.merchantID}
	}
	var resp QueryRecordsResponse
	if err := c.post(ctx, PathRecord, queryRecordsBody{PartnerKey: c.partnerKey, QueryRecordsRequest: req}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ErrTooManyPages 表示 QueryAllRecords 翻到 maxPages 页仍没有翻完。
var ErrTooManyPages = errors.New("tappay: query records exceeded max pages")

// MaxQueryPages 是 QueryAllRecords 最多翻的页数（硬上限）。maxPages <= 0 或大于它时按它算，防止对端不停返回新页时无限循环。
const MaxQueryPages = 1000

// QueryAllRecords 从 req.Page 开始逐页调用 QueryRecords，直到翻完，把各页记录合并返回。
//
// 翻完的判定：某页 status 为 StatusNoMoreRecords，或该页没有记录，或已到 total_page_count。
// 不用「本页条数少于每页条数」判断，以免 TapPay 实际每页条数小于请求值时漏页。
//
// 返回的 resp 是最后一页的响应，TradeRecords 换成合并后的全部记录：
//   - resp.Status 为 StatusSuccess 或 StatusNoMoreRecords：翻完了；
//   - 其余值：某一页查询失败，resp.Page 是失败的那一页，记录不完整，调用方应按查询失败处理。
//
// 合并时按 rec_trade_id 去重，保留第一次出现的那条（翻页期间有新交易进来、记录整体后移时会重复）；
// rec_trade_id 为空的记录不去重。
//
// 网络或 HTTP 错误原样返回（三种错误之一）；翻了 maxPages 页还没完返回 ErrTooManyPages。
// maxPages <= 0 或大于 MaxQueryPages 时按 MaxQueryPages 算。
func (c *Client) QueryAllRecords(ctx context.Context, req QueryRecordsRequest, maxPages int) (*QueryRecordsResponse, error) {
	if maxPages <= 0 || maxPages > MaxQueryPages {
		maxPages = MaxQueryPages
	}
	var all []TradeRecord
	seen := make(map[string]bool)
	for n := 0; n < maxPages; n++ {
		resp, err := c.QueryRecords(ctx, req)
		if err != nil {
			return nil, err
		}
		for _, r := range resp.TradeRecords {
			if r.RecTradeID != "" {
				if seen[r.RecTradeID] {
					continue
				}
				seen[r.RecTradeID] = true
			}
			all = append(all, r)
		}
		if resp.Status != StatusSuccess {
			resp.TradeRecords = all
			return resp, nil
		}
		if len(resp.TradeRecords) == 0 || (resp.TotalPageCount > 0 && req.Page+1 >= resp.TotalPageCount) {
			resp.TradeRecords = all
			return resp, nil
		}
		req.Page++
	}
	return nil, fmt.Errorf("%w (%d)", ErrTooManyPages, maxPages)
}

// TradeHistoryRequest 对应 POST /tpc/transaction/trade-history 的请求体。partner_key 由 Client 填。
type TradeHistoryRequest struct {
	RecTradeID string `json:"rec_trade_id"`
}

type tradeHistoryBody struct {
	PartnerKey string `json:"partner_key"`
	TradeHistoryRequest
}

// TradeHistoryEntry 是一笔交易的一步操作。
type TradeHistoryEntry struct {
	Action                int        `json:"action"` // 用 Action* 常量比较
	Amount                int64      `json:"amount"`
	Millis                int64      `json:"millis"` // 这一步发生的时间
	Success               bool       `json:"success"`
	IsPending             bool       `json:"is_pending"`     // 退款还没完成时为真
	RefundID              string     `json:"refund_id"`      // 退款、取消退款的步骤才有
	BankRefundID          string     `json:"bank_refund_id"` // 退款时我们传的退款号
	BankTransactionMillis int64      `json:"bank_transaction_millis"`
	BankResultCode        FlexString `json:"bank_result_code"`
	BankResultMsg         string     `json:"bank_result_msg"`
}

// TradeHistoryResponse 是操作历史响应。
type TradeHistoryResponse struct {
	Status       int                 `json:"status"`
	Msg          string              `json:"msg"`
	RecTradeID   string              `json:"rec_trade_id"`
	Currency     FlexString          `json:"currency"` // 文档写 int（ISO 4217 数字码），示例返回字符串
	TradeHistory []TradeHistoryEntry `json:"trade_history"`
}

// TradeHistory 查一笔交易的操作历史（POST /tpc/transaction/trade-history），查退款结果用它。
// 返回码非 0 时 error 为 nil，返回码在 resp.Status。
func (c *Client) TradeHistory(ctx context.Context, req TradeHistoryRequest) (*TradeHistoryResponse, error) {
	if req.RecTradeID == "" {
		return nil, fmt.Errorf("%w: trade-history requires rec_trade_id", ErrInvalidRequest)
	}
	var resp TradeHistoryResponse
	if err := c.post(ctx, PathTradeHistory, tradeHistoryBody{PartnerKey: c.partnerKey, TradeHistoryRequest: req}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}
