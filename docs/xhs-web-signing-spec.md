# 小红书 Web 端（edith.xiaohongshu.com）API 签名与接口技术规格书

> 依据：`cv-cat/Spider_XHS` master（2026-10-17 浏览器实测 fixture，webBuild 6.57.6）、`Cloxl/xhshow` master、`ReaJason/xhs`、`JoeanAmier/XHS-Downloader`。
> 两套独立实现（Spider_XHS 的 `mns.js` 与 xhshow 的 `crypto.py`）的 144 字节 XOR 密钥流已逐字节比对一致，算法相互印证。
> 适用版本：signVersion 4.4.3 / webBuild 6.57.6（Chrome 155 UA）。标注「⚠易变」的常量需要在小红书发版后重新抓取对齐。

---

## 0. 总览：一次业务请求的构成

对 `https://edith.xiaohongshu.com{api}` 的每个请求都需要：

| Header | 说明 |
|---|---|
| `x-s` | `XYS_` + 自定义B64(utf8(JSON 签名信封))，见 §1 |
| `x-t` | 毫秒时间戳字符串（在算完 x3 之后再取一次 `Date.now()`） |
| `x-s-common` | 自定义B64(encodeURIComponent→字节(JSON 公共字段))，见 §2 |
| `x-b3-traceid` | 16 字符 `[abcdef0-9]` 随机 |
| `x-xray-traceid` | `hex16((now_ms<<23)|seq++) + hex16(random64)`，见 §3.3 |
| `x-rap-param` | ⚠条件必需：homefeed/feed/search/notes/user_posted/comment/post，见 §4 |
| `xy-direction` | ⚠条件必需：仅 `/api/sns/web/v1/homefeed`、`/api/sns/web/v1/feed`；`= murmur3_32(userId, seed=151488) % 100 + 1` |
| `cookie` | 含 `a1`（必需）、`web_session`（登录态必需）等，见 §5 |
| `content-type` | POST：`application/json;charset=UTF-8` |
| `origin`/`referer` | `https://www.xiaohongshu.com` / `https://www.xiaohongshu.com/` |

请求线上 header 顺序（Chrome 实抓，HTTP/2 下头部顺序参与风控）：

```
POST: referer, x-xray-traceid, x-t, x-b3-traceid, x-s-common, [x-rap-param],
      user-agent, accept, content-type, x-s, accept-encoding, accept-language,
      cookie, origin, priority, sec-fetch-dest, sec-fetch-mode, sec-fetch-site
GET:  同上但无 content-type，x-s 在 accept 之后
```

`xy-direction`（出现时）位于 referer 之前。`sec-ch-ua*` 三件套在业务请求中可选（`include_client_hints=False` 也能过），但导航/安全链需要。

---

## 1. x-s 签名算法（seccore_signv2 → mnsv2）

### 1.1 顶层结构

```
x-s = "XYS_" + b64Custom( encodeUtf8( JSON.stringify(signObj) ) )
```

`signObj`（键序固定）：

| 字段 | 值 | 含义 |
|---|---|---|
| `x0` | `"4.4.3"` | signVersion（⚠易变，同 release.signVersion） |
| `x1` | `"xhs-pc-web"` | appId |
| `x2` | `"Windows"` | 平台 |
| `x3` | `"mns0301_" + …` | MNS 签名负载，见 §1.3 |
| `x4` | `""` / `"string"` / `"object"` | 请求体类型：无 body→`""`；data 是对象→`"object"`；data 是字符串→`"string"` |
| `x5` | hex32 | `md5(api + dataStr)` 的十六进制（仅 xhs-pc-web 有） |
| `x6` | object，可选 | `{appId: encSskSign_b64}`，webSsk 激活后出现，见 §3.4 |
| `x7` | object，可选 | `{appId: encSsk_b64}`，同上 |

- `dataStr`：POST 时为 `JSON.stringify(data)`（JS 规则：`JSON.stringify(obj)`，紧凑、无空格）；GET 或空 body 为 `''`。
- `b64Custom`：标准 Base64 结构，字母表换成
  `ZmserbBoHQtNP+wOcza/LpngG8yJq42KWYj0DSfdikx3VT16IlUAFM97hECvuRX5`（索引 0–63）。实现方式：先标准 base64，再 `str.translate(std→custom)`。
- `encodeUtf8`：等价于 `encodeURIComponent(str)` 后把 `%XX` 还原为字节、字面字符取 charCode（即标准 UTF-8 编码；直接 utf8 编码 JSON 字节即可，JSON 内非 ASCII 已按 JS 默认保留原字符——`JSON.stringify` 不转义 Unicode，所以直接用 utf8(JSON) 等价）。

### 1.2 MD5 输入串（u 与 p）

```
c   = api + dataStr          # api 为「线上 path+query 原文」，GET 须带已拼好的 query
u   = md5_bytes(c)           # 16 字节，x5=hex(u)，并进入 pack
p   = md5_bytes(api)         # 16 字节，仅进 pack 尾部 dsSig
fullLen = utf8_len(c)
```

注意：**GET 的 api 必须是最终线上串** `/api/...?k1=v1&k2=v2`（服务端按此验签），参数顺序与编码方式要和线上发送的完全一致（Spider_XHS 用 `urlencode(doseq=True)` 拼接；xhshow 用 `quote(v, safe=',')`，两者都假定参数已是「发往线上的形式」）。

### 1.3 x3 = MNS 签名（当前三个档位）

```
x3 = tier_prefix + encode( cipher )
tier ∈ {0101, 0201, 0301}   # 由会话阶段决定，见 §1.6
```

#### 1.3.1 明文 pack（所有档位共用，a1=52B 时总长 144 字节）

