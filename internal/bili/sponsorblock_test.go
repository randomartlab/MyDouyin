package bili

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 空降助手 (#278) sends the server only a 4-digit hash prefix, asks for every
// category, and makes one request for the parts of a video asked at once.
func TestSponsorClientQueriesByPrefixOnce(t *testing.T) {
	t.Parallel()
	const bvid = "BV1bY4y1v7Mb"
	var hits atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-release
		var cats, actions []string
		json.Unmarshal([]byte(r.URL.Query().Get("categories")), &cats)
		json.Unmarshal([]byte(r.URL.Query().Get("actionTypes")), &actions)
		if r.URL.Path != "/api/skipSegments/"+SponsorPrefix(bvid) || len(r.URL.Query()) != 2 ||
			!slices.Equal(cats, SponsorCategories) || !slices.Contains(actions, "full") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		io.WriteString(w, `[{"videoID":"BV1other0000","segments":[]},{"videoID":"`+bvid+`","segments":[
			{"UUID":"b","cid":222,"category":"intro","actionType":"skip","segment":[100.5,110]},
			{"UUID":"a","cid":"111","category":"sponsor","segment":[12,34.25]},
			{"UUID":"bad","cid":"111","category":"sponsor","actionType":"skip","segment":[50,40]}]}]`)
	}))
	defer srv.Close()
	c := &SponsorClient{HTTP: srv.Client()}

	var wg sync.WaitGroup
	got := make([][]SponsorSegment, 3)
	errs := make([]error, 3)
	for i := range got {
		wg.Go(func() { got[i], errs[i] = c.Segments(context.Background(), srv.URL+"/", bvid) })
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	want := []SponsorSegment{
		{UUID: "a", CID: 111, Category: "sponsor", Action: "skip", Start: 12 * time.Second, End: 34250 * time.Millisecond},
		{UUID: "b", CID: 222, Category: "intro", Action: "skip", Start: 100500 * time.Millisecond, End: 110 * time.Second},
	}
	for i := range got {
		if errs[i] != nil || !slices.Equal(got[i], want) {
			t.Fatalf("caller %d: %+v, %v", i, got[i], errs[i])
		}
	}
	if _, err := c.Segments(context.Background(), srv.URL+"/api", bvid); err != nil || hits.Load() != 1 {
		t.Fatalf("asked the server %d times, %v", hits.Load(), err)
	}
}

// #926: a protocol 404, JSON or plain, is a video with no segments; a web
// page's 404 (bsbsb.top since it shut down), a mangled answer or a 500 is no
// server, and a hung server gives up with the caller, never holding it.
func TestSponsorClientSegmentsResilience(t *testing.T) {
	t.Parallel()
	const bvid = "BV1bY4y1v7Mb"
	reply := func(status int, ctype, body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", ctype)
			w.WriteHeader(status)
			io.WriteString(w, body)
		}))
	}
	for _, tc := range []struct {
		name    string
		srv     *httptest.Server
		wantErr bool
	}{
		{"404 json", reply(404, "application/json; charset=utf-8", "[]"), false},
		{"404 plain", reply(404, "text/plain; charset=utf-8", "Not Found"), false},
		{"404 html", reply(404, "text/html", "<html><center><h1>404 Not Found</h1></center>nginx</html>"), true},
		{"malformed", reply(200, "application/json", `[{"videoID":`), true},
		{"500", reply(500, "text/plain", "oops"), true},
	} {
		c := &SponsorClient{HTTP: tc.srv.Client()}
		segs, err := c.Segments(context.Background(), tc.srv.URL, bvid)
		cerr := c.Check(context.Background(), tc.srv.URL)
		tc.srv.Close()
		if len(segs) != 0 || (err != nil) != tc.wantErr || (cerr != nil) != tc.wantErr {
			t.Errorf("%s: segments %v, %v; 测试连接 %v", tc.name, segs, err, cerr)
		}
	}

	block := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-block }))
	defer slow.Close()
	defer close(block)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := (&SponsorClient{HTTP: slow.Client()}).Segments(ctx, slow.URL, bvid); err == nil || time.Since(start) > time.Second {
		t.Fatalf("a hung server: %v after %v", err, time.Since(start))
	}
}

// 测试连接 passes on a server with nothing for the prefix (404) and fails on
// a web page.
func TestSponsorClientCheck(t *testing.T) {
	t.Parallel()
	empty := httptest.NewServer(http.NotFoundHandler())
	defer empty.Close()
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "<html>login</html>")
	}))
	defer page.Close()
	c := &SponsorClient{}
	if err := c.Check(context.Background(), empty.URL); err != nil {
		t.Fatalf("a server with no segments: %v", err)
	}
	if err := c.Check(context.Background(), page.URL); err == nil {
		t.Fatal("a web page passed")
	}
	if err := c.Check(context.Background(), "bsb.example.com"); err == nil {
		t.Fatal("an address without http(s) passed")
	}
}
