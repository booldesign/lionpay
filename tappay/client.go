// Package tappay 是 TapPay 后端接口（Direct Pay 信用卡）的 Go 客户端。
//
// 只做 HTTP 调用和带类型的请求 / 响应结构体，不含业务判断：
//   - 响应里的 status（TapPay 返回码）原样返回，非 0 不是 Go error，由调用方分类；
//   - 接口失败只返回三种可区分的错误：*NotConnectedError（没连上，请求确定没发出）、
//     *OutcomeUnknownError（结果不明，请求可能已发出）、*HTTPError（HTTP 非 2xx，5xx 可用 errors.Is(err, ErrServerError) 判断）；
//   - 不重试、不做签名校验头 X-Api-Checksum、不解析后端通知。
//
// 一个商户一个 Client，构造时显式指定沙盒或正式环境。
package tappay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"
)

// Env 是运行环境，构造 Client 时必须显式指定。
type Env int

const (
	Sandbox    Env = iota + 1 // 沙盒：sandbox.tappaysdk.com
	Production                // 正式：prod.tappaysdk.com
)

const (
	HostSandbox    = "https://sandbox.tappaysdk.com"
	HostProduction = "https://prod.tappaysdk.com"

	PathPayByPrime     = "/tpc/payment/pay-by-prime"
	PathRefund         = "/tpc/transaction/refund"
	PathRecord         = "/tpc/transaction/query"
	PathTradeHistory   = "/tpc/transaction/trade-history"
	PathReconciliation = "/tpc/transaction/reconciliation"

	// DefaultTimeout 是 ctx 没有截止时间时每次调用的超时。官方建议 30 秒（银行高峰期处理慢）。
	DefaultTimeout = 30 * time.Second

	// maxResponseBytes 是响应体读取上限。交易查询、对账查询每页最多 200 条，正常远小于这个值；
	// 超过时不截断解析，按结果不明返回。
	maxResponseBytes = 8 << 20
	// maxErrorBodyBytes 是 HTTPError 里保留的响应体长度上限（按 UTF-8 字符边界截断）。
	maxErrorBodyBytes = 512
)

// Client 持有一个商户的凭证与 HTTP 客户端。并发安全。
type Client struct {
	partnerKey string
	merchantID string
	env        Env
	baseURL    string
	timeout    time.Duration
	httpClient *http.Client
	debug      func(string)
}

// Option 配置 Client。
type Option func(*Client)

// WithHTTPClient 替换底层 http.Client（代理、连接池、指标等）。传 nil 时忽略。
// 注意：若它设置了 Timeout，会与 ctx 的截止时间同时生效，取先到者。
//
// 自定义 Transport 的要求：必须把请求的 ctx 原样传给标准库 *http.Transport（不能换成别的 ctx），
// 且不能自带重试。「没连上」靠 ctx 里的 httptrace 判定；trace 收不到回调时，只有域名解析失败判为没连上，
// 其余一律判结果不明。
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithBaseURL 覆盖接口地址（不含 /tpc 路径），主要用于测试。
func WithBaseURL(u string) Option { return func(c *Client) { c.baseURL = u } }

// WithTimeout 设置 ctx 没有截止时间时的默认超时；d <= 0 时忽略。
// 每次调用要单独设超时，给 ctx 带截止时间即可（ctx 有截止时间时以 ctx 为准，不再叠加默认值）。
func WithTimeout(d time.Duration) Option {
	return func(c *Client) {
		if d > 0 {
			c.timeout = d
		}
	}
}

// WithDebugLogger 打开调试输出：每次请求把路径、请求体、HTTP 状态码、响应体交给 fn。
// 请求头不输出；请求体与响应体里的 partner_key、prime、持卡人信息（cardholder）、
// 回跳与通知地址（result_url 及其子字段）、卡片密钥（card_secret）会替换成 "***"。生产环境请勿开启。
func WithDebugLogger(fn func(string)) Option { return func(c *Client) { c.debug = fn } }

