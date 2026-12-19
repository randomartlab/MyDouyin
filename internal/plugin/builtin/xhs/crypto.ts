// crypto.ts — 小红书 Web 签名所需的纯算法原语（无浏览器依赖）。
// 实现依据：cv-cat/Spider_XHS mns.js / rap_crypto.js、Cloxl/xhshow、docs/xhs-web-signing-spec.md

declare const host: {
  md5Hex(message: string): string;
  randomHex(numBytes: number): string;
  nowMillis(): number;
};

// ---------- 字节工具 ----------

export type Bytes = number[];

const te = new TextEncoder();

export function utf8(s: string): Bytes {
  return Array.from(te.encode(s));
}

export function utf8Len(s: string): number {
  return te.encode(s).length;
}

export function hexToBytes(hex: string): Bytes {
  const out: Bytes = [];
  for (let i = 0; i + 1 < hex.length; i += 2) {
    out.push(parseInt(hex.slice(i, i + 2), 16) & 0xff);
  }
  return out;
}

export function bytesToHex(b: ArrayLike<number>): string {
  let out = "";
  for (let i = 0; i < b.length; i++) {
    out += (b[i] & 0xff).toString(16).padStart(2, "0");
  }
  return out;
}

export function le32(n: number): Bytes {
  n >>>= 0;
  return [n & 0xff, (n >>> 8) & 0xff, (n >>> 16) & 0xff, (n >>> 24) & 0xff];
}

export function be32(n: number): Bytes {
  n >>>= 0;
  return [(n >>> 24) & 0xff, (n >>> 16) & 0xff, (n >>> 8) & 0xff, n & 0xff];
}

export function le64(n: number | bigint): Bytes {
  const out: Bytes = [];
  let b = BigInt(n);
  for (let i = 0; i < 8; i++) {
    out.push(Number(b & 0xffn));
    b >>= 8n;
  }
  return out;
}

export function be64(n: number | bigint): Bytes {
  const out: Bytes = [];
  let b = BigInt(n);
  for (let i = 7; i >= 0; i--) {
    out[i] = Number(b & 0xffn);
    b >>= 8n;
  }
  return out;
}

export function bytesToStrLatin1(b: ArrayLike<number>): string {
  let s = "";
  for (let i = 0; i < b.length; i++) s += String.fromCharCode(b[i] & 0xff);
  return s;
}

export function md5Bytes(s: string): Bytes {
  return hexToBytes(host.md5Hex(s));
}

export function md5Hex(s: string): string {
  return host.md5Hex(s);
}

export function randBytes(n: number): Bytes {
  const hex = host.randomHex(n);
  return hexToBytes(hex);
}

export function rand32(): number {
  const b = randBytes(4);
  return ((b[0] | (b[1] << 8) | (b[2] << 16) | (b[3] << 24)) >>> 0);
}

// ---------- Base64（标准 + 自定义字母表） ----------

const B64_STD = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

export const B64_XS = "ZmserbBoHQtNP+wOcza/LpngG8yJq42KWYj0DSfdikx3VT16IlUAFM97hECvuRX5";
export const B64_MNS = "MfgqrsbcyzPQRStuvC7mn501HIJBo2DEFTKdeNOwxWXYZap89+/A4UVLhijkl63G";
export const B58_MNS0101 = "NOPQRStuvwxWXYZabcyz012DEFTKLMdefghijkl4563GHIJBC7mnop89+/";

export function b64WithAlphabet(bytes: ArrayLike<number>, alphabet: string): string {
  let out = "";
  for (let i = 0; i < bytes.length; i += 3) {
    const b0 = bytes[i];
    const b1 = i + 1 < bytes.length ? bytes[i + 1] : undefined;
    const b2 = i + 2 < bytes.length ? bytes[i + 2] : undefined;
    out += alphabet[b0 >> 2];
    out += alphabet[((b0 & 3) << 4) | ((b1 || 0) >> 4)];
    if (b1 === undefined) {
      out += "==";
      break;
    }
    out += alphabet[((b1 & 15) << 2) | ((b2 || 0) >> 6)];
    if (b2 === undefined) {
      out += "=";
      break;
    }
    out += alphabet[b2 & 63];
  }
  return out;
}

export function b64Std(bytes: ArrayLike<number>): string {
  return b64WithAlphabet(bytes, B64_STD);
}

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

// 自定义 Base58（mns0101），前导零字节编码为 '1'
export function b58Custom(bytes: ArrayLike<number>): string {
  let value = 0n;
  for (let i = 0; i < bytes.length; i++) value = (value << 8n) | BigInt(bytes[i] & 0xff);
  let body = "";
  while (value > 0n) {
    body = B58_MNS0101[Number(value % 58n)] + body;
    value /= 58n;
  }
  let zeros = 0;
  for (let i = 0; i < bytes.length && bytes[i] === 0; i++) zeros++;
  return "1".repeat(zeros) + body;
}

// ---------- CRC32 / xxHash32 / murmur3 ----------

const CRC_TABLE: number[] = (() => {
  const t: number[] = [];
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) {
      c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    }
    t.push(c >>> 0);
  }
  return t;
})();

export function crc32(data: ArrayLike<number>): number {
  let c = 0xffffffff;
  for (let i = 0; i < data.length; i++) {
    c = CRC_TABLE[(c ^ data[i]) & 0xff] ^ (c >>> 8);
  }
  return (c ^ 0xffffffff) >>> 0;
}

export function crc32Str(s: string): number {
  return crc32(utf8(s));
}

// x-s-common.x9：CRC32 变体，输出有符号 int32
export function gens9(s: string): number {
  let c = 0xffffffff;
  const b = utf8(s);
  for (let i = 0; i < b.length; i++) {
    c = CRC_TABLE[(c ^ b[i]) & 0xff] ^ (c >>> 8);
  }
  return (0xffffffff ^ c ^ 0xedb88320) | 0;
}

const XXH_P1 = 0x9e3779b1;
const XXH_P2 = 0x85ebca77;
const XXH_P3 = 0xc2b2ae3d;
const XXH_P4 = 0x27d4eb2f;
const XXH_P5 = 0x165667b1;

function rotl32(x: number, r: number): number {
  return ((x << r) | (x >>> (32 - r))) | 0;
}

function xxhRound(acc: number, lane: number): number {
  acc = (acc + Math.imul(lane, XXH_P2)) | 0;
  acc = rotl32(acc, 13);
  acc = Math.imul(acc, XXH_P1) | 0;
  return acc | 0;
}

export function xxHash32(data: ArrayLike<number>, seed: number): number {
  const len = data.length;
  let h: number;
  let i = 0;
  if (len >= 16) {
    let v1 = (seed + XXH_P1 + XXH_P2) | 0;
    let v2 = (seed + XXH_P2) | 0;
    let v3 = seed | 0;
    let v4 = (seed - XXH_P1) | 0;
    for (; i + 16 <= len; i += 16) {
      v1 = xxhRound(v1, readU32LE(data, i));
      v2 = xxhRound(v2, readU32LE(data, i + 4));
      v3 = xxhRound(v3, readU32LE(data, i + 8));
      v4 = xxhRound(v4, readU32LE(data, i + 12));
    }
    h = (rotl32(v1, 1) + rotl32(v2, 7) + rotl32(v3, 12) + rotl32(v4, 18)) | 0;
  } else {
    h = (seed + XXH_P5) | 0;
  }
  h = (h + len) | 0;
  for (; i + 4 <= len; i += 4) {
    h = (h + Math.imul(readU32LE(data, i), XXH_P3)) | 0;
    h = Math.imul(rotl32(h, 17), XXH_P4) | 0;
  }
  for (; i < len; i++) {
    h = (h + Math.imul(data[i] & 0xff, XXH_P5)) | 0;
    h = Math.imul(rotl32(h, 11), XXH_P1) | 0;
  }
  h ^= h >>> 15;
  h = Math.imul(h, XXH_P2) | 0;
  h ^= h >>> 13;
  h = Math.imul(h, XXH_P3) | 0;
  h ^= h >>> 16;
  return h >>> 0;
}

