import { useState, type ReactNode } from "react";
import type { CtxPoint, Prompt, PromptItem } from "@/api/context.api";
import { cn } from "cn";
import { formatTokens } from "@/utils/format";
import { freeColor, health, itemName, partColor, partName, partNote, parts, pct, toneText } from "./prompt-parts";

// the cells of the window: each a 1/400 of it, coloured by the part that
// fills it; a window smaller than the prompt (overrun) is the prompt
const cellCount = 400;

type Cell = { kind: string; item?: PromptItem } | null;

function cellsOf(p: Prompt, window: number): Cell[] {
  const scale = Math.max(window, p.tokens, 1);
  const used = Math.min(cellCount, Math.round((p.tokens / scale) * cellCount));
  const shown = parts.map((k) => p.parts.find((x) => x.kind === k)).filter((x): x is NonNullable<typeof x> => !!x && x.tokens > 0);
  const sum = shown.reduce((s, x) => s + x.tokens, 0) || 1;
  // largest remainder, so the cells add up to used and a part of any
  // size has at least one
  const want = shown.map((x) => (x.tokens / sum) * used);
  const got = want.map((w) => Math.max(1, Math.floor(w)));
  let left = used - got.reduce((s, n) => s + n, 0);
  const order = want.map((w, i) => [w - Math.floor(w), i]).sort((a, b) => b[0] - a[0]);
  for (let j = 0; left > 0 && order.length; j = (j + 1) % order.length, left--) got[order[j][1]]++;
  for (let j = got.length - 1; left < 0 && j >= 0; j--) while (left < 0 && got[j] > 1) { got[j]--; left++; }
  const cells: Cell[] = [];
  shown.forEach((x, pi) => {
    const items = [...(x.items ?? [])].sort((a, b) => b.tokens - a.tokens);
    const isum = items.reduce((s, it) => s + it.tokens, 0) || 1;
    let at = 0;
    let acc = 0;
    for (let c = 0; c < got[pi]; c++) {
      // the item whose share the cell's middle falls in
      const mid = ((c + 0.5) / got[pi]) * isum;
      while (at < items.length - 1 && acc + items[at].tokens < mid) acc += items[at++].tokens;
      cells.push({ kind: x.kind, item: items[at] });
    }
  });
  while (cells.length < cellCount) cells.push(null);
  return cells.slice(0, cellCount);
}

// Spark is a session's prompts, request by request, against its window:
// the window's line shows once the prompts come near it
export function Spark({ points, window, className }: { points: CtxPoint[]; window: number; className?: string }) {
  const W = 120;
  const H = 28;
  const pad = 2;
  const peak = Math.max(...points.map((p) => p.tokens), 1);
  const top = window && peak > window * 0.6 ? Math.max(window, peak) : peak * 1.2;
  const x = (i: number) => (points.length < 2 ? W / 2 : pad + (i / (points.length - 1)) * (W - pad * 2));
  const y = (n: number) => H - pad - (n / top) * (H - pad * 2);
  const pts = points.map((p, i) => `${x(i).toFixed(1)},${y(p.tokens).toFixed(1)}`);
  return (
    <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" className={cn("h-7", className)} role="img" aria-label="每个请求的提示词大小">
      {window > 0 && window <= top && <line x1={0} x2={W} y1={y(window)} y2={y(window)} className="stroke-destructive/50" strokeDasharray="2 2" vectorEffect="non-scaling-stroke" />}
      {points.length > 1 ? (
        <>
          <path d={`M${pts[0]} L${pts.slice(1).join(" L")} L${x(points.length - 1).toFixed(1)},${H} L${x(0).toFixed(1)},${H} Z`} className="fill-chart-1/10" />
          <polyline points={pts.join(" ")} fill="none" className="stroke-chart-1" strokeWidth={1.5} vectorEffect="non-scaling-stroke" strokeLinejoin="round" />
        </>
      ) : (
        <circle cx={x(0)} cy={y(points[0]?.tokens ?? 0)} r={2} className="fill-chart-1" />
      )}
    </svg>
  );
}

// a part's line: a button opening its text where it can be read
function PartHead({ onOpen, name, children }: { onOpen?: () => void; name: string; children: ReactNode }) {
  const grid = "grid grid-cols-[minmax(0,1fr)_auto_2.5rem] items-center gap-2 text-xs";
  if (!onOpen) return <div className={grid}>{children}</div>;
  return (
    <button type="button" onClick={onOpen} aria-label={`查看${name}的内容`} className={cn(grid, "-mx-1.5 cursor-pointer rounded-sm px-1.5 py-0.5 text-left outline-none hover:bg-foreground/[.06] focus-visible:bg-foreground/[.06]")}>
      {children}
    </button>
  );
}

// what the pointer is on: a part, and in the grid the item of its cell
type On = { kind: string; item?: PromptItem } | null;

