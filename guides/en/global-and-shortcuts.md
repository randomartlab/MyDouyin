# Global features, shortcuts, CLI, data paths, and FAQ

[Back to README](../../README.en.md) · [简体中文](../global-and-shortcuts.md)

This guide covers shared desktop capabilities, the complete keyboard shortcut reference, CLI commands, Windows compatibility rendering and diagnostics, Linux source builds, local data storage paths, and frequently asked questions.

---

## 1. Six mode groups and unified workspace

MyDouyin organizes its ten built-in modes into six content groups (installed plugins register into their declared group). Press `Cmd+1` through `Cmd+6` (macOS) or `Ctrl+1` through `Ctrl+6` (Windows / Linux) to enter a group; press the same shortcut again to cycle sibling modes inside that group:

| Shortcut | Group | Included modes |
| --- | --- | --- |
| `Cmd+1` / `Ctrl+1` | Short Video | Douyin (`MyDouyin`), TikTok (`MyTikTok`) |
| `Cmd+2` / `Ctrl+2` | Short Dramas | Hongguo Short Dramas (`MyHongguo`) |
| `Cmd+3` / `Ctrl+3` | Video Community | bilibili (`MyBili`), YouTube (`MyYouTube`) |
| `Cmd+4` / `Ctrl+4` | Series & Movies | Renren Video (`MyRenren`), MyTV (`TVBox`), VOD plugins (such as Dongpian) |
| `Cmd+5` / `Ctrl+5` | Multi-Live | Multi-Live Hub (`MyLive`) |
| `Cmd+6` / `Ctrl+6` | Reading & Audio | Fanqie Novel (`MyFanqie`), Ximalaya (`MyXimalaya`) |

- **Lazy initialization**: Modes you do not enter stay uninitialized with zero background traffic and never touch the OS keychain at startup.
- **Unified history and search**: Cross-mode **History** (`hub.json`) at the top of the floating rail merges watch, reading, and listening records across every mode. Every mode's search box shares recent searches and **Search across all sources**.
- **Themes and language**: Switch between Porcelain Light and Pure Black Dark themes (zero white corner bleed in light fullscreen/theater mode) and toggle **简体中文 / English** live at the top of **Settings**.

---

## 2. Global window, playback, and utility features

### Same-process split screen and dual-monitor secondary window

- **In-window split screen (`T`)**: Split left/right or top/bottom to watch a video while browsing another mode, monitoring `MyLive`, or reading in `MyFanqie`. Swap primary/secondary panes or expand the side pane anytime.
- **Independent secondary window**: Click **Pop out window** (`弹出独立窗口`) in the split bar to detach the side video stage or `MyLive` grid into an independent native window **inside the same process**. Drag it to a second monitor, resize freely, pin on top, or toggle `F11` / `F` / `H` fullscreen while the main window returns to `100%` width without multi-process WebView session conflicts. Click **Dock back** (`收回分屏`) to return to split mode without interrupting playback. You can also launch directly via CLI `--new-window [mode]` or `--secondary [mode]`.

### Stealth mode, boss key, always on top, and tray power saving

- **Stealth mode**: Available via the eye icon in Douyin/TikTok, Hongguo, bilibili, and PiP player bars, or bound to a system-wide hotkey under **Settings > Shortcuts > Window**. Moving the pointer outside the window makes it fully transparent, click-through to underlying apps, shadow-free, and **automatically pauses playback**; moving the pointer back restores visibility (session-only, off on next launch).
- **Boss key**: Optional system-wide hotkey under **Settings > Shortcuts > Window** to hide the app immediately.
- **Always on top and opacity**: Toggle pin via the top-right pin icon or `Cmd+Shift+T` / `Ctrl+Shift+T` (works in both main and secondary windows). Adjust pinned or PiP opacity with `Cmd+Shift+[` / `Cmd+Shift+]` (`Ctrl+Shift+[` / `]`).
- **PiP orientation lock**: Lock floating PiP windows to **Auto / Portrait 9:16 / Landscape 16:9** so switching videos never flips window geometry; scroll wheel and navigation keys work inside PiP.
- **Minimize to tray and 0% background GPU decode**: Configure **Minimize to tray** and **Continue playback in tray** under **Settings > Appearance & Window**. On Windows, hidden or minimized windows stop background GPU video texture decoding after 2 seconds (`0%` video decode engine load) while audio and auto-advance continue; restoring the window realigns video immediately.

