# Multi-Live Hub (MyLive) guide

[Back to README](../../README.en.md) · [简体中文](../mylive.md)

MyLive occupies the Multi-Live mode group (`Cmd+5` on macOS, `Ctrl+5` on Windows / Linux). The desktop workspace combines **Huya Live**, **Douyu Live**, **bilibili Live**, **Douyin Live**, **YouTube Live**, and **Twitch**, with single-pane, grid, and independent secondary-window viewing. Available Twitch HLS streams use the native player and the same picture area and controls as the other platforms.

---

## Capabilities

| Module | Details |
| --- | --- |
| **Pure-Go 4-platform direct streams** | Built-in pure-Go Huya stream resolver and danmaku, pure-Go `goja` Douyu stream extraction and STT danmaku (with commercial CDN preference and TLS compatibility), plus bilibili and Douyin live streams and WebSocket danmaku with no browser tabs needed. |
| **Five layouts, quick swap, and dual-monitor pop-out** | Top bar switches among `1x1` (single), `1x2` (left/right), `2x1` (top/bottom), `1+2` (main + 2 side), and `2x2` (quad-view). Double-click a native playback pane to zoom or enter web fullscreen, swap a secondary pane with `#1` without rebuffering, drag MyLive into the side split pane, or pop it out into an independent window for a second monitor. Twitch uses these same native playback layouts. |
| **Search, follows, and custom groups** | The sidebar manages followed streamers, polls live status every 90 seconds, and pins online rooms at the top. Supports custom groups (such as Esports, Console, Outdoor), searches across all six platforms, and direct room ID or URL playback. Twitch uses public GraphQL for live status and keyword search without sign-in or API credentials. |
| **Per-pane controls and 300% volume gain** | The top bar stays clean with layout and global mute only. Native playback panes have auto-hiding controls (fade after 2.5 seconds), available line/quality switching, contain/cover fit, independent mute, and `0%–300%` volume gain (mouse-wheel adjustable, one-click `100%` reset, with the default `-6 dB` attenuation removed). The original four platforms also provide per-cell danmaku toggles, size/opacity controls, a context menu, and a live chat drawer supporting pinned highlighted messages. Twitch controls have the limits listed below. |
| **Floating PiP cycling** | Native playback panes support picture-in-picture, with the scroll wheel or `Up` / `Down` cycling through currently playing streams, including Twitch. |
| **Platform sign-in and session reuse** | Public streams play without sign-in. For highest-bitrate sources or room chat, MyLive supports direct native Huya QR login, Douyu QR or cookie login, and automatic reuse of local bilibili and Douyin sessions. |
| **YouTube / Twitch** | YouTube reuses the existing YouTube service, overseas proxy, and sign-in session, with native playback for public HLS streams. Twitch uses upstream public GraphQL and HLS resolution, anonymous read-only chat, and AI subtitles. Both support follows, grids, cross-mode split panes, and independent secondary windows. |

---

## Desktop YouTube Live

The YouTube Live integration in this section is a local extension for desktop MyLive. It is not available to Android TV, TV live APIs, or IPTV.

After YouTube sign-in, MyLive automatically loads live broadcasts from the current account's subscriptions into the sidebar as account follows. It refreshes every 90 seconds, or immediately when you select Refresh. These rows do not overwrite local follows; channels followed locally appear only once. With the YouTube filter selected, the empty state distinguishes loading, a failed request, and no subscriptions currently live. Check your overseas proxy or sign in again as prompted if loading fails. Signing out clears the account's temporary list while preserving local follows.

Paste a YouTube channel link (`youtube.com/@handle` or `youtube.com/channel/UC…`), a broadcast link (`youtube.com/watch?v=VIDEO_ID`, `youtube.com/live/VIDEO_ID`, or `youtu.be/VIDEO_ID`), or enter `yt:@handle`, `youtube:CHANNEL_ID`, or `yt:VIDEO_ID` in the sidebar. Keyword search lists broadcasts that are currently live.

Follows are stored by stable **channel ID**, and channel status is checked every 90 seconds. Opening a specific broadcast link or search result preserves that broadcast's **VideoID**. If a channel runs several streams at once, dragging the selected broadcast into a grid, opening it in a secondary window, or copying its watch link keeps the selected broadcast.

