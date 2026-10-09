# lionpay

支付渠道的 Go SDK 集合，只依赖 Go 标准库。每个渠道一个子包，只封装渠道原生能力（签名、下单、查询、取消、退款、回调解析），不含业务逻辑；落账、幂等、通知等由使用方实现。

| 子包 | 渠道 | 状态 |
|---|---|---|
| `paypay` | PayPay Open Payment API（Web Payment / Web Cashier） | 可用 |

## 风格约定

- 带类型的请求 / 响应结构体，不用 map 拼参数；接口失败返回 Go `error`，可用 `errors.As` 判断类型。
- 一个商户一个 `Client`，构造时必须显式指定沙盒或生产环境，没有默认值。
- 调试开关 `WithDebugLogger`，打印请求与响应，不打印密钥与 `Authorization` 头。
- 先写测试再写实现；每个对外行为都有对应的单测，改行为先改测试。
- 文档与注释用简体中文，接口字段名、状态值保留英文。

## 安装

```bash
go get github.com/booldesign/lionpay@latest
```

版本按语义化版本标签发布，仓库只有 `main` 一个分支。

## paypay 用法

### 构造客户端

```go
import "github.com/booldesign/lionpay/paypay"

cli := paypay.NewClient(apiKey, apiSecret, merchantID, paypay.Sandbox,
    paypay.WithDebugLogger(func(s string) { log.Println(s) }), // 联调时开，生产关掉
)
```

环境只有 `paypay.Sandbox`（`apigw.sandbox.paypay.ne.jp`）和 `paypay.Production`（`apigw.paypay.ne.jp`），传零值或其他值会 panic，配置错误在启动期就暴露。旧地址 `api.paypay.ne.jp`、`stg-api.sandbox.paypay.ne.jp` 已弃用。

### 创建付款码并让用户付款

```go
resp, err := cli.CreateCodeWithRecovery(ctx, paypay.CreateCodeRequest{
    MerchantPaymentID: paymentNo,                    // 商户付款单号，全局唯一，≤64
    Amount:            paypay.Money{Amount: 12000},  // 日元整数，币种留空自动填 JPY
    OrderDescription:  "东京五日游",
    RedirectURL:       "https://example.com/pay/return?no=" + paymentNo, // 或 App 的自定义 URL 方案
    RedirectType:      paypay.RedirectTypeWebLink,   // App 内用 paypay.RedirectTypeAppDeepLink
})
// resp.URL：给用户打开的付款链接（手机上已装 PayPay 会拉起 App，否则显示网页付款页）
// resp.ExpiryDate：付款码过期时刻，由 PayPay 固定
```

`CreateCodeWithRecovery` 对 429 / 5xx 用同一单号退避重试；对网络超时先查单再决定：已付款返回 `paypay.ErrAlreadyPaid`，已失败返回 `paypay.ErrNeedNewMerchantPaymentID`（换新单号），否则同单号重试。只想要裸接口用 `CreateCode`。

### 确认付款结果

PayPay 官方口径：以查单接口为准，回跳页不可信，回调不保证送达。

```go
// 轮询到终态或付款码过期（官方建议 4～5 秒一次）
d, err := cli.PollPayment(ctx, paymentNo, paypay.PollOptions{
    Interval: 4 * time.Second,
    Deadline: time.Unix(resp.ExpiryDate, 0).Add(10 * time.Second),
})
switch {
case errors.Is(err, paypay.ErrPollTimeout): // 到期仍是 CREATED，本地记超时未付；之后仍可能由回调或对账补上
case err != nil:                            // 其他错误
case d.Status == paypay.StatusCompleted:    // 付款成功：d.PaymentID 是 PayPay 交易号，退款要用它
}
```

单次查询用 `GetPaymentDetails`；`IsFinal(status)` 判断是否终态。

### 退款

