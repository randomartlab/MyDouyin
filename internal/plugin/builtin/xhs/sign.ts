// sign.ts — 小红书 Web 端请求签名（x-s / x-s-common / x-t / x-rap-param / XYW_ 回退）。
// 依据：cv-cat/Spider_XHS xhs_core/js/{sign,mns,xs_common,b1}.js + xhs_pc/js/{rap,rap_crypto}.js
// 版本基线：signVersion 4.4.3 / webBuild 6.64.0（⚠易变，升级时对齐 index.js `i8` 与 reference_profile.json）

import {
  Bytes,
  utf8, utf8Len, hexToBytes, bytesToHex,
  le32, be32, le64, be64,
  md5Bytes, md5Hex, randBytes, rand32,
  b64WithAlphabet, b64Std, b64StdDecode, b58Custom,
  B64_XS, B64_MNS,
  crc32, crc32Str, gens9, xxHash32, murmur3_32,
  sha1Bytes, rc4,
  xxteaEncrypt, toWordsLE, fromWordsLE, mns0201Key,
  aes128EcbEncrypt, RAP_SBOX, AES_SBOX_STD,
  encodeGzip, randomString, ALPHABET36,
} from "./crypto";

export const SIGN_VERSION = "4.4.3";
export const APP_ID = "xhs-pc-web";
export const PLATFORM = "Windows";
export const DEFAULT_WEB_BUILD = "6.64.0";
export const B1_SDK_VERSION = "3.5.6";
export const DES_KEY_STR = "zbp30y86";

const MAGIC_HEAD = [0x79, 0x68, 0x60, 0x29];

// 0301 固定 2048B XOR 密钥流（mns_keystreams.json；b64 解码取前 N 字节）
const MNS0301_KEYSTREAM: Bytes = (() => {
  const j = { b64: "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" };
  return b64StdDecode(j.b64);
})();

// 0101 冷启动 160B 密钥流（上游存储为标准 b64 片段；Browser fixture，仅 anon 引导期使用）
const MNS0101_KEYSTREAM: Bytes = (() => {
  const raw = "r1crlcplstnsdrtdLpfLZTKZzGYzmcxmM5nM5nM5nM5nMxkMBgMBAAAAAACAQCCQSCQSicTicTgcDgcDAYBAoFAoFIrFYjEYDAaDwWAwmEwmk8lkslmsVqvV6vX6/X4/n08nk0mk0ul0Op1OJ5NJpNLp9Ho9Ho9HI5FIpNJpNBqNRiMRCIRCIZDIZDKZTKbT6XS63e53Ox2OR6NRKBSKxQ==";
  // Node Buffer.from(x,'base64') 语义：忽略尾部不完整组
  const q = Math.floor(raw.replace(/=+$/, "").length / 4) * 4;
  return b64StdDecode(raw.slice(0, q));
})();

// 环境常量/指纹尾（每档不同，⚠易变）
const ENV_PROFILES: Record<string, { envConst: number; tail: Bytes }> = {
  "0301": { envConst: 1352, tail: hexToBytes("f9416767c9b581635e0744fa8415") },
  "0201": { envConst: 1315, tail: hexToBytes("f8536767c9b581635e0744fa8415") },
  "0101": { envConst: 1327, tail: hexToBytes("f9536767c9b581635e0744fa8415") },
};

// 登录链专用档位（qrcode/activate/security 等；envFpTail 与 envConst 独立）
export const LOGIN_ENV: Record<string, { tier: string; envConst: number; tail: Bytes }> = {
  qrcode_create:      { tier: "0301", envConst: 1350, tail: hexToBytes("f9416767c9b581635e0744fa8415") },
  qrcode_poll:        { tier: "0301", envConst: 1351, tail: hexToBytes("f9416767c9b581635e0744fa8415") },
  activate:           { tier: "0101", envConst: 1335, tail: hexToBytes("f9526767c9b581635e0744fa8415") },
  security_initial:   { tier: "0201", envConst: 1322, tail: hexToBytes("f8536767c9b581635e0744fa8415") },
  security_callback:  { tier: "0101", envConst: 1332, tail: hexToBytes("f9526767c9b581635e0744fa8415") },
  webprofile:         { tier: "0301", envConst: 1358, tail: hexToBytes("f9416767c9b581635e0744fa8415") },
};

