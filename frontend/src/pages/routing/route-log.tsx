import { X } from "lucide-react";
import type { TraceRoute, Try } from "@/api/trace.api";
import { TimeBar, type TimePart } from "@/components/time-bar";
import { cn } from "cn";
import { firstWhy, keptWhy, saidOf, timeParts, tryOk, trySaid } from "./explain";

// a step is a line, and for a try what the provider returned under it
// and where its time went beside it
type Step = { text: string; kind: "why" | "note" | "ok" | "bad" | "wait"; said?: string; time?: TimePart[] };

// a step is a line in a list: its last full stop goes
const line = (s: string) => s.replace(/。$/, "");

// steps is the request's story, line by line: why the first went first,
// then each try with what the provider returned and where its time went
function steps(r: TraceRoute): Step[] {
  const kept = keptWhy(r);
  const out: Step[] = [{ text: kept || line(firstWhy(r)), kind: "why" }];
  const m = r.masked;
  if (m?.n || m?.warned) out.push({ text: [m.n ? `脱敏替换了 ${m.n} 处、${m.distinct} 个不同的值` : "", m.warned ? `${m.warned} 处按原样发出` : ""].filter(Boolean).join("，"), kind: "note" });
  r.tries.forEach((t: Try, i) => {
    const parts = t.done ? timeParts(t, i === 0 ? r.masking : 0) : [];
    out.push({
      text: line(trySaid(r, i)),
      kind: !t.done ? "wait" : tryOk(t) ? "ok" : "bad",
      said: t.done && !tryOk(t) && t.error ? `供应商返回：${saidOf(t)}` : undefined,
      time: parts.length ? parts : undefined,
    });
  });
  if (r.done && !r.tries.length) out.push({ text: `没有尝试任何一个：${r.error || r.status || ""}`, kind: "bad" });
  return out;
}

// RouteLog tells how the request shown was routed, step by step: why the
// first went first, what each try answered and where its time went. On
// a wide stage a try's time sits beside it, under it on a narrow one.
export function RouteLog({ route: r }: { route: TraceRoute }) {
  return (
    // keyed by the request: another one starts its steps at the top
    <ol key={r.id} className="grid max-h-[220px] content-start gap-[5px] overflow-y-auto border-t pt-2.5" aria-label="路由经过">
      {steps(r).map((s, i) => (
        <li
          key={i}
          className={cn(
            "relative grid gap-1.5 pl-5 text-ctl leading-[1.45] text-text-secondary @4xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)] @4xl:gap-x-8",
            s.time && "pb-1",
            s.kind === "why" && "text-foreground",
            s.kind === "note" && "text-muted-foreground",
          )}
        >
          <Mark kind={s.kind} />
          <div className={cn("min-w-0", !s.time && "@4xl:col-span-2")}>
            {s.text}
            {s.said && <div className="mt-0.5 font-mono text-sub text-muted-foreground [overflow-wrap:anywhere] whitespace-pre-wrap select-text">{s.said}</div>}
          </div>
          {s.time && <TimeBar parts={s.time} className="max-w-none" />}
        </li>
      ))}
    </ol>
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
        kind === "note" && "top-[.6em] left-1.5 size-1 border border-muted-foreground bg-transparent",
      )}
    />
  );
}
