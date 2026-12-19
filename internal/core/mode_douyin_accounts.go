package core

import (
	"cmp"
	"context"
	"slices"
	"time"

	"douyin/internal/dy"
)

// Douyin's accounts on this device (#787): cookies.json is the login in
// use, dy.LoginsFile the others, which a desktop's export brings (its
// accounts live in WebView sessions of their own) and a login made here
// adds to. Which account is in use is never stored: it is the one whose
// session cookies.json holds, so the two files cannot disagree.

// currentLogin is the login in use with what is known of whose it is.
func (m *dyMode) currentLogin() (dy.SavedLogin, bool) {
	cs := m.c.CurrentCookies()
	if !dy.LoggedIn(cs) {
		return dy.SavedLogin{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return dy.SavedLogin{SecUID: m.selfSecUID, Name: m.account, Avatar: m.selfAvatar, Cookies: cs}, true
}

// logins are the accounts kept with the one in use among them, at active
// (-1 when signed out). The login in use carries cookies.json's cookies,
// which the page renews as it goes.
func (m *dyMode) logins() (list []dy.SavedLogin, active int) {
	list = m.c.SavedLogins()
	cur, ok := m.currentLogin()
	if !ok {
		return list, -1
	}
	list = dy.KeepLogin(list, cur)
	session := dy.SessionOf(cur.Cookies)
	return list, slices.IndexFunc(list, func(l dy.SavedLogin) bool { return dy.SessionOf(l.Cookies) == session })
}

// keepCurrentLogin saves the login in use among the accounts, before
// another takes its place: a second login adds an account (#787).
func (m *dyMode) keepCurrentLogin() error {
	list, active := m.logins()
	if active < 0 {
		return nil
	}
	return m.c.SaveLogins(list)
}

func (m *dyMode) Accounts(ctx context.Context) []SavedAccount {
	if m.c == nil {
		return []SavedAccount{}
	}
	if m.signedIn() { // learn whose the login in use is, for its name
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, _ = m.selfSecUIDForFeed(ctx)
		cancel()
	}
	list, active := m.logins()
	out := make([]SavedAccount, len(list))
	for i, l := range list {
		out[i] = SavedAccount{ID: l.ID(), Name: cmp.Or(l.Name, "抖音账号"), Avatar: m.e.ImageURL(ModeDouyin, l.Avatar), Active: i == active}
	}
	return out
}

func (m *dyMode) SwitchAccount(_ context.Context, id string) error {
	list, active := m.logins()
	i := slices.IndexFunc(list, func(l dy.SavedLogin) bool { return l.ID() == id })
	if i < 0 {
		return errNotFound("没有这个已保存的抖音账号")
	}
	if i == active {
		return nil
	}
	if err := m.c.SaveLogins(list); err != nil {
		return err
	}
	return m.useLogin(list[i])
}

// useLogin makes l the login in use and drops what the one before loaded.
func (m *dyMode) useLogin(l dy.SavedLogin) error {
	if err := m.c.UseLogin(l.Cookies); err != nil {
		return err
	}
	m.mu.Lock()
	m.account, m.selfSecUID, m.selfAvatar, m.qr = l.Name, l.SecUID, l.Avatar, dyQRSession{}
	m.mu.Unlock()
	m.dm.mu.Lock()
	m.dm.chats, m.dm.at = nil, time.Time{}
	m.dm.mu.Unlock()
	m.resetAuxVerify()
	m.c.ResetReplyPage()
	m.Trim()
	return nil
}

// RemoveAccount forgets an account. Removing the one in use logs it out,
// and the first account left, if any, takes its place, as on the desktop.
func (m *dyMode) RemoveAccount(ctx context.Context, id string) error {
	list, active := m.logins()
	i := slices.IndexFunc(list, func(l dy.SavedLogin) bool { return l.ID() == id })
	if i < 0 {
		return errNotFound("没有这个已保存的抖音账号")
	}
	if i == active {
		return m.Logout(ctx)
	}
	return m.c.SaveLogins(slices.Delete(list, i, i+1))
}
