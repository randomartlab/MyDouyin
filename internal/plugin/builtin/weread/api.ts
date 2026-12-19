// api.ts — 微信读书 Web API 客户端。
// 端点与加密流程逆向自 weread.qq.com web reader（webpack chunk 模块 0x65a/0x9c），
// 算法实现见 crypto.ts / chapter.ts。

import {
  chapterContentParams, decryptFragments, xhtmlContent, splitLines, ChapterImage,
} from "./chapter";
import { encodeE, sortedQS, chapterSign } from "./crypto";

declare const host: {
  config(): { baseUrl: string; proxyUrl: string; direct: boolean };
  md5Hex(message: string): string;
  sha256Hex(message: string): string;
  randomHex(numBytes: number): string;
  nowMillis(): number;
  sleepMillis?(ms: number): void; // 2026-12-18 后的 App 才有
  kvGet(key: string): string | undefined;
  kvSet(key: string, value: string | null | undefined): void;
  getCookieHeader(rawUrl: string): string;
  importCookie(rawCookie: string, targetUrl?: string): void;
  clearCookies(): void;
};

export const WR = "https://weread.qq.com";
export const UA =
  "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/155.0.0.0 Safari/537.36";

// 测试 mock：非默认 baseUrl 全量接管
export function apiBase(): string {
  const b = (host.config().baseUrl || "").trim().replace(/\/+$/, "");
  if (!b || b === WR) return WR;
  return b;
}

export class ApiError extends Error {
  code: number;
  constructor(code: number, message: string) {
    super(message);
    this.code = code;
  }
}

export function cookieHeader(url: string): string {
  return host.getCookieHeader(url) || "";
}

export function signedIn(): boolean {
  return /wr_skey=/.test(cookieHeader(apiBase() + "/web/user")) &&
    /wr_vid=/.test(cookieHeader(apiBase() + "/web/user"));
}

function cookieValue(header: string, key: string): string {
  const parts = header.split(";");
  for (const part of parts) {
    const p = part.trim();
    if (p.indexOf(key + "=") === 0) return p.slice(key.length + 1);
  }
  return "";
}

export function userVid(): string {
  return cookieValue(cookieHeader(apiBase() + "/web/user"), "wr_vid");
}

// 正文和进度上报的签名带时间戳：比服务器快 3 秒起，每一章（免费章、导入的书也一样）都回空，
// 慢 5 分钟以内照常（2026-12-19 实测，#1051）。所以不信本机时钟，按响应头 Date 校时：
// 它向下取整到秒、又晚一个往返，算出来只会略慢。kv 里的供还没发过请求的 worker 用。
let clockOffset: number | undefined;

function noteServerDate(date: string | null): void {
  const at = Date.parse(date || "");
  if (isNaN(at)) return;
  const offset = at - host.nowMillis();
  if (Math.abs(offset - Number(host.kvGet("clock_offset") || 0)) > 2000) host.kvSet("clock_offset", String(offset));
  clockOffset = offset;
}

export function serverNow(): number {
  const offset = clockOffset !== undefined ? clockOffset : Number(host.kvGet("clock_offset") || 0);
  return host.nowMillis() + (offset || 0);
}

async function rawRequest(
  method: string,
  url: string,
  body?: unknown,
  extraHeaders?: Record<string, string>,
  timeoutMs?: number,
): Promise<{ status: number; text: string }> {
  const headers: Record<string, string> = {
    "User-Agent": UA,
    "Accept": "application/json, text/plain, */*",
    "Accept-Language": "zh-CN,zh;q=0.9",
    "Cookie": cookieHeader(url),
    "Origin": WR,
  };
  if (extraHeaders) {
    for (const k of Object.keys(extraHeaders)) headers[k] = extraHeaders[k];
  }
  const init: any = { method, headers, redirect: "follow" };
  if (body !== undefined) {
    headers["Content-Type"] = "application/json;charset=UTF-8";
    init.body = JSON.stringify(body);
  }
  if (!timeoutMs) {
    const resp = await fetch(url, init);
    noteServerDate(resp.headers.get("date"));
    return { status: resp.status, text: await resp.text() };
  }
  const ac = new AbortController();
  const timer = setTimeout(() => ac.abort(), timeoutMs);
  try {
    const resp = await fetch(url, { ...init, signal: ac.signal });
    noteServerDate(resp.headers.get("date"));
    return { status: resp.status, text: await resp.text() };
  } finally {
    clearTimeout(timer);
  }
}

