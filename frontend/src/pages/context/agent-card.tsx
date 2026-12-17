import type { ReactElement } from "react";
import { Link } from "react-router";
import { ListFilter } from "lucide-react";
import type { CtxAgent } from "@/api/context.api";
import type { Period } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "cn";
import { formatTokens } from "@/utils/format";
import { requestsHref } from "@/utils/links";
import { partColor, partName, parts, pct } from "@/components/prompt";
import { fewest, grade, scoreName, scoreNote, tagOf } from "./parts";

export type Who = { name: string; icon?: string };

// Hint is a reading whose meaning shows on hover
function Hint({ note, children }: { note: string; children: ReactElement }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>{children}</TooltipTrigger>
      <TooltipContent>{note}</TooltipContent>
    </Tooltip>
  );
}

const tone = { ok: "text-success", warn: "text-warning", bad: "text-destructive" } as const;
const stroke = { ok: "stroke-success", warn: "stroke-warning", bad: "stroke-destructive" } as const;
const fill = { ok: "bg-success", warn: "bg-warning", bad: "bg-destructive" } as const;

// Ring is an agent's score of 100 as an arc, its number inside; with too
// few requests to grade, an empty ring and the missing mark
function Ring({ score }: { score: number | null }) {
  const r = 14;
  const c = 2 * Math.PI * r;
  const g = score === null ? null : grade(score);
  return (
    <span className="relative grid size-9 shrink-0 place-items-center">
      <svg viewBox="0 0 36 36" className="absolute inset-0 -rotate-90" aria-hidden>
        <circle cx="18" cy="18" r={r} fill="none" strokeWidth="3.5" className="stroke-foreground/[.08]" />
        {g && score !== null && <circle cx="18" cy="18" r={r} fill="none" strokeWidth="3.5" strokeLinecap="round" className={stroke[g.tone]} strokeDasharray={c} strokeDashoffset={c * (1 - Math.max(0, Math.min(100, score)) / 100)} />}
      </svg>
      <b className={cn("text-xs font-semibold tabular-nums", !g && "text-text-faint")}>{score ?? "—"}</b>
    </span>
  );
}

// ShareBar is what an agent's prompts hold, a part each by its share
export function ShareBar({ shares, className }: { shares: Record<string, number>; className?: string }) {
  return (
    <span className={cn("flex h-2 overflow-hidden rounded-full bg-foreground/[.07]", className)} role="img" aria-label="提示词构成">
      {parts.map((k) => (shares[k] ?? 0) > 0.002 && <i key={k} className={partColor[k]} style={{ flexGrow: shares[k] }} />)}
    </span>
  );
}

