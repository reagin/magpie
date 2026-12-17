import { X } from "lucide-react";
import type { TraceRoute, Try } from "@/api/trace.api";
import { TimeBar, type TimePart } from "@/components/time-bar";
import { cn } from "cn";
import { firstWhy, keptWhy, leftSaid, saidOf, timeParts, tryOk, trySaid, who } from "./explain";

// a step is a line, and for a try what the provider returned under it
type Step = { text: string; kind: "why" | "note" | "ok" | "bad" | "wait"; said?: string };

// a step is a line in a list: its last full stop goes
const line = (s: string) => s.replace(/。$/, "");

// steps is the request's story, line by line: why the first went first,
// then each try with what the provider returned
function steps(r: TraceRoute): Step[] {
  const kept = keptWhy(r);
  const out: Step[] = r.capHeld && !r.tries.length
    ? [{ text: `${who(r.capHeld)}：${leftSaid(r.capHeld)}`, kind: "bad" }]
    : [{ text: kept || line(firstWhy(r)), kind: "why" }];
  for (const w of r.left ?? []) {
    if (w.capped && w.capWindow && !w.noCredits) out.push({ text: `${who(w)}：${leftSaid(w)}`, kind: "note" });
  }
  const m = r.masked;
  if (m?.n || m?.warned) out.push({ text: [m.n ? `脱敏替换了 ${m.n} 处、${m.distinct} 个不同的值` : "", m.warned ? `${m.warned} 处按原样发出` : ""].filter(Boolean).join("，"), kind: "note" });
  r.tries.forEach((t: Try, i) => {
    out.push({
      text: line(trySaid(r, i)),
      kind: !t.done ? "wait" : tryOk(t) ? "ok" : "bad",
      said: t.done && !tryOk(t) && t.error ? `供应商返回：${saidOf(t)}` : undefined,
    });
  });
  if (r.done && !r.tries.length && !r.capHeld) out.push({ text: `没有尝试任何一个：${r.error || r.status || ""}`, kind: "bad" });
  return out;
}

// timesOf is where each finished try's time went, numbered when there
// were more than one
function timesOf(r: TraceRoute): { label: string; parts: TimePart[] }[] {
  const out = r.tries.map((t, i) => ({ n: i + 1, parts: t.done ? timeParts(t, i === 0 ? r.masking : 0) : [] })).filter((x) => x.parts.length);
  return out.map((x) => ({ label: r.tries.length > 1 ? `第 ${x.n} 次耗时` : "耗时", parts: x.parts }));
}

// RouteSteps tells how a request was routed, line by line: why the first
// went first and what each try answered. Keyed by the request, so another
// one starts its steps at the top.
export function RouteSteps({ route: r, className }: { route: TraceRoute; className?: string }) {
  return (
    <ol key={r.id} className={cn("grid content-start gap-[5px] text-ctl leading-[1.45]", className)} aria-label="路由经过">
      {steps(r).map((s, i) => (
        <li key={i} className={cn("relative pl-5 text-text-secondary", s.kind === "why" && "text-foreground", s.kind === "note" && "text-muted-foreground")}>
          <Mark kind={s.kind} />
          {s.text}
          {s.said && <div className="mt-0.5 font-mono text-sub text-muted-foreground [overflow-wrap:anywhere] whitespace-pre-wrap select-text">{s.said}</div>}
        </li>
      ))}
    </ol>
  );
}

// RouteTimes is where each finished try's time went, a bar each, numbered
// when there were more than one; nothing when no try was timed.
export function RouteTimes({ route: r, className }: { route: TraceRoute; className?: string }) {
  const times = timesOf(r);
  if (!times.length) return null;
  return (
    <div className={cn("grid content-start gap-3 text-ctl", className)} aria-label="耗时">
      {times.map((t, i) => <TimeBar key={i} parts={t.parts} label={t.label} className="max-w-none" />)}
    </div>
  );
}

// timed says a try of the request has a time to show (RouteTimes)
export const timed = (r: TraceRoute) => timesOf(r).length > 0;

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
        kind === "note" && "top-[.6em] left-1.5 size-1 border border-muted-foreground bg-transparent",
      )}
    />
  );
}
