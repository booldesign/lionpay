package tappay

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestReconciliation_RequestBody(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0,"msg":"Success","reconciliation_datas":[]}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	_, err := c.Reconciliation(context.Background(), ReconciliationRequest{
		StartTimeMillis:    1766332800000,
		EndTimeMillis:      1766419200000,
		TransactionActions: []string{TransactionActionCapture, TransactionActionRefund},
		MerchantIDs:        []string{"m_a", "m_b"},
		RecordsPerPage:     MaxReconciliationRecordsPerPage,
		Page:               3,
	})
	if err != nil {
		t.Fatalf("Reconciliation: %v", err)
	}
	if PathReconciliation != "/tpc/transaction/reconciliation" {
		t.Fatalf("path changed: %s", PathReconciliation)
	}
	if rec.Method != "POST" || rec.Path != PathReconciliation || rec.APIKey != testPartnerKey {
		t.Fatalf("method=%s path=%s key=%s", rec.Method, rec.Path, rec.APIKey)
	}
	var sent struct {
		PartnerKey         string   `json:"partner_key"`
		StartTimeMillis    int64    `json:"start_time_millis"`
		EndTimeMillis      int64    `json:"end_time_millis"`
		TransactionActions []string `json:"transaction_actions"`
		MerchantIDs        []string `json:"merchant_ids"`
		RecordsPerPage     *int     `json:"records_per_page"`
		Page               *int     `json:"page"`
	}
	if err := json.Unmarshal(rec.Body, &sent); err != nil {
		t.Fatalf("body: %v", err)
	}
	if sent.PartnerKey != testPartnerKey || sent.StartTimeMillis != 1766332800000 || sent.EndTimeMillis != 1766419200000 {
		t.Fatalf("key/time: %s", rec.Body)
	}
	if len(sent.TransactionActions) != 2 || sent.TransactionActions[0] != "CAPTURE" || sent.TransactionActions[1] != "REFUND" {
		t.Fatalf("transaction_actions = %v", sent.TransactionActions)
	}
	if len(sent.MerchantIDs) != 2 || sent.MerchantIDs[0] != "m_a" || sent.MerchantIDs[1] != "m_b" {
		t.Fatalf("merchant_ids = %v", sent.MerchantIDs)
	}
	if sent.RecordsPerPage == nil || *sent.RecordsPerPage != 200 || sent.Page == nil || *sent.Page != 3 {
		t.Fatalf("paging: %s", rec.Body)
	}
	var keys map[string]any
	_ = json.Unmarshal(rec.Body, &keys)
	if len(keys) != 7 {
		t.Fatalf("unexpected keys in body: %s", rec.Body)
	}
}

func TestReconciliation_OmittedOptionals(t *testing.T) {
	for name, req := range map[string]ReconciliationRequest{
		"nil":   {StartTimeMillis: 1, EndTimeMillis: 2},
		"empty": {StartTimeMillis: 1, EndTimeMillis: 2, MerchantIDs: []string{}, TransactionActions: []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			srv, rec := newRecordingServer(t, 200, `{"status":0}`)
			// 构造时的商户号不会自动填进 merchant_ids。
			c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
			if _, err := c.Reconciliation(context.Background(), req); err != nil {
				t.Fatalf("Reconciliation: %v", err)
			}
			var sent map[string]any
			if err := json.Unmarshal(rec.Body, &sent); err != nil {
				t.Fatalf("body: %v", err)
			}
			for _, k := range []string{"merchant_ids", "transaction_actions", "records_per_page"} {
				if _, ok := sent[k]; ok {
					t.Fatalf("%s must be omitted when empty: %s", k, rec.Body)
				}
			}
			if v, ok := sent["page"]; !ok || v != float64(0) {
				t.Fatalf("page 0 must be sent: %s", rec.Body)
			}
			if sent["partner_key"] != testPartnerKey || sent["start_time_millis"] != float64(1) || sent["end_time_millis"] != float64(2) || len(sent) != 4 {
				t.Fatalf("body = %s", rec.Body)
			}
		})
	}
}

