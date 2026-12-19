package dy

import (
	"encoding/json"
	"testing"
)

// liveRoomJSON is a room as /webcast/room/web/enter/ returns it, with the
// stream_data given.
func liveRoomJSON(t *testing.T, defaultKey string, qualities []map[string]any, streamData map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"data": streamData})
	if err != nil {
		t.Fatal(err)
	}
	room, err := json.Marshal(map[string]any{
		"id_str": "7719884325529193256",
		"status": 2,
		"owner":  map[string]any{"web_rid": "885087129413"},
		"stream_url": map[string]any{"live_core_sdk_data": map[string]any{"pull_data": map[string]any{
			"options":     map[string]any{"default_quality": map[string]any{"sdk_key": defaultKey}, "qualities": qualities},
			"stream_data": string(data),
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return room
}

func variant(flv, hls, codec string) map[string]any {
	return map[string]any{"main": map[string]any{"flv": flv, "hls": hls, "sdk_params": `{"VCodec":"` + codec + `"}`}}
}

// #888: for an anchor who pushes HEVC, the web's 原画 is Douyin's H.264
// re-encode of the push (stream-…_or4.flv, measured at the push's bitrate),
// sharp while the picture stands and smeared as it moves. The push itself
// is the sound-only variant's FLV without only_audio=1, which douyin.com's
// feed lists as 原画: 原画 carries it, signed query intact, before the
// re-encode; no other quality does.
func TestLiveOriginGivesTheAnchorsPush(t *testing.T) {
	const signed = "expire=6a1b2c3d&sign=0f9e8d7c6b5a&major_anchor_level=common&unique_id=stream-120622934391522110_829_flv"
	raw := liveRoomJSON(t, "sd", []map[string]any{
		{"name": "标清", "sdk_key": "ld", "level": 1},
		{"name": "高清", "sdk_key": "sd", "level": 2},
		{"name": "超清", "sdk_key": "hd", "level": 3},
		{"name": "原画", "sdk_key": "origin", "level": 5},
	}, map[string]any{
		"ld":     variant("http://pull-flv-l11.douyincdn.com/third/stream-120622934391522110_ld.flv?"+signed, "http://pull-hls-l11.douyincdn.com/third/stream-120622934391522110_ld/index.m3u8", "h264"),
		"sd":     variant("http://pull-flv-l11.douyincdn.com/third/stream-120622934391522110_sd.flv?"+signed, "http://pull-hls-l11.douyincdn.com/third/stream-120622934391522110_sd/index.m3u8", "h264"),
		"hd":     variant("http://pull-flv-l11.douyincdn.com/third/stream-120622934391522110_hd.flv?"+signed, "http://pull-hls-l11.douyincdn.com/third/stream-120622934391522110_hd/index.m3u8", "h264"),
		"origin": variant("http://pull-flv-l11.douyincdn.com/third/stream-120622934391522110_or4.flv?"+signed, "http://pull-hls-l11.douyincdn.com/third/stream-120622934391522110_or4/index.m3u8", "h264"),
		"ao":     variant("http://pull-flv-l11.douyincdn.com/third/stream-120622934391522110.flv?expire=6a1b2c3d&sign=0f9e8d7c6b5a&only_audio=1&major_anchor_level=common", "", "h264"),
	})
	v, ok := room(raw, true)
	if !ok {
		t.Fatal("room did not decode")
	}
	const push = "https://pull-flv-l11.douyincdn.com/third/stream-120622934391522110.flv?expire=6a1b2c3d&sign=0f9e8d7c6b5a&major_anchor_level=common"
	for _, st := range v.Live.Streams {
		want := ""
		if st.SDKKey == "origin" {
			want = push
			if st.FLV != "https://pull-flv-l11.douyincdn.com/third/stream-120622934391522110_or4.flv?"+signed {
				t.Errorf("原画's re-encode no longer backs the push up: FLV %q", st.FLV)
			}
		}
		if st.OriginalFLV != want {
			t.Errorf("%s (%s): OriginalFLV = %q, want %q", st.Name, st.SDKKey, st.OriginalFLV, want)
		}
	}

	// An anchor pushing H.264 gets the push itself as the web's 原画: there
	// is nothing better to play.
	h264Push := liveRoomJSON(t, "origin", []map[string]any{{"name": "原画", "sdk_key": "origin", "level": 5}}, map[string]any{
		"origin": variant("http://pull-flv-f5.douyincdn.com/third/stream-408852726836364124.flv?expire=1&sign=2", "http://pull-hls-f5.douyincdn.com/third/stream-408852726836364124/index.m3u8", "h264"),
		"ao":     variant("http://pull-flv-f5.douyincdn.com/third/stream-408852726836364124.flv?expire=1&sign=2&only_audio=1", "", "h264"),
	})
	if v, ok := room(h264Push, true); !ok || len(v.Live.Streams) != 1 || v.Live.Streams[0].OriginalFLV != "" {
		t.Fatalf("an H.264 push's 原画 should stand as it is: %+v", v.Live)
	}
}
