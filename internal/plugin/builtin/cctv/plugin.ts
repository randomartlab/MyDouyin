import type {
  BrowsePage,
  BrowseQuery,
  CatalogCard,
  EpisodeItem,
  EpisodePage,
  EpisodeResolve,
  FeedSection,
  HomeFeed,
  LineOption,
  ResolvedStream,
  Suggestion,
  WorkDetail,
} from "../../types/mydouyin-plugin";

const USER_AGENT =
  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36";
const DEFAULT_BASE_URL = "https://api.cntv.cn";

const EPG_TIMEOUT_MS = 6000;
const MASTER_TIMEOUT_MS = 4000;
const AUDIO_PROBE_TIMEOUT_MS = 3000;
const EPG_CACHE_TTL_MS = 5 * 60 * 1000;
const PROBE_CDN_COUNT = 3;
const MAX_VIDEO_LINES = 8;

type Category = "news" | "ent" | "sports" | "doc" | "kids" | "intl" | "uhd";

interface ChannelDef {
  slug: string;
  name: string;
  num: string;
  cat: Category;
  keywords: string[];
}

const CATEGORY_LABELS: Record<Category, string> = {
  news: "综合新闻",
  ent: "综艺影视",
  sports: "体育",
  doc: "纪实科教",
  kids: "少儿",
  intl: "国际",
  uhd: "超高清",
};

const CHANNELS: ChannelDef[] = [
  { slug: "cctv1", name: "CCTV-1 综合", num: "CCTV-1", cat: "news", keywords: ["综合", "新闻", "1"] },
  { slug: "cctv2", name: "CCTV-2 财经", num: "CCTV-2", cat: "news", keywords: ["财经", "经济", "2"] },
  { slug: "cctv3", name: "CCTV-3 综艺", num: "CCTV-3", cat: "ent", keywords: ["综艺", "3"] },
  { slug: "cctv4", name: "CCTV-4 中文国际（亚）", num: "CCTV-4", cat: "intl", keywords: ["中文国际", "国际", "亚洲", "4"] },
  { slug: "cctv5", name: "CCTV-5 体育", num: "CCTV-5", cat: "sports", keywords: ["体育", "5"] },
  { slug: "cctv5plus", name: "CCTV-5+ 体育赛事", num: "CCTV-5+", cat: "sports", keywords: ["体育赛事", "体育", "5+", "5plus"] },
  { slug: "cctv6", name: "CCTV-6 电影", num: "CCTV-6", cat: "ent", keywords: ["电影", "6"] },
  { slug: "cctv7", name: "CCTV-7 国防军事", num: "CCTV-7", cat: "doc", keywords: ["国防军事", "军事", "国防", "7"] },
  { slug: "cctv8", name: "CCTV-8 电视剧", num: "CCTV-8", cat: "ent", keywords: ["电视剧", "8"] },
  { slug: "cctvjilu", name: "CCTV-9 纪录", num: "CCTV-9", cat: "doc", keywords: ["纪录", "纪录片", "纪实", "9", "jilu"] },
  { slug: "cctv10", name: "CCTV-10 科教", num: "CCTV-10", cat: "doc", keywords: ["科教", "科学", "10"] },
  { slug: "cctv11", name: "CCTV-11 戏曲", num: "CCTV-11", cat: "ent", keywords: ["戏曲", "11"] },
  { slug: "cctv12", name: "CCTV-12 社会与法", num: "CCTV-12", cat: "doc", keywords: ["社会与法", "法治", "12"] },
  { slug: "cctv13", name: "CCTV-13 新闻", num: "CCTV-13", cat: "news", keywords: ["新闻", "13"] },
  { slug: "cctvchild", name: "CCTV-14 少儿", num: "CCTV-14", cat: "kids", keywords: ["少儿", "儿童", "14", "child"] },
  { slug: "cctv15", name: "CCTV-15 音乐", num: "CCTV-15", cat: "ent", keywords: ["音乐", "15"] },
  { slug: "cctv16", name: "CCTV-16 奥林匹克", num: "CCTV-16", cat: "sports", keywords: ["奥林匹克", "奥运", "体育", "16"] },
  { slug: "cctv17", name: "CCTV-17 农业农村", num: "CCTV-17", cat: "doc", keywords: ["农业农村", "农业", "农村", "17"] },
  { slug: "cctveurope", name: "CCTV-4 中文国际（欧）", num: "CCTV-4 欧洲", cat: "intl", keywords: ["中文国际", "国际", "欧洲", "europe"] },
  { slug: "cctvamerica", name: "CCTV-4 中文国际（美）", num: "CCTV-4 美洲", cat: "intl", keywords: ["中文国际", "国际", "美洲", "america"] },
  { slug: "cctv4k", name: "CCTV-4K 超高清", num: "CCTV-4K", cat: "uhd", keywords: ["超高清", "4k", "uhd"] },
];

