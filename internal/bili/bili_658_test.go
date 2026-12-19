package bili

import (
	"context"
	"fmt"
	"net/url"
	"reflect"
	"runtime"
	"testing"
)

func TestPGCConditionsAndIndex(t *testing.T) {
	const cond = "/pgc/season/index/condition"
	const result = "/pgc/season/index/result"
	c, req := pgcTestServer(t, map[string]string{
		cond:   `{"code":0,"data":{"order":[{"field":3,"name":"追番人数"},{"field":"0","name":"更新时间"}],"filter":[{"field":"area","name":"地区","values":[{"keyword":-1,"name":"全部"},{"keyword":"2","name":"日本"}]},{"field":"copyright","name":"版权"},{"field":"style_id","name":"风格","values":[{"keyword":10010,"name":"原创"}]}]}}`,
		result: `{"code":0,"data":{"list":[{"season_id":123,"title":"新番"}],"has_next":1}}`,
	})
	ctx := context.Background()
	groups, err := c.PGCConditions(ctx, 1)
	if err != nil || len(groups) != 3 || groups[0].Key != "order" || groups[0].Options[1].Value != "0" || groups[1].Options[0].Value != "" || groups[2].Options[1].Value != "10010" {
		t.Fatalf("groups=%+v err=%v", groups, err)
	}
	if got := req(cond); got.Get("season_type") != "1" || got.Get("type") != "1" {
		t.Fatalf("condition %v", got)
	}
	_, _ = c.PGCConditions(ctx, 4)
	_, _ = c.PGCConditions(ctx, 1)
	if req(cond).Get("season_type") != "4" {
		t.Fatal("conditions not cached by category")
	}
	q := PGCIndexQuery{SeasonType: 1, Page: 2, Order: "0", IsFinish: "0", SeasonStatus: "2,6", Area: "2", Year: "[2026,2027)", StyleID: "10010"}
	ss, more, err := c.PGCIndexFiltered(ctx, q)
	if err != nil || !more || len(ss) != 1 || ss[0].SeasonID != 123 {
		t.Fatalf("index %v %v %v", ss, more, err)
	}
	want := url.Values{"type": {"1"}, "st": {"1"}, "season_type": {"1"}, "pagesize": {"20"}, "page": {"2"}, "order": {"0"}, "sort": {"0"}, "area": {"2"}, "year": {"[2026,2027)"}, "style_id": {"10010"}, "is_finish": {"0"}, "season_status": {"2,6"}}
	if !reflect.DeepEqual(req(result), want) {
		t.Fatalf("query=%v", req(result))
	}
	_, _, _ = c.PGCIndex(ctx, 0, 0)
	if got := req(result); len(got) != 5 || got.Get("page") != "1" || got.Get("st") != "1" {
		t.Fatalf("legacy query %v", got)
	}
}

func TestPGCConditionsFallbackAndFilmYear(t *testing.T) {
	const cond = "/pgc/season/index/condition"
	const result = "/pgc/season/index/result"
	for _, body := range []string{`{"code":-400}`, `{"code":0,"data":{}}`} {
		c, _ := pgcTestServer(t, map[string]string{cond: body})
		groups, err := c.PGCConditions(t.Context(), 1)
		if err != nil || len(groups) != 4 || len(groups[0].Options) != 5 || groups[3].Options[1].Value != "[2026,2027)" {
			t.Fatalf("fallback %v %v", groups, err)
		}
	}
	const dates = "[2026-01-01 00:00:00,2027-01-01 00:00:00)"
	c, req := pgcTestServer(t, map[string]string{cond: `{"code":0,"data":{"filter":[{"name":"年份","field":"release_date","values":[{"keyword":"` + dates + `","name":"2026"}]}]}}`, result: `{"code":0,"data":{}}`})
	groups, _ := c.PGCConditions(t.Context(), 2)
	if len(groups) != 2 || groups[1].Key != "year" {
		t.Fatal(groups)
	}
	_, _, _ = c.PGCIndexFiltered(t.Context(), PGCIndexQuery{SeasonType: 2, Order: "6", Sort: "1", Year: groups[1].Options[1].Value})
	if got := req(result); got.Get("release_date") != dates || got.Get("sort") != "1" || got.Has("year") {
		t.Fatal(got)
	}
}

func TestPlaybackAudioTiers(t *testing.T) {
	track := func(id, bw int, codec string) string {
		return fmt.Sprintf(`{"id":%d,"bandwidth":%d,"codecs":%q,"baseUrl":"https://upos.bilivideo.com/%d.m4s","SegmentBase":{"Initialization":"0-99","indexRange":"100-199"}}`, id, bw, codec, bw)
	}
	data := `{"dash":{"video":[` + track(80, 5000000, "avc1") + `,` + track(64, 2000000, "avc1") + `],"audio":[` + track(30216, 64000, "mp4a") + `,` + track(30280, 180000, "mp4a") + `,` + track(30232, 132000, "mp4a") + `,` + track(30280, 192000, "mp4a") + `],"dolby":{"audio":[` + track(30250, 448000, "ec-3") + `]},"flac":{"audio":` + track(30251, 1500000, "fLaC") + `}}}`
	pb, err := New(Config{}).parsePlayURLPayload([]byte(data), "BV", 11, 80, "", true, true, false)
	if err != nil || len(pb.AudioTracks) != 5 || len(pb.AcceptAudioQualities) != 5 || len(pb.FallbackDASH) == 0 {
		t.Fatalf("parsed %+v %v", pb, err)
	}
	if pb.AudioTracks[2].Bandwidth != 192000 || (runtime.GOOS != "windows" && pb.AudioQuality != 30250) {
		t.Fatal(pb.AudioTracks, pb.AudioQuality)
	}
	for i, tc := range []struct {
		tier  string
		id    int
		label string
	}{{"", 30250, "杜比全景声"}, {"flac", 30251, "Hi-Res 无损"}, {"192k", 30280, "高音质 192K"}, {"132k", 30232, "标准 132K"}, {"64k", 30216, "流畅 64K"}} {
		selected := pb.WithAudio(0, tc.tier)
		if opt := pb.AcceptAudioQualities[i]; opt.QN != tc.id || opt.Label != tc.label || selected.AudioQuality != tc.id || selected.AudioQualityLabel != tc.label || selected.DASH.Audio.ID != tc.id || selected.FallbackDASH[0].Audio.ID != tc.id {
			t.Fatalf("tier %q: %v %+v", tc.tier, opt, selected)
		}
	}
	if pb.DASH.Audio.ID != pb.AudioQuality || pb.FallbackDASH[0].Audio.ID != pb.AudioQuality {
		t.Fatal("original streams changed")
	}
	if pb.WithAudio(30250, "64k").AudioQuality != 30250 {
		t.Fatal("manual choice lost")
	}
	pb.AudioTracks = []DASHMedia{pb.AudioTracks[3], pb.AudioTracks[0]}
	if pb.WithAudio(30251, "").AudioQuality != 30232 || pb.WithAudio(0, "64k").AudioQuality != 30232 {
		t.Fatal("missing tier did not fall back to 132K")
	}
	if AudioQualityLabel(0, "ec-3") != "杜比全景声" || AudioQualityLabel(0, "fLaC") != "Hi-Res 无损" || NormalizeAudioTier("bad") != "" || ValidAudioTier("bad") {
		t.Fatal("codec or tier normalization")
	}
}