| 偏移 | 长度 | 内容 |
|---|---|---|
| 0 | 4 | 常量 `[121, 104, 96, 41]`（= `0x79 0x68 0x60 0x29`，"yh`)”魔术头） |
| 4 | 4 | `version`（u32 LE；浏览器每次签名取 `Math.random()*2^32`，记 vKey = version & 0xFF） |
| 8 | 8 | `ts`（u64 LE，毫秒，本次签名时间） |
| 16 | 8 | `loadts`（u64 LE，毫秒；cookie `loadts`，页面加载时间，整个会话固定） |
| 24 | 4 | `seq`（u32 LE，会话内自增请求计数，从 1 开始） |
| 28 | 4 | `envConst`（u32 LE，环境常量，⚠易变，当前值见 §6） |
| 32 | 4 | `fullLen`（u32 LE，`utf8_len(api+dataStr)`） |
| 36 | 8 | `u[0..8]` 每字节 XOR `vKey` |
| 44 | 1+52 | `len(a1)` + `a1` utf8 字节（a1 恒为 52 字节 ASCII） |
| 97 | 1+10 | `len(appId)` + `"xhs-pc-web"`（10 字节） |
| 108 | 16 | envFp = `[1, vKey ^ 115] + envFpTail[14]`（envFpTail ⚠易变，当前值见 §6） |
| 124 | 1+2 | `len(deviceTag)` + `"a3"`（PC 端恒 `"a3"`；DS 程序未就绪阶段为 `"nop"`，见下） |
| 127 | 1+16 | `[16] + dsSig[16]` |

`dsSig`（16 字节）三种来源：
- `deviceTag="nop"`（冷启动、DS 程序未就绪）：`dsSig = md5(api)`。
- PC 正常（deviceTag=`"a3"`）：`dsSig = dsf(le64(ts) ++ md5(api))`，`dsf` 是自研 4-lane ARX 哈希，见 §1.4。
- Creator 端（deviceTag=`"a1"`）：执行服务端下发的 `_dsf` JSVMP 程序，输入同为 `le64(ts) ++ md5(api)`。

#### 1.3.2 加密层（按档位）

- **0301（稳态业务请求，指纹上报完成后）**：
  `cipher[i] = plain[i] ^ KEYSTREAM[i]`，KEYSTREAM 为 2048 字节固定流（前 144 字节与 xhshow `HEX_KEY` 完全一致），encode = 自定义 B64（字母表 `MfgqrsbcyzPQRStuvC7mn501HIJBo2DEFTKdeNOwxWXYZap89+/A4UVLhijkl63G`）。
  输出：`"mns0301_" + b64` 总长 **200** 字符。
- **0201（安全域：`/api/sec/v1/*`、`/api/redcaptcha/*`、`sem_sdk`、登录引导链）**：
  `cipher = XXTEA_encrypt(toWordsLE(plain, includeLength=true), key=utf8("e6483ca2a1eed5e3"), DELTA=0x3C6EF373)`（注意 DELTA 非标准），`fromWordsLE(includeLength=false)` → 148 字节 → 同 0301 的自定义 B64。输出总长 **208**。
  ⚠ 字节码里另有字符串 `"99754106633f94d350db34d548d6091a"` 是诱饵。
- **0101（冷启动内容请求、webprofile 上报前的匿名态）**：
  `cipher[i] = plain[i] ^ MNS0101_KEYSTREAM[i]`（160 字节流，源文件 `mns_0101_keystream.json`），encode = 自定义 Base58（字母表 `NOPQRStuvwxWXYZabcyz012DEFTKLMdefghijkl4563GHIJBC7mnop89+/`，前导零用 `1`）。输出总长 ≈ **200–205**（以实测 gate ≥205 为准）。

### 1.4 `_dsf`：自研 4-lane ARX 哈希（16 字节输出）

输入：`le64(ts) ++ md5(api)`（24 字节）。直接可移植 Go：

```go
func dsf(data []byte) [16]byte {
    rotl := func(x uint32, r uint) uint32 { return x<<r | x>>(32-r) }
    h1 := 0x6d2b79f5 ^ uint32(len(data))
    h2 := 0x1b873593 ^ (uint32(len(data)) << 8)
    h3 := 0x85ebca6b ^ (uint32(len(data)) << 16)
    h4 := 0xc2b2ae35 ^ (uint32(len(data)) << 24)
    for i := 0; i+8 <= len(data); i += 8 {
        w0 := binary.LittleEndian.Uint32(data[i:])
        w1 := binary.LittleEndian.Uint32(data[i+4:])
        h1 = rotl((h1+w0)^h3, 7)
        h2 = rotl((h2^w0)+h4, 11)
        h3 = rotl((h3+w1)^h1, 13)
        h4 = rotl((h4^w1)+h2, 17)
    }
    h1 ^= uint32(len(data)); h2 ^= h1; h3 += h2; h4 ^= h3
    h1 = rotl(h1, 9); h2 = rotl(h2, 13); h3 = rotl(h3, 17); h4 = rotl(h4, 19)
    h1 += h3; h2 ^= h4; h3 += h1; h4 ^= h2
    var out [16]byte
    binary.LittleEndian.PutUint32(out[0:], h1)
    binary.LittleEndian.PutUint32(out[4:], h2)
    binary.LittleEndian.PutUint32(out[8:], h3)
    binary.LittleEndian.PutUint32(out[12:], h4)
    return out
}
```

得到的 `dsSig[i] ^= vKey` 后写入 pack 尾部。

### 1.5 完整伪代码（可直接翻译 Go/JS）

