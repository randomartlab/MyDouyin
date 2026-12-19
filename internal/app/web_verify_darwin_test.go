package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// #754, on WebKit: going to a page over a loaded one, the old document stays
// complete, answering scripts, until the new one commits; the web's document
// count says which one answers, so page() does not take the old for the new.
func TestWebWaitsForTheDocumentItLoaded(t *testing.T) {
	if testing.Short() {
		t.Skip("launches a native WKWebView")
	}
	if os.Getenv("MYDOUYIN_WEBKIT_TEST_DIR") == "" {
		dir := t.TempDir()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWebWaitsForTheDocumentItLoaded$", "-test.v")
		cmd.Env = append(os.Environ(), "HOME="+dir, "CFFIXED_USER_HOME="+dir, "MYDOUYIN_WEBKIT_TEST_DIR="+dir)
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/new" {
			time.Sleep(1500 * time.Millisecond) // the next page over a slow line
		}
		fmt.Fprintf(w, `<html><body><script>window.__doc = %q</script></body></html>`, r.URL.Path)
	}))
	defer srv.Close()
	a := &app{posted: make(chan func(), 16)}
	a.web.a = a
	var err error
	mygo.RunOnMain(func() {
		a.win = mygo.NewWindow(mygo.WindowOptions{Hidden: true, Content: ui.View(func(*ui.Context) {})})
		err = a.web.open(srv.URL + "/old")
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mygo.RunOnMain(a.web.destroy)
	p := a.web.v.Page()
	doc := func() any {
		v, _ := p.EvalContext(context.Background(), `return document.readyState === "complete" ? window.__doc : ""`)
		return v
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	waitFor("the first page", func() bool { return doc() == "/old" })

	mygo.RunOnMain(func() { err = a.web.open(srv.URL + "/new") })
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if got := doc(); got != "/old" {
		t.Fatalf("500ms into the load the page answers as %v, want the old document still there", got)
	}
	if a.web.docs.Load() >= a.web.docWant.Load() {
		t.Fatal("the old document counts as the one loaded")
	}
	waitFor("the new page to commit", func() bool { return a.web.docs.Load() >= a.web.docWant.Load() })
	waitFor("the new page", func() bool { return doc() == "/new" })
}
