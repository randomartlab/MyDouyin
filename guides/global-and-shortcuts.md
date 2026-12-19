# 全局功能、快捷键、CLI、数据路径与 FAQ

[返回 README 总览](../README.md) · [English](en/global-and-shortcuts.md)

本页汇总跨模式通用的桌面功能、完整快捷键列表、命令行（CLI）用法、Windows 兼容渲染与诊断信息、Linux 源码构建说明、本机数据路径与常见问题。

---

## 一、六大模式分组与统一工作台

MyDouyin 将十种内置模式按内容形态归并为六大分类组（已安装插件按清单归入对应组），按 `⌘1` 到 `⌘6`（macOS）或 `Ctrl+1` 到 `Ctrl+6`（Windows / Linux）进入分组，在分组内再次按下同一快捷键即可循环切换组内子模式：

| 快捷键 | 分组 | 包含模式 |
| --- | --- | --- |
| `⌘1` / `Ctrl+1` | 短视频 | 抖音（MyDouyin）、TikTok（MyTikTok） |
| `⌘2` / `Ctrl+2` | 红果短剧 | 红果短剧（MyHongguo） |
| `⌘3` / `Ctrl+3` | 视频社区 | 哔哩哔哩（MyBili）、YouTube（MyYouTube） |
| `⌘4` / `Ctrl+4` | 影视剧集 | 人人视频（MyRenren）、TVBox 影视（MyTV）、影视类插件（如懂片帝） |
| `⌘5` / `Ctrl+5` | 聚合直播 | 聚合直播（MyLive） |
| `⌘6` / `Ctrl+6` | 阅读听书 | 番茄小说（MyFanqie）、喜马拉雅（MyXimalaya） |

- **按需懒加载**：未切入的模式不初始化，零后台网络请求，冷启动不主动读取系统钥匙串。
- **跨平台历史与全局搜索**：左侧悬浮栏顶部提供统一的跨模式 **历史**（`hub.json`），汇总全部模式的观看、阅读与收听记录；任意模式搜索框均共享「最近搜索」与「在所有来源中搜索」。
- **双主题与中英界面**：支持「极净瓷白」浅色主题与「纯黑黑洞」深色主题（浅色全屏 / 网页全屏无四角圆角露白）；「设置」侧栏顶部支持即时切换简体中文与 English 界面。

---

## 二、全局窗口、播放与实用功能

### 同进程分屏与双屏独立副窗口

- **窗口内分屏（`T` 键）**：支持左右或上下分屏，可一边看视频一边在右侧副栏浏览另一模式、看 `MyLive` 多路直播或用 `MyFanqie` 读小说；支持交换主副栏与副栏全屏。
- **弹出独立副窗口**：在分屏栏点击 **弹出独立窗口**，可在**同一进程内**将副栏视频舞台或 `MyLive` 多路网格无损迁出为独立原生窗口，拖至第二块显示器独立缩放、`F11` / `F` / `H` 全屏或置顶，主窗口立即恢复 `100%` 宽度且避免双进程 WebView 互踢掉线。点击 **收回分屏** 平滑迁回主窗口不中断播放。也可通过 CLI 参数 `--new-window [模式]` 或 `--secondary [模式]` 直接唤起。

### 隐身模式、老板键、窗口置顶与托盘省电

- **隐身模式**：抖音 / TikTok、红果、B 站与小窗控制栏提供眼睛图标按钮，亦可在「设置 → 快捷键 → 窗口」绑定全局系统热键。开启后鼠标移出窗口即变为完全透明、点击穿透至底层应用、去除阴影并**自动暂停播放**；鼠标移回原窗口区域自动显形（仅当次运行有效，重启默认关闭）。
- **老板键**：可在「设置 → 快捷键 → 窗口」绑定全局系统热键一键隐藏。
- **窗口置顶与半透明**：点击右上角图钉或按 `⌘⇧T` / `Ctrl+Shift+T` 切换置顶（会话级）；按 `⌘⇧[` / `⌘⇧]`（Windows 为 `Ctrl+Shift+[` / `]`）调节置顶窗口与小窗透明度。
- **小窗方向锁定**：小窗支持「自动 / 竖屏 9:16 / 横屏 16:9」方向锁定，固定后换视频不翻转窗口尺寸，并支持滚轮与快捷键切条 / 切集。
- **托盘与后台 0% GPU 省电**：「设置 → 外观与窗口」支持「最小化窗口时缩到托盘」与「缩到托盘时继续播放」。Windows 窗口不可见满 2 秒自动停止后台视频纹理硬解（GPU 解码占用降至 `0%`），音频与自动连播继续推进，还原窗口即刻对齐画面。