### Loudness normalization, global speed, AI subtitles, and downloads

- **Loudness normalization and global playback speed**: Normalize volume across streams globally, and set a persistent default speed (for example `2x`) under **Settings > Playback > Global speed** (live streams stay at `1x`).
- **Global AI subtitles**: Connect a local `whisper-server` or OpenAI-compatible transcription API (such as `whisper-large-v3-turbo` or `FunAudioLLM/SenseVoiceSmall`) to generate live captions and optional bilingual subtitles for videos without native captions.
- **Custom download folder and WebDAV backup**: Change the download folder under **Settings > General > Download location** or the download panel; back up settings, Fanqie shelf/bookmarks, and custom sources via **Settings > WebDAV Backup** (machine-specific download paths stay excluded).

#### Local AI subtitles on Windows x64

In settings, open **Danmaku & AI Subtitles > AI live subtitle settings**, select **Local model** for transcription, choose a Whisper model, and click **Download model**. You can also open these settings from the player's **Set up AI subtitles…** action. Selecting a model, enabling GPU acceleration, or starting playback does not download files. To reuse existing weights, place them in the **Model download folder**. The app checks file size and verifies SHA-256 before loading. Matching weights only require a runtime download.

| Task | Model | Approximate model file size |
| --- | --- | --- |
| Transcription | Whisper Tiny / Base / Small / Medium | 78 MB / 148 MB / 488 MB / 1.53 GB |
| Translation | Qwen2.5 0.5B / 1.5B, Q4_K_M | 491 MB / 1.12 GB |

Transcription and translation can each use a local model or an API. For fully offline subtitle processing, select **Local translation** or **Transcribe only, no translation**. The default **Built-in free translation** still uses the network. Video playback requests are separate. Local transcription does not send audio or reuse the saved transcription API key.

The **Model download folder** supplies existing weights and receives new downloads. Changing or resetting it does not move or delete files. Runtime files stay in `%APPDATA%\Douyin\ai-subtitles\runtime`. Settings backups exclude API keys and the machine's model path. Weights come from the [Whisper GGML repository](https://huggingface.co/ggerganov/whisper.cpp) and [Qwen GGUF repositories](https://huggingface.co/Qwen). Runtimes come from [whisper.cpp](https://github.com/ggml-org/whisper.cpp), [Whisper.net](https://github.com/sandrohanea/whisper.net), and [llama.cpp](https://github.com/ggml-org/llama.cpp). Failed downloads remove incomplete temporary files. Retrying reuses verified complete files.

**GPU acceleration** uses a Vulkan device when available. Missing runtime files or initialization failures fall back to CPU and display a warning with the subtitles. Use the model's download or repair button to install GPU components, then run **Test setup** to check the actual device. Larger models on CPU may fall behind playback; choose a smaller model or use GPU acceleration. **Keep models loaded** retains models until the subtitle session ends, reducing repeated loads while occupying RAM or VRAM. Turning off AI subtitles, changing videos, or exiting ends the session and releases its models.

Local inference currently excludes Windows ARM64, macOS, Linux, and Android. The existing desktop API mode remains available. Recognition works in audio chunks, so initial loading and live playback have a delay. If subtitles stop, inspect the `aisub:` entries in `%APPDATA%\Douyin\logs\app.log` for chunk read times, recognition times, and the actual device. These entries do not contain recognized text.

### Windows D3D11 compatibility rendering and diagnostics

- **Compatibility rendering mode**: If Windows game OSD overlays, RTX HDR, or Auto HDR cause blown-out or washed-out video, enable **Compatibility rendering mode (disable GPU UI rendering)** under **Settings > Appearance & Window**.
- **One-click diagnostics**: Click **Settings > Update > Diagnostics > Copy** to export app version, OS and GPU driver versions, display HDR status, injected overlay DLLs, process memory/thread/handle/goroutine counters, and the latest playback error line.