// NewClient 创建客户端。env 必须是 Sandbox 或 Production，传零值或其他值会 panic：
// 环境配置错误应在启动期暴露，而不是静默选中正式环境。
// partnerKey 同时放在请求头 x-api-key 与请求体 partner_key；merchantID 用于扣款，也作为交易查询的默认商户过滤条件。
func NewClient(partnerKey, merchantID string, env Env, opts ...Option) *Client {
	c := &Client{
		partnerKey: partnerKey,
		merchantID: merchantID,
		env:        env,
		timeout:    DefaultTimeout,
		// 不设 Timeout：超时统一由 ctx 控制。不跟随重定向：POST 被重定向会变成 GET，按 HTTPError 返回。
		httpClient: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	switch env {
	case Sandbox:
		c.baseURL = HostSandbox
	case Production:
		c.baseURL = HostProduction
	default:
		panic(fmt.Sprintf("tappay: NewClient env must be Sandbox or Production, got %d", env))
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// BaseURL 返回当前使用的接口地址。
func (c *Client) BaseURL() string { return c.baseURL }

// MerchantID 返回构造时传入的商户号。
func (c *Client) MerchantID() string { return c.merchantID }

// connTrace 记录这次请求在标准库 Transport 里走到了哪一步。
type connTrace struct {
	getConn atomic.Bool // Transport 开始取连接：说明 httptrace 生效
	gotConn atomic.Bool // 拿到可写的连接（DNS、TCP、代理 CONNECT、TLS 握手都已完成）
}

// post 统一完成：序列化、加头、发请求、按三种错误分类、解包。
func (c *Client) post(ctx context.Context, path string, in, out any) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	payload, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("tappay: encode request: %w", err)
	}

	// 调用前 ctx 已结束：请求一定没发出。
	if cerr := ctx.Err(); cerr != nil {
		return &NotConnectedError{Path: path, Err: cerr}
	}

	tr := &connTrace{}
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn: func(string) { tr.getConn.Store(true) },
		GotConn: func(httptrace.GotConnInfo) { tr.gotConn.Store(true) },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("tappay: build request: %w", err)
	}
	// 不给标准库重发请求体的能力：HTTP/2 在个别错误下会在请求体已写出后自动重发 POST（golang/go#47635），
	// 而 TapPay 没有幂等键、退款号也不保证防重。代价是 HTTP/1 复用连接失败时也不再自动重发，多出的都判结果不明。
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", c.partnerKey)
	c.logf("tappay >> POST %s %s", path, redactJSON(payload))

	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		c.logf("tappay << POST %s transport error after %s: %v", path, time.Since(start), err)
		return classifyTransportError(path, err, tr)
	}
	defer resp.Body.Close()

	raw, readErr := readLimited(resp.Body, maxResponseBytes)
	c.logf("tappay << POST %s %d after %s %s", path, resp.StatusCode, time.Since(start), redactJSON(raw))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &HTTPError{Path: path, StatusCode: resp.StatusCode, Body: c.errorBody(raw)}
	}
	if readErr != nil {
		return &OutcomeUnknownError{Path: path, Err: fmt.Errorf("read response: %w", readErr)}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &OutcomeUnknownError{Path: path, Err: fmt.Errorf("decode response: %w", err)}
	}
	// 没有 status 字段（{}、null、中间层的 JSON 页面）不能当成 status 0 成功。
	var probe struct {
		Status *int `json:"status"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil || probe.Status == nil {
		return &OutcomeUnknownError{Path: path, Err: errMissingStatus}
	}
	return nil
}

// errMissingStatus 表示 2xx 响应里没有 status 字段。
var errMissingStatus = errors.New("decode response: missing status")

// errorBody 生成 HTTPError.Body：JSON 先按调试日志的规则脱敏；无论是否 JSON，都把客户端自己的 partner_key 替换掉；
// 最后按 UTF-8 字符边界截断。
func (c *Client) errorBody(raw []byte) string {
	body := string(raw)
	if json.Valid(raw) {
		body = redactJSON(raw)
	}
	if c.partnerKey != "" {
		body = strings.ReplaceAll(body, c.partnerKey, "***")
	}
	return truncateUTF8(body, maxErrorBodyBytes)
}

// errResponseTooLarge 表示响应体超过 maxResponseBytes。
var errResponseTooLarge = errors.New("response body too large")

// readLimited 最多读 limit 字节；超过时返回已读部分和 errResponseTooLarge，不静默截断。
func readLimited(r io.Reader, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return raw, err
	}
	if int64(len(raw)) > limit {
		return raw[:limit], errResponseTooLarge
	}
	return raw, nil
}

func (c *Client) logf(format string, args ...any) {
	if c.debug != nil {
		c.debug(fmt.Sprintf(format, args...))
	}
}