export interface MnsParams {
  api: string;          // 线上 path+query 原文
  dataStr: string;      // POST JSON.stringify(data)；GET 为 ""
  a1: string;           // 52 字符
  loadts: number;       // cookie loadts（会话固定）
  seq: number;          // 会话内签名序号
  deviceTag?: string;   // "a3"（DS 就绪）/ "nop"
  envConst?: number;    // 覆盖 envConst（登录链用）
  envFpTail?: Bytes;    // 覆盖 envFpTail
  tier?: string;        // "0301" | "0201" | "0101"
  ts?: number;          // 固定时间戳（测试用）
  version?: number;     // 固定 u32（测试用）
}

function rotl(x: number, r: number): number {
  return ((x << r) | (x >>> (32 - r))) | 0;
}

// _dsf：4-lane ARX 哈希，16B 输出（len 需为 8 的倍数）
export function dsf(data: ArrayLike<number>): Bytes {
  const len = data.length;
  const rd = (o: number) =>
    (data[o] | (data[o + 1] << 8) | (data[o + 2] << 16) | (data[o + 3] << 24)) | 0;
  let h1 = (0x6d2b79f5 ^ len) | 0;
  let h2 = (0x1b873593 ^ ((len << 8) | 0)) | 0;
  let h3 = (0x85ebca6b ^ ((len << 16) | 0)) | 0;
  let h4 = (0xc2b2ae35 ^ ((len << 24) | 0)) | 0;
  for (let i = 0; i + 8 <= len; i += 8) {
    const w0 = rd(i);
    const w1 = rd(i + 4);
    h1 = rotl(((h1 + w0) ^ h3) | 0, 7);
    h2 = rotl(((h2 ^ w0) + h4) | 0, 11);
    h3 = rotl(((h3 + w1) ^ h1) | 0, 13);
    h4 = rotl(((h4 ^ w1) + h2) | 0, 17);
  }
  h1 = (h1 ^ len) | 0;
  h2 = (h2 ^ h1) | 0;
  h3 = (h3 + h2) | 0;
  h4 = (h4 ^ h3) | 0;
  h1 = rotl(h1, 9);
  h2 = rotl(h2, 13);
  h3 = rotl(h3, 17);
  h4 = rotl(h4, 19);
  h1 = (h1 + h3) | 0;
  h2 = (h2 ^ h4) | 0;
  h3 = (h3 + h1) | 0;
  h4 = (h4 ^ h2) | 0;
  const out: Bytes = [];
  for (const h of [h1, h2, h3, h4]) {
    out.push(h & 0xff, (h >>> 8) & 0xff, (h >>> 16) & 0xff, (h >>> 24) & 0xff);
  }
  return out;
}

