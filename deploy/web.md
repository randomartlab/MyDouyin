# 在 NAS 或 Linux 上部署 MyDouyin Web

| 使用场景 | 服务与模板 | 默认端口 |
| --- | --- | --- |
| 手机、平板、电脑浏览器直接看片和阅读 | `mydouyin-web` · [docker-compose.web.yml](../docker-compose.web.yml) | `8080/tcp` |
| 为 Android TV 等设备提供配对、同步与 T3 引擎 | [mydouyin-companion](README.md) · [docker-compose.yml](../docker-compose.yml) | `43220/tcp` 配对，`43221/tcp` 管理，`43219/udp` 发现 |

Web 版独立运行。所有连接到同一实例的浏览器共用平台账号、配置和观看历史，手机暂停视频后可在电脑上打开「历史」续播。多人独立使用时，请为每个实例分配不同的端口和数据卷。

## 启动

1. 安装 Docker 与 Compose v2，将 [docker-compose.web.yml](../docker-compose.web.yml) 保存到一个独立目录，在该目录运行以下命令。镜像支持 `linux/amd64` 与 `linux/arm64`。国内拉取困难时可按模板注释改用南大镜像。首次发布前可按下文从源码构建。
2. 先在部署环境中设置强口令 `MYDOUYIN_WEB_PASSWORD`，例如在 NAS 的容器管理界面填写。也可在 Compose 文件同目录使用权限为 `0600` 的私有 `.env` 文件，勿将它提交到仓库。**监听地址不是本机回环（如容器内的 `0.0.0.0:8080`）而口令为空时，服务拒绝启动。** 已由反向代理统一鉴权时，可设 `MYDOUYIN_WEB_ALLOW_NO_PASSWORD=1` 放行；此时所有能访问端口的人都能使用平台账号、读取历史、添加片源及修改网络设置，且 Web 中的伴侣配对与同步保持关闭。

```sh
docker compose -f docker-compose.web.yml up -d
docker compose -f docker-compose.web.yml ps
curl -fsS http://127.0.0.1:8080/healthz
```

3. 在浏览器打开 `http://<NAS_IP>:8080/`。按提示输入访问口令，然后在「账号」按平台选择扫码或导入 Cookie。在「设置 → TVBox 订阅」可添加可信影视订阅或 M3U 直播列表。在「影视」切换发现、片库、网盘和直播频道。

仅在可信网络内使用。请勿将此端口直接转发至公网。HTTP 没有传输加密，跨网络访问建议通过 VPN 或 HTTPS 反向代理。反代应使用独立域名的根路径，保留原始 `Host`（含非默认端口）、`Range` 和 WebSocket 升级头，覆盖 `X-Forwarded-Proto` 为实际协议，关闭媒体响应缓冲及敏感请求日志。同机反代可将端口映射改为 `127.0.0.1:8080:8080/tcp`。

## 配置与数据

| 环境变量 | 默认值 | 用途 |
| --- | --- | --- |
| `MYDOUYIN_WEB_ADDR` | `0.0.0.0:8080` | 容器监听地址。只需调整对外端口时，改 Compose 映射左侧，例如 `8090:8080/tcp` |
| `MYDOUYIN_WEB_PASSWORD` | 空 | Web 访问口令，监听非回环地址时必填。会话 Cookie 设有 HttpOnly 和 SameSite=Lax，最长 30 天，退出或服务重启后失效 |
| `MYDOUYIN_WEB_ALLOW_NO_PASSWORD` | 空 | 设为 `1` 时允许在非回环地址无口令运行，仅用于已有反代鉴权的部署。无口令时 Web 不能配对或同步伴侣 |
| `MYDOUYIN_DATA_DIR` | `/data` | 平台登录、历史、配置与缓存。修改路径时同步调整卷挂载 |
| `MYDOUYIN_PROXY` | 空 | 服务器默认代理，可用 HTTP、HTTPS、SOCKS5 或 SOCKS5H。网页「设置」的自定义代理优先。容器中的 `127.0.0.1` 指容器自身 |
| `MYDOUYIN_WEB_TRANSCODE_H264` | `auto` | 浏览器解不了 HEVC（H.265）时由 NAS 用 ffmpeg 转成 H.264。`auto` 只在浏览器不支持 HEVC 或播放 1 秒仍无画面时转，`force` 转所有 HEVC 视频，`off` 关闭（也接受 `1`/`true`、`0`/`false`） |
| `TZ` | `Asia/Shanghai` | 容器时区 |

