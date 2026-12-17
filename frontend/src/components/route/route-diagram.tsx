import { useLayoutEffect, useRef, useState } from "react";
import { X } from "lucide-react";
import type { TraceRoute, Weighed } from "@/api/trace.api";
import { Tag } from "@/components/list";
import { MagpieLogo } from "@/components/magpie-logo";
import { NameLink, type Opener } from "@/components/name-link";
import { ProviderIcon } from "@/components/provider-icon";
import { cn } from "cn";
import { agentOf, failWord, leftSaid, leftWhy, ownOf, seatFacts, tryOk, who } from "./explain";

// how many of those weighed the diagram draws; the rest are counted
const shownSeats = 5;

type SeatState = { tone: "now" | "ok" | "bad" | "rest" | "idle"; said: string };

const hm = (t: string) => new Date(t).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });

// seatState is how one weighed did on the request: answering, answered,
// failed (and resting after it), resting or not asked
function seatState(r: TraceRoute, w: Weighed): SeatState {
  const tries = r.tries.filter((t) => t.id === w.id && (!t.model || t.model === w.model));
  const t = tries.at(-1);
  if (t && !t.done) return { tone: "now", said: "正在回答" };
  if (t && tryOk(t)) return { tone: "ok", said: "已回答" };
  if (t) {
    if (t.fail === "canceled") return { tone: "bad", said: "已取消" };
    const after = t.rest ?? w.rest;
    const rest = after && new Date(after.until).getTime() > new Date(t.start).getTime() ? ` · 休息到 ${hm(after.until)}` : "";
    return { tone: "bad", said: `${t.status ?? ""} · ${failWord(t.fail, t.rest)}`.replace(/^ · /, "") + rest };
  }
  if (w.rest) return { tone: "rest", said: `休息到 ${hm(w.rest.until)}` };
  return { tone: "idle", said: "" };
}

type Wire = { d: string; tone: "line" | "lit" | "live" | "rest" | "bad" };

// curve joins two boxes, side to side when one is beside the other, top
// to bottom when it is under it
function curve(a: DOMRect, b: DOMRect, o: DOMRect): string {
  if (b.top >= a.bottom - 1) {
    const x1 = a.left + a.width / 2 - o.left;
    const y1 = a.bottom - o.top;
    const x2 = Math.min(Math.max(x1 + o.left, b.left + 12), b.right - 12) - o.left;
    const y2 = b.top - o.top;
    const k = (y2 - y1) / 2;
    return `M${x1} ${y1} C${x1} ${y1 + k} ${x2} ${y2 - k} ${x2} ${y2}`;
  }
  const x1 = a.right - o.left;
  const y1 = a.top + a.height / 2 - o.top;
  const x2 = b.left - o.left;
  const y2 = b.top + b.height / 2 - o.top;
  const k = (x2 - x1) / 2;
  return `M${x1} ${y1} C${x1 + k} ${y1} ${x2 - k} ${y2} ${x2} ${y2}`;
}