// AgentCard is how an agent uses its context windows over the range: its
// score and what makes it, its readings, what its prompts hold, and the
// tags its prompts earn beside the models it used. It is a column of the
// page's grid wide (20rem and up), so its parts sit two or three across.
export function AgentCard({ a, who, period }: { a: CtxAgent; who: Who; period: Period }) {
  const few = a.requests < fewest;
  const g = grade(a.score);
  const sub = [
    ...(a.clients?.length ? [a.clients.slice(0, 3).join("、") + (a.clients.length > 3 ? ` +${a.clients.length - 3}` : "")] : []),
    `${a.requests} 个请求`,
    `${a.sessions} 个会话`,
  ].join(" · ");
  const facts: [string, string, string][] = [
    ["典型提示词", formatTokens(a.median), "请求提示词的中位数"],
    ["最大", formatTokens(a.p90), "90% 的请求提示词不超过这个大小"],
    ["起步", formatTokens(a.baseline), "系统提示词、工具和记忆：每个请求在对话之前就带着的内容"],
    ["每次增长", a.growth ? `+${formatTokens(a.growth)}` : "—", "请求提示词比上一个多出的量（中位数）"],
    ["缓存命中", a.scores.some((s) => s.key === "cache") && a.cache ? pct(a.cache) : "—", "它的提示词中服务商从缓存读取的比例"],
    ["窗口大小", a.window ? formatTokens(a.window) : "—", "它所用模型中最大的上下文窗口"],
  ];
  return (
    <div className="flex min-w-0 flex-col gap-3 rounded-card border bg-card p-3">
      <div className="flex items-center gap-2.5">
        <ProviderIcon name={who.icon ?? "generic"} className="size-[18px] shrink-0" />
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 items-baseline gap-2">
            <span className="truncate text-sm font-semibold">{who.name}</span>
            {few ? (
              <span className="shrink-0 text-2xs text-text-faint" title={`请求不到 ${fewest} 个，分数还说明不了什么`}>样本不足</span>
            ) : (
              <span className={cn("shrink-0 text-2xs font-medium", tone[g.tone])}>{g.word}</span>
            )}
          </div>
          <div className="truncate text-2xs text-muted-foreground" title={a.clients?.length ? `请求的 User-Agent 只写了 HTTP 库或 SDK、没有写是哪个 agent：${a.clients.join("、")}` : undefined}>{sub}</div>
        </div>
        <Tooltip>
          <TooltipTrigger asChild>
            <Button variant="ghost" size="icon-sm" asChild>
              <Link to={requestsHref({ period, agent: a.agent })} aria-label={`查看 ${who.name} 的请求`}><ListFilter /></Link>
            </Button>
          </TooltipTrigger>
          <TooltipContent>查看它的请求</TooltipContent>
        </Tooltip>
        <Ring score={few ? null : a.score} />
      </div>

      <div className="grid grid-cols-2 gap-x-4 gap-y-2">
        {a.scores.map((s) => {
          const r = s.most ? s.points / s.most : 0;
          const t = r >= 0.8 ? "ok" : r >= 0.5 ? "warn" : "bad";
          return (
            <Hint key={s.key} note={scoreNote[s.key] ?? s.key}>
              <div className="flex min-w-0 cursor-default flex-col gap-1 text-xs">
                <span className="flex items-baseline justify-between gap-2">
                  <span className="truncate text-text-secondary">{scoreName[s.key] ?? s.key}</span>
                  <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">{Math.round(s.points)}/{s.most}</span>
                </span>
                <span className="h-1 overflow-hidden rounded-full bg-foreground/[.07]">
                  <i className={cn("block h-full rounded-full", fill[t])} style={{ width: `${(r * 100).toFixed(1)}%` }} />
                </span>
              </div>
            </Hint>
          );
        })}
      </div>

      <div className="grid grid-cols-3 gap-x-3 gap-y-2 border-t border-hairline pt-2.5">
        {facts.map(([label, value, note]) => (
          <Hint key={label} note={note}>
            <div className="flex min-w-0 cursor-default flex-col">
              <span className="truncate text-2xs text-muted-foreground">{label}</span>
              <b className="truncate text-sm font-semibold tabular-nums">{value}</b>
            </div>
          </Hint>
        ))}
      </div>

      <div className="flex flex-col gap-1.5">
        <div className="flex items-center gap-2">
          <span className="shrink-0 text-2xs text-muted-foreground">提示词构成</span>
          <ShareBar shares={a.shares} className="h-1.5 flex-1" />
        </div>
        <div className="flex flex-wrap gap-x-3 gap-y-1">
          {parts.map((k) =>
            (a.shares[k] ?? 0) >= 0.01 ? (
              <span key={k} className="flex items-center gap-1.5 text-2xs text-text-secondary">
                <i className={cn("size-1.5 rounded-full", partColor[k])} aria-hidden />
                {partName[k]} <span className="text-muted-foreground tabular-nums">{pct(a.shares[k])}</span>
              </span>
            ) : null,
          )}
        </div>
      </div>

      {(a.tags.length > 0 || a.models.length > 0) && (
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          {a.tags.map((t) => {
            const { name, note } = tagOf(t);
            return (
              <Hint key={t.key} note={note}>
                <span className="inline-flex h-5 cursor-default items-center gap-1.5 rounded-full px-2 text-2xs text-text-secondary ring-1 ring-border ring-inset">
                  <i className={cn("size-1.5 rounded-full", t.tone === "good" ? "bg-success" : t.tone === "warn" ? "bg-warning" : "bg-text-faint")} aria-hidden />
                  {name}
                </span>
              </Hint>
            );
          })}
          {a.models.map((m) => (
            <code key={m} className="max-w-full truncate rounded-xs bg-surface-2 px-1.5 py-px font-mono text-2xs text-text-secondary" title={m}>{m.split("/").pop()}</code>
          ))}
        </div>
      )}
    </div>
  );
}
