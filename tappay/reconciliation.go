package tappay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
)

// 对账记录的种类 transaction_action。对账接口只有这两种记录；注意它是字符串，和操作历史的 Action* 数字码是两套。
const (
	TransactionActionCapture = "CAPTURE" // 请款
	TransactionActionRefund  = "REFUND"  // 退款
)

// MaxReconciliationRecordsPerPage 是对账查询每页条数的上限。
const MaxReconciliationRecordsPerPage = 200

// ReconciliationRequest 对应 POST /tpc/transaction/reconciliation 的请求体。partner_key 由 Client 填。
// 起止时间必填，毫秒时间戳；一次最多查 31 天，超限由 TapPay 返回错误码，这里不拦。
type ReconciliationRequest struct {
	StartTimeMillis int64 `json:"start_time_millis"`
	EndTimeMillis   int64 `json:"end_time_millis"`
	// TransactionActions 用 TransactionAction* 常量；为空时不发送，不按种类过滤。
	TransactionActions []string `json:"transaction_actions,omitempty"`
	// MerchantIDs 为空时不发送，即不按商户过滤。和 QueryRecords 不同，这里不会自动填入构造时的商户号：
	// 同一个 partner_key 下有多个商户时，要只看某个商户请显式传入。
	MerchantIDs    []string `json:"merchant_ids,omitempty"`
	RecordsPerPage int      `json:"records_per_page,omitempty"` // 0 时不发送，用 TapPay 的默认值；最大 200
	Page           int      `json:"page"`                       // 从 0 开始，和 QueryRecords 一致
}

type reconciliationBody struct {
	PartnerKey string `json:"partner_key"`
	ReconciliationRequest
}

// FlexNumber 接收对账记录里的金额：JSON 数字和带引号的数字都接受，保留原文（不经过 float64）。
// null、空字符串、字段缺失都是空值。TapPay 用空字符串表示「没有值」，不能让它使整页解析失败；
// 其余不是数字的内容（"abc"、对象、数组、布尔值）仍然报错。
type FlexNumber string

// UnmarshalJSON 实现 json.Unmarshaler。
func (n *FlexNumber) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*n = ""
		return nil
	}
	text := string(b)
	if b[0] == '"' {
		if err := json.Unmarshal(b, &text); err != nil {
			return err
		}
		if text == "" {
			*n = ""
			return nil
		}
	}
	if _, err := strconv.ParseFloat(text, 64); err != nil {
		return fmt.Errorf("tappay: %q is not a number", text)
	}
	*n = FlexNumber(text)
	return nil
}

// String 返回原文，空值是空字符串。
func (n FlexNumber) String() string { return string(n) }

// Int64 按整数取值；空值或带小数（包括 1200.00）时返回错误。
func (n FlexNumber) Int64() (int64, error) { return strconv.ParseInt(string(n), 10, 64) }

// Float64 按浮点数取值；空值返回错误。
func (n FlexNumber) Float64() (float64, error) { return strconv.ParseFloat(string(n), 64) }

// ReconciliationInstalmentInfo 是对账记录里的分期信息。
type ReconciliationInstalmentInfo struct {
	NumberOfInstalments int `json:"number_of_instalments"` // 期数，不分期为 0
}

// ReconciliationRedeemInfo 是对账记录里的红利折抵信息。
type ReconciliationRedeemInfo struct {
	// OffsetAmount 折抵金额，单位同 TradeAmount。沙盒实测返回的是字符串（"0"），所以用 FlexString：
	// 字符串、数字、空串、null 都接受，不会因为这个次要字段让整页解析失败。
	OffsetAmount FlexString `json:"offset_amount"`
}

