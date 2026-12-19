package hg

import (
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPlaybackBatchFromDirectory(t *testing.T) {
	const series = "7100000000000044"
	ids := make([]string, 10)
	var list []map[string]any
	for i := range ids {
		ids[i] = fmt.Sprintf("71000000000010%02d", i)
		list = append(list, map[string]any{"vid": ids[i], "vid_index": i + 1, "content_type": 1})
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "device_register"):
			fmt.Fprint(w, `{"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`)
		case strings.Contains(r.URL.Path, "video_detail"):
			rows, _ := json.Marshal(list)
			fmt.Fprintf(w, `{"code":0,"data":{"video_data":{"series_id_str":"%s","series_title":"短剧","video_list":%s}}}`, series, rows)
		case r.URL.Path == defaultV5PlayerPath:
			n := int(calls.Add(1))
			wire, err := io.ReadAll(r.Body)
			if err != nil || r.Header.Get("X-SS-Stub") != fmt.Sprintf("%X", md5.Sum(wire)) || r.Header.Get("X-Medusa") == "" || r.Header.Get("X-Helios") == "" {
				t.Error("batch must sign the compressed wire body")
			}
			gz, err := gzip.NewReader(bytes.NewReader(wire))
			if err != nil {
				t.Error(err)
				return
			}
			defer gz.Close()
			var body struct {
				Groups map[string][]string `json:"mixed_video_id_map"`
			}
			if err := json.NewDecoder(gz).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			group := body.Groups["1"]
			if n <= 2 && !slices.Equal(group, ids[(n-1)*5:n*5]) {
				t.Errorf("batch %d: %v", n, group)
			}
			if n == 4 && len(group) > 1 {
				fmt.Fprint(w, `{"code":101000}`)
				return
			}
			if n == 5 && !slices.Equal(group, ids[:1]) {
				t.Errorf("expected single episode fallback, got %v", group)
			}
			rows := map[string]any{}
			for _, id := range group {
				rows[id] = map[string]any{"video_model": simpleVideoModelJSON(t, "https://cdn.example/"+id)}
			}
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"1": rows}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := newHermeticPlaybackClient(t, Config{Direct: true, PlaybackConfigURL: "-"}, srv.URL)
	eps, err := c.ListEpisodes(t.Context(), series)
	if err != nil || len(eps) != len(ids) {
		t.Fatalf("directory: %d %v", len(eps), err)
	}
	for _, id := range ids {
		pb, err := c.ResolvePlayback(t.Context(), id)
		if err != nil || pb.EpisodeID != id || len(pb.Streams) != 1 || pb.Streams[0].URL != "https://cdn.example/"+id {
			t.Fatalf("wrong playback for %s: %v", id, err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("10 episodes made %d requests", calls.Load())
	}
	if _, err := c.ResolvePlayback(t.Context(), ids[9]); err != nil || calls.Load() != 3 {
		t.Fatalf("explicit retry must renew URL: %v", err)
	}
	if pb, err := c.ResolvePlayback(t.Context(), ids[0]); err != nil || pb.EpisodeID != ids[0] || calls.Load() != 5 {
		t.Fatalf("unavailable batch must fall back to requested episode: %v", err)
	}
}

func TestPlaybackBatchUsesV5BeforeDeviceReset(t *testing.T) {
	const series = "7100000000000044"
	ids := make([]string, 5)
	var list []map[string]any
	rows := map[string]any{}
	for i := range ids {
		ids[i] = fmt.Sprintf("71000000000010%02d", i+15)
		list = append(list, map[string]any{"vid": ids[i], "vid_index": i + 15, "content_type": 1004})
		rows[ids[i]] = map[string]any{"video_model": simpleVideoModelJSON(t, "https://cdn.example/"+ids[i])}
	}
	var registrations, player, v5 atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "device_register"):
			registrations.Add(1)
			fmt.Fprint(w, `{"device_id_str":"7100000000000001","install_id_str":"7200000000000001"}`)
		case strings.Contains(r.URL.Path, "video_detail"):
			fmt.Fprintf(w, `{"code":0,"data":{"video_data":{"series_id_str":"%s","series_title":"漫剧","video_list":%s}}}`, series, mustJSON(t, list))
		case r.URL.Path == defaultV5PlayerPath:
			player.Add(1)
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == defaultV5Path:
			v5.Add(1)
			fmt.Fprintf(w, `{"data":{"1004":%s}}`, mustJSON(t, rows))
		case r.URL.Path == defaultVideoTabPath || r.URL.Path == defaultLegacyPath:
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := newHermeticPlaybackClient(t, Config{Direct: true, PlaybackConfigURL: "-"}, srv.URL)
	eps, err := c.ListEpisodes(t.Context(), series)
	if err != nil || len(eps) != len(ids) {
		t.Fatalf("directory: %d %v", len(eps), err)
	}
	for _, id := range ids {
		pb, err := c.ResolvePlayback(t.Context(), id)
		if err != nil || len(pb.Streams) != 1 || pb.Streams[0].URL != "https://cdn.example/"+id {
			t.Fatalf("playback %s, registrations=%d: %v", id, registrations.Load(), err)
		}
	}
	if registrations.Load() != 1 || player.Load() != 1 || v5.Load() != 1 {
		t.Fatalf("registrations=%d player=%d v5=%d, want one each", registrations.Load(), player.Load(), v5.Load())
	}
}

func TestPlaybackBatchRejectsUnsafeNeighbours(t *testing.T) {
	cfg := DefaultPlaybackConfig()
	model := simpleVideoModelJSON(t, "https://cdn.example/test")
	raw := []byte(fmt.Sprintf(`{"data":{"1":{"b":{"video_model":%s},"c":{"video_model":%s},"d":{"video_model":%s}}}}`, model, strings.Replace(model, "1999999999", "100", 1), videoModelJSON(t, "https://cdn.example/unsupported", "bytevc2")))
	ids := []string{"b", "c", "d", "missing"}
	models, err := parsePlaybackModels(raw, "1")
	if err != nil {
		t.Fatal(err)
	}
	b := newPlaybackBatch(models, ids, "guest", cfg)
	for _, id := range ids {
		_, ok := b.take(id, "guest", cfg, time.Now())
		if ok != (id == "b") {
			t.Errorf("%s cached=%v", id, ok)
		}
	}
	flat := []byte(fmt.Sprintf(`{"data":{"video_model":%s}}`, model))
	single, err := parsePlaybackModels(flat, "1")
	if err != nil {
		t.Fatal(err)
	}
	b = newPlaybackBatch(single, ids, "guest", cfg)
	if _, ok := b.take("b", "guest", cfg, time.Now()); ok {
		t.Error("unkeyed response aliased across episodes")
	}
	for _, reason := range []string{"device", "config", "age"} {
		b = newPlaybackBatch(models, ids, "guest", cfg)
		now, dev, other := time.Now(), "guest", cfg
		switch reason {
		case "device":
			dev = "other"
		case "config":
			other.VersionCode = "99999"
		case "age":
			now = now.Add(time.Hour)
		}
		if _, ok := b.take("b", dev, other, now); ok {
			t.Errorf("cache survived %s change", reason)
		}
	}
}
