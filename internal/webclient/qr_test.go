package webclient

import (
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"douyin/internal/core"
)

func TestLoginQRCode(t *testing.T) {
	info := core.Info{APIBaseURL: "http://127.0.0.1:8101", MediaBaseURL: "http://127.0.0.1:8102"}
	for _, tc := range []struct {
		name, password, payload string
		status                  int
	}{
		{"locked", "locked", "example", http.StatusUnauthorized},
		{"empty", "", "", http.StatusBadRequest},
		{"oversized", "", strings.Repeat("x", 2049), http.StatusBadRequest},
		{"local PNG", "", "https://example.org/login", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/qr", strings.NewReader(tc.payload))
			w := httptest.NewRecorder()
			New(info, tc.password).ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("got %d, want %d", w.Code, tc.status)
			}
			if w.Code == http.StatusOK {
				if w.Header().Get("Content-Type") != "image/png" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
					t.Fatal("login QR must be an uncached PNG")
				}
				if _, err := png.Decode(w.Body); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