function readU32LE(d: ArrayLike<number>, o: number): number {
  return (d[o] | (d[o + 1] << 8) | (d[o + 2] << 16) | (d[o + 3] << 24)) | 0;
}

export function xxHash32Str(s: string, seed = 0): number {
  return xxHash32(utf8(s), seed >>> 0);
}

// murmur3 x86_32（xy-direction；seed 是初始 h）
export function murmur3_32(key: string, seed: number): number {
  const data = utf8(key);
  const len = data.length;
  let h = seed | 0;
  const c1 = 0xcc9e2d51;
  const c2 = 0x1b873593;
  let i = 0;
  for (; i + 4 <= len; i += 4) {
    let k = readU32LE(data, i);
    k = Math.imul(k, c1);
    k = rotl32(k, 15);
    k = Math.imul(k, c2);
    h ^= k;
    h = rotl32(h, 13);
    h = (Math.imul(h, 5) + 0xe6546b64) | 0;
  }
  let k = 0;
  const rem = len & 3;
  for (let j = rem; j > 0; j--) {
    k = (k << 8) | data[i + j - 1];
  }
  if (rem) {
    k = Math.imul(k, c1);
    k = rotl32(k, 15);
    k = Math.imul(k, c2);
    h ^= k;
  }
  h ^= len;
  h ^= h >>> 16;
  h = Math.imul(h, 0x85ebca6b);
  h ^= h >>> 13;
  h = Math.imul(h, 0xc2b2ae35);
  h ^= h >>> 16;
  return h >>> 0;
}

// ---------- SHA-1 ----------

export function sha1Bytes(data: ArrayLike<number>): Bytes {
  const ml = data.length * 8;
  const msg: Bytes = Array.from(data as Bytes);
  msg.push(0x80);
  while (msg.length % 64 !== 56) msg.push(0);
  // 64-bit big-endian length（输入远小于 2^53）
  const hi = Math.floor(ml / 0x100000000);
  const lo = ml >>> 0;
  msg.push((hi >>> 24) & 0xff, (hi >>> 16) & 0xff, (hi >>> 8) & 0xff, hi & 0xff);
  msg.push((lo >>> 24) & 0xff, (lo >>> 16) & 0xff, (lo >>> 8) & 0xff, lo & 0xff);

  let h0 = 0x67452301;
  let h1 = 0xefcdab89;
  let h2 = 0x98badcfe;
  let h3 = 0x10325476;
  let h4 = 0xc3d2e1f0;
  const w: number[] = new Array(80);
  for (let off = 0; off < msg.length; off += 64) {
    for (let i = 0; i < 16; i++) {
      const o = off + i * 4;
      w[i] = ((msg[o] << 24) | (msg[o + 1] << 16) | (msg[o + 2] << 8) | msg[o + 3]) | 0;
    }
    for (let i = 16; i < 80; i++) {
      w[i] = rotl32(w[i - 3] ^ w[i - 8] ^ w[i - 14] ^ w[i - 16], 1);
    }
    let a = h0, b = h1, c = h2, d = h3, e = h4;
    for (let i = 0; i < 80; i++) {
      let f: number, k: number;
      if (i < 20) {
        f = (b & c) | (~b & d);
        k = 0x5a827999;
      } else if (i < 40) {
        f = b ^ c ^ d;
        k = 0x6ed9eba1;
      } else if (i < 60) {
        f = (b & c) | (b & d) | (c & d);
        k = 0x8f1bbcdc;
      } else {
        f = b ^ c ^ d;
        k = 0xca62c1d6;
      }
      const t = (rotl32(a, 5) + f + e + k + w[i]) | 0;
      e = d;
      d = c;
      c = rotl32(b, 30);
      b = a;
      a = t;
    }
    h0 = (h0 + a) | 0;
    h1 = (h1 + b) | 0;
    h2 = (h2 + c) | 0;
    h3 = (h3 + d) | 0;
    h4 = (h4 + e) | 0;
  }
  const out: Bytes = [];
  for (const h of [h0, h1, h2, h3, h4]) {
    out.push((h >>> 24) & 0xff, (h >>> 16) & 0xff, (h >>> 8) & 0xff, h & 0xff);
  }
  return out;
}

// ---------- RC4（b1） ----------

export function rc4(data: ArrayLike<number>, key: ArrayLike<number>): Bytes {
  const s: number[] = new Array(256);
  for (let i = 0; i < 256; i++) s[i] = i;
  let j = 0;
  for (let i = 0; i < 256; i++) {
    j = (j + s[i] + key[i % key.length]) & 0xff;
    const t = s[i];
    s[i] = s[j];
    s[j] = t;
  }
  const out: Bytes = [];
  let x = 0, y = 0;
  for (let i = 0; i < data.length; i++) {
    x = (x + 1) & 0xff;
    y = (y + s[x]) & 0xff;
    const t = s[x];
    s[x] = s[y];
    s[y] = t;
    out.push((data[i] ^ s[(s[x] + s[y]) & 0xff]) & 0xff);
  }
  return out;
}

// ---------- XXTEA（mns0201） ----------

export const MNS0201_DELTA = 0x3c6ef373; // 1013904243 非标准 golden-ratio
const MNS0201_KEY_STR = "e6483ca2a1eed5e3";

export function toWordsLE(bytes: ArrayLike<number>, includeLength: boolean): number[] {
  const e = bytes.length;
  let a = e >> 2;
  if (e & 3) a++;
  const t = new Array(a + (includeLength ? 1 : 0)).fill(0);
  if (includeLength) t[a] = e;
  for (let o = 0; o < e; o++) {
    t[o >> 2] = (t[o >> 2] | ((bytes[o] & 0xff) << ((o & 3) << 3))) | 0;
  }
  return t;
}

export function fromWordsLE(words: number[]): Bytes {
  const a = words.length << 2;
  const f = new Array<number>(a);
  for (let i = 0; i < a; i++) {
    f[i] = (words[i >> 2] >>> ((i & 3) << 3)) & 0xff;
  }
  return f;
}

function xxteaMx(sum: number, y: number, z: number, p: number, e: number, k: number[]): number {
  return ((((z >>> 5) ^ (y << 2)) + ((y >>> 3) ^ (z << 4))) ^
    (((sum ^ y) + (k[(p & 3) ^ e] ^ z)))) | 0;
}

export function xxteaEncrypt(v: number[], k: number[]): number[] {
  const n = v.length;
  if (n < 2) return v;
  const nn = n - 1;
  let rounds = Math.floor(6 + 52 / n);
  let sum = 0;
  let y: number, z = v[nn], e: number, p: number;
  while (rounds-- > 0) {
    sum = (sum + MNS0201_DELTA) | 0;
    e = (sum >>> 2) & 3;
    for (p = 0; p < nn; p++) {
      y = v[p + 1];
      z = v[p] = (v[p] + xxteaMx(sum, y, z, p, e, k)) | 0;
    }
    y = v[0];
    z = v[nn] = (v[nn] + xxteaMx(sum, y, z, nn, e, k)) | 0;
  }
  return v;
}