// RouteDiagram is the request's way: the agent that asked, magpie in the
// middle with the routing that picked, and each one weighed for it, the
// wire to the one answering running while it does, to one that failed
// dashed in the danger colour; those left out are named under them. It
// lays itself out by its own width: three columns across all of it where
// they fit, the ones weighed taking half; under the agent and magpie
// where they don't. A seat's state ends its first line, or starts the
// next where the line is short; what the routing weighed it by is last.
// A seat's provider and the group the agent asked for open their editors.
export function RouteDiagram({ route: r, mode, openProvider, openGroup }: { route: TraceRoute; mode: string; openProvider?: Opener; openGroup?: Opener }) {
  const box = useRef<HTMLDivElement>(null);
  const agent = useRef<HTMLDivElement>(null);
  const hub = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLOListElement>(null);
  const [wires, setWires] = useState<Wire[]>([]);
  const seats = r.order.slice(0, shownSeats);
  const states = seats.map((w) => seatState(r, w));
  // what the routing weighed each by, beside how it did
  const facts = seats.map(seatFacts);
  const more = r.order.length - seats.length;
  const left = r.left ?? [];
  const key = JSON.stringify([r.id, states.map((s) => s.tone)]);

  useLayoutEffect(() => {
    const draw = () => {
      const o = box.current?.getBoundingClientRect();
      const h = hub.current?.getBoundingClientRect();
      if (!o || !h) {
        setWires([]);
        return;
      }
      const out: Wire[] = [];
      const a = agent.current?.getBoundingClientRect();
      if (a) out.push({ d: curve(a, h, o), tone: !r.done ? "live" : r.tries.length ? "lit" : "line" });
      const rows = [...(list.current?.querySelectorAll<HTMLElement>(":scope > li[data-seat]") ?? [])];
      const first = rows[0]?.getBoundingClientRect();
      if (first && first.top >= h.bottom - 1) {
        // under magpie, on a narrow stage: one wire down to the list
        const live = states.some((s) => s.tone === "now");
        out.push({ d: curve(h, first, o), tone: live ? "live" : states.some((s) => s.tone === "ok") ? "lit" : states.some((s) => s.tone === "bad") ? "bad" : "line" });
      } else {
        rows.forEach((row, i) => {
          const s = states[i];
          out.push({ d: curve(h, row.getBoundingClientRect(), o), tone: s?.tone === "now" ? "live" : s?.tone === "ok" ? "lit" : s?.tone === "rest" ? "rest" : s?.tone === "bad" ? "bad" : "line" });
        });
      }
      setWires(out);
    };
    draw();
    const ro = new ResizeObserver(draw);
    if (box.current) ro.observe(box.current);
    return () => ro.disconnect();
  }, [key]); // key names what draw reads of the route

  // magpie's box ticks once as each new request comes
  useLayoutEffect(() => {
    if (!hub.current || matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    hub.current.animate([{ transform: "scale(1)" }, { transform: "scale(1.04)" }, { transform: "scale(1)" }], { duration: 400, easing: "ease-out" });
  }, [r.id]);

  return (
    <div ref={box} className="relative grid grid-cols-2 items-center gap-x-10 gap-y-6 px-0.5 py-[22px] @2xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,2fr)] @2xl:gap-x-14">
      <svg className="pointer-events-none absolute inset-0 size-full overflow-visible" aria-hidden>
        {wires.map((w, i) => (
          <path
            key={i}
            d={w.d}
            fill="none"
            strokeWidth={1.5}
            className={cn(
              "stroke-border transition-opacity duration-300",
              (w.tone === "lit" || w.tone === "live") && "stroke-muted-foreground",
              w.tone === "live" && "animate-[wire-flow_.7s_linear_infinite] [stroke-dasharray:3_5]",
              w.tone === "rest" && "opacity-45 [stroke-dasharray:2_6]",
              w.tone === "bad" && "stroke-destructive opacity-70 [stroke-dasharray:3_4]",
            )}
          />
        ))}
      </svg>
      <div ref={agent} className="relative flex min-w-[124px] flex-col items-center gap-0.5 rounded-card border bg-card px-2 pt-3 pb-[7px] text-center">
        <ProviderIcon name={r.agentIcon} className="mb-[3px] size-[26px]" />
        <b className="max-w-full truncate text-sm font-semibold">{agentOf(r)}</b>
        {r.callerKeyName && <small className="max-w-full truncate text-2xs text-muted-foreground" title={`网关密钥 ${r.callerKeyName}`}>网关密钥 {r.callerKeyName}</small>}
        <small className="max-w-full truncate pb-[3px] font-mono text-2xs text-muted-foreground" title={r.model}><NameLink onOpen={openGroup?.(r.group?.id)}>{r.model}</NameLink></small>
      </div>
      <div ref={hub} className="relative flex min-w-[124px] flex-col items-center gap-0.5 rounded-card border border-foreground bg-card px-2 pt-3 pb-2.5 text-center shadow-[0_0_0_4px_var(--color-surface-2)]">
        <MagpieLogo className="mb-[3px] size-[26px]" />
        <b className="text-sm font-semibold">magpie</b>
        <small className="max-w-full truncate text-2xs text-muted-foreground">{mode || "只有一个可选"}</small>
      </div>
      <ol ref={list} className="relative col-span-2 grid w-full min-w-0 content-start gap-[7px] @2xl:col-span-1">
        {seats.length > 0 ? (
          seats.map((w, i) => {
            const s = states[i];
            const on = s.tone === "ok" || s.tone === "now";
            return (
              <li
                key={`${w.id}\u0000${w.model}`}
                data-seat=""
                className={cn(
                  "grid grid-cols-[10px_minmax(0,1fr)] items-center gap-x-2.5 gap-y-1 rounded-[10px] border bg-card px-3 py-[9px] text-sm transition-[opacity,border-color] duration-300",
                  on && "border-foreground",
                  s.tone === "rest" && "opacity-60",
                )}
              >
                {s.tone === "bad" ? (
                  <X className="size-2.5 text-destructive" strokeWidth={3.5} aria-hidden />
                ) : (
                  <span aria-hidden className={cn("size-2 rounded-full border-[1.5px] border-muted-foreground", on && "border-foreground bg-foreground", s.tone === "now" && "animate-pulse")} />
                )}
                <span className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
                  <span className="flex min-w-[min(100%,10rem)] flex-1 items-center">
                    <ProviderIcon name={w.icon} className="mr-[7px] size-4" />
                    <span className="min-w-0 shrink truncate font-medium">
                      <NameLink onOpen={openProvider?.(w.provider)}>{w.name}</NameLink>
                      {ownOf(w) && ` · ${ownOf(w)}`}
                    </span>
                    <code className="ml-[7px] min-w-0 shrink-[2] truncate rounded-xs bg-surface-2 px-[5px] font-mono text-2xs text-text-secondary">{w.model}</code>
                    {w.fallback && <Tag className="ml-1.5 h-4">备用</Tag>}
                  </span>
                  {s.said && (
                    <span className={cn("max-w-full min-w-0 truncate text-sub tabular-nums", on ? "text-foreground" : s.tone === "bad" ? "text-destructive" : "text-muted-foreground")} title={s.said}>{s.said}</span>
                  )}
                </span>
                {facts[i] && <span className="col-start-2 truncate text-sub text-text-faint tabular-nums" title={facts[i]}>{facts[i]}</span>}
              </li>
            );
          })
        ) : (
          <li className="rounded-[10px] border border-dashed px-3 py-[9px] text-center text-sm text-muted-foreground">没有谁可以接手</li>
        )}
        {more > 0 && <li className="px-3 text-sub text-muted-foreground">还有 {more} 个</li>}
        {left.length > 0 && (
          <li className="line-clamp-2 px-3 text-sub text-muted-foreground" title={left.map((w) => `${who(w)}：${leftSaid(w)}`).join("\n")}>
            未参与：{left.slice(0, 3).map((w) => `${who(w)}（${leftWhy(w)}）`).join("、")}
            {left.length > 3 && ` 等 ${left.length} 个`}
          </li>
        )}
      </ol>
    </div>
  );
}