// 144B 明文 pack（a1=52 时）
export function packPlaintext(p: MnsParams, envConst: number, envFpTail: Bytes): { pack: Bytes; vKey: number; md5Full: Bytes } {
  const api = p.api;
  const dataStr = p.dataStr;
  const c = api + dataStr;
  const md5Full = md5Bytes(c);
  const md5Url = md5Bytes(api);
  const a1Bytes = utf8(p.a1 || " ");
  const appIdBytes = utf8(APP_ID);
  const ts = p.ts !== undefined ? p.ts : Date.now();
  const version = p.version !== undefined ? p.version : rand32();
  const vKey = version & 0xff;
  const deviceTag = p.deviceTag && p.deviceTag.length === 2 ? p.deviceTag : "nop";

  let dsSig: Bytes;
  if (deviceTag === "a3") {
    const input = le64(ts).concat(md5Url);
    dsSig = dsf(input);
  } else {
    dsSig = md5Url;
  }

  const pack: Bytes = [];
  for (const b of MAGIC_HEAD) pack.push(b);
  for (const b of le32(version)) pack.push(b);
  for (const b of le64(ts)) pack.push(b);
  for (const b of le64(p.loadts || ts)) pack.push(b);
  for (const b of le32(p.seq || 1)) pack.push(b);
  for (const b of le32(envConst)) pack.push(b);
  for (const b of le32(utf8Len(c))) pack.push(b);
  for (let i = 0; i < 8; i++) pack.push((md5Full[i] ^ vKey) & 0xff);
  pack.push(a1Bytes.length & 0xff);
  for (const b of a1Bytes) pack.push(b);
  pack.push(appIdBytes.length & 0xff);
  for (const b of appIdBytes) pack.push(b);
  pack.push(1);
  pack.push(vKey ^ 0x73);
  for (const b of envFpTail) pack.push(b);
  pack.push(deviceTag.length & 0xff);
  for (const b of utf8(deviceTag)) pack.push(b);
  pack.push(0x10);
  for (const b of dsSig) pack.push((b ^ vKey) & 0xff);
  return { pack, vKey, md5Full };
}

function xorKeystream(pack: Bytes, ks: Bytes): Bytes {
  const out: Bytes = new Array(pack.length);
  for (let i = 0; i < pack.length; i++) {
    out[i] = (pack[i] ^ ks[i % ks.length]) & 0xff;
  }
  return out;
}

// mns 签名；返回 "mnsXXXX_..."（含前缀）
export function mnsSign(p: MnsParams): string {
  const tier = p.tier || "0301";
  const prof = ENV_PROFILES[tier] || ENV_PROFILES["0301"];
  const envConst = p.envConst !== undefined ? p.envConst : prof.envConst;
  const tail = p.envFpTail || prof.tail;
  const { pack } = packPlaintext(p, envConst, tail);
  if (tier === "0101") {
    return "mns0101_" + b58Custom(xorKeystream(pack, MNS0101_KEYSTREAM));
  }
  if (tier === "0201") {
    const words = toWordsLE(pack, true);
    const cipher = xxteaEncrypt(words.slice(), mns0201Key());
    return "mns0201_" + b64WithAlphabet(fromWordsLE(cipher), B64_MNS);
  }
  return "mns0301_" + b64WithAlphabet(xorKeystream(pack, MNS0301_KEYSTREAM), B64_MNS);
}

export interface SignEnvelope {
  x0: string;
  x1: string;
  x2: string;
  x3: string;
  x4: string;
  x5: string;
  x6?: Record<string, string>;
  x7?: Record<string, string>;
}

export interface SignResult {
  xS: string;
  xT: string;
}

// webSsk 材料（activate/登录返回 ssk 后解密得到 secret）
export interface WebSsk {
  secret: Bytes; // >=32B
}