export function mns0201Key(): number[] {
  let kb = utf8(MNS0201_KEY_STR);
  if (kb.length < 16) kb = kb.concat(new Array(16 - kb.length).fill(0));
  return toWordsLE(kb, false);
}

// ---------- AES-128 ECB（自研 S-box 可换） ----------

// RAP 自研 S-box（rap_crypto.js）
export const RAP_SBOX: number[] = [
  122, 1, 88, 224, 80, 78, 2, 121, 29, 75, 83, 218, 107, 72, 212, 82, 237, 119, 18, 33, 20, 21, 236, 16,
  24, 229, 185, 241, 12, 8, 252, 125, 249, 205, 181, 200, 230, 55, 38, 135, 86, 186, 184, 43, 173,
  240, 104, 247, 139, 141, 211, 94, 54, 77, 46, 146, 49, 130, 242, 41, 112, 61, 45, 215, 182, 64,
  178, 67, 68, 128, 120, 210, 13, 73, 74, 9, 99, 108, 7, 58, 158, 213, 6, 198, 225, 98, 244, 52, 36,
  89, 169, 87, 42, 0, 62, 23, 44, 10, 26, 66, 250, 147, 190, 220, 245, 179, 106, 19, 232, 3, 199,
  151, 187, 115, 118, 134, 227, 70, 114, 71, 208, 5, 76, 56, 124, 31, 129, 171, 117, 81, 235, 243,
  50, 116, 17, 143, 132, 137, 156, 113, 34, 126, 157, 207, 63, 145, 105, 101, 60, 109, 150, 162,
  152, 153, 51, 57, 154, 202, 195, 159, 160, 188, 228, 163, 164, 84, 127, 167, 168, 4, 111, 93,
  172, 183, 39, 175, 176, 40, 65, 174, 180, 110, 11, 27, 223, 142, 48, 177, 254, 144, 97, 96, 192,
  203, 92, 14, 239, 22, 131, 234, 32, 233, 201, 85, 196, 69, 133, 204, 30, 170, 103, 138, 123, 53,
  214, 25, 216, 217, 194, 219, 148, 221, 28, 222, 166, 255, 248, 191, 91, 90, 15, 231, 193, 189,
  209, 102, 197, 37, 238, 140, 226, 95, 136, 161, 59, 165, 246, 206, 149, 47, 100, 35, 251, 253,
  79, 155,
];

// 标准 AES S-box（XYW_ 回退签名用）
export const AES_SBOX_STD: number[] = [
  0x63, 0x7c, 0x77, 0x7b, 0xf2, 0x6b, 0x6f, 0xc5, 0x30, 0x01, 0x67, 0x2b, 0xfe, 0xd7, 0xab, 0x76,
  0xca, 0x82, 0xc9, 0x7d, 0xfa, 0x59, 0x47, 0xf0, 0xad, 0xd4, 0xa2, 0xaf, 0x9c, 0xa4, 0x72, 0xc0,
  0xb7, 0xfd, 0x93, 0x26, 0x36, 0x3f, 0xf7, 0xcc, 0x34, 0xa5, 0xe5, 0xf1, 0x71, 0xd8, 0x31, 0x15,
  0x04, 0xc7, 0x23, 0xc3, 0x18, 0x96, 0x05, 0x9a, 0x07, 0x12, 0x80, 0xe2, 0xeb, 0x27, 0xb2, 0x75,
  0x09, 0x83, 0x2c, 0x1a, 0x1b, 0x6e, 0x5a, 0xa0, 0x52, 0x3b, 0xd6, 0xb3, 0x29, 0xe3, 0x2f, 0x84,
  0x53, 0xd1, 0x00, 0xed, 0x20, 0xfc, 0xb1, 0x5b, 0x6a, 0xcb, 0xbe, 0x39, 0x4a, 0x4c, 0x58, 0xcf,
  0xd0, 0xef, 0xaa, 0xfb, 0x43, 0x4d, 0x33, 0x85, 0x45, 0xf9, 0x02, 0x7f, 0x50, 0x3c, 0x9f, 0xa8,
  0x51, 0xa3, 0x40, 0x8f, 0x92, 0x9d, 0x38, 0xf5, 0xbc, 0xb6, 0xda, 0x21, 0x10, 0xff, 0xf3, 0xd2,
  0xcd, 0x0c, 0x13, 0xec, 0x5f, 0x97, 0x44, 0x17, 0xc4, 0xa7, 0x7e, 0x3d, 0x64, 0x5d, 0x19, 0x73,
  0x60, 0x81, 0x4f, 0xdc, 0x22, 0x2a, 0x90, 0x88, 0x46, 0xee, 0xb8, 0x14, 0xde, 0x5e, 0x0b, 0xdb,
  0xe0, 0x32, 0x3a, 0x0a, 0x49, 0x06, 0x24, 0x5c, 0xc2, 0xd3, 0xac, 0x62, 0x91, 0x95, 0xe4, 0x79,
  0xe7, 0xc8, 0x37, 0x6d, 0x8d, 0xd5, 0x4e, 0xa9, 0x6c, 0x56, 0xf4, 0xea, 0x65, 0x7a, 0xae, 0x08,
  0xba, 0x78, 0x25, 0x2e, 0x1c, 0xa6, 0xb4, 0xc6, 0xe8, 0xdd, 0x74, 0x1f, 0x4b, 0xbd, 0x8b, 0x8a,
  0x70, 0x3e, 0xb5, 0x66, 0x48, 0x03, 0xf6, 0x0e, 0x61, 0x35, 0x57, 0xb9, 0x86, 0xc1, 0x1d, 0x9e,
  0xe1, 0xf8, 0x98, 0x11, 0x69, 0xd9, 0x8e, 0x94, 0x9b, 0x1e, 0x87, 0xe9, 0xce, 0x55, 0x28, 0xdf,
  0x8c, 0xa1, 0x89, 0x0d, 0xbf, 0xe6, 0x42, 0x68, 0x41, 0x99, 0x2d, 0x0f, 0xb0, 0x54, 0xbb, 0x16,
];

const AES_RCON = [0x01, 0x02, 0x04, 0x08, 0x10, 0x20, 0x40, 0x80, 0x1b, 0x36];

function aesXtime(a: number): number {
  return ((a << 1) ^ (a & 0x80 ? 0x1b : 0)) & 0xff;
}

function aesMul(a: number, b: number): number {
  let r = 0;
  let aa = a;
  let bb = b;
  while (bb) {
    if (bb & 1) r ^= aa;
    aa = aesXtime(aa);
    bb >>>= 1;
  }
  return r & 0xff;
}

