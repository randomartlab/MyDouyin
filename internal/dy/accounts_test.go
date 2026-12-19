package dy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func accountsClient(t *testing.T) (*Client, string) {
	dir := t.TempDir()
	// A device cookie kept, so that going anonymous asks nothing of the network.
	b, _ := json.Marshal(device{TTWID: "dev", Expires: time.Now().Add(30 * 24 * time.Hour)})
	if err := os.WriteFile(filepath.Join(dir, "device.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return &Client{configDir: dir}, dir
}

func sessions(s Accounts) []string {
	var out []string
	for _, a := range s.List {
		out = append(out, a.Session)
	}
	return out
}

func TestAccountsKeepTheLoginFromBefore(t *testing.T) {
	c, _ := accountsClient(t)
	s := c.Accounts() // no accounts.json: a single login's install
	if s.Current != "" || len(s.List) != 0 {
		t.Fatalf("first read = %+v, want the default session and no accounts", s)
	}
	s.Remember(User{ID: "secA", UID: "1", Name: "大号"})
	if err := c.SaveAccounts(s); err != nil {
		t.Fatal(err)
	}
	got := c.Accounts()
	if got.Current != "" || len(got.List) != 1 || got.List[0] != (Account{Session: "", UID: "1", SecUID: "secA", Name: "大号"}) {
		t.Fatalf("after the login loads = %+v, want it kept in the default session", got)
	}
}

func TestAccountsAddWithoutOverwriting(t *testing.T) {
	s := Accounts{}
	s.Remember(User{ID: "secA", Name: "大号"})
	s.Current = s.NewSession()
	if s.Current == "" {
		t.Fatal("a new account got the default session")
	}
	s.Remember(User{ID: "secB", Name: "小号"})
	if len(s.List) != 2 || s.List[0].SecUID != "secA" || s.List[1].SecUID != "secB" || s.List[1].Session != s.Current {
		t.Fatalf("accounts = %+v, want 大号 in the default session and 小号 in the new one", s.List)
	}

	// 大号 logged in again in a third session: the session before goes.
	s.Current = s.NewSession()
	dropped := s.Remember(User{ID: "secA", Name: "大号改名"})
	if !slices.Equal(dropped, []string{""}) || len(s.List) != 2 || s.List[1].Name != "大号改名" {
		t.Fatalf("dropped %q, accounts %+v", dropped, s.List)
	}
}

func TestAccountsRemove(t *testing.T) {
	s := Accounts{Current: "b", List: []Account{{Session: "a", SecUID: "A"}, {Session: "b", SecUID: "B"}, {Session: "c", SecUID: "C"}}}
	if next, ok := s.Remove("c"); ok || next != "" {
		t.Fatalf("removing another account moved to %q", next)
	}
	if next, ok := s.Remove("b"); !ok || next != "a" {
		t.Fatalf("removing the current one: next %q %v, want a", next, ok)
	}
	s.Current = "a"
	if next, ok := s.Remove("a"); ok || len(s.List) != 0 {
		t.Fatalf("removing the last one: next %q %v, list %+v", next, ok, s.List)
	}
}

func TestAccountsDamagedFile(t *testing.T) {
	c, dir := accountsClient(t)
	file := filepath.Join(dir, "accounts.json")
	for _, tc := range []struct {
		name, raw string
		current   string
		sessions  []string
	}{
		{"not JSON", `{"current":`, "", nil},
		{"wrong shape", `[1,2]`, "", nil},
		{"no ID, a session twice", `{"current":"a","accounts":[{"session":"x"},{"session":"a","sec_uid":"A"},{"session":"a","sec_uid":"B"}]}`, "a", []string{"a"}},
		{"added half way", `{"current":"douyin-account-1","accounts":[{"session":"","sec_uid":"A"},{"session":"b","sec_uid":"B"}]}`, "", []string{"", "b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(file, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			s := c.Accounts()
			if s.Current != tc.current || !slices.Equal(sessions(s), tc.sessions) {
				t.Fatalf("read %+v, want current %q sessions %q", s, tc.current, tc.sessions)
			}
		})
	}
}

func TestUseLoginSwitchesTheClient(t *testing.T) {
	c, dir := accountsClient(t)
	a := []Cookie{{Name: "sessionid", Value: "A"}, {Name: "msToken", Value: "tokA"}}
	if err := c.SaveCookies(a); err != nil {
		t.Fatal(err)
	}
	guard := filepath.Join(dir, "guard.json")
	if err := os.WriteFile(guard, []byte(`{"ticket":"A's"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	b := []Cookie{{Name: "sessionid", Value: "B"}, {Name: "msToken", Value: "tokB"}}
	if err := c.UseLogin(b); err != nil {
		t.Fatal(err)
	}
	if l := c.cookies(); l.cookie != "sessionid=B; msToken=tokB" || l.msToken != "tokB" {
		t.Fatalf("login after the switch = %+v, want B's", l)
	}
	if _, err := os.Stat(guard); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("A's ticket guard material kept for B: %v", err)
	}
	c2 := &Client{configDir: dir}
	if err := c2.ReloadCookies(); err != nil || c2.cookies().cookie != "sessionid=B; msToken=tokB" {
		t.Fatalf("cookies.json after the switch: %+v %v", c2.cookies(), err)
	}

	// An account whose login ended: the client goes on anonymous.
	if err := c.UseLogin(nil); err != nil {
		t.Fatal(err)
	}
	if l := c.cookies(); l.cookie != "ttwid=dev" {
		t.Fatalf("login after switching to none = %+v, want the device cookie alone", l)
	}
	if _, err := os.Stat(filepath.Join(dir, "cookies.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cookies.json kept after switching to none: %v", err)
	}
}

// #941: saves of the accounts at once each succeed; through one shared
// "accounts.json.tmp" they renamed one another's file away or, on Windows,
// were denied it.
func TestSaveAccountsConcurrently(t *testing.T) {
	c, _ := accountsClient(t)
	const n = 16
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := range n {
		s := Accounts{Current: fmt.Sprintf("s%d", i), List: []Account{{Session: fmt.Sprintf("s%d", i), SecUID: fmt.Sprintf("sec%d", i)}}}
		wg.Go(func() { errs <- c.SaveAccounts(s) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("SaveAccounts: %v", err)
		}
	}
	if got := c.Accounts(); len(got.List) != 1 || got.Current != got.List[0].Session {
		t.Fatalf("accounts kept = %+v, want one save whole", got)
	}
}
