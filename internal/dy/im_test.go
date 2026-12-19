package dy

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"douyin/internal/sign"
)

// A conversation as the inbox sends it decodes to its peer and its
// messages: whose, Douyin's tips with their templates filled, text, and
// something else as a placeholder; the user's own sec_uid tells theirs.
func TestChatDecode(t *testing.T) {
	person := func(uid uint64, sec string) []byte { return pb(nil).uint(1, uid).str(5, sec) }
	info := pb(nil).str(1, "0:1:1:2").bytes(6, pb(nil).bytes(1, person(1, "me")).bytes(1, person(2, "them")))
	msg := func(kind, from uint64, content string, ms uint64) []byte {
		return pb(nil).uint(6, kind).uint(7, from).str(8, content).uint(10, ms)
	}
	conv := pb(nil).bytes(1, info).
		bytes(2, msg(1, 1, `{"tips":"请遵守{{0}}","template":[{"key":"0","name":"《公约》"}]}`, 1000)).
		bytes(2, msg(1, 1, `{"tips":"火花当天重燃 {{0}}","template":[{"key":0,"name":"去聊天"}]}`, 1500)).
		bytes(2, msg(7, 2, `{"text":"你好"}`, 2000)).
		bytes(2, msg(7, 1, `{"text":"在的"}`, 3000)).
		bytes(2, msg(27, 1, `{}`, 3100)).
		bytes(2, msg(30, 1, `{}`, 3200)).
		bytes(2, msg(150, 2, `{"name":"旅行.pdf"}`, 3300)).
		bytes(2, msg(70, 2, `{"actions":{}}`, 4000)).
		bytes(2, msg(8, 2, `{"aweType":800,"itemId":"7097473243912621351","content_title":"猫 ","cover_url":{"url_list":["https://p/c.jpg"]}}`, 5000)).
		bytes(2, msg(8, 1, `{"aweType":800,"itemId":"7097473243912621352","content_title":""}`, 6000)).
		bytes(2, msg(105, 1, `{"aweType":10500,"itemId":"7097473243912621353","comment":"说得好","comment_user_name":"某人"}`, 7000)).
		bytes(2, msg(77, 2, `{"aweType":0,"itemId":"7097473243912621354","content_title":"文案"}`, 8000))
	ch, err := chat(conv, "me")
	if err != nil {
		t.Fatal(err)
	}
	want := []Message{
		{Mine: true, Tip: true, Text: "请遵守《公约》", Time: time.UnixMilli(1000)},
		{Mine: true, Tip: true, Text: "火花当天重燃 去聊天", Time: time.UnixMilli(1500)},
		{Text: "你好", Time: time.UnixMilli(2000)},
		{Mine: true, Text: "在的", Time: time.UnixMilli(3000)},
		{Mine: true, Text: "[图片]", Time: time.UnixMilli(3100)},
		{Mine: true, Text: "[视频]", Time: time.UnixMilli(3200)},
		{Text: "[文件] 旅行.pdf", Time: time.UnixMilli(3300)},
		{Text: "[分享或卡片，请在抖音里查看]", Time: time.UnixMilli(4000)},
		{Text: "[视频] 猫", Share: Share{ID: "7097473243912621351", Title: "猫", Cover: "https://p/c.jpg"}, Time: time.UnixMilli(5000)},
		{Mine: true, Text: "[视频]", Share: Share{ID: "7097473243912621352"}, Time: time.UnixMilli(6000)},
		{Mine: true, Text: "[评论] 说得好", Share: Share{ID: "7097473243912621353", Comment: "说得好", Commenter: "某人"}, Time: time.UnixMilli(7000)},
		{Text: "[图文] 文案", Share: Share{ID: "7097473243912621354", Album: true, Title: "文案"}, Time: time.UnixMilli(8000)},
	}
	if ch.ID != "0:1:1:2" || ch.Peer.ID != "them" || len(ch.Msgs) != len(want) {
		t.Fatalf("got %+v", ch)
	}
	for i, m := range ch.Msgs {
		if m != want[i] {
			t.Errorf("message %d: %+v, want %+v", i, m, want[i])
		}
	}
	// A chat with oneself, which a video shared to oneself makes, has the
	// user as its peer.
	self := pb(nil).bytes(1, pb(nil).str(1, "0:1:1:1").bytes(6, pb(nil).bytes(1, person(1, "me")).bytes(1, person(1, "me"))))
	if ch, err := chat(self, "me"); err != nil || ch.Peer.ID != "me" {
		t.Errorf("self chat: peer %q (%v)", ch.Peer.ID, err)
	}
	if _, err := fields([]byte{0x0a, 0x05, 'a'}); err == nil {
		t.Error("a field longer than its message decoded")
	}
}

