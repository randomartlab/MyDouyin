package davsync

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"douyin/internal/companion"
)

// AccountsName is the sealed accounts file, beside the settings backup.
const AccountsName = "mydouyin-accounts.enc.json"

const (
	accountsFormat   = "mydouyin-accounts"
	accountsVersion  = 1
	accountsKDF      = "pbkdf2-sha256"
	accountsIter     = 600_000 // OWASP's floor for PBKDF2-HMAC-SHA256
	accountsMaxIter  = 10_000_000
	accountsMaxBytes = 16 << 20
	// MinPassphrase is the shortest passphrase that seals accounts.
	MinPassphrase = 8
)

var (
	// ErrWrongPassphrase is a sealed file the passphrase does not open.
	ErrWrongPassphrase = errors.New("账号口令不对，解不开云端的账号备份")
	// ErrNeedPassphrase is a folder holding sealed accounts, asked for
	// without a passphrase.
	ErrNeedPassphrase = errors.New("云端有加密的登录账号备份，填上账号口令再恢复")
)

// File is one account file: its path under the config dir
// (os.UserConfigDir()), as Douyin/bilibili-session.json, and its bytes. The
// desktop and the core lay them out alike, as the companion sends them.
type File = companion.File

// Accounts is what a sealed file holds: the logins of the device that last
// uploaded, merged over those already there.
type Accounts struct {
	SavedAt time.Time `json:"savedAt"`
	From    string    `json:"from"` // the device that saved, as darwin/arm64 or android
	Files   []File    `json:"files"`
}

