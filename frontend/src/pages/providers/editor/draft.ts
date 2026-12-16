import type { ModelKind, Provider } from "@/api/providers.api";

// The provider editor's form, as magpie's own window holds it (draftOf in
// the original app.js): what is typed stays here until Save sends it to
// provider/save, the request the window made.

export type Api = "openai" | "responses" | "anthropic" | "gemini" | "decide";
export type UrlKey = "chat" | "responses" | "anthropic" | "gemini" | "decide";

export const apiField: Record<Api, UrlKey> = { openai: "chat", responses: "responses", anthropic: "anthropic", gemini: "gemini", decide: "decide" };

export const apis: { value: Api; label: string; title: string; placeholder: string }[] = [
  { value: "openai", label: "OpenAI 兼容", title: "…/v1 — chat completions，供应商支持时也含 responses", placeholder: "https://…/v1" },
  { value: "responses", label: "OpenAI Responses", title: "…/v1 — 用于只提供 Responses API、不提供 chat completions 的供应商", placeholder: "https://…/v1" },
  { value: "anthropic", label: "Anthropic 兼容", title: "根地址，即 ANTHROPIC_BASE_URL 的值", placeholder: "https://…" },
  { value: "gemini", label: "Gemini 兼容", title: "…/v1beta — Google 的 Gemini API（generateContent），或与它应答方式相同的端点；密钥放在 x-goog-api-key", placeholder: "https://…/v1beta" },
  { value: "decide", label: "System One", title: "决策 API 的根地址，在其下 POST …/systemone：它的模型只作路由组的分类器，不给 Agent 使用", placeholder: "https://…/v1" },
];

export type ProxyMode = "" | "direct" | "custom" | "saved";

export type Draft = {
  id: string;
  name: string;
  preset: string;
  chat: string;
  responses: string;
  anthropic: string;
  gemini: string;
  decide: string;
  catalog: string;
  key: string;
  api: Api;
  // the models: picked, or what the vendor's list serves (none, best, free)
  chosen: string[];
  none: boolean;
  best: boolean;
  free: boolean;
  picking: boolean;
  typed: string;
  unlisted: boolean;
  listOff: boolean;
  icon: string;
  iconFrom: string;
  // Advanced
  passErrors: boolean;
  streamOff: boolean;
  socket: "" | "auto" | "on" | "off";
  fallback: string[];
  contexts: string;
  outputs: string;
  maxImages: string;
  compacts: string;
  concurrency: string;
  maxAccounts: string;
  maxRPM: string;
  maxSessions: string;
  queueLimit: string;
  queueWait: string;
  noQueue: boolean;
  firstToken: string;
  priceRate: string;
  topUpRate: string;
  countFree: boolean;
  billing: string;
  balanceURL: string;
  balancePath: string;
  balanceMethod: string;
  balanceToken: string;
  headers: [string, string][];
  extraBody: string;
  replyHeaders: string;
  passHeaders: string;
  proxyMode: ProxyMode;
  proxyURL: string;
  proxyRef: string;
  passUserAgent: boolean;
  unredacted: boolean;
  addresses: string;
  resolve: string;
  limitRestOff: boolean;
  limitRestCap: number;
  retryInPlaceOff: boolean;
  // More endpoints
  modelsURL: string;
  mediaURL: string;
  mediaAPI: string;
  // the image, video and retrieval models unticked, offered no more
  hiddenDrawers: string[];
  hiddenVideomakers: string[];
  hiddenApiModels: string[];
  // what the user says a model makes, staged until Save: id to kind, ""
  // for what its vendor's list says
  kinds: Record<string, ModelKind>;
  // how requests spread over its keys or accounts ("" quota first)
  routing: string;
};

