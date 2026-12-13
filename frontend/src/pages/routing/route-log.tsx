import { Link } from "react-router";
import { X } from "lucide-react";
import type { TraceRoute, Try } from "@/api/trace.api";
import { Button } from "@/components/ui/button";
import { cn } from "cn";
import { dayOf, requestsHref } from "@/utils/links";
import { askedWhy, firstWhy, ms1, saidOf, timeParts, tryOk, trySaid, whoWords, type TimePart } from "./explain";

const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });

type Step = { text: string; kind: "asked" | "why" | "ok" | "bad" | "wait" | "aside" | "said"; time?: TimePart[] };

// steps is the request's story, line by line
function steps(r: TraceRoute): Step[] {
  const out: Step[] = [{ text: askedWhy(r), kind: "asked" }, { text: firstWhy(r), kind: "why" }];
  r.tries.forEach((t: Try, i) => {
    out.push({ text: trySaid(r, i), kind: !t.done ? "wait" : tryOk(t) ? "ok" : "bad" });
    const parts = t.done ? timeParts(t, i === 0 ? r.masking : 0) : [];
    if (parts.length) out.push({ text: "时间花在哪里", kind: "aside", time: parts });
    if (t.done && !tryOk(t) && t.error) out.push({ text: `原话：${saidOf(t)}`, kind: "said" });
  });
  if (r.done && !r.tries.length) out.push({ text: `没有尝试任何一个：${r.error || r.status || ""}`, kind: "bad" });
  return out;
}

// the parts of a try's time in their colours: the series colours, as
// they encode data (DESIGN.md)
const whoTone: Record<TimePart["who"], string> = { magpie: "bg-chart-1", net: "bg-chart-2", vendor: "bg-chart-7" };

function TimeBar({ parts }: { parts: TimePart[] }) {
  const total = parts.reduce((a, p) => a + p.ms, 0) || 1;
  const sums = new Map<TimePart["who"], number>();
  for (const p of parts) sums.set(p.who, (sums.get(p.who) ?? 0) + p.ms);
  return (
    <div className="grid max-w-[560px] gap-[5px]">
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-text-secondary">
        <span>时间花在哪里</span>
        {[...sums].map(([w, ms]) => (
          <span key={w} className="inline-flex items-center gap-[5px] tabular-nums">
            <i className={cn("size-[7px] rounded-[2px]", whoTone[w])} aria-hidden />
            {whoWords[w]} {ms1(ms)}
          </span>
        ))}
      </div>
      <div className="flex h-1.5 gap-px overflow-hidden rounded-[3px] bg-border" aria-hidden>
        {parts.map((p, i) => (
          <span key={i} className={cn("min-w-0.5", whoTone[p.who])} style={{ flexGrow: p.ms / total }} title={`${p.label} ${ms1(p.ms)}`} />
        ))}
      </div>
      <ul className="flex flex-wrap gap-x-3.5 gap-y-0.5">
        {parts.map((p, i) => (
          <li key={i} className="inline-flex items-center gap-[5px] text-sub">
            <i className={cn("size-[7px] rounded-[2px]", whoTone[p.who])} aria-hidden />
            <span>{p.label}</span>
            <span className="text-text-secondary tabular-nums">{ms1(p.ms)}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

// the Requests page with the route's calls: of its day, today's within
// today so the page keeps its usual period
function requestsOfRoute(r: TraceRoute) {
  const day = dayOf(r.time);
  return day === dayOf(Date.now()) ? requestsHref({ period: "today", route: String(r.id) }) : requestsHref({ period: "all", day, route: String(r.id) });
}

// RouteLog tells how the request shown was routed, step by step: what was
// asked, why the first went first, what each try answered and where its
// time went.
export function RouteLog({ route: r, pinned, onLive }: { route: TraceRoute; pinned: boolean; onLive: () => void }) {
  return (
    <div className="mt-2.5 border-t pt-2.5">
      <div className="flex min-h-7 flex-wrap items-center gap-x-1 text-xs font-semibold">
        <span className="mr-auto">{clock.format(new Date(r.time))} 的请求是怎么路由的</span>
        <Button variant="ghost" size="sm" asChild>
          <Link to={requestsOfRoute(r)}>查看请求</Link>
        </Button>
        {pinned && <Button variant="ghost" size="sm" onClick={onLive}>回到实时</Button>}
      </div>
      {/* keyed by the request: another one starts its steps at the top */}
      <ol key={r.id} className="mt-1.5 grid max-h-[200px] content-start gap-[5px] overflow-y-auto">
        {steps(r).map((s, i) => (
          <li key={i} className={cn("relative pl-5 text-ctl leading-[1.45] text-text-secondary", s.kind === "why" && "text-foreground", (s.kind === "aside" || s.kind === "said") && "text-muted-foreground", s.kind === "said" && "font-mono text-sub [overflow-wrap:anywhere] whitespace-pre-wrap select-text")}>
            <Mark kind={s.kind} />
            {s.time ? <TimeBar parts={s.time} /> : s.text}
          </li>
        ))}
      </ol>
    </div>
  );
}

function Mark({ kind }: { kind: Step["kind"] }) {
  if (kind === "bad") return <X className="absolute top-[.32em] left-[3px] size-2.5 text-destructive" strokeWidth={3.5} aria-hidden />;
  return (
    <span
      aria-hidden
      className={cn(
        "absolute top-[.5em] left-[5px] size-1.5 rounded-full bg-muted-foreground",
        kind === "why" && "bg-foreground",
        kind === "ok" && "bg-success",
        kind === "wait" && "animate-pulse bg-warning",
        (kind === "aside" || kind === "said") && "top-[.6em] left-1.5 size-1 border border-muted-foreground bg-transparent",
      )}
    />
  );
}
