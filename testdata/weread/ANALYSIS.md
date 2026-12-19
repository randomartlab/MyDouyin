# 微信读书 (com.tencent.weread) v10.2.2 逆向分析

## App API 基址
- App API: `https://i.weread.qq.com` (Retrofit + `@JSONEncoded` JSON body)
- Web API: `https://weread.qq.com/web/*`
- 请求头: `appver`, `basever`, `channelId`, `osver`, `baseapi`, `User-Agent: WeRead/<ver> WRBrand/<brand> ...`

## /guestLogin (匿名设备注册, POST /guestLogin)
```json
{
  "deviceId": "35...",       // generateDeviceIdV3: "35"+各2位(hash%100)+10位UA hash+18位 diffStr hash
  "newDeviceId": "...",      // z10路径用 newDeviceId; z10=false 用 oldDeviceId (同 deviceId)
  "timestamp": 1734352800,   // int 秒
  "random": 123456,          // SecureRandom.nextInt(MAX_VALUE)
  "signature": "64-hex",     // nativeGetSignatures(token, random, timestamp, deviceId)
  "appFirstInstall": 1,
  "virtualChannelId": "4",
  "installId": "31..."       // generateInstallId: "31"+7位(len%10 序列)+8位时间戳+19位随机
}
```
返回 `LoginInfo{vid, accessToken, refreshToken, ...}`。

## 签名算法 (libencrypt.so → weread::GenSignature + RemapString)
1. 256-byte 重映射表 `remap_table.bin` (`.rodata` vaddr 0xd9fc)。`RemapString(s)` = 逐字节 `tbl[b]`。
2. `nativeGetSignatures(String[] arr)`: 每个 Java 字符串 → `RemapString` → vector<string>。
3. `GenSignature` 在 vector **尾部** append 常量 `"5a6f1"` (rodata 0xdafc, 不 remap)。
4. `std::sort(vec)` 无符号字典序 → 拼接 concat。
5. `seed = xor(concat 全部字节) % 11`; 右向轮换 `out[(seed+i)%n] = in[i]`。
6. `h1 = lowercase-hex(SHA256(rotated))`; 对 h1 的 ASCII 重复步骤5 (xor%11, rotate) → SHA256 → 64-hex 小写。

Python 参考实现 `emu_gensig*.py` 已用 Unicorn 模拟 `libencrypt.so` 验证等价（EMU==PY）。

## EPUB 章节解密
- `nativeDecryptKey(vid, bookId, chapterUid)` → AES-128 密钥, AES-128-CBC PKCS7 解密 (`libencrypt.so`, OpenSSL AES_cbc_encrypt)。

## 状态
- `/guestLogin` 实测持续返回 HTTP 499 `{"errcode":-2041}` —— 签名字节级正确但仍被拒，判断为风控/验证码门槛 (`VerifyAccountInterceptor` 需 `wr_ticket`/`wr_randstr` 头) 或 server 端新增校验。建议用真实 App 抓包取得一次性 `wr_vid`/`wr_skey` 或 `accessToken` 后直接调 `/book/*` 端点。
- Web 端 `/web/search/global` 免登录可用; `/web/book/info` 需登录。

## MyDouyin 接入 (2026-12)
- 登录制 builtin mode `weread`（`internal/core/mode_weread.go` + `internal/weread` Go 包）：
  - `ImportAuth`：浏览器 `wr_vid`/`wr_skey` Cookie 导入（`POST /api/v1/auth/weread/import`）
  - Web 端点：`/web/shelf/sync`、`/web/book/info`、`/web/book/chapterInfos` (POST)、`/web/book/chapterContent` (POST)、`/web/book/read` (POST 进度)、`/web/user`
  - App 端点与 GenSignature 已实现备用（`/guestLogin` 被 -2041 风控拦截）
  - TV 端 reader 按 `MediaCard.source` 分流 `/api/v1/fanqie/chapter` 与 `/api/v1/weread/chapter`
- 待验证（需有效登录态）：
  - `chapterContent` EPUB 书籍返回结构（可能需 APP API `/book/download` + AES 解密）
  - `/web/book/read` 进度上报参数
