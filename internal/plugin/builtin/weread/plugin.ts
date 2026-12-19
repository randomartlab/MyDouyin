// plugin.ts — 微信读书（MyWXRead）插件入口。
// 实现 MyDouyin 插件契约：homeFeed/browseCatalog/suggest/detail/episodes/
// readChapter/saveChapterProgress/authStatus/importCookie/logout。
// 正文解密链（encodeE/rollhash/chkStrip/dT）见 crypto.ts/chapter.ts，
// 端点与协议见 api.ts。

import {
  authStatus as apiAuthStatus, fetchShelf, searchBooks, fetchBookInfo,
  fetchChapterInfos, readChapterText, uploadProgress,
  importCookie as apiImportCookie, logout as apiLogout,
  fetchPromo, fetchRanks, getLoginUid, getLoginInfo, LOGIN_CONFIRM_URL, fetchProgress,
  fetchCategoryBooks, fetchReviews, fetchRecentReads,
} from "./api";
import type { ListBook, Category, Review, ShelfBook } from "./api";

declare const host: {
  config(): { baseUrl: string; proxyUrl: string; direct: boolean };
  md5Hex(message: string): string;
  randomHex(numBytes: number): string;
  nowMillis(): number;
  kvGet(key: string): string | undefined;
  kvSet(key: string, value: string | null | undefined): void;
  getCookieHeader(rawUrl: string): string;
  importCookie(rawCookie: string, targetUrl?: string): void;
  clearCookies(): void;
};

// ---------- 契约类型（与 internal/plugin/types.go 对齐） ----------

interface CatalogCard {
  id: string;
  work_id?: string;
  title: string;
  content_kind?: string;
  poster_url?: string;
  remarks?: string;
  description?: string;
  actors?: string[];
  score?: string;
  playable?: boolean;
  read_at?: number; // 毫秒：登录的人在任一端最后读它的时间（桌面的「继续阅读」用）
}

interface FeedSection {
  id: string;
  type?: string;
  title: string;
  subtitle?: string;
  more?: string; // 「查看全部」打开的书单，即 browseCatalog 的 filters.list
  cards: CatalogCard[];
}

interface EpisodeItem {
  id: string;
  number: number;
  title: string;
  token: string;
}

function cardOf(b: { bookId: string; title: string; author: string; cover: string }, remarks?: string): CatalogCard {
  return {
    id: b.bookId,
    work_id: b.bookId,
    title: b.title,
    content_kind: "book",
    poster_url: b.cover,
    remarks: remarks || "",
    actors: b.author ? [b.author] : [],
    playable: true,
  };
}

// ---------- 首页：照网页版 weread.qq.com 的版式 ----------
//
// 最近热搜（chips）→ 我的书架（tiles，登录后；继续阅读是桌面按本机阅读记录画的）→ 猜你喜欢（batch，一行加换一批）
// → 四个榜单（ranking，各 6 本）→ 分类（tiles）。任一来源失败只少一块，全部失败才报错。
// 「查看全部」是 section.more，分类卡片是 content_kind "list"，都由 browseCatalog 的 filters.list 打开。

const RANK_ORDER: { id: string; title: string; subtitle: string }[] = [
  { id: "rising", title: "飙升榜", subtitle: "微信读书用户近期热读的出版书" },
  { id: "newbook", title: "新书榜", subtitle: "最近 90 天出版的热门书籍" },
  { id: "all", title: "总榜", subtitle: "微信读书用户最喜爱的出版书" },
  { id: "newrating_publish", title: "神作榜", subtitle: "超过 500 人点评，推荐值≥ 90% 的出版书" },
];
const HOT_CHIPS = 4;
const PROMO_COUNT = 12;
const RANK_ROWS = 6;
const LIST_PAGE = 20;

function listCard(b: ListBook): CatalogCard {
  return cardOf(b, b.note);
}

function categoryCard(c: Category): CatalogCard {
  return {
    id: "cat:" + c.id, title: c.title, content_kind: "list", poster_url: c.cover,
    remarks: c.count ? c.count + " 本书籍" : "",
  };
}