export function buildXs(
  api: string,
  data: unknown,
  a1: string,
  loadts: number,
  seq: number,
  opts: {
    tier?: string;
    envConst?: number;
    envFpTail?: Bytes;
    deviceTag?: string;
    webSsk?: WebSsk | null;
    ts?: number;
    version?: number;
  } = {},
): SignResult {
  const dataStr = data === undefined || data === null ? "" : JSON.stringify(data);
  const x3 = mnsSign({
    api, dataStr, a1, loadts, seq,
    tier: opts.tier, envConst: opts.envConst, envFpTail: opts.envFpTail,
    deviceTag: opts.deviceTag, ts: opts.ts, version: opts.version,
  });
  const c = api + dataStr;
  const md5Full = md5Bytes(c);
  const x4 = dataStr === "" ? "" : typeof data === "string" ? "string" : "object";

  // 手动按 x0..x7 顺序拼接 JSON（保证键序）
  const parts: string[] = [
    `"x0":${JSON.stringify(SIGN_VERSION)}`,
    `"x1":${JSON.stringify(APP_ID)}`,
    `"x2":${JSON.stringify(PLATFORM)}`,
    `"x3":${JSON.stringify(x3)}`,
    `"x4":${JSON.stringify(x4)}`,
    `"x5":${JSON.stringify(bytesToHex(md5Full))}`,
  ];
  if (opts.webSsk && opts.webSsk.secret && opts.webSsk.secret.length >= 32) {
    const secret = opts.webSsk.secret;
    const now = Date.now();
    const nonce = le32((now + (rand32() % 1000)) >>> 0);
    const encSsk = nonce.concat(sha1Bytes(secret.concat(nonce))).concat(secret.slice(32));
    const encSskB64 = b64Std(encSsk);
    const encSskSignB64 = b64Std(sha1Bytes(md5Full.concat(encSsk)));
    parts.push(`"x6":{${JSON.stringify(APP_ID)}:${JSON.stringify(encSskSignB64)}}`);
    parts.push(`"x7":{${JSON.stringify(APP_ID)}:${JSON.stringify(encSskB64)}}`);
  }
  const xS = "XYS_" + b64WithAlphabet(utf8("{" + parts.join(",") + "}"), B64_XS);
  const xT = String(Date.now());
  return { xS, xT };
}

// ---------- x-s-common ----------

export interface XsCommonInput {
  a1: string;
  webBuild?: string;
  b1?: string | null;
  signCount: number;
  dsllt?: number;     // localStorage dsllt；缺省 = now
  dsl?: string | null; // localStorage _dsl；冷启动可 null
  dslPair?: string;    // 直接给定 "<dsllt|null>;<_dsl>"（优先于 dsllt/dsl）
}

export function buildXsCommon(p: XsCommonInput): string {
  const webBuild = p.webBuild || DEFAULT_WEB_BUILD;
  const b1 = p.b1 === undefined ? null : p.b1;
  const dslPair = p.dslPair != null
    ? p.dslPair
    : `${p.dsllt || Date.now()};${p.dsl == null ? "null" : p.dsl}`;
  const x9 = gens9(b1 == null ? "null" : b1);
  const obj =
    `{"s0":5,"s1":"","x0":"1","x1":${JSON.stringify(SIGN_VERSION)},"x2":${JSON.stringify(PLATFORM)},` +
    `"x3":${JSON.stringify(APP_ID)},"x4":${JSON.stringify(webBuild)},"x5":${JSON.stringify(p.a1)},` +
    `"x6":"","x7":"","x8":${b1 == null ? "null" : JSON.stringify(b1)},"x9":${x9},` +
    `"x10":${p.signCount},"x11":"normal","x12":${JSON.stringify(dslPair)}}`;
  return b64WithAlphabet(utf8(obj), B64_XS);
}

// ---------- trace 头 ----------

export function buildTraceHeaders(seq: number): { "x-b3-traceid": string; "x-xray-traceid": string } {
  let b3 = "";
  const alpha = "abcdef0123456789";
  for (let i = 0; i < 16; i++) b3 += alpha[Math.floor(Math.random() * 16)];
  const ms = Date.now();
  const hi = BigInt(ms) << 23n | BigInt(seq >>> 0);
  const r1 = hi.toString(16).padStart(16, "0").slice(-16);
  const r2 = bytesToHex(randBytes(8));
  return {
    "x-b3-traceid": b3,
    "x-xray-traceid": r1 + r2,
  };
}

export function xyDirection(userId: string): string {
  return String((murmur3_32(userId, 151488) % 100) + 1);
}

// ---------- a1（本地生成版；正式通常服务端下发，但本地生成可签名） ----------