### 响度均衡、全局倍速、AI 字幕与下载管理

- **响度均衡与全局默认倍速**：支持全局开启音频响度均衡；在「设置 → 播放 → 全局倍速」可设为 `2x` 等默认倍速，跨模式与重启均保留（直播保持原速）。
- **全局 AI 字幕**：支持配置本机 `whisper-server` 或 OpenAI 兼容语音转写接口（如 `whisper-large-v3-turbo`、`FunAudioLLM/SenseVoiceSmall`），为无原生字幕的视频自动生成实时字幕并支持双语显示开关。
- **自定义下载位置与 WebDAV 云备份**：「设置 → 通用 → 下载位置」与下载面板支持更改默认保存目录；「设置 → WebDAV 备份」可同步偏好设置、番茄书架 / 书签 / 自定义书源（本机下载路径自动隔离）。

#### 本地 AI 字幕（Windows x64）

在设置的「弹幕与 AI 字幕 → AI 实时字幕接口」将语音识别方式设为「本地模型」，选择 Whisper 模型并点击「下载模型」。也可从播放器的「配置 AI 字幕…」打开设置。选择模型、开启 GPU 或开始播放均不会自动下载文件。已有模型放入「模型下载目录」后，程序会检查文件大小，加载前再校验 SHA-256；已有匹配模型只需下载运行组件。

| 用途 | 模型 | 模型文件大小，约 |
| --- | --- | --- |
| 语音识别 | Whisper Tiny / Base / Small / Medium | 78 MB / 148 MB / 488 MB / 1.53 GB |
| 字幕翻译 | Qwen2.5 0.5B / 1.5B，Q4_K_M | 491 MB / 1.12 GB |

识别与翻译可以独立选择本地模型或 API。要让字幕处理完全离线，将翻译方式设为「本地模型翻译」或「仅转写不翻译」；默认的「内置免费翻译」仍会联网。视频自身的播放请求不受此设置影响。本地识别不会发送音频，也不会复用保存的语音识别 API Key。