// homeFeed 的入参是翻页 cursor；首页是单页，直接忽略。
export async function homeFeed(_cursor: string): Promise<any> {
  const auth = await apiAuthStatus();
  const [shelf, promo, ranks] = await Promise.allSettled([
    auth.signedIn ? fetchShelf() : Promise.resolve([]),
    fetchPromo(PROMO_COUNT),
    fetchRanks(),
  ]);
  if (shelf.status === "rejected" && promo.status === "rejected" && ranks.status === "rejected") {
    throw promo.reason;
  }
  const sections: FeedSection[] = [];
  const rankLists = ranks.status === "fulfilled" ? ranks.value.lists : [];
  const hot = rankLists.find((r) => r.id === "hot_search");
  if (hot) {
    sections.push({ id: "hot", type: "chips", title: "最近热搜", cards: hot.books.slice(0, HOT_CHIPS).map(listCard) });
  }
  if (shelf.status === "fulfilled" && shelf.value.length) {
    sections.push({ id: "shelf", type: "tiles", title: "我的书架", more: "shelf", cards: shelfOrder(shelf.value).map(shelfCard) });
  }
  if (promo.status === "fulfilled" && promo.value.length) {
    sections.push({ id: "promo", type: "batch", title: "猜你喜欢", cards: promo.value.map(listCard) });
  }
  for (const r of RANK_ORDER) {
    const list = rankLists.find((x) => x.id === r.id);
    if (list) {
      sections.push({
        id: "rank_" + r.id, type: "ranking", title: r.title, subtitle: r.subtitle, more: "rank:" + r.id,
        cards: list.books.slice(0, RANK_ROWS).map(listCard),
      });
    }
  }
  const cats = ranks.status === "fulfilled" ? ranks.value.categories : [];
  if (cats.length) {
    sections.push({ id: "categories", type: "tiles", title: "分类", cards: cats.map(categoryCard) });
  }
  return { sections, has_more: false };
}

// 书架：在读的排前面，卡片副标题写进度。
function shelfOrder<T extends { readProgress: number }>(books: T[]): T[] {
  const reading = (b: T) => b.readProgress > 0 && b.readProgress < 100;
  return books.filter(reading).concat(books.filter((b) => !reading(b)));
}

// 在读的书带上云端的最后阅读时间，桌面拿它和本机记录一起排「继续阅读」。
function shelfCard(b: ShelfBook): CatalogCard {
  const reading = b.readProgress > 0 && b.readProgress < 100;
  const card = cardOf(b, reading ? "已读 " + b.readProgress + "%" : b.finished ? "已完结" : "");
  if (reading && b.readAt > 0) card.read_at = b.readAt;
  return card;
}

// 「继续阅读」的云端记录（list "reading"，桌面回到前台时要）：书架上在读的书、网页标「最近阅读」的书
// （手机上读、不在书架上的），以及 books（桌面读过的书，逗号分隔）在任一端的最新进度。
// read_at 是任一端最后读它的时间，桌面拿它和本机记录比谁新。
const READING_CHECKS = 10;

async function readingList(books: string): Promise<any> {
  const [shelf, recent] = await Promise.allSettled([fetchShelf(), fetchRecentReads()]);
  if (shelf.status === "rejected" && recent.status === "rejected") throw shelf.reason;
  const cards: CatalogCard[] = [];
  const onShelf = new Set<string>();
  for (const b of shelf.status === "fulfilled" ? shelf.value : []) {
    onShelf.add(b.bookId);
    const card = shelfCard(b);
    if (card.read_at) cards.push(card);
  }
  const check = new Map<string, ListBook | null>();
  for (const b of recent.status === "fulfilled" ? recent.value : []) check.set(b.bookId, b);
  for (const id of books.split(",")) {
    if (id && !check.has(id)) check.set(id, null);
  }
  const ids = [...check.keys()].filter((id) => !onShelf.has(id)).slice(0, READING_CHECKS);
  const progress = await Promise.allSettled(ids.map((id) => fetchProgress(id)));
  ids.forEach((id, i) => {
    const r = progress[i];
    const sp = r.status === "fulfilled" ? r.value : null;
    if (!sp || !sp.updatedAt) return;
    const b = check.get(id) || { bookId: id, title: "", author: "", cover: "" };
    const card = cardOf(b, sp.progress > 0 ? "已读 " + sp.progress + "%" : "");
    card.read_at = sp.updatedAt;
    cards.push(card);
  });
  return { cards, page: 1, has_more: false };
}

