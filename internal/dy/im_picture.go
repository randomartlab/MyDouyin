package dy

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
)

// DMPicture keeps the message key separate from the CDN requests and cache keys.
type DMPicture struct {
	ID            string
	Video         bool
	thumb, origin []string
	key           string
	inline        []byte
	local         func() ([]byte, error)
}

type imResource struct {
	Thumb  []string `json:"thumb_url_list"`
	Medium []string `json:"medium_url_list"`
	Large  []string `json:"large_url_list"`
	Origin []string `json:"origin_url_list"`
	URLs   []string `json:"url_list"`
	Key    string   `json:"skey"`
}

func (r imResource) picture(content []byte, inline string, video bool, fallback ...[]string) *DMPicture {
	urls := func(lists ...[]string) []string {
		var out []string
		for _, list := range lists {
			for _, raw := range list {
				u, err := url.Parse(raw)
				if err == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "https" || u.Scheme == "http") {
					out = append(out, raw)
				}
			}
		}
		return out
	}
	p := &DMPicture{Video: video, key: r.Key, thumb: urls(r.Thumb, r.Medium), origin: urls(r.Origin, r.Large, r.URLs)}
	if len(p.thumb)+len(p.origin) == 0 {
		p.origin, p.key = urls(fallback...), ""
	}
	if strings.HasPrefix(inline, "data:image/") {
		_, inline, _ = strings.Cut(inline, ",")
	}
	if data, err := base64.StdEncoding.DecodeString(inline); err == nil {
		p.inline = data
	}
	if len(p.thumb)+len(p.origin)+len(p.inline) == 0 {
		return nil
	}
	p.ID = sha256Hex(content)
	return p
}

// Load prefers a small rendition in chat and the original for viewing or saving.
func (p *DMPicture) Load(fetch func(string) ([]byte, error), full bool) ([]byte, error) {
	if p.local != nil {
		return p.local()
	}
	first, second := p.thumb, p.origin
	if full {
		first, second = second, first
	} else if len(p.inline) > 0 {
		return p.inline, nil
	}
	var gcm cipher.AEAD
	if key, err := hex.DecodeString(p.key); err == nil && len(key) != 0 {
		if block, err := aes.NewCipher(key); err == nil {
			gcm, _ = cipher.NewGCM(block)
		}
	}
	for _, urls := range [][]string{first, second} {
		for _, u := range urls {
			data, err := fetch(u)
			if err != nil || len(data) == 0 {
				continue
			}
			if gcm == nil {
				return data, nil
			}
			// Each size carries its own nonce prefix and trailing authentication tag.
			n := gcm.NonceSize()
			if len(data) >= n+gcm.Overhead() {
				if plain, err := gcm.Open(nil, data[:n], data[n:], nil); err == nil {
					return plain, nil
				}
			}
		}
	}
	if len(p.inline) > 0 {
		return p.inline, nil
	}
	return nil, errors.New("图片没载入")
}
