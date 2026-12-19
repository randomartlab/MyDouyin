package dy

import (
	"encoding/json"
	"fmt"
	"testing"
)

// 跳过广告带货's 增强过滤 (#909) tells 挂车带货 and 商单 apart from is_ads
// ads, and leaves a place, a 剪映 template, music or a mini game alone.
func TestVideosMarkCommerce(t *testing.T) {
	cases := []struct {
		name         string
		fields       string
		ad, commerce bool
	}{
		{"plain", ``, false, false},
		{"hard ad", `"is_ads":true`, true, false},
		{"cart anchor type", `"anchor_info":{"type":3,"title":"同款好物"}`, false, true},
		{"cart anchor extra in a string", `"anchor_info":{"type":0,"extra":"{\"product_id\":\"3601\"}"}`, false, true},
		{"anchors list with ec_ key", `"anchors":[{"type":0,"extra":{"ec_shop_id":"9"}}]`, false, true},
		{"promotions in a string", `"simple_promotions":"[{\"promotion_id\":\"77\"}]"`, false, true},
		{"star atlas flag", `"is_star_atlas":1`, false, true},
		{"star atlas info", `"star_atlas_info":{"order_id":"12"}`, false, true},
		{"commerce_info ad flag", `"commerce_info":{"is_ad":true}`, false, true},
		{"raw ad data", `"raw_ad_data":"{\"creative_id\":5}"`, false, true},

		{"POI anchor", `"anchor_info":{"type":2,"title":"西湖","extra":"{\"poi_id\":\"6601\",\"poi_name\":\"西湖\"}"}`, false, false},
		{"剪映 template anchor", `"anchor_info":{"type":28,"title":"剪映","extra":{"template_id":"7000"}}`, false, false},
		{"mini game anchor", `"anchors":[{"type":1001,"extra":"{\"app_id\":\"tt1\"}"}]`, false, false},
		{"music and empty marks", `"music":{"title":"原声"},"simple_promotions":"[]","promotion_other_info":null,"star_atlas_info":{},"is_star_atlas":0,"with_promotional_content":false,"ad_info":"","raw_ad_data":"0"`, false, false},
		{"commerce_info flags off", `"commerce_info":{"is_ad":false,"has_goods":0,"head_image_list":null,"show_type":1}`, false, false},
		{"unexpected shapes", `"anchor_info":"oops","anchors":7,"is_commerce_card":"false"`, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw := `{"aweme_id":"1","video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?1"]}}}`
			if c.fields != "" {
				raw = fmt.Sprintf(`{"aweme_id":"1",%s,"video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?1"]}}}`, c.fields)
			}
			var list []aweme
			if err := json.Unmarshal([]byte("["+raw+"]"), &list); err != nil {
				t.Fatal(err)
			}
			vs := videos(list)
			if len(vs) != 1 {
				t.Fatalf("got %d videos", len(vs))
			}
			if vs[0].Ad != c.ad || vs[0].Commerce != c.commerce {
				t.Fatalf("Ad %v Commerce %v, want %v %v", vs[0].Ad, vs[0].Commerce, c.ad, c.commerce)
			}
		})
	}
}
