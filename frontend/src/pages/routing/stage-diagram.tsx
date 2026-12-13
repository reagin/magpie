import { useLayoutEffect, useRef, useState } from "react";
import { X } from "lucide-react";
import type { TraceRoute, Weighed } from "@/api/trace.api";
import { Tag } from "@/components/list";
import { MagpieLogo } from "@/components/magpie-logo";
import { ProviderIcon } from "@/components/provider-icon";
import { cn } from "cn";
import { agentOf, failWord, seatFacts, tryOk, who } from "./explain";

// how many of those weighed the diagram draws; the rest are counted
const shownSeats = 5;

type SeatState = { tone: "now" | "ok" | "bad" | "rest" | "idle"; said: string };

// seatState is how one weighed did on the request: answering, answered,
// failed, resting or not asked
function seatState(r: TraceRoute, w: Weighed): SeatState {
  const tries = r.tries.filter((t) => t.id === w.id && (!t.model || t.model === w.model));
  const t = tries.at(-1);
  if (t && !t.done) return { tone: "now", said: "正在回答" };
  if (t && tryOk(t)) return { tone: "ok", said: "回答了这个请求" };
  if (t) return { tone: "bad", said: t.fail === "canceled" ? "已取消" : `${t.status ?? ""} · ${failWord(t.fail, t.rest)}`.replace(/^ · /, "") };
  if (w.rest) {
    const at = new Date(w.rest.until).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });
    return { tone: "rest", said: `休息中 · ${at} 恢复` };
  }
  return { tone: "idle", said: "" };
}

type Wire = { d: string; tone: "line" | "lit" | "live" | "rest" };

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

// StageDiagram is the request's way: the agent that asked, magpie in the
// middle with the routing that picked, and each one weighed for it, the
// wire to the one answering running while it does.
export function StageDiagram({ route: r, address, mode, idle }: { route: TraceRoute | null; address: string; mode: string; idle: string }) {
  const box = useRef<HTMLDivElement>(null);
  const agent = useRef<HTMLDivElement>(null);
  const hub = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLOListElement>(null);
  const [wires, setWires] = useState<Wire[]>([]);
  const seats = r?.order.slice(0, shownSeats) ?? [];
  const states = r ? seats.map((w) => seatState(r, w)) : [];
  // what the routing weighed each by, beside how it did
  const facts = seats.map(seatFacts);
  const more = (r?.order.length ?? 0) - seats.length;
  const key = JSON.stringify([r?.id, states.map((s) => s.tone)]);

  useLayoutEffect(() => {
    const draw = () => {
      const o = box.current?.getBoundingClientRect();
      const h = hub.current?.getBoundingClientRect();
      if (!o || !h || !r) {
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
        out.push({ d: curve(h, first, o), tone: live ? "live" : states.some((s) => s.tone === "ok") ? "lit" : "line" });
      } else {
        rows.forEach((row, i) => {
          const s = states[i];
          out.push({ d: curve(h, row.getBoundingClientRect(), o), tone: s?.tone === "now" ? "live" : s?.tone === "ok" ? "lit" : s?.tone === "rest" ? "rest" : "line" });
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
    if (!r || !hub.current || matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    hub.current.animate([{ transform: "scale(1)" }, { transform: "scale(1.04)" }, { transform: "scale(1)" }], { duration: 400, easing: "ease-out" });
  }, [r?.id]);

  return (
    <div ref={box} className="relative grid grid-cols-[fit-content(max(124px,15%))_fit-content(max(124px,15%))_minmax(0,1fr)] items-center gap-x-14 px-0.5 py-[22px] max-md:grid-cols-2 max-md:gap-x-10 max-md:gap-y-6">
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
            )}
          />
        ))}
      </svg>
      {r ? (
        <div ref={agent} className="relative flex min-w-[124px] flex-col items-center gap-0.5 rounded-card border bg-card px-2 pt-3 pb-2.5 text-center">
          <ProviderIcon name={r.agentIcon} className="mb-[3px] size-[26px]" />
          <b className="max-w-full truncate text-sm font-semibold">{agentOf(r)}</b>
          <small className="max-w-full truncate font-mono text-2xs text-muted-foreground" title={r.model}>{r.model}</small>
        </div>
      ) : (
        <div className="max-md:hidden" />
      )}
      <div ref={hub} className="relative flex min-w-[124px] flex-col items-center gap-0.5 rounded-card border border-foreground bg-card px-2 pt-3 pb-2.5 text-center shadow-[0_0_0_4px_var(--color-surface-2)]">
        <MagpieLogo className="mb-[3px] size-[26px]" />
        <b className="text-sm font-semibold">magpie</b>
        <small className="max-w-full truncate text-2xs text-muted-foreground tabular-nums" title={address}>{address || "—"}</small>
        {mode && <Tag className="mt-1.5">{mode}</Tag>}
      </div>
      <ol ref={list} className="relative grid min-w-0 content-start gap-[7px] max-md:col-span-2">
        {r && seats.length > 0 ? (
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
                <span className="flex min-w-0 items-center">
                  <ProviderIcon name={w.icon} className="mr-[7px] size-4" />
                  <span className="min-w-0 shrink truncate font-medium">{who(w)}</span>
                  <code className="ml-[7px] min-w-0 shrink-[2] truncate rounded-xs bg-surface-2 px-[5px] font-mono text-2xs text-text-secondary">{w.model}</code>
                  {w.fallback && <Tag className="ml-1.5 h-4">备用</Tag>}
                </span>
                {(s.said || facts[i]) && (
                  <span className="col-start-2 truncate text-sub tabular-nums" title={[s.said, facts[i]].filter(Boolean).join(" · ")}>
                    {s.said && <span className={on ? "text-foreground" : s.tone === "bad" ? "text-destructive" : "text-muted-foreground"}>{s.said}</span>}
                    {s.said && facts[i] && <span className="text-text-faint"> · </span>}
                    {facts[i] && <span className="text-text-faint">{facts[i]}</span>}
                  </span>
                )}
              </li>
            );
          })
        ) : (
          <li className="rounded-[10px] border border-dashed px-3 py-[9px] text-center text-sm text-muted-foreground">{r ? "没有谁可以接手" : idle}</li>
        )}
        {more > 0 && <li className="px-3 text-sub text-muted-foreground">还有 {more} 个</li>}
      </ol>
    </div>
  );
}