func TestChatStickerDecode(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		label   string
		sticker Sticker
	}{
		{"互动表情", `{"aweType":507,"display_name":"晚上好","width":200,"height":200,"url":{"uri":"https://cdn.example/still.png","url_list":["https://cdn.example/motion.webp"]}}`, "[表情] 晚上好", Sticker{URLs: []string{"https://cdn.example/still.png", "https://cdn.example/motion.webp"}, Width: 200, Height: 200}},
		{"骰子", `{"aweType":507,"display_name":"摇骰子","url":{"url_list":["https://cdn.example/result.png"]},"animate_url":{"static_url":{"url_list":["https://cdn.example/roll.webp"]}}}`, "[表情] 摇骰子", Sticker{URLs: []string{"https://cdn.example/result.png", "https://cdn.example/roll.webp"}}},
		{"收藏表情", `{"aweType":501,"url":{"uri":"joker/object-id","url_list":["https://cdn.example/sticker.gif"],"width":240,"height":160}}`, "[表情]", Sticker{URLs: []string{"https://cdn.example/sticker.gif"}, Width: 240, Height: 160}},
		{"失效表情", `{"aweType":507,"display_name":"比心","url":{"url_list":["file:///var/sticker.png"]}}`, "[表情] 比心", Sticker{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch, err := chat(pb(nil).bytes(2, pb(nil).uint(6, 5).str(8, tc.content)), "me")
			if err != nil || len(ch.Msgs) != 1 {
				t.Fatalf("chat: %+v, %v", ch, err)
			}
			m := ch.Msgs[0]
			if m.Share.ID != "" || m.Text != tc.label || !reflect.DeepEqual(m.Sticker, &tc.sticker) {
				t.Fatalf("message = %+v, sticker = %+v", m, m.Sticker)
			}
		})
	}
}

// A definition is the smallest H.264 mp4 of it, which has the sound: never
// the dash gear beside it, the picture alone, however small.
func TestPlayURLQualities(t *testing.T) {
	type gear = struct {
		Name   string `json:"gear_name"`
		H265   int    `json:"is_h265"`
		Format string
		Addr   addr `json:"play_addr"`
	}
	g := func(name, format string, w, h int, size int64) gear {
		return gear{Name: name, Format: format, Addr: addr{URLs: []string{"https://x/aweme/v1/play/?" + name + format}, W: w, H: h, Size: size}}
	}
	u, _, qs := playURL(addr{}, []gear{
		g("normal_720_0", "mp4", 1280, 720, 40),
		g("low_720_0", "dash", 1280, 720, 39),
		g("lower_540_0", "mp4", 1024, 576, 31),
		g("low_540_0", "dash", 1024, 576, 30),
		g("adapt_low_540_0", "mp4", 1024, 576, 25),
		func() gear { x := g("1080_1_1", "mp4", 1920, 1080, 20); x.H265 = 1; return x }(),
	}, true)
	if u != "https://x/aweme/v1/play/?lower_540_0mp4" {
		t.Fatalf("智能 picked %s", u)
	}
	if len(qs) != 2 || qs[0].Name != "720P" || qs[0].Size != 40 || qs[1].Name != "540P" || qs[1].Size != 31 {
		t.Fatalf("qualities %+v", qs)
	}
}

func TestPlayURLSupports8K4KAnd2K(t *testing.T) {
	type gear = struct {
		Name   string `json:"gear_name"`
		H265   int    `json:"is_h265"`
		Format string
		Addr   addr `json:"play_addr"`
	}
	g := func(name, format string, h265, w, h int, size int64) gear {
		return gear{Name: name, Format: format, H265: h265, Addr: addr{URLs: []string{"https://x/aweme/v1/play/?" + name + "_" + format}, W: w, H: h, Size: size}}
	}
	gears := []gear{
		g("uhd_8k", "mp4", 1, 4320, 7680, 981),
		g("ame_bvc1_adapt_lower_4_1", "mp4", 1, 4096, 2048, 624),
		g("ame_bvc1_adapt_lowest_4_1", "mp4", 1, 4096, 2048, 418),
		g("ame_bvc1_adapt_lowest_4_1", "dash", 1, 4096, 2048, 391),
		g("adapt_lowest_1440_1", "mp4", 1, 2880, 1440, 266),
		g("normal_1080_0", "mp4", 0, 2160, 1080, 221),
		g("normal_720_0", "mp4", 0, 1440, 720, 175),
		g("lower_540_0", "mp4", 0, 1152, 576, 116),
	}
	type quality struct {
		name string
		size int64
	}
	for _, tc := range []struct {
		hevc bool
		want []quality
	}{
		{true, []quality{{"8K", 981}, {"4K", 418}, {"2K", 266}, {"1080P", 221}, {"720P", 175}, {"540P", 116}}},
		// No HEVC decoder (Windows without the extension): 8K, 4K and 2K exist
		// only as HEVC, so they are not offered at all (#127).
		{false, []quality{{"1080P", 221}, {"720P", 175}, {"540P", 116}}},
	} {
		u, _, qs := playURL(addr{}, gears, tc.hevc)
		if u != "https://x/aweme/v1/play/?lower_540_0_mp4" {
			t.Fatalf("hevc=%v: 智能 picked %s", tc.hevc, u)
		}
		if len(qs) != len(tc.want) {
			t.Fatalf("hevc=%v: qualities %+v", tc.hevc, qs)
		}
		for i, w := range tc.want {
			if qs[i].Name != w.name || qs[i].Size != w.size {
				t.Fatalf("hevc=%v: quality[%d] = %+v, want %+v", tc.hevc, i, qs[i], w)
			}
		}
	}
}