function qs(params: Record<string, string | number>): string {
  const parts: string[] = [];
  for (const k of Object.keys(params)) {
    parts.push(encodeURIComponent(k) + "=" + encodeURIComponent(String(params[k])));
  }
  return parts.join("&");
}

// 未登录时书籍详情/目录/正文都回 -2010「用户不存在」，会话过期回 -2012；
// 只有搜索免登录。把这两种说成「要先登录」。
function errFor(out: any): ApiError {
  if (out.errCode === -2010 || out.errCode === -2012) {
    return new ApiError(out.errCode, "请先登录微信读书（导入 Cookie）后再看这本书；未登录只能搜索");
  }
  return new ApiError(out.errCode, out.errMsg || ("errCode " + out.errCode));
}

// wr_skey 只活约 1.5 小时，过期后接口回 -2012（有时 -2010）。网页版此时用 wr_rt Cookie
// POST /web/login/renewal {rq, ql} 换新的 wr_vid/wr_skey/wr_rt（Set-Cookie，宿主会存下）。
// ql 是 wr_ql Cookie 是否为 "1"，发错了服务端回 -2013 并清掉登录 Cookie。
// 回 -12013「继续购买需跳转到微信重新登录」也带着新 Cookie：网页在非购买页当作续上了。
// 同一个过期面只续一次，续不上就当未登录。
const SESSION_EXPIRED = [-2012, -2010];
const RENEWED_BUT_NOT_FOR_PAYMENT = -12013;

async function renewSession(path: string): Promise<boolean> {
  if (!signedIn()) return false;
  const ql = cookieValue(cookieHeader(apiBase() + "/web/user"), "wr_ql") === "1";
  try {
    const r = await rawRequest("POST", apiBase() + "/web/login/renewal", { rq: encodeURIComponent(path), ql });
    const out = JSON.parse(r.text || "{}");
    return out.succ === 1 || out.errCode === RENEWED_BUT_NOT_FOR_PAYMENT ||
      !(typeof out.errCode === "number" && out.errCode !== 0);
  } catch (e) {
    return false;
  }
}

function parseJSON(text: string): any {
  try {
    return JSON.parse(text);
  } catch (e) {
    throw new ApiError(-1, "响应不是 JSON: " + text.slice(0, 80));
  }
}

async function webCall(method: string, path: string, url: string, body: unknown, timeoutMs?: number): Promise<any> {
  for (let attempt = 0; ; attempt++) {
    const out = parseJSON((await rawRequest(method, url, body, undefined, timeoutMs)).text);
    if (typeof out.errCode !== "number" || out.errCode === 0) return out;
    if (SESSION_EXPIRED.indexOf(out.errCode) >= 0 && attempt === 0 && await renewSession(path)) continue;
    throw errFor(out);
  }
}

async function webGet(path: string, params: Record<string, string | number>, timeoutMs?: number): Promise<any> {
  const query = params ? qs(params) : "";
  return webCall("GET", path, apiBase() + path + (query ? "?" + query : ""), undefined, timeoutMs);
}

async function webPost(path: string, body: unknown): Promise<any> {
  return webCall("POST", path, apiBase() + path, body);
}

// coverURL：接口给的是小图 s_xxx.jpg（cdn.weread.qq.com / *.myqcloud.com），
// 同路径 t6_ 是清晰大图；偶尔是协议相对的 //host/…。
export function coverURL(raw: unknown): string {
  let u = String(raw || "").trim();
  if (u.startsWith("//")) u = "https:" + u;
  return u.replace(/\/s_([^/]+)$/, "/t6_$1");
}

// ---------- 账号 ----------

export interface WebUser {
  userVid: number;
  name: string;
  avatar: string;
  isPaying?: number;
}