export function generateA1(): string {
  const d =
    Date.now().toString(16) +
    randomString(30, "abcdefghijklmnopqrstuvwxyz0123456789") +
    "5" + "0" + "000";
  const a1 = (d + String(crc32Str(d))).slice(0, 52);
  return a1;
}

export function webIdOf(a1: string): string {
  return md5Hex(a1);
}

// ---------- b1（x-s-common.x8） ----------

// 上游 core_js/b1.js：mini 字段固定 19 键（x33–x52,x82,x84），
// 模板值取 reference_profile.json b1Profiles.login。
const B1_FIELD_KEYS = [
  "x33", "x34", "x35", "x36", "x37", "x38", "x39",
  "x42", "x43", "x44", "x45", "x46",
  "x48", "x49", "x50", "x51", "x52", "x82", "x84",
];
const B1_X37 = "0|0|0|0|0|0|0|0|0|1|0|0|1|0|0|0|0|1|1|0|0|0|0|0";
const B1_X38 = "0|0|1|0|1|0|0|0|0|0|1|0|1|0|1|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0|0";
const B1_X82_LOGIN = "1|_BHjFmfUMEtxhI|_AUuXfEG27Xa3x|__XHS_AGENT_V2|__xhsPendingNotePoint25300ReportMap|__xhsReportedNotePoint25300RecordMap|anti_hp_sign_config|__rap_app_id__|__rap_report__|__rap_last_sign_cost__|__rap_last_transform_cost__|__rap_hijack_installed__|__ed1a7dddf7c818e4bd|__hp_xhs_search_input_state__|__h";
const B1_X82_ACTIVE = "1|_BHjFmfUMEtxhI|_AUuXfEG27Xa3x|__xhsPendingNotePoint25300ReportMap|__xhsReportedNotePoint25300RecordMap|setImDebugMode|anti_hp_sign_config|__rap_app_id__|__rap_report__|__rap_last_sign_cost__|__rap_last_transform_cost__|__rap_hijack_installed__|__ed1a7dddf7c818e4bd|__hp_xhs_search_input_state__|__h";
// login profile 遥测模板（b1Profiles.login.telemetryTemplate，__TIME_ORIGIN__ 动态替换）
const B1_X84_LOGIN_TPL = "{mt:{to:__TIME_ORIGIN__},m:{me:1,mm:15},k:{},p:{ulr:0,ps:1,f:1},st:{h:0,f:1,kr:0},ft:{ae:1.9877733714879842,ak:6.691071021630506,cdr:null,bf:{ar:2.742857142857143,fr:1.8627068671086042},fi:200358.19999980927}}";
// active profile 遥测模板（b1Reference 采集值）
const B1_X84_ACTIVE_TPL = "{mt:{to:__TIME_ORIGIN__},m:{me:1,mm:15},k:{},p:{ulr:0,ps:1,f:1},st:{h:0,f:1,kr:0},ft:{ae:2.5540932739850417,ak:4.927237887556826,cdr:0.15566784512304102,bf:{ar:1.463768115942029,fr:3.19351939237125},fi:732.2000000476837}}";

