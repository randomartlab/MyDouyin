package yt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const accountsFilename = "youtube-accounts.json"

// placeholderAccountName is what a fresh login is called until its profile loads.
const placeholderAccountName = "YouTube 用户"

// SavedAccount is one YouTube login kept beside others (#758). The active
// one is also youtube-session.json, which the companion and older builds read.
type SavedAccount struct {
	ID      string      `json:"id"`
	Account Account     `json:"account"`
	OAuth   *oauthToken `json:"oauth"`
	Active  bool        `json:"-"`
}

type savedAccountsFile struct {
	Active   string         `json:"active"`
	Accounts []SavedAccount `json:"accounts"`
}

// accountID names a login by its device ID, which each device-code login
// mints anew; a session from elsewhere without one goes by its refresh token.
func accountID(tok *oauthToken) string {
	if tok == nil {
		return ""
	}
	if id := strings.TrimSpace(tok.DeviceID); id != "" {
		return id
	}
	sum := sha256.Sum256([]byte(tok.RefreshToken + tok.AccessToken))
	return "rt-" + hex.EncodeToString(sum[:6])
}

// sameAccount tells two logins of one Google account apart from two accounts.
func sameAccount(a, b Account) bool {
	if a.ChannelID != "" && b.ChannelID != "" {
		return a.ChannelID == b.ChannelID
	}
	if a.Handle != "" && b.Handle != "" {
		return a.Handle == b.Handle
	}
	return a.Name != "" && a.Name != placeholderAccountName && a.Name == b.Name
}

func (c *Client) accountsPath() string {
	if strings.TrimSpace(c.cfg.ProfileDir) == "" {
		return ""
	}
	return filepath.Join(c.cfg.ProfileDir, accountsFilename)
}

// loadSavedAccounts reads youtube-accounts.json after the session file,
// which a companion may have replaced and which names the active account.
func (c *Client) loadSavedAccounts() {
	var f savedAccountsFile
	if path := c.accountsPath(); path != "" {
		if b, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(b, &f)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.accounts = slices.DeleteFunc(f.Accounts, func(a SavedAccount) bool { return a.ID == "" || !hasOAuthSession(a.OAuth) })
	c.activeID = ""
	c.rememberLocked()
}

// rememberLocked keeps the current session as the active saved account,
// dropping an older login of the same Google account. Without a session it
// forgets the account that was active, as a revoked token leaves it.
func (c *Client) rememberLocked() {
	s := c.session
	if !hasOAuthSession(s.OAuth) {
		if c.activeID != "" {
			c.accounts = slices.DeleteFunc(c.accounts, func(a SavedAccount) bool { return a.ID == c.activeID })
			c.activeID = ""
		}
		return
	}
	cur := SavedAccount{ID: accountID(s.OAuth), Account: s.Account, OAuth: s.OAuth}
	c.accounts = slices.DeleteFunc(c.accounts, func(a SavedAccount) bool {
		return a.ID != cur.ID && sameAccount(a.Account, cur.Account)
	})
	if i := slices.IndexFunc(c.accounts, func(a SavedAccount) bool { return a.ID == cur.ID }); i >= 0 {
		c.accounts[i] = cur
	} else {
		c.accounts = append(c.accounts, cur)
	}
	c.activeID = cur.ID
}

func (c *Client) saveAccounts(f savedAccountsFile) error {
	path := c.accountsPath()
	if path == "" {
		return nil
	}
	if len(f.Accounts) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Accounts are the saved logins in the order they were added, the active one marked.
func (c *Client) Accounts() []SavedAccount {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]SavedAccount, len(c.accounts))
	for i, a := range c.accounts {
		a.Active = a.ID == c.activeID
		a.OAuth = nil
		out[i] = a
	}
	return out
}

// SwitchAccount makes the saved account id the session.
func (c *Client) SwitchAccount(id string) error {
	c.mu.Lock()
	i := slices.IndexFunc(c.accounts, func(a SavedAccount) bool { return a.ID == id })
	if i < 0 {
		c.mu.Unlock()
		return fmt.Errorf("yt: 没有这个已保存的账号：%s", id)
	}
	if id != c.activeID {
		a := c.accounts[i]
		c.replaceSessionLocked(persistedSession{OAuth: a.OAuth, Account: a.Account})
	}
	c.mu.Unlock()
	return c.saveSession()
}

// RemoveAccount forgets the saved account id. Removing the active one goes
// on with the first account left, or signs out when none is.
func (c *Client) RemoveAccount(id string) error {
	c.mu.Lock()
	if !slices.ContainsFunc(c.accounts, func(a SavedAccount) bool { return a.ID == id }) {
		c.mu.Unlock()
		return fmt.Errorf("yt: 没有这个已保存的账号：%s", id)
	}
	c.accounts = slices.DeleteFunc(c.accounts, func(a SavedAccount) bool { return a.ID == id })
	if id == c.activeID {
		c.activeID = ""
		next := persistedSession{}
		if len(c.accounts) > 0 {
			next = persistedSession{OAuth: c.accounts[0].OAuth, Account: c.accounts[0].Account}
		}
		c.replaceSessionLocked(next)
	}
	c.mu.Unlock()
	return c.saveSession()
}
