package paypay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Money 是 PayPay 的金额对象。日元没有小数：Amount=1000 就是 1000 日元。
type Money struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"` // 固定 "JPY"
}

// CurrencyJPY 是 PayPay 唯一支持的币种。
const CurrencyJPY = "JPY"

// ErrCurrencyNotJPY 表示请求里的币种不是日元；PayPay 只收日元，发出去也只会得到 INVALID_REQUEST_PARAMS。
var ErrCurrencyNotJPY = errors.New("paypay: currency must be JPY")

// 付款状态值（data.status）。
const (
	StatusCreated       = "CREATED"       // 已创建、未付款（付款码过期后仍是这个值）
	StatusAuthorized    = "AUTHORIZED"    // 预授权已授权（仅预授权流程）
	StatusReauthorizing = "REAUTHORIZING" // 预授权续期中（仅预授权流程）
	StatusCompleted     = "COMPLETED"     // 付款成功
	StatusRefunded      = "REFUNDED"      // 退过款（哪怕只退了一部分）
	StatusFailed        = "FAILED"        // 失败（超限额、余额不足、被取消等）
	StatusCanceled      = "CANCELED"      // 预授权被撤销
	StatusExpired       = "EXPIRED"       // 预授权过期
)

// IsFinal 判断付款状态是否已到终态；轮询到终态即可停止。
func IsFinal(status string) bool {
	switch status {
	case StatusCompleted, StatusRefunded, StatusFailed, StatusCanceled, StatusExpired:
		return true
	}
	return false
}

// 付款后回跳方式。
const (
	RedirectTypeWebLink     = "WEB_LINK"      // 回跳到网页
	RedirectTypeAppDeepLink = "APP_DEEP_LINK" // 回跳到商户 App（自定义 URL 方案）
)

// CodeTypeOrderQR 是创建付款码时 codeType 的固定值。
const CodeTypeOrderQR = "ORDER_QR"

// OrderItem 是订单明细项（可选，显示在 PayPay 支付页）。
type OrderItem struct {
	Name      string `json:"name"`                // ≤255
	Category  string `json:"category,omitempty"`  // ≤255
	Quantity  int    `json:"quantity"`            // 数量
	ProductID string `json:"productId,omitempty"` // ≤255
	UnitPrice *Money `json:"unitPrice,omitempty"` // 单价
}

// CreateCodeRequest 对应 POST /v2/codes 的请求体。
type CreateCodeRequest struct {
	MerchantPaymentID string      `json:"merchantPaymentId"`          // 商户付款单号，全局唯一，≤64
	Amount            Money       `json:"amount"`                     // 金额；Currency 留空则填 JPY
	CodeType          string      `json:"codeType,omitempty"`         // 留空则填 ORDER_QR
	OrderDescription  string      `json:"orderDescription,omitempty"` // ≤255，显示在 PayPay 支付页
	OrderItems        []OrderItem `json:"orderItems,omitempty"`
	RedirectURL       string      `json:"redirectUrl,omitempty"`  // 付款后跳回的网页地址或 App 深度链接
	RedirectType      string      `json:"redirectType,omitempty"` // RedirectTypeWebLink / RedirectTypeAppDeepLink
	UserAgent         string      `json:"userAgent,omitempty"`    // 仅 WEB_LINK：浏览器的 navigator.userAgent
	StoreInfo         string      `json:"storeInfo,omitempty"`
	StoreID           string      `json:"storeId,omitempty"`
	TerminalID        string      `json:"terminalId,omitempty"`
	IPAddress         string      `json:"ipAddress,omitempty"` // 付款用户 IP，用于 PayPay 风控
	RequestedAt       int64       `json:"requestedAt"`         // Unix 秒；留 0 则填当前时间
}

// CreateCodeResponse 是创建付款码的响应。
type CreateCodeResponse struct {
	CodeID            string `json:"codeId"`            // 付款码编号，作废付款码时要用
	URL               string `json:"url"`               // 付款链接：已装 PayPay 会拉起 App，否则显示网页付款页
	Deeplink          string `json:"deeplink"`          // App 直达链接
	ExpiryDate        int64  `json:"expiryDate"`        // 付款码过期时刻（Unix 秒），由 PayPay 固定
	MerchantPaymentID string `json:"merchantPaymentId"` // 回显
	Amount            Money  `json:"amount"`            // 回显
	CodeType          string `json:"codeType"`
	RedirectURL       string `json:"redirectUrl"`
	RedirectType      string `json:"redirectType"`
	RequestedAt       int64  `json:"requestedAt"`
}