// AES 密钥扩展（仅加密路径，128-bit key，10 轮）
function aesExpandKey(key: ArrayLike<number>, sbox: number[]): number[] {
  const w: number[] = new Array(176);
  for (let i = 0; i < 16; i++) w[i] = key[i] & 0xff;
  let bytes = 16;
  let rcon = 0;
  let t0 = w[13], t1 = w[14], t2 = w[15], t3 = w[12];
  while (bytes < 176) {
    t0 = w[bytes - 4];
    t1 = w[bytes - 3];
    t2 = w[bytes - 2];
    t3 = w[bytes - 1];
    if (bytes % 16 === 0) {
      const tmp = [sbox[t1], sbox[t2], sbox[t3], sbox[t0]];
      t0 = tmp[0] ^ AES_RCON[rcon++];
      t1 = tmp[1];
      t2 = tmp[2];
      t3 = tmp[3];
    }
    w[bytes] = w[bytes - 16] ^ t0;
    w[bytes + 1] = w[bytes - 15] ^ t1;
    w[bytes + 2] = w[bytes - 14] ^ t2;
    w[bytes + 3] = w[bytes - 13] ^ t3;
    bytes += 4;
  }
  return w;
}

function aesEncryptBlock(block: ArrayLike<number>, w: number[], sbox: number[]): Bytes {
  const s: number[] = new Array(16);
  for (let i = 0; i < 16; i++) s[i] = (block[i] & 0xff) ^ w[i];
  for (let round = 1; round < 10; round++) {
    // SubBytes
    for (let i = 0; i < 16; i++) s[i] = sbox[s[i]];
    // ShiftRows
    let t: number;
    t = s[1]; s[1] = s[5]; s[5] = s[9]; s[9] = s[13]; s[13] = t;
    t = s[3]; s[3] = s[15]; s[15] = s[11]; s[11] = s[7]; s[7] = t;
    t = s[2]; s[2] = s[10]; s[10] = t; t = s[6]; s[6] = s[14]; s[14] = t;
    // MixColumns
    for (let c = 0; c < 4; c++) {
      const i = c * 4;
      const a0 = s[i], a1 = s[i + 1], a2 = s[i + 2], a3 = s[i + 3];
      s[i] = aesMul(a0, 2) ^ aesMul(a1, 3) ^ a2 ^ a3;
      s[i + 1] = a0 ^ aesMul(a1, 2) ^ aesMul(a2, 3) ^ a3;
      s[i + 2] = a0 ^ a1 ^ aesMul(a2, 2) ^ aesMul(a3, 3);
      s[i + 3] = aesMul(a0, 3) ^ a1 ^ a2 ^ aesMul(a3, 2);
    }
    const off = round * 16;
    for (let i = 0; i < 16; i++) s[i] ^= w[off + i];
  }
  // final round
  for (let i = 0; i < 16; i++) s[i] = sbox[s[i]];
  let t: number;
  t = s[1]; s[1] = s[5]; s[5] = s[9]; s[9] = s[13]; s[13] = t;
  t = s[3]; s[3] = s[15]; s[15] = s[11]; s[11] = s[7]; s[7] = t;
  t = s[2]; s[2] = s[10]; s[10] = t; t = s[6]; s[6] = s[14]; s[14] = t;
  const off = 160;
  for (let i = 0; i < 16; i++) s[i] ^= w[off + i];
  return s;
}

// AES-128 ECB 加密（输入需为 16 字节倍数；不做 padding）
export function aes128EcbEncrypt(data: ArrayLike<number>, key: ArrayLike<number>, sbox?: number[]): Bytes {
  const sb = sbox || AES_SBOX_STD;
  const w = aesExpandKey(key, sb);
  const out: Bytes = [];
  for (let i = 0; i < data.length; i += 16) {
    const block = aesEncryptBlock(data.slice(i, i + 16), w, sb);
    for (const b of block) out.push(b);
  }
  return out;
}

// ---------- X25519（RFC 7748，BigInt 实现，用于 webSsk 握手） ----------

const P25519 = (1n << 255n) - 19n;
const A24 = 121665n;

function feMod(x: bigint): bigint {
  const r = x % P25519;
  return r >= 0n ? r : r + P25519;
}

export function x25519(scalar: ArrayLike<number>, u: ArrayLike<number>): Bytes {
  const k = scalar.slice(0, 32);
  k[0] &= 248;
  k[31] &= 127;
  k[31] |= 64;
  let scalarInt = 0n;
  for (let i = 31; i >= 0; i--) scalarInt = (scalarInt << 8n) | BigInt(k[i] & 0xff);
  let uInt = 0n;
  for (let i = 31; i >= 0; i--) uInt = (uInt << 8n) | BigInt(u[i] & 0xff);

  let x1 = uInt;
  let x2 = 1n, z2 = 0n, x3 = uInt, z3 = 1n;
  let swap = 0n;
  for (let t = 254; t >= 0; t--) {
    const kt = (scalarInt >> BigInt(t)) & 1n;
    swap ^= kt;
    if (swap === 1n) {
      [x2, x3] = [x3, x2];
      [z2, z3] = [z3, z2];
    }
    swap = kt;
    const a = feMod(x2 + z2);
    const aa = feMod(a * a);
    const b = feMod(x2 - z2);
    const bb = feMod(b * b);
    const e = feMod(aa - bb);
    const c = feMod(x3 + z3);
    const d = feMod(x3 - z3);
    const da = feMod(d * a);
    const cb = feMod(c * b);
    x3 = feMod((da + cb) * (da + cb));
    z3 = feMod(x1 * feMod(da - cb) * feMod(da - cb));
    x2 = feMod(aa * bb);
    z2 = feMod(e * feMod(aa + feMod(A24 * e)));
  }
  if (swap === 1n) {
    [x2, x3] = [x3, x2];
    [z2, z3] = [z3, z2];
  }
  const result = feMod(x2 * fePow(z2, P25519 - 2n));
  const out: Bytes = [];
  for (let i = 0; i < 32; i++) {
    out.push(Number((result >> BigInt(i * 8)) & 0xffn));
  }
  return out;
}

function fePow(b: bigint, e: bigint): bigint {
  let r = 1n;
  let base = feMod(b);
  let exp = e;
  while (exp > 0n) {
    if (exp & 1n) r = feMod(r * base);
    base = feMod(base * base);
    exp >>= 1n;
  }
  return r;
}

export function x25519PublicKey(priv: ArrayLike<number>): Bytes {
  const u = new Array(32).fill(0);
  u[0] = 9;
  return x25519(priv, u);
}

// ---------- AES-256-GCM 解密（webSsk，仅需 decrypt） ----------

const GCM_R = 0xe1000000000000000000000000000000n;

function ghash(h: bigint, data: ArrayLike<number>): bigint {
  let y = 0n;
  const n = Math.ceil(data.length / 16);
  for (let i = 0; i < n; i++) {
    let block = 0n;
    for (let j = 0; j < 16; j++) {
      const idx = i * 16 + j;
      const byte = idx < data.length ? BigInt(data[idx] & 0xff) : 0n;
      block |= byte << BigInt((15 - j) * 8);
    }
    y = gcmMul(y ^ block, h);
  }
  return y;
}

function gcmMul(x: bigint, y: bigint): bigint {
  let z = 0n;
  let v = y;
  for (let i = 0; i < 128; i++) {
    if ((x >> BigInt(127 - i)) & 1n) z ^= v;
    v = (v & 1n) ? (v >> 1n) ^ GCM_R : v >> 1n;
  }
  return z;
}

function inc32(counter: bigint): bigint {
  const low = (counter & 0xffffffffn) + 1n;
  return (counter & ~0xffffffffn) | (low & 0xffffffffn);
}