func TestPlayURLAndVideosKeepDirectCDNBackupURLsAndLiveFetchedAt(t *testing.T) {
	a := aweme{
		ID:   "7500001",
		Desc: "弱网备选CDN",
	}
	a.Video.PlayAddr = addr{
		URLs: []string{
			"https://v3-web.douyinvod.com/top-direct.mp4",
			"https://www.douyin.com/aweme/v1/play/?video_id=top",
			"https://v26-web.douyinvod.com/top-backup.mp4",
		},
		W:    1920,
		H:    1080,
		Size: 100,
	}
	a.Video.Gears = []struct {
		Name   string `json:"gear_name"`
		H265   int    `json:"is_h265"`
		Format string
		Addr   addr `json:"play_addr"`
	}{
		{
			Name:   "normal_1080_0",
			Format: "mp4",
			Addr: addr{
				URLs: []string{
					"https://v3-web.douyinvod.com/1080-a.mp4",
					"https://www.douyin.com/aweme/v1/play/?video_id=1080",
					"https://v26-web.douyinvod.com/1080-b.mp4",
				},
				W:    1920,
				H:    1080,
				Size: 80,
			},
		},
	}
	vs := videos([]aweme{a})
	if len(vs) != 1 {
		t.Fatalf("videos len = %d, want 1", len(vs))
	}
	v := vs[0]
	if v.PlayURL != "https://www.douyin.com/aweme/v1/play/?video_id=1080" {
		t.Fatalf("PlayURL = %q", v.PlayURL)
	}
	wantBackups := []string{
		"https://v3-web.douyinvod.com/1080-a.mp4",
		"https://v26-web.douyinvod.com/1080-b.mp4",
	}
	if !slices.Equal(v.PlayBackupURLs, wantBackups) {
		t.Fatalf("PlayBackupURLs = %v, want %v", v.PlayBackupURLs, wantBackups)
	}
	if len(v.Qualities) != 1 || !slices.Equal(v.Qualities[0].BackupURLs, wantBackups) {
		t.Fatalf("Qualities = %+v, want BackupURLs %v", v.Qualities, wantBackups)
	}

	raw := `{"id_str":"999","status":2,"title":"开播","owner":{"id_str":"1","nickname":"主播","web_rid":"888"},"stream_url":{"hls_pull_url":"https://live.example/a.m3u8"}}`
	lv, ok := decodeRoom([]byte(raw), true)
	if !ok || lv.Live == nil || lv.Live.FetchedAt.IsZero() {
		t.Fatalf("decodeRoom FetchedAt = %+v, ok=%v", lv.Live, ok)
	}
}

// groupConv is a group chat's info as Douyin sends it (ConversationInfoV2):
// its short ID, type 2, whether the user is in it, and its core info.
func groupConv(short uint64, name, icon string, member bool, ext map[string]string) []byte {
	core := pb(nil).str(5, name).str(7, icon)
	for k, v := range ext {
		core = core.bytes(11, pb(nil).str(1, k).str(2, v))
	}
	return pb(nil).str(1, fmt.Sprint("0:2:", short)).uint(2, short).uint(3, 2).uint(8, uint64(b2i(member))).bytes(50, core)
}

// fakeIMClient answers as Douyin did on 2026-12-04: im/user/info with
// 参数不合法 past 50 sec_uids, else the named ones it is asked of;
// im/spotlight/relation with spotlight, its recent shares only when asked as
// the web page asks; the IM's get_info_list (610) with the groups asked of.
func fakeIMClient(t *testing.T, spotlight string, names map[string]string, groups map[uint64][]byte) *Client {
	t.Helper()
	c := &Client{http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
		body := `{"status_code":0}`
		switch r.URL.Path {
		case "/v2/conversation/get_info_list":
			req, _ := io.ReadAll(r.Body)
			reply := pb(nil)
			envelope, _ := fields(req)
			for _, e := range envelope {
				if e.n != 8 {
					continue
				}
				cmds, _ := fields(e.raw)
				for _, cmd := range cmds {
					asked, _ := fields(cmd.raw)
					for _, a := range asked {
						conv, _ := fields(a.raw)
						for _, f := range conv {
							if info, ok := groups[f.v]; ok && f.n == 2 {
								reply = reply.bytes(1, info)
							}
						}
					}
				}
			}
			out := pb(nil).uint(3, 0).bytes(6, pb(nil).bytes(610, reply))
			return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(out))}, nil
		case "/aweme/v1/web/im/user/info/":
			b, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(b))
			var ids []string
			json.Unmarshal([]byte(form.Get("sec_user_ids")), &ids)
			if len(ids) > 50 {
				body = `{"status_code":5,"status_msg":"参数不合法","data":null}`
				break
			}
			var data []map[string]any
			for _, id := range ids {
				if n, ok := names[id]; ok {
					nick, remark, _ := strings.Cut(n, "|") // "nickname|remark" for one the user gave a remark
					data = append(data, map[string]any{"sec_uid": id, "nickname": nick, "remark_name": remark, "avatar_thumb": map[string]any{"url_list": []string{"https://p/" + id}}})
				}
			}
			out, _ := json.Marshal(map[string]any{"status_code": 0, "data": data})
			body = string(out)
		case "/aweme/v1/web/im/spotlight/relation/":
			body = spotlight
			if r.URL.Query().Get("source") != "coldup" {
				var m map[string]any
				json.Unmarshal([]byte(spotlight), &m)
				m["mix_recent_share_users"] = nil
				out, _ := json.Marshal(m)
				body = string(out)
			}
		default:
			t.Errorf("asked %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}, signer: sign.New(ua)}
	c.login.Store(&login{cookie: "sessionid=s"})
	return c
}

