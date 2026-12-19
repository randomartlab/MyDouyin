package bili

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// SavedAccount represents one persisted Bilibili login in bilibili-accounts.json.
// Each entry carries its own independent Session cookies and VIP metadata so
// multiple accounts can coexist and non-VIP active sessions can borrow a saved
// Big VIP account's cookies strictly for high-definition playurl resolution.
type SavedAccount struct {
	MID       string    `json:"mid"`
	Name      string    `json:"name"`
	Avatar    string    `json:"avatar"`
	Level     int       `json:"level,omitempty"`
	VIPType   int       `json:"vip_type"`
	VIPStatus int       `json:"vip_status"`
	VIPLabel  string    `json:"vip_label,omitempty"`
	Coins     float64   `json:"coins,omitempty"`
	Session   Session   `json:"session"`
	UpdatedAt time.Time `json:"updated_at"`
	Active    bool      `json:"-"`
}

// IsVIP reports whether this saved account holds an active Big VIP subscription.
func (a SavedAccount) IsVIP() bool {
	return a.VIPStatus == 1 && a.VIPType > 0
}

// HasAppAuth reports whether this saved account holds a non-expired App OAuth access_key.
func (a SavedAccount) HasAppAuth() bool {
	return a.Session.HasAppAuth(time.Now())
}

// DisplayName returns a user-facing label for this account.
func (a SavedAccount) DisplayName() string {
	if s := strings.TrimSpace(a.Name); s != "" {
		return s
	}
	if s := strings.TrimSpace(a.Session.Account.Name); s != "" {
		return s
	}
	if s := strings.TrimSpace(a.MID); s != "" {
		return "UID " + s
	}
	return "B 站账号"
}

// AccountManager exposes multi-account management operations implemented by
// *Client while keeping the existing Service interface backwards compatible.
type AccountManager interface {
	Accounts() []SavedAccount
	SwitchAccount(mid string) error
	RemoveAccount(mid string) error
	ActiveVIPProvider() (SavedAccount, bool)
}

type savedAccountsFile struct {
	ActiveMID string         `json:"active_mid"`
	Accounts  []SavedAccount `json:"accounts"`
}

func (c *Client) accountsFile() string {
	if strings.TrimSpace(c.cfg.ProfileDir) == "" {
		return ""
	}
	return filepath.Join(c.cfg.ProfileDir, "bilibili-accounts.json")
}

func sessionMID(s Session) string {
	if s.Account.MID > 0 {
		return strconv.FormatInt(s.Account.MID, 10)
	}
	return strings.TrimSpace(s.DedeUserID)
}

func parseMIDInt64(mid string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(mid), 10, 64)
	return n
}

func sessionValid(s Session) bool {
	return strings.TrimSpace(s.SESSDATA) != ""
}

func accountVIPStatus(acc Account) (vipType, vipStatus int) {
	if acc.VIPStatus == 1 {
		vt := acc.VIPType
		if vt <= 0 {
			vt = 1
		}
		return vt, 1
	}
	if acc.VIPType > 0 && acc.VIPStatus == 0 {
		// Legacy bilibili-session.json only populated VIPType when vipStatus == 1.
		return acc.VIPType, 1
	}
	return 0, 0
}

func savedAccountFromSession(s Session, now time.Time) SavedAccount {
	mid := sessionMID(s)
	if s.DedeUserID == "" && mid != "" {
		s.DedeUserID = mid
	}
	if s.Account.MID <= 0 && mid != "" {
		s.Account.MID = parseMIDInt64(mid)
	}
	vipType, vipStatus := accountVIPStatus(s.Account)
	s.Account.VIPType = vipType
	s.Account.VIPStatus = vipStatus
	return SavedAccount{
		MID:       mid,
		Name:      strings.TrimSpace(s.Account.Name),
		Avatar:    strings.TrimSpace(s.Account.Avatar),
		Level:     s.Account.Level,
		VIPType:   vipType,
		VIPStatus: vipStatus,
		VIPLabel:  strings.TrimSpace(s.Account.VIPLabel),
		Coins:     s.Account.Coins,
		Session:   s,
		UpdatedAt: now,
	}
}

