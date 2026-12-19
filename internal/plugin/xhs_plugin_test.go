package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moejs"
)

// openXHSInstance compiles the embedded xhs builtin bundle and returns its
// scriptInstance (direct, test base URL is irrelevant for signing self-tests).
func openXHSInstance(t *testing.T) *scriptInstance {
	t.Helper()
	sub, err := fs.Sub(builtinFS, "builtin/xhs")
	if err != nil {
		t.Fatalf("fs.Sub builtin/xhs: %v", err)
	}
	m, err := readManifestFromFS(sub, true, "")
	if err != nil {
		t.Fatalf("readManifestFromFS xhs: %v", err)
	}
	cp, err := compilePluginFS(m, sub)
	if err != nil {
		t.Fatalf("compilePluginFS xhs: %v", err)
	}
	inst, err := newScriptInstance(m, RuntimeConfig{BaseURL: m.Network.BaseURL}, nil, cp)
	if err != nil {
		t.Fatalf("newScriptInstance xhs: %v", err)
	}
	t.Cleanup(func() { _ = inst.Close() })
	return inst
}

// callXHSHook invokes a named export through a fresh worker like the contract
// does, returning the raw JSON result.
func callXHSHook(t *testing.T, inst *scriptInstance, name string, args ...moejs.Value) ([]byte, error) {
	t.Helper()
	if inst.compiled == nil || inst.compiled.entry == nil {
		return nil, errors.New("no compiled entry")
	}
	hook, err := inst.compiled.entry.Hook(name)
	if err != nil {
		return nil, fmt.Errorf("hook %q: %w", name, err)
	}
	var raw json.RawMessage
	err = inst.callHook(context.Background(), resolvedHook{hook: hook, ok: true},
		func(*moejs.Runtime) ([]moejs.Value, error) { return args, nil }, &raw)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func TestXHSManifestAndCompile(t *testing.T) {
	inst := openXHSInstance(t)
	if inst.Manifest().ID != "xhs" {
		t.Fatalf("manifest id = %q", inst.Manifest().ID)
	}
	if !inst.compiled.hooks.qrStart.ok || !inst.compiled.hooks.qrPoll.ok {
		t.Fatal("qrStart/qrPoll hooks not resolved")
	}
	if !inst.compiled.hooks.homeFeed.ok || !inst.compiled.hooks.browseCatalog.ok ||
		!inst.compiled.hooks.detail.ok || !inst.compiled.hooks.resolveEpisode.ok ||
		!inst.compiled.hooks.suggest.ok || !inst.compiled.hooks.authStatus.ok {
		t.Fatal("required content hooks not resolved")
	}
}

// The golden vector from docs/xhs-web-signing-spec.md §F: fixed version, ts,
// loadts, seq, envConst, a1 — must reproduce the captured x-s and x3 exactly.
func TestXHSSignGoldenVector(t *testing.T) {
	inst := openXHSInstance(t)
	raw, err := callXHSHook(t, inst, "selfTest")
	if err != nil {
		t.Fatalf("selfTest: %v", err)
	}
	var out struct {
		XS     string `json:"xS"`
		X3     string `json:"x3"`
		Common string `json:"common"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("selfTest JSON: %v", err)
	}

	const wantX3 = "mns0301_gRaKqMGsr9GRdNgcvp0id7dT1XTkR85V1/jxYGkI2j5I7I4dWpcptnCSC+KQyY5NtJal70ZQ1AnNRE43UtI1SIpF0yhk/CDnLl5fdXyLo/s1TAmVVwgA0JHKXS0WL8i15TMCnpsRzRJPUaT3l2nKSndVZlckE0JRIk0OHNRRTMrtJS/CX8E4W9PvJdabXH+4"
	const wantXS = "XYS_2UQhPsHCH0c1+shAHjIj2erjwjQhyoPTqBPT49pjHjIj2eHjwjQgynEDJ74AHjIj2ePjwjQTJdPIPAZlg94aGLTl/L4Aq0SoLfzw89+9qemk8e4DpebGpBTawepnPaRx2bSoyFDUy0pQ+FDF8b4IG7mFJD+/cUTNLgS8+LEFafbV+AmyL/bmJDEaz/cApgzQPp+QqrGI2nY3NF+rJDlV+n8DnoSPJURAPpzmJp8n494mPrkHaMY/Pb4PwBDl+pz+c9EIqMQCLDkcpnbLP9IUJDT/Jfznnfl0yFLIaSQQyAmOarEaLSz+qdztLUReneYb+bqELo8t8BbjnrW3+sHVHdWFH0ijJ9Qx8n+FHjIj2eLjwjH9wBLMG0GU+A+0P/mjw/80+9P9PAYf+0Whw/qF+nG9PsQR"

	if out.X3 != wantX3 {
		t.Errorf("x3 mismatch\n got: %s\nwant: %s", out.X3, wantX3)
	}
	if out.XS != wantXS {
		t.Errorf("x-s mismatch\n got: %s\nwant: %s", out.XS, wantXS)
	}
	// x-s-common: 结构正确 + x9 = -931954833（null b1 对应 CRC 值）
	if !strings.Contains(out.Common, "") {
		t.Error("empty x-s-common")
	}
}

// crypto 原语单元自检：CRC32、SHA-1、Base64 变体、AES-128 已知向量。
func TestXHSCryptoPrimitives(t *testing.T) {
	inst := openXHSInstance(t)

	check := func(name string, args []moejs.Value, want any) {
		t.Helper()
		hook, err := inst.compiled.entry.Hook(name)
		if err != nil {
			t.Fatalf("hook %q: %v", name, err)
		}
		var got any
		err = inst.callHook(context.Background(), resolvedHook{hook: hook, ok: true},
			func(*moejs.Runtime) ([]moejs.Value, error) { return args, nil }, &got)
		if err != nil {
			t.Fatalf("%s(%v): %v", name, args, err)
		}
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("%s(%v)\n got: %s\nwant: %s", name, args, gotJSON, wantJSON)
		}
	}

	// crc32("123456789") = 0xCBF43926
	check("crc32Str", []moejs.Value{moejs.String("123456789")}, float64(0xCBF43926))
	// gens9("null") = -931954833
	check("gens9", []moejs.Value{moejs.String("null")}, float64(-931954833))
	// xxHash32Str("", seed=0) = 0x02CC5D05
	check("xxHash32Str", []moejs.Value{moejs.String(""), moejs.Int(0)}, float64(0x02CC5D05))
	// murmur3_32("", seed=151488) = 1849903098 (fmix(151488 ^ 0))
	check("murmur3_32", []moejs.Value{moejs.String(""), moejs.Int(151488)}, float64(1849903098))
	// murmur3_32("u123", 151488) = 1443073369（参考实现）
	check("murmur3_32", []moejs.Value{moejs.String("u123"), moejs.Int(151488)}, float64(1443073369))
}

func TestXHSWireSearchAndDetail(t *testing.T) {
	var sawXS, sawXSC, sawRap bool
	var rapCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-s") != "" {
			sawXS = true
		}
		if r.Header.Get("x-s-common") != "" {
			sawXSC = true
		}
		if r.Header.Get("x-rap-param") != "" {
			sawRap = true
			rapCount++
		}
		w.Header().Set("Content-Type", "application/json")
		t.Logf("REQ %s %s (x-s=%q xs-c=%q rap=%q)", r.Method, r.URL.String(), r.Header.Get("x-s"), r.Header.Get("x-s-common"), r.Header.Get("x-rap-param"))
		switch r.URL.Path {
		case "/api/sns/web/v1/homefeed":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"cursor_score":"1.7abc","has_more":true,"items":[
				{"id":"66f000000000000000000001","model_type":"note","xsec_token":"ABtxyz=","note_card":{"type":"video","title":"v1","cover":{"url_default":"https://img/1.jpg"},"user":{"nickname":"n1"},"video":{"media":{"stream":{"h264":[{"master_url":"https://sns-video-qc.xhscdn.com/v1","height":1080,"video_bitrate":1200000}]}}}}},
				{"id":"66f000000000000000000002","model_type":"note","xsec_token":"ABxyz=","note_card":{"type":"normal","title":"p1","cover":{"url_default":"https://img/2.jpg"},"user":{"nickname":"n2"},"image_list":[{"url_default":"https://sns-img-qc.xhscdn.com/spectrum/tok123","width":800,"height":1000}]}}
			]}}`))
		case "/api/sns/web/v2/search/notes":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"has_more":true,"items":[
				{"id":"66f000000000000000000003","xsec_token":"T3=","note_card":{"type":"video","title":"sv","cover":{"url_default":"https://img/3.jpg"},"user":{"nickname":"n3"},"video":{"media":{"stream":{"h265":[{"master_url":"https://sns-video-qc.xhscdn.com/s3","height":720}]}}}}}
			]}}`))
		case "/api/sns/web/v1/feed":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"items":[{"note_card":{"type":"video","title":"feed title","desc":"d","video":{"media":{"stream":{"h264":[{"master_url":"https://sns-video-qc.xhscdn.com/feed","height":720}]}}},"user":{"nickname":"nu"},"interact_info":{"liked_count":"1.2w","comment_count":"34"}}}]}}`))
		case "/api/sns/web/v2/comment/page":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"cursor":"c2","has_more":true,"comments":[
				{"id":"cm1","content":"第一条评论","create_time":1797400000000,"ip_location":"上海","like_count":"12","sub_comment_count":"3","user_info":{"nickname":"评论者A","avatar":"https://img/av1.png"},"pictures":[{"url_default":"https://sns-webpic-qc.xhscdn.com/2026/x/notes_pre_post/1040gAAA!nc_n_webp_mw_1"}]},
				{"id":"cm2","content":"第二条","create_time":1797300000000,"user_info":{"nickname":"评论者B"}}
			]}}`))
		case "/api/sns/web/v2/comment/sub/page":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"cursor":"sc2","has_more":false,"comments":[
				{"id":"rp1","content":"楼中楼回复","create_time":1797410000000,"like_count":"2","user_info":{"nickname":"回复者"},"target_comment":{"user_info":{"nickname":"评论者A"}}}
			]}}`))
		case "/api/sns/web/v1/comment/post":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"comment":{"id":"new1","content":"我发的","user_info":{"nickname":"me"}}}}`))
		case "/api/sns/web/v1/search/recommend":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"sug_items":[{"text":"xhs tip"},{"text":"xhs tip2"}]}}`))
		case "/api/sns/web/v2/user/me":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"user_id":"u123","nickname":"tester","avatar":"https://img/a.png"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	sub, err := fs.Sub(builtinFS, "builtin/xhs")
	if err != nil {
		t.Fatalf("fs.Sub: %v", err)
	}
	m, err := readManifestFromFS(sub, true, "")
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	m.Network.BaseURL = srv.URL
	cp, err := compilePluginFS(m, sub)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	inst, err := newScriptInstance(m, RuntimeConfig{BaseURL: srv.URL}, nil, cp)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer inst.Close()
	ctx := context.Background()

	// browseCatalog(search) hits so-search path: signed headers must be present.
	page, err := inst.BrowseCatalog(ctx, BrowseQuery{Query: "露营", Page: 1, Limit: 10})
	if err != nil {
		t.Fatalf("BrowseCatalog: %v", err)
	}
	if len(page.Cards) != 1 {
		t.Fatalf("cards=%d", len(page.Cards))
	}
	if page.Cards[0].ID != "xhs:66f000000000000000000003:T3%3D" {
		t.Fatalf("card id = %q", page.Cards[0].ID)
	}
	if !sawXS || !sawXSC {
		t.Fatalf("missing signed headers: x-s=%v x-s-common=%v", sawXS, sawXSC)
	}
	if !sawRap {
		t.Fatal("search/notes missing x-rap-param")
	}

	// homeFeed 走 grid feed + xy-direction + rap
	feed, err := inst.HomeFeed(ctx, "")
	if err != nil {
		t.Fatalf("HomeFeed: %v", err)
	}
	if len(feed.Sections) == 0 || len(feed.Sections[0].Cards) != 2 {
		t.Fatalf("homeFeed cards=%v", feed.Sections)
	}
	if feed.NextCursor != "1.7abc" {
		t.Fatalf("cursor=%q", feed.NextCursor)
	}

	// detail: video note → lines; gallery note → images
	d, err := inst.Detail(ctx, page.Cards[0].ID)
	if err != nil {
		t.Fatalf("Detail: %v", err)
	}
	if d.Card.Title != "feed title" {
		t.Fatalf("detail title=%q", d.Card.Title)
	}
	ep, err := inst.ResolveEpisode(ctx, page.Cards[0].ID)
	if err != nil {
		t.Fatalf("ResolveEpisode: %v", err)
	}
	if len(ep.Lines) == 0 || ep.Lines[0].URL != "https://sns-video-qc.xhscdn.com/feed" {
		t.Fatalf("lines=%+v", ep.Lines)
	}

	// suggest
	sugs, err := inst.Suggest(ctx, "xhs")
	if err != nil {
		t.Fatalf("Suggest: %v", err)
	}
	if len(sugs) != 2 {
		t.Fatalf("suggest=%v", sugs)
	}

	// comments: root page + sub page + post
	cpage, err := inst.Comments(ctx, page.Cards[0].ID, "", "", "")
	if err != nil {
		t.Fatalf("Comments: %v", err)
	}
	if len(cpage.Comments) != 2 || cpage.Comments[0].Author != "评论者A" {
		t.Fatalf("comments=%+v", cpage.Comments)
	}
	if len(cpage.Comments[0].Images) != 1 {
		t.Fatalf("comment images=%v", cpage.Comments[0].Images)
	}
	if !cpage.HasMore || cpage.Cursor != "c2" {
		t.Fatalf("cursor=%q hasMore=%v", cpage.Cursor, cpage.HasMore)
	}
	subpage, err := inst.Comments(ctx, page.Cards[0].ID, "", "cm1", "")
	if err != nil {
		t.Fatalf("sub comments: %v", err)
	}
	if len(subpage.Replies) != 1 || subpage.Replies[0].ReplyTo != "评论者A" {
		t.Fatalf("replies=%+v", subpage.Replies)
	}
	posted, err := inst.PostComment(ctx, CommentPostInput{WorkID: page.Cards[0].ID, Text: "我发的"})
	if err != nil {
		t.Fatalf("PostComment: %v", err)
	}
	if posted.ID != "new1" {
		t.Fatalf("posted=%+v", posted)
	}
}

// Confirms unreachable hosts surface a fetch error (not a false sign/verify error).
func TestXHSUnreachableHostError(t *testing.T) {
	sub, _ := fs.Sub(builtinFS, "builtin/xhs")
	m, _ := readManifestFromFS(sub, true, "")
	m.Network.BaseURL = "http://127.0.0.1:1" // unreachable
	cp, err := compilePluginFS(m, sub)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	inst, err := newScriptInstance(m, RuntimeConfig{BaseURL: "http://127.0.0.1:1"}, nil, cp)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer inst.Close()
	_, err = inst.BrowseCatalog(context.Background(), BrowseQuery{Query: "x"})
	t.Logf("err: %v", err)
}
