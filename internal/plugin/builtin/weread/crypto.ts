// crypto.ts — 微信读书 Web reader 内容加解密原语（无浏览器依赖）。
// 实现依据为 reader bundle 的
// module 0x9c（参数编码 e）、chunk-9（_0x3ad8b0 滚动哈希签名 / _0x519f4d 排序拼接）、
// module 0x65a（chk 前缀校验 + dT 位置对换解密）。golden 向量见
// internal/plugin/weread_crypto_test.go 与 internal/plugin/testdata/weread/。

declare const host: {
  md5Hex(message: string): string;
  randomHex(numBytes: number): string;
  nowMillis(): number;
};

// ---------- 字节工具 ----------

export type Bytes = number[];

// 标准 Base64 解码（lenient，等价 atob：跳过非法字符、容忍缺 padding）。
const B64_STD = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

export function b64StdDecode(s: string): Bytes {
  const idx: Record<string, number> = {};
  for (let i = 0; i < B64_STD.length; i++) idx[B64_STD[i]] = i;
  const out: Bytes = [];
  let acc = 0;
  let bits = 0;
  for (const ch of s) {
    if (ch === "=") break;
    const v = idx[ch];
    if (v === undefined) continue;
    acc = (acc << 6) | v;
    bits += 6;
    if (bits >= 8) {
      bits -= 8;
      out.push((acc >> bits) & 0xff);
      acc &= (1 << bits) - 1;
    }
  }
  return out;
}

// UTF-8 字节序列 → JS 字符串。手写实现而不依赖 TextDecoder，保证沙箱内行为确定。
// 无效字节按 U+FFFD 替换；有效输入输出与 TextDecoder("utf-8") 一致。
export function utf8Decode(bytes: ArrayLike<number>): string {
  let out = "";
  for (let i = 0; i < bytes.length; i++) {
    const b0 = bytes[i] & 0xff;
    if (b0 < 0x80) {
      out += String.fromCharCode(b0);
      continue;
    }
    if (b0 < 0xc2) {
      out += "\ufffd";
      continue;
    }
    if (b0 < 0xe0) {
      if (i + 1 < bytes.length) {
        const b1 = bytes[i + 1] & 0xff;
        if ((b1 & 0xc0) === 0x80) {
          out += String.fromCharCode(((b0 & 0x1f) << 6) | (b1 & 0x3f));
          i += 1;
          continue;
        }
      }
      out += "\ufffd";
      continue;
    }
    if (b0 < 0xf0) {
      if (i + 2 < bytes.length) {
        const b1 = bytes[i + 1] & 0xff;
        const b2 = bytes[i + 2] & 0xff;
        if ((b1 & 0xc0) === 0x80 && (b2 & 0xc0) === 0x80) {
          out += String.fromCharCode(((b0 & 0x0f) << 12) | ((b1 & 0x3f) << 6) | (b2 & 0x3f));
          i += 2;
          continue;
        }
      }
      out += "\ufffd";
      continue;
    }
    if (b0 < 0xf5) {
      if (i + 3 < bytes.length) {
        const b1 = bytes[i + 1] & 0xff;
        const b2 = bytes[i + 2] & 0xff;
        const b3 = bytes[i + 3] & 0xff;
        if ((b1 & 0xc0) === 0x80 && (b2 & 0xc0) === 0x80 && (b3 & 0xc0) === 0x80) {
          let cp = ((b0 & 0x07) << 18) | ((b1 & 0x3f) << 12) | ((b2 & 0x3f) << 6) | (b3 & 0x3f);
          cp -= 0x10000;
          out += String.fromCharCode(0xd800 + (cp >> 10), 0xdc00 + (cp & 0x3ff));
          i += 3;
          continue;
        }
      }
      out += "\ufffd";
      continue;
    }
    out += "\ufffd";
  }
  return out;
}

// ---------- module 0x9c 'e'：md5 框架编码 ----------

// encodeE：md5(input) 框架编码。纯数字输入按 9 位切片转 int 再 hex；
// 其他输入按 charCode 转 hex 拼接（JS 原版语义：charCode 而非 UTF-8 字节，
// ASCII/数字两者一致，中文输入以 JS 原版为准）。
// 格式：md5[:3] + kind + '2' + md5尾2位 + 各段(lenHex+hex, 'g'分隔) + 补齐 + md5hex(out)[:3]
export function encodeE(input: string): string {
  const sum = host.md5Hex(input);
  let out = sum.slice(0, 3);
  const parts: string[] = [];
  let kind = "4";
  if (/^[0-9]+$/.test(input)) {
    kind = "3";
    for (let i = 0; i < input.length; i += 9) {
      const n = parseInt(input.slice(i, i + 9), 10) || 0;
      parts.push(n.toString(16));
    }
  } else {
    let hex = "";
    for (let i = 0; i < input.length; i++) {
      hex += input.charCodeAt(i).toString(16);
    }
    parts.push(hex);
  }
  out += kind + "2" + sum.slice(-2);
  for (let i = 0; i < parts.length; i++) {
    const p = parts[i];
    let lh = p.length.toString(16);
    if (lh.length === 1) lh = "0" + lh;
    out += lh + p;
    if (i < parts.length - 1) out += "g";
  }
  if (out.length < 0x14) {
    out += sum.slice(0, 0x14 - out.length);
  }
  out += host.md5Hex(out).slice(0, 3);
  return out;
}