function aes256ExpandKey(key: ArrayLike<number>): number[] {
  // AES-256: 14 rounds, 240 bytes round key
  const w: number[] = new Array(240);
  for (let i = 0; i < 32; i++) w[i] = key[i] & 0xff;
  let bytes = 32;
  let rcon = 0;
  while (bytes < 240) {
    let t0 = w[bytes - 4], t1 = w[bytes - 3], t2 = w[bytes - 2], t3 = w[bytes - 1];
    if (bytes % 32 === 0) {
      const r = [AES_SBOX_STD[t1], AES_SBOX_STD[t2], AES_SBOX_STD[t3], AES_SBOX_STD[t0]];
      t0 = r[0] ^ AES_RCON[rcon++];
      t1 = r[1];
      t2 = r[2];
      t3 = r[3];
    } else if (bytes % 32 === 16) {
      t0 = AES_SBOX_STD[t0];
      t1 = AES_SBOX_STD[t1];
      t2 = AES_SBOX_STD[t2];
      t3 = AES_SBOX_STD[t3];
    }
    w[bytes] = w[bytes - 32] ^ t0;
    w[bytes + 1] = w[bytes - 31] ^ t1;
    w[bytes + 2] = w[bytes - 30] ^ t2;
    w[bytes + 3] = w[bytes - 29] ^ t3;
    bytes += 4;
  }
  return w;
}

function aes256EncryptBlock(block: ArrayLike<number>, w: number[]): Bytes {
  const s: number[] = new Array(16);
  for (let i = 0; i < 16; i++) s[i] = (block[i] & 0xff) ^ w[i];
  for (let round = 1; round < 14; round++) {
    for (let i = 0; i < 16; i++) s[i] = AES_SBOX_STD[s[i]];
    let t: number;
    t = s[1]; s[1] = s[5]; s[5] = s[9]; s[9] = s[13]; s[13] = t;
    t = s[3]; s[3] = s[15]; s[15] = s[11]; s[11] = s[7]; s[7] = t;
    t = s[2]; s[2] = s[10]; s[10] = t; t = s[6]; s[6] = s[14]; s[14] = t;
    for (let c = 0; c < 4; c++) {
      const i = c * 4;
      const a0 = s[i], a1 = s[i + 1], a2 = s[i + 2], a3 = s[i + 3];
      s[i] = aesMul(a0, 2) ^ aesMul(a1, 3) ^ a2 ^ a3;
      s[i + 1] = a0 ^ aesMul(a1, 2) ^ aesMul(a2, 3) ^ a3;
      s[i + 2] = a0 ^ a1 ^ aesMul(a2, 2) ^ aesMul(a3, 3);
      s[i + 3] = aesMul(a0, 3) ^ a1 ^ a2 ^ aesMul(a3, 2);
    }
    const off = round * 16;
    for (let i = 0; i < 16; i++) s[i] ^= w[off + i];
  }
  for (let i = 0; i < 16; i++) s[i] = AES_SBOX_STD[s[i]];
  let t: number;
  t = s[1]; s[1] = s[5]; s[5] = s[9]; s[9] = s[13]; s[13] = t;
  t = s[3]; s[3] = s[15]; s[15] = s[11]; s[11] = s[7]; s[7] = t;
  t = s[2]; s[2] = s[10]; s[10] = t; t = s[6]; s[6] = s[14]; s[14] = t;
  const off = 224;
  for (let i = 0; i < 16; i++) s[i] ^= w[off + i];
  return s;
}

function bytesToBigInt(b: ArrayLike<number>): bigint {
  let v = 0n;
  for (let i = 0; i < b.length; i++) v = (v << 8n) | BigInt(b[i] & 0xff);
  return v;
}

function bigIntToBytes(v: bigint, len: number): Bytes {
  const out: Bytes = new Array(len).fill(0);
  for (let i = len - 1; i >= 0; i--) {
    out[i] = Number(v & 0xffn);
    v >>= 8n;
  }
  return out;
}

// AES-256-GCM 解密：nonce 12B，ct + tag(16B)。失败抛错。
export function aes256GcmDecrypt(
  key: ArrayLike<number>,
  nonce: ArrayLike<number>,
  ct: ArrayLike<number>,
  tag: ArrayLike<number>,
): Bytes {
  const w = aes256ExpandKey(key);
  const j0 = bytesToBigInt(nonce) << 32n | 1n; // 96-bit nonce → J0 = nonce||1
  const h = bytesToBigInt(aes256EncryptBlock(new Array(16).fill(0), w));
  // decrypt CTR
  const pt: Bytes = [];
  let ctr = inc32(j0);
  for (let i = 0; i < ct.length; i += 16) {
    const ks = aes256EncryptBlock(bigIntToBytes(ctr, 16), w);
    const n = Math.min(16, ct.length - i);
    for (let j = 0; j < n; j++) pt.push((ct[i + j] ^ ks[j]) & 0xff);
    ctr = inc32(ctr);
  }
  // verify tag: E(J0) ^ GHASH(len(AAD=0)||len(C))
  const lenBlock = be64(0n).concat(be64(BigInt(ct.length) * 8n));
  const s = ghash(h, Array.from(ct as Bytes).concat(lenBlock));
  const tagCalc = bytesToBigInt(aes256EncryptBlock(bigIntToBytes(j0, 16), w)) ^ s;
  const tagWant = bytesToBigInt(tag);
  if (tagCalc !== tagWant) {
    throw new Error("xhs: aes-gcm tag mismatch");
  }
  return pt;
}

// ---------- GZIP（x-rap-param 内嵌压缩） ----------

// 固定 Huffman deflate（无压缩，直接存块）；对 ≤ 几 KB 负载足够
export function gzipStore(data: ArrayLike<number>): Bytes {
  // raw deflate：存储块序列
  const deflate: Bytes = [];
  let off = 0;
  while (off < data.length || (off === 0 && data.length === 0)) {
    const chunkLen = Math.min(65535, data.length - off);
    const last = off + chunkLen >= data.length;
    deflate.push(last ? 0x01 : 0x00);
    deflate.push(chunkLen & 0xff, (chunkLen >> 8) & 0xff);
    deflate.push((~chunkLen) & 0xff, ((~chunkLen) >> 8) & 0xff);
    for (let i = 0; i < chunkLen; i++) deflate.push(data[off + i] & 0xff);
    off += chunkLen;
    if (data.length === 0) break;
  }
  const crc = crc32(data);
  const isize = data.length >>> 0;
  const out: Bytes = [0x1f, 0x8b, 0x08, 0x00, 0, 0, 0, 0, 0x00, 0x03];
  for (const b of deflate) out.push(b);
  for (const b of le32(crc)) out.push(b);
  for (const b of le32(isize)) out.push(b);
  return out;
}

// ---------- XHS 自研 DEFLATE（上游 pc_js/deflate.js 逐字节移植） ----------
// 简单贪婪 LZ77（window=128, maxMatch=5, minMatch=3）+ 动态 Huffman。
// 服务端只校验 gzip 可解压；此实现与浏览器 deflate 输出同族。

const LEN_BASE = [3, 4, 5, 6, 7, 8, 9, 10, 11, 13, 15, 17, 19, 23, 27, 31, 35, 43, 51, 59, 67, 83, 99, 115, 131, 163, 195, 227, 258];
const LEN_EXTRA = [0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 0];
const DIST_BASE = [1, 2, 3, 4, 5, 7, 9, 13, 17, 25, 33, 49, 65, 97, 129, 193, 257, 385, 513, 769, 1025, 1537, 2049, 3073, 4097, 6145, 8193, 12289, 16385, 24577];
const DIST_EXTRA = [0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7, 8, 8, 9, 9, 10, 10, 11, 11, 12, 12, 13, 13];
const CLC_ORDER = [16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15];

