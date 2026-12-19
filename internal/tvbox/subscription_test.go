package tvbox

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSubscriptionUsesOuterHostAndRejectsMismatchedCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "example.com" || r.TLS.ServerName != r.Host || r.URL.Path != "/https://gist.githubusercontent.com/a/b/raw/list.json" {
			t.Error("unexpected subscription host, SNI or path")
		}
		fmt.Fprint(w, `{"sites":[]}`)
	}))
	defer srv.Close()
	c := newTestClient()
	routeTo(c, srv)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	c.tr.TLSClientConfig = &tls.Config{RootCAs: roots}
	const path = "/https://gist.githubusercontent.com/a/b/raw/list.json"
	if _, err := c.LoadSubscription(t.Context(), Subscription{URL: "https://example.com" + path}, ""); err != nil {
		t.Fatal(err)
	}
	_, err := c.LoadSubscription(t.Context(), Subscription{URL: "https://cdn.gh-proxy.org" + path}, "")
	var mismatch x509.HostnameError
	if !errors.As(err, &mismatch) || mismatch.Host != "cdn.gh-proxy.org" {
		t.Fatal("expected certificate verification against outer host")
	}
}

func TestSubscriptionErrorMessage(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&tls.CertificateVerificationError{Err: x509.HostnameError{Host: "mirror.example", Certificate: &x509.Certificate{}}}, "不匹配"},
		{&tls.CertificateVerificationError{Err: x509.CertificateInvalidError{Reason: x509.Expired}}, "过期"},
		{&tls.CertificateVerificationError{Err: errors.New("unknown CA")}, "无法验证"},
		{&net.DNSError{IsNotFound: true}, "解析"},
		{context.DeadlineExceeded, "超时"},
		{errors.New("connection refused"), "无法连接"},
	} {
		cause := &url.Error{Op: "Get", URL: "https://mirror.example/private?token=fixture", Err: tc.err}
		msg := SubscriptionErrorMessage(&depotError{fmt.Errorf("load depot private: %w", cause)})
		if !strings.Contains(msg, tc.want) || !strings.Contains(msg, "请") || strings.ContainsAny(msg, "?=") || strings.Contains(msg, "private") || strings.Contains(msg, "mirror.example") || strings.Contains(msg, "fixture") {
			t.Errorf("expected private, actionable %s error, got %q", tc.want, msg)
		}
	}
}

func TestSubscriptionNeverDowngradesHTTPS(t *testing.T) {
	for _, scenario := range []string{"certificate", "cached", "redirect"} {
		t.Run(scenario, func(t *testing.T) {
			c := newTestClient()
			if scenario == "cached" {
				c.httpPreferred = map[string]time.Time{"mirror.example": time.Now().Add(time.Minute)}
			}
			c.api.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Scheme != "https" {
					t.Fatal("subscription sent over plaintext HTTP")
				}
				if scenario == "redirect" {
					return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"http://mirror.example/list"}}, Body: http.NoBody, Request: r}, nil
				}
				return nil, &tls.CertificateVerificationError{Err: x509.HostnameError{Host: r.Host, Certificate: &x509.Certificate{}}}
			})
			if _, err := c.LoadSubscription(t.Context(), Subscription{URL: "https://mirror.example/list"}, ""); err == nil {
				t.Fatal("accepted unsafe subscription")
			}
		})
	}
}
