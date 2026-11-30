package tappay

import (
	"context"
	"encoding/json"
	"fmt"
)

// CurrencyTWD 是新台币。新台币金额按整数「元」传（1 元 = 1）。
const CurrencyTWD = "TWD"

// Cardholder 是持卡人信息（扣款必填）。官方限长：phone_number 16、name 40、email 40，超长会被拒（519～521），不会自动截断。
// zip_code、address、national_id 非必填，但官方要求带上键，所以这三个字段没有 omitempty，空值发空串。
type Cardholder struct {
	PhoneNumber            string `json:"phone_number"`                        // 国际格式，例如 +886912345678
	PhoneNumberCountryCode string `json:"phone_number_country_code,omitempty"` // 不带加号；留空时 TapPay 默认 886，非台湾手机必须传
	Name                   string `json:"name"`
	Email                  string `json:"email"`
	ZipCode                string `json:"zip_code"`
	Address                string `json:"address"`
	NationalID             string `json:"national_id"`
}

// ResultURL 是 3D 验证的回跳与通知地址。都必须 https、最长 500 位；通知地址只支持 443 端口。
type ResultURL struct {
	FrontendRedirectURL string `json:"frontend_redirect_url"`
	BackendNotifyURL    string `json:"backend_notify_url"`
	GoBackURL           string `json:"go_back_url,omitempty"` // 验证页出错时「返回」按钮的去向，官方强烈建议传
}

// PayByPrimeRequest 对应 POST /tpc/payment/pay-by-prime 的请求体。
// partner_key 与 merchant_id 由 Client 填，不在这里传。
type PayByPrimeRequest struct {
	Prime             string     `json:"prime"`                         // 前端 SDK 取得的一次性凭证，90 秒有效、只能用一次
	Amount            int64      `json:"amount"`                        // 新台币填整数元；外币乘 100
	Currency          string     `json:"currency,omitempty"`            // 留空时 Client 填 TWD
	OrderNumber       string     `json:"order_number,omitempty"`        // 可以重复；按不超过 49 位处理
	BankTransactionID string     `json:"bank_transaction_id,omitempty"` // 账号内唯一，大写字母加数字；各收单银行限长不同
	Details           string     `json:"details,omitempty"`             // 交易明细，部分收单银行必填
	Cardholder        Cardholder `json:"cardholder"`
	ThreeDomainSecure bool       `json:"three_domain_secure"`
	ResultURL         *ResultURL `json:"result_url,omitempty"` // 走 3D 时必填
	// DelayCaptureInDays：0（默认）当天自动请款；1～7 延后请款；-1 手动请款。0 时不发送，等同默认。
	DelayCaptureInDays int `json:"delay_capture_in_days,omitempty"`
}

// payByPrimeBody 是实际发出的请求体：在调用方请求之上补上 Client 持有的 partner_key、merchant_id。
type payByPrimeBody struct {
	PartnerKey string `json:"partner_key"`
	MerchantID string `json:"merchant_id"`
	PayByPrimeRequest
}

// PayByPrimeResponse 是扣款响应。Status 原样返回，0 也不等于付款成功：
// 带 PaymentURL 表示顾客还要去 3D 验证页；不带时要用查询接口确认。
type PayByPrimeResponse struct {
	Status                int        `json:"status"`
	Msg                   string     `json:"msg"`
	RecTradeID            string     `json:"rec_trade_id"`
	BankTransactionID     string     `json:"bank_transaction_id"`
	BankOrderNumber       string     `json:"bank_order_number"`
	AuthCode              string     `json:"auth_code"`
	Amount                int64      `json:"amount"`
	Currency              string     `json:"currency"`
	OrderNumber           string     `json:"order_number"`
	Acquirer              string     `json:"acquirer"` // 收单银行
	CardInfo              CardInfo   `json:"card_info"`
	CardIdentifier        string     `json:"card_identifier"`
	TransactionTimeMillis int64      `json:"transaction_time_millis"`
	BankResultCode        FlexString `json:"bank_result_code"`
	BankResultMsg         string     `json:"bank_result_msg"`
	PaymentURL            string     `json:"payment_url"` // 3D 验证页地址
	// TransactionMethodDetails 说明这笔是走了 3D 验证还是免验证（例如 FRICTIONLESS）。
	// 官方没有给出完整结构，原样保留 JSON。
	TransactionMethodDetails json.RawMessage `json:"transaction_method_details,omitempty"`
}

// PayByPrime 用一次性凭证扣款（POST /tpc/payment/pay-by-prime）。
// 只有网络与 HTTP 层失败才返回 error（*NotConnectedError / *OutcomeUnknownError / *HTTPError）；
// TapPay 返回码非 0 时 error 为 nil，返回码在 resp.Status。
// 扣款没有幂等键，本方法不重试；超时请用 ctx 控制（官方建议 30 秒）。
func (c *Client) PayByPrime(ctx context.Context, req PayByPrimeRequest) (*PayByPrimeResponse, error) {
	if req.Prime == "" {
		return nil, fmt.Errorf("%w: pay-by-prime requires prime", ErrInvalidRequest)
	}
	if req.Currency == "" {
		req.Currency = CurrencyTWD
	}
	body := payByPrimeBody{PartnerKey: c.partnerKey, MerchantID: c.merchantID, PayByPrimeRequest: req}
	var resp PayByPrimeResponse
	if err := c.post(ctx, PathPayByPrime, body, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}
