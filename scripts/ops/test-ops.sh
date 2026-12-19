#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DIFF_GUARD="$SCRIPT_DIR/diff-guard.sh"
TRIAGE="$SCRIPT_DIR/triage-candidates.sh"
CLOSE_FIXED="$SCRIPT_DIR/close-fixed.sh"

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/mydouyin-ops-test.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT

PASS_COUNT=0
FAIL_COUNT=0

pass() {
  PASS_COUNT=$((PASS_COUNT + 1))
  echo "PASS: $1"
}

fail() {
  FAIL_COUNT=$((FAIL_COUNT + 1))
  echo "FAIL: $1" >&2
}

assert_eq() {
  local name="$1" got="$2" want="$3"
  if [[ "$got" == "$want" ]]; then
    pass "$name"
  else
    fail "$name (got='$got', want='$want')"
  fi
}

assert_contains() {
  local name="$1" haystack="$2" needle="$3"
  if [[ "$haystack" == *"$needle"* ]]; then
    pass "$name"
  else
    fail "$name (expected output to contain '$needle')"
  fi
}

assert_not_contains() {
  local name="$1" haystack="$2" needle="$3"
  if [[ "$haystack" != *"$needle"* ]]; then
    pass "$name"
  else
    fail "$name (expected output NOT to contain '$needle')"
  fi
}

# ---------------------------------------------------------------------------
# 1. diff-guard.sh tests
# ---------------------------------------------------------------------------
REPO_DIR="$TMP_DIR/repo"
mkdir -p "$REPO_DIR/internal/dy" "$REPO_DIR/internal/media"
git -C "$REPO_DIR" init -q -b main
git -C "$REPO_DIR" config user.name "Test Bot"
git -C "$REPO_DIR" config user.email "bot@example.com"

cat >"$REPO_DIR/internal/dy/feed.go" <<'EOF'
package dy

func FeedTitle() string {
	return "douyin"
}
EOF

cat >"$REPO_DIR/internal/dy/feed_test.go" <<'EOF'
package dy

import "testing"

func TestFeedTitle(t *testing.T) {
	if got := FeedTitle(); got != "douyin" {
		t.Fatalf("got %q, want douyin", got)
	}
}
EOF

cat >"$REPO_DIR/internal/media/proxy.go" <<'EOF'
package media

func ProxyPort() int { return 0 }
EOF

git -C "$REPO_DIR" add .
git -C "$REPO_DIR" commit -q -m "base"

run_guard() {
  local branch="$1"
  shift
  local out rc=0
  out="$(cd "$REPO_DIR" && "$DIFF_GUARD" --base main --head "$branch" --json "$@")" || rc=$?
  LAST_OUT="$out"
  LAST_RC="$rc"
}

# 1a) Safe single-mode fix with new test file -> exit 0
git -C "$REPO_DIR" checkout -q -b fix/safe-new-test main
cat >"$REPO_DIR/internal/dy/feed.go" <<'EOF'
package dy

func FeedTitle() string {
	return "douyin-v2"
}
EOF
cat >"$REPO_DIR/internal/dy/feed_regression_test.go" <<'EOF'
package dy

import "testing"

func TestFeedRegression(t *testing.T) {
	if FeedTitle() == "" {
		t.Fatal("empty title")
	}
}
EOF
git -C "$REPO_DIR" add .
git -C "$REPO_DIR" commit -q -m "safe fix with new test file"

run_guard "fix/safe-new-test"
assert_eq "diff-guard: safe fix with new test file exits 0" "$LAST_RC" "0"
python3 - "$LAST_OUT" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
assert d["status"] == "pass", d
assert d["reasons"] == [], d
assert d["files"] == 2, d
PY
pass "diff-guard: safe fix with new test file JSON pass"

# 1b) Safe fix adding new test function to existing *_test.go -> exit 0
git -C "$REPO_DIR" checkout -q -b fix/safe-append-test main
cat >>"$REPO_DIR/internal/dy/feed_test.go" <<'EOF'

func TestFeedNonEmpty(t *testing.T) {
	if FeedTitle() == "" {
		t.Fatal("empty")
	}
}
EOF
git -C "$REPO_DIR" add .
git -C "$REPO_DIR" commit -q -m "append test function"

