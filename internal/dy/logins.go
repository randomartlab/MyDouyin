package dy

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
)

// LoginsFile carries the cookies of every Douyin account kept, beside
// cookies.json, which holds the one in use (#787). The desktop keeps each
// account in a WebView session of its own (Accounts) and writes this file
// into what it exports; a phone or TV, with no such sessions, keeps its
// accounts in it. Its name ends in -cookies.json, so companion sync and
// WebDAV carry it as a login.
const LoginsFile = "douyin-accounts-cookies.json"

// SavedLogin is one account kept and its login.
type SavedLogin struct {
	UID     string   `json:"uid,omitempty"`
	SecUID  string   `json:"sec_uid,omitempty"`
	Name    string   `json:"name,omitempty"`
	Avatar  string   `json:"avatar,omitempty"`
	Cookies []Cookie `json:"cookies"`
}

// ID names the account: its sec_uid, or for a login not yet looked up, a
// digest of its session, never the session itself.
func (l SavedLogin) ID() string {
	if l.SecUID != "" {
		return l.SecUID
	}
	sum := sha256.Sum256([]byte(SessionOf(l.Cookies)))
	return "s-" + hex.EncodeToString(sum[:8])
}

// SessionOf is the sessionid cookies hold, or "".
func SessionOf(cs []Cookie) string {
	for _, c := range cs {
		if c.Name == "sessionid" && c.Value != "" {
			return c.Value
		}
	}
	return ""
}

// Same tells whether a and b are one account: by sec_uid when both know
// it, else by session.
func (l SavedLogin) Same(o SavedLogin) bool {
	if l.SecUID != "" && o.SecUID != "" {
		return l.SecUID == o.SecUID
	}
	s := SessionOf(l.Cookies)
	return s != "" && s == SessionOf(o.Cookies)
}

// MergeLogins is kept with incoming over it: an account in both takes
// incoming's login, which is the newer, and keeps what kept knew of it
// that incoming lacks; accounts only in kept stay, after incoming's.
func MergeLogins(kept, incoming []SavedLogin) []SavedLogin {
	out := make([]SavedLogin, 0, len(kept)+len(incoming))
	for _, in := range incoming {
		if !LoggedIn(in.Cookies) {
			continue
		}
		if i := slices.IndexFunc(kept, in.Same); i >= 0 {
			in = mergeIdentity(in, kept[i])
		}
		out = upsertLogin(out, in)
	}
	for _, k := range kept {
		if LoggedIn(k.Cookies) && !slices.ContainsFunc(out, k.Same) {
			out = append(out, k)
		}
	}
	return out
}

func mergeIdentity(l, from SavedLogin) SavedLogin {
	l.UID = cmp.Or(l.UID, from.UID)
	l.SecUID = cmp.Or(l.SecUID, from.SecUID)
	l.Name = cmp.Or(l.Name, from.Name)
	l.Avatar = cmp.Or(l.Avatar, from.Avatar)
	return l
}

func upsertLogin(list []SavedLogin, l SavedLogin) []SavedLogin {
	if i := slices.IndexFunc(list, l.Same); i >= 0 {
		list[i] = mergeIdentity(l, list[i])
		return list
	}
	return append(list, l)
}

// KeepLogin puts l in the list, replacing the account it is.
func KeepLogin(list []SavedLogin, l SavedLogin) []SavedLogin {
	return upsertLogin(slices.Clone(list), l)
}

// ParseLogins reads a LoginsFile.
func ParseLogins(b []byte) []SavedLogin {
	var list []SavedLogin
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	return slices.DeleteFunc(list, func(l SavedLogin) bool { return !LoggedIn(l.Cookies) })
}

func (c *Client) loginsFilePath() (string, error) {
	dir := c.configDir
	if dir == "" {
		var err error
		if dir, err = defaultConfigDir(); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, LoginsFile), nil
}

// SavedLogins are the accounts this device keeps in LoginsFile.
func (c *Client) SavedLogins() []SavedLogin {
	file, err := c.loginsFilePath()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	return ParseLogins(b)
}

// SaveLogins keeps list in LoginsFile.
func (c *Client) SaveLogins(list []SavedLogin) error {
	file, err := c.loginsFilePath()
	if err != nil {
		return err
	}
	if len(list) == 0 {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	b, _ := json.Marshal(list)
	return writePrivate(file, b)
}

// CurrentCookies are the cookies of the login in use, as cookies.json keeps them.
func (c *Client) CurrentCookies() []Cookie {
	file, err := c.cookieFilePath()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var cs []Cookie
	if json.Unmarshal(b, &cs) != nil {
		return nil
	}
	return cs
}
