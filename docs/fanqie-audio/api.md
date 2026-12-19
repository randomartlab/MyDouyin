# 番茄小说「智能朗读」官方接口逆向（issue #832）

> 样本：`com.dragon.read` 7.4.7.32（豌豆荚官方包，MD5 `1005e983b00f65be671ddd94e1bfc45e`）
> 探测日期：2026-12-16，匿名注册设备实测全部通过。

## 结论先行

| 接口 | 方法 | 用途 | 匿名设备 |
| --- | --- | --- | --- |
| `/reading/bookapi/audio/toneinfo/` | GET | 书级音色面板 + 书籍信息 | ✅ 实测可用 |
| `/reading/reader/audio/playinfo/` | GET（亦可 POST） | 整章 AI 朗读音频播放地址 | ✅ 实测可用 |
| `/reading/reader/audio/timepoint/` | GET | 逐段文字↔音频时间戳对齐（跟读字幕） | ✅ 实测可用 |
| `/reading/reader/audio/batch_play/` | GET/POST | 批量预取播放信息（turbo 模式） | 未测，路径存在 |
| `/reading/media/streamtts/item/` | POST | **流式实时 TTS（逐句合成）** | ❌ `code=102049`（账号/会员门，详见下文） |
| `/reading/media/streamtts/template/` | POST | 模板句合成（广告/提醒音） | 同上 |
| `/service/2/device_register/` | POST | 匿名设备注册（已有 `appClient`） | ✅ |

**智能朗读（含"多角色升级版"）在整章模式下匿名即可获取**：
`playinfo` 返回一个 chapter 级 MP4（Opus 24kHz mono，`cenc-aes-ctr` 加密 + `spade_a` PlayAuth 密钥），
`timepoint` 返回每段落的 `start_time`（毫秒）对齐表。这足以做"听书+跟读高亮"。

`streamtts` 是 App 内逐句流式合成通道（`StreamTtsItemRequest{book_id,item_id,tone_id,task_id,...}`）。
匿名设备返回 `code=102049`（服务端未收录进 `MediaApiERR` 枚举，客户端显示 `<UNSET>`）；
携带番茄账号 `ttreq`/`X-Tt-Agw-Login=1` 的登录态才可触发真实合成。鉴权字段结构一致，
可直接复用现有 `appClient`（`ensureGuest` 换成带登录态的 profile）。

## 1. 音色列表 `GET /reading/bookapi/audio/toneinfo/`

查询参数（叠加 `deviceQueryPairs` 全量签名）：

```
book_id=<BOOK_ID>
```

返回 `data`：

```jsonc
{
  "relate_novel_bookid": 7143038691944959011,
  "tts_tones": [                        // AI 朗读音色
    {"id": 80, "title": "升级版", "is_multi_tone": true, "parent_tone_id": 51,
     "description": "自然流畅", "badge": "多角色", "tone_gender": 0},
    {"id": 51, "title": "经典版", "is_multi_tone": true, "parent_tone_id": 51,
     "description": "很多人听", "badge": "多角色", "tone_gender": 0},
    {"id": 74, "title": "成熟大叔音升级版", "parent_tone_id": 4, "tone_gender": 1},
    {"id": 1,  "title": "甜美少女音", "parent_tone_id": 1, "tone_gender": 2},
    {"id": 5,  "title": "开朗青年音", "parent_tone_id": 2, "tone_gender": 1},
    {"id": 2,  "title": "清亮青叔音", "parent_tone_id": 2, "tone_gender": 1},
    {"id": 6,  "title": "温柔淑女音", "parent_tone_id": 6, "tone_gender": 2},
    {"id": 29, "title": "儒雅大叔音", "parent_tone_id": 2, "tone_gender": 1},
    {"id": 64, "title": "成熟大叔音", "parent_tone_id": 4, "tone_gender": 1},
    {"id": 100,"title": "俏皮御姐音", "parent_tone_id": 6, "tone_gender": 2}
  ],
  "audio_tones": [                      // 真人有声书（另一套 abook_id）
    {"abook_id": 7281195245084691518, "title": "主播：辰羽、猛虎刘、…", "icon_url": "…"}
  ],
  "book_infos": [{
    "book_id": "7143038691944959011", "book_name": "十日终焉",
    "first_chapter_item_id": "7173216089122439711",   // ← 音频分章 id 源
    "first_chapter_title": "第1章 空屋", "tts_status": "1",
    "related_audio_bookids": "[7281195245084691518,…]"
  }],
  "novel_book_status": 0
}
```

关键字段：

