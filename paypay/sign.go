package paypay

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
)

// Sign 生成 PayPay OPA 接口 Authorization 头的值（HMAC-SHA256）。
//
//	path        只含 URI 路径，不含域名与查询参数，例如 "/v2/codes"
//	method      "POST" / "GET" / "DELETE"
//	contentType 实际发送的 Content-Type 头；无请求体时忽略
//	body        实际发送的字节（必须与请求体是同一份字节）；无请求体传 nil
//	nonce       随机串（官方建议 8 位）
//	epoch       当前 Unix 秒，与 PayPay 服务器时间差须小于 2 分钟
//
// 算法：hash = Base64(MD5(contentType ‖ body))，无请求体时 contentType 与 hash 都取字面值 "empty"；
// 签名串 = path\nMETHOD\nnonce\nepoch\ncontentType\nhash；
// 头值 = hmac OPA-Auth:{apiKey}:{Base64(HMAC-SHA256(apiSecret, 签名串))}:{nonce}:{epoch}:{hash}
func Sign(apiKey, apiSecret, path, method, contentType string, body []byte, nonce string, epoch int64) string {
	hash := "empty"
	ct := "empty"
	if len(body) > 0 {
		ct = contentType
		h := md5.New()
		h.Write([]byte(contentType))
		h.Write(body)
		hash = base64.StdEncoding.EncodeToString(h.Sum(nil))
	}
	epochStr := strconv.FormatInt(epoch, 10)
	toSign := path + "\n" + method + "\n" + nonce + "\n" + epochStr + "\n" + ct + "\n" + hash
	mac := hmac.New(sha256.New, []byte(apiSecret))
	mac.Write([]byte(toSign))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return fmt.Sprintf("hmac OPA-Auth:%s:%s:%s:%s:%s", apiKey, sig, nonce, epochStr, hash)
}

// newNonce 生成 8 位十六进制随机串。
func newNonce() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
