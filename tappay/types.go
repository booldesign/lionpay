package tappay

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// 响应外层 status 的两个特殊值。其余非 0 值都是 TapPay 的错误码，原样交给调用方分类。
const (
	StatusSuccess = 0
	// StatusNoMoreRecords 只出现在交易查询和对账查询：当前条件下没有更多记录（列表到底）。不是错误，这时响应里仍可能带着记录。
	StatusNoMoreRecords = 2
)

// FlexString 接受 JSON 字符串、数字、布尔值或 null，统一存成字符串。
// 用在官方文档类型写得不一致的字段上（例如 card_info 的 funding、type 文档写 int，
// 操作历史的 currency 文档写 int 而示例返回字符串），避免某个展示用字段类型变了导致整个响应解析失败。
type FlexString string

// UnmarshalJSON 实现 json.Unmarshaler。
func (f *FlexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = ""
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = FlexString(s)
		return nil
	}
	// 数字、布尔值、对象、数组：保留原文（解码器交进来的已是合法 JSON；数字不经过 float64，避免大整数丢精度）。
	*f = FlexString(b)
	return nil
}

// String 返回字符串值。
func (f FlexString) String() string { return string(f) }

// CardInfo 是响应里的卡片信息（只有展示用元数据，没有完整卡号）。
// 字段类型官方文档写得不一致，全部用 FlexString 接收。
type CardInfo struct {
	BinCode     FlexString `json:"bin_code"`     // 卡号前六位
	LastFour    FlexString `json:"last_four"`    // 卡号后四位
	Issuer      FlexString `json:"issuer"`       // 发卡行
	IssuerZhTw  FlexString `json:"issuer_zh_tw"` // 发卡行中文名
	BankID      FlexString `json:"bank_id"`
	Funding     FlexString `json:"funding"` // 0 信用卡、1 借记卡（文档写 int）
	Type        FlexString `json:"type"`    // 卡别代码（文档写 int）
	Level       FlexString `json:"level"`
	Country     FlexString `json:"country"`
	CountryCode FlexString `json:"country_code"`
	ExpiryDate  FlexString `json:"expiry_date"`
}

// redactKeys 是调试日志里要遮住的字段（任意层级）。
var redactKeys = map[string]bool{
	"partner_key":           true,
	"prime":                 true,
	"cardholder":            true,
	"result_url":            true,
	"frontend_redirect_url": true,
	"backend_notify_url":    true,
	"go_back_url":           true,
	"card_secret":           true,
	"card_key":              true,
	"card_token":            true,
}

// redactJSON 返回遮住敏感字段后的 JSON 文本，仅用于调试日志。不是合法 JSON 时只返回长度。
func redactJSON(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return "<non-JSON body, " + strconv.Itoa(len(raw)) + " bytes>"
	}
	out, err := json.Marshal(redactValue(v))
	if err != nil {
		return "<unprintable body>"
	}
	return string(out)
}

func redactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if redactKeys[k] {
				t[k] = "***"
				continue
			}
			t[k] = redactValue(child)
		}
		return t
	case []any:
		for i, child := range t {
			t[i] = redactValue(child)
		}
		return t
	default:
		return v
	}
}
