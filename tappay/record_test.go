package tappay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestQueryRecords_RequestBody(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":2,"msg":"No more records","trade_records":[]}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	start := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	status := RecordStatusOK
	r, err := c.QueryRecords(context.Background(), QueryRecordsRequest{
		RecordsPerPage: MaxRecordsPerPage,
		Page:           0,
		Filters: RecordFilters{
			Time:              TimeRangeOf(start, start.Add(5*24*time.Hour)),
			OrderNumber:       "P20261130120000ABCD",
			BankTransactionID: "LTWP20261130000001",
			RecTradeID:        "D1",
			RecordStatus:      &status,
		},
		OrderBy: &OrderBy{Attribute: "time", IsDescending: true},
	})
	if err != nil {
		t.Fatalf("QueryRecords: %v", err)
	}
	if r.Status != StatusNoMoreRecords {
		t.Fatalf("status = %d", r.Status)
	}
	if rec.Path != PathRecord || rec.APIKey != testPartnerKey {
		t.Fatalf("path=%s key=%s", rec.Path, rec.APIKey)
	}
	var sent struct {
		PartnerKey     string `json:"partner_key"`
		RecordsPerPage *int   `json:"records_per_page"`
		Page           *int   `json:"page"`
		Filters        struct {
			Time              map[string]int64 `json:"time"`
			OrderNumber       string           `json:"order_number"`
			BankTransactionID string           `json:"bank_transaction_id"`
			RecTradeID        string           `json:"rec_trade_id"`
			MerchantID        []string         `json:"merchant_id"`
			RecordStatus      *int             `json:"record_status"`
		} `json:"filters"`
		OrderBy map[string]any `json:"order_by"`
	}
	if err := json.Unmarshal(rec.Body, &sent); err != nil {
		t.Fatalf("body: %v", err)
	}
	if sent.PartnerKey != testPartnerKey || sent.RecordsPerPage == nil || *sent.RecordsPerPage != 200 || sent.Page == nil || *sent.Page != 0 {
		t.Fatalf("paging/key: %s", rec.Body)
	}
	if sent.Filters.Time["start_time"] != start.UnixMilli() || sent.Filters.Time["end_time"] != start.Add(5*24*time.Hour).UnixMilli() {
		t.Fatalf("time = %v", sent.Filters.Time)
	}
	if sent.Filters.OrderNumber != "P20261130120000ABCD" || sent.Filters.BankTransactionID != "LTWP20261130000001" || sent.Filters.RecTradeID != "D1" {
		t.Fatalf("filters: %s", rec.Body)
	}
	if len(sent.Filters.MerchantID) != 1 || sent.Filters.MerchantID[0] != testMerchantID {
		t.Fatalf("merchant_id default not applied: %v", sent.Filters.MerchantID)
	}
	if sent.Filters.RecordStatus == nil || *sent.Filters.RecordStatus != RecordStatusOK {
		t.Fatalf("record_status = %v", sent.Filters.RecordStatus)
	}
	if sent.OrderBy["attribute"] != "time" || sent.OrderBy["is_descending"] != true {
		t.Fatalf("order_by = %v", sent.OrderBy)
	}
}

func TestQueryRecords_ExplicitMerchantIDsAndOmittedOptionals(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0,"trade_records":[]}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	_, err := c.QueryRecords(context.Background(), QueryRecordsRequest{
		Filters: RecordFilters{Time: TimeRange{StartTime: 1, EndTime: 2}, MerchantID: []string{"m_a", "m_b"}},
	})
	if err != nil {
		t.Fatalf("QueryRecords: %v", err)
	}
	var sent map[string]any
	_ = json.Unmarshal(rec.Body, &sent)
	if _, ok := sent["records_per_page"]; ok {
		t.Fatalf("records_per_page must be omitted when 0")
	}
	if _, ok := sent["order_by"]; ok {
		t.Fatalf("order_by must be omitted when nil")
	}
	f := sent["filters"].(map[string]any)
	for _, k := range []string{"record_status", "order_number", "rec_trade_id", "bank_transaction_id", "amount"} {
		if _, ok := f[k]; ok {
			t.Fatalf("filters.%s must be omitted when empty", k)
		}
	}
	m := f["merchant_id"].([]any)
	if len(m) != 2 || m[0] != "m_a" || m[1] != "m_b" {
		t.Fatalf("merchant_id = %v", m)
	}
}

func TestQueryRecords_RecordStatusZeroIsSent(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	zero := RecordStatusAuth
	if _, err := c.QueryRecords(context.Background(), QueryRecordsRequest{Filters: RecordFilters{Time: TimeRange{1, 2}, RecordStatus: &zero}}); err != nil {
		t.Fatal(err)
	}
	var sent map[string]map[string]any
	_ = json.Unmarshal(rec.Body, &sent)
	if v, ok := sent["filters"]["record_status"]; !ok || v != float64(0) {
		t.Fatalf("record_status 0 must be sent, got %v (present=%v)", v, ok)
	}
}