Broadcasts with usable HLS play in the native player. SABR-only broadcasts can also play natively with H.264 + AAC, including grids and independent secondary windows. Windows converts incoming media fragments into a local live playlist without requiring a separate FFmpeg installation. YouTube live requests, media, and covers reuse the existing overseas proxy configuration.

For broadcasts with compatible SABR formats, use the quality menu at the top right of the picture to select an available H.264 format, such as 1080p, 720p, or 480p. High-frame-rate formats appear as labels such as 1080p60. Switching reconnects the selected format and may briefly buffer. Auto keeps the default selection up to 1080p; if a previously selected format is no longer available, the menu returns to Auto.

YouTube supports read-only live chat. Public chat messages appear in the interaction panel and can scroll over the picture when the global danmaku switch is on. Each receiver follows the exact video being watched, including separate broadcasts from the same channel; quality changes keep chat connected. Requests use the overseas proxy and follow the server's polling interval. Temporary network failures receive limited retries, and unavailable chats or exhausted retries show a terminal status. Use the picture's reconnect action to retry both playback and chat. To send YouTube messages, select **Watch in browser**.

If the watch page asks you to sign in, MyLive tries to retrieve playback details with your existing YouTube device authorization and the watch page's current playback timestamp. A green dot means the app has an authorized account. Individual streams may still require verification. After signing in, select **Retry link** below the input field. If playback remains restricted or no supported audio/video formats are available, select **Watch in browser**. Your browser uses its own sign-in session.

MyLive's account dialog includes the four Chinese platforms and YouTube, for five platforms in total. Select YouTube to view the account name and session shared with YouTube mode, or open the existing browser authorization / QR login flow while staying in MyLive. Signing out of YouTube affects both modes. Twitch requires no sign-in and is not included in the account count.

## Twitch

Paste `https://www.twitch.tv/CHANNEL` or enter `twitch:CHANNEL` to follow and open a channel. Twitch uses the upstream implementation without sign-in: public GraphQL provides channel details, live status, and keyword search, while Usher supplies HLS qualities for the native player. No API credentials are required.

Twitch supports grids, cross-mode split panes, independent secondary windows, native PiP, and PiP cycling. The shared controls offer the qualities actually provided by the channel, contain / cover fit, pause, and reconnect. Reconnect if HLS playback fails. If sign-in, subscription, or regional permissions restrict playback, you can open the channel page yourself in a browser.

| Capability | Twitch support |
| --- | --- |
| Viewing and follows | Channels can be added and opened without sign-in or API credentials; actual playback still depends on site and network availability. |
| Live status and keyword search | Uses public GraphQL with no extra configuration. |
| Shared controls and quality | Uses the same native controls as other platforms, with available channel qualities, pause, reconnect, contain / cover fit, and fullscreen. |
| Volume and mute | Supports global mute, per-pane mute, solo audio, and `0%–300%` volume gain. |
| PiP and splits | Supports native PiP, PiP cycling, grids, cross-mode split panes, and independent secondary windows. |
| Chat | Receives public chat over anonymous IRC and displays it read-only in the application. Sending messages and signed-in chat permissions are not supported. |
| Subtitles | Supports existing AI subtitles and translation; configure recognition and translation services in the global AI subtitle settings. |

> [!NOTE]
> Twitch and YouTube include read-only live chat. Use the official page in a browser to send messages or use other interactions requiring sign-in.

> [!IMPORTANT]
> Native YouTube HLS availability depends on the channel and the site's response. A site connectivity check is not a live playback verification. Use the browser entry when HLS is unavailable or sign-in or playback restrictions apply.

---

## MyLive shortcuts

| Action | Default shortcut |
| --- | --- |
| Solo audio on pane 1 / 2 / 3 / 4 (mutes other panes; press again to restore) | `1` / `2` / `3` / `4` |
| Mute or unmute active pane | `M` |
| Reconnect active pane stream | `R` |
| Cycle active pane focus | `Tab` |
| Refresh live status for all followed streamers | `F5` |

> [!NOTE]
> MyLive subscriptions and platform cookies save locally in `live-follows.json`, `huya-cookies.json`, and `douyu-cookies.json`. Android TV also includes MyLive mode and accepts room IDs or URLs via the phone scan helper.
