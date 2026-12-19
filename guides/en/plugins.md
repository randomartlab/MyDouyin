# Plugin ecosystem and Dongpian guide

[Back to README](../../README.en.md) · [简体中文](../plugins.md)

Starting in `v0.3.1`, MyDouyin ships a pure-Go TypeScript plugin runtime powered by [`moejs`](https://github.com/MoeForge/moejs) alongside an on-demand **Plugin Market** across desktop, headless companion, and Android TV. Third-party site plugins that you do not install never execute locally and generate zero network traffic.

---

## Plugin Market and management

- **In-app management**: Browse, install, hide, or uninstall third-party plugins from the top-bar brand switcher or **Settings > Plugin Market**.
- **Background update indicator**: Checks installed plugins for updates automatically, shows a red dot indicator in the top bar and settings, and supports one-click **Update all** with clean local replacement.
- **Mode group placement**: Installed plugins register into the content group declared in their manifest (for example, VOD plugins join the Series & Movies group under `Cmd+4` / `Ctrl+4`), integrating with cross-source search, unified global history, and AI subtitles.

---

## Preload the next page on desktop

Set `"homePreload": true` at the top level of the plugin's `manifest.json`. When the user scrolls down to within one viewport of the end of the home feed, the desktop app calls `homeFeed(cursor)` early. Preloading is off by default. The usual automatic loading near the footer still works. Catalog, search and short drama lists are unchanged.

Return `has_more` and `next_cursor` for pagination. To extend a section, reuse its `id`. The app skips repeated cards on subsequent pages using `work_id`, falling back to `id`. If the cursor stays the same or no new cards arrive, automatic loading pauses. Users can still select **Load more** if another page is available. A failed request keeps the list and scroll position. **Retry** requests the same cursor again.

---

## First release: Dongpian plugin

**Dongpian** (`懂片帝`, plugin ID `dongpian`, CLI aliases `dp` / `mydongpian`) is the first site plugin published in the Plugin Market:

- **Fast startup and automatic line fallback**: Quick first-frame playback with inline episode drawer expansion and automatic line switching on failure.
- **Millisecond full danmaku**: Parses full millisecond-precision danmaku timelines and renders them natively over video.
- **Isolated local data**: Saves plugin history and sessions locally (`dongpian-history.json`, `dongpian-session.json`) while syncing titles into global cross-mode history (`hub.json`).
- **Direct links and AI subtitles**: Accepts `dongpian.ai/watch/...` links directly in search and works with desktop AI subtitles.

---

## CLI plugin management

Manage plugins from the terminal using the desktop CLI:

```sh
# List available Plugin Market entries and install status
mydouyin plugin market

# List currently installed plugins
mydouyin plugin list

# Install from Plugin Market, direct URL / GitHub, or local directory
mydouyin plugin install dongpian
mydouyin plugin install <URL-or-local-dir>

# Uninstall a plugin
mydouyin plugin remove dongpian

# Verify manifest, channels, and lifecycle (add --probe to test home feed)
mydouyin plugin verify dongpian --probe

# Jump straight into Dongpian search from CLI
mydouyin dp 凡人修仙传
```