// ReconciliationData 是对账查询返回的一行：一次请款或一次退款，同一笔交易可以有多行（一次请款加若干次退款）。
// 字段按 2026-12-23 沙盒实测到的列出，没列出的字段忽略。
//
// 金额字段用 FlexNumber 接收：整数（1200）、小数（1200.00）、带引号的数字（"1200"）都能解析，保留原文、不经过 float64。
// 这里不做单位换算，调用方用 Int64()、Float64() 或自己的十进制库取值；字段缺失、为 null 或为空字符串时是空字符串。
type ReconciliationData struct {
	RecTradeID        string `json:"rec_trade_id"`
	MerchantID        string `json:"merchant_id"`
	OrderNumber       string `json:"order_number"` // 扣款时我们传的订单号
	BankTransactionID string `json:"bank_transaction_id"`
	TransactionAction string `json:"transaction_action"` // 用 TransactionAction* 常量比较
	// TransactionResult 为 false 的是失败的请款或退款，它们也会出现在列表里。
	TransactionResult bool `json:"transaction_result"`
	// TradeAmount 是这一行的金额，单位是元（主币单位），不是最小单位：新台币 1200 元就是 1200。
	TradeAmount FlexNumber `json:"trade_amount"`
	AuthAmount  FlexNumber `json:"auth_amount"` // 授权金额，单位同 TradeAmount
	TipAmount   FlexNumber `json:"tip_amount"`  // 小费，单位同 TradeAmount
	Currency    string     `json:"currency"`
	// Millis 是这一行发生的时间（毫秒）。沙盒实测：请款行是收单银行批量请款的时间，不是付款时间；
	// 退款行是调退款接口的时间，和操作历史里那条退款的 millis 相同。
	Millis                int64                        `json:"millis"`
	AuthMillis            int64                        `json:"auth_millis"` // 授权（付款）时间
	BankTransactionMillis int64                        `json:"bank_transaction_millis"`
	AuthCode              string                       `json:"auth_code"`
	Acquirer              string                       `json:"acquirer"`       // 收单银行
	PaymentMethod         string                       `json:"payment_method"` // 例如 direct_pay
	PartialCardNumber     string                       `json:"partial_card_number"`
	CardType              FlexString                   `json:"card_type"` // 卡别代码（沙盒返回数字）
	InstalmentInfo        ReconciliationInstalmentInfo `json:"instalment_info"`
	RedeemInfo            ReconciliationRedeemInfo     `json:"redeem_info"`
	IsKYCVerified         FlexString                   `json:"is_kyc_verified"` // 沙盒返回布尔值，原文是 "true" / "false"；次要字段，宽松接收
	MerchantDescription   string                       `json:"merchant_description"`
	StoreID               FlexString                   `json:"store_id"`
	StoreName             FlexString                   `json:"store_name"`
	// PayInfo 是支付方式的附加信息，内容随支付方式不同，原样保留不解析。
	PayInfo json.RawMessage `json:"pay_info"`
}

// ReconciliationResponse 是对账查询响应。Status 为 StatusSuccess 或 StatusNoMoreRecords 都是正常结果，
// 后者表示列表到底了，这时 ReconciliationDatas 仍可能有内容；其余值是查询失败的错误码，不能当成到底。
type ReconciliationResponse struct {
	Status               int                  `json:"status"`
	Msg                  string               `json:"msg"`
	Page                 int                  `json:"page"`
	TotalPageCount       int                  `json:"total_page_count"`
	NumberOfTransactions int                  `json:"number_of_transactions"`
	RecordsPerPage       int                  `json:"records_per_page"` // TapPay 实际采用的每页条数
	ReconciliationDatas  []ReconciliationData `json:"reconciliation_datas"`
}

// Reconciliation 对账查询（POST /tpc/transaction/reconciliation），只查一页。
// 返回码非 0 时 error 为 nil，返回码在 resp.Status（注意 2 不是错误）。
//
// 不提供翻页合并的版本：同一笔交易可以有多行，不能像 QueryAllRecords 那样按 rec_trade_id 去重，翻页由调用方做。
func (c *Client) Reconciliation(ctx context.Context, req ReconciliationRequest) (*ReconciliationResponse, error) {
	if req.StartTimeMillis <= 0 || req.EndTimeMillis <= 0 {
		return nil, fmt.Errorf("%w: reconciliation requires start_time_millis and end_time_millis", ErrInvalidRequest)
	}
	if req.EndTimeMillis < req.StartTimeMillis {
		return nil, fmt.Errorf("%w: reconciliation end_time_millis is before start_time_millis", ErrInvalidRequest)
	}
	if req.RecordsPerPage < 0 || req.RecordsPerPage > MaxReconciliationRecordsPerPage {
		return nil, fmt.Errorf("%w: reconciliation records_per_page must be between 0 and %d", ErrInvalidRequest, MaxReconciliationRecordsPerPage)
	}
	if req.Page < 0 {
		return nil, fmt.Errorf("%w: reconciliation page must not be negative", ErrInvalidRequest)
	}
	var resp ReconciliationResponse
	if err := c.post(ctx, PathReconciliation, reconciliationBody{PartnerKey: c.partnerKey, ReconciliationRequest: req}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}