const CHANNEL_BY_SLUG = new Map<string, ChannelDef>(CHANNELS.map((c) => [c.slug, c]));

const HOT_SLUGS = ["cctv1", "cctv13", "cctv5", "cctv6", "cctv3", "cctv8"];

const SHELF_DEFS: Array<{ id: string; title: string; subtitle: string; slugs: string[] }> = [
  {
    id: "hot",
    title: "热门频道",
    subtitle: "央视旗舰频道正在直播",
    slugs: HOT_SLUGS,
  },
  {
    id: "news",
    title: "综合新闻",
    subtitle: "CCTV-1 / CCTV-2 / CCTV-13 综合与资讯直播",
    slugs: CHANNELS.filter((c) => c.cat === "news").map((c) => c.slug),
  },
  {
    id: "ent",
    title: "综艺影视",
    subtitle: "综艺、电影、电视剧、戏曲与音乐频道",
    slugs: CHANNELS.filter((c) => c.cat === "ent").map((c) => c.slug),
  },
  {
    id: "sports",
    title: "体育",
    subtitle: "CCTV-5 / CCTV-5+ / CCTV-16 赛事直播",
    slugs: CHANNELS.filter((c) => c.cat === "sports").map((c) => c.slug),
  },
  {
    id: "doc",
    title: "纪实科教",
    subtitle: "纪录、科教、国防军事、社会与法、农业农村",
    slugs: CHANNELS.filter((c) => c.cat === "doc").map((c) => c.slug),
  },
  {
    id: "kids_intl_uhd",
    title: "少儿 · 国际 · 超高清",
    subtitle: "CCTV-14 少儿、中文国际欧洲美洲版与 CCTV-4K",
    slugs: CHANNELS.filter((c) => c.cat === "kids" || c.cat === "intl" || c.cat === "uhd").map(
      (c) => c.slug
    ),
  },
];

interface CdnDef {
  id: string;
  name: string;
  host: string;
}

const CDN_DEFS: CdnDef[] = [
  { id: "txy", name: "腾讯云", host: "ldncctvwbcdtxy.liveplay.myqcloud.com" },
  { id: "ks", name: "金山云", host: "ldncctvwbcdks.v.kcdnvip.com" },
  { id: "ali", name: "阿里云", host: "ldncctvwbcdali.v.myalicdn.com" },
  { id: "wsc", name: "网宿", host: "ldncctvwbcdcnc.v.wscdns.com" },
  { id: "byte", name: "火山引擎", host: "ldncctvwbcdbyte.volcfcdn.com" },
  { id: "bd", name: "百度云", host: "ldncctvwbcdbd.a.bdydns.com" },
];

const POSTER_HOST = "piccpndali.v.myalicdn.com";
const AUDIO_HOST = "piccpndali.v.myalicdn.com";

interface EpgProgram {
  title: string;
  startTime: number;
  endTime: number;
  showTime: string;
}

interface EpgInfo {
  isLive: string;
  channelName: string;
  list: EpgProgram[];
}

interface EpgCacheEntry {
  info: EpgInfo;
  fetchedAt: number;
}

const epgCache = new Map<string, EpgCacheEntry>();

function isTestFixture(): boolean {
  const base = (host.config().baseUrl || "").trim().replace(/\/+$/, "");
  return base !== "" && base !== DEFAULT_BASE_URL;
}

function apiBase(): string {
  const base = (host.config().baseUrl || "").trim().replace(/\/+$/, "");
  return base !== "" ? base : DEFAULT_BASE_URL;
}

