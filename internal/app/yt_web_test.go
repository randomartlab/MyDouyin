package app

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo"
)

type ytReadyPage struct {
	readyAt time.Time
}

func (p *ytReadyPage) EvalContext(ctx context.Context, _ string) (any, error) {
	if p.readyAt.IsZero() {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if time.Now().Before(p.readyAt) {
		return "wait", nil
	}
	return "ready", nil
}

func newYTReadyTestApp(t *testing.T) *app {
	a := &app{posted: make(chan func()), mode: modeYouTube}
	a.ytWeb.a = a
	go func() {
		for fn := range a.posted {
			fn()
		}
	}()
	t.Cleanup(func() {
		a.call(a.ytWeb.destroy)
		close(a.posted)
	})
	return a
}

func TestYTWebTimeoutReopensWithProxy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newYTReadyTestApp(t)
		proxy := mygo.NewEphemeralSession()
		a.overseas = overseasWeb{upstream: &url.URL{Scheme: "http", Host: "127.0.0.1:7890"}, session: proxy, active: true}
		original := newYTSigningView
		defer func() { newYTSigningView = original }()
		stuck := &ytReadyPage{}
		ready := &ytReadyPage{readyAt: time.Now()}
		destroyed := false
		newYTSigningView = func(_ *mygo.Window, opts mygo.PageOptions) (*ytSigningView, error) {
			if opts.Session != proxy {
				t.Error("signing page bypassed the proxy session")
			}
			if !destroyed {
				return &ytSigningView{Page: func() ytSigningPage { return stuck }, Destroy: func() { destroyed = true }}, nil
			}
			return &ytSigningView{Page: func() ytSigningPage { return ready }, Destroy: func() {}}, nil
		}
		start := time.Now()
		if _, err := a.ytWeb.ensurePage(t.Context()); err == nil || err.Error() != "YouTube 后台签名环境初始化超时" {
			t.Fatalf("expected signing timeout, got %v", err)
		}
		if !destroyed || a.ytWeb.v != nil || time.Since(start) != 15*time.Second {
			t.Fatalf("stuck view destroyed=%v after %v", destroyed, time.Since(start))
		}
		if got, err := a.ytWeb.ensurePage(t.Context()); err != nil || got != ready {
			t.Fatalf("retry did not open a fresh signing page: %v", err)
		}
	})
}

func TestYTWebColdStartAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newYTReadyTestApp(t)

		p := &ytReadyPage{readyAt: time.Now().Add(6 * time.Second)}
		a.ytWeb.v = &ytSigningView{Page: func() ytSigningPage { return p }, Destroy: func() {}}
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(100*time.Millisecond, cancel)
		start := time.Now()
		if _, err := a.ytWeb.ensurePage(ctx); !errors.Is(err, context.Canceled) || time.Since(start) != 100*time.Millisecond {
			t.Fatalf("cancel returned after %v with %v", time.Since(start), err)
		}
		if got, err := a.ytWeb.ensurePage(t.Context()); err != nil || got != p {
			t.Fatalf("six-second cold start failed: %v", err)
		}
	})
}
