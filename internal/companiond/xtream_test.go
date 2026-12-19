package companiond

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"douyin/internal/live"
)

func TestXtream(t *testing.T) {
	v := &iptv{ctx: t.Context(), expires: time.Now().Add(time.Minute), rooms: []live.Channel{
		{RoomID: "123", Platform: live.PlatformHuya, Group: "虎牙热门", Name: "虎牙主播"},
		{RoomID: "123", Platform: live.PlatformBili, Group: "哔哩哔哩关注", Name: "B站主播"},
	}}
	s := &Server{dataDir: t.TempDir(), television: v, adminToken: "management"}
	m := http.NewServeMux()
	s.registerXtream(m, v)
	request := func(path, body string) *httptest.ResponseRecorder {
		method := "GET"
		if body != "" {
			method = "PUT"
		}
		r := httptest.NewRequest(method, "http://nas:43221"+path, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Authorization", "Bearer management")
		}
		w := httptest.NewRecorder()
		m.ServeHTTP(w, r)
		return w
	}
	if request("/player_api.php", "").Code != 404 || request("/admin/api/xtream", "").Code != 401 {
		t.Fatal("unexpected access")
	}
	var a xtAccount
	w := request("/admin/api/xtream", `{"enabled":true}`)
	if json.Unmarshal(w.Body.Bytes(), &a) != nil || !a.Enabled || len(a.Password) != 24 {
		t.Fatal("enable", w.Code)
	}
	q := "?username=" + a.Username + "&password=" + a.Password
	get := func(action string) string { return request("/player_api.php"+q+"&action="+action, "").Body.String() }
	if !strings.Contains(get(""), `"auth":1`) || !strings.Contains(get("get_live_categories"), "Huya") {
		t.Fatal("login/categories")
	}
	var list []xtChannel
	if json.Unmarshal([]byte(get("get_live_streams")), &list) != nil || len(list) != 2 || list[0].ID == list[1].ID {
		t.Fatal("list")
	}
	if strings.Contains(get("get_live_streams&category_id=3"), "B站主播") {
		t.Fatal("filter")
	}
	if !strings.Contains(get("get_short_epg&stream_id="+list[0].EPG), "start_timestamp") || !strings.Contains(request("/xmltv.php"+q, "").Body.String(), list[1].EPG) {
		t.Fatal("guide")
	}
	if !strings.Contains(request("/get.php"+q, "").Body.String(), "/"+list[0].EPG+".ts") {
		t.Fatal("m3u")
	}
	if request("/live/mydouyin/wrong/123.ts", "").Code != 404 {
		t.Fatal("stream auth")
	}
	request("/admin/api/xtream", `{"enabled":true,"reset":true}`)
	if !strings.Contains(get(""), `"auth":0`) {
		t.Fatal("reset")
	}
	request("/admin/api/xtream", `{"enabled":false}`)
	if request("/player_api.php"+q, "").Code != 404 {
		t.Fatal("disable")
	}
}