// 测试钩子：host.config().baseUrl 默认是 https://api.cntv.cn（生产）。测试把它指向
// httptest fixture 后，EPG 仍走 <base>/epg/getEpgInfoByChannelNew，而 CDN 播放列表与
// 伴音、海报 URL 全部改写为同一 fixture 源站下的确定性路径：
//   视频 master:  <base>/cdn/<cdnId>/ldncctvwbcd/cdrmld<slug>_1/index.m3u8
//   伴音音频:     <base>/cdn/audio/<slug>_2.m3u8
//   频道海报:     <base>/cdn/pic/<slug>_2.png
// 生产模式下使用各家 CDN 真实域名。
function masterURL(cdn: CdnDef, slug: string): string {
  if (isTestFixture()) {
    return `${apiBase()}/cdn/${cdn.id}/ldncctvwbcd/cdrmld${slug}_1/index.m3u8`;
  }
  return `https://${cdn.host}/ldncctvwbcd/cdrmld${slug}_1/index.m3u8?b=200-2100`;
}

function audioURL(slug: string): string {
  if (isTestFixture()) {
    return `${apiBase()}/cdn/audio/${slug}_2.m3u8`;
  }
  return `https://${AUDIO_HOST}/audio/${slug}_2.m3u8`;
}

function posterURL(slug: string): string {
  if (isTestFixture()) {
    return `${apiBase()}/cdn/pic/${slug}_2.png`;
  }
  return `https://${POSTER_HOST}/pic/${slug}_2.png`;
}

function normalizeSlug(raw: string): string {
  return (raw || "").trim().toLowerCase().replace(/[\s\-_]/g, "");
}

function lookupChannel(raw: string): ChannelDef | undefined {
  const norm = normalizeSlug(raw);
  if (!norm) return undefined;
  const direct = CHANNEL_BY_SLUG.get(norm);
  if (direct) return direct;
  // 容忍 “cctv-5+” / “cctv5+” / “14” 之类输入。
  const plusNormalized = norm.replace(/\+/g, "plus");
  const byPlus = CHANNEL_BY_SLUG.get(plusNormalized);
  if (byPlus) return byPlus;
  for (const ch of CHANNELS) {
    if (ch.num.toLowerCase().replace(/[\s\-+]/g, "") === norm.replace(/\+/g, "")) {
      return ch;
    }
  }
  return undefined;
}

function requireChannel(raw: string): ChannelDef {
  const slug = (raw || "").trim().toLowerCase();
  const ch = lookupChannel(slug);
  if (!ch) {
    throw new Error(`未找到频道 ${slug || raw}，请从频道列表中选择`);
  }
  return ch;
}

function beijingDateString(): string {
  const d = new Date(Date.now() + 8 * 3600 * 1000);
  const y = d.getUTCFullYear();
  const m = String(d.getUTCMonth() + 1).padStart(2, "0");
  const day = String(d.getUTCDate()).padStart(2, "0");
  return `${y}${m}${day}`;
}

async function fetchWithTimeout(
  url: string,
  init: RequestInit,
  timeoutMs: number
): Promise<Response> {
  const ac = new AbortController();
  const timer = setTimeout(() => ac.abort(), timeoutMs);
  try {
    return await fetch(url, { ...init, signal: ac.signal });
  } finally {
    clearTimeout(timer);
  }
}

interface EpgApiChannelData {
  isLive?: string;
  liveSt?: number;
  channelName?: string;
  lvUrl?: string;
  list?: Array<{
    title?: string;
    startTime?: number;
    endTime?: number;
    showTime?: string;
    length?: number;
  }>;
}

interface EpgApiResponse {
  data?: Record<string, EpgApiChannelData>;
}

function parseEpgInfo(raw: EpgApiChannelData | undefined): EpgInfo | null {
  if (!raw || typeof raw !== "object") return null;
  const list: EpgProgram[] = [];
  if (Array.isArray(raw.list)) {
    for (const p of raw.list) {
      if (!p || typeof p !== "object") continue;
      const title = (p.title || "").trim();
      const startTime = Number(p.startTime || 0);
      const endTime = Number(p.endTime || 0);
      if (!title || !(startTime > 0) || !(endTime > startTime)) continue;
      list.push({
        title,
        startTime,
        endTime,
        showTime: (p.showTime || "").trim(),
      });
    }
  }
  return {
    isLive: (raw.isLive || "").trim(),
    channelName: (raw.channelName || "").trim(),
    list,
  };
}

function cacheEpg(slug: string, info: EpgInfo): void {
  epgCache.set(slug, { info, fetchedAt: Date.now() });
}

function cachedEpg(slug: string): EpgInfo | null {
  const hit = epgCache.get(slug);
  if (!hit) return null;
  if (Date.now() - hit.fetchedAt > EPG_CACHE_TTL_MS) {
    epgCache.delete(slug);
    return null;
  }
  return hit.info;
}

