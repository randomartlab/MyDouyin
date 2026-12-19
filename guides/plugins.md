# 插件生态与懂片帝（Dongpian）指南

[返回 README 总览](../README.md) · [English](en/plugins.md)

从 `v0.3.1` 起，MyDouyin 在桌面端、无头伴侣服务端与 Android TV 同步引入了纯 Go TypeScript 插件运行时（基于 [`moejs`](https://github.com/MoeForge/moejs)）与按需安装的 **插件市场**。未安装的第三方站点插件不会在本地运行，也不会产生任何网络请求。

---

## 插件市场与按需管理

- **图形界面管理**：在桌面端顶栏品牌切换菜单或「设置 → 插件市场」中可浏览可用插件、一键安装、隐藏或卸载第三方站点插件。
- **后台更新红点与一键升级**：应用自动检查已安装插件的新版本，顶栏与设置页显示更新红点提示，支持一键全部更新并自动覆盖本地旧版。
- **分组归属**：已安装的插件按清单声明自动归入对应内容分组（例如影视类插件归入「影视剧集」分组，按 `⌘4` / `Ctrl+4` 即可切入），并接入统一跨源搜索、跨平台全局历史与 AI 字幕。

---

## 桌面端插件首页预加载

在插件的 `manifest.json` 顶层加入 `"homePreload": true`。用户向下滚动到距首页底部约一屏时，桌面端会提前调用 `homeFeed(cursor)`。默认关闭，未开启的插件仍在页尾附近自动加载。此选项不影响分类、搜索或短剧列表。

返回下一页时设置 `has_more` 和 `next_cursor`。同一分区可沿用原来的 `id`。续页按卡片的 `work_id` 去重，没有时使用 `id`。游标不变或没有新卡片时暂停自动加载。还有下一页时可点「加载更多」。请求失败会保留列表和滚动位置，点「重试」从原游标继续。

---

## 首批上线：懂片帝（Dongpian）插件

**懂片帝**（插件 ID `dongpian`，CLI 别名 `dp` / `mydongpian`）是首批通过插件市场提供的影视站点插件，能力包括：

- **秒开起播与无缝切线**：首屏快速起播，支持播放页行内展开选集与多线路自动切线回退。
- **毫秒级全量弹幕**：支持毫秒级时间轴全量弹幕解析与原生画面叠加渲染。
- **独立历史与会话**：插件观看记录与会话保存在本机配置目录（如 `dongpian-history.json`、`dongpian-session.json`），同步汇入跨平台全局历史（`hub.json`）。
- **直链识别与 AI 字幕**：搜索框可直接粘贴 `dongpian.ai/watch/...` 链接直开播放，并接入桌面全局 AI 字幕管线。

---

## 小红书（MyXHS）插件

**小红书**（插件 ID `xhs`，CLI 别名 `xhs` / `xiaohongshu` / `red`）把小红书 Web 端（`edith.xiaohongshu.com` / `so.xiaohongshu.com`）的完整请求签名栈还原进了 `moejs` 插件，覆盖图文与视频笔记：

- **信息流与频道**：推荐首页 cursor 翻页（含穿搭/美食/美妆/旅行/健身/职场/数码/宠物/直播频道），视频频道走沉浸式 `short_feed` 播单。
- **搜索**：综合/最新/最热/评论最多/收藏最多 排序与全部/视频/图文类型筛选，搜索联想直达。
- **详情**：视频笔记给多码率流（`video.media.stream.h264/h265/av1`，含 `origin_video_key` 兜底）；图文笔记按 `gallery` 图集打开，优先 `ci.xiaohongshu.com` 无水印原图。
- **登录**：原生**扫码登录**（小红书 App 扫一扫 → `qrcode/create`+`status` 轮询 → `web_session` 落盘）与 Cookie 导入双通道；`a1`/`webId` 本地生成、`webSsk`（X25519+AES-256-GCM）激活、`_dsl`/`b1`/`gid` 会话材料在插件内自举。
- **签名栈**：`x-s`（`XYS_`+自定义Base64 信封、MNS 0101/0201/0301 三档）、`x-s-common`、`x-rap-param`（指纹模板+自研 AES S-box+gzip+XOR 信封）、`xy-direction`、XYW_ 回退签名，全部在纯 TypeScript 里实现。

签名算法与常量基线见 `docs/xhs-web-signing-spec.md`（signVersion 4.4.3 / webBuild 6.57.6）。⚠小红书发版后 signVersion/envConst/指纹模板等「易变常量」需要对齐 `reference_profile.json` 重新抓取。

> 人机验证/风控（HTTP 461/471、`{"code":-1}`）时插件提示去浏览器/App 完成验证或改用 Cookie 导入；扫码被风控时请走「手机扫码助手/桌面伴侣」导入登录态。

---

## 命令行管理插件

除了图形界面外，也可以通过桌面 CLI 管理插件市场与本地插件目录：

```sh
# 查看插件市场可用插件列表与安装状态
mydouyin plugin market

# 列出当前已安装的插件
mydouyin plugin list

# 从插件市场、远程直链 / GitHub 或本地目录一键安装插件
mydouyin plugin install xhs
mydouyin plugin install <URL或本地目录>

# 卸载已安装插件
mydouyin plugin remove xhs

# 校验插件清单、频道与生命周期（可选 --probe 探测首页）
mydouyin plugin verify xhs --probe

# 通过 CLI 直接切到小红书并搜索
mydouyin xhs 露营
```
