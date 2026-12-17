import { useState } from "react";
import { ArrowDown, ArrowUp } from "lucide-react";
import type { QuotaWindow } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { cn } from "cn";
import { formatPct } from "@/utils/format";
import { windowName } from "@/utils/quota";
import { whoOf } from "./account-parts";
import { fillOf, fullTime, planText, resetClock, saidOf, untilText, type CardGroup } from "./allowances.utils";

// at most this many windows' columns; an account's other windows go in
// the last column
const COLUMNS = 4;

// spanOf is how long a window runs in hours by its name: 5 hours, Weekly,
// Month; Infinity when its name says none
function spanOf(name: string): number {
  const n = name.trim().toLowerCase();
  const word: Record<string, number> = { daily: 24, day: 24, weekly: 168, week: 168, monthly: 720, month: 720 };
  if (word[n]) return word[n];
  const m = /^(\d+)\s*(h|hours?|d|days?|w|weeks?)$/.exec(n);
  return m ? Number(m[1]) * ({ h: 1, d: 24, w: 168 } as Record<string, number>)[m[2][0]] : Infinity;
}

// hoursOf is how long a window runs, by the period magpie sends, else by
// its name or a part of it ("MCP · Month"); a month of any length is one
function hoursOf(w: QuotaWindow): number {
  const h = w.period && w.period > 0 ? Math.round(w.period / 3600) : Math.min(...w.name.split(" · ").map(spanOf));
  return h >= 28 * 24 && h <= 31 * 24 ? 720 : h;
}

const SPAN_HEAD: Record<number, string> = { 5: "5 小时", 24: "1 天", 168: "7 天", 720: "每月" };
const spanHead = (h: number) => SPAN_HEAD[h] ?? (h % 24 ? `${h} 小时` : `${h / 24} 天`);

// a window's column: its length's, else its own name's
function columnOf(w: QuotaWindow): { key: string; head: string; hours: number } {
  const h = hoursOf(w);
  if (h < Infinity) return { key: `s:${h}`, head: spanHead(h), hours: h };
  const name = w.pool || w.name;
  return { key: `n:${name}`, head: windowName(name), hours: Infinity };
}

// a window as the column names it: what of its name isn't its length
function labelOf(w: QuotaWindow, col: string): string {
  if (w.pool) return w.pool;
  const rest = w.name.split(" · ").filter((p) => spanOf(p) === Infinity).join(" · ");
  return rest && windowName(rest) !== col ? windowName(rest) : "";
}

// share is a window's figure as the page reads it, -1 with none
const share = (w: QuotaWindow | undefined, left: boolean) => (!w || w.unlimited || w.text || w.notReadSince ? -1 : left ? 100 - w.used : w.used);

// one window in a cell: its share and bar, and when it starts again
function WindowCell({ w, left, label }: { w: QuotaWindow; left: boolean; label: string }) {
  const used = Math.max(0, Math.min(100, w.used));
  const s = share(w, left);
  const name = windowName(w.name);
  return (
    <div className="flex min-w-0 flex-col gap-1" title={[name, w.resetsAt && `重置于 ${fullTime(w.resetsAt)}（${untilText(w.resetsAt)}）`].filter(Boolean).join("\n")}>
      <div className="flex min-w-0 items-baseline gap-1.5 text-xs tabular-nums">
        {label && <span className="min-w-0 truncate text-2xs text-muted-foreground">{label}</span>}
        <span className={cn("shrink-0 font-semibold", s < 0 ? "text-text-secondary" : saidOf(used))}>{w.text ? w.display : w.unlimited ? "不限" : s < 0 ? "—" : formatPct(s / 100)}</span>
      </div>
      {s >= 0 && (
        <span className="relative h-1 rounded-full bg-foreground/[.07]">
          <i className={cn("absolute inset-y-0 left-0 rounded-full", fillOf(used))} style={{ width: `${s}%` }} />
        </span>
      )}
      {w.resetsAt && <span className="truncate text-2xs text-text-faint tabular-nums">{new Date(w.resetsAt).getTime() > Date.now() ? resetClock(w.resetsAt) : "重置时间已过"}</span>}
    </div>
  );
}

type Sort = { key: string; down: boolean } | null;