func TestReconciliation_DecodesRows(t *testing.T) {
	// 第一行是沙盒实测到的全部字段，外加两个没见过的字段；第二行是失败的退款，金额带小数，大部分字段缺失。
	srv, _ := newRecordingServer(t, 200, `{"status":0,"msg":"Success","page":1,"total_page_count":3,"number_of_transactions":402,"some_new_envelope_field":{"a":1},
	  "reconciliation_datas":[
	    {"acquirer":"TW_ESUN","auth_amount":1200,"auth_code":"A12345","auth_millis":1766390400000,"bank_transaction_id":"LTWP20261222000001",
	     "bank_transaction_millis":1766390401000,"card_type":1,"currency":"TWD","instalment_info":{"number_of_instalments":3,"extra":true},
	     "is_kyc_verified":true,"merchant_description":"LION0001","merchant_id":"merchant_for_test","millis":1766417400000,
	     "order_number":"P20261222120000ABCD","partial_card_number":"424242******4242","pay_info":{"method":"credit_card","bin_code":"424242"},
	     "payment_method":"direct_pay","rec_trade_id":"D20261222ABC","redeem_info":{"offset_amount":"0"},"store_id":"S01","store_name":"門市",
	     "tip_amount":0,"trade_amount":1200,"transaction_action":"CAPTURE","transaction_result":true,
	     "some_new_field":"x","another_new_field":[1,2,3]},
	    {"rec_trade_id":"D20261222ABC","order_number":"P20261222120000ABCD","transaction_action":"REFUND","transaction_result":false,
	     "trade_amount":300.50,"auth_amount":1200.00,"tip_amount":0.0,"redeem_info":{"offset_amount":10.5},"millis":1766420000000,
	     "card_type":"1","store_id":12,"store_name":null,"pay_info":null,"instalment_info":null}
	  ]}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	r, err := c.Reconciliation(context.Background(), ReconciliationRequest{StartTimeMillis: 1, EndTimeMillis: 2, Page: 1})
	if err != nil {
		t.Fatalf("Reconciliation: %v", err)
	}
	if r.Status != StatusSuccess || r.Msg != "Success" || r.Page != 1 || r.TotalPageCount != 3 || r.NumberOfTransactions != 402 || len(r.ReconciliationDatas) != 2 {
		t.Fatalf("envelope: %+v", r)
	}
	a := r.ReconciliationDatas[0]
	if a.Acquirer != "TW_ESUN" || a.AuthAmount != "1200" || a.AuthCode != "A12345" || a.AuthMillis != 1766390400000 ||
		a.BankTransactionID != "LTWP20261222000001" || a.BankTransactionMillis != 1766390401000 || a.CardType != "1" ||
		a.Currency != "TWD" || a.InstalmentInfo.NumberOfInstalments != 3 || a.IsKYCVerified != "true" ||
		a.MerchantDescription != "LION0001" || a.MerchantID != testMerchantID || a.Millis != 1766417400000 ||
		a.OrderNumber != "P20261222120000ABCD" || a.PartialCardNumber != "424242******4242" ||
		a.PaymentMethod != "direct_pay" || a.RecTradeID != "D20261222ABC" || a.RedeemInfo.OffsetAmount != "0" ||
		a.StoreID != "S01" || a.StoreName != "門市" || a.TipAmount != "0" || a.TradeAmount != "1200" ||
		a.TransactionAction != TransactionActionCapture || !a.TransactionResult {
		t.Fatalf("row[0]: %+v", a)
	}
	var payInfo map[string]string
	if err := json.Unmarshal(a.PayInfo, &payInfo); err != nil || payInfo["method"] != "credit_card" || payInfo["bin_code"] != "424242" {
		t.Fatalf("row[0].pay_info = %s (%v)", a.PayInfo, err)
	}
	if n, err := a.TradeAmount.Int64(); err != nil || n != 1200 {
		t.Fatalf("row[0].trade_amount Int64 = %d, %v", n, err)
	}

	b := r.ReconciliationDatas[1]
	if b.RecTradeID != a.RecTradeID || b.TransactionAction != TransactionActionRefund || b.TransactionResult ||
		b.TradeAmount != "300.50" || b.AuthAmount != "1200.00" || b.TipAmount != "0.0" || b.RedeemInfo.OffsetAmount != "10.5" ||
		b.Millis != 1766420000000 || b.CardType != "1" || b.StoreID != "12" || b.StoreName != "" ||
		b.InstalmentInfo.NumberOfInstalments != 0 || b.Currency != "" || b.IsKYCVerified != "" {
		t.Fatalf("row[1]: %+v", b)
	}
	if f, err := b.TradeAmount.Float64(); err != nil || f != 300.5 {
		t.Fatalf("row[1].trade_amount Float64 = %v, %v", f, err)
	}
	if s := string(b.PayInfo); s != "" && s != "null" {
		t.Fatalf("row[1].pay_info = %s", s)
	}
}

func TestReconciliation_AmountForms(t *testing.T) {
	for name, tc := range map[string]struct {
		raw     string
		want    FlexNumber
		wantErr bool
	}{
		"integer":       {raw: `1200`, want: "1200"},
		"decimal":       {raw: `1200.00`, want: "1200.00"},
		"fraction":      {raw: `0.5`, want: "0.5"},
		"zero":          {raw: `0`, want: "0"},
		"null":          {raw: `null`, want: ""},
		"numericString": {raw: `"1200"`, want: "1200"},
		"emptyString":   {raw: `""`, want: ""},
		"boolean":       {raw: `true`, wantErr: true},
		"notANumber":    {raw: `"abc"`, wantErr: true},
		"object":        {raw: `{"v":1}`, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := newRecordingServer(t, 200, `{"status":0,"reconciliation_datas":[{"rec_trade_id":"D1","trade_amount":`+tc.raw+`}]}`)
			c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
			r, err := c.Reconciliation(context.Background(), ReconciliationRequest{StartTimeMillis: 1, EndTimeMillis: 2})
			if tc.wantErr {
				assertOutcomeUnknown(t, err)
				return
			}
			if err != nil {
				t.Fatalf("Reconciliation: %v", err)
			}
			if got := r.ReconciliationDatas[0].TradeAmount; got != tc.want {
				t.Fatalf("trade_amount = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReconciliation_NonZeroStatusIsNotError(t *testing.T) {
	for name, tc := range map[string]struct {
		body       string
		wantStatus int
		wantRows   int
	}{
		"endOfListEmpty":    {body: `{"status":2,"msg":"No more records","reconciliation_datas":[]}`, wantStatus: StatusNoMoreRecords},
		"endOfListNoArray":  {body: `{"status":2,"msg":"No more records"}`, wantStatus: StatusNoMoreRecords},
		"endOfListWithRows": {body: `{"status":2,"reconciliation_datas":[{"rec_trade_id":"D1"}]}`, wantStatus: StatusNoMoreRecords, wantRows: 1},
		"failure":           {body: `{"status":822,"msg":"time range too long"}`, wantStatus: 822},
		"negative":          {body: `{"status":-1,"msg":"error"}`, wantStatus: -1},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := newRecordingServer(t, 200, tc.body)
			c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
			r, err := c.Reconciliation(context.Background(), ReconciliationRequest{StartTimeMillis: 1, EndTimeMillis: 2})
			if err != nil {
				t.Fatalf("want nil error, got %v", err)
			}
			if r.Status != tc.wantStatus || len(r.ReconciliationDatas) != tc.wantRows {
				t.Fatalf("resp = %+v", r)
			}
		})
	}
}

func TestReconciliation_HTTPAndDecodeErrors(t *testing.T) {
	t.Run("http500", func(t *testing.T) {
		srv, _ := newRecordingServer(t, 500, `internal error`)
		c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
		r, err := c.Reconciliation(context.Background(), ReconciliationRequest{StartTimeMillis: 1, EndTimeMillis: 2})
		var he *HTTPError
		if r != nil || !errors.As(err, &he) || !errors.Is(err, ErrServerError) || he.StatusCode != 500 || he.Path != PathReconciliation {
			t.Fatalf("want *HTTPError 500, got %+v %T %v", r, err, err)
		}
	})
	t.Run("http403", func(t *testing.T) {
		srv, _ := newRecordingServer(t, 403, `{"message":"Forbidden"}`)
		c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
		_, err := c.Reconciliation(context.Background(), ReconciliationRequest{StartTimeMillis: 1, EndTimeMillis: 2})
		var he *HTTPError
		if !errors.As(err, &he) || he.StatusCode != 403 || errors.Is(err, ErrServerError) {
			t.Fatalf("want *HTTPError 403, got %T %v", err, err)
		}
	})
	for name, body := range map[string]string{
		"badJSON":       `{"status":0,"reconciliation_datas":[`,
		"notJSON":       `<html>bad gateway</html>`,
		"missingStatus": `{"reconciliation_datas":[]}`,
		"rowsNotArray":  `{"status":0,"reconciliation_datas":"oops"}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := newRecordingServer(t, 200, body)
			c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
			r, err := c.Reconciliation(context.Background(), ReconciliationRequest{StartTimeMillis: 1, EndTimeMillis: 2})
			if r != nil {
				t.Fatalf("resp must be nil on error, got %+v", r)
			}
			assertOutcomeUnknown(t, err)
		})
	}
}

