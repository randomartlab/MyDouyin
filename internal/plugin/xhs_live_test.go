package plugin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestXHSLiveSmoke hits the real xiaohongshu.com endpoints through the plugin
// signing pipeline. It only runs when XHS_LIVE_TEST=1 is set, because it needs
// network access and can be rate-limited by XHS risk control.
//
//	XHS_LIVE_TEST=1 go test -count=1 -v -run TestXHSLiveSmoke ./internal/plugin/
func TestXHSLiveSmoke(t *testing.T) {
	if os.Getenv("XHS_LIVE_TEST") != "1" {
		t.Skip("set XHS_LIVE_TEST=1 to run the live smoke test")
	}
	pluginsDir := filepath.Join(t.TempDir(), "plugins")
	profileDir := filepath.Join(t.TempDir(), "profile")
	reg, err := NewRegistry(RegistryOptions{PluginsDir: pluginsDir, ProfileDir: profileDir})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	defer reg.Close()
	b, ok := BuiltinBundle("xhs")
	if !ok {
		t.Fatal("BuiltinBundle(xhs)")
	}
	if _, err := reg.Install(b); err != nil {
		t.Fatalf("Install: %v", err)
	}
	inst, err := reg.Open("xhs")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	feed, err := inst.HomeFeed(ctx, "")
	if err != nil {
		t.Fatalf("HomeFeed(live): %v", err)
	}
	if len(feed.Sections) == 0 || len(feed.Sections[0].Cards) == 0 {
		t.Fatalf("no cards in home feed")
	}
	t.Logf("homeFeed cards=%d cursor=%q first=%q", len(feed.Sections[0].Cards), feed.NextCursor, feed.Sections[0].Cards[0].Title)

	page, err := inst.BrowseCatalog(ctx, BrowseQuery{Query: "露营", Page: 1, Limit: 10})
	if err != nil {
		// 匿名 guest web_session 下 so 域 v2/search/notes 返回 -104（服务端
		// 权限策略，非签名失败——sign 已过风控拿到 200 响应体）。登录 cookie
		// 导入后同一链路可返回数据。此分支验证签名链路本身没有 406。
		if !strings.Contains(err.Error(), "搜索需要登录") && !strings.Contains(err.Error(), "-104") {
			t.Fatalf("BrowseCatalog(live): %v", err)
		}
		t.Logf("BrowseCatalog(live): guest session, login required (expected): %v", err)
		// 用 homefeed 第一张卡的 id 继续验证 detail + 播放流（视频卡才解析）
		d, err := inst.Detail(ctx, feed.Sections[0].Cards[0].ID)
		if err != nil {
			t.Fatalf("Detail(live): %v", err)
		}
		t.Logf("detail title=%q images=%d kind=%q", d.Card.Title, len(d.Images), d.Card.ContentKind)
		for _, c := range feed.Sections[0].Cards {
			if c.Remarks != "视频" {
				continue
			}
			if pl, err := inst.ResolvePlayable(ctx, c.ID, ""); err != nil {
				t.Logf("ResolvePlayable(%s): %v", c.ID, err)
			} else {
				t.Logf("playable url=%q", pl.StreamURL)
			}
			break
		}
		sugs, err := inst.Suggest(ctx, "露营")
		if err != nil {
			t.Fatalf("Suggest(live): %v", err)
		}
		if len(sugs) > 0 {
			t.Logf("suggest=%d first=%q", len(sugs), sugs[0].Label)
		} else {
			t.Logf("suggest=0")
		}

		// comments on the first feed card (video or gallery)
		card := feed.Sections[0].Cards[0]
		cmer, ok := inst.(Commenter)
		if !ok {
			t.Fatal("instance is not a Commenter")
		}
		cp, err := cmer.Comments(ctx, card.ID, "", "", "")
		if err != nil {
			t.Logf("Comments(live) err (may need login): %v", err)
		} else {
			t.Logf("comments=%d hasMore=%v", len(cp.Comments), cp.HasMore)
			for i, cm := range cp.Comments {
				if i >= 3 { break }
				t.Logf("  [%d] %s: %.40q replies=%d", i, cm.Author, cm.Text, cm.ReplyCount)
			}
			if len(cp.Comments) > 0 && cp.Comments[0].ReplyCount > 0 {
				sub, err := cmer.Comments(ctx, card.ID, "", cp.Comments[0].ID, "")
				if err != nil {
					t.Logf("sub comments err: %v", err)
				} else {
					t.Logf("replies=%d", len(sub.Replies))
				}
			}
		}
		return
	}
	t.Logf("search cards=%d first=%q id=%q", len(page.Cards), page.Cards[0].Title, page.Cards[0].ID)

	d, err := inst.Detail(ctx, page.Cards[0].ID)
	if err != nil {
		t.Fatalf("Detail(live): %v", err)
	}
	t.Logf("detail title=%q images=%d kind=%q", d.Card.Title, len(d.Images), d.Card.ContentKind)

	sugs, err := inst.Suggest(ctx, "露营")
	if err != nil {
		t.Fatalf("Suggest(live): %v", err)
	}
	t.Logf("suggest=%d first=%q", len(sugs), sugs[0].Label)

}