// WindowCard is a request's context window: how full it is and how much
// the vendor read from its cache, the window as a grid of 400 cells by
// what fills them, and under it each part in its own framed area with its
// largest items. The grid and the areas point at each other: on a part's
// cells or its area, the rest of the grid and the other areas dim, and
// the item under the pointer stands out in its area. What the card is
// given, its session's requests, takes the left third of a wide card at
// the rest's height, and comes first on a narrow one; without it the
// parts take the right half.
export function WindowCard({ p, window, cache, onPart, children }: { p: Prompt; window: number; cache: { read: number; total: number } | null; onPart?: (kind: string) => void; children?: ReactNode }) {
  const [on, setOn] = useState<On>(null);
  const w = Math.max(window || p.window || 0, 0);
  const fill = w ? p.tokens / w : 0;
  const h = health(fill);
  const cells = w ? cellsOf(p, w) : [];
  const shown = parts.map((k) => p.parts.find((x) => x.kind === k)).filter((x): x is NonNullable<typeof x> => !!x && x.tokens > 0);
  const dim = "transition-opacity duration-150 ease-out";
  const groups = (
    <div className="grid grid-cols-[repeat(auto-fill,minmax(11rem,1fr))] gap-2" onMouseLeave={() => setOn(null)}>
      {shown.map((x) => {
        const items = [...(x.items ?? [])].sort((a, b) => b.tokens - a.tokens);
        const lit = on?.kind === x.kind;
        const pointed = lit && on.item ? items.indexOf(on.item) : -1;
        return (
          <div
            key={x.kind}
            onMouseEnter={() => setOn({ kind: x.kind })}
            onFocus={() => setOn({ kind: x.kind })}
            onBlur={() => setOn(null)}
            className={cn("flex min-w-0 flex-col gap-0.5 rounded-lg border p-2.5", dim, on && !lit && "opacity-45")}
          >
            <PartHead onOpen={onPart && x.kind !== "upstream" ? () => onPart(x.kind) : undefined} name={partName[x.kind] ?? x.kind}>
              <span className="flex min-w-0 items-center gap-2" title={partNote[x.kind]}>
                <i className={cn("size-2 shrink-0 rounded-full", partColor[x.kind])} aria-hidden />
                <span className="truncate font-medium">{partName[x.kind] ?? x.kind}</span>
              </span>
              <span className="text-right tabular-nums">{formatTokens(x.tokens)}</span>
              <span className="text-right text-muted-foreground tabular-nums">{pct(x.tokens / Math.max(1, p.tokens))}</span>
            </PartHead>
            {items.slice(0, 4).map((it, i) => (
              <div key={i} className={cn("grid grid-cols-[minmax(0,1fr)_auto_2.5rem] items-center gap-2 pl-4 text-2xs text-muted-foreground", i === pointed && "text-foreground")}>
                <span className="truncate" title={itemName(it)}>{itemName(it)}{it.n && it.tag !== "turns" && it.tag !== "more" ? ` ×${it.n}` : ""}</span>
                <span className="text-right tabular-nums">{formatTokens(it.tokens)}</span>
                <span />
              </div>
            ))}
            {items.length > 4 && <div className={cn("pl-4 text-2xs text-text-faint", pointed >= 4 && "text-foreground")}>另外 {items.length - 4} 项</div>}
          </div>
        );
      })}
    </div>
  );
  return (
    <div className="@container">
      <div className={cn("flex flex-col gap-4 @2xl:grid @2xl:gap-x-8", children ? "@2xl:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]" : "@2xl:grid-cols-2")}>
        {children && <div className="flex max-h-[260px] min-h-0 flex-col @2xl:h-0 @2xl:max-h-none @2xl:min-h-full">{children}</div>}
        <div className="flex min-w-0 flex-col gap-3">
          <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1">
            <span className="flex items-baseline gap-1.5">
              <b className="text-xl font-semibold tabular-nums">{w ? pct(fill) : formatTokens(p.tokens)}</b>
              {w > 0 ? <span className={cn("text-xs font-medium", toneText[h.tone])}>{h.word}</span> : <span className="text-xs text-muted-foreground">token</span>}
            </span>
            {w > 0 ? (
              <span className="text-xs text-muted-foreground tabular-nums">{formatTokens(p.tokens)} / {formatTokens(w)} token</span>
            ) : (
              <span className="text-xs text-text-faint" title="模型没有给出上下文窗口的大小，下面按提示词本身的构成画出">窗口大小未知</span>
            )}
            {cache && <span className="text-xs text-muted-foreground tabular-nums">缓存读取 {pct(cache.read / Math.max(1, cache.total))}</span>}
            {!p.counted && <span className="text-2xs text-text-faint" title="服务商没有给出这个请求的 token 数，这里是 magpie 的估算">估算</span>}
          </div>
          {/* with no window known the cells would read as a full one, so
              the prompt is drawn as what it is made of instead */}
          {!w ? (
            <div className="flex h-2 w-full gap-[2px] overflow-hidden rounded-full" role="img" aria-label={`提示词 ${formatTokens(p.tokens)} token 的构成`} onMouseLeave={() => setOn(null)}>
              {shown.map((x) => (
                <i key={x.kind} className={cn("h-full min-w-[2px]", dim, partColor[x.kind], on && on.kind !== x.kind && "opacity-25")} style={{ flexGrow: x.tokens }} title={`${partName[x.kind] ?? x.kind} · ${formatTokens(x.tokens)} token`} onMouseEnter={() => setOn({ kind: x.kind })} />
              ))}
            </div>
          ) : (
          <div
            className="grid grid-cols-[repeat(40,minmax(0,1fr))] gap-[2px]"
            role="img"
            aria-label={`已用 ${formatTokens(p.tokens)}${w ? ` / ${formatTokens(w)}` : ""} token`}
            // a cell names its part; the gaps between cells keep the last
            onMouseOver={(e) => {
              const i = (e.target as HTMLElement).dataset.i;
              if (i === undefined) return;
              const c = cells[Number(i)];
              setOn(c ? { kind: c.kind, item: c.item } : null);
            }}
            onMouseLeave={() => setOn(null)}
          >
            {cells.map((c, i) => (
              <i key={i} data-i={i} className={cn("aspect-square rounded-[1.5px]", dim, c ? partColor[c.kind] : freeColor, on && c?.kind !== on.kind && "opacity-25")} title={c ? `${partName[c.kind]}${c.item ? ` · ${itemName(c.item)}` : ""}` : "空余"} />
            ))}
          </div>
          )}
          {children && groups}
        </div>
        {!children && groups}
      </div>
    </div>
  );
}