```text
function sign(api, dataStr, ctx):            // ctx = {a1, version, ts, loadts, seq, envConst, envFpTail, tier, webBuild, webSsk?}
    c        = api + dataStr
    u        = md5(c);  p = md5(api)
    vKey     = ctx.version & 0xFF
    pack     = [121,104,96,41] | le32(version) | le64(ts) | le64(loadts)
             | le32(seq) | le32(envConst) | le32(len(c))
             | (u[0..8] ^ vKey)
             | len(a1)+a1 | len(appId)+appId
             | [1, vKey^115] + envFpTail
             | len(tag)+tag | [16] + dsf(le64(ts)+p)^vKey
    cipher   = xor(pack, KEYSTREAM)               // 0301; 0201 走 XXTEA; 0101 换流+B58
    x3       = "mns0301_" + b64_x3(cipher)
    signObj  = {x0:"4.4.3", x1:"xhs-pc-web", x2:"Windows", x3, x4:bodyType, x5:hex(u), x6?, x7?}
    x_s      = "XYS_" + b64_xs(utf8(JSON(signObj)))
    x_t      = str(Date.now())                    // 注意：与 pack.ts 不是同一采样
    x_s_common = b64_xs(utf8(JSON({s0:5,s1:"",x0:"1",x1:"4.4.3",x2:"Windows",
                  x3:"xhs-pc-web",x4:webBuild,x5:a1,x6:"",x7:"",
                  x8:b1或null, x9:crc_variant(x8), x10:signCount,
                  x11:"normal", x12:dsllt+";"+_dsl})))
```

### 1.6 会话阶段 → 档位选择（resolve_mns_tier）

```
if fingerprint_ready (gid 已拿到 / webprofile 上报成功): 一律 "0301"
elif api 含 /api/sec/v1/ 或 /api/redcaptcha/ 或 sem_sdk: "0201"
else: "0101"        # 冷启动内容请求
```

登录引导各步骤有专用 profile（envConst/envFpTail 不同，见 §6 表）。

---

## 2. x-s-common

```
x-s-common = b64XS( encodeUtf8( JSON.stringify(obj) ) )   // 同 x-s 的 XS 字母表
```

字段（当前 4.4.3 版）：

| 字段 | 值 | 含义 |
|---|---|---|
| `s0` | `5` | 平台码（PC web=5） |
| `s1` | `""` | 保留 |
| `x0` | `"1"` | localStorage `b1b1`（首签标记，恒 "1"） |
| `x1` | `"4.4.3"` | signVersion ⚠ |
| `x2` | `"Windows"` | 平台 |
| `x3` | `"xhs-pc-web"` | appId |
| `x4` | `"6.57.6"` | **webBuild** cookie 值 ⚠易变 |
| `x5` | a1 | |
| `x6` | `""` | （旧版曾放 x_t，当前恒空） |
| `x7` | `""` | （旧版曾放 x_s，当前恒空） |
| `x8` | b1 或 `null` | b1 未采集阶段浏览器发 JSON `null`（x9 对字符串 `"null"` 求 CRC）；采集后为 b1 字符串，见 §3.1 |
| `x9` | int32 | `crc_variant(str(x8))`：标准 CRC32 表（poly 0xEDB88320）迭代后 `(-1 ^ c ^ 0xEDB88320)`，输出**有符号 int32** |
| `x10` | number | 本会话签名计数（localStorage `sc`，自增） |
| `x11` | `"normal"` | |
| `x12` | `"<dsllt>;<_dsl>"` | `dsllt` 本地毫秒时间戳（每次 _dsl 刷新时更新，DS_REFRESH=15min）；`_dsl` 为服务端锚点时间戳，获取见 §5.3。冷链阶段为 `"null;<_dsl>"` |

`x9` 参考实现（Go）：

```go
func gens9(s string) int32 {
    var c uint32 = 0xFFFFFFFF
    for _, b := range []byte(s) {
        c = crcTable[(c^uint32(b))&0xFF] ^ (c >> 8)   // crcTable = crc32.IEEETable
    }
    return int32(0xFFFFFFFF ^ c ^ 0xEDB88320)
}
```

（旧版 [ReaJason/xhs] 的 `mrc(x_t + x_s)` 与此同族但输入不同：新版 x9 只对 x8 求值，x6/x7 已置空。）

---

## 3. 其它签名材料

### 3.1 b1（x-s-common.x8）

```
b1 = b64XS( RC4( JSON.stringify(miniFields), key="xhswebmplfbt" ) )
```

- RC4 作用于 JSON 字符串的逐字符 charCode；输出字节直接进自定义 B64。
- `miniFields` 19 个键，固定顺序：
  `x33,x34,x35,x36,x37,x38,x39,x42,x43,x44,x45,x46,x48,x49,x50,x51,x52,x82,x84`
- 本地模板默认值（reference_profile.json）：
  - `x33=x34=x35="0"`，`x36="2"`（frame 数）
  - `x37="0|0|0|0|0|0|0|0|0|1|0|0|1|0|0|0|0|1|1|0|0|0|0|0"`（能力位串）
  - `x38="0|0|1|0|1|0|0|0|0|0|1|0|1|0|1|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0"`
  - `x39="22"`，`x42="3.5.6"`（b1 SDK 版本），`x43="Canvas not supported"`，`x44=str(now)`，`x45="__SEC_CAV__1-1-1-1-1|"`，`x46="false"`，`x48=""`，`x49="{list:[],type:}"`，`x50="131,88,103"`，`x51=x52=""`
  - `x82="1|_BHjFmfUMEtxhI|_AUuXfEG27Xa3x|__XHS_AGENT_V2|__xhsPendingNotePoint25300ReportMap|__xhsReportedNotePoint25300RecordMap|anti_hp_sign_config|__rap_app_id__|__rap_report__|__rap_last_sign_cost__|__rap_last_transform_cost__|__rap_hijack_installed__|__ed1a7dddf7c818e4bd|__hp_xhs_search_input_state__|__h"`（全局名快照，截 300 字符）
  - `x84` 遥测串：`{mt:{to:<timeOrigin>},m:{me:1,mm:15},k:{},p:{ulr:0,ps:1,f:1},st:{h:0,f:1,kr:0},ft:{ae:2.5540932739850417,ak:4.927237887556826,cdr:0.15566784512304102,bf:{ar:1.463768115942029,fr:3.19351939237125},fi:732.2000000476837}}`