func TestReconciliation_InvalidRequest(t *testing.T) {
	for name, req := range map[string]ReconciliationRequest{
		"noTime":          {},
		"noStart":         {EndTimeMillis: 2},
		"noEnd":           {StartTimeMillis: 1},
		"endBeforeStart":  {StartTimeMillis: 2, EndTimeMillis: 1},
		"perPageTooLarge": {StartTimeMillis: 1, EndTimeMillis: 2, RecordsPerPage: MaxReconciliationRecordsPerPage + 1},
		"perPageNegative": {StartTimeMillis: 1, EndTimeMillis: 2, RecordsPerPage: -1},
		"pageNegative":    {StartTimeMillis: 1, EndTimeMillis: 2, Page: -1},
	} {
		t.Run(name, func(t *testing.T) {
			srv, rec := newRecordingServer(t, 200, `{"status":0}`)
			c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
			if _, err := c.Reconciliation(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("want ErrInvalidRequest, got %v", err)
			}
			if rec.Method != "" {
				t.Fatalf("must not call the API")
			}
		})
	}
}

func TestReconciliation_SameStartAndEndAllowed(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":2}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	if _, err := c.Reconciliation(context.Background(), ReconciliationRequest{StartTimeMillis: 5, EndTimeMillis: 5}); err != nil {
		t.Fatalf("Reconciliation: %v", err)
	}
	if rec.Method == "" {
		t.Fatalf("request must be sent")
	}
}

func TestFlexNumber_Accessors(t *testing.T) {
	if v, err := FlexNumber("1200").Int64(); err != nil || v != 1200 {
		t.Fatalf("Int64(1200) = %d, %v", v, err)
	}
	if _, err := FlexNumber("1200.00").Int64(); err == nil {
		t.Fatal("Int64(1200.00) should fail: not an integer literal")
	}
	if v, err := FlexNumber("1200.50").Float64(); err != nil || v != 1200.5 {
		t.Fatalf("Float64(1200.50) = %v, %v", v, err)
	}
	if _, err := FlexNumber("").Int64(); err == nil {
		t.Fatal("Int64 of the empty value should fail")
	}
	if got := FlexNumber("7").String(); got != "7" {
		t.Fatalf("String() = %q", got)
	}
}