- `tts_tones[].id` —— `playinfo`/`streamtts` 的 `tone_id`；`is_multi_tone` + `badge:"多角色"` 即
  **多角色升级版（id=80）/经典版（id=51）**。
- `audio_tones[].abook_id` —— 真人朗读书目的独立 book_id，不能用文本章节 item_id。
- `first_chapter_item_id` —— 音频目录首章（不同于 text 目录的 item_id 序列）。

## 2. 播放地址 `GET /reading/reader/audio/playinfo/`

APK 内部声明见 `com.dragon.read.rpc.rpc.q7`（`@RpcOperation("$GET /reading/reader/audio/playinfo/")`），
同名 `$POST` 也存在。

签名 query 参数：

```
book_id=<BOOK_ID>
item_ids=<ITEM_ID>        // 复数！可逗号传多个
tone_id=<TONE_ID>         // 音色 id，见 toneinfo
req_type=play|preload     // 见 AudioPlayInfoReqType
preload_offset=<N>        // req_type=preload 时
is_local_book=0|1
additional_query_key=...
user_select_start_point=...
user_select_start_point_v2=...
```

请求模型 `AudioPlayInfoRequest`（dex2 `PlayAddressRequestManager` 赋值现场）：

```java
audioPlayInfoRequest.bookId     = strH;                       // 书 id
audioPlayInfoRequest.itemIds    = str2;                       // 章 id（复数字段名）
audioPlayInfoRequest.toneId     = j;                          // tone
audioPlayInfoRequest.reqType    = AudioPlayInfoReqType.PLAY;  // play|preload
audioPlayInfoRequest.isLocalBook= z;
audioPlayInfoRequest.additionalQueryKey = str3;
audioPlayInfoRequest.userSelectStartPoint  = readerPoint;     // 同步定位
audioPlayInfoRequest.userSelectStartPointV2= readerPointV2;
```

实测返回（`data` 是数组，按 item_ids 顺序）：

```jsonc
[{
  "main_url":   "https://v5-se-gddgtc-fq-tts.fqnovelvod.com/…/video/tos/cn/tos-cn-ve-2049/…/?a=1967&mime_type=video_mp4&qs=2&…",
  "backup_url": "https://v11-fq-tts.fqnovelvod.com/…/…",
  "is_encrypt": true,
  "encryption_key": "orwsxWWOH/dhsSzIZrMq+lSGLcpihzP6YbUuz2WEKPtlsS2trQ==", // == video_model.spade_a
  "item_id": "7173216089122439711",
  "task_id": "",
  "vid": "v02801g10000d0vbukfog65hsb8qdtig",
  "can_stream_tts": false,
  "quality": 64,
  "indate": 86400,
  "video_model": "{…JSON…video_list.video_1.{main_url(base64),bitrate:50396,
                 codec_type:opus,size:3205510,encryption_method:cenc-aes-ctr,
                 spade_a:"…",kid:"6a7c263b…",gear_des_key:"0:MP4|1:audio_encrypt|…"}…}"
}]
```

要点：

- `main_url` 直指 `*.fqnovelvod.com` 的整章 **Opus-in-MP4**（~50 kbps，约 8 分钟/章）。
- `is_encrypt=true` 时 mdat 为 `cenc-aes-ctr`；`spade_a`（= `encryption_key`）经
  `TTVideoEngine.setEncodedKey()` 喂给 `libttmn` 层解密，37 字节 PlayAuth blob，不是裸 AES key。
  本地离线播放需走 APK 的 `hs3.a` AES-GCM 信封（前 12 B IV）——`SegmentDownloader` 明文可见；
  在线直接播则必须自带解密层或找未加密 `main_url`（部分 tone/book 给明文）。
- `video_model` 内嵌 `video_list.video_1.main_url` 是 **Base64 化的同 URL**；`encode_user_tag`
  决定码流（`opus_48` 等）。
- `can_stream_tts=false`：该书未开放流式 TTS 或账号无权限；为 true 时才走 `streamtts` 通道。

## 3. 跟读时间戳 `GET /reading/reader/audio/timepoint/`

签名 query：

```
book_id=<BOOK_ID>&item_id=<ITEM_ID>&tone_id=<TONE_ID>&req_type=para_match_text
```

`AudioTimePointReqType` 取值：`para_match_audio` / `para_match_text`（前者返回键为 abook_id 的
音频书对齐，后者为本文档需要的文本→时间轴）。

返回 `data.para_match_data.text_para_match_data`：

