# lionpay

支付渠道的 Go SDK 集合，只依赖 Go 标准库。每个渠道一个子包，只封装渠道原生能力（签名、下单、查询、作废、退款、回调解析、错误分类），不含业务逻辑；重试、轮询、幂等键、落账、通知等策略由使用方决定。

| 子包 | 渠道 | 状态 |
|---|---|---|
| `paypay` | PayPay Open Payment API（Web Payment / Web Cashier） | 可用 |
| `tappay` | TapPay 后端接口（Direct Pay 信用卡：扣款、退款、交易查询、操作历史、对账查询） | 可用 |

## 风格约定

- 带类型的请求 / 响应结构体，不用 map 拼参数；接口失败返回 Go `error`，可用 `errors.As` 判断类型。
- 一个商户一个 `Client`，构造时必须显式指定沙盒或生产环境，没有默认值。
- 只做能力不做策略：SDK 负责签名、组包、超时、错误分类和 PayPay 的事实（状态常量、回调来源 IP）；要不要重试、重试几次、多久查一次单，由使用方决定。
- 调试开关 `WithDebugLogger`，打印请求与响应，不打印密钥与 `Authorization` 头。
- 先写测试再写实现；每个对外行为都有对应的单测，改行为先改测试。
- 文档与注释用简体中文，接口字段名、状态值保留英文。

## 安装

```bash
go get github.com/booldesign/lionpay@v0.1.0
```

版本按语义化版本标签发布，仓库只有 `main` 一个分支。

## paypay 用法

### 构造客户端

```go
import "github.com/booldesign/lionpay/paypay"

cli := paypay.NewClient(apiKey, apiSecret, merchantID, paypay.Sandbox,
    paypay.WithDebugLogger(func(s string) { log.Println(s) }), // 联调时开，生产关掉
    paypay.WithTrustedSourceIPs(extraIPs...),                  // 可选：追加回调来源 IP，见「回调」
)
```

环境只有 `paypay.Sandbox`（`apigw.sandbox.paypay.ne.jp`）和 `paypay.Production`（`apigw.paypay.ne.jp`），传零值或其他值会 panic，配置错误在启动期就暴露。旧地址 `api.paypay.ne.jp`、`stg-api.sandbox.paypay.ne.jp` 已弃用。

### 创建付款码并让用户付款

```go
resp, err := cli.CreateCode(ctx, paypay.CreateCodeRequest{
    MerchantPaymentID: paymentNo,                    // 商户付款单号，全局唯一，≤64
    Amount:            paypay.Money{Amount: 12000},  // 日元整数，币种留空自动填 JPY
    OrderDescription:  "东京五日游",
    RedirectURL:       "https://example.com/pay/return?no=" + paymentNo, // 或 App 的自定义 URL 方案
    RedirectType:      paypay.RedirectTypeWebLink,   // App 内用 paypay.RedirectTypeAppDeepLink
    RequestedAt:       order.CreatedAt.Unix(),       // 固定值才能靠重试回放同一个码，见下
})
// resp.URL：给用户打开的付款链接（手机上已装 PayPay 会拉起 App，否则显示网页付款页）
// resp.CodeID：作废付款码时要用
// resp.ExpiryDate：付款码过期时刻，由 PayPay 固定（沙盒实测 5 分钟）
```

同单号再建的规则（2026-10 沙盒实测）：

- 整段请求与上一次完全相同（含 `RequestedAt`）→ 回放同一个付款码。`RequestedAt` 留 0 时 SDK 自动填当前时间，两次调用就不再是同一请求，所以要靠重试回放必须自己传固定值。
- 同单号下还有「未过期且未付款」的码，请求有任何字段不同 → `400 DUPLICATE_DYNAMIC_QR_REQUEST`。
- 上一个码已作废（`DeleteCode`）或已过期 → 可以再建。
- 单号已付款成功后再建仍会成功，并把已完成的付款盖住（查单变成新码的 `CREATED`，`paymentId` 为空）。再建前务必先 `GetPaymentDetails`。

