package webclient

import (
	"io"
	"net/http"

	"github.com/skip2/go-qrcode"
)

// Some platforms return the login payload instead of a ready-made PNG.
// Encode it locally so a third-party QR provider never receives the payload.
func qrImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2048))
	if err != nil || len(payload) == 0 {
		http.Error(w, "二维码内容无效", http.StatusBadRequest)
		return
	}
	png, err := qrcode.Encode(string(payload), qrcode.Medium, 384)
	if err != nil {
		http.Error(w, "无法生成二维码", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}
