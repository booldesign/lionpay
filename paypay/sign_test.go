package paypay

import "testing"

// 官方测试向量：接口认证文档（V1，POST 带请求体）与问答 11831606311951（V2，GET 无请求体）。
func TestSign_OfficialVectorPostWithBody(t *testing.T) {
	got := Sign("APIKeyGenerated", "APIKeySecretGenerated", "/v2/codes", "POST",
		"application/json;charset=UTF-8;",
		[]byte(`{"sampleRequestBodyKey1":"sampleRequestBodyValue1","sampleRequestBodyKey2":"sampleRequestBodyValue2"}`),
		"acd028", 1579843452)
	want := "hmac OPA-Auth:APIKeyGenerated:NW1jKIMnzR7tEhMWtcJcaef+nFVBt7jjAGcVuxHhchc=:acd028:1579843452:1j0FnY4flNp5CtIKa7x9MQ=="
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestSign_OfficialVectorGetWithoutBody(t *testing.T) {
	got := Sign("sample_key", "sample_secret", "/v2/codes/payments/TEST_merchantPaymentID", "GET",
		"", nil, "a360e2", 1743139337)
	want := "hmac OPA-Auth:sample_key:4GBwHd1rzZ5CrMRieDW/jDQcvOCeVhg4bBx4iZ6Hzw0=:a360e2:1743139337:empty"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

// 无请求体时 contentType 不参与签名：传了 contentType 也必须得到同样的结果。
func TestSign_ContentTypeIgnoredWhenNoBody(t *testing.T) {
	a := Sign("k", "s", "/v2/codes/x", "DELETE", "", nil, "n", 1)
	b := Sign("k", "s", "/v2/codes/x", "DELETE", "application/json;charset=UTF-8;", nil, "n", 1)
	if a != b {
		t.Fatalf("contentType must be ignored without body:\n%s\n%s", a, b)
	}
}
