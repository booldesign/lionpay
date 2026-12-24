package tappay

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"unicode/utf8"
)

// 三种错误的哨兵值，配合 errors.Is 使用；需要取字段时用 errors.As 取对应的结构体。
var (
	// ErrNotConnected：没连上 TapPay，请求确定没有发出（域名解析失败、连接建立失败或超时、
	// TLS 握手失败、代理连接失败，或调用前 ctx 已结束）。
	ErrNotConnected = errors.New("tappay: not connected, request was not sent")
	// ErrOutcomeUnknown：请求可能已经发出，结果不明（写请求中途出错、读超时、连接中途断开、
	// 2xx 但响应读不完或不是合法 JSON 等）。
	ErrOutcomeUnknown = errors.New("tappay: outcome unknown, request may have been sent")
	// ErrServerError：HTTP 5xx。只匹配 StatusCode >= 500 的 *HTTPError。
	ErrServerError = errors.New("tappay: http 5xx")
)

// ErrInvalidRequest 表示请求在本地校验没通过（缺必填字段，或取值明显不对），请求没有发出。
// 它是调用方代码问题，不属于上面三种网络结果。
var ErrInvalidRequest = errors.New("tappay: invalid request")

// NotConnectedError：请求确定没有发出。errors.Is(err, ErrNotConnected) 为真。
type NotConnectedError struct {
	Path string // 接口路径，例如 /tpc/payment/pay-by-prime
	Err  error  // 底层网络错误
}

func (e *NotConnectedError) Error() string {
	return fmt.Sprintf("tappay: %s not connected (request not sent): %v", e.Path, e.Err)
}
func (e *NotConnectedError) Unwrap() error        { return e.Err }
func (e *NotConnectedError) Is(target error) bool { return target == ErrNotConnected }

// OutcomeUnknownError：请求可能已经到达 TapPay，结果不明。errors.Is(err, ErrOutcomeUnknown) 为真。
// 超时时 errors.Is(err, context.DeadlineExceeded) 也为真。
type OutcomeUnknownError struct {
	Path string
	Err  error
}

func (e *OutcomeUnknownError) Error() string {
	return fmt.Sprintf("tappay: %s outcome unknown: %v", e.Path, e.Err)
}
func (e *OutcomeUnknownError) Unwrap() error        { return e.Err }
func (e *OutcomeUnknownError) Is(target error) bool { return target == ErrOutcomeUnknown }

// HTTPError：收到了 HTTP 非 2xx 响应。TapPay 的业务错误正常是 HTTP 200 加非 0 的 status，
// 不会走到这里。StatusCode >= 500 时 errors.Is(err, ErrServerError) 为真；
// 4xx / 3xx 不匹配任何哨兵值，由调用方自行决定怎么归类。
type HTTPError struct {
	Path       string
	StatusCode int
	Body       string // 响应体开头部分，按 UTF-8 字符边界截断，最长 512 字节
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("tappay: %s http %d: %s", e.Path, e.StatusCode, e.Body)
}
func (e *HTTPError) Is(target error) bool { return target == ErrServerError && e.StatusCode >= 500 }

// classifyTransportError 把 http.Client.Do 返回的错误归为「没连上」或「结果不明」。
//
// 主判据是 httptrace：标准库 Transport 在 DNS、TCP 建连、代理 CONNECT、TLS 握手全部完成后才回调 GotConn，
// 之后才开始写请求。所以「Transport 已开始取连接（GetConn）但还没拿到连接（GotConn）」时出的错，
// 请求一定没发出。拿到连接之后出的任何错（写中途失败、读超时、连接被重置）都算结果不明。
//
// 调用方注入的 RoundTripper 不走标准库 Transport（或丢了 ctx）时 httptrace 不会回调，这时无法知道请求是否写出过
// （它可能自带重试，第一次已写出、最后一次才建连失败），只有域名解析失败判为没连上，其余一律结果不明。
// 判不准时宁可报结果不明：把发出去的请求说成没发出，调用方可能重复扣款。
func classifyTransportError(path string, err error, tr *connTrace) error {
	if !tr.gotConn.Load() && (tr.getConn.Load() || isDNSError(err)) {
		return &NotConnectedError{Path: path, Err: err}
	}
	return &OutcomeUnknownError{Path: path, Err: err}
}

// isDNSError 判断错误链里是否有域名解析失败。
func isDNSError(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr)
}

// truncateUTF8 把 s 截到不超过 maxBytes 字节，且不切断多字节字符；非法 UTF-8 字节替换为 U+FFFD。
func truncateUTF8(s string, maxBytes int) string {
	s = strings.ToValidUTF8(s, "�")
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