export async function fetchUser(): Promise<WebUser> {
  const vid = userVid();
  if (!vid) throw new ApiError(-2012, "缺少 wr_vid，未登录");
  return webGet("/web/user", { userVid: vid });
}

export async function authStatus(): Promise<{ signedIn: boolean; account: string; vid: string }> {
  if (!signedIn()) return { signedIn: false, account: "", vid: "" };
  try {
    const u = await fetchUser();
    return { signedIn: true, account: u.name || "", vid: String(u.userVid || userVid()) };
  } catch (e) {
    return { signedIn: false, account: "", vid: "" };
  }
}

// ---------- 扫码登录（网页版同款） ----------
//
// getLoginUid 拿一个 uid，二维码内容是 https://weread.qq.com/web/confirm?uid=<uid>；
// getLoginInfo 是长轮询：未扫码时服务端挂 ~55s 后回 LOGIN_TIMEOUT（网页当作二维码失效），
// 确认后回 { succeed, webLoginVid, accessToken }，网页把它们写成 wr_vid / wr_skey Cookie。
// 扫码状态存在服务端（NEED_OTP 后网页带验证码用同一 uid 再轮询），所以轮询可以分段。

export const LOGIN_CONFIRM_URL = "https://weread.qq.com/web/confirm?uid=";

export async function getLoginUid(): Promise<string> {
  const out = await webGet("/api/auth/getLoginUid", {});
  if (!out || !out.uid) throw new ApiError(-1, "获取登录二维码失败，请刷新重试");
  return String(out.uid);
}

export interface LoginInfo {
  succeed: boolean;
  logicCode: string;
  webLoginVid: string;
  accessToken: string;
}

// 最多等 timeoutMs；到点没结果返回 null（下一次轮询接着等）。
export async function getLoginInfo(uid: string, otp: string, timeoutMs: number): Promise<LoginInfo | null> {
  let out: any;
  try {
    out = await webGet("/api/auth/getLoginInfo", { uid, otp }, timeoutMs);
  } catch (e) {
    if (e instanceof ApiError) throw e;
    return null; // 超时中止
  }
  return {
    succeed: !!out.succeed,
    logicCode: String(out.logicCode || ""),
    webLoginVid: out.webLoginVid ? String(out.webLoginVid) : "",
    accessToken: String(out.accessToken || ""),
  };
}

// ---------- 首页：大家都在看 + 榜单（未登录可用） ----------

export interface ListBook {
  bookId: string;
  title: string;
  author: string;
  cover: string;
  note: string; // 推荐语 / 在读人数等一行说明
}

function ratingNote(b: any): string {
  const r = Number(b && b.newRating);
  if (!r) return "";
  const title = b.newRatingDetail && b.newRatingDetail.title;
  return (title ? title + " · " : "") + "推荐值 " + (r / 10).toFixed(1) + "%";
}

// promoGuestId：网页为游客生成的推荐标识，同一会话内保持不变，换一批靠服务端轮换。
function promoGuestId(): string {
  let id = host.kvGet("promo_guest_id") || "";
  if (!id) {
    id = String(1e10 + Math.floor(Math.random() * 9e9));
    host.kvSet("promo_guest_id", id);
  }
  return id;
}

export async function fetchPromo(count: number): Promise<ListBook[]> {
  const out = await webGet("/api/promo/list", { promoGuestId: promoGuestId(), type: "recommend_web", count });
  return (out.books || []).map((b: any) => ({
    bookId: String(b.bookId || ""), title: b.title || "", author: b.author || "",
    cover: coverURL(b.cover), note: b.lPushName || ratingNote(b),
  })).filter((b: ListBook) => b.bookId);
}

export interface RankList {
  id: string;
  title: string;
  books: ListBook[];
}

export interface Category {
  id: string;
  title: string;
  count: number;
  cover: string;
}

