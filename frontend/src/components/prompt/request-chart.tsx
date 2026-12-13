import { useState, type KeyboardEvent } from "react";
import { useNavigate } from "react-router";
import type { CtxPoint } from "@/api/context.api";
import { cn } from "cn";
import { formatTokens } from "@/utils/format";
import { routeHref } from "@/utils/links";
import { pct } from "./prompt-parts";

const at = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });

// RequestChart is a session's requests, oldest first, a bar each by its
// prompt's size against the window, the part read from the cache in full
// colour: the request under the pointer, or the current one (else
// the latest), is read out above it, and a bar opens its request on the Routing page. One Tab stop: the
// arrow keys move along it and Enter opens.
export function RequestChart({ points, window, current }: { points: CtxPoint[]; window: number; current?: number }) {
  const navigate = useNavigate();
  const [hover, setHover] = useState<number | null>(null);
  const last = points.length - 1;
  const shown = points.findIndex((x) => x.id === current);
  const i = hover ?? (shown >= 0 ? shown : last);
  const p = points[i];
  const peak = Math.max(1, ...points.map((x) => x.tokens));
  const top = window && peak > window * 0.6 ? Math.max(window, peak) : peak * 1.1;
  const open = (n: number) => points[n] && navigate(routeHref(points[n].id, points[n].time));
  const key = (e: KeyboardEvent) => {
    const move: Record<string, number> = { ArrowLeft: i - 1, ArrowRight: i + 1, Home: 0, End: last };
    if (e.key in move) {
      e.preventDefault();
      setHover(Math.max(0, Math.min(last, move[e.key])));
    } else if (e.key === "Enter") {
      e.preventDefault();
      open(i);
    }
  };
  if (!p) return null;
  const cached = p.cache_unknown ? null : (p.cache ?? 0) / Math.max(1, p.tokens);
  return (
    <div className="@container flex flex-col gap-1.5">
      <div className="flex h-4 items-center gap-2 text-2xs tabular-nums">
        <span className="shrink-0 whitespace-nowrap text-muted-foreground">第 {i + 1} / {points.length} 个请求</span>
        <span className="truncate text-text-secondary">
          {at.format(new Date(p.time))} · {formatTokens(p.tokens)}{window ? ` / ${formatTokens(window)}` : ""} token{cached !== null ? ` · 缓存读取 ${pct(cached)}` : ""}
        </span>
        <span className="flex-1" />
        <span className="shrink-0 text-text-faint @max-md:hidden">点柱子查看它的路由</span>
      </div>
      <div
        tabIndex={0}
        role="group"
        aria-label={`每个请求的提示词，共 ${points.length} 个；左右键移动，回车查看路由`}
        onKeyDown={key}
        onMouseLeave={() => setHover(null)}
        onBlur={() => setHover(null)}
        className="relative flex h-20 items-end rounded-sm outline-none focus-visible:ring-1 focus-visible:ring-primary focus-visible:ring-inset"
      >
        {window > 0 && window <= top && (
          <span className="pointer-events-none absolute inset-x-0 border-t border-dashed border-destructive/50" style={{ bottom: `${(window / top) * 100}%` }} aria-hidden />
        )}
        {points.map((x, n) => {
          const h = (x.tokens / top) * 100;
          const c = x.cache_unknown ? 0 : Math.min(1, (x.cache ?? 0) / Math.max(1, x.tokens));
          return (
            <span key={x.id} className="flex h-full min-w-0 flex-1 cursor-pointer items-end justify-center px-px" onMouseEnter={() => setHover(n)} onClick={() => open(n)}>
              <span className={cn("flex w-full max-w-6 flex-col justify-end overflow-hidden rounded-t-[2px]", n === i ? "opacity-100" : "opacity-70")} style={{ height: `${Math.max(h, 1)}%` }}>
                <i className="block w-full flex-1 bg-chart-1/45" />
                <i className="block w-full bg-chart-1" style={{ height: `${c * 100}%` }} />
              </span>
            </span>
          );
        })}
      </div>
    </div>
  );
}
