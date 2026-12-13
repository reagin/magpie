import { useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import { useNavigate } from "react-router";
import type { CtxPoint } from "@/api/context.api";
import { cn } from "cn";
import { formatTokens } from "@/utils/format";
import { routeHref } from "@/utils/links";
import { pct } from "./prompt-parts";

const at = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });

// keep scrolls a box so its nth row shows, without moving the page
function keep(box: HTMLElement | null, n: number) {
  const row = box?.children[n] as HTMLElement | undefined;
  if (!box || !row) return;
  if (row.offsetTop < box.scrollTop) box.scrollTop = row.offsetTop;
  else if (row.offsetTop + row.offsetHeight > box.scrollTop + box.clientHeight) box.scrollTop = row.offsetTop + row.offsetHeight - box.clientHeight;
}

// RequestChart is a session's requests, oldest first, a row each down
// the height it is given: its number, a bar of its prompt's size against
// the window with the part read from the cache in full colour, and the
// size. The request under the pointer, or the current one (else the
// latest), is read out above the rows; the current one is marked and kept
// in view, and a row opens its request on the Routing page. One Tab
// stop: the arrow keys move along it and Enter opens.
export function RequestChart({ points, window, current }: { points: CtxPoint[]; window: number; current?: number }) {
  const navigate = useNavigate();
  const [hover, setHover] = useState<number | null>(null);
  const list = useRef<HTMLDivElement>(null);
  const last = points.length - 1;
  const found = points.findIndex((x) => x.id === current);
  const mark = found >= 0 ? found : last;
  const i = hover ?? mark;
  const p = points[i];
  const peak = Math.max(1, ...points.map((x) => x.tokens));
  const top = window && peak > window * 0.6 ? Math.max(window, peak) : peak * 1.1;
  const open = (n: number) => points[n] && navigate(routeHref(points[n].id, points[n].time));
  useLayoutEffect(() => keep(list.current, mark), [mark, points.length]);
  const key = (e: KeyboardEvent) => {
    const move: Record<string, number> = { ArrowUp: i - 1, ArrowDown: i + 1, ArrowLeft: i - 1, ArrowRight: i + 1, Home: 0, End: last };
    if (e.key in move) {
      e.preventDefault();
      const to = Math.max(0, Math.min(last, move[e.key]));
      setHover(to);
      keep(list.current, to);
    } else if (e.key === "Enter") {
      e.preventDefault();
      open(i);
    }
  };
  if (!p) return null;
  const cached = p.cache_unknown ? null : (p.cache ?? 0) / Math.max(1, p.tokens);
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-1.5">
      <div className="flex h-4 shrink-0 items-center gap-2 text-2xs tabular-nums">
        <span className="shrink-0 whitespace-nowrap text-muted-foreground">第 {i + 1} / {points.length} 个请求</span>
        <span className="truncate text-text-secondary">
          {at.format(new Date(p.time))} · {formatTokens(p.tokens)}{window ? ` / ${formatTokens(window)}` : ""} token{cached !== null ? ` · 缓存读取 ${pct(cached)}` : ""}
        </span>
      </div>
      <div
        ref={list}
        tabIndex={0}
        role="group"
        aria-label={`每个请求的提示词，共 ${points.length} 个；上下键移动，回车查看路由`}
        onKeyDown={key}
        onMouseLeave={() => setHover(null)}
        onBlur={() => setHover(null)}
        className="relative flex min-h-0 flex-1 flex-col gap-px overflow-y-auto rounded-sm outline-none focus-visible:ring-1 focus-visible:ring-primary focus-visible:ring-inset"
      >
        {points.map((x, n) => {
          const w = (x.tokens / top) * 100;
          const c = x.cache_unknown ? 0 : Math.min(1, (x.cache ?? 0) / Math.max(1, x.tokens));
          return (
            <div
              key={x.id}
              onMouseEnter={() => setHover(n)}
              onClick={() => open(n)}
              className={cn(
                "grid h-5 shrink-0 cursor-pointer grid-cols-[1.75rem_minmax(0,1fr)_3.5rem] items-center gap-2 rounded-xs pr-1 text-2xs tabular-nums pointer-coarse:h-9",
                n === mark ? "bg-primary-soft" : n === hover && "bg-foreground/[.06]",
              )}
            >
              <span className="text-right text-text-faint">{n + 1}</span>
              <span className="relative h-2">
                <span className="absolute inset-y-0 left-0 flex overflow-hidden rounded-[2px]" style={{ width: `${Math.max(w, 0.5)}%` }}>
                  <i className="h-full bg-chart-1" style={{ width: `${c * 100}%` }} />
                  <i className="h-full flex-1 bg-chart-1/45" />
                </span>
                {window > 0 && window <= top && (
                  <span className="pointer-events-none absolute -inset-y-1.5 border-l border-dashed border-destructive/50" style={{ left: `${(window / top) * 100}%` }} aria-hidden />
                )}
              </span>
              <span className="text-right text-muted-foreground">{formatTokens(x.tokens)}</span>
            </div>
          );
        })}
      </div>
    </div>
  );
}