run_guard "fix/safe-append-test"
assert_eq "diff-guard: pure addition in existing *_test.go exits 0" "$LAST_RC" "0"
python3 - "$LAST_OUT" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
assert d["status"] == "pass", d
assert d["reasons"] == [], d
PY
pass "diff-guard: pure addition in existing *_test.go JSON pass"

# 1c) Deleting an assertion line in existing *_test.go -> exit 2 (modified_existing_test)
git -C "$REPO_DIR" checkout -q -b fix/delete-assertion main
cat >"$REPO_DIR/internal/dy/feed_test.go" <<'EOF'
package dy

import "testing"

func TestFeedTitle(t *testing.T) {
	_ = FeedTitle()
}
EOF
git -C "$REPO_DIR" add .
git -C "$REPO_DIR" commit -q -m "remove existing test assertion"

run_guard "fix/delete-assertion"
assert_eq "diff-guard: deleted assertion in *_test.go exits 2" "$LAST_RC" "2"
python3 - "$LAST_OUT" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
assert d["status"] == "needs_human", d
assert "modified_existing_test" in d["reasons"], d
PY
pass "diff-guard: deleted assertion flags modified_existing_test"

# 1d) Touching internal/media/proxy.go -> exit 2 (high_risk_path)
git -C "$REPO_DIR" checkout -q -b fix/media-path main
cat >"$REPO_DIR/internal/media/proxy.go" <<'EOF'
package media

func ProxyPort() int { return 8080 }
EOF
git -C "$REPO_DIR" add .
git -C "$REPO_DIR" commit -q -m "touch media proxy"

run_guard "fix/media-path"
assert_eq "diff-guard: internal/media/proxy.go exits 2" "$LAST_RC" "2"
python3 - "$LAST_OUT" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
assert d["status"] == "needs_human", d
assert "high_risk_path" in d["reasons"], d
PY
pass "diff-guard: internal/media/proxy.go flags high_risk_path"

# 1e) Oversized diff -> exit 2 (oversized_diff)
git -C "$REPO_DIR" checkout -q -b fix/oversized main
{
  echo "package dy"
  echo ""
  echo "var bigList = []int{"
  for i in $(seq 1 30); do
    echo "	$i,"
  done
  echo "}"
} >"$REPO_DIR/internal/dy/big.go"
git -C "$REPO_DIR" add .
git -C "$REPO_DIR" commit -q -m "oversized diff"

run_guard "fix/oversized" --max-lines 20
assert_eq "diff-guard: oversized diff exits 2" "$LAST_RC" "2"
python3 - "$LAST_OUT" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
assert d["status"] == "needs_human", d
assert "oversized_diff" in d["reasons"], d
assert d["lines"] > 20, d
PY
pass "diff-guard: oversized diff flags oversized_diff"

# 1f) Forbidden FFmpeg binary -> exit 2 (forbidden_file)
git -C "$REPO_DIR" checkout -q -b fix/forbidden-ffmpeg main
mkdir -p "$REPO_DIR/bin"
printf 'fake-binary\n' >"$REPO_DIR/bin/ffmpeg.exe"
git -C "$REPO_DIR" add .
git -C "$REPO_DIR" commit -q -m "add ffmpeg binary"

run_guard "fix/forbidden-ffmpeg"
assert_eq "diff-guard: ffmpeg.exe exits 2" "$LAST_RC" "2"
python3 - "$LAST_OUT" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
assert d["status"] == "needs_human", d
assert "forbidden_file" in d["reasons"], d
PY
pass "diff-guard: ffmpeg.exe flags forbidden_file"

