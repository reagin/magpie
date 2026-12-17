import { useState } from "react";
import { Link } from "react-router";
import { ChevronRight, FileSearch, ListFilter } from "lucide-react";
import type { CtxSession } from "@/api/context.api";
import { ProviderIcon } from "@/components/provider-icon";
import { Button } from "@/components/ui/button";
import { cn } from "cn";
import { formatAgo, formatDateTime, formatSessionId, formatTokens } from "@/utils/format";
import { requestHref, requestsHref } from "@/utils/links";
import type { Period } from "@/api/usage.api";
import type { Who } from "./agent-card";
import { health, parts, pct, RequestChart, Spark, toneText, WindowCard } from "@/components/prompt";
import { RequestTextDialog, type TextOpen } from "@/components/request-text";

// SessionRow is a session: its agent, title or the head of its id and
// model, its prompts' line against the window, how full it got, its
// requests and compactions, and when it was last used; open, its latest
// request's context window, whose parts open their text, beside the
// session's requests as rows of bars that open their details, with the
// way to its latest request's details and to all of its requests.
function SessionRow({ s, who, period, open, onToggle, onPrompt }: { s: CtxSession; who: Who; period: Period; open: boolean; onToggle: () => void; onPrompt: (o: TextOpen) => void }) {
  const fill = s.window ? s.peak / s.window : 0;
  const h = health(fill);
  const last = s.points[s.points.length - 1];
  const cache = last && s.latest?.counted && last.tokens && !last.cache_unknown ? { read: last.cache ?? 0, total: last.tokens } : null;
  // the latest request's parts that can be read, in the card's order
  const tokensOf = (k: string) => s.latest?.parts.find((x) => x.kind === k)?.tokens ?? 0;
  const read = parts.filter((k) => k !== "upstream" && tokensOf(k) > 0).map((kind) => ({ kind, tokens: tokensOf(kind) }));
  const prompt = (at: string) => onPrompt({ id: s.latestId, time: s.last, parts: read, turns: s.latest?.turns, at, title: [`${formatDateTime(s.last)} 的最新请求`, s.model].filter(Boolean).join(" · ") });
  return (
    <div>
      <button
        type="button"
        aria-expanded={open}
        onClick={onToggle}
        className={cn("grid w-full cursor-pointer grid-cols-[18px_minmax(0,1fr)_3.5rem_11px] items-center gap-3 py-2 pr-3 pl-3.5 text-left outline-none hover:bg-surface-2 focus-visible:bg-surface-2 @xl:grid-cols-[18px_minmax(0,1fr)_7.5rem_3.5rem_8.5rem_5rem_11px]", open && "bg-surface-2")}
      >
        <ProviderIcon name={who.icon ?? "generic"} className="size-[18px]" />
        <span className="flex min-w-0 flex-col">
          <span className="truncate text-sm font-medium" title={s.title || s.key}>{s.title || <span className="font-mono text-xs">{formatSessionId(s.key)}</span>}</span>
          <span className="truncate font-mono text-2xs text-muted-foreground" title={s.model}>{s.model.split("/").pop()}</span>
        </span>
        <Spark points={s.points} window={s.window} className="hidden w-full @xl:block" />
        <span className={cn("text-right text-sm font-semibold tabular-nums", toneText[h.tone])} title={`最大的提示词：${formatTokens(s.peak)} / ${formatTokens(s.window)}`}>{s.window ? pct(fill) : formatTokens(s.peak)}</span>
        <span className="hidden truncate text-right text-2xs text-muted-foreground @xl:block">{s.requests} 个请求{s.compacts ? ` · 压缩 ${s.compacts} 次` : ""}</span>
        <span className="hidden truncate text-right text-2xs text-muted-foreground @xl:block">{formatAgo(s.last)}</span>
        <ChevronRight className={cn("size-[11px] text-text-faint transition-transform duration-200", open && "rotate-90")} strokeWidth={2.4} aria-hidden />
      </button>
      {open && s.latest && (
        <div className="flex flex-col gap-3 bg-surface-2 px-3.5 py-3">
          <div className="flex min-h-7 items-center gap-1">
            <span className="mr-auto truncate text-2xs text-muted-foreground">最新请求 · {formatAgo(s.last)}</span>
            <Button variant="ghost" size="sm" asChild>
              <Link to={requestHref(s.latestId, s.last)} aria-label="最新请求的详情"><FileSearch /><span className="max-sm:hidden">请求详情</span></Link>
            </Button>
            <Button variant="ghost" size="sm" asChild>
              <Link to={requestsHref({ period, session: s.key })} aria-label="这个会话的请求"><ListFilter /><span className="max-sm:hidden">这个会话的请求</span></Link>
            </Button>
          </div>
          <WindowCard p={s.latest} window={s.window} cache={cache} onPart={prompt}>
            {s.points.length > 1 && <RequestChart points={s.points} window={s.window} current={s.latestId} />}
          </WindowCard>
        </div>
      )}
    </div>
  );
}

// SessionList is the range's sessions, the latest first, one open at a
// time; a request's text opens over them.
export function SessionList({ sessions, whoOf, period }: { sessions: CtxSession[]; whoOf: (agent: string) => Who; period: Period }) {
  const [open, setOpen] = useState("");
  const [prompt, setPrompt] = useState<TextOpen | null>(null);
  return (
    <div className="@container divide-y divide-hairline overflow-hidden rounded-card border bg-card">
      {sessions.map((s) => {
        const key = `${s.agent}\u0000${s.key}`;
        return <SessionRow key={key} s={s} who={whoOf(s.agent)} period={period} open={open === key} onToggle={() => setOpen(open === key ? "" : key)} onPrompt={setPrompt} />;
      })}
      <RequestTextDialog open={prompt} onOpenChange={(o) => !o && setPrompt(null)} />
    </div>
  );
}