```go
r, err := cli.Refund(ctx, paypay.RefundRequest{
    MerchantRefundID: refundNo,      // 商户退款单号，每次唯一（幂等键）
    PaymentID:        d.PaymentID,   // PayPay 交易号，不是商户付款单号；缺了本地直接报 ErrPaymentIDRequired
    Amount:           paypay.Money{Amount: 3000}, // 部分退款填部分金额
    Reason:           "行程取消",
})
// paypay.RefundAccepted(r.Status)：CREATED 与 REFUNDED 都算受理成功；最终状态用 GetRefundDetails(ctx, refundNo, d.PaymentID) 查
// paypay.IsMultipleRefundRejected(err)：同一笔第二次退款被拒，需先向 PayPay 申请开通「多次退款」（上限 50 次）
```

退款窗口为付款完成起 365 天。

### 取消与作废

- `DeleteCode(ctx, codeID)`：作废还没付款的付款码。
- `CancelPayment(ctx, merchantPaymentID)`：取消付款，PayPay 返回 202 只表示受理、取消是异步的，必须回查 `status == FAILED` 才算成功。只在「创建超时、状态未知」等异常兜底时用，正常退单一律走退款。截止时间官方三处口径不一，按最保守的次日 00:14:59（日本时间）处理。

### 回调

PayPay 回调没有签名，SDK 只提供三件事，HTTP handler、幂等与落账由使用方实现：

```go
func handler(w http.ResponseWriter, r *http.Request) {
    ip := clientIP(r) // 自己从 RemoteAddr 或可信代理的 X-Forwarded-For 取纯 IP
    if !paypay.IsTrustedSourceIP(paypay.Production, ip) {
        http.Error(w, "forbidden", http.StatusForbidden)
        return
    }
    body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
    ev, err := paypay.ParseWebhook(body)
    if err != nil {
        http.Error(w, "bad request", http.StatusBadRequest)
        return
    }
    w.WriteHeader(http.StatusOK) // PayPay 只等 1.5 秒，先回 200
    go func() {
        d, err := cli.ConfirmWebhook(context.Background(), ev) // 以查单结果为准，不信任载荷里的状态与金额
        _ = d; _ = err                                          // 在这里落账
    }()
}
```

来源 IP 列表来自 PayPay 开发者问答 4414062832143（2026-05-29 版），`WebhookSourceIPs(env)` 可取出核对；PayPay 变更列表时需更新 `paypay/webhook.go` 并发版。退款、取消不会推送回调，维护期间也不推送，使用方必须有轮询或对账兜底。

### 错误处理

| 错误 | 含义 | 建议 |
|---|---|---|
| `*paypay.APIError` | PayPay 有响应但失败；含 `HTTPStatus`、`Code`、`CodeID`、`RequestID` | `RequestID` 是找 PayPay 支持时要附的 `X-REQUEST-ID` |
| `*paypay.TransportError` | 网络层失败，请求是否到达未知 | 先回查再决定是否重试 |
| `paypay.IsRetryable(err)` | 网络错误、429、5xx 为真 | 配合 `paypay.WithBackoff(ctx, maxAttempts, fn)` 指数退避 |
| `paypay.ErrCurrencyNotJPY` | 币种不是 JPY，本地拦截未发请求 | PayPay 只收整数日元 |

## 覆盖范围

只覆盖 PayPay 的网页支付产品（Web Payment），即时扣款；App 端通过同一接口返回的 `deeplink` 与 `APP_DEEP_LINK` 回跳覆盖。预授权与捕获、原生支付、动态二维码、请求付款、持续扣款暂未实现，欢迎按同样结构补充。

## 测试

```bash
go test -race -cover ./...
```

全部测试用 `httptest` 本地服务器，不访问 PayPay。官方两组 HMAC 签名测试向量固定在 `paypay/sign_test.go`，改签名逻辑时它们必须仍然通过。沙盒联调时请打开 `WithDebugLogger` 看完整请求与响应。

## 目录

```
lionpay/
├── go.mod
└── paypay/
    ├── sign.go       HMAC 签名
    ├── client.go     Client、环境、选项、统一传输
    ├── errors.go     APIError / TransportError / IsRetryable
    ├── payment.go    创建付款码、查单、作废、取消、轮询
    ├── refund.go     退款、查退款
    ├── retry.go      指数退避、创建超时后的回查恢复
    └── webhook.go    回调解析、来源 IP、回查确认
```

新增渠道时按同样方式建子包；跨渠道的公共抽象等出现第二个渠道再提。

## 许可证

MIT，见 `LICENSE`。