# ---------------------------------------------------------------------------
# 2. triage-candidates.sh tests
# ---------------------------------------------------------------------------
EMPTY_ISSUES="$TMP_DIR/issues_empty.json"
cat >"$EMPTY_ISSUES" <<'EOF'
[
  {
    "number": 801,
    "title": "抖音评论区加载慢",
    "body": "repro",
    "labels": [{"name": "bug"}, {"name": "bot:working"}, {"name": "platform:windows"}],
    "createdAt": "2026-12-10T01:00:00Z",
    "updatedAt": "2026-12-11T01:00:00Z",
    "comments": [],
    "author": {"login": "alice"}
  },
  {
    "number": 802,
    "title": "Windows 最小化到托盘",
    "body": "repro",
    "labels": [{"name": "bug"}, {"name": "fixed-in-main"}, {"name": "platform:windows"}],
    "createdAt": "2026-12-10T01:00:00Z",
    "updatedAt": "2026-12-11T01:00:00Z",
    "comments": [],
    "author": {"login": "bob"}
  },
  {
    "number": 803,
    "title": "Android 播放修复",
    "body": "repro",
    "labels": [{"name": "bug"}, {"name": "fixed-in-main"}, {"name": "platform:android"}],
    "createdAt": "2026-12-10T01:00:00Z",
    "updatedAt": "2026-12-11T01:00:00Z",
    "comments": [],
    "author": {"login": "carol"}
  },
  {
    "number": 804,
    "title": "希望新增倍速记忆",
    "body": "feat",
    "labels": [{"name": "enhancement"}, {"name": "lane:feature"}],
    "createdAt": "2026-12-10T01:00:00Z",
    "updatedAt": "2026-12-11T01:00:00Z",
    "comments": [],
    "author": {"login": "dave"}
  },
  {
    "number": 805,
    "title": "播放黑屏无日志",
    "body": "repro",
    "labels": [{"name": "bug"}, {"name": "needs-info"}],
    "createdAt": "2026-12-10T01:00:00Z",
    "updatedAt": "2026-12-11T01:00:00Z",
    "comments": [],
    "author": {"login": "eve"}
  },
  {
    "number": 806,
    "title": "建议增加自定义主题",
    "body": "feat",
    "labels": [{"name": "enhancement"}],
    "createdAt": "2026-12-10T01:00:00Z",
    "updatedAt": "2026-12-11T01:00:00Z",
    "comments": [],
    "author": {"login": "frank"}
  }
]
EOF

PRE_RC=0
PRE_OUT="$("$TRIAGE" --precheck --input "$EMPTY_ISSUES" 2>"$TMP_DIR/pre_empty.err")" || PRE_RC=$?
assert_eq "triage-candidates: --precheck returns exit 2 when no actionable bugs" "$PRE_RC" "2"
assert_eq "triage-candidates: --precheck emits empty stdout on exit 2" "$PRE_OUT" ""

JSON_EMPTY="$("$TRIAGE" --input "$EMPTY_ISSUES" --json)"
python3 - "$JSON_EMPTY" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
assert d["candidate_count"] == 0, d
assert d["fixed_in_main"] == {"desktop": 1, "mobile": 1, "total": 2}, d
assert d["needs_decision"] == 2, d
PY
pass "triage-candidates: empty queue digest counts accurate"