```jsonc
{
  "7281195245084691518": [           // key = 音频书 abook_id
    {"para": 0, "container_index": 0, "element_index": 0, "element_order": 1,
     "item_idx": 2, "start_time": 0,      "item_id": 7295592952154328116},
    {"para": 1, "container_index": 1, "element_index": 0, "element_order": 2,
     "item_idx": 2, "start_time": 26500,  "item_id": 7295592952154328116},
    {"para": 2, "start_time": 33520, "item_id": 7295592952154328116},
    …                                  // start_time = ms
  ]
}
```

每段 `para`/`container_index` → `start_time`(ms)，配合 `playinfo` 的整章音频即可字幕级跟读。
外层 code 复用 `ReaderApiERR`（`SUCCESS=0`，`TTS_MAY_HASNT_PRODUCT=101049`，
`TTS_NO_AVAILABLE_TIMEPOINT_DATA=101048`）。

## 4. 流式智能朗读 `POST /reading/media/streamtts/item/`（登录态）

`p7.a` RPC 声明：`@RpcOperation("$POST /reading/media/streamtts/item/")`，`SerializeType.JSON`。

请求体 `StreamTtsItemRequest`：

```jsonc
{
  "book_id": 7143038691944959011,   // long
  "item_id": 7173216089122439711,   // long
  "tone_id": 80,                    // long
  "task_id": "<上次返回的task_id>", // 可选；持续合成分页任务句柄
  "user_select_start_point":      {"…": "…"},  // ReaderPoint，可选
  "user_select_start_point_v2":   {"…": "…"},  // ReaderPointV2，可选
  "is_local_book": false,
  "block_reader_sentence_part": false
}
```

调用方 `component/audio/impl/ui/audio/core/repo/q.java`：

```java
streamTtsItemRequest.bookId = x6.b(strH);          // 平台 book id
streamTtsItemRequest.itemId = jLongValue;          // 章节 item id
streamTtsItemRequest.toneId = a0Var2.c;            // tone
streamTtsItemRequest.taskId = qVar.c;              // 续段任务 id
streamTtsItemRequest.isLocalBook = a0Var2.e;
streamTtsItemRequest.blockReaderSentencePart = !ListUtils.isEmpty(list);
if (a0Var2.d != null) { /* 填入 ReaderPoint / ReaderPointV2 */ }
```

响应 `StreamTtsItemResponse`：

```jsonc
{
  "code": 0,
  "message": "SUCCESS",
  "data": {
    "off_audio_info": null,
    "stream_audio_info": {
      "task_id": "…",                 // 回传后续请求必须带
      "domain": "…",
      "audio_datas": [
        {"part_no":1,"sentence_index":0,"duration_ms":…,"predict_duration_ms":…,
         "uri":"…","reader_sentence_part":{…}}
      ],
      "is_end": false, "status": 0,
      "req_gap_ms": 500,              // 轮询间隔
      "crypt_status": 2, "encryption_key":"…","encryption_key_ver":…,
      "content_md5":"…", "predict_audio_duration_ms":…
    },
    "user_select_point": {"start_point":…,"tts_sentence_index":…},
    "not_support_audio_sync": false
  }
}
```

`crypt_status=2` 时需要先用 `/reading/crypt/registerkey` 注册内容密钥（
现有 `registerContentKey` 逻辑可复用），`audio_datas[].uri` 拼接 `domain` 得到分段音频。

**匿名设备实测返回 `code=102049`**（枚举里没有，约等于"未开放/需登录"），
`X-Tt-Agw-Login: 0`；登录账号的 `ttreq` cookie 需要 `passport` 登录态才能触发真实合成。
另外服务端对**同一匿名 device_id** 的连续请求会按 `ensureGuest` 节流返回空 body，
需 `resetDevice()` 换机重试。

## 5. 建议接入路径

1. 用现有 `appClient`（`device_register` → `SignGET/SignPOST` + `X-Gorgon/X-Argus/…` 全签名头）即可
   完成 toneinfo / playinfo / timepoint 三接口。
2. "多角色升级版" = `tone_id=80`，"经典版多角色" = `tone_id=51`，向 UI 暴露为音色选项。
3. 播放方式：
   - 简单方案 —— `playinfo.main_url` 直接播（若服务端给明文）；目前主流包返回 `is_encrypt=true`，
     需要移植 `libttmn` 的 `setEncodedKey` 解密或降级 `backup_url`。
   - 降级方案 —— 走 `streamtts`（登录态账号池）拿 `audio_datas[].uri` 分段（MP3/AAC），
     `crypt_status=2` 时先 `registerkey`。
4. 跟读：`timepoint` 的 `start_time`(ms) × `para/container_index` 对照 `app_reader` 的段落索引。
5. 错误码归类进 `appAPIError`：`102049=STREAM_TTS_ACCOUNT_GATE`（自定义文案），
   `101048/101049=无时间戳/无产品`。