// 榜单与分类里的一本书：推荐值优先（网页榜单就这么写），没有评分时写在读人数。
function rankedBook(x: any): ListBook {
  const b = x.bookInfo || x;
  const r = Number(b.newRating) || 0;
  const n = Number(x.readingCount) || 0;
  const note = r ? "推荐值 " + (r / 10).toFixed(1) + "%"
    : n ? (n >= 10000 ? (n / 10000).toFixed(1) + " 万人在读" : n + " 人在读") : "";
  return { bookId: String(b.bookId || ""), title: b.title || "", author: b.author || "", cover: coverURL(b.cover), note };
}

// /api/rank/indexPage 一次给齐首页的榜单（带 lectureBooks 的一组）和分类：
// 分类是另一组里 rank=0 的项，外加单独成组的男生/女生小说，共 22 个，与网页「查看全部 · 22 个」一致。
export async function fetchRanks(): Promise<{ lists: RankList[]; categories: Category[] }> {
  const out = await webGet("/api/rank/indexPage", {});
  const lists: RankList[] = [];
  const categories: Category[] = [];
  for (const group of out.data || []) {
    for (const c of group.categories || [group]) {
      if (!c || !c.CategoryId) continue;
      if (c.lectureBooks) {
        const books = c.lectureBooks.map(rankedBook).filter((b: ListBook) => b.bookId);
        if (books.length) lists.push({ id: String(c.CategoryId), title: c.title || "", books });
      } else if (!Number(c.rank) && c.title) {
        categories.push({
          id: String(c.CategoryId), title: c.title, count: Number(c.totalCount) || 0,
          cover: coverURL((c.covers || [])[0]),
        });
      }
    }
  }
  return { lists, categories };
}

// 榜单（rank=1）或分类的完整书单，每页 20 本，offset 即网页的 maxIndex。
export async function fetchCategoryBooks(id: string, rank: boolean, offset: number): Promise<{ books: ListBook[]; hasMore: boolean }> {
  const params: Record<string, string | number> = { maxIndex: offset };
  if (rank) params.rank = 1;
  const out = await webGet("/web/bookListInCategory/" + encodeURIComponent(id), params);
  return {
    books: (out.books || []).map(rankedBook).filter((b: ListBook) => b.bookId),
    hasMore: !!out.hasMore,
  };
}

// ---------- 书架 ----------

export interface ShelfBook {
  bookId: string;
  title: string;
  author: string;
  cover: string;
  format: string;
  finished: number;
  readProgress: number;
  readAt: number; // 毫秒：任一端最后一次上报进度的时间，没读过为 0
}

export async function fetchShelf(): Promise<ShelfBook[]> {
  const out = await webGet("/web/shelf/sync", { synckey: 0, teenmode: 0, lm: 0, lecture: 0 });
  const prog: Record<string, number> = {};
  const readAt: Record<string, number> = {};
  for (const p of out.bookProgress || []) {
    prog[p.bookId] = p.progress || 0;
    readAt[p.bookId] = (p.updateTime || 0) * 1000;
  }
  const books: ShelfBook[] = [];
  for (const b of out.books || []) {
    books.push({
      bookId: b.bookId, title: b.title || "", author: b.author || "",
      cover: coverURL(b.cover), format: b.format || "epub",
      finished: b.finished || 0, readProgress: prog[b.bookId] || 0, readAt: readAt[b.bookId] || 0,
    });
  }
  return books;
}

// 网页首页的「继续阅读」。reason「最近阅读」是登录的人最近读过、不在书架上的书，手机上读的也算；
// 「书架」的书架上有；没有 reason 的是凑满格子的推荐（2026-12-18 实测）。
export async function fetchRecentReads(): Promise<ListBook[]> {
  const out = await webGet("/api/storyfeed/getRecentBooks", { count: 50 });
  const books: ListBook[] = [];
  for (const it of out.items || []) {
    const b = it.book || {};
    if (it.reason !== "最近阅读" || !b.bookId) continue;
    books.push({ bookId: String(b.bookId), title: b.title || "", author: b.author || "", cover: coverURL(b.cover), note: "" });
  }
  return books;
}

// ---------- 搜索 ----------

export interface SearchBook {
  bookId: string;
  title: string;
  author: string;
  cover: string;
  intro?: string;
  category?: string;
}