func TestQueryRecords_DecodesRecords(t *testing.T) {
	srv, _ := newRecordingServer(t, 200, `{"status":0,"msg":"Success","records_per_page":200,"page":0,"total_page_count":1,"number_of_transactions":2,
	  "trade_records":[
	    {"rec_trade_id":"D1","merchant_id":"merchant_for_test","order_number":"P1","bank_transaction_id":"LTWP1-1","bank_order_number":"BO1",
	     "record_status":2,"amount":700,"original_amount":1000,"refunded_amount":300,"currency":"TWD","is_captured":true,
	     "cap_millis":1764475300000,"time":1764475200000,"transaction_complete_millis":1764475210000,"payment_method":"direct_pay","three_domain_secure":true,"auth_code":"A1",
	     "details":"LION0001","bank_result_code":"00","bank_result_msg":"ok","card_info":{"last_four":"4242","funding":"0"},
	     "cardholder":{"name":"x","email":"y"}},
	    {"rec_trade_id":"D2","record_status":-1,"amount":1000,"original_amount":1000,"refunded_amount":0,"is_captured":false}
	  ]}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	r, err := c.QueryRecords(context.Background(), QueryRecordsRequest{Filters: RecordFilters{Time: TimeRange{1, 2}}})
	if err != nil {
		t.Fatalf("QueryRecords: %v", err)
	}
	if r.Status != 0 || r.TotalPageCount != 1 || r.NumberOfTransactions != 2 || r.RecordsPerPage != 200 || len(r.TradeRecords) != 2 {
		t.Fatalf("envelope: %+v", r)
	}
	a := r.TradeRecords[0]
	if a.RecTradeID != "D1" || a.MerchantID != testMerchantID || a.OrderNumber != "P1" || a.BankTransactionID != "LTWP1-1" ||
		a.RecordStatus != RecordStatusPartialRefunded || a.Amount != 700 || a.OriginalAmount != 1000 || a.RefundedAmount != 300 ||
		!a.IsCaptured || a.CapMillis != 1764475300000 || a.Time != 1764475200000 || a.TransactionCompleteMillis != 1764475210000 || !a.ThreeDomainSecure ||
		a.Currency != "TWD" || a.PaymentMethod != "direct_pay" || a.BankResultCode != "00" || a.CardInfo.LastFour != "4242" {
		t.Fatalf("record[0]: %+v", a)
	}
	if b := r.TradeRecords[1]; b.RecordStatus != RecordStatusError || b.IsCaptured || b.TransactionCompleteMillis != 0 {
		t.Fatalf("record[1]: %+v", b)
	}
}

func TestQueryRecords_RequiresTime(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	if _, err := c.QueryRecords(context.Background(), QueryRecordsRequest{Filters: RecordFilters{OrderNumber: "P1"}}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("want ErrInvalidRequest, got %v", err)
	}
	if rec.Method != "" {
		t.Fatalf("must not call the API")
	}
}

// pagedServer 按请求里的 page 返回预设的响应，并记录请求过的页码。
func pagedServer(t *testing.T, pages map[int]string) (*httptest.Server, *[]int) {
	t.Helper()
	var seen []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req struct {
			Page int `json:"page"`
		}
		_ = json.Unmarshal(b, &req)
		seen = append(seen, req.Page)
		body, ok := pages[req.Page]
		if !ok {
			body = `{"status":2,"trade_records":[]}`
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func recJSON(id string) string { return fmt.Sprintf(`{"rec_trade_id":%q,"record_status":1}`, id) }

func TestQueryAllRecords_StopsAtTotalPageCount(t *testing.T) {
	srv, seen := pagedServer(t, map[int]string{
		0: `{"status":0,"total_page_count":2,"trade_records":[` + recJSON("D1") + `,` + recJSON("D2") + `]}`,
		1: `{"status":0,"total_page_count":2,"page":1,"trade_records":[` + recJSON("D3") + `]}`,
	})
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	r, err := c.QueryAllRecords(context.Background(), QueryRecordsRequest{RecordsPerPage: 2, Filters: RecordFilters{Time: TimeRange{1, 2}}}, 10)
	if err != nil {
		t.Fatalf("QueryAllRecords: %v", err)
	}
	if len(*seen) != 2 || r.Status != StatusSuccess || len(r.TradeRecords) != 3 || r.TradeRecords[2].RecTradeID != "D3" {
		t.Fatalf("seen=%v resp=%+v", *seen, r)
	}
}

func TestQueryAllRecords_StopsAtNoMoreRecordsKeepingItsRecords(t *testing.T) {
	// 没有 total_page_count；最后一页 status=2 且仍带记录。
	srv, seen := pagedServer(t, map[int]string{
		0: `{"status":0,"trade_records":[` + recJSON("D1") + `]}`,
		1: `{"status":2,"msg":"No more records","trade_records":[` + recJSON("D2") + `]}`,
	})
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	r, err := c.QueryAllRecords(context.Background(), QueryRecordsRequest{Filters: RecordFilters{Time: TimeRange{1, 2}}}, 0)
	if err != nil {
		t.Fatalf("QueryAllRecords: %v", err)
	}
	if len(*seen) != 2 || r.Status != StatusNoMoreRecords || len(r.TradeRecords) != 2 {
		t.Fatalf("seen=%v resp=%+v", *seen, r)
	}
}

func TestQueryAllRecords_PageFailureReturnsStatus(t *testing.T) {
	srv, _ := pagedServer(t, map[int]string{
		0: `{"status":0,"trade_records":[` + recJSON("D1") + `]}`,
		1: `{"status":822,"msg":"time range too long"}`,
	})
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	r, err := c.QueryAllRecords(context.Background(), QueryRecordsRequest{Filters: RecordFilters{Time: TimeRange{1, 2}}}, 5)
	if err != nil {
		t.Fatalf("QueryAllRecords: %v", err)
	}
	if r.Status != 822 || len(r.TradeRecords) != 1 {
		t.Fatalf("resp=%+v", r)
	}
}

func TestQueryAllRecords_MaxPages(t *testing.T) {
	srv, seen := pagedServer(t, map[int]string{
		0: `{"status":0,"trade_records":[` + recJSON("D1") + `]}`,
		1: `{"status":0,"trade_records":[` + recJSON("D2") + `]}`,
		2: `{"status":0,"trade_records":[` + recJSON("D3") + `]}`,
	})
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	_, err := c.QueryAllRecords(context.Background(), QueryRecordsRequest{Filters: RecordFilters{Time: TimeRange{1, 2}}}, 2)
	if !errors.Is(err, ErrTooManyPages) || len(*seen) != 2 {
		t.Fatalf("err=%v seen=%v", err, *seen)
	}
}

func TestQueryAllRecords_NetworkErrorPropagates(t *testing.T) {
	srv, _ := newRecordingServer(t, 503, `unavailable`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	_, err := c.QueryAllRecords(context.Background(), QueryRecordsRequest{Filters: RecordFilters{Time: TimeRange{1, 2}}}, 5)
	if !errors.Is(err, ErrServerError) {
		t.Fatalf("want ErrServerError, got %v", err)
	}
}

func TestTradeHistory_RequestAndDecode(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0,"msg":"Success","rec_trade_id":"D1","currency":"901","trade_history":[
	  {"action":0,"amount":1000,"millis":1764475200000,"success":true,"is_pending":false,"bank_result_code":"00","bank_result_msg":"approved"},
	  {"action":1,"amount":1000,"millis":1764475300000,"success":true,"is_pending":false},
	  {"action":3,"amount":300,"millis":1764475400000,"success":true,"is_pending":true,"refund_id":"RF1","bank_refund_id":"R0123456789ABCDEF01","bank_transaction_millis":1764475401000}
	]}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	r, err := c.TradeHistory(context.Background(), TradeHistoryRequest{RecTradeID: "D1"})
	if err != nil {
		t.Fatalf("TradeHistory: %v", err)
	}
	if rec.Path != PathTradeHistory || rec.APIKey != testPartnerKey {
		t.Fatalf("path=%s key=%s", rec.Path, rec.APIKey)
	}
	var sent map[string]any
	_ = json.Unmarshal(rec.Body, &sent)
	if sent["rec_trade_id"] != "D1" || sent["partner_key"] != testPartnerKey || len(sent) != 2 {
		t.Fatalf("body = %s", rec.Body)
	}
	if r.Status != 0 || r.RecTradeID != "D1" || r.Currency != "901" || len(r.TradeHistory) != 3 {
		t.Fatalf("envelope: %+v", r)
	}
	if h := r.TradeHistory[0]; h.Action != ActionAuth || !h.Success || h.BankResultCode != "00" {
		t.Fatalf("history[0]: %+v", h)
	}
	h := r.TradeHistory[2]
	if h.Action != ActionRefund || h.Amount != 300 || !h.Success || !h.IsPending || h.RefundID != "RF1" ||
		h.BankRefundID != "R0123456789ABCDEF01" || h.Millis != 1764475400000 || h.BankTransactionMillis != 1764475401000 {
		t.Fatalf("history[2]: %+v", h)
	}
}

func TestTradeHistory_NumericCurrencyAccepted(t *testing.T) {
	srv, _ := newRecordingServer(t, 200, `{"status":0,"currency":901,"trade_history":[]}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	r, err := c.TradeHistory(context.Background(), TradeHistoryRequest{RecTradeID: "D1"})
	if err != nil || r.Currency != "901" {
		t.Fatalf("got %+v, %v", r, err)
	}
}

func TestTradeHistory_RequiresRecTradeID(t *testing.T) {
	srv, rec := newRecordingServer(t, 200, `{"status":0}`)
	c := NewClient(testPartnerKey, testMerchantID, Sandbox, WithBaseURL(srv.URL))
	if _, err := c.TradeHistory(context.Background(), TradeHistoryRequest{}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("want ErrInvalidRequest, got %v", err)
	}
	if rec.Method != "" {
		t.Fatalf("must not call the API")
	}
}