ACTIVE_ISSUES="$TMP_DIR/issues_active.json"
cat >"$ACTIVE_ISSUES" <<'EOF'
[
  {
    "number": 901,
    "title": "抖音搜索结果翻页重复",
    "body": "repro",
    "labels": [{"name": "bug"}, {"name": "platform:windows"}, {"name": "mode:douyin"}, {"name": "lane:isolated-mode"}],
    "createdAt": "2026-12-15T01:00:00Z",
    "updatedAt": "2026-12-15T02:00:00Z",
    "comments": [],
    "author": {"login": "u1"}
  },
  {
    "number": 902,
    "title": "Windows B站播放音画不同步",
    "body": "repro",
    "labels": [{"name": "bug"}, {"name": "platform:windows"}, {"name": "mode:bili"}, {"name": "lane:media-win"}],
    "createdAt": "2026-12-15T01:00:00Z",
    "updatedAt": "2026-12-15T02:00:00Z",
    "comments": [],
    "author": {"login": "u2"}
  },
  {
    "number": 903,
    "title": "安卓端抖音评论区打不开",
    "body": "repro",
    "labels": [{"name": "bug"}, {"name": "platform:android"}, {"name": "mode:douyin"}, {"name": "lane:android-tv"}],
    "createdAt": "2026-12-15T01:00:00Z",
    "updatedAt": "2026-12-15T02:00:00Z",
    "comments": [],
    "author": {"login": "u3"}
  },
  {
    "number": 904,
    "title": "iPhone 16 横屏切竖屏 UI 错位",
    "body": "repro",
    "labels": [{"name": "bug"}, {"name": "platform:ios"}],
    "createdAt": "2026-12-15T01:00:00Z",
    "updatedAt": "2026-12-15T02:00:00Z",
    "comments": [],
    "author": {"login": "u4"}
  },
  {
    "number": 905,
    "title": "TV端快捷键崩溃（未打平台标签）",
    "body": "repro",
    "labels": [{"name": "bug"}, {"name": "enhancement"}],
    "createdAt": "2026-12-15T01:00:00Z",
    "updatedAt": "2026-12-15T02:00:00Z",
    "comments": [],
    "author": {"login": "u5"}
  },
  {
    "number": 906,
    "title": "已修复待发布桌面问题",
    "body": "repro",
    "labels": [{"name": "bug"}, {"name": "fixed-in-main"}, {"name": "platform:macos"}],
    "createdAt": "2026-12-14T01:00:00Z",
    "updatedAt": "2026-12-15T02:00:00Z",
    "comments": [],
    "author": {"login": "u6"}
  },
  {
    "number": 907,
    "title": "旧版问题",
    "body": "repro",
    "labels": [{"name": "bug"}, {"name": "stale-version"}],
    "createdAt": "2026-12-14T01:00:00Z",
    "updatedAt": "2026-12-15T02:00:00Z",
    "comments": [],
    "author": {"login": "u7"}
  }
]
EOF

PRE_ACT_RC=0
PRE_ACT_OUT="$("$TRIAGE" --precheck --input "$ACTIVE_ISSUES")" || PRE_ACT_RC=$?
assert_eq "triage-candidates: --precheck returns exit 0 when actionable bugs exist" "$PRE_ACT_RC" "0"
assert_contains "triage-candidates: summary table includes desktop:mode:douyin" "$PRE_ACT_OUT" "desktop:mode:douyin"
assert_contains "triage-candidates: summary table includes mobile:general" "$PRE_ACT_OUT" "mobile:general"

JSON_ACT="$("$TRIAGE" --input "$ACTIVE_ISSUES" --json)"
python3 - "$JSON_ACT" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
assert d["candidate_count"] == 5, d
by_num = {c["number"]: c for c in d["candidates"]}
assert by_num[901]["track"] == "desktop" and by_num[901]["group"] == "desktop:mode:douyin", by_num[901]
assert by_num[902]["track"] == "desktop" and by_num[902]["group"] == "desktop:lane:media-win", by_num[902]
assert by_num[903]["track"] == "mobile" and by_num[903]["group"] == "mobile:mode:douyin", by_num[903]
assert by_num[904]["track"] == "mobile" and by_num[904]["group"] == "mobile:general", by_num[904]
assert by_num[905]["track"] == "mobile" and by_num[905]["group"] == "mobile:general", by_num[905]
assert 906 not in by_num and 907 not in by_num, by_num
assert d["fixed_in_main"] == {"desktop": 1, "mobile": 0, "total": 1}, d
assert d["needs_decision"] == 0, d
PY
pass "triage-candidates: classification and grouping verified"

