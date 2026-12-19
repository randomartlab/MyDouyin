# MyDouyin Design Invariants

Hard engineering rules for automated agents and PR reviewers. Violations block auto-merge or fail `go test -short . ./internal/...`.

## 1. Two Release & Maintenance Tracks

- **Desktop track**: version in `mygo.json`, Git tags `v0.3.x`, desktop UI/app code in `internal/app` (plus shared Go packages).
- **Mobile track**: version in `mobile-version.txt`, Git tags `mobile-v0.4.x`, shared core and clients in `internal/core`, `tv/android/`, and `ios/`.
- Keep the two tracks separate in triage, release notes, version bumps, and post-release issue closing (`scripts/ops/close-fixed.sh <desktop|mobile> <version>`). Never close mobile issues on a desktop release or vice versa.

## 2. Mobile Co-Maintenance & Contract Sync

- Any fix touching `internal/core` or shared mobile UX must be checked against **both** Android (`tv/android/`) and iOS (`ios/`).
- Whenever Go wire types or bridge payloads in `internal/core` change, regenerate `internal/core/testdata/contract_fixtures.json` and update Android/iOS models and contract tests together:
  ```bash
  go test ./internal/core -run TestContractFixturesInSync -update-contract
  ```
- Do not modify `internal/core/testdata/contract_fixtures.json` by hand without matching Go wire struct changes.

## 3. Native Playback & No Bundled FFmpeg

- Never commit FFmpeg executables or DLLs (`ffmpeg*`, `ffprobe*`, `avcodec*`, `avformat*`, `avutil*`, `avfilter*`, `swresample*`, `swscale*`). Enforced by `TestNoBundledFFmpegBinaries` and `scripts/ops/diff-guard.sh`.
- Windows playback stays on native Media Foundation. Changes under `internal/media/` or `internal/netproxy/` are high-risk and require human review.

## 4. Desktop Tray & Window Semantics

- **Minimize-to-tray (`#802`, `#785`)**:
  - On Windows, minimizing to tray must hide the taskbar entry and reconcile external tray restores while keeping streams opened while away paused.
  - Minimizing to tray follows the `切走窗口时` setting (`自动暂停` pauses and resumes on return; `自动小窗播放` opens PiP and falls back to tray if nothing is playable; `不处理` keeps tray pause; `缩到托盘时继续播放` overrides all three).
- **Close-to-tray (`#785`)**:
  - Closing to tray always stays paused, never opens PiP, and must **not** auto-resume on window blur/refocus.

## 5. Test Integrity & Isolation

- Never delete, skip, or weaken existing test assertions (`*_test.go`, `*Test.kt`, `*Tests.swift`, `scripts/test-*.sh`, `scripts/ops/test-*.sh`) to make a fix pass. Removing existing test code lines triggers `modified_existing_test` in `scripts/ops/diff-guard.sh` (exit `2`).
- Every bug fix must add behavior-level regression tests covering the user-visible failure mode.
- Isolate temporary files and caches in tests: use `t.TempDir()` in Go tests and `$TMPDIR` in shell scripts; never write to `~/Library/Caches` (enforced by `TestTestsIsolateTempAndCacheDirs`).

## 6. i18n Domain Split & Key Uniqueness

- Add desktop English strings in the matching domain-split `internal/app/i18n_en_*.go` file (`core`, `douyin`, `bili`, `hongguo`, `fanqie`, `live`, `tvbox`, `youtube`, `renren`, `settings`, `media`).
- Never duplicate keys across `internal/app/i18n_en_*.go` — `mergeEnText` panics at package init on duplicates.
- Verify string coverage with `go test ./internal/app -run TestEnglishHasEveryString`.

## 7. Automated Ops Workspace Isolation & Guardrails

- Automated maintenance workers run exclusively in worktrees under `/Users/marg/A/MyDouyin.bot` cut from `origin/main` and **never** touch `/Users/marg/A/MyDouyin`.
- Issue lifecycle labels:
  - Claim active work with `bot:working` (skipped by `scripts/ops/triage-candidates.sh`).
  - Mark fixes merged to `main` and awaiting release with `fixed-in-main`; close only after the matching track release ships via `scripts/ops/close-fixed.sh`.
  - `.github/workflows/issue-triage.yml` must preserve `bot:working` and `fixed-in-main` on every issue edit.
- Before auto-merging any bot fix branch, run `scripts/ops/diff-guard.sh` and `go test -short . ./internal/...`. Any exit code `2` from `diff-guard.sh` (modified existing tests, high-risk paths, oversized diff, or forbidden files) must route to the owner's human review digest instead of auto-pushing.
