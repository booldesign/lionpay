package paypay

import (
	"errors"
	"fmt"
)

// APIError 是 PayPay 明确返回的错误（HTTP 4xx / 5xx）。
type APIError struct {
	HTTPStatus int
	Code       string // resultInfo.code，例如 INVALID_REQUEST_PARAMS、UNAUTHORIZED、RATE_LIMIT、MAINTENANCE_MODE
	Message    string
	CodeID     string // resultInfo.codeId，例如 08100006
	RequestID  string // 响应头 X-REQUEST-ID，找 PayPay 支持时要附上
}

func (e *APIError) Error() string {
	return fmt.Sprintf("paypay: http %d code=%s codeId=%s msg=%q requestId=%s",
		e.HTTPStatus, e.Code, e.CodeID, e.Message, e.RequestID)
}

// TransportError 是网络层错误（超时、连接失败、读响应失败）。
// 此时请求是否已到达 PayPay 未知，必须按「状态未知」处理：先回查，再决定是否重试。
type TransportError struct{ Err error }

func (e *TransportError) Error() string { return "paypay: transport: " + e.Err.Error() }
func (e *TransportError) Unwrap() error { return e.Err }

// IsRetryable 判断错误是否值得重试：网络错误、429 限流、5xx 服务端错误可以重试；
// 其余 4xx 是请求本身的问题，重试无意义。
func IsRetryable(err error) bool {
	var te *TransportError
	if errors.As(err, &te) {
		return true
	}
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.HTTPStatus == 429 || ae.HTTPStatus >= 500
	}
	return false
}
