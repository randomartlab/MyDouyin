// websectiga.ts — 在 moejs 里执行服务端 JSVMP 程序（/api/sec/v1/scripting 下发的
// seccallback 程序），产出 websectiga token。移植自上游
// xhs_core/js/websectiga_cli.js + websectiga_env.js 的浏览器替身环境。
//
// moejs 具备完整 ES2021+ 语义（Proxy/Reflect/BigInt/Uint8Array）与 eval，
// 可以直接跑服务端 JSVMP；本文件只补齐它期望的宿主对象：
// window/document/navigator/location/screen/localStorage/atob 等。

import { atobLatin1, btoaLatin1 } from "./crypto";

const GLOBAL = globalThis as unknown as Record<string, unknown>;

// 容错地设置全局值：普通赋值失败（只读 intrinsic）时尝试 defineProperty。
function setGlobal(name: string, value: unknown): void {
  try {
    GLOBAL[name] = value;
    if (GLOBAL[name] === value) return;
  } catch { /* fallthrough */ }
  try {
    Object.defineProperty(GLOBAL, name, {
      value, configurable: true, writable: true, enumerable: false,
    });
  } catch { /* 该名字冻结则跳过（eval 代码用 window.* 兜底） */ }
}

function missingCtor(name: string): any {
  return setFuncNative(function ctor() { throw new TypeError("Illegal constructor"); }, name, 0);
}

// ---------- 函数伪装（Function.prototype.toString → "[native code]"） ----------

// ---------- 函数伪装（Function.prototype.toString → "[native code]"） ----------

const _nativeFuncs = new WeakSet<object>();
const _origFnToString = Function.prototype.toString;

function setFuncNative<F extends Function>(fn: F, name?: string, len?: number): F {
  if (typeof name === "number") { len = name; name = undefined; }
  if (typeof name === "string") {
    try { Object.defineProperty(fn, "name", { value: name, configurable: true }); } catch { /* */ }
  }
  if (typeof len === "number") {
    try { Object.defineProperty(fn, "length", { value: len, configurable: true }); } catch { /* */ }
  }
  _nativeFuncs.add(fn);
  try {
    Object.defineProperty(fn, "toString", {
      enumerable: false, configurable: true, writable: true,
      value: function toString(this: Function) {
        return `function ${this.name || ""}() { [native code] }`;
      },
    });
  } catch { /* */ }
  return fn;
}

function spoofToString(this: Function): string {
  if (_nativeFuncs.has(this)) {
    const name = this.name || "";
    return `function ${name}() { [native code] }`;
  }
  return _origFnToString.call(this);
}

// ---------- 宿主对象工厂 ----------

function nativeCtor(name: string): { ctor: any; instance: any } {
  const ctor = setFuncNative(function ctor() {
    throw new TypeError("Illegal constructor");
  }, name, 0);
  Object.defineProperty(ctor.prototype, Symbol.toStringTag, {
    value: name, configurable: true,
  });
  const instance = Object.create(ctor.prototype);
  return { ctor, instance };
}

function defineReadonly(proto: object, values: Record<string, unknown>): void {
  for (const key of Object.keys(values)) {
    const value = values[key];
    try {
      Object.defineProperty(proto, key, {
        get: setFuncNative(function get() { return value; }, `get ${key}`, 0),
        enumerable: true,
        configurable: true,
      });
    } catch { /* */ }
  }
}

function makeElement(name: string): any {
  const { ctor, instance } = nativeCtor(name);
  ctor.prototype.getAttribute = setFuncNative(function getAttribute() { return null; }, "getAttribute", 1);
  ctor.prototype.setAttribute = setFuncNative(function setAttribute() {}, "setAttribute", 2);
  ctor.prototype.appendChild = setFuncNative(function appendChild(child: unknown) {
    if (child === instance) throw new TypeError("Illegal invocation");
    return child;
  }, "appendChild", 1);
  ctor.prototype.getElementsByTagName = setFuncNative(function getElementsByTagName() { return []; }, "getElementsByTagName", 1);
  try {
    Object.defineProperty(ctor.prototype, "style", {
      get: setFuncNative(function get() { return {}; }, "get style", 0),
      configurable: true,
    });
  } catch { /* */ }
  return instance;
}