- 输出长度 >500 且 %4==0。
- **不生成 b1 时**：`x8=null`、`x9=gens9("null")` 也可用（冷启动合法状态，但登录链的 qr/init 等需要 b1；无 b1 易进风控）。

### 3.2 a1 cookie（本地生成）

```text
a_part = hex(now_ms)[2:]                 # 11-12 位 hex，无 0x
       + random_str(30, "a-z0-9")
       + "5" + "0" + "000"               # schemaID=5, implmen=0, 保留位 000
crc    = crc32_ieee(a_part)  (十进制字符串)
a1     = (a_part + crc)[:52]             # 截断到 52 字符
webId  = md5_hex(a1)
```

浏览器侧对应 `web_session`/登录态由服务端签发，无法本地生成；匿名 `web_session` 由 `/api/sns/web/v1/login/activate` 签发（见 §7.2）。

### 3.3 trace 头

```text
x-b3-traceid  = 16 × "abcdef0123456789"[rand16]
x-xray-traceid: seq 从 rand(0x7fffff) 起、会话内自增 & 0x7fffff
                part1 = hex16((now_ms << 23 | seq) & 0xffffffffffffffff)
                part2 = hex16(rand64)
xy-direction  = murmur3_32(user_id, seed=151488) % 100 + 1   // seed 是初始哈希值
search_id     = base36( (now_ms << 64) + ceil(rand * 0x7ffffffe) )
request_id    = ceil(rand * 0x7ffffffe) + "-" + now_ms
session_id    = uuid4   // v2 搜索
```

### 3.4 webSsk（登录后 x6/x7）

- 握手：`POST /api/sns/web/v1/login/activate` body `{"client_public_key_base64": <X25519 pub 44B64>}` → 响应 `data.session`（匿名 web_session）+ `data.ssk`（60B 加密包 base64）。
- 解密：`shared = X25519(priv, SERVER_PUB)`；`AES-256-GCM(key=shared, nonce=enc[0:12], ct=enc[12:44], tag=enc[44:60])` → 32B ssk → base64 存 `localStorage.webSsk = {"xhs-pc-web":"<44B64>"}`。
- 服务器公钥（App 9.43.1 协议常量，web 端 2026-10-17 实测同钥）：
  `2abd22ca0b02bb78a760935708be24e09bb369843669f235c5bc1cec11fab26f`
  （即 base64 `Kr0iygsCu3inYJNXCL4k4JuzaYQ2afI1xbwc7BH6sm8=`）
- 后续 x-s 生成：
  ```
  nonce = le32(now + rand32)                      // 4B
  encSsk = nonce || sha1(secret || nonce) || secret[32:]   // 4+20+n
  x6 = {appId: b64( sha1(md5_full || encSsk) )}
  x7 = {appId: b64(encSsk)}
  ```

### 3.5 `_dsl` / `dsllt`（x-s-common.x12）

- `_dsl`：`GET https://as.xiaohongshu.com/api/sec/v1/ds?appId=xhs-pc-web`（带 Referer/UA），返回混淆 JS，提取 `function getdss() { return '(\d+)'; }` → 13 位数字串。服务端 max-age=300，缓存 5 分钟；失败沿用旧值。
- 登录链中 `_dsl` 亦可从 `POST /api/sec/v1/scripting {type:"ds"}` 响应 data.data 中提取（同 getdss）。
- `dsllt`：本地 `Date.now()`；seccallback 装完 tiga 后更新；x12 冷启动阶段写 `"null;<_dsl>"`。
- `dsn`（deviceTag）：静态 `"a3"`；DS 未就绪 `"nop"`。

---

## 4. x-rap-param（RAP 白名单接口必需）

需要 `x-rap-param` 的接口（浏览器实抓白名单）：

```
/api/sns/web/v1/homefeed
/api/sns/web/v1/feed
/api/sns/web/v1/search/notes    (v1 旧)
/api/sns/web/v2/search/notes    (v2 当前)
/api/sns/web/v1/user_posted
/api/sns/web/v1/comment/post
```

算法（Spider_XHS `rap.js` + `rap_crypto.js`，2026-07-16 与浏览器逐字节对齐）：