// Every chat of an inbox longer than Douyin answers names for at once gets
// its peer's name and picture (#134), and a group chat's messages who sent
// them; the group keeps its own name.
func TestChatNamesLongInbox(t *testing.T) {
	names := map[string]string{}
	var chats []Chat
	for i := range 90 {
		id := fmt.Sprint("peer", i)
		names[id] = fmt.Sprint("朋友", i)
		chats = append(chats, Chat{Peer: User{ID: id}})
	}
	names["member"] = "群友"
	chats = append(chats, Chat{Group: true, Peer: User{Name: "羽毛球群"}, Msgs: []Message{{Sender: User{ID: "member"}, Text: "几点"}, {Mine: true, Text: "八点"}}})
	c := fakeIMClient(t, "", names, nil)
	if err := c.names(chats); err != nil {
		t.Fatal(err)
	}
	for _, ch := range chats[:90] {
		if ch.Peer.Name != names[ch.Peer.ID] || ch.Peer.Avatar != "https://p/"+ch.Peer.ID {
			t.Fatalf("chat with %s: %+v", ch.Peer.ID, ch.Peer)
		}
	}
	if g := chats[90]; g.Peer.Name != "羽毛球群" || g.Msgs[0].Sender.Name != "群友" || g.Msgs[0].Sender.Avatar != "https://p/member" || g.Msgs[1].Sender.Name != "" {
		t.Fatalf("group chat %+v", g)
	}
}

// Chats show the remark the user gave an account in Douyin before its
// nickname, for the peer and for who sent a group's messages, and keep the
// nickname (#830).
func TestChatNamesPreferRemark(t *testing.T) {
	chats := []Chat{
		{Peer: User{ID: "wang"}},
		{Peer: User{ID: "li"}},
		{Peer: User{ID: "blank"}},
		{Group: true, Peer: User{Name: "家人群"}, Msgs: []Message{{Sender: User{ID: "wang"}, Text: "吃饭"}, {Sender: User{ID: "li"}, Text: "好"}}},
	}
	c := fakeIMClient(t, "", map[string]string{"wang": "✨w_88|老王", "li": "Li", "blank": "空白| "}, nil)
	if err := c.names(chats); err != nil {
		t.Fatal(err)
	}
	for i, want := range []User{{Name: "老王", Nickname: "✨w_88"}, {Name: "Li", Nickname: "Li"}, {Name: "空白", Nickname: "空白"}} {
		if p := chats[i].Peer; p.Name != want.Name || p.Nickname != want.Nickname {
			t.Fatalf("chat %d peer %+v, want name %q nickname %q", i, p, want.Name, want.Nickname)
		}
	}
	if g := chats[3]; g.Peer.Name != "家人群" || g.Msgs[0].Sender.Name != "老王" || g.Msgs[1].Sender.Name != "Li" {
		t.Fatalf("group chat %+v", g)
	}
}

// A group chat in the inbox is the group, by its name and the picture the
// web page shows first, and says who sent each message not the user's; the
// user's own are theirs by their sec_uid, as a group's first page of
// members may leave the user out.
func TestGroupChatDecode(t *testing.T) {
	msg := func(sec string, text string, ms uint64) []byte {
		return pb(nil).uint(6, 7).uint(7, 9).str(8, `{"text":"`+text+`"}`).uint(10, ms).str(14, sec)
	}
	info := groupConv(77, "羽毛球群", "https://p/icon", true, map[string]string{"a:ab_avatar": "https://p/ab"})
	ch, err := chat(pb(nil).bytes(1, info).bytes(2, msg("them", "几点", 1000)).bytes(2, msg("me", "八点", 2000)), "me")
	if err != nil {
		t.Fatal(err)
	}
	want := Chat{ID: "0:2:77", ShortID: 77, Group: true, Peer: User{Name: "羽毛球群", Avatar: "https://p/ab"}, Msgs: []Message{
		{Sender: User{ID: "them"}, Text: "几点", Time: time.UnixMilli(1000)},
		{Mine: true, Text: "八点", Time: time.UnixMilli(2000)},
	}}
	if !reflect.DeepEqual(ch, want) {
		t.Fatalf("got %+v\nwant %+v", ch, want)
	}
}