// QuotaTable is the Overview's allowances as a table, a row an account in
// the cards' order, a provider's accounts together: the provider and
// account, then the share of the windows most accounts have, a column a
// length, the rest and any balance in the last. A click on a head sorts
// by it, again the other way, a third time back to the cards' order.
export function QuotaTable({ groups, left }: { groups: CardGroup[]; left: boolean }) {
  const [sort, setSort] = useState<Sort>(null);
  const rows = groups.flatMap((g) => [...g.subs, ...g.bound.flat()]).map((a, order) => ({ a, order, ws: a.error ? [] : a.windows.filter((w) => !w.aside) }));
  const count = new Map<string, { n: number; head: string; hours: number; at: number }>();
  rows.forEach((r, i) => {
    for (const w of r.ws) {
      const c = columnOf(w);
      const was = count.get(c.key);
      count.set(c.key, { n: (was?.n ?? 0) + 1, head: c.head, hours: c.hours, at: was?.at ?? i });
    }
  });
  const cols = [...count.entries()]
    .sort(([, a], [, b]) => Number(a.hours === Infinity) - Number(b.hours === Infinity) || b.n - a.n || a.at - b.at)
    .slice(0, COLUMNS)
    .sort(([, a], [, b]) => a.hours - b.hours || a.at - b.at)
    .map(([key, c]) => ({ key, head: c.head }));
  const inCol = (r: (typeof rows)[number], k: string) => r.ws.filter((w) => columnOf(w).key === k);
  const rest = (r: (typeof rows)[number]) => r.ws.filter((w) => !cols.some((c) => c.key === columnOf(w).key));
  const more = rows.some((r) => rest(r).length || r.a.balance);
  const value = (r: (typeof rows)[number], key: string): string | number | null =>
    key === "who" ? `${r.a.name} ${whoOf(r.a)}`.toLowerCase() : Math.max(-1, ...inCol(r, key).map((w) => share(w, left)));
  const sorted = sort
    ? [...rows].sort((x, y) => {
        const a = value(x, sort.key);
        const b = value(y, sort.key);
        const none = (v: string | number | null) => v === null || (typeof v === "number" && v < 0);
        if (none(a) !== none(b)) return none(a) ? 1 : -1;
        return ((a! < b! ? -1 : a! > b! ? 1 : 0) * (sort.down ? -1 : 1)) || x.order - y.order;
      })
    : rows;
  const head = (key: string, label: string, className?: string) => {
    const on = sort?.key === key;
    const next = () => setSort(!on ? { key, down: key !== "who" } : sort.down === (key !== "who") ? { key, down: !sort.down } : null);
    const Arrow = sort?.down ? ArrowDown : ArrowUp;
    return (
      <th key={key} className={cn("px-3 py-2 text-left font-medium", className)} aria-sort={on ? (sort.down ? "descending" : "ascending") : "none"}>
        <button type="button" className="flex cursor-pointer items-center gap-1 rounded-sm text-2xs text-muted-foreground hover:text-foreground" onClick={next}>
          {label}
          {on && <Arrow className="size-3" />}
        </button>
      </th>
    );
  };
  return (
    <div className="@container overflow-hidden rounded-card border bg-card">
      <table className="w-full table-fixed border-collapse">
        <thead className="border-b">
          <tr>
            {head("who", "账号", "w-[38%] @2xl:w-[28%]")}
            {cols.map((c, i) => head(c.key, c.head, cn(i >= 2 && "hidden @xl:table-cell")))}
            {more && <th className="hidden px-3 py-2 text-left text-2xs font-medium text-muted-foreground @3xl:table-cell">其他</th>}
          </tr>
        </thead>
        <tbody className="divide-y">
          {sorted.map((r, i) => {
            const first = sort || i === 0 || sorted[i - 1].a.provider !== r.a.provider;
            const plan = planText(r.a);
            return (
              <tr key={`${r.a.provider}|${r.a.user ?? r.a.key ?? r.a.name}`} className="align-top">
                <td className="px-3 py-2">
                  <div className="flex min-w-0 items-center gap-1.5">
                    <ProviderIcon name={r.a.icon} className={cn("size-3.5 shrink-0", !first && "invisible")} />
                    <span className={cn("min-w-0 truncate text-xs font-medium", !first && "sr-only")}>{r.a.name}</span>
                  </div>
                  {(r.a.user || r.a.alias || plan) && (
                    <div className="mt-0.5 truncate pl-5 text-2xs text-muted-foreground" title={[whoOf(r.a), plan].filter(Boolean).join(" · ")}>
                      {r.a.user || r.a.alias ? whoOf(r.a) : plan}
                    </div>
                  )}
                  {r.a.error && <div className="mt-0.5 truncate pl-5 text-2xs text-warning" title={r.a.error}>暂时无法获取额度</div>}
                </td>
                {cols.map((c, j) => (
                  <td key={c.key} className={cn("px-3 py-2", j >= 2 && "hidden @xl:table-cell")}>
                    <div className="flex min-w-0 flex-col gap-2">
                      {inCol(r, c.key).map((w) => (
                        <WindowCell key={w.name} w={w} left={left} label={labelOf(w, c.head)} />
                      ))}
                    </div>
                  </td>
                ))}
                {more && (
                  <td className="hidden px-3 py-2 @3xl:table-cell">
                    <div className="flex min-w-0 flex-col gap-2">
                      {rest(r).map((w) => (
                        <WindowCell key={w.name} w={w} left={left} label={windowName(w.name)} />
                      ))}
                      {r.a.balance && (
                        <span className="truncate text-xs font-semibold tabular-nums" title={`余额 ${r.a.balance}`}>
                          <span className="mr-1.5 text-2xs font-normal text-muted-foreground">余额</span>
                          {r.a.balance}
                        </span>
                      )}
                    </div>
                  </td>
                )}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
