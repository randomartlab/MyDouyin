package huya

import (
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func buildTestHuyaBoardPanel(nick, text string, costYuan, totalSec, remainSec, msgID int64) []byte {
	var user []byte
	user = TarsWriteStr(user, 1, nick)

	var item []byte
	item = tarsWriteStruct(item, 0, user)
	item = TarsWriteStr(item, 1, text)
	item = TarsWriteInt(item, 2, costYuan)
	item = TarsWriteInt(item, 4, totalSec)
	item = TarsWriteInt(item, 5, remainSec)
	item = TarsWriteInt(item, 9, msgID)

	var panel []byte
	panel = TarsWriteHead(panel, 9, 1) // tag 1 = list<struct>
	panel = TarsWriteInt(panel, 0, 1)  // count = 1
	panel = tarsWriteStruct(panel, 0, item)
	return panel
}

func TestHuyaMessageBoardPushAndWUP(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	panel := buildTestHuyaBoardPanel("虎牙水友", "EDG加油！", 50, 120, 95, 987654321)

	// 1. cmdType=7, uri=2001314 push frame
	var push []byte
	push = TarsWriteInt(push, 1, huyaURI2001314MsgBoard)
	push = TarsWriteBytes(push, 2, panel)
	var cmd []byte
	cmd = TarsWriteInt(cmd, 0, 7)
	cmd = TarsWriteBytes(cmd, 1, push)

	msgs, refresh := DecodeFrameWithSC(cmd, now)
	if refresh {
		t.Fatalf("expected direct panel decode without refresh hint")
	}
	if len(msgs) != 1 {
		t.Fatalf("expected 1 SC message, got %d", len(msgs))
	}
	if !msgs[0].SuperChat || msgs[0].ID != "huya:987654321" || msgs[0].User != "虎牙水友" || msgs[0].Text != "EDG加油！" || msgs[0].PriceCNY != 50 {
		t.Fatalf("unexpected Huya SC: %+v", msgs[0])
	}
	if got := int(msgs[0].ExpiresAt.Sub(now).Seconds()); got != 95 {
		t.Fatalf("expected 95s remaining, got %d", got)
	}

	// 2. WUP HTTP request + response round-trip
	var rspStruct []byte
	rspStruct = tarsWriteStruct(rspStruct, 1, panel)
	wrapped := tarsWriteStruct(nil, 0, rspStruct)
	sBuf := tarsWriteMapStrBytes(nil, 0, [][2][]byte{{[]byte("tRsp"), wrapped}})
	var wupPkt []byte
	wupPkt = TarsWriteInt(wupPkt, 1, 3)
	wupPkt = TarsWriteBytes(wupPkt, 7, sBuf)
	wupResp := make([]byte, 4+len(wupPkt))
	binary.BigEndian.PutUint32(wupResp[0:4], uint32(len(wupResp)))
	copy(wupResp[4:], wupPkt)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if len(body) < 16 {
			t.Errorf("unexpected short WUP request: %d", len(body))
		}
		_, _ = w.Write(wupResp)
	}))
	defer srv.Close()

	p := NewProvider(srv.Client(), nil)
	p.wupURL = srv.URL
	p.nowFunc = func() time.Time { return now }

	items, err := p.FetchMessageBoard(context.Background(), 123456)
	if err != nil {
		t.Fatalf("FetchMessageBoard failed: %v", err)
	}
	if len(items) != 1 || items[0].ID != "huya:987654321" || items[0].PriceCNY != 50 {
		t.Fatalf("unexpected WUP board items: %+v", items)
	}
}