// 「查看全部」与分类的完整书单：shelf → 整个书架；rank:<id> → 榜单；cat:<id> → 分类。
async function browseList(list: string, page: number): Promise<any> {
  if (list === "shelf") {
    return { cards: shelfOrder(await fetchShelf()).map(shelfCard), page: 1, has_more: false };
  }
  const at = list.indexOf(":");
  const kind = list.slice(0, at), id = list.slice(at + 1);
  if (at < 0 || !id || (kind !== "rank" && kind !== "cat")) throw new Error("不认识的书单：" + list);
  const out = await fetchCategoryBooks(id, kind === "rank", (page - 1) * LIST_PAGE);
  return { cards: out.books.map(listCard), page, has_more: out.hasMore };
}

// ---------- 书评（comments 能力） ----------

const REVIEW_PAGE = 20;
const RATING_LABEL = ["", "推荐", "一般", "不行"];

// cursor 是已经取到的条数；书评没有楼中楼回复。
export async function comments(workId: string, cursor: string, _root: string, _replyCursor: string): Promise<any> {
  const offset = parseInt(cursor || "0", 10) || 0;
  const page = await fetchReviews(workId, offset, REVIEW_PAGE);
  return {
    comments: page.reviews.map(reviewItem),
    cursor: page.hasMore ? String(offset + REVIEW_PAGE) : "",
    has_more: page.hasMore,
  };
}

function reviewItem(r: Review): any {
  return {
    id: r.id,
    author: r.author,
    avatar: r.avatar,
    text: r.content,
    time_text: [RATING_LABEL[r.rating] || "", dateText(r.createdAt)].filter(Boolean).join(" · "),
    like_count: r.likes,
  };
}

// 北京时间的日期，如 2026-12-05。
function dateText(sec: number): string {
  if (!sec) return "";
  const d = new Date((sec + 8 * 3600) * 1000);
  const pad = (n: number) => (n < 10 ? "0" : "") + n;
  return d.getUTCFullYear() + "-" + pad(d.getUTCMonth() + 1) + "-" + pad(d.getUTCDate());
}

// ---------- 搜索 ----------

export async function browseCatalog(q: any): Promise<any> {
  const list = (q && q.filters && q.filters.list) || "";
  if (list === "reading") return readingList(q.filters.books || "");
  if (list) return browseList(list, (q && q.page) || 1);
  const query = (q && (q.query || (q.filters && q.filters.query))) || "";
  if (!query) return { cards: [], page: 1, has_more: false };
  const page = q.page || 1;
  const limit = q.limit || 20;
  const books = await searchBooks(query, limit, (page - 1) * limit);
  return {
    cards: books.map((b) => cardOf(b, b.category || "")),
    page,
    has_more: books.length >= limit,
  };
}

export async function suggest(prefix: string): Promise<any[]> {
  if (!prefix || prefix.length < 2) return [];
  try {
    const books = await searchBooks(prefix, 5, 0);
    return books.map((b) => ({
      label: b.title,
      subtitle: b.author,
      variant_id: b.bookId,
      playable: true,
    }));
  } catch (e) {
    return [];
  }
}

// ---------- 详情与目录 ----------

// kv 缓存目录，readChapter 反查 uid↔index 用
function tocKey(bookId: string): string {
  return "toc_" + bookId;
}

function saveToc(bookId: string, chapters: any[]): void {
  try {
    host.kvSet(tocKey(bookId), JSON.stringify(chapters));
  } catch (e) { /* 目录过大时降级，readChapter 会重新拉 */ }
}

function loadToc(bookId: string): any[] | null {
  const raw = host.kvGet(tocKey(bookId));
  if (!raw) return null;
  try {
    return JSON.parse(raw);
  } catch (e) {
    return null;
  }
}

// 正文解密要按 epub/txt 分流，记下格式，翻章时不必每章都重拉一次书籍信息。
function formatKey(bookId: string): string {
  return "fmt_" + bookId;
}

async function bookFormat(bookId: string): Promise<string> {
  const cached = host.kvGet(formatKey(bookId));
  if (cached) return cached;
  const info = await fetchBookInfo(bookId);
  const format = info.format || "epub";
  host.kvSet(formatKey(bookId), format);
  return format;
}

export async function detail(variantId: string): Promise<any> {
  const info = await fetchBookInfo(variantId);
  host.kvSet(formatKey(variantId), info.format || "epub");
  const chapters = await fetchChapterInfos(variantId);
  saveToc(variantId, chapters);
  return {
    card: {
      ...cardOf(info, info.format === "txt" ? "TXT" : "EPUB"),
      description: info.intro || "",
    },
    description: info.intro || "",
    current_episode_count: chapters.length,
    total_episode_count: chapters.length,
    episode_progress_text: chapters.length + " 章",
  };
}