function lenToCode(l: number): { code: number; extra: number; extraBits: number } {
  for (let i = 0; i < LEN_BASE.length; i++) {
    if (l >= LEN_BASE[i] && (i === LEN_BASE.length - 1 || l < LEN_BASE[i + 1])) {
      return { code: 257 + i, extra: LEN_EXTRA[i], extraBits: l - LEN_BASE[i] };
    }
  }
  throw new Error("bad len " + l);
}

function distToCode(d: number): { code: number; extra: number; extraBits: number } {
  for (let i = 0; i < DIST_BASE.length; i++) {
    if (d >= DIST_BASE[i] && (i === DIST_BASE.length - 1 || d < DIST_BASE[i + 1])) {
      return { code: i, extra: DIST_EXTRA[i], extraBits: d - DIST_BASE[i] };
    }
  }
  throw new Error("bad dist " + d);
}

interface LzToken { t: "M" | "L" | "END"; len?: number; dist?: number; v?: number }

function lz77Tokenize(input: ArrayLike<number>, maxMatchLen = 5, minMatchLen = 3, windowSize = 128): LzToken[] {
  const tokens: LzToken[] = [];
  let pos = 0;
  while (pos < input.length) {
    let bestLen = 0, bestDist = 0;
    const searchStart = Math.max(0, pos - windowSize);
    for (let back = pos - 1; back >= searchStart; back--) {
      const dist = pos - back;
      let len = 0;
      const maxLen = Math.min(maxMatchLen, input.length - pos);
      while (len < maxLen && input[back + len] === input[pos + len]) len++;
      if (len >= minMatchLen && len > bestLen) {
        bestLen = len; bestDist = dist;
        if (len === maxMatchLen) break;
      }
    }
    if (bestLen >= minMatchLen) {
      tokens.push({ t: "M", len: bestLen, dist: bestDist });
      pos += bestLen;
    } else {
      tokens.push({ t: "L", v: input[pos] });
      pos++;
    }
  }
  tokens.push({ t: "END" });
  return tokens;
}

interface HNode { freq: number; sym: number; left: HNode | null; right: HNode | null }

// 标准 Huffman + maxBits 溢出修正（pako/zlib gen_bitlen 同款）
function buildHuffmanLengths(freqs: number[], maxBits = 15): number[] {
  const n = freqs.length;
  const nodes: HNode[] = [];
  for (let i = 0; i < n; i++) if (freqs[i] > 0) nodes.push({ freq: freqs[i], sym: i, left: null, right: null });
  if (nodes.length === 0) return new Array(n).fill(0);
  if (nodes.length === 1) {
    const lens = new Array(n).fill(0);
    lens[nodes[0].sym] = 1;
    return lens;
  }
  const heap: HNode[] = nodes.slice();
  heap.sort((a, b) => a.freq - b.freq);
  while (heap.length > 1) {
    const a = heap.shift() as HNode;
    const b = heap.shift() as HNode;
    const parent: HNode = { freq: a.freq + b.freq, sym: -1, left: a, right: b };
    let idx = 0;
    while (idx < heap.length && heap[idx].freq <= parent.freq) idx++;
    heap.splice(idx, 0, parent);
  }
  const lens = new Array(n).fill(0);
  const depths = new Array(n).fill(0);
  const walk = (node: HNode, depth: number): void => {
    if (node.sym >= 0) { lens[node.sym] = depth || 1; depths[node.sym] = depth || 1; return; }
    walk(node.left as HNode, depth + 1);
    walk(node.right as HNode, depth + 1);
  };
  walk(heap[0], 0);

  let overflow = 0;
  for (let i = 0; i < n; i++) if (lens[i] > maxBits) overflow++;
  if (overflow === 0) return lens;

  const blCount = new Array(maxBits + 1).fill(0);
  for (let i = 0; i < n; i++) {
    if (lens[i]) blCount[Math.min(lens[i], maxBits)]++;
  }
  do {
    let bits = maxBits - 1;
    while (blCount[bits] === 0) bits--;
    blCount[bits]--;
    blCount[bits + 1] += 2;
    blCount[maxBits]--;
    overflow -= 2;
  } while (overflow > 0);

  const leaves = nodes
    .map((node) => ({ sym: node.sym, freq: node.freq, depth: depths[node.sym] }))
    .sort((a, b) => (a.freq - b.freq) || (a.depth - b.depth) || (a.sym - b.sym));
  const out = new Array(n).fill(0);
  let h = 0;
  for (let bits = maxBits; bits !== 0; bits--) {
    let cnt = blCount[bits];
    while (cnt !== 0) {
      const leaf = leaves[h++];
      out[leaf.sym] = bits;
      cnt--;
    }
  }
  return out;
}

function buildCanonical(lens: number[]): number[] {
  const maxLen = Math.max.apply(null, lens.concat([0]));
  const blCount = new Array(maxLen + 1).fill(0);
  for (const l of lens) if (l) blCount[l]++;
  const nextCode = new Array(maxLen + 1).fill(0);
  let code = 0;
  for (let bits = 1; bits <= maxLen; bits++) {
    code = (code + blCount[bits - 1]) << 1;
    nextCode[bits] = code;
  }
  const codes = new Array(lens.length).fill(0);
  for (let n = 0; n < lens.length; n++) {
    if (lens[n]) {
      codes[n] = nextCode[lens[n]];
      nextCode[lens[n]]++;
    }
  }
  return codes;
}

class DeflateBitWriter {
  chunks: number[] = [];
  buf = 0;
  nbits = 0;
  writeBits(val: number, n: number): void {
    this.buf |= (val << this.nbits) >>> 0;
    this.nbits += n;
    while (this.nbits >= 8) {
      this.chunks.push(this.buf & 0xff);
      this.buf >>>= 8;
      this.nbits -= 8;
    }
  }
  writeCode(code: number, len: number): void {
    let rev = 0;
    for (let i = 0; i < len; i++) {
      rev |= (((code >> (len - 1 - i)) & 1) << i);
    }
    this.writeBits(rev, len);
  }
  flush(): Bytes {
    if (this.nbits > 0) {
      this.chunks.push(this.buf & 0xff);
      this.buf = 0; this.nbits = 0;
    }
    return this.chunks;
  }
}

interface RleSym { sym: number; extra?: number; extraBits?: number }

function rleCodeLens(lens: number[]): RleSym[] {
  const rle: RleSym[] = [];
  let i = 0;
  while (i < lens.length) {
    const cur = lens[i];
    let jmp = 1;
    while (i + jmp < lens.length && lens[i + jmp] === cur) jmp++;
    let run = jmp;
    if (cur === 0) {
      while (run >= 11) {
        const r = Math.min(run, 138);
        rle.push({ sym: 18, extra: r - 11, extraBits: 7 });
        run -= r;
      }
      while (run >= 3) {
        const r = Math.min(run, 10);
        rle.push({ sym: 17, extra: r - 3, extraBits: 3 });
        run -= r;
      }
      while (run > 0) { rle.push({ sym: 0 }); run--; }
    } else {
      rle.push({ sym: cur });
      run--;
      while (run >= 3) {
        const r = Math.min(run, 6);
        rle.push({ sym: 16, extra: r - 3, extraBits: 2 });
        run -= r;
      }
      while (run > 0) { rle.push({ sym: cur }); run--; }
    }
    i += jmp;
  }
  return rle;
}