// sealed is the file on the server: Accounts as JSON, under AES-256-GCM with
// a key PBKDF2 derives from the passphrase. Neither the passphrase nor the
// WebDAV account is in it.
type sealed struct {
	Format     string `json:"format"`
	Version    int    `json:"version"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       []byte `json:"salt"`
	Nonce      []byte `json:"nonce"`
	Data       []byte `json:"data"`
}

func (s sealed) header() []byte {
	return fmt.Appendf(nil, "%s/%d/%s/%d", s.Format, s.Version, s.KDF, s.Iterations)
}

// IsAccountPath reports whether rel is a login: a mode's session, cookie or
// device file. A sealed file carries these only, and opening one keeps
// these only, so it never brings settings or anything else in.
func IsAccountPath(rel string) bool {
	if path.Clean(rel) != rel {
		return false
	}
	switch rel {
	case "Douyin/cookies.json", "TikTok/cookies.json", "Douyin/fanqie/fanqie-session.json",
		"Douyin/bilibili-device.json", "Douyin/hongguo-device.json":
		return true
	}
	name, ok := strings.CutPrefix(rel, "Douyin/")
	return ok && !strings.Contains(name, "/") && name != "-session.json" && name != "-cookies.json" &&
		(strings.HasSuffix(name, "-session.json") || strings.HasSuffix(name, "-cookies.json"))
}

func accountFiles(files []File) []File {
	out := make([]File, 0, len(files))
	for _, f := range files {
		if IsAccountPath(f.Path) && len(f.Data) > 0 {
			out = append(out, f)
		}
	}
	return out
}

func gcm(passphrase string, salt []byte, iter int) (cipher.AEAD, error) {
	key, err := pbkdf2.Key(sha256.New, passphrase, salt, iter, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Seal encrypts acc's account files with passphrase.
func Seal(acc Accounts, passphrase string) ([]byte, error) {
	if len([]rune(passphrase)) < MinPassphrase {
		return nil, fmt.Errorf("账号口令至少 %d 个字符", MinPassphrase)
	}
	acc.Files = accountFiles(acc.Files)
	plain, err := json.Marshal(acc)
	if err != nil {
		return nil, err
	}
	s := sealed{Format: accountsFormat, Version: accountsVersion, KDF: accountsKDF, Iterations: accountsIter, Salt: make([]byte, 16)}
	rand.Read(s.Salt)
	aead, err := gcm(passphrase, s.Salt, s.Iterations)
	if err != nil {
		return nil, err
	}
	s.Nonce = make([]byte, aead.NonceSize())
	rand.Read(s.Nonce)
	s.Data = aead.Seal(nil, s.Nonce, plain, s.header())
	return json.Marshal(s)
}

// Open decrypts a sealed file, keeping its account files only.
func Open(b []byte, passphrase string) (Accounts, error) {
	var s sealed
	if err := json.Unmarshal(b, &s); err != nil || s.Format != accountsFormat || s.Version < 1 {
		return Accounts{}, errors.New("云端的账号备份读不出来，文件可能损坏了")
	}
	if s.Version > accountsVersion || s.KDF != accountsKDF {
		return Accounts{}, errors.New("账号备份来自更新版本的 MyDouyin，请先更新再恢复")
	}
	if s.Iterations < 1 || s.Iterations > accountsMaxIter || len(s.Salt) == 0 {
		return Accounts{}, errors.New("云端的账号备份读不出来，文件可能损坏了")
	}
	aead, err := gcm(passphrase, s.Salt, s.Iterations)
	if err != nil {
		return Accounts{}, err
	}
	if len(s.Nonce) != aead.NonceSize() {
		return Accounts{}, errors.New("云端的账号备份读不出来，文件可能损坏了")
	}
	plain, err := aead.Open(nil, s.Nonce, s.Data, s.header())
	if err != nil {
		return Accounts{}, ErrWrongPassphrase
	}
	var acc Accounts
	if err := json.Unmarshal(plain, &acc); err != nil {
		return Accounts{}, errors.New("云端的账号备份读不出来，文件可能损坏了")
	}
	acc.Files = accountFiles(acc.Files)
	return acc, nil
}

// Merge is local's account files over cloud's: a file local has replaces
// cloud's, and cloud's others stay, so a device signed in to fewer
// platforms does not drop another device's logins.
func Merge(cloud, local []File) []File {
	out := accountFiles(local)
	for _, f := range accountFiles(cloud) {
		if !slices.ContainsFunc(out, func(l File) bool { return l.Path == f.Path }) {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// UploadAccounts seals files into the folder over the accounts it holds
// (Merge), and returns how many logins it holds now; 0 when neither has
// any. Accounts sealed with another passphrase are an error rather than
// lost.
func (d Client) UploadAccounts(ctx context.Context, files []File, from, passphrase string, now time.Time) (int, error) {
	if len([]rune(passphrase)) < MinPassphrase {
		return 0, fmt.Errorf("账号口令至少 %d 个字符", MinPassphrase)
	}
	dir, err := d.Collection(ctx, true)
	if err != nil {
		return 0, err
	}
	u := dir.JoinPath(AccountsName)
	old, ok, err := d.GetOptional(ctx, u, accountsMaxBytes)
	if err != nil {
		return 0, err
	}
	if ok {
		cloud, err := Open(old, passphrase)
		if errors.Is(err, ErrWrongPassphrase) {
			return 0, errors.New("云端已有用另一个口令加密的账号备份；请填同一个口令，或先在网盘里删掉 " + AccountsName)
		}
		if err != nil {
			return 0, err
		}
		files = Merge(cloud.Files, files)
	} else {
		files = Merge(nil, files)
	}
	if len(files) == 0 {
		return 0, nil
	}
	b, err := Seal(Accounts{SavedAt: now.UTC(), From: from, Files: files}, passphrase)
	if err != nil {
		return 0, err
	}
	return len(files), d.Put(ctx, u, b)
}

// DownloadAccounts opens the folder's accounts; false when it has none.
// Without a passphrase, accounts there are ErrNeedPassphrase.
func (d Client) DownloadAccounts(ctx context.Context, passphrase string) (Accounts, bool, error) {
	dir, err := d.Collection(ctx, false)
	if errors.Is(err, ErrNoBackup) {
		return Accounts{}, false, nil
	}
	if err != nil {
		return Accounts{}, false, err
	}
	b, ok, err := d.GetOptional(ctx, dir.JoinPath(AccountsName), accountsMaxBytes)
	if err != nil || !ok {
		return Accounts{}, false, err
	}
	if passphrase == "" {
		return Accounts{}, false, ErrNeedPassphrase
	}
	acc, err := Open(b, passphrase)
	return acc, err == nil, err
}