func normalizeSavedAccount(a SavedAccount) (SavedAccount, bool) {
	if !sessionValid(a.Session) {
		return SavedAccount{}, false
	}
	mid := strings.TrimSpace(a.MID)
	if mid == "" {
		mid = sessionMID(a.Session)
	}
	if mid == "" {
		return SavedAccount{}, false
	}
	a.MID = mid
	if a.Session.DedeUserID == "" {
		a.Session.DedeUserID = mid
	}
	if a.Session.Account.MID <= 0 {
		a.Session.Account.MID = parseMIDInt64(mid)
	}
	if a.Name == "" {
		a.Name = strings.TrimSpace(a.Session.Account.Name)
	} else if a.Session.Account.Name == "" {
		a.Session.Account.Name = a.Name
	}
	if a.Avatar == "" {
		a.Avatar = strings.TrimSpace(a.Session.Account.Avatar)
	} else if a.Session.Account.Avatar == "" {
		a.Session.Account.Avatar = a.Avatar
	}
	if a.Level == 0 && a.Session.Account.Level > 0 {
		a.Level = a.Session.Account.Level
	} else if a.Level > 0 && a.Session.Account.Level == 0 {
		a.Session.Account.Level = a.Level
	}
	if a.VIPLabel == "" {
		a.VIPLabel = strings.TrimSpace(a.Session.Account.VIPLabel)
	} else if a.Session.Account.VIPLabel == "" {
		a.Session.Account.VIPLabel = a.VIPLabel
	}
	if a.Coins == 0 && a.Session.Account.Coins != 0 {
		a.Coins = a.Session.Account.Coins
	} else if a.Coins != 0 && a.Session.Account.Coins == 0 {
		a.Session.Account.Coins = a.Coins
	}
	// Preserve explicit VIPStatus (e.g. VIPStatus == 0 means expired/non-VIP).
	if a.VIPStatus == 1 && a.VIPType > 0 {
		a.Session.Account.VIPType = a.VIPType
		a.Session.Account.VIPStatus = 1
	} else if a.VIPStatus == 0 && a.Session.Account.VIPStatus == 1 && a.Session.Account.VIPType > 0 {
		a.VIPType = a.Session.Account.VIPType
		a.VIPStatus = 1
	} else if a.VIPStatus != 1 {
		a.Session.Account.VIPType = 0
		a.Session.Account.VIPStatus = 0
	}
	return a, true
}

func (c *Client) loadSavedAccounts() {
	accPath := c.accountsFile()
	if accPath != "" {
		if data, err := os.ReadFile(accPath); err == nil {
			var file savedAccountsFile
			if json.Unmarshal(data, &file) == nil {
				seen := make(map[string]bool, len(file.Accounts))
				valid := make([]SavedAccount, 0, len(file.Accounts))
				for _, raw := range file.Accounts {
					norm, ok := normalizeSavedAccount(raw)
					if !ok || seen[norm.MID] {
						continue
					}
					seen[norm.MID] = true
					valid = append(valid, norm)
				}
				c.accounts = valid
				if len(valid) > 0 {
					activeIdx := -1
					if want := strings.TrimSpace(file.ActiveMID); want != "" {
						for i, acc := range valid {
							if acc.MID == want {
								activeIdx = i
								break
							}
						}
					}
					if activeIdx < 0 && strings.TrimSpace(file.ActiveMID) != "" {
						activeIdx = 0
					}
					if activeIdx >= 0 {
						c.activeMID = valid[activeIdx].MID
						c.session = valid[activeIdx].Session
					}
				}
			}
		}
	}

	// Every change to the active session rewrites bilibili-session.json, so a
	// valid one that differs was written from outside: a legacy profile, an
	// import or a companion sync (#741). It is the newer login.
	if s, ok := c.readSessionFile(); ok && s.SESSDATA != c.session.SESSDATA {
		c.session, c.activeMID = s, ""
		if sessionMID(s) != "" {
			c.upsertAccountLocked(s, true)
			c.saveAccountsLocked()
		}
		return
	}
	if c.activeMID != "" {
		c.saveSessionLocked()
	}
}

func (c *Client) readSessionFile() (Session, bool) {
	path := c.sessionFile()
	if path == "" {
		return Session{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Session{}, false
	}
	var s Session
	if json.Unmarshal(data, &s) != nil || !sessionValid(s) {
		return Session{}, false
	}
	return s, true
}

func (c *Client) saveAccountsLocked() {
	path := c.accountsFile()
	if path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	payload := savedAccountsFile{
		ActiveMID: c.activeMID,
		Accounts:  c.accounts,
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, path)
	}
}

func (c *Client) upsertAccountLocked(s Session, makeActive bool) {
	if !sessionValid(s) {
		return
	}
	mid := sessionMID(s)
	if mid == "" {
		return
	}
	next := savedAccountFromSession(s, c.now())
	idx := -1
	for i := range c.accounts {
		if c.accounts[i].MID == mid {
			idx = i
			break
		}
	}
	if idx >= 0 {
		prev := c.accounts[idx]
		// Preserve existing profile fields if the new session hasn't fetched /nav yet.
		if next.Name == "" {
			next.Name = prev.Name
			next.Session.Account.Name = prev.Name
		}
		if next.Avatar == "" {
			next.Avatar = prev.Avatar
			next.Session.Account.Avatar = prev.Avatar
		}
		if next.Level == 0 && prev.Level > 0 {
			next.Level = prev.Level
			next.Session.Account.Level = prev.Level
		}
		if next.VIPLabel == "" && next.VIPStatus == prev.VIPStatus {
			next.VIPLabel = prev.VIPLabel
			next.Session.Account.VIPLabel = prev.VIPLabel
		}
		if next.Coins == 0 && prev.Coins != 0 && s.Account.MID == 0 {
			next.Coins = prev.Coins
			next.Session.Account.Coins = prev.Coins
		}
		if strings.TrimSpace(next.Session.RefreshToken) == "" && strings.TrimSpace(prev.Session.RefreshToken) != "" {
			next.Session.RefreshToken = prev.Session.RefreshToken
		}
		if strings.TrimSpace(next.Session.AccessKey) == "" && strings.TrimSpace(prev.Session.AccessKey) != "" {
			next.Session.AccessKey = prev.Session.AccessKey
			next.Session.AppRefreshToken = prev.Session.AppRefreshToken
			next.Session.AppTokenExpiresAt = prev.Session.AppTokenExpiresAt
		}
		c.accounts[idx] = next
	} else {
		c.accounts = append(c.accounts, next)
	}
	if makeActive {
		c.activeMID = mid
		c.session = next.Session
	}
}

