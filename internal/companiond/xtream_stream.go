package companiond

import (
	"cmp"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"time"

	"douyin/internal/live"
)

type xtMedia struct {
	source *iptv
	slots  chan struct{}
}
type station struct {
	GuideNumber, GuideName string
	room                   live.Channel
}
type guideChannel struct {
	ID    string   `xml:"id,attr"`
	Names []string `xml:"display-name"`
}
type guideProgramme struct {
	Channel string     `xml:"channel,attr"`
	Start   string     `xml:"start,attr"`
	Stop    string     `xml:"stop,attr"`
	Title   string     `xml:"title"`
	Desc    string     `xml:"desc"`
	Icon    *guideIcon `xml:"icon,omitempty"`
}
type guideIcon struct {
	Src string `xml:"src,attr"`
}

func writeGuide(w http.ResponseWriter, stations []station, now time.Time) {
	var guide struct {
		XMLName  xml.Name         `xml:"tv"`
		Channels []guideChannel   `xml:"channel"`
		Shows    []guideProgramme `xml:"programme"`
	}
	const layout = "20060102150405 -0700"
	start := now.Truncate(time.Hour)
	for _, s := range stations {
		id := s.GuideNumber
		guide.Channels = append(guide.Channels, guideChannel{id, []string{id + " " + s.GuideName, s.GuideName, id}})
		ch := s.room
		show := guideProgramme{id, start.Format(layout), start.Add(time.Hour).Format(layout), cmp.Or(ch.Name, s.GuideName), ch.Programme, nil}
		if u, e := url.Parse(ch.Artwork); e == nil && u.Scheme == "https" && u.Hostname() != "" {
			show.Icon = &guideIcon{ch.Artwork}
		}
		guide.Shows = append(guide.Shows, show)
		// Upcoming live rankings are unknown. Do not project the current host into future slots.
		show.Title = s.GuideName
		show.Desc = "直播内容以开台时为准"
		show.Icon = nil
		show.Start = show.Stop
		show.Stop = start.Add(48 * time.Hour).Format(layout)
		guide.Shows = append(guide.Shows, show)
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	io.WriteString(w, xml.Header)
	xml.NewEncoder(w).Encode(guide)
}

func (t *xtMedia) stream(w http.ResponseWriter, r *http.Request, ch live.Channel) {
	if r.Method == "HEAD" {
		w.Header().Set("Content-Type", "video/mp2t")
		return
	}
	select {
	case t.slots <- struct{}{}:
		defer func() { <-t.slots }()
	default:
		http.Error(w, "streams busy", 503)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(t.source.ctx, cancel)
	defer stop()
	lookup, done := context.WithTimeout(ctx, 18*time.Second)
	plan, err := t.source.resolve(lookup, live.StreamRequest{Platform: ch.Platform, RoomID: ch.RoomID})
	done()
	if err != nil {
		http.Error(w, "no stream", 502)
		return
	}
	format := "mpegts"
	feed := func(dst io.Writer) error { return pumpTS(ctx, dst, ch.Platform, plan) }
	if plan.FlvURL != "" && (plan.HlsURL == "" || ch.Platform != live.PlatformDouyin) {
		res, e := t.openFLV(ctx, ch, plan)
		if e == nil {
			defer res.Body.Close()
			format = "flv"
			feed = func(dst io.Writer) error { _, err := io.Copy(dst, res.Body); return err }
		} else if plan.HlsURL == "" {
			http.Error(w, "no live media", 502)
			return
		}
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-loglevel", "error", "-protocol_whitelist", "pipe", "-f", format, "-i", "pipe:0", "-map", "0:v:0", "-map", "0:a:0?", "-c", "copy", "-mpegts_flags", "+resend_headers", "-muxdelay", "0", "-f", "mpegts", "pipe:1")
	serveTransport(w, cmd, cancel, feed)
}

// Closing the input and killing the child also unblocks a producer waiting on a full pipe.
func serveTransport(w http.ResponseWriter, cmd *exec.Cmd, cancel context.CancelFunc, feed func(io.Writer) error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		http.Error(w, "ffmpeg input unavailable", 503)
		return
	}
	defer in.Close()
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		http.Error(w, "ffmpeg unavailable", 503)
		return
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer in.Close()
		if feed(in) != nil {
			cancel()
		}
	}()
	timer := time.AfterFunc(30*time.Second, cancel)
	defer func() {
		timer.Stop()
		cancel()
		cmd.Process.Kill()
		cmd.Wait()
		<-finished
	}()
	var packet [188]byte
	if _, err = io.ReadFull(pipe, packet[:]); err != nil || packet[0] != 0x47 {
		http.Error(w, "no transport stream", 502)
		return
	}
	w.Header().Set("Content-Type", "video/mp2t")
	if _, err = w.Write(packet[:]); err != nil {
		return
	}
	for {
		if !timer.Stop() {
			return
		}
		timer.Reset(30 * time.Second)
		n, e := io.CopyN(w, pipe, 32<<10)
		if e != nil || n == 0 {
			return
		}
	}
}