type Extra = {
  baseAPI?: string;
  decide?: string;
  gemini?: string;
  catalog?: string;
  headers?: Record<string, string>;
  extraBody?: Record<string, unknown>;
  replyHeaders?: string[];
  passHeaders?: string[];
  fallback?: string[];
  unlisted?: boolean;
  listOff?: boolean;
  noModels?: boolean;
  bestInFamily?: boolean;
  freeOnly?: boolean;
  chosen?: string[];
  iconFrom?: string;
  passErrors?: boolean;
  streamOff?: boolean;
  socket?: Draft["socket"];
  takesSocket?: boolean;
  contexts?: Record<string, number>;
  outputs?: Record<string, number>;
  compacts?: Record<string, number>;
  maxImages?: Record<string, number>;
  maxConcurrency?: number | null;
  maxAccounts?: number | null;
  maxRPM?: number;
  maxSessions?: number;
  queueLimit?: number;
  queueWait?: number;
  noQueue?: boolean;
  firstToken?: number;
  priceRate?: number;
  topUpRate?: number;
  countFree?: boolean;
  billing?: string;
  balanceURL?: string;
  balancePath?: string;
  balanceMethod?: string;
  proxy?: string;
  passUserAgent?: boolean;
  unredacted?: boolean;
  addresses?: string[];
  resolve?: Record<string, string[]>;
  limitRestOff?: boolean;
  limitRestCap?: number;
  retryInPlaceOff?: boolean;
  modelsURL?: string;
  mediaURL?: string;
  mediaAPI?: string;
  // what the provider takes, as provider.Takes… says
  takesPassErrors?: boolean;
  takesAddresses?: boolean;
  takesResolve?: boolean;
  takesLimitRestOff?: boolean;
  takesListOff?: boolean;
  // a relay's or partner's preset: its Balance URL and field are drawn as a custom provider's are
  balanceQuery?: boolean;
  balanceToken?: { takes: boolean; set: boolean };
  // its image and video models, listed apart from the chat ones, and those unticked
  drawIds?: string[];
  drawNames?: Record<string, string>;
  // a ChatGPT account: its image backend picks the GPT Image version itself
  drawPicks?: boolean;
  hiddenDrawers?: string[];
  filmIds?: string[];
  hiddenVideomakers?: string[];
  // what the user said its image and video models make
  mediaKinds?: Record<string, ModelKind>;
  // the user can say what its models make
  marksKinds?: boolean;
  // its embedding, rerank and audio models, and those unticked
  embedIds?: string[];
  rerankIds?: string[];
  transcribeIds?: string[];
  speechIds?: string[];
  audioNames?: Record<string, string>;
  hiddenApiModels?: string[];
  // how requests spread over its keys or accounts, and the agent's account switching
  routing?: string;
  keepLogin?: boolean;
  keepLoginAs?: string;
  switchOnly?: boolean;
  autoSwitch?: boolean;
};

// EditorProvider is a provider as /api/providers gives it, with the fields
// only the editor reads
export type EditorProvider = Provider & Extra;

// blankProvider is the provider a new custom one's form starts from
export const blankProvider: EditorProvider = {
  id: "", name: "", icon: "", preset: "", host: "", chat: "", responses: "", anthropic: "", website: "", keysUrl: "",
  key: { set: false, masked: "", optional: false }, ready: false, off: false, models: [], exposed: 0, keyList: [],
};

const num = (v: unknown, zero = false) => (zero ? v != null : !!v) ? String(v) : "";

// sizes as the window writes them: 128k, 1m, and model=size after the one for all
export function contextsText(cx?: Record<string, number>): string {
  if (!cx) return "";
  const size = (n: number) => (n % 1e6 === 0 ? `${n / 1e6}m` : n % 1e3 === 0 ? `${n / 1e3}k` : String(n));
  const out = cx["*"] ? [size(cx["*"])] : [];
  for (const [id, n] of Object.entries(cx).sort()) if (id !== "*") out.push(`${id}=${size(n)}`);
  return out.join(", ");
}

export function parseContexts(text: string): { map?: Record<string, number>; error?: string } {
  const map: Record<string, number> = {};
  for (const part of text.split(/[,，\n]/).map((x) => x.trim()).filter(Boolean)) {
    const i = part.lastIndexOf("=");
    const id = i < 0 ? "*" : part.slice(0, i).trim();
    const v = (i < 0 ? part : part.slice(i + 1)).trim().toLowerCase().replace(/_/g, "");
    const m = /^(\d+(?:\.\d+)?)([km]?)$/.exec(v);
    if (!m || !id) return { error: part };
    const n = Math.round(parseFloat(m[1]) * (m[2] === "m" ? 1e6 : m[2] === "k" ? 1e3 : 1));
    if (n > 0) map[id] = n;
  }
  return { map };
}

function maxImagesText(m?: Record<string, number>) {
  return Object.entries(m ?? {})
    .sort(([a], [b]) => Number(a !== "*") - Number(b !== "*") || (a > b ? 1 : a < b ? -1 : 0))
    .map(([k, n]) => (k === "*" ? String(n) : `${k}=${n}`))
    .join(", ");
}