export function encodeDeflate(input: ArrayLike<number>): Bytes {
  const tokens = lz77Tokenize(input);

  const litFreq = new Array(286).fill(0);
  const distFreq = new Array(30).fill(0);
  litFreq[256] = 1; // END
  for (const t of tokens) {
    if (t.t === "L") litFreq[t.v as number]++;
    else if (t.t === "M") {
      const lc = lenToCode(t.len as number);
      litFreq[lc.code]++;
      const dc = distToCode(t.dist as number);
      distFreq[dc.code]++;
    }
  }

  const litLens = buildHuffmanLengths(litFreq, 15);
  const distLens = buildHuffmanLengths(distFreq, 15);

  let hlitMax = 256;
  for (let i = 285; i > 256; i--) if (litLens[i]) { hlitMax = i; break; }
  const HLIT = hlitMax - 256;
  let hdistMax = 0;
  for (let i = 29; i > 0; i--) if (distLens[i]) { hdistMax = i; break; }
  const HDIST = hdistMax;

  const litLensTrim = litLens.slice(0, HLIT + 257);
  const distLensTrim = distLens.slice(0, HDIST + 1);

  const combined = litLensTrim.concat(distLensTrim);
  const rle = rleCodeLens(combined);

  const clenFreq = new Array(19).fill(0);
  for (const r of rle) clenFreq[r.sym]++;
  const clenLens = buildHuffmanLengths(clenFreq, 7);

  let HCLEN = 0;
  for (let i = 18; i >= 4; i--) if (clenLens[CLC_ORDER[i]]) { HCLEN = i - 3; break; }

  const litCodes = buildCanonical(litLensTrim);
  const distCodes = buildCanonical(distLensTrim);
  const clenCodes = buildCanonical(clenLens);

  const bw = new DeflateBitWriter();
  bw.writeBits(1, 1);       // BFINAL
  bw.writeBits(2, 2);       // BTYPE=10 dynamic
  bw.writeBits(HLIT, 5);
  bw.writeBits(HDIST, 5);
  bw.writeBits(HCLEN, 4);
  for (let i = 0; i < HCLEN + 4; i++) bw.writeBits(clenLens[CLC_ORDER[i]], 3);

  for (const r of rle) {
    bw.writeCode(clenCodes[r.sym], clenLens[r.sym]);
    if (r.sym === 16) bw.writeBits(r.extra as number, 2);
    else if (r.sym === 17) bw.writeBits(r.extra as number, 3);
    else if (r.sym === 18) bw.writeBits(r.extra as number, 7);
  }

  for (const t of tokens) {
    if (t.t === "L") {
      bw.writeCode(litCodes[t.v as number], litLensTrim[t.v as number]);
    } else if (t.t === "M") {
      const lc = lenToCode(t.len as number);
      bw.writeCode(litCodes[lc.code], litLensTrim[lc.code]);
      if (lc.extra) bw.writeBits(lc.extraBits, lc.extra);
      const dc = distToCode(t.dist as number);
      bw.writeCode(distCodes[dc.code], distLensTrim[dc.code]);
      if (dc.extra) bw.writeBits(dc.extraBits, dc.extra);
    } else if (t.t === "END") {
      bw.writeCode(litCodes[256], litLensTrim[256]);
    }
  }

  return bw.flush();
}

// 上游 encodeGzip：动态 Huffman deflate + gzip 头（mtime 可指定）
export function encodeGzip(input: ArrayLike<number>, mtime = 0): Bytes {
  const deflate = encodeDeflate(input);
  const out: Bytes = [0x1f, 0x8b, 0x08, 0x00];
  for (const b of le32(mtime >>> 0)) out.push(b);
  out.push(0x00, 0x03);
  for (const b of deflate) out.push(b);
  for (const b of le32(crc32(input))) out.push(b);
  for (const b of le32(input.length >>> 0)) out.push(b);
  return out;
}

// ---------- 杂项 ----------

export function randomString(n: number, alphabet: string): string {
  let s = "";
  const b = randBytes(n);
  for (let i = 0; i < n; i++) s += alphabet[b[i] % alphabet.length];
  return s;
}

export const ALPHABET36 = "0123456789abcdefghijklmnopqrstuvwxyz";

export function uuid4(): string {
  const b = randBytes(16);
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  const h = bytesToHex(b);
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
}

// ---------- atob/btoa（Latin-1，供服务端 JS 程序宿主环境使用） ----------

export function atobLatin1(s: string): string {
  const b = b64StdDecode(String(s));
  return bytesToStrLatin1(b);
}

export function btoaLatin1(s: string): string {
  const b: Bytes = [];
  for (let i = 0; i < s.length; i++) b.push(s.charCodeAt(i) & 0xff);
  return b64Std(b);
}

// ---------- DES-ECB ZeroPadding（webprofile profileData） ----------