export async function searchBooks(keyword: string, count: number, offset: number): Promise<SearchBook[]> {
  // 参数名是 keyword；传 query 服务端照样 200，但 books 恒为空（2026-12-17 实测）
  const out = await webGet("/web/search/global", {
    keyword, maxIdx: offset, fragmentSize: 120, count,
  });
  const books: SearchBook[] = [];
  for (const item of out.books || []) {
    const b = item.bookInfo || item;
    books.push({
      bookId: b.bookId || "", title: b.title || "", author: b.author || "",
      cover: coverURL(b.cover), intro: b.intro || "", category: b.category || "",
    });
  }
  return books;
}

// ---------- 详情与目录 ----------

export interface BookInfo {
  bookId: string;
  title: string;
  author: string;
  cover: string;
  intro: string;
  format: string;
  category?: string;
  publisher?: string;
  finished?: number;
  // 下架书（网页 isSoldOut：soldout 为 1 或 2）：没买过的章节付费会员也只给试读。
  soldOut: boolean;
}

export async function fetchBookInfo(bookId: string): Promise<BookInfo> {
  const out = await webGet("/web/book/info", { bookId });
  const b = out.bookId ? out : (out.bookInfo || out);
  return {
    bookId: b.bookId || bookId, title: b.title || "", author: b.author || "",
    cover: coverURL(b.cover), intro: b.intro || "",
    format: b.format || "epub", category: b.category, publisher: b.publisher,
    finished: b.finished, soldOut: b.soldout === 1 || b.soldout === 2,
  };
}

export interface ChapterMeta {
  chapterUid: number;
  chapterIdx?: number;
  title: string;
  level?: number;
  paid?: number;
  price?: number;
  wordCount?: number;
}

export async function fetchChapterInfos(bookId: string): Promise<ChapterMeta[]> {
  const out = await webPost("/web/book/chapterInfos", {
    bookIds: [bookId], synckeys: [0], teenmode: 0,
  });
  for (const d of out.data || []) {
    if (d.bookId === bookId) return d.updated || [];
  }
  return (out.data && out.data[0] && out.data[0].updated) || [];
}

// ---------- 章节正文（加密链） ----------

// fetchOneFragment posts one chapter fragment and returns the chk-stripped
// body, or "" for the empty/locked `{}` response.
async function fetchOneFragment(
  ep: string, bookId: string, chapterUid: number, st: number,
): Promise<string> {
  const ct = Math.floor(serverNow() / 1000);
  const rnd = Math.floor(Math.random() * 10000);
  const params = chapterContentParams(bookId, chapterUid, st, ct, rnd * rnd);
  const r = await rawRequest("POST", apiBase() + "/web/book/chapter/" + ep, params, {
    "Referer": WR + "/web/reader/" + params.b,
  });
  // 原文返回（含 MD5 前缀 / '{}' / errCode JSON），剥离统一在 chapter.stripFrag
  return (r.text || "").trim();
}

export interface ChapterText {
  paragraphs: string[];
  // offsets[i]：第 i 段在解密正文（epub 的 XHTML 原文 / txt 纯文本）里的字符位置，
  // 与网页阅读器进度里的 chapterOffset 同一单位。
  offsets: number[];
  images: ChapterImage[];
  empty: boolean;
  // preview：没买的付费章节，epub 也只回约 200 字的试读纯文本（没有标签，结尾「...」）。
  preview: boolean;
}

// probes[i] 是第 i 段在正文里找得到的开头（插图段用图片地址）。
function paragraphOffsets(source: string, probes: string[]): number[] {
  const out: number[] = [];
  let from = 0;
  for (const p of probes) {
    const probe = p.trim().slice(0, 6);
    const at = probe ? source.indexOf(probe, from) : -1;
    if (at >= 0) from = at;
    out.push(from);
  }
  return out;
}

// 一章正文最多取几次、每次隔多久：约四分之一的请求随机回空（txt 空串，epub 是 {}），
// 免费章也一样，而且成串来：立刻重取 4 次仍有 4/36 整章都空（2026-12-18 实测）。
const CHAPTER_TRIES = 4;
const CHAPTER_RETRY_MS = [300, 700, 1500];