const resolveText = (m?: Record<string, string[]>) => Object.entries(m ?? {}).map(([h, ps]) => `${h} = ${ps.join(", ")}`).join("\n");

function resolveOf(text: string) {
  const out: Record<string, string[]> = {};
  for (const line of text.split("\n")) {
    if (!line.trim()) continue;
    const i = line.indexOf("=");
    out[(i < 0 ? line : line.slice(0, i)).trim()] = i < 0 ? [] : line.slice(i + 1).split(/[,\s]+/).filter(Boolean);
  }
  return out;
}

export function baseAPIOf(p: EditorProvider): Api {
  const picked = (p.baseAPI === "chat" ? "openai" : p.baseAPI) as Api | undefined;
  if (picked && apiField[picked] && (p as Record<string, unknown>)[apiField[picked]]) return picked;
  return p.chat ? "openai" : p.anthropic ? "anthropic" : p.responses ? "responses" : p.gemini ? "gemini" : p.decide ? "decide" : "openai";
}

function pickedOf(p: EditorProvider): string[] {
  const on = p.models.filter((m) => m.on);
  if (!Array.isArray(p.chosen)) return on.map((m) => m.id);
  const picks = new Set(p.chosen);
  return p.models.filter((m) => (m.on || (m as { noAPI?: boolean }).noAPI) && picks.has(m.id)).map((m) => m.id);
}

export function draftOf(p: EditorProvider): Draft {
  const v = (p.proxy ?? "").trim();
  const ref = v.startsWith("@");
  return {
    id: p.id, name: p.name, preset: p.preset, chat: p.chat ?? "", responses: p.responses ?? "", anthropic: p.anthropic ?? "", gemini: p.gemini ?? "", decide: p.decide ?? "", catalog: p.catalog ?? "",
    key: "", api: baseAPIOf(p),
    chosen: pickedOf(p), none: !!p.noModels, best: !!p.bestInFamily, free: !!p.freeOnly, picking: false, typed: "",
    unlisted: !!p.unlisted, listOff: !!p.listOff, icon: p.icon ?? "", iconFrom: p.iconFrom ?? "",
    passErrors: !!p.passErrors, streamOff: !!p.streamOff, socket: p.socket ?? "", fallback: [...(p.fallback ?? [])],
    contexts: contextsText(p.contexts), outputs: contextsText(p.outputs), maxImages: maxImagesText(p.maxImages), compacts: contextsText(p.compacts),
    concurrency: num(p.maxConcurrency, true), maxAccounts: num(p.maxAccounts, true), maxRPM: num(p.maxRPM), maxSessions: num(p.maxSessions),
    queueLimit: num(p.queueLimit), queueWait: num(p.queueWait), firstToken: num(p.firstToken), priceRate: num(p.priceRate), topUpRate: num(p.topUpRate),
    noQueue: p.noQueue ?? false,
    countFree: !!p.countFree, billing: p.billing ?? "",
    balanceURL: p.balanceURL ?? "", balancePath: p.balancePath ?? "", balanceMethod: p.balanceMethod ?? "", balanceToken: "",
    headers: Object.entries(p.headers ?? {}), extraBody: p.extraBody && Object.keys(p.extraBody).length ? JSON.stringify(p.extraBody, null, 2) : "",
    replyHeaders: (p.replyHeaders ?? []).join(", "), passHeaders: (p.passHeaders ?? []).join(", "),
    proxyMode: !v ? "" : v === "direct" ? "direct" : ref ? "saved" : "custom", proxyURL: v && v !== "direct" && !ref ? v : "", proxyRef: ref ? v : "",
    passUserAgent: p.passUserAgent !== false, unredacted: !!p.unredacted,
    addresses: (p.addresses ?? []).join("\n"), resolve: resolveText(p.resolve), limitRestOff: !!p.limitRestOff,
    limitRestCap: p.limitRestCap ?? 0, retryInPlaceOff: !!p.retryInPlaceOff,
    modelsURL: p.modelsURL ?? "", mediaURL: p.mediaURL ?? "", mediaAPI: p.mediaAPI ?? "",
    hiddenDrawers: [...(p.hiddenDrawers ?? [])], hiddenVideomakers: [...(p.hiddenVideomakers ?? [])], hiddenApiModels: [...(p.hiddenApiModels ?? [])],
    kinds: {}, routing: p.routing ?? "",
  };
}

