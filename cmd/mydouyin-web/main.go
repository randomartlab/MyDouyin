// Command mydouyin-web serves the browser client and its private core on one port.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"douyin/internal/core"
	"douyin/internal/netproxy"
	"douyin/internal/webclient"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	addr := os.Getenv("MYDOUYIN_WEB_ADDR")
	if addr == "" {
		addr = "0.0.0.0:8080"
	}
	data := os.Getenv("MYDOUYIN_DATA_DIR")
	if data == "" {
		data = "/data"
	}
	proxy := os.Getenv("MYDOUYIN_PROXY")
	if _, err := netproxy.Parse(proxy); err != nil {
		return errors.New("invalid MYDOUYIN_PROXY: expected an HTTP(S) or SOCKS5 URL")
	}
	password := os.Getenv("MYDOUYIN_WEB_PASSWORD")
	if password == "" && !loopbackOnly(addr) && os.Getenv("MYDOUYIN_WEB_ALLOW_NO_PASSWORD") != "1" {
		return fmt.Errorf("MYDOUYIN_WEB_ADDR=%s accepts other devices, so MYDOUYIN_WEB_PASSWORD must be set "+
			"(请设置访问口令；仅本机使用时改为 127.0.0.1:8080，已有反代鉴权时可设 MYDOUYIN_WEB_ALLOW_NO_PASSWORD=1)", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	engine, err := core.Start(data, filepath.Join(data, "cache"), core.Config{
		DeviceName: "MyDouyin Web", AppVersion: webclient.Version, SystemProxy: proxy, EnableRemoteWeb: false,
	})
	if err != nil {
		return fmt.Errorf("start core: %w", err)
	}
	defer engine.Close()
	if password == "" {
		log.Print("未设置 MYDOUYIN_WEB_PASSWORD，所有可访问此端口的设备都能使用账号和修改设置。请仅在可信内网使用。")
	}
	server := &http.Server{
		Handler:           webclient.New(engine.Info(), password),
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(ln) }()
	log.Printf("MyDouyin Web listening on %s", ln.Addr())
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		deadline, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(deadline); err != nil {
			server.Close()
			return err
		}
		return nil
	}
}

// loopbackOnly reports whether addr accepts connections from this machine
// only. An empty host listens on every interface.
func loopbackOnly(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}
