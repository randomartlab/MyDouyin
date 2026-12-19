package companiond

import (
	"cmp"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"douyin/internal/live"
)

const xtUser = "mydouyin"

type xtAccount struct {
	Enabled  bool   `json:"enabled"`
	Username string `json:"username"`
	Password string `json:"password"`
}
type xtream struct {
	media  *xtMedia
	file   string
	mu     sync.Mutex
	recent map[int]xtEntry
}
type xtEntry struct {
	ch    live.Channel
	until time.Time
}
type xtChannel struct {
	Num             int    `json:"num"`
	Name            string `json:"name"`
	Type            string `json:"stream_type"`
	ID              int    `json:"stream_id"`
	Icon            string `json:"stream_icon"`
	EPG             string `json:"epg_channel_id"`
	Category        string `json:"category_id"`
	Added           string `json:"added"`
	Archive         int    `json:"tv_archive"`
	ArchiveDuration int    `json:"tv_archive_duration"`
	Direct          string `json:"direct_source"`
	Adult           string `json:"is_adult"`
	room            live.Channel
}

var xtNames = []string{"Douyin", "Bilibili", "Huya", "Douyu", "我的关注", "自选频道"}

func xtreamPath(p string) bool {
	return p == "/player_api.php" || p == "/xmltv.php" || p == "/get.php" || strings.HasPrefix(p, "/live/")
}
func (s *Server) registerXtream(m *http.ServeMux, v *iptv) {
	x := &xtream{media: &xtMedia{source: v, slots: make(chan struct{}, 2)}, file: filepath.Join(s.dataDir, "xtream.json"), recent: map[int]xtEntry{}}
	for _, method := range []string{"GET", "PUT"} {
		m.HandleFunc(method+" /admin/api/xtream", s.requireAdmin(x.settings))
	}
	for _, path := range []string{"GET /player_api.php", "POST /player_api.php", "GET /get.php", "GET /xmltv.php", "GET /live/{username}/{password}/{stream}"} {
		m.HandleFunc(path, x.serve)
	}
}

func (x *xtream) account() xtAccount {
	var a xtAccount
	data, err := os.ReadFile(x.file)
	if err != nil || json.Unmarshal(data, &a) != nil || a.Username != xtUser || len(a.Password) != 24 {
		return xtAccount{Username: xtUser}
	}
	return a
}
func (x *xtream) settings(w http.ResponseWriter, r *http.Request) {
	x.mu.Lock()
	defer x.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	a := x.account()
	if r.Method == "PUT" {
		var in struct {
			Enabled *bool `json:"enabled"`
			Reset   bool  `json:"reset"`
		}
		if decodeAdminJSON(r, &in) != nil || in.Enabled == nil {
			writeAdminError(w, 400, "请指定启用状态")
			return
		}
		a.Enabled = *in.Enabled
		if a.Enabled && (a.Password == "" || in.Reset) {
			a.Password = cryptoRandHex(12)
		}
		if !a.Enabled {
			a.Password = ""
		}
		data, _ := json.Marshal(a)
		if writeAtomic0600(x.file, data) != nil {
			writeAdminError(w, 500, "无法保存 Xtream 配置")
			return
		}
	}
	writeAdminJSON(w, 200, a)
}

func xtID(ch live.Channel) int {
	sum := sha256.Sum256([]byte(string(ch.Platform) + "/" + ch.RoomID))
	return 1 + int(binary.BigEndian.Uint32(sum[:4])%2147483646)
}
func (x *xtream) channels(r *http.Request) []xtChannel {
	rooms := x.media.source.channels(r.Context())
	x.mu.Lock()
	defer x.mu.Unlock()
	now := time.Now()
	for id, e := range x.recent {
		if now.After(e.until) {
			delete(x.recent, id)
		}
	}
	out := []xtChannel{}
	seen := map[int]bool{}
	for _, ch := range rooms {
		if !validIPTVRoom(ch.Platform, ch.RoomID) {
			continue
		}
		id := xtID(ch)
		if seen[id] {
			continue
		}
		if old, ok := x.recent[id]; ok && (old.ch.Platform != ch.Platform || old.ch.RoomID != ch.RoomID) {
			continue
		}
		seen[id] = true
		cat := "6"
		if hotGroup(ch.Group) {
			cat = map[live.Platform]string{live.PlatformDouyin: "1", live.PlatformBili: "2", live.PlatformHuya: "3", live.PlatformDouyu: "4"}[ch.Platform]
		} else if strings.HasSuffix(ch.Group, "关注") {
			cat = "5"
		}
		name := cmp.Or(strings.Join(strings.Fields(ch.Name), " "), string(ch.Platform)+" "+ch.RoomID)
		icon := ""
		if u, e := url.Parse(ch.Artwork); e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil {
			icon = ch.Artwork
		}
		out = append(out, xtChannel{Num: len(out) + 1, Name: name, Type: "live", ID: id, Icon: icon, EPG: strconv.Itoa(id), Category: cat, Added: "0", Adult: "0", room: ch})
		x.recent[id] = xtEntry{ch, now.Add(12 * time.Hour)}
	}
	return out
}