```text
1. payload（≈235B，头部16B明文 + 指纹体 XOR mask）:
   header: [0:2]=0x03e8 || ts(8B BE) || [10:12]=0x03e9 || xxHash32([mask])(4B BE)
   body  : 219B 指纹模板（每次会话采一次可固化复用，模板见
           xhs_pc/js/rap_fingerprint_template.json 的 bodyUnmaskedHex），
           其中 opcode 0x03eb 槽位写入 xxHash32(url + body)（4B BE）
           url = "//edith.xiaohongshu.com" + api（发布类接口用完整 https URL）
   mask  = alphabet36[rand_byte % 36] 的 ASCII 码（'0'-'9','a'-'z'）
2. body 全体 XOR mask
3. gzip 压缩（XHS 自研 deflate；可直接 zlib deflateRaw + 手工 gzip 头：
   1f8b 08 00 mtime(4B LE) 00 03 + deflate + crc32 + isize）
4. alphabet36 随机填充到 16B 边界（不是 PKCS7）
5. xorKey = 16 个 alphabet36 随机字符; body ^= xorKey[i%16]
6. body  = AES128-ECB-SBOX( xored )          // 标准 AES 轮函数但 S-box 为自研表
   encR  = AES128-ECB-SBOX( xorKey )        // 16B
   AES key = utf8("kqI1DTcwKX90ZtAy")        // 固定
   SBOX 表见 §4.1
7. 信封（base64 输出，头 36B + nonce + encR + len + body + 4B）:
   [0]=07 24 01 nonceLen
   [4:8]  = u32BE 1                      // protocolCryptVersion
   [8:12] = u32BE 20                     // keyLength = len(encR)+len(u32BE len)
   [12:16]= u32BE len(bodyEnc)+4
   [16:20]= u32BE xxHash32(env[36:])     // chk16，写完体后回填
   [20:24]= u32BE 0x283d                 // fingerprint 版本
   [24:28]= u32BE encryptTimeMs          // 加密耗时 ms（可给固定小值）
   [28:36]= 0
   [36:]  = nonce(4-6B alphabet36) || u32BE(16)||encR || u32BE(16)||bodyEnc || u32BE(gzipLen)
   最终 x-rap-param = std_b64(env)      // 以 "ByQ" 开头（07 24 01 → ByQB）
```

### 4.1 RAP 自研 AES S-box（256 字节，十进制）

```
[122,1,88,224,80,78,2,121,29,75,83,218,107,72,212,82,237,119,18,33,20,21,236,16,
 24,229,185,241,12,8,252,125,249,205,181,200,230,55,38,135,86,186,184,43,173,
 240,104,247,139,141,211,94,54,77,46,146,49,130,242,41,112,61,45,215,182,64,
 178,67,68,128,120,210,13,73,74,9,99,108,7,58,158,213,6,198,225,98,244,52,36,
 89,169,87,42,0,62,23,44,10,26,66,250,147,190,220,245,179,106,19,232,3,199,
 151,187,115,118,134,227,70,114,71,208,5,76,56,124,31,129,171,117,81,235,243,
 50,116,17,143,132,137,156,113,34,126,157,207,63,145,105,101,60,109,150,162,
 152,153,51,57,154,202,195,159,160,188,228,163,164,84,127,167,168,4,111,93,
 172,183,39,175,176,40,65,174,180,110,11,27,223,142,48,177,254,144,97,96,192,
 203,92,14,239,22,131,234,32,233,201,85,196,69,133,204,30,170,103,138,123,53,
 214,25,216,217,194,219,148,221,28,222,166,255,248,191,91,90,15,231,193,189,
 209,102,197,37,238,140,226,95,136,161,59,165,246,206,149,47,100,35,251,253,
 79,155]
```

AES 轮函数为标准 AES-128（SubBytes/ShiftRows/MixColumns/AddRoundKey，10 轮，Rcon 标准），仅替换 S-box；ECB 逐块。逆 S-box 需自行建表反查。

xxHash32 为标准 xxHash32（seed=0），Go 可用 `cespare/xxhash` 或自实现（prime 常量 `0x9E3779B1,0x85EBCA77,0xC2B2AE3D,0x27D4EB2F,0x165667B1`）。

---

## 5. Cookie / 存储体系

| Cookie/存储 | 来源 | 说明 |
|---|---|---|
| `a1` | 本地生成 §3.2 | 52B，签名必需 |
| `webId` | `md5(a1)` | |
| `abRequestId` | 首次导航 `www.xiaohongshu.com` 的 Set-Cookie | 服务端发，不能伪造 |
| `ets` | `now_ms`（末位为1时+1） | |
| `loadts` | 页面加载毫秒 | 进 mns pack |
| `webBuild` | `6.57.6` ⚠ | x-s-common.x4 |
| `xsecappid` | `xhs-pc-web`（风控验证页为 `fe-login`） | |
| `gid` | webprofile 上报后 Set-Cookie | fingerprint_ready 标志 |
| `websectiga` | seccallback 程序本地执行产出 | 64hex |
| `sec_poison_id` | seccallback 响应 `secPoisonId` | UUID |
| `web_session` | activate（匿名）/ 登录（正式） | HttpOnly，不参与 document.cookie 签名 |
| `acw_tc` | 各 host 边缘 | **按 host 隔离**：edith 的 acw_tc 不发给 as/so |
| `unread` | 响应更新 | URL-encoded JSON |
| `webSsk` | localStorage | `{"xhs-pc-web":"b64(32B)"}`，登录/activate 后得到 |

`document.cookie`（签名输入 cookie）要排除 HttpOnly：`acw_tc, web_session, secure_session, id_token, customer-sso-sid, access-token-creator.xiaohongshu.com, galaxy_creator_session_id`。

**未登录可用性**：`/api/sns/web/v1/feed`（带 xsec_token）在仅匿名激活态（a1+匿名 web_session+gid）下可用；`/api/sns/web/v2/search/notes`、`homefeed`、`comment/page` 实测需要完整登录 `web_session` 或至少走完匿名引导链，裸 cookie 易得 `{"code":-1}` 或 461。

---

## 6. 版本常量（当前抓取值，⚠易变）

