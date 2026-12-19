package tvbox

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestAndroidSpiderDesktopPriority(t *testing.T) {
	ctx := context.Background()
	c := newCompanionClient(t, Config{})
	if _, err := c.Home(ctx, spiderSite); !errors.Is(err, ErrUnsupportedType3) {
		t.Fatalf("default: %v", err)
	}
	desktop := newFakeCompanion(t)
	c.ConfigureCompanion("", "", desktop.srv.URL)
	online, calls := true, 0
	c.SetAndroidSpider(func(ctx context.Context, path string, params any) (json.RawMessage, error) {
		if path != "/spider/call" {
			t.Fatalf("unexpected %s", path)
		}
		p := params.(map[string]string)
		ms, _ := strconv.Atoi(p["timeoutMs"])
		if ms <= 0 || ms > 15000 || p["rpcId"] == "" || p["jar"] != spiderSite.Jar || p["wd"] != "电影" {
			t.Fatalf("call: %v", p)
		}
		calls++
		return json.RawMessage(`{"code":0,"data":"{\"list\":[{\"vod_id\":\"local\",\"vod_name\":\"电影\"}]}"}`), nil
	}, func() bool { return online })
	search := func(want string) {
		t.Helper()
		got, err := c.Search(ctx, spiderSite, "电影", 1)
		if err != nil || len(got.Items) != 1 || got.Items[0].ID != want {
			t.Fatalf("want %s: %v, %v", want, got, err)
		}
	}
	search("s1")
	bad := spiderSite
	bad.Key = "broken"
	if _, err := c.Search(ctx, bad, "电影", 1); err == nil || calls != 0 {
		t.Fatalf("desktop error replayed: %v, calls %d", err, calls)
	}
	online = false
	search("local")
	online = true
	search("s1")
	desktop.srv.Close()
	search("local") // previously healthy desktop disappeared
	missing := httptest.NewServer(http.NotFoundHandler())
	defer missing.Close()
	c.ConfigureCompanion("", "", missing.URL)
	search("local")
	if calls != 3 {
		t.Fatal(calls)
	}
}

func TestAndroidSpiderCancelDoesNotBlacklistSite(t *testing.T) {
	c := newCompanionClient(t, Config{})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	cancelled := make(chan string, 1)
	var id string
	c.SetAndroidSpider(func(ctx context.Context, path string, params any) (json.RawMessage, error) {
		p := params.(map[string]string)
		if path == "/spider/cancel" {
			cancelled <- p["rpcId"]
			return nil, nil
		}
		id = p["rpcId"]
		stop()
		<-ctx.Done()
		return nil, ctx.Err()
	}, func() bool { return false })
	if _, err := c.Home(ctx, spiderSite); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case got := <-cancelled:
		if got != id || id == "" {
			t.Fatal("cancel id mismatch")
		}
	case <-time.After(time.Second):
		t.Fatal("no cancellation")
	}
	if _, failed := c.AndroidSite(spiderSite); failed {
		t.Fatal("cancelled site was marked unsupported")
	}
}