- 接入面（已完成）：
  - core：`ModeWeread` 注册 + `GET /api/v1/weread/chapter` / `POST /api/v1/weread/progress` / `POST /api/v1/auth/weread/import` 路由
  - TV/Android：`Mode.WEREAD` + `mode_weread.xml` 图标；`CoreClient.readChapter/saveReadProgress` 按 `MediaCard.source` 分流 fanqie/weread 字面路由；`AppViewModel` reader 入口分支扩展到 weread
  - 测试：`internal/weread` fake-server 单测（user/shelf/chapterInfos/chapterText）；`internal/core` mode 注册/导入校验单测；契约 fixture 已 regenerate
  - 未做：桌面壳（internal/app）mode 导航——其 per-mode UI（fqApp 定制子系统）需另行评估，core API 已就绪

## Web 正文链路完整逆向 (2026-12-16, 实证打通)

`POST /web/book/chapterContent` 不存在（404）。真实正文走 reader 混淆端点，
由 chunk9 fetchContent + common/utils chunk 的模块 0x65a/0x9c 实现，CDP 抓包
(headless Chrome + wr cookie) + webpack runtime 提取交叉验证，Go 端到端跑通。

### 端点（cs 混淆解码 = base-21 两字符→单字节）
- EPUB：`POST /web/book/chapter/e_0..e_3`（四个碎片并行）
- TXT：`POST /web/book/chapter/t_0..t_1`（两个碎片）

### 请求参数（JSON body）
```
b  = encodeE(bookId)        # 即 reader hash 本身（如 832322d07189b6a783291eb）
c  = encodeE(chapterUid)    # 数字按 9 位切片转 hex 打包
r  = int(random*10000)^2    # 随机数平方
st = 0；e_2（CSS 碎片）用 1
ct = unix 秒
ps = encodeE(ct)            # 时间戳编码；服务端容忍同会话窗口，过期返回 {}
pc = encodeE(ct)            # 同上
sc = 0
s  = rollhash(sortedQuerystring)  # _0x3ad8b0: h1/h2 0x15051505 起，倒序步进2交叉移位异或
```
sortedQuerystring: key 排序后 `k=encodeURIComponent(v)&` 链（_0x519f4d）。

### encodeE（模块 0x9c 'e'）
`md5(input)[:3] + kind + '2' + md5[-2:] + Σ(lenHex+part+'g') + pad(md5 头部至 0x14) + md5(结果)[:3]`
kind '3'=数字（9 位十进制切片→hex），'4'=字符串（charCode hex）。

### 响应与解密（模块 0x65a）
响应裸文本：`MD5(payload)大写hex(32) + 'P' + 乱序base64`
- `chk()`：校验头部 MD5 后剥离
- EPUB：e0+e1+e3 拼接 → dT → XHTML；e2 → dS → CSS
- TXT：t0+t1 拼接 → dT → 纯文本
- `dT/dH/dS` 同算法：去首字符 → 位置对逆序交换还原 → base64 解码
  - 位置生成：尾部 cnt=min(4,ceil(len/10)) 个字符 charCode 二进制串按 base4
    解析拼数字串，滑窗 mod (len-cnt-2) 取最多 10 个位置
  - **注意 min 不是 max**——已用真实捕获字节级验证（testdata/chapter5_*）
- 空 `{}` 响应：未购买章节/会话过期；付费未购章返回 185 字左右的预览文本

### 实证记录
- headless Chrome CDP（`--remote-debugging-port`，需写 ~/Library 权限）注入 cookie
  打开 `weread.qq.com/web/reader/<hash>`，`Network.getResponseBody` 抓全部碎片
- Go `internal/weread`：`webcrypto.go`（encodeE/decodeD/chapterSign/sortedQS/
  csDecode/chkStrip/dtPositions/decryptDT）+ `ChapterReadEncrypted`（epub 四碎片
  并行）+ `ChapterTextWeb`（epub XHTML→段落 / txt 纯文本）
- golden 测试：chapterSign=a6287e40、encodeE、csDecode、decryptDT 字节级一致
- live 验证：章 5《心理账户》11 段正文成功解密；章 53 付费预览 185 字符合预期

### 残留问题
- `/web/user` 需要 `?userVid=`（从 wr_vid cookie 提取）——已修
- 进度上报 `/web/book/read` 的 ps/pc 语义同正文（时间戳编码）
- cookie wr_skey 有效期短（Max-Age 5400s），过期需重新导入