// ---------- chunk-9：排序拼接 + 滚动哈希签名 ----------

// sortedQS：key 字典序排序后 'k=encodeURIComponent(v)&' 链（尾无 &）。
export function sortedQS(params: Record<string, string>): string {
  const keys = Object.keys(params).sort();
  let out = "";
  for (let i = 0; i < keys.length; i++) {
    if (i > 0) out += "&";
    out += keys[i] + "=" + encodeURIComponent(params[keys[i]]);
  }
  return out;
}

// chapterSign：对 sortedQS 的滚动哈希（chunk-9 _0x3ad8b0）。
// JS 位运算为 32 位有符号、移位计数自动取模 32——本算法移位计数 < 30，
// 且每轮 & 0x7fffffff，与 Go int 实现逐位等价（ASCII 输入下）。
export function chapterSign(qs: string): string {
  let h1 = 0x15051505;
  let h2 = 0x15051505;
  const n = qs.length;
  for (let i = n - 1; i > 0; i -= 2) {
    h1 = 0x7fffffff & (h1 ^ (qs.charCodeAt(i) << ((n - i) % 30)));
    h2 = 0x7fffffff & (h2 ^ (qs.charCodeAt(i - 1) << (i % 30)));
  }
  return (h1 + h2).toString(16);
}

// ---------- module 0x65a 'chk'：响应前缀校验 ----------

// chkStrip：响应前 32 字符为大写 MD5hex(rest)，验证后返回 rest；失败返回 ''。
// 长度 ≤ 32 时原样返回（与 Go 一致）。
export function chkStrip(d: string): string {
  if (d.length <= 32) return d;
  const head = d.slice(0, 32);
  const rest = d.slice(32);
  if (host.md5Hex(rest).toUpperCase() === head.toUpperCase()) return rest;
  return "";
}

// ---------- module 0x65a 'dT'：位置对换解密 ----------

// dtPositions：交换位置向量推导。cnt = min(4, ceil(len/10))；
// 取尾部 cnt 字符，charCode→二进制串按 base-4 重新解释为十进制数，拼接成 digits；
// 滑窗每次切 w=len(limit) 位 %limit，每轮推入 off 与 off+1 起两个值，最多 10 个。
export function dtPositions(s: string): number[] {
  const n = s.length;
  if (n < 4) return [];
  if (n < 11) return [0, 2];
  const cnt = Math.min(4, Math.ceil(n / 10));
  let digits = "";
  for (let i = n - 1; i > n - 1 - cnt; i--) {
    // parseInt(charCode.toString(2), 4)：二进制数字串按 base-4 重新解释
    const bin = s.charCodeAt(i).toString(2);
    const v = parseInt(bin, 4);
    digits += isNaN(v) ? "0" : String(v);
  }
  const limit = n - cnt - 2;
  if (limit <= 0) return [];
  const w = String(limit).length;
  const out: number[] = [];
  for (let off = 0; out.length < 10 && off + w < digits.length; off += w) {
    const v = parseInt(digits.slice(off, off + w), 10);
    out.push((isNaN(v) ? 0 : v) % limit);
    if (off + 1 < digits.length) {
      const v2 = parseInt(digits.slice(off + 1, off + 1 + w), 10);
      out.push((isNaN(v2) ? 0 : v2) % limit);
    }
  }
  return out;
}

// decryptDT：去首字符 → 按位置向量逆序成对交换 → base64 解码 → UTF-8 字符串。
// 输入为 chkStrip 后的拼接体（epub: e0+e1+e3 或 e2；txt: t0+t1）。
export function decryptDT(input: string): string {
  if (!input) return "";
  const s = input.slice(1);
  const pos = dtPositions(s);
  const arr = s.split("");
  for (let i = pos.length - 1; i >= 1; i -= 2) {
    for (let j = 1; j >= 0; j--) {
      const a = pos[i] + j;
      const b = pos[i - 1] + j;
      if (a < arr.length && b < arr.length) {
        const t = arr[a];
        arr[a] = arr[b];
        arr[b] = t;
      }
    }
  }
  return utf8Decode(b64StdDecode(arr.join("")));
}

// randomR：章节请求随机参数，int(random*10000)^2。
// 用 host.randomHex 作随机源（对齐 Go secureRandInt(10000) 的均匀随机语义）。
export function randomR(): number {
  const hex = host.randomHex(2);
  const n = parseInt(hex.slice(0, 4), 16) % 10000;
  return n * n;
}