// 一次请求批量拉取多个频道的 EPG（c 支持英文逗号拼接），成功项写入缓存。
async function fetchEpgBatch(slugs: string[]): Promise<Map<string, EpgInfo>> {
  const out = new Map<string, EpgInfo>();
  const uniq: string[] = [];
  for (const s of slugs) {
    if (s && !uniq.includes(s)) uniq.push(s);
  }
  if (uniq.length === 0) return out;
  const qs = new URLSearchParams();
  qs.set("c", uniq.join(","));
  qs.set("serviceId", "tvcctv");
  qs.set("d", beijingDateString());
  const url = `${apiBase()}/epg/getEpgInfoByChannelNew?${qs.toString()}`;
  const resp = await fetchWithTimeout(
    url,
    {
      method: "GET",
      headers: {
        "User-Agent": USER_AGENT,
        Accept: "application/json",
        Referer: "https://tv.cctv.com/",
      },
    },
    EPG_TIMEOUT_MS
  );
  if (!resp.ok) {
    throw new Error(`央视节目单接口 HTTP ${resp.status}`);
  }
  const payload = (await resp.json()) as EpgApiResponse;
  if (!payload || typeof payload !== "object" || !payload.data) {
    throw new Error("央视节目单接口返回格式异常");
  }
  for (const slug of uniq) {
    const info = parseEpgInfo(payload.data[slug]);
    if (info) {
      cacheEpg(slug, info);
      out.set(slug, info);
    }
  }
  return out;
}

// 取单个频道 EPG：先查缓存，未命中则单频道请求。失败时返回 null（不抛错），
// 让卡片、搜索与详情都能降级为静态信息。
async function loadEpg(slug: string): Promise<EpgInfo | null> {
  const hit = cachedEpg(slug);
  if (hit) return hit;
  try {
    const batch = await fetchEpgBatch([slug]);
    return batch.get(slug) || null;
  } catch {
    return null;
  }
}

function nowSeconds(): number {
  return Math.floor(Date.now() / 1000);
}

function currentProgram(info: EpgInfo | null): EpgProgram | null {
  if (!info) return null;
  const now = nowSeconds();
  for (const p of info.list) {
    if (p.startTime <= now && now < p.endTime) return p;
  }
  return null;
}

function nextProgram(info: EpgInfo | null): EpgProgram | null {
  if (!info) return null;
  const now = nowSeconds();
  const cur = currentProgram(info);
  if (cur) {
    const idx = info.list.indexOf(cur);
    if (idx >= 0 && idx + 1 < info.list.length) return info.list[idx + 1];
  }
  for (const p of info.list) {
    if (p.startTime >= now) return p;
  }
  return null;
}

function liveProgramTitle(info: EpgInfo | null): string {
  if (!info) return "";
  const cur = currentProgram(info);
  if (cur) return cur.title;
  return info.isLive || "";
}

function displayNameFor(ch: ChannelDef, info: EpgInfo | null): string {
  const live = liveProgramTitle(info);
  return live ? `正在直播 · ${live}` : "正在直播";
}

function channelToCard(ch: ChannelDef, info: EpgInfo | null): CatalogCard {
  const live = liveProgramTitle(info);
  const descParts: string[] = [`${ch.num} · ${CATEGORY_LABELS[ch.cat]}`];
  if (live) {
    descParts.push(`正在播出：${live}`);
    const nxt = nextProgram(info);
    if (nxt) {
      descParts.push(`接下来：${nxt.showTime ? `${nxt.showTime} ` : ""}${nxt.title}`);
    }
  } else {
    descParts.push("央视官方电视直播");
  }
  return {
    id: ch.slug,
    work_id: ch.slug,
    title: ch.name,
    content_kind: "tv_live",
    area: "中国",
    language: "中文",
    genres: [CATEGORY_LABELS[ch.cat]],
    poster_url: posterURL(ch.slug),
    remarks: live ? `正在播出：${live}` : "直播",
    description: descParts.join(" | "),
    playable: true,
  };
}