---

## 3. Complete keyboard shortcut reference

All bindings except fixed window/system keys can be customized under **Settings > Shortcuts**. Press `?` in-app anytime to display the shortcut sheet.

### Window and common playback

| Action | macOS | Windows / Linux |
| --- | --- | --- |
| Switch among 6 mode groups (press again to cycle within group) | `Cmd+1` – `Cmd+6` (fixed) | `Ctrl+1` – `Ctrl+6` (fixed) |
| Cycle visible modes in order | `M` | `M` |
| Open, pin, or close split screen | `T` | `T` |
| Toggle Always on Top (main and secondary windows) | `Cmd+Shift+T` (fixed) | `Ctrl+Shift+T` (fixed) |
| Adjust pinned / PiP window opacity | `Cmd+Shift+[` / `Cmd+Shift+]` (fixed) | `Ctrl+Shift+[` / `]` (fixed) |
| Zoom UI in / out / reset | `Cmd+=` / `Cmd+-` / `Cmd+0` (fixed) | `Ctrl+=` / `Ctrl+-` / `Ctrl+0` (fixed) |
| Boss key / Stealth mode (global hotkeys) | Unbound by default | Unbound by default |
| Play or pause | `Space` | `Space` |
| Previous or next video / episode | `Up` / `Down` or `W` / `S` (fixed) | `Up` / `Down` or `W` / `S` (fixed) |
| Seek back / forward 5s (hold `Right` or `D` for 2x speed) | `Left` / `Right` or `A` / `D` | `Left` / `Right` or `A` / `D` |
| Clean screen / fullscreen / theater mode | `J` / `H` / `Y` | `J` / `H` / `Y` |
| Volume up / down | `Shift+=` / `Shift+-` | `Shift+=` / `Shift+-` |
| Speed up / down / reset to 1x | `]` / `[` / `\` | `]` / `[` / `\` |
| Rotate video 90° clockwise / reset rotation | `R` / `Shift+R` | `R` / `Shift+R` |
| Show shortcut list / close dialog or go back | `?` / `Esc` | `?` / `Esc` |
| Comment image viewer prev/next / zoom / reset | `Left` `Right` / `+` `-` / `0` | `Left` `Right` / `+` `-` / `0` |

Mode-specific shortcut tables live in each guide: [Douyin / TikTok](douyin-tiktok.md#douyin-and-tiktok-shortcuts), [Hongguo](hongguo.md#hongguo-shortcuts), [bilibili](bilibili.md#bilibili-shortcuts), [MyFanqie](fanqie-ximalaya.md#myfanqie-default-reader-shortcuts), and [MyLive](mylive.md#mylive-shortcuts).

---

## 4. Desktop CLI and background playback control

MyDouyin accepts cold-start arguments and forwards them to an existing running instance so you can jump to modes, pop out a secondary window, manage plugins, or control playback **without stealing window focus**.

Optional macOS symlink:

```sh
ln -sf /Applications/MyDouyin.app/Contents/MacOS/MyDouyin /usr/local/bin/mydouyin
```

Common commands:

```sh
# Switch mode and search (Hongguo auto-plays; -s searches only; -e picks episode N)
mydouyin hg 龙王赘婿
mydouyin hg --ep 5 龙王赘婿
mydouyin hg -s 龙王赘婿
mydouyin bili BV1xx411c7mD
mydouyin dy <query>          # also supports tt / yt / rr / tv / fq / live / xm / dp
mydouyin search <query>      # open cross-platform global search

# Open a mode directly in the detached secondary window (alias --secondary)
mydouyin --new-window live
mydouyin --secondary bili

# Background playback controls (never steal focus)
mydouyin toggle | pause | next | prev | mute

# Plugin management and version info
mydouyin plugin market | list | install <id|url|dir> | remove <id> | verify [id|dir]
mydouyin --help
mydouyin --version
```

---

## 5. Linux source build (experimental)

Linux builds render UI with MyGo (OpenGL), decode video with **GStreamer** (auto-detecting VA-API / NVDEC hardware decoders), and load on-demand login/signing pages via **WebKitGTK 4.1** with no Wine, Proton, or CGO.

1. Install dependencies (requires **Go 1.27.3+**):

```sh
# Arch Linux / CachyOS (libayatana-appindicator is optional, required for system tray)
sudo pacman -S --needed go gtk3 webkit2gtk-4.1 gstreamer gst-plugins-base gst-plugins-good gst-plugins-bad gst-plugins-ugly gst-libav libayatana-appindicator

# Debian / Ubuntu (ensure Go >= 1.27.3; libayatana-appindicator3-1 is optional, required for system tray)
sudo apt install libgtk-3-0 libwebkit2gtk-4.1-0 gstreamer1.0-plugins-base gstreamer1.0-plugins-good gstreamer1.0-plugins-bad gstreamer1.0-plugins-ugly gstreamer1.0-libav libayatana-appindicator3-1
```

2. Build and run:

```sh
go build -o ./mydouyin-linux .
./mydouyin-linux
```

3. Force H.264 on older GPUs without HEVC/AV1 hardware decode:

```sh
MYDOUYIN_PREFER_H264=1 ./mydouyin-linux
```

---

## 6. Local data paths and FAQ

### Where are sessions, progress, and settings stored?

All personal data stays in standard local OS application config directories (`~/Library/Application Support/` on macOS, `%APPDATA%\` on Windows) and is preserved across manual installs and delta updates:

| Path | Contents |
| --- | --- |
| `Douyin/`, `TikTok/`, `mydouyin/` | Core settings, mode state, and installed plugins |
| `hub.json` | Unified cross-mode watch, reading, and listening history |
| `bilibili-session.json`, `youtube-session.json`, `renren-session.json` (`0600`) | Isolated bilibili, YouTube, and Renren Video sessions |
| `TikTok/cookies.dpapi` (Windows) / `cookies.json` (macOS & Linux `0600`) | Isolated TikTok session (Windows DPAPI encrypted per user) |
| `live-follows.json`, `huya-cookies.json`, `douyu-cookies.json` | MyLive subscriptions and Huya/Douyu sessions |
| `Douyin/ximalaya/` | Ximalaya subscriptions, history, and session |
| `Douyin/tvbox/` | `tvbox-state.json`, `tvbox-favorites.json`, `tvbox-history.json`, and optional `engine/` |
| `Douyin/fanqie/` | `fanqie-shelf.json`, `fanqie-sources.json` (`0600`), `cache/` (default `100 MiB`), and `tts-cache/` (default `200 MiB`); web cookies, Sidecar token, and TTS API key stay strictly in the OS keychain |

### What works without signing in?

- **Zero-account modes**: MyHongguo (local tracking and resume) and MyTV (add your own sources; only certain drive spiders require QR sign-in to that drive).
- **Public access without login**: MyFanqie (free chapters, local shelf, offline cache, offline OS TTS), MyLive (public streams), MyXimalaya (public albums), and MyDouyin / MyBili / MyYouTube / MyRenren (public feeds, categories, search, creator pages, and public playback).
- **Sign-in required for**: Personalized feeds, cloud shelf/history/favorites sync, likes/saves/comments/danmaku posting, bilibili AI subtitles and VIP streams, Renren Video HD streams, and Ximalaya lite listen-time unlocking.

### How do I open MyDouyin on macOS when Gatekeeper blocks it?

Because builds are not Apple-notarized yet, drag **MyDouyin.app** into `/Applications`, click **Open Anyway** under **System Settings > Privacy & Security**, or run:

```sh
xattr -dr com.apple.quarantine /Applications/MyDouyin.app
```

### Does watching videos on macOS fill up disk space?

No. MyDouyin sets `AVURLAssetUsesNoPersistentCacheKey` on macOS AVFoundation playback so streams buffer briefly in RAM instead of writing full MP4 files to `$TMPDIR/MediaCache`, and the local thumbnail cache enforces a strict count cap.

### Can I switch the UI language?

Yes. Open **Settings** (top-right gear) and pick **English** or **简体中文** under **Language · 界面语言** at the top of the sidebar.