export function buildB1(opts: {
  now?: number;
  timeOriginMs?: number;   // mt.to（= loadts + timeOriginOffsetMs）
  profile?: "login" | "active";
} = {}): string {
  const now = opts.now || Date.now();
  const profile = opts.profile || "login";
  const isLogin = profile === "login";
  const timeOrigin = opts.timeOriginMs != null ? opts.timeOriginMs : "";
  const x84 = (isLogin ? B1_X84_LOGIN_TPL : B1_X84_ACTIVE_TPL)
    .split("__TIME_ORIGIN__").join(String(timeOrigin));
  const windowKeys = (isLogin ? B1_X82_LOGIN : B1_X82_ACTIVE).slice(0, 300);
  const fields: Record<string, string> = {
    x33: "0",
    x34: "0",
    x35: "0",
    x36: "2",                    // frameCount
    x37: B1_X37,
    x38: B1_X38,
    x39: isLogin ? "2" : "22",   // login profile x39=2，active x39=22
    x42: B1_SDK_VERSION,
    x43: "Canvas not supported",
    x44: String(now),
    x45: "__SEC_CAV__1-1-1-1-1|",
    x46: "false",
    x48: "",
    x49: "{list:[],type:}",
    x50: isLogin ? "" : "131,88,103",
    x51: "",
    x52: "",
    x82: windowKeys,
    x84,
  };
  // 键序固定为上游 MINI_FIELD_KEYS 序
  const ordered: Record<string, string> = {};
  for (const k of B1_FIELD_KEYS) ordered[k] = fields[k];
  const json = JSON.stringify(ordered);
  return b64WithAlphabet(rc4(utf8(json), utf8("xhswebmplfbt")), B64_XS);
}

// ---------- x-rap-param ----------

const RAP_KEY = utf8("kqI1DTcwKX90ZtAy");

// 指纹模板（rap_fingerprint_template.json bodyUnmaskedHex，219B，含 0x03eb opcode 槽）
const RAP_FINGERPRINT_BODY: Bytes = hexToBytes(
  "03ea00000010346c326b326a6a673668696d6472366203ebb0037bbb041b00041c00041d00041e00041f00042000042100042200042300042400042500042600042700042800042900042e00042a00042b00042c00042d00044c00000000042f00043000043100043600000000043a00000000043c00000000044000000000044200000000044900000012000000019f615912f2010000019f617b376d044400000a000446000004f704470000019f615908a50445000000000448000443000000040012ffff048400048500000000048000048100048200048300",
);

// RAP 接口白名单（上游 _RAP_PATH_MARKERS；user_posted 为子串匹配）
const RAP_PATH_MARKERS = [
  "api/sns/web/v1/homefeed",
  "api/sns/web/v1/search/notes",
  "api/sns/web/v2/search/notes",
  "api/sns/web/v1/user_posted",
  "api/sns/web/v1/feed",
  "api/sns/web/v1/comment/post",
];

export function rapRequired(apiPath: string): boolean {
  const path = apiPath.split("?")[0].replace(/\/+$/, "").replace(/^\/+/, "");
  for (const m of RAP_PATH_MARKERS) {
    if (m.indexOf("user_posted") >= 0) {
      if (path.indexOf(m) >= 0) return true;
    } else if (path === m) {
      return true;
    }
  }
  return false;
}

// xxHash32 输出 BE32
function xxhBE(n: number): Bytes {
  return [(n >>> 24) & 0xff, (n >>> 16) & 0xff, (n >>> 8) & 0xff, n & 0xff];
}