失败时怎么办由使用方决定：`*paypay.TransportError` 表示请求是否到达未知，先查单再决定；`paypay.IsRetryable(err)` 告诉你这个错误值不值得重试。

### 确认付款结果

PayPay 官方口径：以查单接口为准，回跳页不可信，回调不保证送达。

```go
d, err := cli.GetPaymentDetails(ctx, paymentNo) // GET /v2/codes/payments/{merchantPaymentId}
switch {
case err != nil:
case d.Status == paypay.StatusCompleted: // 付款成功：d.PaymentID 是 PayPay 交易号，退款要用它
case paypay.IsFinal(d.Status):           // FAILED / CANCELED / REFUNDED / EXPIRED
default:                                 // CREATED：还没付，继续等
}
```

轮询间隔官方建议 4～5 秒；多久放弃由使用方按自己的订单有效期决定。付款码过期后查单仍是 `CREATED`，不会变成 `EXPIRED`，所以本地订单必须先于付款码过期。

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

退款窗口为付款完成起 365 天。沙盒实测受理返回 `CREATED`，数秒后查退款变为 `REFUNDED`；查退款必须带 `paymentId`。

### 关单与取消

- `DeleteCode(ctx, codeID)`：作废还没付款的付款码，这才是关单。作废后付款页立即不可用，查单返回 `400 DYNAMIC_QR_PAYMENT_NOT_FOUND`，同一单号可以再建。要阻止用户继续付款用它。
- `CancelPayment(ctx, merchantPaymentID)`：不是关单。对还没付款的码调用之后，用户照样能付款成功（沙盒实测），查单仍是 `CREATED`，码也没有被释放，未过期前同单号再建仍报 `DUPLICATE`。官方定义它是「创建付款的结果不确定时用来撤销」，截止时间官方三处口径不一，按最保守的次日 00:14:59（日本时间）处理，返回 202 只表示受理，必须回查 `status == FAILED` 才算成功。
- 正常退单一律走退款。

### 回调

PayPay 回调没有签名，SDK 只提供来源 IP 判断与载荷解析，HTTP handler、幂等与落账由使用方实现：

```go
func handler(w http.ResponseWriter, r *http.Request) {
    ip := clientIP(r) // 自己从 RemoteAddr 或可信代理的 X-Forwarded-For 取纯 IP
    if !cli.IsTrustedSourceIP(ip) {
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
        d, err := cli.GetPaymentDetails(context.Background(), ev.MerchantOrderID) // 以查单结果为准，不信任载荷里的状态与金额
        _ = d; _ = err                                                             // 在这里落账
    }()
}
```

官方来源 IP 列表来自 PayPay 开发者问答 4414062832143（2026-05-29 版），`WebhookSourceIPs(env)` 可取出核对。PayPay 变更列表而本库尚未发版时，使用方可用 `WithTrustedSourceIPs` 从配置追加放行，`cli.TrustedSourceIPs()` 返回合并后的名单；官方名单的变更仍需更新 `paypay/webhook.go` 并发版。退款、取消不会推送回调，维护期间也不推送，使用方必须有轮询或对账兜底。

### 错误处理

| 错误 | 含义 | 建议 |
|---|---|---|
| `*paypay.APIError` | PayPay 有响应但失败；含 `HTTPStatus`、`Code`、`CodeID`、`RequestID` | `RequestID` 是找 PayPay 支持时要附的 `X-REQUEST-ID` |
| `*paypay.TransportError` | 网络层失败，请求是否到达未知 | 先回查再决定是否重试 |
| `paypay.IsRetryable(err)` | 网络错误、429、5xx 为真 | 重试次数与退避由使用方自己实现 |
| `paypay.ErrCurrencyNotJPY` | 币种不是 JPY，本地拦截未发请求 | PayPay 只收整数日元 |

## tappay 用法

