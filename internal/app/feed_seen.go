package app

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// 推荐 leaves out what it showed the account before, in this run or an
// earlier one (#192). Douyin's feed leaves out only what it served lately and
// what it was told was watched: a video scrolled past before it counted as
// watched (watchedAfter), or told in a batch that failed, came back hours
// later, after a refresh or a restart.
const feedSeenKeep = 3000 // per account, the last this many shown

// feedSeenFile is where the IDs 推荐 showed are kept: per account session
// (dy.Accounts.Current), oldest first.
func (a *app) feedSeenFile() string {
	if a.settingsFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(a.settingsFile), "feed-seen.json")
}

// shownInFeed is the IDs 推荐 showed the account in use, read from disk the
// first time.
func (a *app) shownInFeed() []string {
	if a.feedSeen == nil {
		if file := a.feedSeenFile(); file != "" {
			if b, err := os.ReadFile(file); err == nil {
				json.Unmarshal(b, &a.feedSeen)
			}
		}
		if a.feedSeen == nil {
			a.feedSeen = map[string][]string{}
		}
	}
	return a.feedSeen[a.accounts.Current]
}

// keepShownInFeed adds ids to what 推荐 showed the account in use, keeping
// the last feedSeenKeep, and writes all accounts' down; accounts no longer
// kept are dropped.
func (a *app) keepShownInFeed(ids []string) {
	cur := a.accounts.Current
	shown := append(a.shownInFeed(), ids...)
	a.feedSeen[cur] = shown[max(0, len(shown)-feedSeenKeep):]
	for s := range a.feedSeen {
		if s != cur && !a.accounts.Saved(s) {
			delete(a.feedSeen, s)
		}
	}
	file := a.feedSeenFile()
	if file == "" {
		return
	}
	b, _ := json.Marshal(a.feedSeen)
	a.saveInBackground(file, "feed seen", b)
}