func (x *xtream) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	a := x.account()
	if !a.Enabled {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16384)
	user, pass := r.FormValue("username"), r.FormValue("password")
	stream := r.PathValue("stream")
	if stream != "" {
		user, pass = r.PathValue("username"), r.PathValue("password")
	}
	if user != a.Username || subtle.ConstantTimeCompare([]byte(pass), []byte(a.Password)) != 1 {
		if r.URL.Path == "/player_api.php" {
			writeAdminJSON(w, 200, map[string]any{"user_info": map[string]int{"auth": 0}})
		} else {
			http.NotFound(w, r)
		}
		return
	}
	if stream != "" {
		id, err := strconv.Atoi(strings.TrimSuffix(stream, ".ts"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		x.mu.Lock()
		entry := x.recent[id]
		x.mu.Unlock()
		if time.Now().After(entry.until) {
			for _, item := range x.channels(r) {
				if item.ID == id {
					entry = xtEntry{ch: item.room, until: time.Now().Add(time.Minute)}
					break
				}
			}
		}
		if time.Now().After(entry.until) {
			http.NotFound(w, r)
			return
		}
		x.media.stream(w, r, entry.ch)
		return
	}
	base := x.media.source.base
	if base == "" {
		base = "http://" + r.Host
		if r.TLS != nil {
			base = "https://" + r.Host
		}
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil {
		http.Error(w, "invalid host", 400)
		return
	}
	action := r.FormValue("action")
	now := time.Now().UTC()
	if r.URL.Path == "/player_api.php" {
		switch action {
		case "":
			port := u.Port()
			if port == "" {
				port = "80"
				if u.Scheme == "https" {
					port = "443"
				}
			}
			httpsPort := "443"
			if u.Scheme == "https" {
				httpsPort = port
			}
			info := map[string]any{"auth": 1, "status": "Active", "username": user, "password": pass, "is_trial": "0", "exp_date": nil, "created_at": "0", "active_cons": strconv.Itoa(len(x.media.slots)), "max_connections": "2", "allowed_output_formats": []string{"ts"}, "message": ""}
			server := map[string]any{"url": u.Hostname(), "port": port, "https_port": httpsPort, "server_protocol": u.Scheme, "timezone": "UTC", "timestamp_now": now.Unix(), "time_now": now.Format(time.DateTime), "rtmp_port": "0"}
			writeAdminJSON(w, 200, map[string]any{"user_info": info, "server_info": server})
			return
		case "get_live_categories":
			var cats []map[string]any
			for i, n := range xtNames {
				cats = append(cats, map[string]any{"category_id": strconv.Itoa(i + 1), "category_name": n, "parent_id": 0})
			}
			writeAdminJSON(w, 200, cats)
			return
		case "get_live_streams", "get_short_epg", "get_simple_data_table":
		default:
			writeAdminJSON(w, 200, []int{})
			return
		}
	}
	channels := x.channels(r)
	switch r.URL.Path {
	case "/xmltv.php":
		var list []station
		for _, c := range channels {
			ch := c.room
			ch.Name = cmp.Or(ch.Programme, c.Name)
			list = append(list, station{GuideNumber: c.EPG, GuideName: c.Name, room: ch})
		}
		writeGuide(w, list, now)
		return
	case "/get.php":
		w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
		fmt.Fprintln(w, "#EXTM3U")
		for _, c := range channels {
			idx, _ := strconv.Atoi(c.Category)
			fmt.Fprintf(w, "#EXTINF:-1 tvg-id=%q group-title=%q,%s\n%s/live/%s/%s/%d.ts\n", c.EPG, xtNames[idx-1], c.Name, base, user, pass, c.ID)
		}
		return
	}
	if action == "get_live_streams" {
		cat := r.FormValue("category_id")
		out := []xtChannel{}
		for _, c := range channels {
			if cat == "" || cat == "0" || cat == c.Category {
				out = append(out, c)
			}
		}
		writeAdminJSON(w, 200, out)
		return
	}
	epg := []map[string]any{}
	for _, c := range channels {
		if c.EPG != r.FormValue("stream_id") {
			continue
		}
		start := now.Truncate(time.Hour)
		end := start.Add(time.Hour)
		enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
		epg = append(epg, map[string]any{"id": c.EPG, "epg_id": c.EPG, "channel_id": c.EPG, "title": enc(cmp.Or(c.room.Programme, c.Name)), "description": enc(c.Name), "start": start.Format(time.DateTime), "end": end.Format(time.DateTime), "start_timestamp": strconv.FormatInt(start.Unix(), 10), "stop_timestamp": strconv.FormatInt(end.Unix(), 10), "now_playing": 1, "has_archive": 0, "lang": "zh"})
	}
	writeAdminJSON(w, 200, map[string]any{"epg_listings": epg})
}