const DES_IP = [
  58, 50, 42, 34, 26, 18, 10, 2, 60, 52, 44, 36, 28, 20, 12, 4,
  62, 54, 46, 38, 30, 22, 14, 6, 64, 56, 48, 40, 32, 24, 16, 8,
  57, 49, 41, 33, 25, 17, 9, 1, 59, 51, 43, 35, 27, 19, 11, 3,
  61, 53, 45, 37, 29, 21, 13, 5, 63, 55, 47, 39, 31, 23, 15, 7,
];
const DES_FP = [
  40, 8, 48, 16, 56, 24, 64, 32, 39, 7, 47, 15, 55, 23, 63, 31,
  38, 6, 46, 14, 54, 22, 62, 30, 37, 5, 45, 13, 53, 21, 61, 29,
  36, 4, 44, 12, 52, 20, 60, 28, 35, 3, 43, 11, 51, 19, 59, 27,
  34, 2, 42, 10, 50, 18, 58, 26, 33, 1, 41, 9, 49, 17, 57, 25,
];
const DES_E = [
  32, 1, 2, 3, 4, 5, 4, 5, 6, 7, 8, 9, 8, 9, 10, 11,
  12, 13, 12, 13, 14, 15, 16, 17, 16, 17, 18, 19, 20, 21, 20, 21,
  22, 23, 24, 25, 24, 25, 26, 27, 28, 29, 28, 29, 30, 31, 32, 1,
];
const DES_P = [
  16, 7, 20, 21, 29, 12, 28, 17, 1, 15, 23, 26, 5, 18, 31, 10,
  2, 8, 24, 14, 32, 27, 3, 9, 19, 13, 30, 6, 22, 11, 4, 25,
];
const DES_PC1_L = [57, 49, 41, 33, 25, 17, 9, 1, 58, 50, 42, 34, 26, 18, 10, 2, 59, 51, 43, 35, 27, 19, 11, 3, 60, 52, 44, 36];
const DES_PC1_R = [63, 55, 47, 39, 31, 23, 15, 7, 62, 54, 46, 38, 30, 22, 14, 6, 61, 53, 45, 37, 29, 21, 13, 5, 28, 20, 12, 4];
const DES_PC2 = [
  14, 17, 11, 24, 1, 5, 3, 28, 15, 6, 21, 10,
  23, 19, 12, 4, 26, 8, 16, 7, 27, 20, 13, 2,
  41, 52, 31, 37, 47, 55, 30, 40, 51, 45, 33, 48,
  44, 49, 39, 56, 34, 53, 46, 42, 50, 36, 29, 32,
];
const DES_SHIFTS = [1, 1, 2, 2, 2, 2, 2, 2, 1, 2, 2, 2, 2, 2, 2, 1];
const DES_SBOX: number[][] = [
  [14, 4, 13, 1, 2, 15, 11, 8, 3, 10, 6, 12, 5, 9, 0, 7, 0, 15, 7, 4, 14, 2, 13, 1, 10, 6, 12, 11, 9, 5, 3, 8, 4, 1, 14, 8, 13, 6, 2, 11, 15, 12, 9, 7, 3, 10, 5, 0, 15, 12, 8, 2, 4, 9, 1, 7, 5, 11, 3, 14, 10, 0, 6, 13],
  [15, 1, 8, 14, 6, 11, 3, 4, 9, 7, 2, 13, 12, 0, 5, 10, 3, 13, 4, 7, 15, 2, 8, 14, 12, 0, 1, 10, 6, 9, 11, 5, 0, 14, 7, 11, 10, 4, 13, 1, 5, 8, 12, 6, 9, 3, 2, 15, 13, 8, 10, 1, 3, 15, 4, 2, 11, 6, 7, 12, 0, 5, 14, 9],
  [10, 0, 9, 14, 6, 3, 15, 5, 1, 13, 12, 7, 11, 4, 2, 8, 13, 7, 0, 9, 3, 4, 6, 10, 2, 8, 5, 14, 12, 11, 15, 1, 13, 6, 4, 9, 8, 15, 3, 0, 11, 1, 2, 12, 5, 10, 14, 7, 1, 10, 13, 0, 6, 9, 8, 7, 4, 15, 14, 3, 11, 5, 2, 12],
  [7, 13, 14, 3, 0, 6, 9, 10, 1, 2, 8, 5, 11, 12, 4, 15, 13, 8, 11, 5, 6, 15, 0, 3, 4, 7, 2, 12, 1, 10, 14, 9, 10, 6, 9, 0, 12, 11, 7, 13, 15, 1, 3, 14, 5, 2, 8, 4, 3, 15, 0, 6, 10, 1, 13, 8, 9, 4, 5, 11, 12, 7, 2, 14],
  [2, 12, 4, 1, 7, 10, 11, 6, 8, 5, 3, 15, 13, 0, 14, 9, 14, 11, 2, 12, 4, 7, 13, 1, 5, 0, 15, 10, 3, 9, 8, 6, 4, 2, 1, 11, 10, 13, 7, 8, 15, 9, 12, 5, 6, 3, 0, 14, 11, 8, 12, 7, 1, 14, 2, 13, 6, 15, 0, 9, 10, 4, 5, 3],
  [12, 1, 10, 15, 9, 2, 6, 8, 0, 13, 3, 4, 14, 7, 5, 11, 10, 15, 4, 2, 7, 12, 9, 5, 6, 1, 13, 14, 0, 11, 3, 8, 9, 14, 15, 5, 2, 8, 12, 3, 7, 0, 4, 10, 1, 13, 11, 6, 4, 3, 2, 12, 9, 5, 15, 10, 11, 14, 1, 7, 6, 0, 8, 13],
  [4, 11, 2, 14, 15, 0, 8, 13, 3, 12, 9, 7, 5, 10, 6, 1, 13, 0, 11, 7, 4, 9, 1, 10, 14, 3, 5, 12, 2, 15, 8, 6, 1, 4, 11, 13, 12, 3, 7, 14, 10, 15, 6, 8, 0, 5, 9, 2, 6, 11, 13, 8, 1, 4, 10, 7, 9, 5, 0, 15, 14, 2, 3, 12],
  [13, 2, 8, 4, 6, 15, 11, 1, 10, 9, 3, 14, 5, 0, 12, 7, 1, 15, 13, 8, 10, 3, 7, 4, 12, 5, 6, 11, 0, 14, 9, 2, 7, 11, 4, 1, 9, 12, 14, 2, 0, 6, 10, 13, 15, 3, 5, 8, 2, 1, 14, 7, 4, 10, 8, 13, 15, 12, 9, 0, 3, 5, 6, 11],
];

function desPermute(block: number[], table: number[]): number[] {
  // block: 64 位数组（bit 序），table 为 1-based 位置表
  const out: number[] = new Array(table.length);
  for (let i = 0; i < table.length; i++) out[i] = block[table[i] - 1];
  return out;
}

function bytesToBits(b: ArrayLike<number>): number[] {
  const bits: number[] = [];
  for (let i = 0; i < b.length; i++) {
    for (let j = 7; j >= 0; j--) bits.push((b[i] >>> j) & 1);
  }
  return bits;
}

function bitsToBytes(bits: number[]): Bytes {
  const out: Bytes = [];
  for (let i = 0; i + 7 < bits.length; i += 8) {
    let v = 0;
    for (let j = 0; j < 8; j++) v = (v << 1) | bits[i + j];
    out.push(v & 0xff);
  }
  return out;
}

function rotl28(half: number[], n: number): number[] {
  return half.slice(n).concat(half.slice(0, n));
}

function desSubKeys(key: ArrayLike<number>): number[][] {
  const keyBits = bytesToBits(key);
  let c = desPermute(keyBits, DES_PC1_L);
  let d = desPermute(keyBits, DES_PC1_R);
  const keys: number[][] = [];
  for (let r = 0; r < 16; r++) {
    c = rotl28(c, DES_SHIFTS[r]);
    d = rotl28(d, DES_SHIFTS[r]);
    keys.push(desPermute(c.concat(d), DES_PC2));
  }
  return keys;
}

function desRound(r: number[], key48: number[]): number[] {
  const expanded = desPermute(r, DES_E); // 48 位
  const xored: number[] = expanded.map((b, i) => b ^ key48[i]);
  const out32: number[] = [];
  for (let box = 0; box < 8; box++) {
    const off = box * 6;
    const row = (xored[off] << 1) | xored[off + 5];
    const col = (xored[off + 1] << 3) | (xored[off + 2] << 2) | (xored[off + 3] << 1) | xored[off + 4];
    const v = DES_SBOX[box][row * 16 + col];
    out32.push((v >>> 3) & 1, (v >>> 2) & 1, (v >>> 1) & 1, v & 1);
  }
  return desPermute(out32, DES_P);
}

export function desEncryptBlock(block: ArrayLike<number>, subKeys: number[][]): Bytes {
  const ip = desPermute(bytesToBits(block), DES_IP);
  let l = ip.slice(0, 32);
  let r = ip.slice(32, 64);
  for (let round = 0; round < 16; round++) {
    const f = desRound(r, subKeys[round]);
    const newR = l.map((b, i) => b ^ f[i]);
    l = r;
    r = newR;
  }
  return bitsToBytes(desPermute(r.concat(l), DES_FP));
}

// DES-ECB ZeroPadding（CryptoJS DES.encrypt ECB + ZeroPadding 等价：
// 明文不足 8B 倍数补 0，整倍数不再追加整块）
export function desEcbEncryptZeroPad(data: ArrayLike<number>, key: ArrayLike<number>): Bytes {
  const keys = desSubKeys(key);
  const padded = Array.from(data as Bytes).slice();
  while (padded.length % 8 !== 0) padded.push(0);
  const out: Bytes = [];
  for (let i = 0; i < padded.length; i += 8) {
    out.push(...desEncryptBlock(padded.slice(i, i + 8), keys));
  }
  return out;
}