export async function homeFeed(_cursor: string): Promise<HomeFeed> {
  const epg = new Map<string, EpgInfo>();
  try {
    const batch = await fetchEpgBatch(CHANNELS.map((c) => c.slug));
    for (const [slug, info] of batch) {
      epg.set(slug, info);
    }
  } catch {
    // EPG 整体失败时降级为静态频道信息，首页照常可用。
  }

  const sections: FeedSection[] = [];
  for (const def of SHELF_DEFS) {
    const cards: CatalogCard[] = [];
    for (const slug of def.slugs) {
      const ch = CHANNEL_BY_SLUG.get(slug);
      if (!ch) continue;
      cards.push(channelToCard(ch, epg.get(slug) || cachedEpg(slug) || null));
    }
    if (cards.length === 0) continue;
    sections.push({
      id: def.id,
      type: "tv_shelf",
      title: def.title,
      subtitle: def.subtitle,
      cards,
    });
  }

  return {
    sections,
    has_more: false,
  };
}

function normalizeQueryText(raw: string): string {
  return (raw || "").trim().toLowerCase().replace(/[\s\-_]/g, "");
}

function channelMatchesText(ch: ChannelDef, info: EpgInfo | null, queryText: string): boolean {
  const q = normalizeQueryText(queryText);
  if (!q) return false;
  const slugN = normalizeQueryText(ch.slug);
  if (slugN === q) return true;
  const numN = normalizeQueryText(ch.num).replace(/\+/g, "plus");
  if (numN === q || numN.replace(/plus/g, "+") === q) return true;
  // “cctv13”/“cctv-13”/“13” 都按频道编号匹配。
  const qDigits = q.replace(/^cctv/, "").replace(/plus/g, "+");
  const chDigits = slugN.replace(/^cctv/, "").replace(/plus/g, "+");
  if (/^[0-9]+(\+)?k?$/.test(qDigits) && qDigits === chDigits) return true;
  if (/^[0-9]+k?$/.test(q) && q === chDigits) return true;
  // 名称与关键词只做单向包含，避免单数字查询误伤 cctv15 等编号。
  for (const h of [ch.name, ...ch.keywords]) {
    const hn = normalizeQueryText(h);
    if (hn && hn.includes(q)) return true;
  }
  if (q === "cctv" || q === "央视" || q === "cntv") return true;
  const live = liveProgramTitle(info);
  if (live && normalizeQueryText(live).includes(q)) return true;
  return false;
}

export async function browseCatalog(q: BrowseQuery): Promise<BrowsePage> {
  const page = Math.max(1, Number(q?.page || 1));
  const limit = Math.min(50, Math.max(1, Number(q?.limit || 24)));
  const queryText = (q?.query || "").trim();
  const kind = (q?.kind || "").trim().toLowerCase();
  const filters = q?.filters || {};
  let category = (filters.category || "").trim().toLowerCase();
  if (!category && kind && kind !== "all" && kind !== "home") {
    category = kind;
  }

  let epgBySlug = new Map<string, EpgInfo>();
  if (queryText) {
    // 搜索要覆盖正在播出的节目名，需要一次批量 EPG；失败时退化为仅匹配频道名。
    try {
      epgBySlug = await fetchEpgBatch(CHANNELS.map((c) => c.slug));
    } catch {
      epgBySlug = new Map<string, EpgInfo>();
    }
  }

  let pool = CHANNELS.slice();
  if (category) {
    pool = pool.filter((c) => c.cat === category);
  }
  let matched: ChannelDef[];
  if (queryText) {
    matched = pool.filter((c) => channelMatchesText(c, epgBySlug.get(c.slug) || cachedEpg(c.slug), queryText));
  } else {
    matched = pool;
  }

  const offset = (page - 1) * limit;
  const slice = matched.slice(offset, offset + limit);
  return {
    cards: slice.map((c) => channelToCard(c, epgBySlug.get(c.slug) || cachedEpg(c.slug))),
    page,
    has_more: offset + limit < matched.length,
  };
}

const POPULAR_SUGGESTIONS: Suggestion[] = [
  { label: "CCTV-1 综合", subtitle: "央视旗舰综合频道", variant_id: "cctv1", playable: true },
  { label: "CCTV-13 新闻", subtitle: "24 小时新闻直播", variant_id: "cctv13", playable: true },
  { label: "CCTV-5 体育", subtitle: "体育赛事直播", variant_id: "cctv5", playable: true },
  { label: "CCTV-6 电影", subtitle: "电影频道", variant_id: "cctv6", playable: true },
  { label: "CCTV-3 综艺", subtitle: "综艺娱乐", variant_id: "cctv3", playable: true },
  { label: "CCTV-8 电视剧", subtitle: "电视剧场", variant_id: "cctv8", playable: true },
  { label: "CCTV-4K 超高清", subtitle: "4K 超高清频道", variant_id: "cctv4k", playable: true },
  { label: "CCTV-14 少儿", subtitle: "少儿频道", variant_id: "cctvchild", playable: true },
];

