package yt

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"
)

func accountNames(c *Client) (names []string, active string) {
	for _, a := range c.Accounts() {
		names = append(names, a.Account.Name)
		if a.Active {
			active = a.Account.Name
		}
	}
	return names, active
}

func idOf(t *testing.T, c *Client, name string) string {
	t.Helper()
	for _, a := range c.Accounts() {
		if a.Account.Name == name {
			return a.ID
		}
	}
	t.Fatalf("no saved account %s in %+v", name, c.Accounts())
	return ""
}

func TestSavedAccountsSwitchAndRemove(t *testing.T) {
	c, tr := newSessionTestClient(t)
	tr.login(t, c, "A")
	tr.login(t, c, "B") // a login while signed in adds an account
	if names, active := accountNames(c); !slices.Equal(names, []string{"A", "B"}) || active != "B" {
		t.Fatalf("after two logins: %v active %q", names, active)
	}
	if err := c.SwitchAccount(idOf(t, c, "A")); err != nil {
		t.Fatal(err)
	}
	checkSession(t, c, "A") // live and after a restart
	if names, active := accountNames(New(c.cfg)); !slices.Equal(names, []string{"A", "B"}) || active != "A" {
		t.Fatalf("reloaded: %v active %q", names, active)
	}

	if err := c.RemoveAccount(idOf(t, c, "B")); err != nil {
		t.Fatal(err)
	}
	checkSession(t, c, "A")
	tr.login(t, c, "B")
	if err := c.Logout(); err != nil { // the active one goes, the first left takes over
		t.Fatal(err)
	}
	checkSession(t, c, "A")
	if err := c.Logout(); err != nil {
		t.Fatal(err)
	}
	checkSession(t, c, "")
	if names, _ := accountNames(New(c.cfg)); len(names) != 0 {
		t.Fatalf("signed out but still saved: %v", names)
	}
}

func TestSavedAccountsReloginReplacesSameAccount(t *testing.T) {
	c, tr := newSessionTestClient(t)
	tr.login(t, c, "A")
	tr.login(t, c, "B")
	tr.login(t, c, "A")
	if names, active := accountNames(c); !slices.Equal(names, []string{"B", "A"}) || active != "A" {
		t.Fatalf("logging A in again: %v active %q", names, active)
	}
	checkSession(t, c, "A")
}

func TestRemoveFromWatchLaterEditsWL(t *testing.T) {
	c, tr := newSessionTestClient(t)
	tr.login(t, c, "A")
	done := make(chan error, 1)
	go func() { done <- c.RemoveFromWatchLater(t.Context(), "dQw4w9WgXcQ") }()
	r := tr.next(t, "/youtubei/v1/browse/edit_playlist")
	raw, _ := io.ReadAll(r.Body)
	r.respond(http.StatusOK, `{}`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var body struct {
		PlaylistID string           `json:"playlistId"`
		Actions    []map[string]any `json:"actions"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if body.PlaylistID != "WL" || len(body.Actions) != 1 ||
		body.Actions[0]["action"] != "ACTION_REMOVE_VIDEO_BY_VIDEO_ID" || body.Actions[0]["removedVideoId"] != "dQw4w9WgXcQ" {
		t.Fatalf("edit_playlist body = %s", raw)
	}
}
