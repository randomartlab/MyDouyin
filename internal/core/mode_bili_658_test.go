package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"douyin/internal/bili"
)

type filterBili struct {
	fakeBili
	query    bili.PGCIndexQuery
	playback bili.Playback
}

func (f *filterBili) PGCConditions(_ context.Context, st int) ([]bili.PGCFilterGroup, error) {
	return bili.DefaultPGCConditions(st), nil
}
func (f *filterBili) PGCIndex(_ context.Context, st, page int) ([]bili.PGCSeason, bool, error) {
	return []bili.PGCSeason{{SeasonID: 1, Title: "默认"}}, false, nil
}
func (f *filterBili) PGCIndexFiltered(_ context.Context, q bili.PGCIndexQuery) ([]bili.PGCSeason, bool, error) {
	f.query = q
	return []bili.PGCSeason{{SeasonID: 2, Title: "筛选结果"}}, true, nil
}
func (f *filterBili) PlayURL(context.Context, string, int64, int) (bili.Playback, error) {
	return f.playback, nil
}
func (f *filterBili) PGCPlayURL(context.Context, int64, int64, int) (bili.Playback, error) {
	return f.playback, nil
}

func TestBiliPGCFilterFeed(t *testing.T) {
	f := &filterBili{}
	m := &biliMode{e: &env{}, svc: f}
	page, err := m.Feed(t.Context(), FeedQuery{Channel: "pgc"})
	if err != nil || len(page.Items) != 1 || page.Items[0].Title != "默认" || len(page.Filters) != 5 || page.Filters[0].Key != "type" || page.Filters[1].Key != "order" || page.Filters[1].Options[1].Value != "0" {
		t.Fatalf("default feed %+v %v", page, err)
	}
	page, err = m.Feed(t.Context(), FeedQuery{Channel: "pgc", Cursor: "2", Filter: url.Values{"type": {"4"}, "order": {"0"}, "is_finish": {"0"}, "season_status": {"2,6"}, "area": {"2"}, "year": {"[2026,2027)"}, "style_id": {"10010"}}})
	want := bili.PGCIndexQuery{SeasonType: 4, Page: 2, Order: "0", IsFinish: "0", SeasonStatus: "2,6", Area: "2", Year: "[2026,2027)", StyleID: "10010"}
	if err != nil || f.query != want || page.NextCursor != "3" || len(page.Items) != 1 || page.Items[0].Title != "筛选结果" {
		t.Fatalf("query %+v page %+v err %v", f.query, page, err)
	}
}

func TestBiliAudioSetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"biliAudioQuality":"bad"}`), 0600); err != nil {
		t.Fatal(err)
	}
	store := openSettings(path)
	if store.Get().BiliAudioQuality != "" {
		t.Fatal("damaged tier survived")
	}
	if _, _, err := store.Patch([]byte(`{"biliAudioQuality":"flac"}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Patch([]byte(`{"biliAudioQuality":"unknown"}`)); err == nil || openSettings(path).Get().BiliAudioQuality != "flac" {
		t.Fatalf("invalid patch changed saved setting: %v", err)
	}
}

func TestBiliAudioSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Windows muxer is AAC-only")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("DASH test requires ffmpeg")
	}
	dir := t.TempDir()
	for name, source := range map[string]string{"v": "color=size=160x90:rate=10", "aac": "sine=frequency=440", "flac": "sine=frequency=880"} {
		codec := name
		if name == "v" {
			codec = "libx264"
		}
		cmd := exec.CommandContext(t.Context(), ffmpeg, "-loglevel", "error", "-f", "lavfi", "-i", source, "-t", "2", "-c", codec, "-movflags", "+dash+global_sidx", "-f", "mp4", filepath.Join(dir, name+".m4s"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %s %v", name, out, err)
		}
	}
	var audio sync.Map
	files := http.FileServer(http.Dir(dir))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		audio.Store(r.URL.Path, true)
		files.ServeHTTP(w, r)
	}))
	defer srv.Close()
	track := func(id int, path, codec string) bili.DASHMedia {
		return bili.DASHMedia{ID: id, URLs: []string{srv.URL + path + ".m4s"}, Codecs: codec}
	}
	f := &filterBili{playback: bili.Playback{
		DASH:                 &bili.DASHStream{Video: track(80, "/v", "avc1.640032")},
		AudioTracks:          []bili.DASHMedia{track(30251, "/flac", "fLaC"), track(30280, "/aac", "mp4a.40.2")},
		AcceptAudioQualities: []bili.QualityOption{{QN: 30251, Label: "Hi-Res 无损"}, {QN: 30280, Label: "高音质 192K"}},
	}}
	e := &env{settings: openSettings("")}
	e.settings.s.BiliAudioQuality = "192k"
	m := &biliMode{e: e, svc: f, refs: map[int64]biliRef{}, details: newAdaptCache[bili.VideoDetail](2), seasons: newAdaptCache[bili.PGCSeason](2)}
	for _, tc := range []struct {
		id, want, path string
		active         int
	}{{fakeBV, "", "/aac", 1}, {"ss33", "30251", "/flac", 0}} {
		scope := newScope(e)
		session, err := m.Play(t.Context(), scope, PlayRequest{ID: tc.id, AudioQuality: tc.want})
		scope.release()
		if err != nil || len(session.AudioQualities) != 2 || !session.AudioQualities[tc.active].Active || session.AudioQualities[1-tc.active].Active {
			t.Fatalf("%s: %+v %v", tc.id, session.AudioQualities, err)
		}
		if _, ok := audio.Load(tc.path + ".m4s"); !ok {
			t.Fatalf("%s did not open %s", tc.id, tc.path)
		}
		audio.Clear()
	}
	f.playback.DASH = &bili.DASHStream{}
	f.playback.DurlURL = srv.URL + "/v.m4s"
	scope := newScope(e)
	defer scope.release()
	s, err := m.Play(t.Context(), scope, PlayRequest{ID: fakeBV})
	if err != nil || len(s.AudioQualities) > 0 || s.StreamURL == "" {
		t.Fatalf("durl fallback %+v %v", s.AudioQualities, err)
	}
}
