import { useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import { useNavigate } from "react-router";
import type { CtxPoint } from "@/api/context.api";
import { ScrollArea } from "@/components/ui/scroll-area";
import { cn } from "cn";
import { formatTokens } from "@/utils/format";
import { requestHref } from "@/utils/links";
import { pct } from "./prompt-parts";

const at = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });

// keep scrolls a box so the nth of its rows shows, without moving the
// page
function keep(box: HTMLElement | null, rows: HTMLElement | null, n: number) {
  const row = rows?.children[n] as HTMLElement | undefined;
  if (!box || !row) return;
  if (row.offsetTop < box.scrollTop) box.scrollTop = row.offsetTop;
  else if (row.offsetTop + row.offsetHeight > box.scrollTop + box.clientHeight) box.scrollTop = row.offsetTop + row.offsetHeight - box.clientHeight;
}

// RequestChart is a session's requests, oldest first, a row each in a
// framed box the height it is given: its number, a bar of its prompt's
// size against the window with the part read from the cache in full
// colour, and the size. The request under the pointer, or the current one
// (else the latest), is read out in the box's head; the current one is
// marked and kept in view, the rows scroll under an overlay scrollbar,
// and a row opens its request: onOpen where the page shows it itself (the
// Routing page's stage), else its details on the Requests page. One Tab
// stop: the arrow keys move along it and Enter opens.
export function RequestChart({ points, window, current, onOpen }: { points: CtxPoint[]; window: number; current?: number; onOpen?: (id: number) => void }) {
  const navigate = useNavigate();
  const [hover, setHover] = useState<number | null>(null);
  const box = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const last = points.length - 1;
  const found = points.findIndex((x) => x.id === current);
  const mark = found >= 0 ? found : last;
  const i = hover ?? mark;
  const p = points[i];
  const peak = Math.max(1, ...points.map((x) => x.tokens));
  const top = window && peak > window * 0.6 ? Math.max(window, peak) : peak * 1.1;
  const open = (n: number) => points[n] && (onOpen ? onOpen(points[n].id) : navigate(requestHref(points[n].id, points[n].time)));
  useLayoutEffect(() => keep(box.current, list.current, mark), [mark, points.length]);
  const key = (e: KeyboardEvent) => {
    const move: Record<string, number> = { ArrowUp: i - 1, ArrowDown: i + 1, ArrowLeft: i - 1, ArrowRight: i + 1, Home: 0, End: last };
    if (e.key in move) {
      e.preventDefault();
      const to = Math.max(0, Math.min(last, move[e.key]));
      setHover(to);
      keep(box.current, list.current, to);
    } else if (e.key === "Enter") {
      e.preventDefault();
      open(i);
    }
  };
  if (!p) return null;
  const cached = p.cache_unknown ? null : (p.cache ?? 0) / Math.max(1, p.tokens);
  // the head's reading; where the box is narrow it ends early and the
  // pointer reads it whole
  const line = `${at.format(new Date(p.time))} · ${formatTokens(p.tokens)}${window ? ` / ${formatTokens(window)}` : ""} token${cached !== null ? ` · 缓存读取 ${pct(cached)}` : ""}`;
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border">
      <div className="flex h-8 shrink-0 items-center gap-2 border-b border-hairline px-2.5 text-2xs tabular-nums">
        <span className="shrink-0 whitespace-nowrap text-muted-foreground">第 {i + 1} / {points.length} 个请求</span>
        <span className="truncate text-text-secondary" title={line}>{line}</span>
      </div>
      <ScrollArea viewportRef={box} className="flex min-h-0 flex-1 flex-col" viewportClassName="h-auto min-h-0 flex-1">
        <div
          ref={list}
          tabIndex={0}
          role="group"
          aria-label={`每个请求的提示词，共 ${points.length} 个；上下键移动，回车查看路由`}
          onKeyDown={key}
          onMouseLeave={() => setHover(null)}
          onBlur={() => setHover(null)}
          className="relative flex flex-col gap-px p-1 outline-none focus-visible:bg-foreground/[.03]"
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
      </ScrollArea>
    </div>
  );
}