// CreateCode 创建付款码（POST /v2/codes，官方超时 30 秒）。
// 同一个 merchantPaymentId 重复调用，PayPay 返回上一次的结果（幂等）。
func (c *Client) CreateCode(ctx context.Context, in CreateCodeRequest) (*CreateCodeResponse, error) {
	if in.Amount.Currency == "" {
		in.Amount.Currency = CurrencyJPY
	}
	if in.Amount.Currency != CurrencyJPY {
		return nil, fmt.Errorf("%w: got %q", ErrCurrencyNotJPY, in.Amount.Currency)
	}
	if in.CodeType == "" {
		in.CodeType = CodeTypeOrderQR
	}
	if in.RequestedAt == 0 {
		in.RequestedAt = time.Now().Unix()
	}
	var out CreateCodeResponse
	if err := c.do(ctx, http.MethodPost, "/v2/codes", nil, in, &out, 30*time.Second); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteCode 作废一个还没付款的付款码（DELETE /v2/codes/{codeId}，官方超时 15 秒）。
func (c *Client) DeleteCode(ctx context.Context, codeID string) error {
	return c.do(ctx, http.MethodDelete, "/v2/codes/"+url.PathEscape(codeID), nil, nil, nil, 15*time.Second)
}

// PaymentDetails 是查单响应。
type PaymentDetails struct {
	PaymentID         string     `json:"paymentId"`         // PayPay 交易号，付款成功后才有；退款时要用它
	Status            string     `json:"status"`            // 见 Status* 常量
	AcceptedAt        int64      `json:"acceptedAt"`        // 付款完成时刻（Unix 秒）
	MerchantPaymentID string     `json:"merchantPaymentId"` // 商户付款单号
	Amount            Money      `json:"amount"`
	RequestedAt       int64      `json:"requestedAt"`
	OrderDescription  string     `json:"orderDescription"`
	Refunds           RefundList `json:"refunds"`
}

// RefundList 是查单响应里的退款列表。
type RefundList struct {
	Data []RefundResponse `json:"data"`
}

// GetPaymentDetails 查付款状态（GET /v2/codes/payments/{merchantPaymentId}，官方超时 15 秒）。
// 路径是 /v2/codes/payments/...，不是 /v2/payments/...（后者属原生支付，会报 OP_OUT_OF_SCOPE）。
func (c *Client) GetPaymentDetails(ctx context.Context, merchantPaymentID string) (*PaymentDetails, error) {
	var out PaymentDetails
	path := "/v2/codes/payments/" + url.PathEscape(merchantPaymentID)
	if err := c.do(ctx, http.MethodGet, path, nil, nil, &out, 15*time.Second); err != nil {
		return nil, err
	}
	return &out, nil
}

// CancelPayment 取消一笔付款（DELETE /v2/payments/{merchantPaymentId}，官方超时 15 秒）。
// 响应 202 只表示「已受理」，取消是异步的，必须回查 status==FAILED 才算取消成功。
// 只在「创建超时、状态未知」等异常兜底时用；正常退单一律走 Refund。
func (c *Client) CancelPayment(ctx context.Context, merchantPaymentID string) error {
	return c.do(ctx, http.MethodDelete, "/v2/payments/"+url.PathEscape(merchantPaymentID), nil, nil, nil, 15*time.Second)
}

// ErrPollTimeout 表示轮询到截止时间仍未到终态；本地应记为「超时未付」，之后仍可能由回调或对账补上。
var ErrPollTimeout = errors.New("paypay: poll timeout, payment still not final")

// PollOptions 控制轮询。
type PollOptions struct {
	Interval time.Duration // 查询间隔；0 取默认 4 秒（官方建议 4～5 秒）
	Deadline time.Time     // 截止时间；通常取付款码的 ExpiryDate 再多给一两个间隔。零值表示只受 ctx 约束
}

const defaultPollInterval = 4 * time.Second

// PollPayment 反复查单直到终态、截止或 ctx 结束。
// 返回 ErrPollTimeout 时同时返回最后一次查到的详情；若截止前从未查成功过，详情为 nil 且错误里包着最后一次查询错误。
// 确定性错误（如查无此单）立即返回。
func (c *Client) PollPayment(ctx context.Context, merchantPaymentID string, o PollOptions) (*PaymentDetails, error) {
	interval := o.Interval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	var (
		last    *PaymentDetails
		lastErr error
	)
	for {
		d, err := c.GetPaymentDetails(ctx, merchantPaymentID)
		if err == nil {
			last, lastErr = d, nil
			if IsFinal(d.Status) {
				return d, nil
			}
		} else if !IsRetryable(err) {
			return nil, err
		} else {
			lastErr = err
		}
		if !o.Deadline.IsZero() && time.Now().After(o.Deadline) {
			if last == nil && lastErr != nil {
				return nil, fmt.Errorf("%w: last query error: %w", ErrPollTimeout, lastErr)
			}
			return last, ErrPollTimeout
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-time.After(interval):
		}
	}
}
