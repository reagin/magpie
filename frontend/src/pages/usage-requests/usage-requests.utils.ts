import { hitRate, type RequestRow } from "@/api/usage.api";
import type { TimePart } from "@/components/time-bar";

// What a request row says of itself, the same in the list and in its
// details.

export const failed = (r: RequestRow) => !r.canceled && (!!r.err || r.status >= 400);

// the model the agent asked for
export const asked = (r: RequestRow) => r.req || r.model || r.ep || "";

// the model that answered, where it isn't the one asked for
export const servedOf = (r: RequestRow) => (r.served && r.served !== asked(r) && r.served !== asked(r).split("/").pop() ? r.served : "");

// the agent that asked, its gateway key beside it: the key is never the
// agent's name
export const agentLine = (r: RequestRow) => [r.agentName || r.agent, r.callerKeyName && `网关密钥 ${r.callerKeyName}`].filter(Boolean).join(" · ") || "—";

const sameDay = (t: string) => new Date(t).toDateString() === new Date().toDateString();
const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
const dayClock = new Intl.DateTimeFormat("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });
// today's requests by their time, older ones by their day too
export const whenOf = (t: string) => (sameDay(t) ? clock : dayClock).format(new Date(t));

// what became of it, in a few words that fit its column: done, failed
// with its status, or turned away by the gateway itself (no provider was
// asked, so no call: what the summary counts apart), and its tries
export function resultOf(r: RequestRow) {
  const tries = r.tries && r.tries > 1 ? ` · ${r.tries} 次` : "";
  if (r.canceled) return `已取消${tries}`;
  if (failed(r)) return `${r.status || "—"} ${r.provider ? "失败" : "网关拒绝"}${tries}`;
  return `成功${tries}`;
}

// a request's own hit rate, of a vendor that counts its cache
export const hitOf = (r: RequestRow) => (r.cache_unknown ? null : hitRate({ calls: 1, errors: 0, input: r.in, output: r.out, cache_read: r.cache_read, cache_write: r.cache_write ?? 0, reasoning: 0, cost: 0, unpriced: 0 }));

// where the request's time went, from what its record kept: magpie's work
// and the masking in it, the failed tries before and the wait for a
// slot, getting the answering try out, the vendor's first token, and the
// writing of the rest; none where only the total is known. The route's
// own record splits it finer (RouteTimes), and is shown in its place
// while the history keeps it.
export function timeOf(r: RequestRow): TimePart[] {
  const sent = r.sent_ms ?? 0;
  const own = r.own_ms ?? 0;
  if (!sent && !own) return [];
  const out: TimePart[] = [];
  const add = (who: TimePart["who"], label: string, ms: number) => {
    if (ms >= 0.1) out.push({ who, label, ms });
  };
  const masking = r.masking_ms ?? 0;
  add("magpie", "脱敏", masking);
  add("magpie", "magpie 内耗时", own - masking);
  add("magpie", "排队等空位", r.queued_ms ?? 0);
  add("vendor", "之前失败的尝试", r.retried_ms ?? 0);
  if (sent) add("net", "连接与发送", sent - own - (r.retried_ms ?? 0) - (r.queued_ms ?? 0));
  const ttft = r.ttft_ms ?? 0;
  if (ttft && sent) {
    add("vendor", "首字耗时", ttft - sent);
    add("vendor", "流式输出", r.ms - ttft);
  } else add("vendor", "供应商回复", r.ms - (sent || own));
  return out;
}