function makeStorage(): any {
  const { ctor } = nativeCtor("Storage");
  const map = new Map<string, string>();
  const instance: any = Object.create(ctor.prototype);
  instance.getItem = setFuncNative(function getItem(k: string) {
    return map.has(String(k)) ? map.get(String(k)) : null;
  }, "getItem", 1);
  instance.setItem = setFuncNative(function setItem(k: string, v: string) {
    map.set(String(k), String(v));
  }, "setItem", 2);
  instance.removeItem = setFuncNative(function removeItem(k: string) {
    map.delete(String(k));
  }, "removeItem", 1);
  instance.clear = setFuncNative(function clear() { map.clear(); }, "clear", 0);
  try {
    Object.defineProperty(instance, "length", {
      get: () => map.size, configurable: true,
    });
  } catch { /* */ }
  return instance;
}

export interface BrowserEnvOptions {
  userAgent?: string;
  platform?: string;
  pageUrl?: string;
}

// 每次调用构建一套全新替身环境（hook 调用之间 worker 可能复用/重建）。
export function installBrowserEnv(opts: BrowserEnvOptions = {}): { window: any; result: () => string } {
  const UA = opts.userAgent ||
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/155.0.0.0 Safari/537.36";
  const PLATFORM = opts.platform || "Win32";
  const PAGE_URL = opts.pageUrl || "https://www.xiaohongshu.com/explore?channel_id=homefeed_recommend";

  // Function.prototype.toString 全局伪装；moejs 共享 intrinsic 被冻结时跳过
  try {
    Object.defineProperty(spoofToString, "name", { value: "toString", configurable: true });
  } catch { /* */ }
  _nativeFuncs.add(spoofToString);
  try {
    Function.prototype.toString = spoofToString;
  } catch {
    try {
      Object.defineProperty(Function.prototype, "toString", {
        value: spoofToString, configurable: true, writable: true,
      });
    } catch { /* 引擎冻结则放弃伪装 */ }
  }

  // window
  const { ctor: WindowCtor, instance: fakeWindow } = nativeCtor("Window");
  // navigator
  const { ctor: NavCtor, instance: fakeNavigator } = nativeCtor("Navigator");
  defineReadonly(NavCtor.prototype, {
    appCodeName: "Mozilla",
    appName: "Netscape",
    appVersion: UA.slice(8),
    cookieEnabled: true,
    hardwareConcurrency: 8,
    language: "zh-CN",
    languages: Object.freeze(["zh-CN", "zh", "en"]),
    maxTouchPoints: 0,
    platform: PLATFORM,
    product: "Gecko",
    productSub: "20030107",
    userAgent: UA,
    vendor: "Google Inc.",
    webdriver: false,
  });
  // location
  const { ctor: LocCtor, instance: fakeLocation } = nativeCtor("Location");
  let parsed: URL;
  try { parsed = new URL(PAGE_URL); } catch { parsed = new URL("https://www.xiaohongshu.com/explore"); }
  defineReadonly(LocCtor.prototype, {
    href: PAGE_URL,
    protocol: parsed.protocol,
    host: parsed.host,
    hostname: parsed.hostname,
    port: parsed.port,
    pathname: parsed.pathname,
    search: parsed.search,
    hash: parsed.hash,
    origin: parsed.origin,
    ancestorOrigins: [],
  });
  try {
    (LocCtor.prototype as any).toString = setFuncNative(
      function toString() { return PAGE_URL; }, "toString", 0);
    (LocCtor.prototype as any).assign = setFuncNative(function assign() {}, "assign", 1);
    (LocCtor.prototype as any).replace = setFuncNative(function replace() {}, "replace", 1);
    (LocCtor.prototype as any).reload = setFuncNative(function reload() {}, "reload", 0);
  } catch { /* */ }

  // screen
  const { ctor: ScreenCtor, instance: fakeScreen } = nativeCtor("Screen");
  defineReadonly(ScreenCtor.prototype, {
    availWidth: 2560, availHeight: 1392, width: 2560, height: 1440,
    colorDepth: 24, pixelDepth: 24,
  });

  // document（HTMLDocument + 常见元素/查询 API）
  const { ctor: DocCtor, instance: fakeDocument } = nativeCtor("HTMLDocument");
  const headEl = makeElement("HTMLHeadElement");
  const bodyEl = makeElement("HTMLBodyElement");
  const docEl = makeElement("HTMLHtmlElement");
  const divEl = makeElement("HTMLDivElement");
  defineReadonly(DocCtor.prototype, {
    cookie: "",
    readyState: "complete",
    title: "",
    characterSet: "UTF-8",
    charset: "UTF-8",
    contentType: "text/html",
    documentURI: PAGE_URL,
    URL: PAGE_URL,
    referrer: "",
    visibilityState: "visible",
    hidden: false,
    compatMode: "CSS1Compat",
    documentElement: docEl,
    head: headEl,
    body: bodyEl,
    domain: "www.xiaohongshu.com",
    location: fakeLocation,
    defaultView: fakeWindow,
    scrollingElement: docEl,
  });
  const docProto = DocCtor.prototype as any;
  docProto.getElementById = setFuncNative(function getElementById() { return null; }, "getElementById", 1);
  docProto.getElementsByTagName = setFuncNative(function getElementsByTagName() { return []; }, "getElementsByTagName", 1);
  docProto.getElementsByClassName = setFuncNative(function getElementsByClassName() { return []; }, "getElementsByClassName", 1);
  docProto.querySelector = setFuncNative(function querySelector() { return null; }, "querySelector", 1);
  docProto.querySelectorAll = setFuncNative(function querySelectorAll() { return []; }, "querySelectorAll", 1);
  docProto.createElement = setFuncNative(function createElement(tag: string) {
    return makeElement("HTMLElement");
  }, "createElement", 1);
  docProto.createElementNS = docProto.createElement;
  docProto.createTextNode = setFuncNative(function createTextNode(t: string) { return { textContent: t }; }, "createTextNode", 1);
  docProto.addEventListener = setFuncNative(function addEventListener() {}, "addEventListener", 2);
  docProto.removeEventListener = setFuncNative(function removeEventListener() {}, "removeEventListener", 2);
  docProto.hasFocus = setFuncNative(function hasFocus() { return true; }, "hasFocus", 0);
  docProto.evaluate = setFuncNative(function evaluate() { return null; }, "evaluate", 5);

  // window 属性
  const winAny = fakeWindow as any;
  winAny.window = fakeWindow;
  winAny.self = fakeWindow;
  winAny.top = fakeWindow;
  winAny.parent = fakeWindow;
  winAny.frames = fakeWindow;
  winAny.globalThis = fakeWindow;
  winAny.document = fakeDocument;
  winAny.navigator = fakeNavigator;
  winAny.location = fakeLocation;
  winAny.screen = fakeScreen;
  winAny.history = nativeCtor("History").instance;
  winAny.localStorage = makeStorage();
  winAny.sessionStorage = makeStorage();
  winAny.performance = { now: () => 0, timeOrigin: Date.now(), timing: {}, navigation: {} };
  winAny.innerWidth = 2560;
  winAny.innerHeight = 1392;
  winAny.outerWidth = 2560;
  winAny.outerHeight = 1440;
  winAny.devicePixelRatio = 1;
  winAny.scrollX = 0;
  winAny.scrollY = 0;
  winAny.pageXOffset = 0;
  winAny.pageYOffset = 0;
  winAny.screenX = 0;
  winAny.screenY = 0;
  winAny.screenLeft = 0;
  winAny.screenTop = 0;
  winAny.name = "";
  winAny.closed = false;
  winAny.status = "";
  winAny.origin = "https://www.xiaohongshu.com";
  winAny.isSecureContext = true;
  winAny.crossOriginIsolated = false;
  winAny.frameElement = null;
  winAny.length = 0;
  winAny.atob = setFuncNative(function atob(s: string) { return atobLatin1(s); }, "atob", 1);
  winAny.btoa = setFuncNative(function btoa(s: string) { return btoaLatin1(s); }, "btoa", 1);
  winAny.setTimeout = setFuncNative(function setTimeout(fn: unknown) {
    if (typeof fn === "function") { try { (fn as () => void)(); } catch { /* */ } }
    return 1;
  }, "setTimeout", 1);
  winAny.clearTimeout = setFuncNative(function clearTimeout() {}, "clearTimeout", 1);
  winAny.setInterval = winAny.setTimeout;
  winAny.clearInterval = winAny.clearTimeout;
  winAny.requestAnimationFrame = setFuncNative(function requestAnimationFrame(fn: unknown) {
    if (typeof fn === "function") { try { (fn as (t: number) => void)(0); } catch { /* */ } }
    return 1;
  }, "requestAnimationFrame", 1);
  winAny.addEventListener = setFuncNative(function addEventListener() {}, "addEventListener", 2);
  winAny.removeEventListener = setFuncNative(function removeEventListener() {}, "removeEventListener", 2);
  winAny.dispatchEvent = setFuncNative(function dispatchEvent() { return true; }, "dispatchEvent", 1);
  winAny.getComputedStyle = setFuncNative(function getComputedStyle() {
    return { getPropertyValue: () => "" };
  }, "getComputedStyle", 1);
  winAny.open = setFuncNative(function open() { return null; }, "open", 1);
  winAny.close = setFuncNative(function close() {}, "close", 0);
  winAny.focus = setFuncNative(function focus() {}, "focus", 0);
  winAny.blur = setFuncNative(function blur() {}, "blur", 0);
  winAny.postMessage = setFuncNative(function postMessage() {}, "postMessage", 2);
  winAny.fetch = setFuncNative(function fetch() { return Promise.reject(new Error("fetch disabled")); }, "fetch", 1);
  winAny.XMLHttpRequest = setFuncNative(function XMLHttpRequest() {
    throw new TypeError("Illegal constructor");
  }, "XMLHttpRequest", 0);
  winAny.navigatorCtor = NavCtor;
  winAny.HTMLDivElement = (divEl as object).constructor;
  winAny.HTMLElement = (divEl as object).constructor;
  winAny.HTMLDocument = DocCtor;
  winAny.Document = DocCtor;
  winAny.Navigator = NavCtor;
  winAny.Location = LocCtor;
  winAny.Screen = ScreenCtor;
  winAny.Window = WindowCtor;
  winAny.Event = setFuncNative(function Event() { throw new TypeError("Illegal constructor"); }, "Event", 0);
  winAny.Node = setFuncNative(function Node() { throw new TypeError("Illegal constructor"); }, "Node", 0);
  winAny.Element = winAny.HTMLElement;
  winAny.Image = setFuncNative(function Image() { return {}; }, "Image", 0);
  winAny.crypto = { getRandomValues: (arr: Uint8Array) => arr, subtle: {} };
  winAny.console = typeof console !== "undefined" ? console : { log() {}, warn() {}, error() {}, info() {} };
  winAny.eval = (code: string) => (0, eval)(code);

  // VMP 可能探测的常用全局名（b1 x82 里列的名字给个空壳防崩）
  winAny._BHjFmfUMEtxhI = winAny._AUuXfEG27Xa3x || undefined;
  winAny._AUuXfEG27Xa3x = winAny._AUuXfEG27Xa3x || undefined;

  // window 引用共享 intrinsic（VMP 常做 window.Uint8Array.bind.call 等操作；
  // moejs 的全局不挂载，但代码经 window.* 访问）。
  const winKeys = [
    "Array", "ArrayBuffer", "Atomics", "BigInt", "BigInt64Array", "BigUint64Array",
    "Boolean", "DataView", "Date", "decodeURI", "decodeURIComponent", "encodeURI",
    "encodeURIComponent", "Error", "escape", "eval", "EvalError", "Float32Array",
    "Float64Array", "Function", "Infinity", "Int8Array", "Int16Array", "Int32Array",
    "isFinite", "isNaN", "JSON", "Map", "Math", "NaN", "Number", "Object",
    "parseFloat", "parseInt", "Promise", "Proxy", "RangeError", "ReferenceError",
    "Reflect", "RegExp", "Set", "SharedArrayBuffer", "String", "Symbol",
    "SyntaxError", "TypeError", "Uint8Array", "Uint8ClampedArray", "Uint16Array",
    "Uint32Array", "undefined", "unescape", "URIError", "WeakMap", "WeakRef", "WeakSet",
    "FinalizationRegistry", "AggregateError", "queueMicrotask", "setTimeout",
    "clearTimeout", "setInterval", "clearInterval", "structuredClone", "console",
    "escape", "URL", "URLSearchParams", "TextEncoder", "TextDecoder",
  ];
  for (const k of winKeys) {
    const v = GLOBAL[k];
    if (v !== undefined) {
      try { winAny[k] = v; } catch { /* */ }
    }
  }
  winAny.eval = (code: string) => (0, eval)(code);

  // VMP 会构造各种元素/宿主类型；这里预置常见构造器（Illegal constructor）。
  for (const n of [
    "HTMLElement", "HTMLDivElement", "HTMLImageElement", "HTMLAnchorElement",
    "HTMLCanvasElement", "HTMLBodyElement", "HTMLHeadElement", "HTMLHtmlElement",
    "HTMLScriptElement", "HTMLLinkElement", "HTMLStyleElement", "HTMLSpanElement",
    "HTMLIFrameElement", "HTMLInputElement", "HTMLFormElement", "HTMLButtonElement",
    "HTMLParagraphElement", "HTMLVideoElement", "HTMLAudioElement",
    "HTMLUnknownElement", "Element", "Node", "Document", "HTMLDocument",
    "DocumentFragment", "MutationObserver", "IntersectionObserver",
    "XMLHttpRequest", "XMLHttpRequestEventTarget", "Event", "EventTarget",
    "CustomEvent", "PointerEvent", "MouseEvent", "KeyboardEvent", "FocusEvent",
    "TouchEvent", "WheelEvent", "MessageEvent", "ErrorEvent", "PromiseRejectionEvent",
    "Performance", "PerformanceEntry", "PerformanceNavigationTiming",
    "Storage", "StorageEvent", "External", "Screen", "Navigator", "Location",
    "History", "Window", "DOMParser", "FileReader", "Blob", "File", "FormData",
    "AbortController", "AbortSignal", "CSSStyleDeclaration", "DOMException",
    "DOMTokenList", "NodeList", "HTMLCollection", "Range", "Selection", "Attr",
    "CharacterData", "Text", "Comment", "CDATASection", "DocumentType",
    "Path2D", "CanvasRenderingContext2D", "WebGLRenderingContext",
    "Intl", "Notification", "Request", "Response", "Headers", "PromiseRejectionEvent",
    "BroadcastChannel", "WebSocket", "Worker", "OffscreenCanvas",
  ]) {
    if (winAny[n] === undefined) {
      try { winAny[n] = missingCtor(n); } catch { /* */ }
    }
  }
  winAny.Document = DocCtor;
  winAny.Navigator = NavCtor;
  winAny.Location = LocCtor;
  winAny.Screen = ScreenCtor;
  winAny.Window = WindowCtor;

  // navigator/document/location/screen 直接可读（getter 语义）
  winAny.document = fakeDocument;
  winAny.navigator = fakeNavigator;
  winAny.location = fakeLocation;
  winAny.screen = fakeScreen;
  winAny.history = winAny.history || nativeCtor("History").instance;
  winAny.external = nativeCtor("External").instance;
  winAny.external.toString = setFuncNative(function toString() { return "[object External]"; }, "toString", 0);
  winAny.Image = setFuncNative(function Image() {
    return Object.create((winAny.HTMLImageElement as { prototype: object }).prototype);
  }, "Image", 0);
  winAny.Image.prototype = (winAny.HTMLImageElement as { prototype: object }).prototype;

  let captured = "";
  winAny.seccallback = setFuncNative(function seccallback(v: unknown) {
    captured = String(v == null ? "" : v);
  }, "seccallback", 1);
  setGlobal("seccallback", winAny.seccallback);
  winAny.__tiga_cb = (v: unknown) => { captured = String(v == null ? "" : v); };

  // 把替身安装到全局（eval 的代码查 window/navigator/document 等）；
  // moejs 的 globalThis 有部分只读 intrinsic，逐个容错。
  setGlobal("window", fakeWindow);
  setGlobal("document", fakeDocument);
  setGlobal("navigator", fakeNavigator);
  setGlobal("location", fakeLocation);
  setGlobal("screen", fakeScreen);
  setGlobal("localStorage", winAny.localStorage);
  setGlobal("sessionStorage", winAny.sessionStorage);
  setGlobal("history", winAny.history);
  setGlobal("performance", winAny.performance);
  setGlobal("atob", winAny.atob);
  setGlobal("btoa", winAny.btoa);
  setGlobal("XMLHttpRequest", winAny.XMLHttpRequest);
  setGlobal("HTMLDivElement", winAny.HTMLDivElement);
  setGlobal("HTMLElement", winAny.HTMLElement);
  setGlobal("HTMLDocument", DocCtor);
  setGlobal("Navigator", NavCtor);
  setGlobal("Location", LocCtor);
  setGlobal("Screen", ScreenCtor);
  setGlobal("innerWidth", winAny.innerWidth);
  setGlobal("innerHeight", winAny.innerHeight);
  setGlobal("outerWidth", winAny.outerWidth);
  setGlobal("outerHeight", winAny.outerHeight);
  setGlobal("devicePixelRatio", winAny.devicePixelRatio);
  setGlobal("requestAnimationFrame", winAny.requestAnimationFrame);

  return { window: fakeWindow, result: () => captured };
}

