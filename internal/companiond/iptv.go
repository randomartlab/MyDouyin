package companiond

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/live"
	"douyin/internal/live/livehub"
)

var roomPattern = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")

func validIPTVRoom(p live.Platform, room string) bool {
	return live.IsLivePlatform(p) && !live.IsDesktopOnly(p) && roomPattern.MatchString(room)
}

type iptv struct {
	dir, key, base string
	ctx            context.Context
	cancel         context.CancelFunc
	refreshing     chan struct{}
	generation     uint64
	batches        [][]live.Channel
	sources        []func(context.Context) []live.Channel
	mu             sync.Mutex
	expires        time.Time
	rooms          []live.Channel
}

func newIPTV(dir string) (*iptv, error) {
	v := &iptv{dir: filepath.Join(dir, "Douyin")}
	if raw := os.Getenv("MYDOUYIN_IPTV_BASE_URL"); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || (u.Path != "" && u.Path != "/") {
			return nil, errors.New("invalid MYDOUYIN_IPTV_BASE_URL: expected HTTPS origin")
		}
		v.base = "https://" + u.Host
	}
	path := filepath.Join(dir, "iptv-signing-key")
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key = []byte(cryptoRandHex(32))
		err = writeAtomic0600(path, key)
	}
	if err != nil {
		return nil, err
	}
	if _, err := hex.DecodeString(string(key)); err != nil || len(key) != 64 {
		return nil, errors.New("invalid IPTV signing key")
	}
	v.key = string(key)
	v.sources = v.defaultSources()
	return v, nil
}

func (v *iptv) sign(value string) string {
	mac := hmac.New(sha256.New, []byte(v.key))
	mac.Write([]byte("iptv-v1/" + value))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

func (s *Server) registerIPTV(m *http.ServeMux) {
	v := s.television
	if v == nil {
		return
	}
	s.registerXtream(m, v)
	m.HandleFunc("GET /admin/api/iptv", s.requireAdmin(v.settings))
	m.HandleFunc("PUT /admin/api/iptv", s.requireAdmin(v.settings))
	m.HandleFunc("GET /iptv/{key}/{list}", v.playlist)
	m.HandleFunc("GET /iptv/{key}/{platform}/{room}", v.play)
}

func (v *iptv) settings(w http.ResponseWriter, r *http.Request) {
	v.mu.Lock()
	defer v.mu.Unlock()
	file := filepath.Join(v.dir, "iptv-rooms.json")
	var channels []live.Channel
	if r.Method == "PUT" {
		var input struct {
			Rooms string `json:"rooms"`
		}
		if decodeAdminJSON(r, &input) != nil || len(input.Rooms) > 16384 {
			writeAdminError(w, 400, "频道列表格式错误")
			return
		}
		for _, row := range strings.Split(input.Rooms, "\n") {
			f := strings.Fields(row)
			if len(f) == 0 {
				continue
			}
			if len(f) < 2 || !validIPTVRoom(live.Platform(f[0]), f[1]) {
				writeAdminError(w, 400, "每行填写平台、房间号和可选名称")
				return
			}
			channels = append(channels, live.Channel{Platform: live.Platform(f[0]), RoomID: f[1], Name: strings.Join(f[2:], " ")})
		}
		data, _ := json.Marshal(channels)
		if writeAtomic0600(file, data) != nil {
			writeAdminError(w, 500, "保存失败")
			return
		}
		v.expires = time.Time{}
		v.generation++
	} else if data, err := os.ReadFile(file); err == nil {
		json.Unmarshal(data, &channels)
	}
	var rows []string
	for _, ch := range channels {
		rows = append(rows, strings.TrimSpace(string(ch.Platform)+" "+ch.RoomID+" "+ch.Name))
	}
	paths := map[string]string{}
	for _, list := range []string{"all.m3u", "live.m3u", "follow.m3u", "douyin.m3u", "bilibili.m3u", "huya.m3u", "douyu.m3u"} {
		paths[list] = v.base + "/iptv/" + v.sign("playlist/"+list) + "/" + list
	}
	writeAdminJSON(w, 200, map[string]any{"paths": paths, "rooms": strings.Join(rows, "\n")})
}

func (v *iptv) close() {
	v.cancel()
	v.mu.Lock()
	wait := v.refreshing
	v.mu.Unlock()
	if wait != nil {
		<-wait
	}
}

func (v *iptv) channels(ctx context.Context) []live.Channel {
	for {
		v.mu.Lock()
		if time.Now().Before(v.expires) {
			rooms := v.rooms
			v.mu.Unlock()
			return rooms
		}
		if ctx.Err() != nil || v.ctx.Err() != nil {
			v.mu.Unlock()
			return nil
		}
		if v.refreshing == nil {
			v.refreshing = make(chan struct{})
			go v.refresh(v.generation)
		}
		wait := v.refreshing
		v.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil
		case <-v.ctx.Done():
			return nil
		case <-wait:
		}
	}
}