「模型下载目录」同时用于查找已有模型和保存新模型，切换或重置目录不会移动、删除原文件。运行组件保存在 `%APPDATA%\Douyin\ai-subtitles\runtime`，与模型目录分开。备份不包含 API Key 或本机模型路径。模型来自 [Whisper GGML 仓库](https://huggingface.co/ggerganov/whisper.cpp)与 [Qwen GGUF 仓库](https://huggingface.co/Qwen)，运行组件来自 [whisper.cpp](https://github.com/ggml-org/whisper.cpp)、[Whisper.net](https://github.com/sandrohanea/whisper.net)和 [llama.cpp](https://github.com/ggml-org/llama.cpp)。下载失败会清理未完成的临时文件，再次点击会复用已校验的完整文件。

「GPU 加速」优先使用 Vulkan 显卡，缺少组件或初始化失败时退回 CPU，并在字幕区域提示。点击模型的下载或修复按钮安装 GPU 组件，再运行「测试配置」检查实际设备。CPU 处理较大模型时可能跟不上播放，字幕会出现延迟；可以选择较小模型或使用 GPU。「模型常驻」保留模型至本次字幕会话结束，以减少重复加载，代价是持续占用内存或显存。关闭 AI 字幕、换视频或退出程序会结束对应会话并释放模型。

这项本地推理暂不支持 Windows ARM64、macOS、Linux 或 Android；桌面端原有 API 字幕方式仍可使用。它按音频片段生成字幕，首次加载和直播均有延迟。遇到停止出字幕，可检查 `%APPDATA%\Douyin\logs\app.log` 中的 `aisub:` 记录，查看每段音频的读取耗时、识别耗时和实际设备；这些记录不包含识别出的正文。

### Windows D3D11 兼容渲染与诊断信息

- **兼容渲染模式**：若 Windows 开启游戏 OSD 覆盖层、RTX HDR 或自动 HDR 导致画面过曝泛白，可在「设置 → 外观与窗口」开启 **兼容渲染模式（禁用 GPU 界面渲染）** 规避注入冲突。
- **一键复制诊断信息**：「设置 → 更新 → 诊断信息 → 复制」会自动输出应用版本、系统与显卡驱动版本、显示器 HDR 状态、已注入叠加层 DLL、进程内存 / 线程 / 句柄 / 协程计数及最近一次播放器错误日志，方便提交 issue。

---

## 三、完整快捷键一览

除带「固定」标记的窗口/系统键外，以下快捷键均可在「设置 → 快捷键」自定义，按 `?` 可随时在应用内呼出速查表。

### 窗口与通用播放

| 操作 | macOS | Windows / Linux |
| --- | --- | --- |
| 切换六大模式分组（同组再按切子模式） | `⌘1` – `⌘6`（固定） | `Ctrl+1` – `Ctrl+6`（固定） |
| 按顺序循环切换可见模式 | `M` | `M` |
| 打开 / 固定 / 退出分屏 | `T` | `T` |
| 切换窗口置顶（主窗口与副窗口均支持） | `⌘⇧T`（固定） | `Ctrl+Shift+T`（固定） |
| 调节置顶窗口与小窗透明度 | `⌘⇧[` / `⌘⇧]`（固定） | `Ctrl+Shift+[` / `]`（固定） |
| 放大 / 缩小 / 还原界面缩放 | `⌘=` / `⌘-` / `⌘0`（固定） | `Ctrl+=` / `Ctrl+-` / `Ctrl+0`（固定） |
| 老板键 / 隐身模式（全局系统热键） | 默认未绑定（设置中自选） | 默认未绑定（设置中自选） |
| 播放 / 暂停 | `Space` | `Space` |
| 上一条 / 下一条视频（或上一集 / 下一集） | `↑` / `↓` 或 `W` / `S`（固定） | `↑` / `↓` 或 `W` / `S`（固定） |
| 后退 / 前进 5 秒（按住 `→` 或 `D` 2 倍速） | `←` / `→` 或 `A` / `D` | `←` / `→` 或 `A` / `D` |
| 清屏 / 系统全屏 / 网页全屏 | `J` / `H` / `Y` | `J` / `H` / `Y` |
| 增大 / 减小音量 | `Shift+=` / `Shift+-` | `Shift+=` / `Shift+-` |
| 加速 / 减速 / 恢复 1 倍速 | `]` / `[` / `\` | `]` / `[` / `\` |
| 顺时针旋转画面 90° / 画面回正 | `R` / `Shift+R` | `R` / `Shift+R` |
| 查看全部快捷键 / 关闭弹窗或返回 | `?` / `Esc` | `?` / `Esc` |
| 评论原图切图 / 缩放 / 还原 | `←` `→` / `+` `-` / `0` | `←` `→` / `+` `-` / `0` |

各模式专属快捷键见对应指南：[抖音 / TikTok](douyin-tiktok.md#抖音--tiktok-常用快捷键)、[红果短剧](hongguo.md#红果专属快捷键)、[哔哩哔哩](bilibili.md#b-站专属快捷键)、[番茄小说](fanqie-ximalaya.md#番茄小说默认阅读快捷键)、[聚合直播](mylive.md#聚合直播专属快捷键)。

---

## 四、桌面命令行（CLI）唤起与后台控播

MyDouyin 支持冷启动参数与单实例转发，可直接切模式搜索、弹出独立副窗口、管理插件或在**不抢窗口焦点**的情况下控制播放。

macOS 终端可先建立软链或别名：

```sh
ln -sf /Applications/MyDouyin.app/Contents/MacOS/MyDouyin /usr/local/bin/mydouyin
```

常用命令：

```sh
# 切模式并搜索（红果支持直接开播，-s 仅搜索，-e 指定第 N 集）
mydouyin hg 龙王赘婿
mydouyin hg --ep 5 龙王赘婿
mydouyin hg -s 龙王赘婿
mydouyin bili BV1xx411c7mD
mydouyin dy <关键词>          # 同理支持 tt / yt / rr / tv / fq / live / xm / dp
mydouyin search 凡人修仙传     # 打开引力场跨平台全局搜索

# 在独立副屏窗口打开指定模式（别名 --secondary）
mydouyin --new-window live
mydouyin --secondary bili

# 后台播放控制（不抢当前应用焦点）
mydouyin toggle | pause | next | prev | mute

# 插件市场管理与版本帮助
mydouyin plugin market | list | install <ID|URL|目录> | remove <ID> | verify [ID|目录]
mydouyin --help
mydouyin --version
```

---

## 五、Linux 从源码编译与运行（实验性）

Linux 适配通过 MyGo（OpenGL）绘制界面、**GStreamer** 硬解视频（自动探测 VA-API / NVDEC）、**WebKitGTK 4.1** 加载按需签名与登录页（无需 Wine / Proton 或 CGo）。

1. 安装依赖（需 **Go 1.27.3+**）：

```sh
# Arch Linux / CachyOS（libayatana-appindicator 用于系统托盘，可选）
sudo pacman -S --needed go gtk3 webkit2gtk-4.1 gstreamer gst-plugins-base gst-plugins-good gst-plugins-bad gst-plugins-ugly gst-libav libayatana-appindicator

# Debian / Ubuntu（需自行确保 Go >= 1.27.3；libayatana-appindicator3-1 用于系统托盘，可选）
sudo apt install libgtk-3-0 libwebkit2gtk-4.1-0 gstreamer1.0-plugins-base gstreamer1.0-plugins-good gstreamer1.0-plugins-bad gstreamer1.0-plugins-ugly gstreamer1.0-libav libayatana-appindicator3-1
```

2. 编译与运行：

```sh
go build -o ./mydouyin-linux .
./mydouyin-linux
```

3. 仅支持 H.264 硬解的老显卡（自动检测之外）可手动强制 H.264：

```sh
MYDOUYIN_PREFER_H264=1 ./mydouyin-linux
```

---

## 六、数据存储路径与常见问题（FAQ）

### 个人配置、会话与记录保存在哪里？

所有个人数据仅保存在本机标准应用配置目录中（macOS 位于 `~/Library/Application Support/`，Windows 位于 `%APPDATA%\` 对应目录），覆盖安装或应用内增量更新均完整保留：

| 目录或文件 | 内容 |
| --- | --- |
| `Douyin/`、`TikTok/`、`mydouyin/` | 核心偏好设置、各模式配置与插件目录 |
| `hub.json` | 跨平台全局观看 / 阅读 / 收听历史 |
| `bilibili-session.json`、`youtube-session.json`、`renren-session.json`（`0600`） | B 站、YouTube、人人视频独立登录会话 |
| `TikTok/cookies.dpapi`（Windows） / `cookies.json`（macOS / Linux `0600`） | TikTok 独立登录会话（Windows 绑定当前用户 DPAPI 加密） |
| `live-follows.json`、`huya-cookies.json`、`douyu-cookies.json` | 聚合直播订阅与虎牙 / 斗鱼会话 |
| `Douyin/ximalaya/` | 喜马拉雅本地订阅、收听历史与登录会话 |
| `Douyin/tvbox/` | `tvbox-state.json`、`tvbox-favorites.json`、`tvbox-history.json` 与可选 `engine/` |
| `Douyin/fanqie/` | `fanqie-shelf.json`、`fanqie-sources.json`（`0600`）、`cache/`（默认 100 MiB）与 `tts-cache/`（默认 200 MiB）；网页账号凭证、Sidecar Token 与 TTS API Key 仅存系统钥匙串 |

### 不登录账号可以使用哪些功能？

- **完全免登录**：红果短剧（本地追剧与续播）、MyTV（添加自有片源后即用，仅个别网盘源需扫码登录对应网盘）。
- **免登录可用公开内容**：番茄小说（直读免费章节、本地书架、缓存与系统离线听书）、聚合直播（观看四平台公开直播）、喜马拉雅（收听公开专辑）、抖音 / B 站 / YouTube / 人人视频（浏览公开推荐、分区、搜索、主页并播放公开视频）。
- **需要登录的场景**：个性化推荐流、云端书架 / 历史 / 收藏同步、评论互动、点赞收藏、发弹幕、B 站 AI 字幕与大会员高码率流、人人视频高清画质、喜马拉雅免费收听时长解锁 VIP 章节。

### macOS 首次打开提示「无法验证开发者」或「已损坏」怎么办？

因应用尚未做 Apple 官方公证，将 `MyDouyin.app` 拖入 `/Applications` 后，在「系统设置 › 隐私与安全性」点击 **仍要打开**，或在终端执行：

```sh
xattr -dr com.apple.quarantine /Applications/MyDouyin.app
```

### Mac 长时间刷视频会把缓存写满硬盘吗？

不会。macOS 上对 AVFoundation 显式启用 `AVURLAssetUsesNoPersistentCacheKey`，仅使用受限内存预读，不会向 `$TMPDIR/MediaCache` 写入整段 MP4；本地封面缓存也带有严格数量上限。

### 可以切换英文界面吗？

可以。打开右上角 **设置**，在左侧栏顶部 **Language · 界面语言** 选择 **English**，全部界面即时切换并持久化保存。
