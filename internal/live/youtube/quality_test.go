package youtube

import (
	"context"
	"reflect"
	"testing"

	"douyin/internal/live"
	"douyin/internal/yt"
)

type qualityService struct {
	*testService
	ws *yt.WatchSession
}

func (s *qualityService) Watch(context.Context, string) (*yt.WatchSession, error) { return s.ws, nil }

func TestLiveQualityMenuAndManualSource(t *testing.T) {
	ws := &yt.WatchSession{VideoID: "sabr0000001", IsLive: true, HLSManifestURL: hls,
		Detail:       yt.VideoDetail{Video: yt.Video{ChannelID: channel, Title: "Live"}},
		ServerABRURL: "https://rr1.googlevideo.com/videoplayback", UstreamerConfig: []byte{1},
		Formats: []yt.Format{
			{Itag: 136, IsVideo: true, Codecs: "avc1.4d401f", Width: 1280, Height: 720, FPS: 30},
			{Itag: 248, IsVideo: true, Codecs: "vp9", Width: 3840, Height: 2160, FPS: 60},
			{Itag: 137, IsVideo: true, Codecs: "avc1.640028", Width: 1920, Height: 1080, FPS: 30},
			{Itag: 299, IsVideo: true, Codecs: "avc1.64002a", Width: 1920, Height: 1080, FPS: 60},
			{Itag: 135, IsVideo: true, Codecs: "avc1.4d401e", Width: 854, Height: 480, FPS: 30},
			{Itag: 999, IsVideo: true, Codecs: "avc1.4d401e", Width: 854, Height: 480, FPS: 30, Bitrate: 1},
			{Itag: 140, IsAudio: true, Codecs: "mp4a.40.2"},
		},
	}
	p := New(&qualityService{testService: &testService{}, ws: ws})
	for _, selected := range []string{"", "auto", "itag:136", "itag:299", "itag:missing", "itag:248"} {
		plan, err := p.ResolveStream(t.Context(), live.StreamRequest{RoomID: channel, VideoID: ws.VideoID, QualityID: selected})
		if err != nil {
			t.Fatal(err)
		}
		var labels []string
		active := ""
		for _, q := range plan.Qualities {
			labels = append(labels, q.Label)
			if q.Active {
				if active != "" {
					t.Fatal("multiple active qualities")
				}
				active = q.ID
			}
		}
		if !reflect.DeepEqual(labels, []string{"自动", "1080p60", "1080p", "720p", "480p"}) {
			t.Fatalf("qualities=%v", labels)
		}
		want := "auto"
		if selected == "itag:136" || selected == "itag:299" {
			want = selected
		}
		if active != want {
			t.Fatalf("requested %s active %s", selected, active)
		}
		if (plan.HlsURL != "") != (want == "auto") {
			t.Fatal("manual quality silently opened auto HLS")
		}
		if plan.DesktopSource != ws {
			t.Fatal("adaptive playback source lost")
		}
	}
	ws.Formats = ws.Formats[:len(ws.Formats)-1]
	if qs := playbackQualities(ws, "itag:136"); len(qs) != 1 || !qs[0].Active {
		t.Fatal("offered manual formats without compatible audio")
	}
}