// readChapterText fetches all fragments of one chapter concurrently and
// decrypts them into plain paragraphs. epub: e0+e1+e3 concatenated as one
// ciphertext stream; txt: t0+t1. wordCount is the chapter's in the
// table of contents, which tells a txt trial from the chapter.
export async function readChapterText(bookId: string, chapterUid: number, format: string, wordCount = 0): Promise<ChapterText> {
  const isTxt = format === "txt";
  const eps = isTxt ? ["t_0", "t_1"] : ["e_0", "e_1", "e_2", "e_3"];
  const fetchAll = () => Promise.all(eps.map((ep) => fetchOneFragment(ep, bookId, chapterUid, ep === "e_2" ? 1 : 0)));
  let bodies = await fetchAll();
  // 会话过期时碎片回 {"errCode":-2012}，续期后重取一次（否则会被当成未购买的锁定章）。
  if (bodies.some((b) => /"errCode"\s*:\s*-201[02]\b/.test(b)) && await renewSession("/web/reader/" + encodeE(bookId))) {
    bodies = await fetchAll();
  }
  // 正文的几段（epub 的 e0/e1/e3、txt 的 t0/t1）任一为空就重取：缺一段会解出乱码或半章，
  // 都空会被当成锁定章。
  const textAt = isTxt ? [0, 1] : [0, 1, 3];
  const missing = () => textAt.some((i) => !bodies[i] || bodies[i].charAt(0) === "{");
  for (let tries = 1; tries < CHAPTER_TRIES && missing(); tries++) {
    // 市场版也装在没有 sleepMillis 的旧 App 里，那里只能立刻重取。
    if (typeof host.sleepMillis === "function") host.sleepMillis(CHAPTER_RETRY_MS[tries - 1]);
    bodies = await fetchAll();
  }
  const keys = isTxt ? ["t0", "t1"] : ["e0", "e1", "e2", "e3"];
  const fragBodies: { [frag: string]: string } = {};
  for (let i = 0; i < keys.length; i++) {
    fragBodies[keys[i]] = bodies[i] || "";
  }
  const plain = decryptFragments(fragBodies, isTxt ? "txt" : "epub");
  const source = isTxt ? plain.text : plain.html;
  // txt 没买的付费章也只回几行试读（结尾「...」），不到目录字数的零头（实测 176/3078 字，整章是 2094/2096）。
  const preview = isTxt
    ? !!source && /\.\.\.\s*$/.test(source) && wordCount > 0 && source.length < wordCount / 2
    : !!plain.html && plain.html.indexOf("<") < 0;
  const { paragraphs, images } = isTxt || preview ? { paragraphs: splitLines(source), images: [] } : xhtmlContent(plain.html);
  // 段落在正文里的开头：插图段用图片地址，行内图（U+FFFC）之后的字在原文里隔着 <img>。
  const probes = paragraphs.map((p) => p.split("\uFFFC")[0]);
  for (const im of images) if (!im.inline) probes[im.index] = im.url;
  return { paragraphs, images, offsets: paragraphOffsets(source, probes), empty: plain.empty || !source, preview };
}

// ---------- 阅读进度 ----------
//
// 上报与网页阅读器 FETCH_READER_BOOK_READ 同款（2026-12-17 从 reader chunk 抓取）：
//   appId = wb + UA 前 12 段长度的个位数 + h + UA 滚动哈希
//   b/c   = e(bookId) / e(chapterUid)；ci 章序，co 章内字符偏移，sm 当前位置前 20 字，pr 全书百分比
//   rt    = 自上次上报以来的阅读秒数；ts 毫秒，rn 0..999，sg = sha256(ts + rn + token)
//   ps/pc = e(时间戳)，s = chapterSign(sortedQS(全部字段))
// token 来自 /web/getConfig（需登录）。

export function appIdFor(ua: string): string {
  let digits = "";
  const parts = ua.split(" ");
  for (let i = 0; i < Math.min(parts.length, 12); i++) digits += parts[i].length % 10;
  let h = 0;
  for (let i = 0; i < ua.length; i++) h = (131 * h + ua.charCodeAt(i)) & 0x7fffffff;
  return "wb" + digits + "h" + h;
}