export async function suggest(prefix: string): Promise<Suggestion[]> {
  const q = (prefix || "").trim();
  if (!q) {
    return POPULAR_SUGGESTIONS;
  }
  let epgBySlug = new Map<string, EpgInfo>();
  try {
    epgBySlug = await fetchEpgBatch(CHANNELS.map((c) => c.slug));
  } catch {
    epgBySlug = new Map<string, EpgInfo>();
  }
  const out: Suggestion[] = [];
  for (const ch of CHANNELS) {
    const info = epgBySlug.get(ch.slug) || cachedEpg(ch.slug);
    if (!channelMatchesText(ch, info, q)) continue;
    const live = liveProgramTitle(info);
    out.push({
      label: ch.name,
      subtitle: live ? `正在播出：${live}` : `${ch.num} · ${CATEGORY_LABELS[ch.cat]}`,
      variant_id: ch.slug,
      playable: true,
    });
    if (out.length >= 8) break;
  }
  return out;
}

export async function detail(slugRaw: string): Promise<WorkDetail> {
  const ch = requireChannel(slugRaw);
  const info = await loadEpg(ch.slug);
  const card = channelToCard(ch, info);

  const lines: string[] = [`${ch.name}（${ch.num}）· ${CATEGORY_LABELS[ch.cat]}`];
  const live = liveProgramTitle(info);
  if (live) {
    lines.push(`当前节目：${live}`);
  }
  const nxt = nextProgram(info);
  if (nxt) {
    lines.push(`下一节目：${nxt.showTime ? `${nxt.showTime} ` : ""}${nxt.title}`);
  }
  if (info && info.list.length > 0) {
    lines.push("今日节目单：");
    const now = nowSeconds();
    const upcoming = info.list.filter((p) => p.endTime > now);
    const entries = (upcoming.length > 0 ? upcoming : info.list).slice(0, 10);
    for (const p of entries) {
      const marker = p.startTime <= now && now < p.endTime ? "▶ " : "";
      lines.push(`${marker}${p.showTime || ""} ${p.title}`.trim());
    }
  } else {
    lines.push("央视官方电视直播，节目单信息暂不可用。");
  }

  return {
    card,
    description: lines.join("\n"),
    current_episode_count: 1,
    total_episode_count: 1,
    episode_progress_text: "正在直播",
  };
}

export async function episodes(
  slugRaw: string,
  offset: number,
  _limit: number
): Promise<EpisodePage> {
  const ch = lookupChannel(slugRaw);
  const id = ch ? ch.slug : (slugRaw || "").trim().toLowerCase();
  if (!id || offset > 0) {
    return { episodes: [], offset: Math.max(0, offset || 0), limit: 1, total_count: id ? 1 : 0, has_more: false };
  }
  const item: EpisodeItem = {
    id,
    number: 1,
    title: "正在直播",
    token: id,
  };
  return {
    episodes: [item],
    offset: 0,
    limit: 1,
    total_count: 1,
    has_more: false,
  };
}

export async function allEpisodes(slugRaw: string): Promise<EpisodeItem[]> {
  const ch = lookupChannel(slugRaw);
  const id = ch ? ch.slug : (slugRaw || "").trim().toLowerCase();
  if (!id) return [];
  return [
    {
      id,
      number: 1,
      title: "正在直播",
      token: id,
    },
  ];
}

interface PlaylistVariant {
  url: string;
  bandwidth: number;
  width: number;
  height: number;
}

interface MasterProbeResult {
  cdn: CdnDef;
  masterUrl: string;
  variants: PlaylistVariant[];
  ok: boolean;
}