// 执行服务端下发的 JSVMP program（seccallback_code/scripting data），
// 返回 websectiga hex token。失败抛错并附带片段便于诊断。
export function runScriptingProgram(code: string, opts: BrowserEnvOptions = {}): string {
  if (!code || code.length < 64) {
    throw new Error("scripting program too short");
  }
  const env = installBrowserEnv(opts);
  const w = env.window as any;
  // 常见调用形态：程序自执行后在 window.seccallback 上回写 token，
  // 或暴露 window.__tiga/_dsf 需要再调。先原样 eval。
  try {
    (0, eval)(String(code));
  } catch (e) {
    const se = e as { message?: string; stack?: string };
    throw new Error(`websectiga eval: ${se && se.message} | stack=${(se && se.stack || "").slice(0, 1500)}`);
  }
  let token = env.result();
  if (!token) {
    for (const k of ["__tiga", "websectiga", "__sectiga", "seccallbackResult"]) {
      const v = w[k];
      if (typeof v === "string" && /^[0-9a-f]{64}$/i.test(v)) { token = v; break; }
    }
  }
  if (!token) {
    // 有些版本把 token 放在全局返回值；尝试常见导出函数再调一次
    for (const k of ["_dsf", "main", "run"]) {
      const fn = w[k];
      if (typeof fn === "function") {
        try {
          const v = fn();
          if (typeof v === "string" && /^[0-9a-f]{32,128}$/i.test(v)) { token = v; break; }
        } catch { /* */ }
      }
    }
  }
  if (!token) throw new Error("websectiga program produced no token");
  return token;
}