默认使用命名卷 `web-data`。绑定宿主机目录时，先为服务创建一个空目录并赋予 `10001:10001` 读写权限，再将模板中的 `web-data:/data` 改为该目录对应的挂载。**请勿与伴侣或其他实例共用同一个数据目录**。备份前先停止服务，并妥善保管备份内的平台登录信息。升级时保留数据卷。

```sh
docker compose -f docker-compose.web.yml pull
docker compose -f docker-compose.web.yml up -d
```

## 账号、同步和能力边界

- WebDAV 用于备份和恢复平台账号。在「设置 → WebDAV 账号同步」填写地址、目录、凭据和加密口令，保存并测试连接。恢复端须使用相同的加密口令。
- 已部署伴侣时，可在「设置 → 客厅伴侣」输入容器可达的 `NAS_IP:43220` 与伴侣管理台显示的 6 位配对码。Docker 桥接网络可能隔离局域网发现，可手动填写。配对会应用伴侣的账号、配置和历史，请只配对可信设备。
- Web 镜像不包含 JRE。需要 TVBox T3 的站点可在[伴侣管理台](README.md)安装并启动引擎后配对使用。请核实来源再导入订阅或执行第三方扩展。
- 无头环境缺少桌面浏览器和 Android WebView 的签名能力。抖音、TikTok、YouTube 等部分内容可能受限。遇到登录、签名或伴侣提示时可更新 Cookie、检查代理或配对具备对应能力的桌面伴侣。Docker 伴侣本身也不提供 `WebEval` 或 `YTPrepare`。
- 静态资源、图标和 [hls.js 1.7.5](../internal/webclient/static/hls.LICENSE.txt) 随二进制分发，启动页面不依赖外部 CDN。平台内容仍需服务器能访问上游。Safari 优先使用原生 HLS，其余支持 MSE 的浏览器使用内嵌 hls.js。视频解码由浏览器负责，遇到设备不支持的编码时请切换画质或线路。播放被浏览器拦截时点击播放按钮。
- 红果短剧只提供 HEVC。Edge 和 Chrome 只用显卡硬件解码 HEVC，显卡或驱动不支持时，即使装了微软「HEVC 视频扩展」也只有声音、没有画面。官方镜像自带 ffmpeg，默认 `MYDOUYIN_WEB_TRANSCODE_H264=auto` 会在这种情况下自动改播 NAS 实时转出的 H.264（最高 720p）。转码占用较多 CPU，同时最多 2 路；转码后的视频从本集开头播放，不能拖动进度。自行构建时可用构建参数 `INSTALL_FFMPEG=0` 省去 ffmpeg，此时页面会提示缺少 ffmpeg。
- 同一实例共享核心播放会话，适合跨设备接续观看。并发打开多路播放时，较早的会话可能被核心回收。

## 从源码构建

在仓库根目录将 [Compose 模板](../docker-compose.web.yml) 的 `image` 行注释掉，启用 `build`、`context`、`dockerfile` 行，按需启用 `GOPROXY` 与 `APT_MIRROR`，再运行以下命令。

```sh
docker compose -f docker-compose.web.yml up -d --build
```

[Dockerfile.web](../Dockerfile.web) 只构建 Web 命令。Go 1.27 将网页资源直接嵌入程序，无需 Node.js。若只需 Linux 静态二进制，可按目标机器修改 `GOARCH`。`mydouyin_web` 标签仅供构建 Linux Web 入口，排除桌面 GStreamer 和系统音频解码器依赖。仓库桌面测试使用默认标签。

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags mydouyin_web -trimpath -ldflags='-s -w' -o mydouyin-web ./cmd/mydouyin-web
```
