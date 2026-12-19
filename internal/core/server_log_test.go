package core

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// #864: a refused comment or login has to reach the core's log, which the
// Android diagnostics copy, without the comment it carried.
func TestRefusedWriteIsLoggedWithoutItsBody(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	c := &Core{}
	refuse := c.handle(func(*http.Request) (any, error) {
		return nil, ErrNeedLogin("抖音说没登录：请重新导入 Cookie")
	})
	post := httptest.NewRequest(http.MethodPost, "/api/v1/douyin/comment?token=secret-token", strings.NewReader(`{"text":"私密评论正文"}`))
	refuse(httptest.NewRecorder(), post)
	got := buf.String()
	if !strings.Contains(got, "/api/v1/douyin/comment") || !strings.Contains(got, "抖音说没登录") {
		t.Fatalf("refused POST not logged: %q", got)
	}
	if strings.Contains(got, "私密评论正文") || strings.Contains(got, "secret-token") {
		t.Fatalf("log leaked the request: %q", got)
	}

	buf.Reset()
	refuse(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/douyin/auth", nil))
	if buf.Len() != 0 {
		t.Fatalf("a refused GET was logged: %q", buf.String())
	}
}
