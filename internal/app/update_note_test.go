package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

func TestUpdateVersionNote(t *testing.T) {
	orig := mygo.App.Version()
	t.Cleanup(func() { mygo.App.SetVersion(orig) })

	mygo.App.SetVersion("")
	if got := updateVersionNote(); !strings.Contains(got, "不能自动更新") {
		t.Fatalf("dev build note = %q", got)
	}
	mygo.App.SetVersion("0.3.25")
	if got := updateVersionNote(); !strings.Contains(got, "发布页手动安装新版") {
		t.Fatalf("fork build note = %q", got)
	}
}