# ---------------------------------------------------------------------------
# 3. close-fixed.sh --dry-run tests
# ---------------------------------------------------------------------------
FIXED_ISSUES="$TMP_DIR/issues_fixed.json"
cat >"$FIXED_ISSUES" <<'EOF'
[
  {
    "number": 101,
    "title": "Windows 托盘关闭后不自动恢复播放",
    "state": "OPEN",
    "labels": [{"name": "bug"}, {"name": "fixed-in-main"}, {"name": "platform:windows"}]
  },
  {
    "number": 102,
    "title": "macOS 快捷键冲突",
    "state": "OPEN",
    "labels": [{"name": "bug"}, {"name": "fixed-in-main"}, {"name": "platform:macos"}]
  },
  {
    "number": 103,
    "title": "Android 抖音评论点赞失效",
    "state": "OPEN",
    "labels": [{"name": "bug"}, {"name": "fixed-in-main"}, {"name": "platform:android"}, {"name": "mode:douyin"}]
  },
  {
    "number": 104,
    "title": "iOS 播放页返回黑屏",
    "state": "OPEN",
    "labels": [{"name": "bug"}, {"name": "fixed-in-main"}, {"name": "platform:ios"}]
  },
  {
    "number": 105,
    "title": "TV端焦点丢失",
    "state": "OPEN",
    "labels": [{"name": "bug"}, {"name": "fixed-in-main"}]
  },
  {
    "number": 106,
    "title": "未修复的桌面问题",
    "state": "OPEN",
    "labels": [{"name": "bug"}, {"name": "platform:windows"}]
  },
  {
    "number": 107,
    "title": "跨端共享协议问题",
    "state": "OPEN",
    "labels": [{"name": "bug"}, {"name": "fixed-in-main"}, {"name": "platform:windows"}, {"name": "platform:android"}]
  }
]
EOF

DESKTOP_CLOSE_OUT="$("$CLOSE_FIXED" desktop 0.3.20 --repo margbug01/MyDouyin --dry-run --input "$FIXED_ISSUES")"
assert_contains "close-fixed desktop: release URL uses v0.3.20" "$DESKTOP_CLOSE_OUT" "https://github.com/margbug01/MyDouyin/releases/tag/v0.3.20"
assert_contains "close-fixed desktop: closes #101" "$DESKTOP_CLOSE_OUT" "close #101:"
assert_contains "close-fixed desktop: closes #102" "$DESKTOP_CLOSE_OUT" "close #102:"
assert_not_contains "close-fixed desktop: skips mobile #103" "$DESKTOP_CLOSE_OUT" "close #103:"
assert_not_contains "close-fixed desktop: skips iOS #104" "$DESKTOP_CLOSE_OUT" "close #104:"
assert_not_contains "close-fixed desktop: skips TV title #105" "$DESKTOP_CLOSE_OUT" "close #105:"
assert_not_contains "close-fixed desktop: skips non-fixed #106" "$DESKTOP_CLOSE_OUT" "close #106:"
assert_not_contains "close-fixed desktop: does not auto-close dual-track #107" "$DESKTOP_CLOSE_OUT" "close #107:"
assert_contains "close-fixed desktop: notes dual-track #107" "$DESKTOP_CLOSE_OUT" "skip #107"

MOBILE_CLOSE_OUT="$("$CLOSE_FIXED" mobile 0.4.0 --repo margbug01/MyDouyin --dry-run --input "$FIXED_ISSUES")"
assert_contains "close-fixed mobile: release URL uses mobile-v0.4.0" "$MOBILE_CLOSE_OUT" "https://github.com/margbug01/MyDouyin/releases/tag/mobile-v0.4.0"
assert_contains "close-fixed mobile: closes #103" "$MOBILE_CLOSE_OUT" "close #103:"
assert_contains "close-fixed mobile: closes #104" "$MOBILE_CLOSE_OUT" "close #104:"
assert_contains "close-fixed mobile: closes #105" "$MOBILE_CLOSE_OUT" "close #105:"
assert_not_contains "close-fixed mobile: skips desktop #101" "$MOBILE_CLOSE_OUT" "close #101:"
assert_not_contains "close-fixed mobile: skips desktop #102" "$MOBILE_CLOSE_OUT" "close #102:"
assert_not_contains "close-fixed mobile: skips non-fixed #106" "$MOBILE_CLOSE_OUT" "close #106:"
assert_not_contains "close-fixed mobile: does not auto-close dual-track #107" "$MOBILE_CLOSE_OUT" "close #107:"
assert_contains "close-fixed mobile: notes dual-track #107" "$MOBILE_CLOSE_OUT" "skip #107"

echo ""
echo "Summary: ${PASS_COUNT} passed, ${FAIL_COUNT} failed"
if [[ "$FAIL_COUNT" -ne 0 ]]; then
  exit 1
fi
