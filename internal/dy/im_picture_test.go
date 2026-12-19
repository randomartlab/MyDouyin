package dy

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func TestChatPicture(t *testing.T) {
	key := bytes.Repeat([]byte{42}, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf(`{"aweType":2702,"resource_url":{"oid":"photo","skey":"%x","thumb_url_list":["https://p.douyinpic.com/thumb"],"origin_url_list":["https://p.douyinpic.com/expired","https://p.douyinpic.com/full"]}}`, key)
	conv := pb(nil).bytes(2, pb(nil).uint(6, 27).str(8, content).str(14, "me")).
		bytes(2, pb(nil).uint(6, 27).str(8, `{"resource_url":{"medium_url_list":["https://p.douyinpic.com/plain"]}}`).str(14, "them")).
		bytes(2, pb(nil).uint(6, 30).str(8, `{"poster":{"url_list":["https://p.douyinpic.com/poster"]}}`)).
		bytes(2, pb(nil).uint(6, 27).str(8, `{"inline_pic":"`+base64.StdEncoding.EncodeToString([]byte("inline"))+`"}`)).
		bytes(2, pb(nil).uint(6, 27).str(8, `{"resource_url":{"oid":"unresolved","origin_url_list":["file:///private"]}}`))
	ch, err := chat(conv, "me")
	if err != nil || len(ch.Msgs) != 5 || !ch.Msgs[0].Mine || ch.Msgs[1].Mine {
		t.Fatal("incorrect inbox messages", err)
	}
	fetch := func(url string) ([]byte, error) {
		name := strings.TrimPrefix(url, "https://p.douyinpic.com/")
		switch name {
		case "plain", "poster":
			return []byte(name), nil
		case "expired":
			return make([]byte, 48), nil
		}
		nonce := bytes.Repeat([]byte{byte(len(name))}, gcm.NonceSize())
		return gcm.Seal(nonce, nonce, []byte(name), nil), nil
	}
	for i, want := range []string{"thumb", "plain", "poster", "inline"} {
		m := ch.Msgs[i]
		if m.Picture == nil || m.Picture.Video != (i == 2) {
			t.Fatalf("missing picture %d", i)
		}
		for _, full := range []bool{false, true} {
			if full && i == 0 {
				want = "full"
			}
			got, err := m.Picture.Load(fetch, full)
			if err != nil || string(got) != want {
				t.Fatalf("picture %d full=%v, want %s, err=%v", i, full, want, err)
			}
		}
	}
	if m := ch.Msgs[4]; m.Picture != nil || m.Text != "[图片]" {
		t.Fatal("unresolved media should keep its label")
	}
}