export async function episodes(variantId: string, offset: number, limit: number): Promise<any> {
  let chapters = loadToc(variantId);
  if (!chapters) {
    chapters = await fetchChapterInfos(variantId);
    saveToc(variantId, chapters);
  }
  const slice = chapters.slice(offset, offset + (limit || chapters.length));
  return {
    episodes: slice.map((ch, i) => ({
      id: String(ch.chapterUid),
      number: offset + i + 1,
      title: ch.title || ("第 " + (offset + i + 1) + " 章"),
      token: variantId + ":" + ch.chapterUid,
    })),
    offset,
    limit: limit || chapters.length,
    total_count: chapters.length,
    has_more: offset + slice.length < chapters.length,
  };
}

export async function allEpisodes(variantId: string): Promise<any[]> {
  const page = await episodes(variantId, 0, 100000);
  return page.episodes;
}

// ---------- 章节阅读（reader 能力） ----------

// 最近读的一章正文留在 kv 里：上报进度要把段落号换算成章内字符偏移和摘要。
function textKey(bookId: string): string {
  return "text_" + bookId;
}

// 进度上报的阅读时长从这本书打开（或上次上报）算起。
function readStartKey(bookId: string): string {
  return "read_start_" + bookId;
}

const MAX_READ_SECONDS = 1800;

// 进度里的 chapterOffset 是解密正文里的字符位置（见 api.ts ChapterText.offsets）。
function paragraphAtOffset(offsets: number[], offset: number): number {
  let at = 0;
  for (let i = 0; i < offsets.length; i++) {
    if (offsets[i] <= offset) at = i;
    else break;
  }
  return at;
}

// readChapter("") 打开服务端记录的位置（在任一端读到的地方），没有记录就从第一章。
export async function readChapter(bookId: string, itemId: string): Promise<any> {
  let chapters = loadToc(bookId);
  if (!chapters) {
    chapters = await fetchChapterInfos(bookId);
    saveToc(bookId, chapters);
  }
  if (!host.kvGet(readStartKey(bookId))) host.kvSet(readStartKey(bookId), String(host.nowMillis()));
  let resumeOffset = -1;
  let progressAt = 0;
  if (!itemId) {
    const sp = await fetchProgress(bookId).catch(() => null);
    if (sp) {
      itemId = String(sp.chapterUid);
      resumeOffset = sp.offset;
      progressAt = sp.updatedAt;
    }
  }
  let idx = 0;
  if (itemId) {
    idx = -1;
    for (let i = 0; i < chapters.length; i++) {
      if (String(chapters[i].chapterUid) === String(itemId)) {
        idx = i;
        break;
      }
    }
    if (idx < 0) throw new Error("目录里没有这一章");
  }
  const meta = chapters[idx];
  const out: any = {
    book_id: bookId,
    item_id: String(meta.chapterUid),
    title: meta.title || "",
    index: idx,
    total: chapters.length,
  };
  if (progressAt > 0) out.progress_at = progressAt;
  if (idx > 0) out.prev_id = String(chapters[idx - 1].chapterUid);
  if (idx + 1 < chapters.length) out.next_id = String(chapters[idx + 1].chapterUid);
  const ct = await readChapterText(bookId, meta.chapterUid, await bookFormat(bookId), meta.wordCount || 0);
  if (ct.empty || ct.preview) {
    // 试读的那几行照常显示，下面接购买提示。
    if (ct.preview) out.paragraphs = ct.paragraphs;
    out.locked = true;
    const info = await fetchBookInfo(bookId).catch(() => null);
    out.notice = info && info.soldOut
      ? "这本书已在微信读书下架，下架前没买过的章节付费会员也不能读，只能看试读"
      : "这一章需要在微信读书里购买或开通会员后才能读";
  } else if (!ct.paragraphs.length) {
    // 正文解密成功，但既没有文字也没有插图：目录里只有一两个字的是分卷的标题页（「第1章」）。
    out.paragraphs = [(meta.wordCount || 0) <= 20 && meta.title ? meta.title : "（本章没有文字）"];
  } else {
    out.paragraphs = ct.paragraphs;
    if (ct.images.length) out.images = ct.images;
    if (resumeOffset > 0) out.paragraph = paragraphAtOffset(ct.offsets, resumeOffset);
    host.kvSet(textKey(bookId), JSON.stringify({ uid: String(meta.chapterUid), paras: ct.paragraphs, offsets: ct.offsets }));
  }
  return out;
}

