package app

import "testing"

func TestSettingsGitHubHome(t *testing.T) {
	var opened string
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, settingsOpen: true, settingsWasOpen: true, settingsPage: settingsAbout, openExternalURL: func(url string) error { opened = url; return nil }})
	tt := newTester(a)
	tt.Frame()
	if err := tt.Click(tl("GitHub 主页")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if opened != "https://github.com/margbug01/MyDouyin" {
		t.Fatalf("opened %q", opened)
	}
}