export function buildRapParam(api: string, bodyStr: string): string {
  // —— 上游 rap.js buildRapPure 移植（2026-07-16 实发逐字节对齐） ——
  const apiS = api || "/api/sns/web/v1/homefeed";
  const ts = Date.now();
  const url = /^https?:\/\//.test(apiS) ? apiS
    : apiS.startsWith("//") ? apiS
    : "//edith.xiaohongshu.com" + apiS;

  // mask：随机 1B 映射到 alphabet36 ASCII
  const mask = ALPHABET36.charCodeAt(randBytes(1)[0] % 36) & 0xff;
  // xorKey：alphabet36 随机 16 字符（ASCII）
  const xorKey = utf8(randomString(16, ALPHABET36));
  // nonce：4–6 位 alphabet36 ASCII
  const nonceLen = 4 + Math.floor(randBytes(1)[0] / 86);
  const nonce = utf8(randomString(nonceLen, ALPHABET36));

  // payload = header(16B raw) + body(指纹体 ⊕ mask)
  const body: Bytes = RAP_FINGERPRINT_BODY.slice();
  // 0x03eb 槽：RequestHash = xxHash32(url + bodyStr) BE
  const reqHash = xxhBE(xxHash32(utf8(url + bodyStr), 0));
  for (let i = 0; i < body.length - 5; i++) {
    if (body[i] === 0x03 && body[i + 1] === 0xeb) {
      body[i + 2] = reqHash[0];
      body[i + 3] = reqHash[1];
      body[i + 4] = reqHash[2];
      body[i + 5] = reqHash[3];
      break;
    }
  }
  const payload: Bytes = [0x03, 0xe8]
    .concat(be64(BigInt(ts)))
    .concat([0x03, 0xe9])
    .concat(xxhBE(xxHash32([mask], 0)));
  for (const b of body) payload.push((b ^ mask) & 0xff);

  // gzip → alphabet36 填充到 16B → XOR xorKey → AES-128-ECB(自研S-box)
  const encryptStart = Date.now();
  const gz = encodeGzip(payload, 0);
  const gzipLen = gz.length;
  let padN = 16 - (gz.length % 16);
  if (padN === 0) padN = 16;
  const padded = gz.slice();
  for (const b of utf8(randomString(padN, ALPHABET36))) padded.push(b);
  const xored = padded.map((b, i) => (b ^ xorKey[i % 16]) & 0xff);
  const bodyEnc = aes128EcbEncrypt(xored, RAP_KEY, RAP_SBOX);
  const encR = aes128EcbEncrypt(xorKey, RAP_KEY, RAP_SBOX);
  const bodyEncryTime = Math.max(1, Date.now() - encryptStart);

  // 信封：env[36:] = nonce || encR || u32BE(16) || bodyEnc || u32BE(gzipLen)
  const B = bodyEnc.length;
  const tail: Bytes = [];
  for (const b of nonce) tail.push(b);
  for (const b of encR) tail.push(b);
  for (const b of be32(16)) tail.push(b);
  for (const b of bodyEnc) tail.push(b);
  for (const b of be32(gzipLen)) tail.push(b);
  const chk16 = xxHash32(tail, 0);

  const env: Bytes = [];
  env.push(0x07, 0x24, 0x01, nonceLen & 0xff);
  for (const b of be32(1)) env.push(b);                 // ver
  for (const b of be32(20)) env.push(b);                // keyLength
  for (const b of be32(B + 4)) env.push(b);             // payloadLen
  for (const b of be32(chk16)) env.push(b);             // xxHash32(env[36:])
  for (const b of be32(0x0000283d)) env.push(b);        // fingerprintVersion
  for (const b of be32(bodyEncryTime)) env.push(b);     // bodyEncryTime
  for (let i = 0; i < 8; i++) env.push(0);
  env.push(...tail);
  return b64Std(env);
}

// ---------- XYW_ 回退签名（XYS_ 被拒 406 时使用） ----------

const XYW_KEY = utf8("7cc4adla5ay0701v");
const XYW_IV = utf8("4uzjr7mbsibcaldp");

function pkcs7Pad(data: Bytes, block = 16): Bytes {
  const pad = block - (data.length % block);
  const out = data.slice();
  for (let i = 0; i < pad; i++) out.push(pad);
  return out;
}

export function buildXyw(api: string, dataStr: string, a1: string): string {
  const md5full = md5Hex(api + dataStr);
  const envFlags = "1";
  const plain = `x1=${md5full};x2=${envFlags};x3=${a1};x4=${Date.now()};`;
  const cipher = aesCbcEncrypt(pkcs7Pad(utf8(plain)), XYW_KEY, XYW_IV);
  const payloadObj = {
    signSvn: "56",
    signType: "x2",
    appId: APP_ID,
    signVersion: "1",
    payload: bytesToHex(cipher),
  };
  return "XYW_" + b64Std(utf8(JSON.stringify(payloadObj)));
}