async function readerToken(): Promise<string> {
  const cached = host.kvGet("reader_token") || "";
  if (cached) return cached;
  const out = await webGet("/web/getConfig", {});
  const token = String((out && (out.token || (out.data && out.data.token))) || "");
  if (token) host.kvSet("reader_token", token);
  return token;
}

export interface ReadPosition {
  chapterUid: number;
  chapterIdx: number;
  offset: number;   // 章内字符偏移
  summary: string;
  progress: number; // 全书百分比 0..100
}

export async function uploadProgress(bookId: string, pos: ReadPosition, readSeconds: number): Promise<void> {
  const token = await readerToken();
  const ts = serverNow();
  const now = Math.floor(ts / 1000);
  const rn = Math.floor(Math.random() * 1000);
  const body: Record<string, string | number> = {
    appId: appIdFor(UA),
    b: encodeE(bookId),
    c: encodeE(String(pos.chapterUid)),
    ci: pos.chapterIdx,
    co: pos.offset,
    sm: pos.summary,
    pr: pos.progress,
    rt: readSeconds,
    ts, rn,
    sg: host.sha256Hex("" + ts + rn + token),
    ct: now,
    ps: encodeE(String(now)),
    pc: encodeE(String(now)),
  };
  const strs: Record<string, string> = {};
  for (const k of Object.keys(body)) strs[k] = String(body[k]);
  body.s = chapterSign(sortedQS(strs));
  const out = await webPost("/web/book/read", body);
  if (!out || !out.succ) throw new ApiError(-1, "阅读进度未被接受");
}

export interface ServerProgress {
  chapterUid: number;
  offset: number;
  progress: number; // 全书百分比；txt 书没有，为 0
  updatedAt: number; // 毫秒：任一端最后一次上报的时间
}

// ---------- 书评 ----------

export interface Review {
  id: string;
  author: string;
  avatar: string;
  content: string;
  rating: number; // newRatingLevel：1 推荐、2 一般、3 不行，0 没打分
  createdAt: number; // 秒
  likes: number;
}

// /web/review/list 按时间倒序；maxIdx 不是游标而是偏移：回的是前 maxIdx+count 条
// （hasMore 总是 0），所以取一页要切掉前 offset 条，够不满一页就是到头了。
export async function fetchReviews(bookId: string, offset: number, count: number): Promise<{ reviews: Review[]; hasMore: boolean }> {
  const out = await webGet("/web/review/list", { bookId, listType: 3, maxIdx: offset, count, listMode: 2, synckey: 0 });
  const all: any[] = out.reviews || [];
  const reviews: Review[] = [];
  for (const r of all.slice(offset)) {
    const rv = r.review || {};
    const content = String(rv.content || "").trim();
    if (!content) continue;
    reviews.push({
      id: String(r.reviewId || rv.reviewId || ""),
      author: (rv.author && rv.author.name) || "",
      avatar: (rv.author && rv.author.avatar) || "",
      content,
      rating: rv.newRatingLevel || 0,
      createdAt: rv.createTime || 0,
      likes: r.likesCount || 0,
    });
  }
  return { reviews, hasMore: all.length >= offset + count };
}

// 服务端上的阅读位置（任一端上报的），没读过返回 null。
export async function fetchProgress(bookId: string): Promise<ServerProgress | null> {
  const out = await webGet("/web/book/getProgress", { bookId });
  const b = out && out.book;
  if (!b || !b.chapterUid) return null;
  return {
    chapterUid: Number(b.chapterUid), offset: Number(b.chapterOffset) || 0, progress: Number(b.progress) || 0,
    updatedAt: (Number(b.updateTime) || 0) * 1000,
  };
}

// ---------- 登录导入 ----------

export function importCookie(raw: string): void {
  // weread 的 cookie 全部钉在 weread.qq.com 域（测试 mock 时为 mock 的 baseUrl）
  host.importCookie(raw, apiBase() + "/");
}

export function logout(): void {
  host.clearCookies();
}

