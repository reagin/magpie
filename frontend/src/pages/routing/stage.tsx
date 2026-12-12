import type { Trace, TraceRoute } from "@/api/trace.api";
import { useSettings } from "@/hooks/use-settings";
import { cn } from "cn";
import { formatInt } from "@/utils/format";
import { caption, headOf } from "./explain";
import { RouteLog } from "./route-log";
import { StageDiagram } from "./stage-diagram";

const waiting = "经 magpie 的 Agent 发出请求后，这里实时播放：路由把谁排第一及原因、每次尝试和各自的回应。";

// Stage is the routing of one request, drawn: the newest as it happens,
// or one picked from the list; under it the gateway's counts and how
// that request went, step by step.
export function Stage({ route: r, totals, loading, pinned, onLive, onLastFailed }: {
  route: TraceRoute | null;
  totals: Trace["totals"] | null;
  loading: boolean;
  pinned: boolean;
  onLive: () => void;
  onLastFailed?: () => void;
}) {
  const address = useSettings().data?.gateway.replace(/^https?:\/\//, "") ?? "";
  const head = r ? headOf(r) : null;
  const stats: [string, number, (() => void) | undefined][] = [
    ["请求", totals?.requests ?? 0, undefined],
    ["改道", totals?.rerouted ?? 0, undefined],
    ["Agent 收到的错误", totals?.errors ?? 0, onLastFailed],
  ];
  return (
    <section className="rounded-card border bg-card px-4 pt-3.5 pb-3" aria-label="当前请求的路由">
      <div className="flex flex-col gap-[3px]">
        <p className="min-w-0 truncate text-sm text-muted-foreground">
          {head ? (
            <>
              <b className="font-semibold text-foreground">{head.name}</b>
              {head.tail}
            </>
          ) : (
            <b className="font-semibold text-foreground">{loading ? "正在读取" : "等待请求"}</b>
          )}
        </p>
        <p className="line-clamp-2 min-h-[2lh] text-ctl leading-[1.45] text-text-secondary" title={head?.line ?? waiting}>{head?.line ?? (loading ? "" : waiting)}</p>
      </div>
      <StageDiagram route={r} address={address} mode={head?.mode ?? ""} idle={loading ? "正在读取" : "等待请求"} />
      <div className="flex flex-wrap items-center justify-between gap-x-5 gap-y-2.5 border-t pt-2.5">
        <p className="flex min-h-[3lh] min-w-0 flex-[1_1_20em] items-center text-sm leading-[1.45]" aria-live="polite">
          <span className="line-clamp-3" title={r ? caption(r) : undefined}>{r ? caption(r) : ""}</span>
        </p>
        <div className="flex gap-[18px] text-2xs text-muted-foreground">
          {stats.map(([label, n, onClick]) => {
            const body = (
              <>
                <b className={cn("text-xl font-semibold tracking-[-.02em] text-foreground tabular-nums", onClick && n > 0 && "group-hover:text-destructive")}>{formatInt(n)}</b>
                <span>{label}</span>
              </>
            );
            return onClick && n > 0 ? (
              <button key={label} type="button" className="group flex cursor-pointer flex-col items-start text-left outline-none focus-visible:underline" onClick={onClick} title="查看最近一个失败的请求">
                {body}
              </button>
            ) : (
              <span key={label} className="flex flex-col">{body}</span>
            );
          })}
        </div>
      </div>
      {r && <RouteLog route={r} pinned={pinned} onLive={onLive} />}
    </section>
  );
}