function aesCbcEncrypt(data: ArrayLike<number>, key: ArrayLike<number>, iv: ArrayLike<number>): Bytes {
  const w = aesExpandKeyLocal(key, AES_SBOX_STD);
  let prev = iv.slice(0, 16);
  const out: Bytes = [];
  for (let i = 0; i < data.length; i += 16) {
    const block: number[] = [];
    for (let j = 0; j < 16; j++) block.push((data[i + j] ^ prev[j]) & 0xff);
    const enc = aesBlock(block, w, AES_SBOX_STD, 10);
    out.push(...enc);
    prev = enc;
  }
  return out;
}

function aesExpandKeyLocal(key: ArrayLike<number>, sbox: number[]): number[] {
  const w: number[] = new Array(176);
  for (let i = 0; i < 16; i++) w[i] = key[i] & 0xff;
  let bytes = 16;
  let rcon = 0;
  while (bytes < 176) {
    let t0 = w[bytes - 4], t1 = w[bytes - 3], t2 = w[bytes - 2], t3 = w[bytes - 1];
    if (bytes % 16 === 0) {
      const r = [sbox[t1], sbox[t2], sbox[t3], sbox[t0]];
      t0 = r[0] ^ [0x01, 0x02, 0x04, 0x08, 0x10, 0x20, 0x40, 0x80, 0x1b, 0x36][rcon++];
      t1 = r[1];
      t2 = r[2];
      t3 = r[3];
    }
    w[bytes] = w[bytes - 16] ^ t0;
    w[bytes + 1] = w[bytes - 15] ^ t1;
    w[bytes + 2] = w[bytes - 14] ^ t2;
    w[bytes + 3] = w[bytes - 13] ^ t3;
    bytes += 4;
  }
  return w;
}

function aesBlock(block: ArrayLike<number>, w: number[], sbox: number[], rounds: number): Bytes {
  const s: number[] = new Array(16);
  for (let i = 0; i < 16; i++) s[i] = (block[i] & 0xff) ^ w[i];
  for (let round = 1; round < rounds; round++) {
    for (let i = 0; i < 16; i++) s[i] = sbox[s[i]];
    let t: number;
    t = s[1]; s[1] = s[5]; s[5] = s[9]; s[9] = s[13]; s[13] = t;
    t = s[3]; s[3] = s[15]; s[15] = s[11]; s[11] = s[7]; s[7] = t;
    t = s[2]; s[2] = s[10]; s[10] = t; t = s[6]; s[6] = s[14]; s[14] = t;
    for (let c = 0; c < 4; c++) {
      const i = c * 4;
      const a0 = s[i], a1 = s[i + 1], a2 = s[i + 2], a3 = s[i + 3];
      s[i] = mul2(a0) ^ mul3(a1) ^ a2 ^ a3;
      s[i + 1] = a0 ^ mul2(a1) ^ mul3(a2) ^ a3;
      s[i + 2] = a0 ^ a1 ^ mul2(a2) ^ mul3(a3);
      s[i + 3] = mul3(a0) ^ a1 ^ a2 ^ mul2(a3);
    }
    const off = round * 16;
    for (let i = 0; i < 16; i++) s[i] ^= w[off + i];
  }
  for (let i = 0; i < 16; i++) s[i] = sbox[s[i]];
  let t: number;
  t = s[1]; s[1] = s[5]; s[5] = s[9]; s[9] = s[13]; s[13] = t;
  t = s[3]; s[3] = s[15]; s[15] = s[11]; s[11] = s[7]; s[7] = t;
  t = s[2]; s[2] = s[10]; s[10] = t; t = s[6]; s[6] = s[14]; s[14] = t;
  const off = rounds * 16;
  for (let i = 0; i < 16; i++) s[i] ^= w[off + i];
  return s;
}

function mul2(a: number): number {
  return (((a << 1) & 0xff) ^ (a & 0x80 ? 0x1b : 0)) & 0xff;
}
function mul3(a: number): number {
  return (mul2(a) ^ a) & 0xff;
}
