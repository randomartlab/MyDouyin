package dy

import (
	"encoding/json"
	"slices"
	"strings"
)

// commerceMarks are an aweme's 带货 and 商单 marks beyond is_ads (#909): a
// product anchor, promotions, 星图. Each is kept raw, so a field Douyin sends
// in a shape not expected here never fails the aweme around it; most videos
// leave them out, null or empty.
type commerceMarks struct {
	AnchorInfo    json.RawMessage `json:"anchor_info"`
	Anchors       json.RawMessage `json:"anchors"`
	Promotions    json.RawMessage `json:"simple_promotions"` // a JSON list, often inside a string
	PromoOther    json.RawMessage `json:"promotion_other_info"`
	WithPromo     json.RawMessage `json:"with_promotional_content"`
	CommerceCard  json.RawMessage `json:"is_commerce_card"`
	CommerceInfo  json.RawMessage `json:"commerce_info"`
	StarAtlas     json.RawMessage `json:"is_star_atlas"`
	StarAtlasInfo json.RawMessage `json:"star_atlas_info"`
	AdInfo        json.RawMessage `json:"ad_info"`
	RawAd         json.RawMessage `json:"raw_ad_data"`
}

// commerce reports whether m marks a 挂车带货 or 商单 video. Anchors count
// only for a product: a place (POI), a 剪映 template, a mini game or music is
// a normal video's.
func (m commerceMarks) commerce() bool {
	if productAnchor(m.AnchorInfo) || productAnchor(m.Anchors) {
		return true
	}
	for _, raw := range []json.RawMessage{m.Promotions, m.PromoOther, m.WithPromo, m.CommerceCard, m.StarAtlas, m.StarAtlasInfo, m.AdInfo, m.RawAd} {
		if truthy(raw) {
			return true
		}
	}
	// commerce_info comes on ordinary videos too, its flags off: only an
	// is_… or has_… flag set counts.
	obj, _ := object(m.CommerceInfo)
	for k, v := range obj {
		if (strings.HasPrefix(k, "is_") || strings.HasPrefix(k, "has_")) && truthy(v) {
			return true
		}
	}
	return false
}

// productAnchorTypes are anchor_info types of a product card (#909).
var productAnchorTypes = map[int]bool{3: true, 33: true}

// productAnchor reports whether raw, one anchor or a list of them, has a
// product: a product type, or extra naming a product, commodity, goods or an
// e-commerce (ec_) key.
func productAnchor(raw json.RawMessage) bool {
	type anchor struct {
		Type  int             `json:"type"`
		Extra json.RawMessage `json:"extra"` // JSON, often inside a string
	}
	var list []anchor
	if json.Unmarshal(raw, &list) != nil {
		var one anchor
		if json.Unmarshal(raw, &one) != nil {
			return false
		}
		list = []anchor{one}
	}
	for _, a := range list {
		if productAnchorTypes[a.Type] {
			return true
		}
		extra, _ := object(a.Extra)
		for k := range extra {
			k = strings.ToLower(k)
			if strings.HasPrefix(k, "ec_") || strings.Contains(k, "product_id") || strings.Contains(k, "commodity") || strings.Contains(k, "goods") {
				return true
			}
		}
	}
	return false
}

// unquote is raw's JSON inside, when raw is a string holding JSON.
func unquote(raw json.RawMessage) json.RawMessage {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if t := strings.TrimSpace(s); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			return json.RawMessage(t)
		}
	}
	return raw
}

// object is raw as a JSON object, raw or inside a string.
func object(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	var m map[string]json.RawMessage
	return m, json.Unmarshal(unquote(raw), &m) == nil
}

// truthy reports whether raw says something: true, a number not 0, a
// string other than "", "0" or "false", or a list or object with any of
// those in it. null and the empty are nothing.
func truthy(raw json.RawMessage) bool {
	var v any
	return json.Unmarshal(unquote(raw), &v) == nil && truthyValue(v)
}

func truthyValue(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		if t := strings.TrimSpace(x); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			return truthy(json.RawMessage(t))
		}
		return !slices.Contains([]string{"", "0", "false", "null"}, strings.ToLower(strings.TrimSpace(x)))
	case []any:
		return slices.ContainsFunc(x, truthyValue)
	case map[string]any:
		for _, e := range x {
			if truthyValue(e) {
				return true
			}
		}
	}
	return false
}