// savedKind is what p's model makes as saved; kindOf, as the form has it now
export const savedKind = (p: EditorProvider, id: string): ModelKind => p.models.find((m) => m.id === id)?.kind ?? p.mediaKinds?.[id] ?? "";
export const kindOf = (p: EditorProvider, d: Draft, id: string): ModelKind => (id in d.kinds ? d.kinds[id] : savedKind(p, id));

// several: it has two or more keys or accounts to spread requests over
export const several = (p: EditorProvider) => p.keyList.length > 1 || (p.account?.logins?.length ?? 0) > 1;

// A model's picks: those picked, else what the vendor's list serves
export type Serves = "list" | "picked" | "best" | "free" | "none";

export const servesMode = (d: Draft): Serves => (d.chosen.length || d.picking ? "picked" : d.none ? "none" : d.best ? "best" : d.free ? "free" : "list");

type ListedModel = Provider["models"][number] & { best?: boolean; noAPI?: boolean; free?: boolean | string; zero?: boolean; disabled?: string };

export const listsFree = (m: ListedModel) => !!m.free || !!m.zero;

// dashed: what the vendor's list serves while none is picked, up to 24
export function dashedIds(p: Provider, d: Draft): string[] {
  if (d.chosen.length || d.picking || d.none) return [];
  return (p.models as ListedModel[])
    .filter((m) => !m.noAPI && (d.free ? listsFree(m) : !d.best || m.best))
    .slice(0, d.free ? 1e9 : 24)
    .map((m) => m.id);
}

// servedIds: the picks; none after Select none; else the vendor's list's
export function servedIds(p: Provider, d: Draft): string[] {
  if (d.chosen.length) return d.chosen;
  if (d.none || d.picking) return [];
  return (p.models as ListedModel[]).filter((m) => (d.best ? m.best : d.free ? listsFree(m) && !m.noAPI : m.on)).map((m) => m.id);
}

export const typedIds = (s: string) => s.split(/[,，\s]+/).map((x) => x.trim()).filter(Boolean);

export function chosenIds(p: Provider, d: Draft): string[] {
  const typed = typedIds(d.typed);
  return [...(typed.length ? dashedIds(p, d) : []), ...d.chosen, ...typed].filter((id, i, all) => all.indexOf(id) === i);
}

const REPLY_NEVER = ["alt-svc", "api-key", "authentication-info", "authorization", "cache-control", "clear-site-data", "connection", "content-security-policy", "cookie", "date", "host", "keep-alive", "link", "location", "origin", "refresh", "retry-after", "server", "set-cookie", "set-cookie2", "strict-transport-security", "te", "trailer", "transfer-encoding", "upgrade", "vary", "www-authenticate", "x-accel-buffering", "x-api-key"];
const REPLY_NEVER_PREFIX = ["content-", "proxy-", "access-control-", "sec-", "x-magpie-"];
const REQUEST_NEVER = ["accept", "accept-encoding", "api-key", "authentication-info", "authorization", "connection", "cookie", "expect", "host", "keep-alive", "origin", "set-cookie", "set-cookie2", "te", "trailer", "transfer-encoding", "upgrade", "www-authenticate", "x-api-key", "x-goog-api-key"];
const REQUEST_NEVER_PREFIX = ["content-", "proxy-", "sec-", "x-magpie-"];

function headerNames(text: string, req: boolean): { value: string[]; error?: string } {
  const value = text.split(",").map((x) => x.trim()).filter(Boolean);
  for (const n of value) {
    if (!/^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(n)) return { value, error: `"${n}" 不是请求头名称` };
    const k = n.toLowerCase();
    if ((req ? REQUEST_NEVER : REPLY_NEVER).includes(k) || (req ? REQUEST_NEVER_PREFIX : REPLY_NEVER_PREFIX).some((x) => k.startsWith(x))) {
      return { value, error: req ? `${n} 永不透传：它带有密钥，或由 magpie 或连接本身写入` : `${n} 永不透传：它由 magpie 写入，或会作用于 magpie 自己的地址` };
    }
  }
  return { value };
}

function extraBodyOf(text: string): { value?: Record<string, unknown>; error?: string } {
  const s = text.trim();
  if (!s) return { value: {} };
  let v: unknown;
  try {
    v = JSON.parse(s);
  } catch {
    return { error: "不是有效的 JSON" };
  }
  if (!v || typeof v !== "object" || Array.isArray(v)) return { error: '请写一个 JSON 对象，如 {"prompt_cache_key": "${sessionId}"}' };
  return { value: v as Record<string, unknown> };
}