export async function saveChapterProgress(
  bookId: string, itemId: string, paragraph: number, _offset: number,
): Promise<void> {
  const uid = parseInt(itemId, 10);
  if (!uid) return;
  const chapters = loadToc(bookId) || [];
  let idx = chapters.findIndex((c: any) => String(c.chapterUid) === String(uid));
  if (idx < 0) idx = 0;
  let paras: string[] = [];
  let offsets: number[] = [];
  try {
    const t = JSON.parse(host.kvGet(textKey(bookId)) || "null");
    if (t && t.uid === String(uid)) {
      paras = t.paras || [];
      offsets = t.offsets || [];
    }
  } catch (e) { /* 没有正文缓存就只报章节 */ }
  const p = Math.max(0, Math.min(paragraph, Math.max(0, paras.length - 1)));
  const offset = offsets[p] || 0;
  const within = paras.length > 1 ? p / (paras.length - 1) : 0;
  const total = Math.max(1, chapters.length);
  const now = host.nowMillis();
  const started = Number(host.kvGet(readStartKey(bookId)) || now);
  const readSeconds = Math.max(0, Math.min(MAX_READ_SECONDS, Math.floor((now - started) / 1000)));
  await uploadProgress(bookId, {
    chapterUid: uid,
    chapterIdx: Number(chapters[idx] && chapters[idx].chapterIdx) || idx + 1,
    offset,
    summary: paras.slice(p).join("").slice(0, 20), // 网页同款：从该位置起的前 20 字
    progress: Math.max(0, Math.min(100, Math.round(100 * (idx + within) / total))),
  }, readSeconds);
  host.kvSet(readStartKey(bookId), String(now));
}

// ---------- 登录 ----------

export async function authStatus(): Promise<any> {
  const a = await apiAuthStatus();
  return {
    signed_in: a.signedIn,
    user_id: a.vid,
    nickname: a.account,
  };
}

export function importCookie(raw: string): void {
  apiImportCookie(raw);
}

// ---------- 扫码登录（qr_login 契约） ----------
//
// 与网页一致：一个 uid 约 55s 无人确认就失效。宿主按自己的节奏反复调 qrPoll，
// 每次长轮询最多 20s（TV 读超时 45s），没结果就报 waiting。会话放 kv：各 worker 共享。

const QR_TTL_MS = 55000;
const QR_POLL_MS = 20000;

export async function qrStart(): Promise<any> {
  const uid = await getLoginUid();
  host.kvSet("qr_started_" + uid, String(host.nowMillis()));
  return {
    session_id: uid,
    qr_url: LOGIN_CONFIRM_URL + uid,
    expires_in_sec: Math.floor(QR_TTL_MS / 1000),
    poll_interval_sec: 1,
    hint: "用微信扫一扫，在手机上确认登录微信读书",
  };
}

export async function qrPoll(sessionID: string): Promise<any> {
  const started = Number(host.kvGet("qr_started_" + sessionID) || 0);
  const left = started + QR_TTL_MS - host.nowMillis();
  if (!started || left <= 0) return { status: "expired", message: "二维码已失效，请刷新" };
  const info = await getLoginInfo(sessionID, "", Math.min(QR_POLL_MS, left));
  if (!info) return { status: "waiting", message: "等待微信扫码确认…" };
  if (info.succeed && info.webLoginVid && info.accessToken) {
    host.kvSet("qr_started_" + sessionID, "");
    apiImportCookie("wr_vid=" + info.webLoginVid + "; wr_skey=" + info.accessToken);
    const a = await apiAuthStatus();
    return { status: "confirmed", account: a.account || "已登录" };
  }
  switch (info.logicCode) {
    case "LOGIN_TIMEOUT":
      return { status: "expired", message: "二维码已失效，请刷新" };
    case "NEED_OTP":
      // 网页此时让用户输入手机上显示的 4 位验证码；契约里没有输入通道。
      return { status: "failed", message: "微信要求输入手机上显示的验证码，暂不支持，请刷新二维码重试" };
    default:
      return { status: "waiting", message: "等待微信扫码确认…" };
  }
}

export async function logout(): Promise<void> {
  apiLogout();
}

// ---------- 测试导出（Go golden 测试经 moejs Hook 调用；线上无调用方） ----------

export { encodeE, chapterSign, chkStrip, decryptDT } from "./crypto";
export { xhtmlContent } from "./chapter";
export { appIdFor } from "./api";
