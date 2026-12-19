package companiond

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"douyin/internal/live"
)

var errMedia = errors.New("unsupported live media")

func xtMediaURL(p live.Platform, u *url.URL) bool {
	if u == nil || u.User != nil || u.Port() != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch p {
	case live.PlatformBili:
		return allowMedia(p, u) || strings.HasSuffix(host, ".v.smtcdns.net")
	case live.PlatformDouyin:
		return strings.HasSuffix(host, ".douyincdn.com") || strings.HasSuffix(host, ".douyinpic.com")
	case live.PlatformHuya:
		return strings.HasSuffix(host, ".huya.com") || strings.HasSuffix(host, ".msstatic.com")
	default:
		return allowMedia(p, u)
	}
}

// Resolve once, then dial the checked IP rather than resolving the host again.
func dialMedia(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
			continue
		}
		conn, e := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if e == nil {
			return conn, nil
		}
	}
	return nil, errMedia
}

var xtTransport = &http.Transport{DialContext: dialMedia, ResponseHeaderTimeout: 10 * time.Second, TLSHandshakeTimeout: 8 * time.Second, IdleConnTimeout: 30 * time.Second}

func mediaGET(ctx context.Context, p live.Platform, raw, ref string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil || !xtMediaURL(p, req.URL) {
		return nil, errMedia
	}
	req.Header.Set("User-Agent", live.DesktopUA)
	req.Header.Set("Referer", ref)
	client := http.Client{Transport: xtTransport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || !xtMediaURL(p, r.URL) {
			return errMedia
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, errMedia
	}
	return res, nil
}

type mediaList struct {
	first int64
	urls  []string
	ended bool
}

// Only plain MPEG-TS media playlists are supported. Never hand playlist URLs to FFmpeg.
func parseSegments(p live.Platform, base *url.URL, data string) (mediaList, error) {
	var list mediaList
	if !strings.HasPrefix(data, "#EXTM3U") {
		return list, errMedia
	}
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"):
			n, err := strconv.ParseInt(strings.TrimPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"), 10, 63)
			if err != nil || n < 0 {
				return list, errMedia
			}
			list.first = n
		case line == "#EXT-X-ENDLIST":
			list.ended = true
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF"), strings.HasPrefix(line, "#EXT-X-BYTERANGE"), strings.Contains(line, "URI="):
			return list, errMedia
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		default:
			u, err := base.Parse(line)
			if err != nil || !xtMediaURL(p, u) || len(list.urls) >= 512 {
				return list, errMedia
			}
			list.urls = append(list.urls, u.String())
		}
	}
	if len(list.urls) == 0 {
		return list, errMedia
	}
	return list, nil
}

func pumpTS(ctx context.Context, out io.Writer, p live.Platform, plan live.StreamPlan) error {
	var next int64
	for {
		res, err := mediaGET(ctx, p, plan.HlsURL, plan.Referer)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		if err != nil || len(data) >= 1<<20 {
			return errMedia
		}
		list, err := parseSegments(p, res.Request.URL, string(data))
		if err != nil {
			return err
		}
		for i, raw := range list.urls {
			seq := list.first + int64(i)
			if seq < next {
				continue
			}
			seg, err := mediaGET(ctx, p, raw, plan.Referer)
			if err != nil {
				return err
			}
			var magic [1]byte
			_, err = io.ReadFull(seg.Body, magic[:])
			if err == nil && magic[0] == 0x47 {
				_, err = out.Write(magic[:])
				if err == nil {
					_, err = io.Copy(out, seg.Body)
				}
			} else {
				err = errMedia
			}
			seg.Body.Close()
			if err != nil {
				return err
			}
			next = seq + 1
		}
		if list.ended {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (t *xtMedia) openFLV(ctx context.Context, ch live.Channel, plan live.StreamPlan) (*http.Response, error) {
	res, err := mediaGET(ctx, ch.Platform, plan.FlvURL, plan.Referer)
	if err == nil || ctx.Err() != nil {
		return res, err
	}
	for _, line := range plan.Lines {
		if line.Active || line.Protocol != "flv" || line.ID == "" || strings.HasPrefix(line.ID, "scdn") || strings.HasPrefix(line.ID, "pcdn") {
			continue
		}
		if line.URL != "" && line.URL != plan.FlvURL {
			return mediaGET(ctx, ch.Platform, line.URL, plan.Referer)
		}
		if ch.Platform == live.PlatformDouyu {
			alt, e := t.source.resolve(ctx, live.StreamRequest{Platform: ch.Platform, RoomID: ch.RoomID, LineID: line.ID})
			if e != nil {
				return nil, e
			}
			return mediaGET(ctx, ch.Platform, alt.FlvURL, alt.Referer)
		}
	}
	return nil, err
}