function headersOf(rows: [string, string][]) {
  const out: Record<string, string> = {};
  for (const [k, v] of rows) {
    const name = k.trim();
    if (name) out[name] = v.trim();
  }
  return out;
}

const decimalOf = (s: string) => Number(s.replace(/，/g, ".").replace(/^\./, "0."));

// whole numbers, 0 or empty for none, up to max
function wholeOf(v: string, max: number): number | null | undefined {
  const s = v.trim();
  if (!s) return null;
  if (!/^\d+$/.test(s) || +s > max) return undefined;
  return +s;
}

// SaveError names the field a Save stopped at, focused and its message said
export type SaveError = { field?: string; message: string };

// saveBody is what Save sends for a saved provider of keys, or why it can't
export function saveBody(p: EditorProvider, d: Draft, custom: boolean): { body?: Record<string, unknown>; error?: SaveError } {
  const ids = chosenIds(p, d);
  if (d.picking && !ids.length) return { error: { message: "请先选一个模型" } };
  const id = d.id.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "") || p.id;
  const body: Record<string, unknown> = {
    id, from: p.id, name: d.name, preset: d.preset, key: d.key, chat: d.chat, responses: d.responses, anthropic: d.anthropic, gemini: d.gemini.trim(), catalog: d.catalog,
    models: ids, headers: headersOf(d.headers), new: false,
  };
  const xb = extraBodyOf(d.extraBody);
  if (xb.error) return { error: { field: "extra-body", message: `额外请求体：${xb.error}` } };
  body.extraBody = xb.value;
  const rh = headerNames(d.replyHeaders, false);
  if (rh.error) return { error: { field: "reply-headers", message: `透传响应头：${rh.error}` } };
  body.replyHeaders = rh.value;
  const ph = headerNames(d.passHeaders, true);
  if (ph.error) return { error: { field: "pass-headers", message: `透传请求头：${ph.error}` } };
  body.passHeaders = ph.value;
  if (custom) {
    body.decide = d.decide.trim();
    const field = apiField[d.api];
    if (!d[field].trim() && (["chat", "responses", "anthropic", "gemini", "decide"] as const).some((k) => d[k].trim())) {
      return { error: { field: "base-url", message: `Base URL：请填写 ${apis.find((a) => a.value === d.api)?.label} 的地址，或选择已有地址对应的协议` } };
    }
    body.baseAPI = d.api === "openai" ? "chat" : d.api;
    Object.assign(body, { icon: d.icon || "generic", iconFrom: d.iconFrom, balanceURL: d.balanceURL.trim(), balancePath: d.balancePath.trim(), balanceMethod: d.balanceMethod, modelsURL: d.modelsURL.trim() });
  } else if (p.balanceQuery) {
    // a preset's Balance URL and field as the form has them, an emptied one cleared
    Object.assign(body, { balanceURL: d.balanceURL.trim(), balancePath: d.balancePath.trim(), balanceMethod: d.balanceMethod, presetBalance: true });
  }
  if (p.takesListOff) body.listOff = d.listOff;
  Object.assign(body, {
    fallback: d.fallback, unlisted: d.unlisted,
    noModels: d.none && !ids.length, bestInFamily: d.best && !d.none && !ids.length, freeOnly: d.free && !d.none && !ids.length,
    streamOff: d.streamOff,
    hiddenDrawers: d.hiddenDrawers, hiddenVideomakers: d.hiddenVideomakers, hiddenApiModels: d.hiddenApiModels,
    unredacted: d.unredacted, countFree: d.countFree, billing: d.billing, limitRestOff: d.limitRestOff,
    limitRestCap: d.limitRestCap, retryInPlaceOff: d.retryInPlaceOff,
    passUserAgent: d.passUserAgent,
  });
  if (p.takesPassErrors ?? custom) body.passErrors = d.passErrors;
  if (d.socket || p.socket) body.socket = d.socket;
  // a custom provider's image and video address, sent once changed: left
  // out, the saved one stays
  if (custom && (d.mediaURL.trim() !== (p.mediaURL ?? "") || d.mediaAPI !== (p.mediaAPI ?? ""))) Object.assign(body, { mediaURL: d.mediaURL.trim(), mediaAPI: d.mediaAPI });
  // what the user said its models make, each one changed
  if (Object.keys(d.kinds).length) body.modelPrefs = Object.fromEntries(Object.entries(d.kinds).map(([id, kind]) => [id, { kind }]));
  if (d.routing !== (p.routing ?? "")) body.routing = d.routing;
  for (const [k, label] of [["contexts", "上下文窗口"], ["outputs", "最大输出"], ["compacts", "压缩阈值"]] as const) {
    const cx = parseContexts(d[k]);
    if (cx.error) return { error: { field: k, message: `${label}：${cx.error} 不是如 128k 或 model=1m 的写法` } };
    body[k] = cx.map;
  }
  const images: Record<string, number> = {};
  for (const x of d.maxImages.split(/[,，\n]/).map((s) => s.trim()).filter(Boolean)) {
    const m = /^(?:(.+?)\s*=\s*)?(\d+)$/.exec(x);
    if (!m || +m[2] > 1000) return { error: { field: "max-images", message: `每次请求的图片数：${x} 不是不超过 1000 的整数` } };
    if (+m[2]) images[m[1] || "*"] = +m[2];
  }
  body.maxImages = images;
  const proxy = d.proxyMode === "direct" ? "direct" : d.proxyMode === "saved" ? d.proxyRef || null : d.proxyMode === "custom" ? d.proxyURL.trim() || null : "";
  if (proxy === null) return { error: { field: "proxy", message: "代理：请填写地址，例如 http://127.0.0.1:7890" } };
  body.proxy = proxy;
  const concurrency = wholeOf(d.concurrency, 1000);
  if (concurrency === undefined) return { error: { field: "concurrency", message: "同时请求数：0 到 1000 的整数" } };
  body.maxConcurrency = concurrency;
  const accounts = wholeOf(d.maxAccounts, 1000);
  if (accounts === undefined) return { error: { field: "max-accounts", message: "同时使用的账号数：0 到 1000 的整数" } };
  body.maxAccounts = accounts;
  body.noQueue = d.noQueue;
  for (const [k, max, label] of [["queueLimit", 10000, "排队上限"], ["queueWait", 3600, "排队等待"], ["firstToken", 600, "迟迟不出字"], ["maxRPM", 10000, "每分钟请求数"], ["maxSessions", 1000, "同时会话数"]] as const) {
    const value = d.noQueue && (k === "queueLimit" || k === "queueWait") ? String(p[k] ?? "") : d[k];
    const v = wholeOf(value, max);
    if (v === undefined) return { error: { field: k, message: `${label}：0 到 ${max} 的整数` } };
    body[k] = v ?? 0;
  }
  const rate = d.priceRate.trim();
  if (rate) {
    const n = decimalOf(rate);
    if (!(n >= 0 && n <= 1000) || Math.abs(n * 1000 - Math.round(n * 1000)) > 1e-6) return { error: { field: "price-rate", message: "价格倍率：0 到 1000 之间的数，最多三位小数" } };
    body.priceRate = n;
  } else body.priceRate = null;
  const top = d.topUpRate.trim();
  if (top) {
    const n = decimalOf(top);
    if (!(n > 0 && n <= 1000) || Math.abs(n * 10000 - Math.round(n * 10000)) > 1e-6) return { error: { field: "top-up-rate", message: "充值折扣：大于 0、不超过 1000 的数，最多四位小数" } };
    body.topUpRate = n;
  } else body.topUpRate = null;
  if (d.balanceToken) body.balanceToken = d.balanceToken;
  if (p.takesAddresses ?? custom) body.addresses = d.addresses.split(/[\s,]+/).filter(Boolean);
  if (p.takesResolve ?? custom) body.resolve = resolveOf(d.resolve);
  return { body };
}

// the form as it stands, for Detect, Fetch models and Test models to ask
// with before a Save: nothing is saved by them
export function asTyped(d: Draft) {
  return {
    typed: true, key: d.key.trim(), chat: d.chat.trim(), responses: d.responses.trim(), anthropic: d.anthropic.trim(), gemini: d.gemini.trim(), modelsURL: d.modelsURL.trim(),
    headers: headersOf(d.headers), ...(d.api === "decide" || (!d.preset && d.decide.trim()) ? { decide: d.decide.trim() } : {}),
  };
}

export const same = (a: Draft, b: Draft) => JSON.stringify(a) === JSON.stringify(b);