func TestChatDecodeMetadata(t *testing.T) {
	single := pb(nil).str(1, "single").uint(2, 42).str(4, "single-ticket").uint(9, 1)
	group := groupConv(77, "Group", "", true, nil)
	groupWithMetadata := pb(slices.Clone(group)).str(4, "group-ticket").uint(9, 2)
	for _, tc := range []struct {
		info pb
		want Chat
	}{
		{single, Chat{ID: "single", ShortID: 42, Ticket: "single-ticket", InboxType: 1}},
		{groupWithMetadata, Chat{ID: "0:2:77", ShortID: 77, Ticket: "group-ticket", InboxType: 2, Group: true, Peer: User{Name: "Group"}}},
	} {
		got, err := chat(pb(nil).bytes(1, tc.info), "me")
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("chat = %+v, %v, want %+v", got, err, tc.want)
		}
	}

	pages := []pb{
		pb(nil).bytes(1, pb(nil).bytes(1, pb(nil).str(1, "single"))).
			bytes(1, pb(nil).bytes(1, group)).uint(2, 1).uint(3, 10),
		pb(nil).bytes(1, pb(nil).bytes(1, single)).
			bytes(1, pb(nil).bytes(1, groupWithMetadata.uint(2, 88))),
	}
	calls := 0
	c := &Client{signer: sign.New(ua), http: &http.Client{Transport: funcRT(func(r *http.Request) (*http.Response, error) {
		var body []byte
		switch r.URL.Path {
		case "/aweme/v1/web/user/profile/self/":
			body = []byte(`{"status_code":0,"user":{"sec_uid":"me"}}`)
		case "/v1/message/get_message_by_init":
			if calls >= len(pages) {
				t.Fatal("unexpected inbox page")
			}
			body = pb(nil).uint(3, 0).bytes(6, pb(nil).bytes(2043, pages[calls]))
			calls++
		default:
			t.Fatalf("unexpected inbox request: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}}
	c.login.Store(&login{cookie: "sessionid=s"})
	got, err := c.Chats()
	if err != nil || calls != 2 || len(got) != 2 {
		t.Fatalf("Chats = %+v, %v, pages = %d", got, err, calls)
	}
	if got[0].ShortID != 42 || got[0].Ticket != "single-ticket" || got[0].InboxType != 1 ||
		got[1].ShortID != 77 || got[1].Ticket != "group-ticket" || got[1].InboxType != 2 {
		t.Fatalf("merged metadata = %+v", got)
	}
}

type imTestWeb struct {
	fakeWeb
	send func([]byte) (imSendReply, error)
}

func (w *imTestWeb) Eval(_ context.Context, js string) ([]byte, error) {
	line, _, _ := strings.Cut(js, ";\n")
	var raw []byte
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "const payload = ")), &raw); err != nil {
		return nil, err
	}
	reply, err := w.send(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(reply)
}

func TestDirectMessageWebIdentity(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is needed to execute the WebView script")
	}
	w := &fakeWeb{cookies: []Cookie{{Name: "sessionid", Value: "test"}}}
	c := &Client{web: w, configDir: t.TempDir()}
	c.login.Store(&login{cookie: "sessionid=test"})
	ch := Chat{ID: "0:1:1:2", ShortID: 42, InboxType: 1, ownerSession: imSession(c.cookies())}
	for _, check := range []string{
		`{"status_code":8610,"raw_check_code":2}`,
		`{"status_code":7914,"extra":"{\"identity_token_check_status\":\"fail\"}"}`,
		`{"status_code":8610}`,
		`{"status_code":8610}`,
	} {
		body := pb(nil).bytes(6, pb(nil).bytes(100, pb(nil).uint(3, 3).str(6, check)))
		reply, _ := json.Marshal(imSendReply{HTTP: 200, Body: body})
		w.replies = []string{string(reply)}
		if _, err := c.SendDirectMessage(ch, "hi"); err == nil {
			t.Fatal("rejected message reported as sent")
		}
	}
	script := `
const assert = require('node:assert/strict');
const navigator = {platform:'Win32', userAgent:'WebView2 test', appCodeName:'Mozilla', appVersion:'test',
  cookieEnabled:true, language:'en-US', onLine:true};
const document = {readyState:'complete', referrer:''}, screen = {width:1440,height:900};
const location = {origin:'https://www.douyin.com'}, refresh = [], sent = [];
let ready = false;
const identity = {instance: () => ({getIdentitySecurityToken: async (options, force) => {
  assert.ok(ready); assert.equal(options.scene, 'web_im'); refresh.push(!!force);
  return {identity_security_param:'test', real_device_id:'42'};
}})};
const proto = {Request:{decode:()=>({headers:{},device_id:'0'}), encode:m=>({finish:()=>m})}};
const req = id => id === 'identity' ? {identity} : {proto};
req.m = {identity:'getIdentitySecurityTokenRequest', proto:'SendMessageRequestBody='};
const window = {webpackChunkdouyin_web:{push:args=>args[2](req)}, bdms:{},
  ucSecureConsumerSDK:{getStatus:()=>({state:ready?'ready':'starting'})}};
class XMLHttpRequest {
  open() {} setRequestHeader() {} getResponseHeader() {}
  send(m) { sent.push(m.headers); this.status = 200; this.onloadend(); }
}
setTimeout(()=>{ready=true},10);
(async()=>{
  for (const send of [async()=>{` + strings.Join(w.scripts, `},async()=>{`) + `}]) await send();
  assert.equal(sent.length, 4);
  assert.deepEqual(refresh, [false,false,true,false]);
  for (const h of sent) {
    assert.equal(h.browser_platform, navigator.platform); assert.equal(h.user_agent, navigator.userAgent);
    assert.equal(h.browser_language, navigator.language); assert.equal(h.screen_width, '1440');
    assert.equal(h.deviceId, '0'); assert.equal(h.identity_security_device_id, '42');
  }
})().catch(e=>{ console.error(e.message); process.exitCode=1; });`
	cmd := exec.CommandContext(t.Context(), node)
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("IM WebView: %v: %s", err, out)
	}
}

func TestSendDirectMessage(t *testing.T) {
	config := t.TempDir()
	t.Setenv("APPDATA", config)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("HOME", config)
	chat := Chat{ID: "0:1:1:2", ShortID: 92837465123456789, InboxType: 3, Ticket: "ticket", ownerUID: "1"}
	messageResponse := func(id, status uint64, extra string) pb {
		return pb(nil).uint(3, 0).bytes(6, pb(nil).bytes(100, pb(nil).uint(1, id).uint(3, status).str(6, extra)))
	}
	decode := func(t *testing.T, raw []byte) map[int]field {
		t.Helper()
		fs, err := fields(raw)
		if err != nil || len(fs) == 0 {
			t.Fatalf("protobuf fields = %v, %v", fs, err)
		}
		byNumber := make(map[int]field)
		for _, f := range fs {
			byNumber[f.n] = f
		}
		return byNumber
	}
	var raw []byte
	var attempts int
	var verify, passport bool
	status, reply := 200, messageResponse(123, 0, "")
	w := &imTestWeb{send: func(request []byte) (imSendReply, error) {
		attempts++
		raw = request
		r := imSendReply{HTTP: status, Body: reply}
		if passport {
			r.Passport = `{"account_flow":"verify","event_params":{"verify_scene":"/v1/message/send"}}`
		}
		if verify {
			r.Captcha = "required"
		}
		return r, nil
	}}
	w.cookies = []Cookie{{Name: "sessionid", Value: "test"}}
	c := &Client{web: w}
	c.login.Store(&login{cookie: "sessionid=test"})
	chat.ownerSession = imSession(c.cookies())
	var previousID string
	for _, group := range []bool{false, true} {
		ch, conversationType := chat, uint64(1)
		if group {
			ch.ID, ch.Ticket, ch.Group, conversationType = "0:2:77", "", true, 2
		}
		text := "你好 🌙 \"quote\""
		m, err := c.SendDirectMessage(ch, "  "+text+"\n")
		if err != nil || !m.Mine || m.Text != text || m.Time.IsZero() {
			t.Fatalf("send = %+v, %v", m, err)
		}
		if attempts != int(conversationType) {
			t.Fatalf("group=%v: got %d attempts", group, attempts)
		}
		env := decode(t, raw)
		if env[1].v != 100 || env[2].v != 10000+conversationType || env[6].v != ch.InboxType {
			t.Fatalf("unexpected send envelope: %v", env)
		}
		msgContent := decode(t, env[8].raw)[100].raw
		msg := decode(t, msgContent)
		id := string(msg[8].raw)
		if string(msg[1].raw) != ch.ID || msg[2].v != conversationType || msg[3].v != ch.ShortID ||
			msg[6].v != 7 || (msg[7].n == 7) != (ch.Ticket != "") || string(msg[7].raw) != ch.Ticket ||
			!regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) || id == previousID {
			t.Fatalf("unexpected send content: %v", msg)
		}
		previousID = id
		if want := `{"text":"你好 🌙 \"quote\"","aweType":700,"mention_users":[],"richTextInfos":[]}`; string(msg[4].raw) != want {
			t.Fatalf("content JSON = %s, want %s", msg[4].raw, want)
		}
		all, _ := fields(msgContent)
		ext := make(map[string]string)
		for _, f := range all {
			if f.n == 5 {
				kv := decode(t, f.raw)
				ext[string(kv[1].raw)] = string(kv[2].raw)
			}
		}
		if want := (map[string]string{"s:mentioned_users": "", "s:client_message_id": id, "s:stime": strconv.FormatInt(m.Time.UnixMilli(), 10)}); !reflect.DeepEqual(ext, want) {
			t.Fatalf("extensions = %v, want %v", ext, want)
		}
	}

	const restricted = `{"status_code":8610,"tips":"","status_msg":{"msg_type":2,"msg_content":{"tips":"","template":[]}},"raw_check_code":2,"decision_conf":"","identity_verification_decision":""}`
	const restriction = "私信发送受限（8610），请在抖音 App 查看提示或稍后再试"
	const unconfirmed = "私信发送结果未确认，请稍后刷新私信确认"
	for _, tc := range []struct {
		name, want string
		response   pb
		httpCode   int
		verify     bool
		passport   bool
		wantErr    error
	}{
		{name: "638 JSON", response: pb(restricted), want: restriction},
		{name: "638 protobuf status", response: pb(nil).uint(3, 8610), want: restriction},
		{name: "raw self visible", response: messageResponse(123, 0, `{"status_code":0,"raw_check_code":1}`), want: "这条私信仅自己可见，对方未收到"},
		{name: "raw server error", response: messageResponse(123, 0, `{"raw_check_code":2}`), want: unconfirmed},
		{name: "638 check", response: messageResponse(0, 3, restricted), want: restriction},
		{name: "638 outer", response: pb(nil).uint(3, 9).str(4, restricted), want: restriction},
		{name: "638 HTTP", httpCode: 403, response: pb(restricted), want: restriction},
		{name: "nested tip", response: messageResponse(0, 3, `{"status_code":8610,"status_msg":{"msg_content":{"tips":"请前往{{1}}验证","template":[{"key":1,"name":"抖音"}]}}}`), want: "请前往抖音验证"},
		{name: "JSON login", response: pb(`{"status_code":8}`), wantErr: ErrNeedLogin},
		{name: "decision", response: messageResponse(0, 3, `{"status_code":8610,"decision_conf":"{\"type\":\"verify\"}"}`), wantErr: ErrVerify},
		{name: "passport decision", response: pb(`{"status_code":8610,"identity_verification_decision":{"account_flow":"verify","verify_from":"verify_center"}}`), wantErr: ErrVerifyPassport},
		{name: "no ack", response: pb(`{"status_code":0}`), want: unconfirmed},
		{name: "broken JSON", response: pb(`{"status_code":`), want: unconfirmed},
		{name: "broken protobuf", response: pb{3}, want: unconfirmed},
		{name: "self visible", response: messageResponse(123, 4, ""), want: "这条私信仅自己可见，对方未收到"},
		{name: "extra refusal", response: messageResponse(123, 0, `{"status_code":9,"status_msg":"blocked"}`), want: "blocked"},
		{name: "8101", response: messageResponse(123, 0, `{"status_code":8101}`)},
		{name: "7174", response: messageResponse(123, 0, `{"status_code":7174}`)},
		{name: "HTTP login", httpCode: 401, wantErr: ErrNeedLogin},
		{name: "outer login", response: pb(nil).uint(3, 8), wantErr: ErrNeedLogin},
		{name: "extra login", response: messageResponse(0, 0, `{"status_code":8}`), wantErr: ErrNeedLogin},
		{name: "verify", verify: true, wantErr: ErrVerify},
		{name: "identity", httpCode: 403, passport: true, wantErr: ErrVerifyPassport},
		{name: "empty response", want: "抖音返回空响应，请稍后刷新私信确认"},
		{name: "HTTP error", httpCode: 503, want: "私信发送失败（HTTP 503）"},
		{name: "outer refusal", response: pb(nil).uint(3, 9).str(4, "refused"), want: "refused"},
		{name: "missing body", response: pb(nil).uint(3, 0), want: "私信发送结果未确认，请稍后刷新私信确认"},
		{name: "plain extra", response: messageResponse(123, 0, "发送频率过快"), want: "发送频率过快"},
		{name: "message refusal", response: messageResponse(0, 5, ""), want: "私信发送被拒绝（状态 5）"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempts, reply, verify, status = 0, tc.response, tc.verify, tc.httpCode
			passport = tc.passport
			if status == 0 {
				status = 200
			}
			_, err := c.SendDirectMessage(chat, "hi")
			if tc.want == "" && !errors.Is(err, tc.wantErr) || tc.want != "" && (err == nil || err.Error() != tc.want) {
				t.Fatalf("send error = %v, want %q %v", err, tc.want, tc.wantErr)
			}
			if tc.wantErr == ErrVerify {
				var challenge *IMVerifyError
				want := base64.StdEncoding.EncodeToString([]byte(`{"type":"verify"}`))
				if tc.verify {
					want = "required"
				}
				if !errors.As(err, &challenge) || challenge.parameters != want || challenge.uid != chat.ownerUID {
					t.Fatal("missing or altered IM verification challenge")
				}
			}
			if attempts != 1 {
				t.Fatalf("attempts = %d, want 1", attempts)
			}
		})
	}
	attempts = 0
	for _, tc := range []struct {
		chat       Chat
		text, want string
	}{
		{chat, " \n ", "请输入私信内容"},
		{Chat{ShortID: 1}, "hi", "当前会话暂不支持回复"},
		{Chat{ID: "valid"}, "hi", "当前会话暂不支持回复"},
	} {
		if _, err := c.SendDirectMessage(tc.chat, tc.text); err == nil || err.Error() != tc.want {
			t.Fatalf("validation error = %v, want %q", err, tc.want)
		}
	}
	if attempts != 0 {
		t.Fatalf("validation made %d attempts", attempts)
	}
	w.cookies[0].Value = "other"
	if _, err := c.SendDirectMessage(chat, "hi"); !errors.Is(err, ErrNeedLogin) || attempts != 0 {
		t.Fatalf("changed web account: %v, attempts %d", err, attempts)
	}
	if _, err := (&Client{}).SendDirectMessage(chat, "hi"); !errors.Is(err, ErrNeedLogin) {
		t.Fatalf("without a login: %v", err)
	}
}

