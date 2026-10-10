// Package paypay 是 PayPay Open Payment API（网页支付 / Web Payment）的 Go 客户端。
//
// 风格对齐 stripe-go：带类型的请求与响应结构体，接口失败返回 Go error（*APIError / *TransportError），
// 一个商户一个 Client，构造时显式指定沙盒或生产环境。调试开关 WithDebugLogger 对齐 gopay 的 DebugSwitch。
package paypay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Env 是运行环境，构造 Client 时必须显式指定。
type Env int

const (
	Sandbox    Env = iota + 1 // 沙盒：apigw.sandbox.paypay.ne.jp
	Production                // 生产：apigw.paypay.ne.jp
)

const (
	HostSandbox    = "https://apigw.sandbox.paypay.ne.jp"
	HostProduction = "https://apigw.paypay.ne.jp"
	// 旧地址 api.paypay.ne.jp / stg-api.sandbox.paypay.ne.jp 已弃用。

	// contentTypeJSON 同时用于签名与 Content-Type 头，两处必须逐字节一致。
	contentTypeJSON = "application/json;charset=UTF-8;"

	maxResponseBytes = 1 << 20
)

// Client 持有一个商户的凭证与 HTTP 客户端。并发安全。
type Client struct {
	apiKey         string
	apiSecret      string
	merchantID     string
	env            Env
	baseURL        string
	httpClient     *http.Client
	debug          func(string)
	extraSourceIPs []string // WithTrustedSourceIPs 追加的回调来源 IP，已规范化
}

// Option 配置 Client。
type Option func(*Client)

// WithHTTPClient 替换底层 http.Client（自定义代理、连接池、指标等）。传 nil 时忽略。
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithBaseURL 覆盖接口地址，主要用于测试。
func WithBaseURL(u string) Option { return func(c *Client) { c.baseURL = u } }

// WithDebugLogger 打开调试输出：每次请求把方法、路径、请求体、状态码、响应体交给 fn。
// 不会输出 Authorization 头与密钥。生产环境请勿开启。
func WithDebugLogger(fn func(string)) Option { return func(c *Client) { c.debug = fn } }

// WithTrustedSourceIPs 在官方回调来源名单之外追加调用方自己维护的 IP，与官方名单合并、不替换；
// 多次传入累加。用途：PayPay 变更来源 IP 而本库尚未发版时，调用方可先通过配置放行，从配置里拿掉即为删除。
// 条目去掉首尾空白，空条目忽略；非法 IP 会 panic，配置错误应在启动期暴露。
func WithTrustedSourceIPs(ips ...string) Option {
	return func(c *Client) {
		for _, raw := range ips {
			s := strings.TrimSpace(raw)
			if s == "" {
				continue
			}
			ip := net.ParseIP(s)
			if ip == nil {
				panic(fmt.Sprintf("paypay: WithTrustedSourceIPs: %q is not an IP address", raw))
			}
			c.extraSourceIPs = append(c.extraSourceIPs, ip.String())
		}
	}
}

// NewClient 创建客户端。env 必须是 Sandbox 或 Production，传零值或其他值会 panic：
// 环境配置错误应在启动期暴露，而不是静默选中生产环境。
func NewClient(apiKey, apiSecret, merchantID string, env Env, opts ...Option) *Client {
	c := &Client{
		apiKey:     apiKey,
		apiSecret:  apiSecret,
		merchantID: merchantID,
		env:        env,
		// 官方要求创建付款码的读超时不小于 30 秒；整体 35 秒，各接口再用 ctx 收紧。
		httpClient: &http.Client{Timeout: 35 * time.Second},
	}
	switch env {
	case Sandbox:
		c.baseURL = HostSandbox
	case Production:
		c.baseURL = HostProduction
	default:
		panic(fmt.Sprintf("paypay: NewClient env must be Sandbox or Production, got %d", env))
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// BaseURL 返回当前使用的接口地址。
func (c *Client) BaseURL() string { return c.baseURL }

// ResultInfo 是每个响应都带的结果信息。它只说明「这次请求」成功与否，
// 与「付款」成功与否无关；付款成败看 data.status。
type ResultInfo struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	CodeID  string `json:"codeId"`
}

type envelope struct {
	ResultInfo ResultInfo      `json:"resultInfo"`
	Data       json.RawMessage `json:"data"`
}

// do 统一完成：序列化、签名、加头、发请求、解包。query 只拼到 URL 上，不参与签名。
func (c *Client) do(ctx context.Context, method, path string, query url.Values, in, out any, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var payload []byte
	if in != nil {
		var err error
		if payload, err = json.Marshal(in); err != nil {
			return fmt.Errorf("paypay: encode request: %w", err)
		}
	}
	req, err := c.newRequest(ctx, method, path, query, payload)
	if err != nil {
		return err
	}
	c.logf("paypay >> %s %s%s %s", method, path, queryString(query), payload)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		c.logf("paypay << %s %s transport error: %v", method, path, err)
		return &TransportError{Err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return &TransportError{Err: err}
	}
	requestID := resp.Header.Get("X-REQUEST-ID")
	c.logf("paypay << %s %s %d requestId=%s %s", method, path, resp.StatusCode, requestID, raw)

	var env envelope
	if jerr := json.Unmarshal(raw, &env); jerr != nil {
		return &APIError{HTTPStatus: resp.StatusCode, Message: "non-JSON response", RequestID: requestID}
	}
	if resp.StatusCode >= 300 {
		return &APIError{
			HTTPStatus: resp.StatusCode,
			Code:       env.ResultInfo.Code,
			Message:    env.ResultInfo.Message,
			CodeID:     env.ResultInfo.CodeID,
			RequestID:  requestID,
		}
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("paypay: decode response: %w", err)
		}
	}
	return nil
}

// newRequest 构造已签名的请求：Authorization、X-ASSUME-MERCHANT（保持官方的全大写头名）、Content-Type。
func (c *Client) newRequest(ctx context.Context, method, path string, query url.Values, payload []byte) (*http.Request, error) {
	auth := Sign(c.apiKey, c.apiSecret, path, method, contentTypeJSON, payload, newNonce(), time.Now().Unix())
	full := c.baseURL + path + queryString(query)
	req, err := http.NewRequestWithContext(ctx, method, full, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("paypay: build request: %w", err)
	}
	req.Header.Set("Authorization", auth)
	// 直接写 map 以保留官方头名的大小写（Header.Set 会规范成 X-Assume-Merchant）。
	req.Header["X-ASSUME-MERCHANT"] = []string{c.merchantID}
	if len(payload) > 0 {
		req.Header.Set("Content-Type", contentTypeJSON)
	}
	return req, nil
}

func (c *Client) logf(format string, args ...any) {
	if c.debug != nil {
		c.debug(fmt.Sprintf(format, args...))
	}
}

func queryString(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}