| 常量 | 值 | 来源 |
|---|---|---|
| signVersion (x0/x1) | `4.4.3` | Spider_XHS reference_profile, fixtures-20261017 |
| webBuild | `6.57.6`（cookie，另一档 `6.47.2`） | 同上 |
| appId | `xhs-pc-web` | |
| UA | `Chrome/155.0.0.0` Win64 | |
| sec-ch-ua | `"Google Chrome";v="155", "Chromium";v="155", "Not(A:Brand";v="24"` | |
| b1SdkVersion (x42) | `3.5.6` | |
| mns envConst | steady 0301: **1352**；security 0201: **1315**；cold 0101: **1327** | mnsStages |
| mns envFpTail(14B) | steady: `f9 41 67 67 c9 b5 81 63 5e 07 44 fa 84 15`；security: `f8 53 67 67 c9 b5 81 63 5e 07 44 fa 84 15`；cold: `f9 53 67 67 c9 b5 81 63 5e 07 44 fa 84 15` | |
| 登录链 profile | security_initial:0201/1322/f853…；security_callback:0101/1332/f952…；activate:0101/1335/f952…；qrcode_create:0301/1350/f941…；qrcode_poll:0301/1351/f941…；webprofile:0301/1358/f941… | loginMnsProfiles（`f952…`=f9 52 67 67 c9 b5 81 63 5e 07 44 fa 84 15） |
| RAP fingerprint 版本 | `0x283d`（信封字段）；模板 fingerprintVersion `10301` | rap.js |
| RAP AES key | `kqI1DTcwKX90ZtAy` | |
| b1 RC4 key | `xhswebmplfbt` | |
| 0201 XXTEA key | `e6483ca2a1eed5e3`，DELTA `0x3C6EF373` | |
| webprofile DES key | `zbp30y86`（DES-ECB ZeroPadding） | profile.js |
| XYW AES | key `7cc4adla5ay0701v`，IV `4uzjr7mbsibcaldp`（备用签名格式，见 §9） | xhshow |

KEYSTREAM（mns0301，2048B）与 MNS0101_KEYSTREAM（160B）以 base64 形式存于：
`xhs_utils/xhs_core/js/mns_keystreams.json`（len=2048, b64=…以 `caMCJXeTJx3d…` 开头）与 `mns_0101_keystream.json`（length=160）。前 144B 即 xhshow `HEX_KEY`（`71a302257793271ddd273bce…`）。

---

## 7. 关键 API 端点（edith.xiaohongshu.com；搜索走 so.xiaohongshu.com）

### 7.1 内容

| 方法 | 端点 | 说明 |
|---|---|---|
| POST | `/api/sns/web/v1/homefeed` | 首页 feed。body：`{"cursor_score":"","num":40,"refresh_type":1,"note_index":0,"unread_begin_note_id":"","unread_end_note_id":"","unread_note_count":0,"category":"homefeed_recommend","search_key":"","need_num":40,"image_formats":["jpg","webp","avif"],"need_filter_image":false}`；翻页带 `cursor_score`，`refresh_type=3`。需 x-rap-param + xy-direction |
| GET | `/api/sns/web/v1/homefeed/category` | 频道列表（homefeed_recommend / homefeed.fashion_v3 / food_v3 / cosmetics_v3 / movie_and_tv_v3 / career_v3 / love_v3 / household_product_v3 / gaming_v3 / travel_v3 / fitness_v3） |
| POST | `/api/sns/web/v1/feed` | 笔记详情。body：`{"source_note_id":id,"image_formats":["jpg","webp","avif"],"extra":{"need_body_topic":1},"xsec_source":"pc_feed|pc_search|pc_user","xsec_token":tok}` → `data.items[0].note_card`。需 x-rap-param + xy-direction |
| GET | `/api/sns/web/v1/user_posted` | 用户笔记。`?num=30&cursor=&user_id=&image_formats=jpg,webp,avif&xsec_token=&xsec_source=` → `{notes:[],cursor,has_more}`。需 x-rap-param |
| GET | `/api/sns/web/v1/note/like/page` · `/api/sns/web/v2/note/collect/page` | 用户赞过/收藏，同 user_posted 参数 |
| GET | `/api/sns/web/v1/user/otherinfo` | `?target_user_id=` |
| GET | `/api/sns/web/v1/user/selfinfo` · `/api/sns/web/v2/user/me` | 自己信息（v2/me 返回 user_id，供 xy-direction） |
| GET | `/api/sns/web/v2/comment/page` | `?note_id=&cursor=&top_comment_id=&image_formats=jpg,webp,avif&xsec_token=` |
| GET | `/api/sns/web/v2/comment/sub/page` | `?note_id=&root_comment_id=&num=10|30&cursor=&image_formats=&top_comment_id=&xsec_token=` |
| POST | `/api/sns/web/v1/comment/post` | `{note_id,content,target_comment_id?,at_users:[]}` 需 x-rap-param |
| POST | `/api/sns/web/v1/note/like` `{note_oid}` · `/dislike` · `/collect` `{note_id}` · `/uncollect` `{note_ids}` | |
| POST | `/api/sns/web/v1/user/follow` / `unfollow` `{target_user_id}` | |
| POST | `/api/sns/web/v1/note/metrics_report` | 停留时长上报 |
| POST | `/api/sns/web/share/code` `{"share_code":{"id":note_id}}` | 分享码 |
| POST | `/api/sns/web/v2/widgets` `{note_id,scene:"web",mode:1,source:"web_feed",exp_flags:{web_support_related_search:true}}` | |

### 7.2 搜索（so.xiaohongshu.com）