```go
import "github.com/booldesign/lionpay/tappay"

cli := tappay.NewClient(partnerKey, merchantID, tappay.Sandbox) // 或 tappay.Production；零值 panic
ctx, cancel := context.WithTimeout(ctx, 30*time.Second)          // ctx 没有截止时间时默认 30 秒
defer cancel()

resp, err := cli.PayByPrime(ctx, tappay.PayByPrimeRequest{Prime: prime, Amount: 1200, /* ... */})
```

五个方法：`PayByPrime`、`Refund`、`QueryRecords`（另有翻页合并的 `QueryAllRecords`）、`TradeHistory`、`Reconciliation`（对账查询，只查一页；一笔交易可以有请款和若干退款多行，不提供翻页合并）。只做调用与结构体，TapPay 返回码在 `resp.Status` 原样返回，非 0 不是 Go error，由使用方分类；不重试。

| 错误 | 含义 |
|---|---|
| `*tappay.NotConnectedError` / `errors.Is(err, tappay.ErrNotConnected)` | 没连上（域名解析、建连、TLS 握手、代理连接失败），请求确定没发出 |
| `*tappay.OutcomeUnknownError` / `errors.Is(err, tappay.ErrOutcomeUnknown)` | 请求可能已发出，结果不明（读超时、连接中途断开、2xx 但响应读不完或不是 JSON） |
| `*tappay.HTTPError`，5xx 时 `errors.Is(err, tappay.ErrServerError)` | HTTP 非 2xx；4xx / 3xx 不匹配任何哨兵值 |
| `tappay.ErrInvalidRequest` | 缺必填字段或取值明显不对，本地拦截未发请求 |

## 覆盖范围

只覆盖 PayPay 的网页支付产品（Web Payment），即时扣款；App 端通过同一接口返回的 `deeplink` 与 `APP_DEEP_LINK` 回跳覆盖。预授权与捕获、原生支付、动态二维码、请求付款、持续扣款暂未实现，欢迎按同样结构补充。

## 测试

```bash
go test -race -cover ./...
```

全部单测用 `httptest` 本地服务器，不访问 PayPay 与 TapPay。官方两组 HMAC 签名测试向量固定在 `paypay/sign_test.go`，改签名逻辑时它们必须仍然通过。

另有四个沙盒测试（`paypay/sandbox_*_test.go`，构建标签 `sandbox`，普通 `go test` 不会跑），对真实沙盒验证建码、付款、退款、作废、取消与同单号再建的语义，需要人在 PayPay App 开发者模式里扫码付款：

```bash
PAYMENT_PAYPAY_API_KEY=... PAYMENT_PAYPAY_API_SECRET=... PAYMENT_PAYPAY_MERCHANT_ID=... PAYMENT_PAYPAY_SANDBOX=true \
  PAYPAY_SMOKE_OPEN=1 go test -tags sandbox -run TestSandboxSmoke -v -timeout 20m ./paypay/
```

只允许打沙盒；可选变量见各文件头注释。沙盒每周四 20:30 到周五 0:00（日本时间）停机。

## 目录

```
lionpay/
├── go.mod
├── paypay/
│   ├── sign.go       HMAC 签名
│   ├── client.go     Client、环境、选项（含回调来源 IP 追加）、统一传输
│   ├── errors.go     APIError / TransportError / IsRetryable
│   ├── payment.go    创建付款码、查单、作废、取消
│   ├── refund.go     退款、查退款
│   └── webhook.go    回调解析、来源 IP 名单
└── tappay/
    ├── client.go     Client、环境、选项、统一传输（含 httptrace 判定是否发出）
    ├── errors.go     NotConnectedError / OutcomeUnknownError / HTTPError
    ├── types.go      状态常量、卡片信息、调试日志脱敏
    ├── payment.go    Pay by Prime
    ├── refund.go     退款
    ├── record.go     交易查询（含翻页）、操作历史
    └── reconciliation.go  对账查询
```

新增渠道时按同样方式建子包；跨渠道的公共抽象等出现第二个渠道再提。

## 许可证

MIT，见 `LICENSE`。
