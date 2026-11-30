package tappay

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestPayByPrime_RequestBody(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0,"msg":"Success"}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	_, err := c.PayByPrime(context.Background(), PayByPrimeRequest{
		Prime:             "test_prime",
		Amount:            1200,
		OrderNumber:       "P20261130120000ABCD",
		BankTransactionID: "LTWP20261130000001",
		Details:           "LION0000ABCD",
		Cardholder:        Cardholder{PhoneNumber: "+886900000000", Name: "Test User", Email: "user@example.com"},
		ThreeDomainSecure: true,
		ResultURL: &ResultURL{
			FrontendRedirectURL: "https://example.com/return",
			BackendNotifyURL:    "https://example.com/notify",
			GoBackURL:           "https://example.com/back",
		},
	})
	if err != nil {
		t.Fatalf("PayByPrime: %v", err)
	}
	if rec.Path != PathPayByPrime || rec.APIKey != testPartnerKey {
		t.Fatalf("path=%s key=%s", rec.Path, rec.APIKey)
	}
	var sent map[string]any
	if err := json.Unmarshal(rec.Body, &sent); err != nil {
		t.Fatalf("body not JSON: %v", err)
	}
	want := map[string]any{
		"prime":               "test_prime",
		"partner_key":         testPartnerKey,
		"merchant_id":         testMerchantID,
		"amount":              float64(1200),
		"currency":            "TWD", // 留空时填 TWD
		"order_number":        "P20261130120000ABCD",
		"bank_transaction_id": "LTWP20261130000001",
		"details":             "LION0000ABCD",
		"three_domain_secure": true,
	}
	for k, v := range want {
		if sent[k] != v {
			t.Fatalf("%s = %v, want %v (body %s)", k, sent[k], v, rec.Body)
		}
	}
	if _, ok := sent["delay_capture_in_days"]; ok {
		t.Fatalf("delay_capture_in_days must be omitted when 0")
	}
	ch := sent["cardholder"].(map[string]any)
	for _, k := range []string{"zip_code", "address", "national_id"} {
		if v, ok := ch[k]; !ok || v != "" {
			t.Fatalf("cardholder.%s must be present as empty string, got %v (present=%v)", k, v, ok)
		}
	}
	if _, ok := ch["phone_number_country_code"]; ok {
		t.Fatalf("phone_number_country_code must be omitted when empty")
	}
	if ch["phone_number"] != "+886900000000" || ch["name"] != "Test User" || ch["email"] != "user@example.com" {
		t.Fatalf("cardholder = %v", ch)
	}
	ru := sent["result_url"].(map[string]any)
	if ru["frontend_redirect_url"] != "https://example.com/return" || ru["backend_notify_url"] != "https://example.com/notify" || ru["go_back_url"] != "https://example.com/back" {
		t.Fatalf("result_url = %v", ru)
	}
}

func TestPayByPrime_KeepsExplicitCurrencyAndOmitsResultURL(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	if _, err := c.PayByPrime(context.Background(), PayByPrimeRequest{Prime: "p", Amount: 100, Currency: "USD", DelayCaptureInDays: -1}); err != nil {
		t.Fatalf("PayByPrime: %v", err)
	}
	var sent map[string]any
	_ = json.Unmarshal(rec.Body, &sent)
	if sent["currency"] != "USD" {
		t.Fatalf("currency = %v", sent["currency"])
	}
	if _, ok := sent["result_url"]; ok {
		t.Fatalf("result_url must be omitted when nil")
	}
	if sent["delay_capture_in_days"] != float64(-1) {
		t.Fatalf("delay_capture_in_days = %v", sent["delay_capture_in_days"])
	}
	if sent["three_domain_secure"] != false {
		t.Fatalf("three_domain_secure must be sent: %v", sent["three_domain_secure"])
	}
}

func TestPayByPrime_DecodesRedirectResponse(t *testing.T) {
	srv, _ := newRecordingServer(t, 200, `{
	  "status":0,"msg":"Success","rec_trade_id":"D20261130ABCDEF","bank_transaction_id":"LTWP20261130000001",
	  "bank_order_number":"BO-1","auth_code":"123456","amount":1200,"currency":"TWD","order_number":"P20261130120000ABCD",
	  "acquirer":"TW_CTBC","card_identifier":"cid-1","transaction_time_millis":1764475200000,
	  "bank_result_code":"","bank_result_msg":"","payment_url":"https://sandbox.example/3ds/xyz",
	  "card_info":{"bin_code":"424242","last_four":"4242","issuer":"Bank","issuer_zh_tw":"银行","bank_id":"","funding":0,"type":1,"level":"","country":"UNITED KINGDOM","country_code":"GB","expiry_date":"203012"},
	  "transaction_method_details":{"transaction_method_reference":"REQUEST","transaction_method":"3D"}}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	r, err := c.PayByPrime(context.Background(), PayByPrimeRequest{Prime: "p", Amount: 1200})
	if err != nil {
		t.Fatalf("PayByPrime: %v", err)
	}
	if r.Status != 0 || r.RecTradeID != "D20261130ABCDEF" || r.BankTransactionID != "LTWP20261130000001" ||
		r.PaymentURL != "https://sandbox.example/3ds/xyz" || r.Amount != 1200 || r.OrderNumber != "P20261130120000ABCD" ||
		r.TransactionTimeMillis != 1764475200000 || r.Acquirer != "TW_CTBC" || r.AuthCode != "123456" || r.BankOrderNumber != "BO-1" {
		t.Fatalf("decoded: %+v", r)
	}
	if r.CardInfo.LastFour != "4242" || r.CardInfo.Funding != "0" || r.CardInfo.Type != "1" || r.CardInfo.CountryCode != "GB" {
		t.Fatalf("card_info: %+v", r.CardInfo)
	}
	if len(r.TransactionMethodDetails) == 0 {
		t.Fatalf("transaction_method_details not kept")
	}
}

func TestPayByPrime_NonZeroStatusIsNotGoError(t *testing.T) {
	srv, _ := newRecordingServer(t, 200, `{"status":10003,"msg":"Card Error","bank_result_code":"05","bank_result_msg":"Do not honor"}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	r, err := c.PayByPrime(context.Background(), PayByPrimeRequest{Prime: "p", Amount: 1})
	if err != nil {
		t.Fatalf("non-zero status must not be a Go error: %v", err)
	}
	if r.Status != 10003 || r.Msg != "Card Error" || r.BankResultCode != "05" {
		t.Fatalf("decoded: %+v", r)
	}
}

func TestPayByPrime_RequiresPrime(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	_, err := c.PayByPrime(context.Background(), PayByPrimeRequest{Amount: 1})
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("want ErrInvalidRequest, got %v", err)
	}
	if rec.Method != "" {
		t.Fatalf("must not call the API without prime")
	}
}

func TestFlexString_AcceptsStringNumberBoolNull(t *testing.T) {
	var v struct {
		A, B, C, D, E FlexString
	}
	if err := json.Unmarshal([]byte(`{"A":"901","B":901,"C":true,"D":null,"E":12345678901234567890}`), &v); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if v.A != "901" || v.B != "901" || v.C != "true" || v.D != "" || v.E != "12345678901234567890" {
		t.Fatalf("got %+v", v)
	}
}