| 方法 | 端点 | 说明 |
|---|---|---|
| POST | `/api/sns/web/v2/search/notes` | `{"keyword","page","page_size":20,"search_id":base36(ms<<64+rand),"sort":"general|time_descending|popularity_descending|comment_descending|collect_descending","note_type":0|1|2,"ext_flags":[],"geo":"","image_formats":["jpg","webp","avif"],"session_id":uuid4}`；可选 `filters[]` |
| POST | `/api/sns/web/v1/search/notes` | 旧版，body 同上去掉 ext_flags/geo/session_id |
| POST | `/api/sns/web/v1/search/usersearch` | `{"search_user_request":{"keyword","search_id","page","page_size":15,"biz_type":"web_search_user","request_id":"rand-ms"}}` |
| POST | `/api/sns/web/v1/search/onebox` | `{keyword,search_id,biz_type,request_id}` 联想/推荐 |
| GET | `/api/sns/web/v1/search/recommend` `?keyword=`（edith 域）| 搜索建议词。实测返回 `code:1000` 成功（非 0），data.sug_items[].text 为词条 |
| GET | `/api/sns/web/v1/search/filter` `?keyword=&search_id=` | |
| GET | `/api/sns/web/v1/search/trending/query` | 热搜 `?source=UserPage&search_type=trend&last_query=&last_query_time=0&word_request_situation=FIRST_ENTER&hint_word=&hint_word_type=&hint_word_request_id=` |
| GET | `/api/sns/web/v1/search/recommend` | 相关搜索推荐 |
| POST | `/api/sns/web/search/history/sync` | `{client_time,ops:[{act:"search",q,ct}]}` |
| GET | `/api/sns/web/v1/dqa/recommend/query?source=diandian` | |

### 7.3 登录（全在 edith；安全引导在 as.xiaohongshu.com）

顺序（QR 登录全链，纯 HTTP 可复现）：

1. `GET https://www.xiaohongshu.com/` → `GET /explore`（收 `abRequestId`，nav headers）
2. 本地生成 `a1`/`webId`/`ets`/`loadts`/`webBuild`/`xsecappid` → Cookie 组
3. `POST as./api/p/pj` `{"callFrom":"xhs-pc-web"}`（蜜罐，无签名头）
4. `POST edith./api/redcaptcha/v2/getconfig` `{}`（0201 security_initial）
5. `GET pages./data/sem_sdk`（0201，仅 x-s/x-t/x-s-common）
6. `POST as./api/sec/v1/scripting` `{"callFrom":"web","callback":"","type":"ds","appId":"xhs-pc-web"}` → data.data 为 JS，提 `getdss()` = `_dsl`
7. `POST as./api/sec/v1/sbtsource` `{"callFrom":"web","appId":"xhs-pc-web"}`
8. `POST as./api/sec/v1/scripting` `{"callFrom":"web","callback":"seccallback"}`（0101 security_callback）→ `data.secPoisonId` + `data.data`（JSVMP 程序）；在最小 JS 环境执行 → `window.seccallback(...)` 返回 `websectiga`（64hex）；置 cookie `websectiga`、`sec_poison_id`，记 dsllt=now
9. `POST edith./api/sns/web/v1/login/activate` `{"client_public_key_base64":X25519_pub}`（0101 activate）→ `data.session`（匿名 web_session）+ `data.ssk` → 解得 webSsk（§3.4）
10. `POST as./api/sec/v1/shield/webprofile` `{"platform":"Windows","sdkVersion":"4.4.3","svn":"2","profileData":"<hex>"}`（0301 webprofile，含 b1）→ Set-Cookie `gid`
    `profileData = hex( DES-ECB-ZeroPadding( base64(JSON(x1..x84 指纹字段)), key="zbp30y86" ) )`，字段表见 reference_profile.json `webProfile.fields`（~80 字段，可固化模板，x44=时间戳、x57=document.cookie、x83=i12 种子数据、x84=遥测）
11. `POST edith./api/sns/web/v1/login/qrcode/create` `{"qr_type":1}`（0301 qrcode_create，**x8=null 无 b1**）→ `{qr_id, code, url}`（url 即二维码内容，形如 `xhsdiscover://…`）
12. 轮询 `POST /api/qrcode/userinfo` `{qrId,code}`（0301 qrcode_poll）→ `data.codeStatus`：0 待扫 / 1 已扫待确认 / 2 通过 / 3 过期
13. codeStatus==2 后 `GET /api/sns/web/v1/login/qrcode/status?qr_id=&code=&client_public_key_base64=`（带空 header `x-login-mode`）→ `data.login_info.{session,ssk}` → 换正式 `web_session`（HttpOnly），解 ssk 存 webSsk
    ⚠ 缺 `client_public_key_base64` 会 471 verifytype 120
14. `GET /api/sns/web/v2/user/me` 验证 `guest==false`

手机号登录：`GET /api/sns/web/v2/login/send_code?phone=&zone=86&type=login` → `GET /api/sns/web/v1/login/check_code?phone&zone&code` → `POST /api/sns/web/v2/login/code {mobile_token,zone,phone,client_public_key_base64}` → `data.session`。

风控扫码验证（461/471）：`POST /api/redcaptcha/v2/qr/init {verifyType,verifyUuid,verifyBiz,sourceSite:"/"}` → rid → 二维码 `https://www.xiaohongshu.com/web-login/qrcode-transfer?rid=..&verifyUuid=..&verifyType=..` → 轮询 `POST /api/redcaptcha/v2/qr/status/query`（+rid）：status 1 INIT / 2 SCAN / 3 CANCEL / 4 CONFIRM / 5 EXPIRE / 6 FAIL。verifyBiz：461=antiSpider、471=antiSpam；init 前需重跑安全引导链（时效校验）。

### 7.4 其它

`GET /api/sns/web/unread_count`；`GET /api/sns/web/v1/you/mentions|likes|connections?num=20&cursor=`；`GET /api/sns/web/v1/config`、`/v1/system/config`、`/global/config`；`GET /api/sns/web/v1/celestial/lt`（带 `c_device_id`）；`POST /api/sns/v1/history/report_web`；`GET /api/im/redmoji/detail`。

---

## 8. 图片 / 视频 URL 规则

### 8.1 图片