func (c *Client) removeAccountLocked(mid string) bool {
	mid = strings.TrimSpace(mid)
	idx := -1
	for i := range c.accounts {
		if c.accounts[i].MID == mid {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	c.accounts = append(c.accounts[:idx], c.accounts[idx+1:]...)
	if c.activeMID == mid {
		c.wbiKey = ""
		c.wbiAt = time.Time{}
		if len(c.accounts) > 0 {
			c.activeMID = c.accounts[0].MID
			c.session = c.accounts[0].Session
		} else {
			c.activeMID = ""
			c.session = Session{}
		}
	}
	c.saveSessionLocked()
	c.saveAccountsLocked()
	return true
}

// Accounts returns a snapshot of all saved Bilibili accounts in stable order,
// with Active set on the currently active account.
func (c *Client) Accounts() []SavedAccount {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.accounts) == 0 {
		return nil
	}
	out := make([]SavedAccount, len(c.accounts))
	for i, acc := range c.accounts {
		acc.Active = acc.MID != "" && acc.MID == c.activeMID
		out[i] = acc
	}
	return out
}

// SwitchAccount switches the active Bilibili session to the saved account mid.
func (c *Client) SwitchAccount(mid string) error {
	mid = strings.TrimSpace(mid)
	if mid == "" {
		return errors.New("bili: empty account mid")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.accounts {
		if c.accounts[i].MID == mid {
			if !sessionValid(c.accounts[i].Session) {
				return fmt.Errorf("bili: account %s has no valid session", mid)
			}
			c.accounts[i].UpdatedAt = c.now()
			c.activeMID = c.accounts[i].MID
			c.session = c.accounts[i].Session
			c.wbiKey = ""
			c.wbiAt = time.Time{}
			c.saveSessionLocked()
			c.saveAccountsLocked()
			return nil
		}
	}
	return fmt.Errorf("bili: account %s not found", mid)
}

// RemoveAccount removes the saved account mid. If mid is the currently active
// account, the client automatically switches to the first remaining saved
// account (or enters the logged-out state when none remain).
func (c *Client) RemoveAccount(mid string) error {
	mid = strings.TrimSpace(mid)
	if mid == "" {
		return errors.New("bili: empty account mid")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.removeAccountLocked(mid) {
		return fmt.Errorf("bili: account %s not found", mid)
	}
	return nil
}

func (c *Client) isActiveVIPLocked() bool {
	if !sessionValid(c.session) {
		return false
	}
	if c.activeMID != "" {
		for _, acc := range c.accounts {
			if acc.MID == c.activeMID {
				return acc.IsVIP()
			}
		}
	}
	return c.session.Account.IsVIP()
}

// ActiveVIPProvider returns the first saved Big VIP account that will be used
// to boost video stream quality when the active session is not a Big VIP.
func (c *Client) ActiveVIPProvider() (SavedAccount, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.isActiveVIPLocked() {
		return SavedAccount{}, false
	}
	for _, acc := range c.accounts {
		if acc.MID != "" && acc.MID == c.activeMID {
			continue
		}
		if acc.IsVIP() && sessionValid(acc.Session) {
			return acc, true
		}
	}
	return SavedAccount{}, false
}

// vipStreamCandidates returns all other saved Big VIP accounts eligible to
// resolve high-definition playurl streams when the current active session is
// not an active Big VIP.
func (c *Client) vipStreamCandidates() []SavedAccount {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.isActiveVIPLocked() {
		return nil
	}
	var out []SavedAccount
	for _, acc := range c.accounts {
		if acc.MID != "" && acc.MID == c.activeMID {
			continue
		}
		if acc.IsVIP() && sessionValid(acc.Session) {
			out = append(out, acc)
		}
	}
	return out
}

func vipStreamLooksUnauthed(pb Playback, wantQN int) bool {
	if wantQN > 0 && wantQN < 80 {
		return false
	}
	hasHD := false
	for _, opt := range pb.AcceptQualities {
		if opt.QN >= 80 {
			hasHD = true
			break
		}
	}
	if !hasHD {
		return false
	}
	return pb.Quality < 80
}