// Whom 分享 offers comes as Douyin's own panel lists them: those shared to
// lately, group chats among them, and those it sorts first, then mutual
// follows, then the rest followed, then others; not whom the panel hides,
// blocked ones, groups the user left, nor banned ones (#134).
func TestShareFriendsListsAsDouyinPanel(t *testing.T) {
	spotlight := `{"status_code":0,
		"remove_share_panel_info":[{"sec_uid":"hidden"},{"conv_id":"66"}],
		"mix_recent_share_users":[{"sec_uid":"recent","conv_id":"c1"},{"conv_id":"77"},{"sec_uid":"hidden"},{"conv_id":"66"}],
		"sorted_info":[{"sec_uid":"close"},{"sec_uid":"recent"},{"conv_short_id_str":"88"},{"conv_short_id_str":"99"},{"conv_short_id_str":"55"}],
		"followings":[
			{"sec_uid":"shop","nickname":"店铺","follow_status":1},
			{"sec_uid":"mutual","nickname":"互关","follow_status":2},
			{"sec_uid":"recent","nickname":"最近分享","follow_status":2},
			{"sec_uid":"blocked","nickname":"拉黑","follow_status":2,"is_block":true},
			{"sec_uid":"fan","nickname":"粉丝","follow_status":0}]}`
	groups := map[uint64][]byte{
		77: groupConv(77, "羽毛球群", "https://p/77", true, nil),
		66: groupConv(66, "隐藏的群", "", true, nil),
		88: groupConv(88, "退了的群", "", false, nil),
		99: groupConv(99, "封了的群", "", true, map[string]string{"a:s_banned": "1"}),
		55: groupConv(55, "家人群", "https://p/55", true, map[string]string{"a:ab_avatar": "https://p/ab55"}),
	}
	c := fakeIMClient(t, spotlight, map[string]string{"recent": "最近分享", "close": "常聊", "hidden": "隐藏"}, groups)
	us, err := c.ShareFriends()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, u := range us {
		got = append(got, u.Name)
	}
	if want := []string{"最近分享", "羽毛球群", "常聊", "家人群", "互关", "店铺", "粉丝"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("share list %q, want %q", got, want)
	}
	if g := us[3]; g != (Sharee{ID: "55", Name: "家人群", Avatar: "https://p/ab55", Group: true}) || us[0].Group {
		t.Fatalf("group %+v, account %+v", g, us[0])
	}
}

