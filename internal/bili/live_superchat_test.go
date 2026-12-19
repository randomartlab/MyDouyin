package bili

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBiliSuperChatParseDeleteAndList(t *testing.T) {
	nowSec := time.Now().Unix()
	scJSON := []byte(fmt.Sprintf(`{"cmd":"SUPER_CHAT_MESSAGE","data":{"id":9001,"message":"主播厉害","price":"19.9","time":120,"start_time":%d,"end_time":%d,"background_bottom_color":"#1d4ed8","user_info":{"uname":"舰长甲"}}}`, nowSec, nowSec+120))
	ev, ok := parseLiveCommand(scJSON)
	if !ok || ev.Kind != LiveEventSuperChat || ev.ID != "bili:9001" || ev.PriceCNY != 19.9 || ev.DurationSec != 120 || ev.HeaderColor != 0x1d4ed8 {
		t.Fatalf("unexpected parsed SC event: %+v ok=%v", ev, ok)
	}

	// JPN variant carries the same ID so downstream SuperChatStore deduplicates it.
	jpnJSON := []byte(fmt.Sprintf(`{"cmd":"SUPER_CHAT_MESSAGE_JPN","data":{"id":"9001","message":"主播厉害","price":19.9,"time":120,"start_time":%d,"end_time":%d,"user_info":{"uname":"舰长甲"}}}`, nowSec*1000, (nowSec+120)*1000))
	jpnEv, ok := parseLiveCommand(jpnJSON)
	if !ok || jpnEv.Kind != LiveEventSuperChat || jpnEv.ID != "bili:9001" || jpnEv.ExpiresAt.Sub(jpnEv.StartAt) != 120*time.Second {
		t.Fatalf("unexpected parsed JPN SC event: %+v ok=%v", jpnEv, ok)
	}

	delJSON := []byte(`{"cmd":"SUPER_CHAT_MESSAGE_DELETE","data":{"ids":[9001,"9002"]}}`)
	delEv, ok := parseLiveCommand(delJSON)
	if !ok || delEv.Kind != LiveEventSuperChatDelete || len(delEv.DeletedIDs) != 2 || delEv.DeletedIDs[0] != "bili:9001" || delEv.DeletedIDs[1] != "bili:9002" {
		t.Fatalf("unexpected delete event: %+v ok=%v", delEv, ok)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/av/v1/SuperChat/getMessageList" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintf(w, `{"code":0,"data":{"list":[{"id":777,"message":"进房历史SC","price":"30","time":60,"start_time":%d,"end_time":%d,"user_info":{"uname":"老粉"}},"bad-item"]}}`, nowSec, nowSec+60)
	}))
	defer srv.Close()

	cli := New(Config{HTTPClient: srv.Client(), LiveBaseURL: srv.URL})
	items, err := cli.LiveSuperChats(context.Background(), 22637261)
	if err != nil {
		t.Fatalf("LiveSuperChats failed: %v", err)
	}
	if len(items) != 1 || items[0].ID != "bili:777" || items[0].User != "老粉" || items[0].PriceCNY != 30 {
		t.Fatalf("unexpected LiveSuperChats items: %+v", items)
	}
}