function parseMasterPlaylist(body: string, masterUrl: string): PlaylistVariant[] {
  if (!body || !body.includes("#EXTM3U")) return [];
  const variants: PlaylistVariant[] = [];
  const lines = body.split(/\r?\n/);
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim();
    if (!line.startsWith("#EXT-X-STREAM-INF")) continue;
    let bandwidth = 0;
    let width = 0;
    let height = 0;
    const bwMatch = /BANDWIDTH=(\d+)/.exec(line);
    if (bwMatch) bandwidth = parseInt(bwMatch[1], 10) || 0;
    const resMatch = /RESOLUTION=(\d+)x(\d+)/.exec(line);
    if (resMatch) {
      width = parseInt(resMatch[1], 10) || 0;
      height = parseInt(resMatch[2], 10) || 0;
    }
    let variantUrl = "";
    for (let j = i + 1; j < lines.length; j++) {
      const nextLine = lines[j].trim();
      if (!nextLine) continue;
      if (nextLine.startsWith("#")) continue;
      variantUrl = nextLine;
      break;
    }
    if (!variantUrl) continue;
    try {
      variantUrl = new URL(variantUrl, masterUrl).toString();
    } catch {
      continue;
    }
    variants.push({ url: variantUrl, bandwidth, width, height });
  }
  // 码率从高到低排序，去重（同一 URL 只保留一次）。
  variants.sort((a, b) => (b.bandwidth || b.height) - (a.bandwidth || a.height));
  const seen = new Set<string>();
  return variants.filter((v) => {
    if (seen.has(v.url)) return false;
    seen.add(v.url);
    return true;
  });
}

function isValidPlaylistBody(body: string): boolean {
  return !!body && body.includes("#EXTM3U");
}

async function probeMaster(cdn: CdnDef, slug: string): Promise<MasterProbeResult> {
  const url = masterURL(cdn, slug);
  for (let attempt = 0; attempt < 2; attempt++) {
    try {
      const resp = await fetchWithTimeout(
        url,
        {
          method: "GET",
          headers: {
            "User-Agent": USER_AGENT,
            Referer: "https://tv.cctv.com/",
          },
        },
        MASTER_TIMEOUT_MS
      );
      if (!resp.ok) continue;
      const body = await resp.text();
      if (!isValidPlaylistBody(body)) continue;
      const variants = parseMasterPlaylist(body, url);
      return { cdn, masterUrl: url, variants, ok: true };
    } catch {
      // 重试一次后放弃该 CDN。
    }
  }
  return { cdn, masterUrl: url, variants: [], ok: false };
}

function variantQualityLabel(v: PlaylistVariant, index: number): string {
  if (v.height >= 2000) return `超高清 ${v.height}P`;
  if (v.height >= 1000) return `全高清 ${v.height}P`;
  if (v.height >= 700) return `超清 ${v.height}P`;
  if (v.height >= 540) return `高清 ${v.height}P`;
  if (v.height >= 450) return `标清 ${v.height}P`;
  if (v.height > 0) return `流畅 ${v.height}P`;
  if (v.bandwidth > 0) return `${Math.round(v.bandwidth / 1000)}kbps`;
  return `码率 ${index + 1}`;
}

async function probeAudioPlaylist(slug: string): Promise<string> {
  const url = audioURL(slug);
  try {
    const resp = await fetchWithTimeout(
      url,
      {
        method: "GET",
        headers: {
          "User-Agent": USER_AGENT,
          Referer: "https://tv.cctv.com/",
        },
      },
      AUDIO_PROBE_TIMEOUT_MS
    );
    if (!resp.ok) return "";
    const body = await resp.text();
    if (!isValidPlaylistBody(body)) return "";
    return url;
  } catch {
    return "";
  }
}

interface BuiltLines {
  lines: LineOption[];
  primaryCdnId: string;
}

