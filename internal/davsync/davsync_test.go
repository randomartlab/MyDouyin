package davsync_test

import (
	"bytes"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"douyin/internal/davsync"
	"douyin/internal/davsync/davtest"
)

func client(t *testing.T, srv *httptest.Server, dir string) davsync.Client {
	t.Helper()
	return davsync.Client{Config: davsync.Config{URL: srv.URL + "/dav/", Dir: dir, User: davtest.User, Password: davtest.Password}, HTTP: srv.Client()}
}

func files(kv ...string) []davsync.File {
	var out []davsync.File
	for i := 0; i < len(kv); i += 2 {
		out = append(out, davsync.File{Path: kv[i], Data: []byte(kv[i+1])})
	}
	return out
}

func paths(fs []davsync.File) string {
	var p []string
	for _, f := range fs {
		p = append(p, f.Path+"="+string(f.Data))
	}
	return strings.Join(p, " ")
}

// A phone and a desktop share one folder: each upload merges over the
// other's logins, and the file on the server holds no login in the clear.
func TestAccountsRoundTripThroughWebDAV(t *testing.T) {
	dav := davtest.New("/dav/")
	srv := httptest.NewServer(dav)
	defer srv.Close()
	d := client(t, srv, "home")
	ctx := t.Context()
	const pass = "correct horse"

	if _, ok, err := d.DownloadAccounts(ctx, pass); ok || err != nil {
		t.Fatalf("an empty folder has accounts: %v %v", ok, err)
	}
	n, err := d.UploadAccounts(ctx, files(
		"Douyin/bilibili-session.json", "bili-desktop",
		"Douyin/cookies.json", "dy-desktop",
		"Douyin/settings.json", `{"proxyUrl":"socks5://x"}`, // not a login: stays home
	), "darwin/arm64", pass, time.Now())
	if err != nil || n != 2 {
		t.Fatalf("desktop upload: %d %v", n, err)
	}
	sealed, ok := dav.File("/dav/home/" + davsync.AccountsName)
	if !ok || bytes.Contains(sealed, []byte("bili-desktop")) || bytes.Contains(sealed, []byte(pass)) || bytes.Contains(sealed, []byte(davtest.Password)) {
		t.Fatalf("the server holds %q", sealed)
	}

	// The phone signed in to Bilibili again and to Hongguo; Douyin it lacks.
	if n, err = d.UploadAccounts(ctx, files(
		"Douyin/bilibili-session.json", "bili-phone",
		"Douyin/hongguo-session.json", "hg-phone",
	), "android", pass, time.Now()); err != nil || n != 3 {
		t.Fatalf("phone upload: %d %v", n, err)
	}
	acc, ok, err := d.DownloadAccounts(ctx, pass)
	if err != nil || !ok || acc.From != "android" {
		t.Fatalf("download: %+v %v %v", acc, ok, err)
	}
	if got, want := paths(acc.Files), "Douyin/bilibili-session.json=bili-phone Douyin/cookies.json=dy-desktop Douyin/hongguo-session.json=hg-phone"; got != want {
		t.Fatalf("accounts %s, want %s", got, want)
	}

	if _, _, err := d.DownloadAccounts(ctx, "wrong horse"); !errors.Is(err, davsync.ErrWrongPassphrase) {
		t.Fatalf("a wrong passphrase: %v", err)
	}
	if _, _, err := d.DownloadAccounts(ctx, ""); !errors.Is(err, davsync.ErrNeedPassphrase) {
		t.Fatalf("no passphrase: %v", err)
	}
	if _, err := d.UploadAccounts(ctx, files("Douyin/cookies.json", "other"), "android", "wrong horse", time.Now()); err == nil {
		t.Fatal("another passphrase overwrote the accounts")
	}
	if acc, _, _ := d.DownloadAccounts(ctx, pass); len(acc.Files) != 3 {
		t.Fatalf("the refused upload changed the accounts: %s", paths(acc.Files))
	}
	if _, err := d.UploadAccounts(ctx, files("Douyin/cookies.json", "x"), "android", "short", time.Now()); err == nil {
		t.Fatal("a 5-character passphrase sealed")
	}
}

func TestWebDAVErrors(t *testing.T) {
	srv := httptest.NewServer(davtest.New("/dav/"))
	defer srv.Close()
	ctx := t.Context()
	bad := client(t, srv, "")
	bad.Password = "nope"
	if err := bad.Check(ctx); err == nil || !strings.Contains(err.Error(), "用户名或密码不对") {
		t.Fatalf("401: %v", err)
	}
	if _, err := client(t, srv, "missing").Collection(ctx, false); !errors.Is(err, davsync.ErrNoBackup) {
		t.Fatalf("a missing folder: %v", err)
	}
	d := client(t, srv, "a/b")
	if err := d.Check(ctx); err != nil {
		t.Fatalf("MKCOL a/b: %v", err)
	}
	dir, err := d.Collection(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := d.GetOptional(ctx, dir.JoinPath("none.json"), 10); ok || err != nil {
		t.Fatalf("404: %v %v", ok, err)
	}
	if err := d.Put(ctx, dir.JoinPath("big.json"), make([]byte, 11)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.GetOptional(ctx, dir.JoinPath("big.json"), 10); err == nil {
		t.Fatal("a file over the cap was read")
	}
	if _, err := davsync.DirSegments("a/../b"); err == nil {
		t.Fatal(".. climbed out")
	}
}

func TestOnlyLoginsAreSealedOrOpened(t *testing.T) {
	for rel, want := range map[string]bool{
		"Douyin/cookies.json":                true,
		"Douyin/bilibili-session.json":       true,
		"Douyin/bilibili-device.json":        true,
		"Douyin/huya-cookies.json":           true,
		"Douyin/dongpian-session.json":       true, // a plugin's
		"Douyin/fanqie/fanqie-session.json":  true,
		"TikTok/cookies.json":                true,
		"Douyin/settings.json":               false,
		"Douyin/webdav.json":                 false,
		"Douyin/device.json":                 false, // Douyin's guard keys bind it to one machine
		"Douyin/../evil-session.json":        false,
		"Douyin/plugins/x/evil-session.json": false,
		"/etc/x-session.json":                false,
	} {
		if got := davsync.IsAccountPath(rel); got != want {
			t.Errorf("IsAccountPath(%q) = %v", rel, got)
		}
	}
	b, err := davsync.Seal(davsync.Accounts{Files: files("Douyin/cookies.json", "dy", "Douyin/settings.json", "{}")}, "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	acc, err := davsync.Open(b, "correct horse")
	if err != nil || paths(acc.Files) != "Douyin/cookies.json=dy" {
		t.Fatalf("opened %s, %v", paths(acc.Files), err)
	}
	tampered := bytes.Replace(b, []byte(`"iterations":600000`), []byte(`"iterations":600001`), 1)
	if _, err := davsync.Open(tampered, "correct horse"); err == nil {
		t.Fatal("a tampered header opened")
	}
}