func (v *iptv) refresh(generation uint64) {
	ctx, cancel := context.WithTimeout(v.ctx, 10*time.Second)
	defer cancel()
	var rooms []live.Channel
	if data, err := os.ReadFile(filepath.Join(v.dir, "iptv-rooms.json")); err == nil {
		json.Unmarshal(data, &rooms)
	}
	if store, err := live.NewFollowStore(filepath.Join(v.dir, "live-follows.json")); err == nil {
		rooms = append(rooms, store.List()...)
	}
	sources := v.sources
	type result struct {
		index    int
		channels []live.Channel
	}
	results := make(chan result, len(sources))
	batches := make([][]live.Channel, len(sources))
	for i, source := range sources {
		go func() { results <- result{i, source(ctx)} }()
	}
	for range sources {
		r := <-results
		batches[r.index] = r.channels
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	close(v.refreshing)
	v.refreshing = nil
	if v.ctx.Err() != nil || generation != v.generation {
		return
	}
	for i, batch := range batches {
		// Never retain personal follows across logout or a failed account request.
		if len(batch) == 0 && i < len(v.batches) {
			for _, ch := range v.batches[i] {
				if hotGroup(ch.Group) {
					batches[i] = append(batches[i], ch)
				}
			}
		}
		rooms = append(rooms, batches[i]...)
	}
	v.batches = batches
	v.rooms = rooms
	v.expires = time.Now().Add(time.Minute)
}

func (v *iptv) defaultSources() []func(context.Context) []live.Channel {
	return []func(context.Context) []live.Channel{v.douyinRooms, v.biliRooms,
		func(ctx context.Context) []live.Channel {
			return directory(ctx, live.PlatformHuya, "https://www.huya.com/cache.php?m=LiveList&do=getLiveListByPage&page=1")
		},
		func(ctx context.Context) []live.Channel {
			return directory(ctx, live.PlatformDouyu, "https://www.douyu.com/gapi/rkc/directory/mixList/0_0/1")
		}}
}

func (v *iptv) douyinRooms(ctx context.Context) []live.Channel {
	var rooms []live.Channel
	client, err := dy.NewAt(v.dir, http.DefaultTransport.(*http.Transport).Clone())
	if err == nil {
		add := func(videos []dy.Video, group string) {
			for _, video := range videos {
				if video.Live != nil && !video.Live.Ended {
					rooms = append(rooms, live.Channel{Platform: live.PlatformDouyin, RoomID: video.Live.WebRID, Name: video.Author, Programme: video.Desc, Artwork: video.Cover, Group: group})
				}
			}
		}
		if _, err := os.Stat(filepath.Join(v.dir, "cookies.json")); err == nil {
			if followed, err := client.FollowLiveContext(ctx); err == nil {
				add(followed, "抖音关注")
			}
		}
		if hot, err := client.LiveRoomsContext(ctx)(); err == nil {
			add(hot, "抖音热门")
		}
	}
	return rooms
}

func (v *iptv) playlist(w http.ResponseWriter, r *http.Request) {
	if !hmac.Equal([]byte(r.PathValue("key")), []byte(v.sign("playlist/"+r.PathValue("list")))) {
		http.NotFound(w, r)
		return
	}
	list := r.PathValue("list")
	switch list {
	case "all.m3u", "live.m3u", "douyin.m3u", "bilibili.m3u", "huya.m3u", "douyu.m3u", "follow.m3u":
	default:
		http.NotFound(w, r)
		return
	}
	rooms := v.channels(r.Context())
	base := v.base
	if base == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	var out strings.Builder
	out.WriteString("#EXTM3U\n")
	seen := map[string]bool{}
	for _, ch := range rooms {
		if !validIPTVRoom(ch.Platform, ch.RoomID) {
			continue
		}
		switch list {
		case "all.m3u", "live.m3u":
		case "follow.m3u":
			if hotGroup(ch.Group) {
				continue
			}
		default:
			if list != string(ch.Platform)+".m3u" {
				continue
			}
		}

		id := string(ch.Platform) + "/" + ch.RoomID
		if seen[id] {
			continue
		}
		seen[id] = true
		name := strings.Join(strings.Fields(ch.Name), " ")
		if name == "" {
			name = id
		}
		group := string(ch.Platform)
		if hotGroup(ch.Group) || ch.Group == "抖音关注" || ch.Group == "哔哩哔哩关注" {
			group = ch.Group
		}
		fmt.Fprintf(&out, "#EXTINF:-1 tvg-id=%q group-title=%q,%s\n", id, group, name)
		if ch.Platform == live.PlatformBili {
			fmt.Fprint(&out, "#EXTVLCOPT:http-referrer=https://live.bilibili.com/\n#EXTVLCOPT:http-user-agent="+live.DesktopUA+"\n")
		}
		fmt.Fprintf(&out, "%s/iptv/%s/%s\n", base, v.sign(id), id)
	}
	if len(seen) == 0 && list != "follow.m3u" {
		http.Error(w, "no available rooms", 503)
		return
	}
	w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprint(w, out.String())
}

func (v *iptv) play(w http.ResponseWriter, r *http.Request) {
	platform, room := live.Platform(r.PathValue("platform")), r.PathValue("room")
	if !validIPTVRoom(platform, room) || !hmac.Equal([]byte(r.PathValue("key")), []byte(v.sign(string(platform)+"/"+room))) {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	plan, err := v.resolve(ctx, live.StreamRequest{Platform: platform, RoomID: room})
	target, e := url.Parse(cmp.Or(plan.HlsURL, plan.FlvURL))
	if err != nil || e != nil || target.Hostname() == "" || (target.Scheme != "https" && target.Scheme != "http") {
		http.Error(w, "no active stream", 503)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// Keep IP-bound streams on the same network as the resolver.
	if (platform == live.PlatformDouyu || platform == live.PlatformBili) && plan.FlvURL != "" {
		if relayFLV(w, r, platform, plan.FlvURL, plan.Referer) {
			return
		}
		if plan.HlsURL == "" {
			http.Error(w, "stream unavailable", 502)
			return
		}
	}
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func hotGroup(group string) bool {
	switch group {
	case "抖音热门", "哔哩哔哩热门", "虎牙热门", "斗鱼热门":
		return true
	}
	return false
}

func (v *iptv) cookies(platform string) func() string {
	return func() string {
		data, err := os.ReadFile(filepath.Join(v.dir, platform+"-cookies.json"))
		var cookies []dy.Cookie
		if err != nil || json.Unmarshal(data, &cookies) != nil {
			return ""
		}
		req := http.Request{Header: make(http.Header)}
		for _, c := range cookies {
			req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
		}
		return req.Header.Get("Cookie")
	}
}

func (v *iptv) biliRooms(ctx context.Context) []live.Channel {
	client := bili.New(bili.Config{ProfileDir: v.dir, Direct: true})
	var rooms []live.Channel
	add := func(rows []bili.LiveRoom, group string) {
		for _, r := range rows {
			if r.RoomID > 0 {
				rooms = append(rooms, live.Channel{Platform: live.PlatformBili, RoomID: strconv.FormatInt(r.RoomID, 10), Name: cmp.Or(r.UName, r.Title), Programme: r.Title, Artwork: r.Cover, Group: group})
			}
		}
	}
	if _, err := os.Stat(filepath.Join(v.dir, "bilibili-session.json")); err == nil {
		for page := 1; page <= 10; page++ {
			rows, more, err := client.LiveFollowing(ctx, page)
			if err != nil {
				break
			}
			add(rows, "哔哩哔哩关注")
			if !more {
				break
			}
		}
	}
	rows, _, _ := client.LiveRecommend(ctx, 1)
	add(rows, "哔哩哔哩热门")
	return rooms
}

func directory(ctx context.Context, p live.Platform, endpoint string) []live.Channel {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", live.DesktopUA)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil
	}
	return decodeDirectory(p, io.LimitReader(resp.Body, 4<<20))
}

func decodeDirectory(p live.Platform, r io.Reader) []live.Channel {
	var payload struct {
		Data struct {
			Datas []struct {
				ProfileRoom                json.Number
				Nick, RoomName, Screenshot string
			}
			RL []struct {
				Rid          json.Number
				NN, RN, RS16 string
			}
		}
	}
	if json.NewDecoder(r).Decode(&payload) != nil {
		return nil
	}
	var rooms []live.Channel
	add := func(id json.Number, name, group, title, cover string) {
		if n, err := id.Int64(); err == nil && n > 0 && len(rooms) < 20 {
			rooms = append(rooms, live.Channel{Platform: p, RoomID: id.String(), Name: name, Group: group, Programme: title, Artwork: cover})
		}
	}
	switch p {
	case live.PlatformHuya:
		for _, row := range payload.Data.Datas {
			add(row.ProfileRoom, cmp.Or(row.Nick, row.RoomName), "虎牙热门", row.RoomName, row.Screenshot)
		}
	case live.PlatformDouyu:
		for _, row := range payload.Data.RL {
			add(row.Rid, cmp.Or(row.NN, row.RN), "斗鱼热门", row.RN, row.RS16)
		}
	}
	return rooms
}

func allowMedia(p live.Platform, u *url.URL) bool {
	if u == nil || u.User != nil || u.Port() != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch p {
	case live.PlatformBili:
		return strings.HasSuffix(host, ".bilivideo.com") || strings.HasSuffix(host, ".bilivideo.cn")
	case live.PlatformDouyu:
		return strings.HasSuffix(host, ".douyucdn.cn") || strings.HasSuffix(host, ".douyucdn2.cn") || strings.HasSuffix(host, ".douyucdn.com")
	}
	return false
}

var mediaTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 12 * time.Second
	return t
}()

func relayFLV(w http.ResponseWriter, r *http.Request, p live.Platform, raw, referer string) bool {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, raw, nil)
	if err != nil || !allowMedia(p, req.URL) {
		return false
	}
	req.Header.Set("User-Agent", live.DesktopUA)
	req.Header.Set("Referer", referer)
	client := http.Client{Transport: mediaTransport, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) > 3 || !allowMedia(p, next.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return false
	}
	var magic [3]byte
	if _, err := io.ReadFull(resp.Body, magic[:]); err != nil || string(magic[:]) != "FLV" {
		return false
	}
	w.Header().Set("Content-Type", "video/x-flv")
	if r.Method != http.MethodHead {
		w.Write(magic[:])
		io.Copy(w, resp.Body)
	}
	return true
}

func (v *iptv) resolve(ctx context.Context, request live.StreamRequest) (live.StreamPlan, error) {
	client, err := dy.NewAt(v.dir, http.DefaultTransport.(*http.Transport).Clone())
	if err != nil {
		return live.StreamPlan{}, err
	}
	hub, err := livehub.New(livehub.Config{HuyaCookies: v.cookies("huya"), DouyuCookies: v.cookies("douyu"), Douyin: client, Bili: bili.New(bili.Config{ProfileDir: v.dir, Direct: true})})
	if err != nil {
		return live.StreamPlan{}, err
	}
	return hub.ResolveStream(ctx, request)
}