async function buildChannelLines(ch: ChannelDef): Promise<BuiltLines> {
  const probeCdns = CDN_DEFS.slice(0, PROBE_CDN_COUNT);
  const probed = await Promise.all(probeCdns.map((cdn) => probeMaster(cdn, ch.slug)));
  const usable = probed.filter((p) => p.ok);
  if (usable.length === 0) {
    throw new Error("该频道暂无可用直播流，请稍后重试");
  }
  const primary = usable[0];
  const backups = usable.slice(1);

  const lines: LineOption[] = [];
  const seenUrl = new Set<string>();
  const pushLine = (line: LineOption) => {
    const key = line.url.toLowerCase();
    if (!line.url || seenUrl.has(key)) return;
    seenUrl.add(key);
    lines.push(line);
  };
  const weightAt = (idx: number) => Math.max(10, 100 - idx * 8);

  // 主 CDN：自适应线路 + 最多两条最高码率变体。
  pushLine({
    id: `cdn-${primary.cdn.id}`,
    provider_id: `cdn-${primary.cdn.id}`,
    label: `${primary.cdn.name} · 自适应`,
    url: primary.masterUrl,
    url_kind: "live_hls",
    resolve_required: false,
    preference_weight: weightAt(lines.length),
    quality: "自适应",
  });
  for (let vi = 0; vi < Math.min(2, primary.variants.length); vi++) {
    const v = primary.variants[vi];
    const ql = variantQualityLabel(v, vi);
    pushLine({
      id: `cdn-${primary.cdn.id}-v${vi}`,
      provider_id: `cdn-${primary.cdn.id}-v${vi}`,
      label: `${primary.cdn.name} · ${ql}`,
      url: v.url,
      url_kind: "live_hls",
      resolve_required: false,
      preference_weight: weightAt(lines.length),
      quality: ql,
    });
  }

  // 备用 CDN：自适应线路（实测可达，排在未探测线路之前）。
  for (const backup of backups) {
    if (lines.length >= MAX_VIDEO_LINES) break;
    pushLine({
      id: `cdn-${backup.cdn.id}`,
      provider_id: `cdn-${backup.cdn.id}`,
      label: `${backup.cdn.name} · 自适应`,
      url: backup.masterUrl,
      url_kind: "live_hls",
      resolve_required: false,
      preference_weight: weightAt(lines.length),
      quality: "自适应",
    });
  }

  // 未探测的 CDN 作为兜底线路（主机端打开失败时会逐条尝试）。
  for (const cdn of CDN_DEFS.slice(PROBE_CDN_COUNT)) {
    if (lines.length >= MAX_VIDEO_LINES) break;
    if (probeCdns.some((p) => p.id === cdn.id)) continue;
    pushLine({
      id: `cdn-${cdn.id}`,
      provider_id: `cdn-${cdn.id}`,
      label: `${cdn.name} · 自适应`,
      url: masterURL(cdn, ch.slug),
      url_kind: "live_hls",
      resolve_required: false,
      preference_weight: weightAt(lines.length),
      quality: "自适应",
    });
  }

  // 伴音线路：只有部分频道存在，先探测再加。
  const audio = await probeAudioPlaylist(ch.slug);
  if (audio) {
    pushLine({
      id: "audio",
      provider_id: "audio",
      label: "伴音 · 仅声音",
      url: audio,
      url_kind: "live_audio",
      resolve_required: false,
      preference_weight: 5,
      quality: "伴音",
    });
  }

  return { lines, primaryCdnId: primary.cdn.id };
}

function pickPreferredLine(lines: LineOption[], preferredProviderId: string, primaryCdnId: string): LineOption {
  const pref = (preferredProviderId || "").trim().toLowerCase();
  if (!pref) return lines[0];
  if (pref === "primary") {
    const hit = lines.find((l) => l.id === `cdn-${primaryCdnId}`);
    if (hit) return hit;
  }
  if (pref === "fallback") {
    // 备用线路 = 第一条非主 CDN 的自适应线路（变体线路 id 形如 cdn-txy-v0，需排除）。
    const hit = lines.find(
      (l) =>
        l.id.startsWith("cdn-") &&
        !l.id.startsWith(`cdn-${primaryCdnId}-`) &&
        l.id !== `cdn-${primaryCdnId}`
    );
    if (hit) return hit;
  }
  const exact = lines.find(
    (l) => l.provider_id.toLowerCase() === pref || l.id.toLowerCase() === pref
  );
  if (exact) return exact;
  return lines[0];
}

export async function resolveEpisode(episodeToken: string): Promise<EpisodeResolve> {
  const ch = requireChannel(episodeToken);
  const [built, info] = await Promise.all([buildChannelLines(ch), loadEpg(ch.slug)]);
  return {
    episode_id: ch.slug,
    episode_token: ch.slug,
    display_name: displayNameFor(ch, info),
    episode_number: 1,
    lines: built.lines,
  };
}

export async function resolvePlayable(
  episodeToken: string,
  preferredProviderId: string
): Promise<ResolvedStream> {
  const ch = requireChannel(episodeToken);
  const [built, info] = await Promise.all([buildChannelLines(ch), loadEpg(ch.slug)]);
  if (built.lines.length === 0) {
    throw new Error("该频道暂无可用直播流，请稍后重试");
  }
  const chosen = pickPreferredLine(built.lines, preferredProviderId, built.primaryCdnId);
  return {
    stream_url: chosen.url,
    url_kind: chosen.url_kind,
    is_live: true,
    provider_id: chosen.provider_id,
    label: chosen.label,
    headers: {
      "User-Agent": USER_AGENT,
      Referer: "https://tv.cctv.com/",
    },
    episode_id: ch.slug,
    episode_token: ch.slug,
    display_name: displayNameFor(ch, info),
    lines: built.lines,
  };
}