- note 中 `image_list[].info_list[].url` / `url_default` / `url_pre` / `trace_id` / `file_id`；`url` 含 `!nd_dft_wlteh_webp_3` 类后缀。
- trace_id 提取：`url.split('/')[-1].split('!')[0]`；若含 `spectrum/` 则保留前缀。
- CDN：`sns-img-{qc,hw,bd,qn}.xhscdn.com`、`sns-webpic-{qc,hw,bd,qn}.xhscdn.com`。
- 无水印/原图：`https://ci.xiaohongshu.com/{token}?imageView2/format/jpeg|webp|png`
  - `notes_pre_post/<img_id>!…` → token = `notes_pre_post/<img_id>`
  - `spectrum` → 取末两段
  - 否则末段 trace_id
- live 图：`image_list[].stream.{h264,h265}[0].masterUrl|backupUrls[0]`。

### 8.2 视频

- `note_card.video.consumer.origin_video_key` → `https://sns-video-{qc,hw,bd,qn}.xhscdn.com/{key}`（原片，无水印）。
- 转码流：`note_card.video.media.stream = {h264:[item], h265:[item], av1:[item]}`，item 含 `master_url`、`backup_urls[]`、`height/width`、`video_bitrate`、`size`、`duration`、`format`（`mp4`）、`avg_bitrate`、`fps`、`codec_type`。选流：按 height/videoBitrate/size 排序取最大，`backup_urls[0]` 优先。
- og 兜底：`GET https://www.xiaohongshu.com/explore/{note_id}`（无需登录，浏览器 UA）抓 `<meta name="og:video" content="…">`。

---

## 9. 频控 / 风控特征

- HTTP `461` / `471`：触发人机验证。响应头 `Verifytype`、`Verifyuuid`。verifytype 124 = App 扫码（QRCodeLite 流程 §7.3）；120 = SSK 缺失型验证。
- `{"code":-1,"success":false,"msg":"…"}` / `{"code":300012}` 等：签名被判定异常（x-s/x-s-common/b1/webSsk 任一环节不对）。
- HTTP `406`：部分数据接口拒绝 `XYS_` 旧格式（~2026-03 起）；xhshow 记录的替代是 `XYW_` 签名：
  `XYW_ + stdB64(JSON{signSvn:"56",signType:"x2",appId:"xhs-pc-web",signVersion:"1",payload:hex})`，`payload = hex( AES-128-CBC(key="7cc4adla5ay0701v", iv="4uzjr7mbsibcaldp", PKCS7) ( base64("x1="+md5("url="+full_uri)+";x2="+envFlags+";x3="+a1+";x4="+ts_ms+";") ) )`，envFlags 默认 `"0|0|0|1|0|0|1|0|0|0|1|0|0|0|0|1|0|0|1"`。（当前 Spider_XHS 仍以 XYS_+mns0301 通过，XYW_ 作为 406 回退路径记录。）
- IP 封禁：body `{"code":-1,"msg":"网络连接异常，请检查网络设置或重启试试"}`/`461 网络状况异常`。
- `{"code":-510,"msg":"笔记状态异常，不可展示"}` / `-523` 私密。
- 频控表现：滑块出现在 Web 端主要是 461+二维码；同 IP 高频先 `success:false code:-1`，再 461。建议：每请求间隔 ≥1s、每会话 seq/x10 自增、dsllt 15min 刷新、websectiga 5min 刷新（TIGA_REFRESH_INTERVAL_MS=300000）。

---

## 10. Go 移植要点

1. 全部为纯算法，无浏览器依赖：`md5/crc32/RC4/自定义B64/自定义B58/XOR 流/XXTEA/xxHash32/AES(换S盒)ECB/AES-CBC/DES-ECB/gzip/X25519/AES-256-GCM` 均可标准库+固定表实现。
2. 必须持久化的会话状态：`seq`（自增）、`signCount`（x10 自增）、`loadts`、`dsllt`、`_dsl`（5min 缓存）、`b1`（可一次生成复用）、`webSsk`、`websectiga`（JSVMP 需要 Node 沙箱或预生成）、Cookie 集（acw_tc 按 host 隔离）。
3. `envConst/envFpTail/signVersion/webBuild` 做成配置项，发版后需重新抓。
4. 风险点：x-rap-param 的 RAP 白名单接口；headless 无 `xy-direction` 时 homefeed/feed 可能被拒（需 user_id，来自 `/api/sns/web/v2/user/me`）。
5. 若不想跑 JSVMP（websectiga / Creator `_dsf`），可用已激活的完整 Cookie 直接进入 0301 稳态：仅需 a1+web_session+gid+loadts+webBuild+_dsl 即可签名全部业务接口。

---

## 11. 参考来源

- https://github.com/cv-cat/Spider_XHS — `xhs_utils/xhs_core/js/{sign,mns,xs_common,b1,websectiga_*}.js`、`xhs_utils/xhs_pc/{params,state,auth,dsl,runtime}.py`、`apis/xhs_pc_apis.py`、`apis/xhs_pc_login_apis.py`、`js/{rap,rap_crypto,aes_encrypt,deflate,profile,web_ssk}.js`、`reference_profile.json`（本规格主要来源）
- https://github.com/Cloxl/xhshow — `src/xhshow/{client,session}.py`、`core/{crypto,common_sign,crc32_encrypt,xyw_crypto,xrap}.py`、`config/config.py`、`utils/{bit_ops,encoder,sharding}.py`（交叉印证 mns pack 与密钥流）
- https://github.com/ReaJason/xhs — `xhs/core.py`、`xhs/help.py`（API 清单、a1/webId、旧版 x-s/x-s-common、CDN 规则）
- https://github.com/JoeanAmier/XHS-Downloader — `source/application/{video,image}.py`（video.media.stream 结构、ci.xiaohongshu.com 无水印规则）