// The share panel names a friend by the user's remark for them, from the
// followings and from im/user/info alike, keeping the nickname to search
// and @ by (#830).
func TestShareFriendsPreferRemark(t *testing.T) {
	spotlight := `{"status_code":0,
		"mix_recent_share_users":[{"sec_uid":"recent","conv_id":"c1"}],
		"followings":[
			{"sec_uid":"mutual","nickname":"Tom_99","remark_name":"表哥","follow_status":2},
			{"sec_uid":"plain","nickname":"小明","follow_status":2}]}`
	c := fakeIMClient(t, spotlight, map[string]string{"recent": "🐱cat|同事阿猫"}, nil)
	us, err := c.ShareFriends()
	if err != nil {
		t.Fatal(err)
	}
	var got [][2]string
	for _, u := range us {
		got = append(got, [2]string{u.Name, u.Nickname})
	}
	if want := [][2]string{{"同事阿猫", "🐱cat"}, {"表哥", "Tom_99"}, {"小明", "小明"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("share list (name, nickname) %q, want %q", got, want)
	}
}

func TestShareFriendsPreservesUID(t *testing.T) {
	spotlight := `{"status_code":0,
		"mix_recent_share_users":[{"sec_uid":"recent","conv_id":"c1"}],
		"followings":[
			{"uid":"1001","sec_uid":"recent","nickname":"最近","follow_status":2},
			{"uid":1002,"sec_uid":"mutual","nickname":"互关","follow_status":2}
		]}`
	c := fakeIMClient(t, spotlight, map[string]string{"recent": "最近"}, nil)
	us, err := c.ShareFriends()
	if err != nil {
		t.Fatal(err)
	}
	if len(us) != 2 || us[0].UID != "1001" || us[1].UID != "1002" {
		t.Fatalf("share friends UIDs = %+v, want 1001 and 1002", us)
	}
}
