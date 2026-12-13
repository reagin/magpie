import { useState } from "react";
import { ChevronRight } from "lucide-react";
import type { CtxSession } from "@/api/context.api";
import { ProviderIcon } from "@/components/provider-icon";
import { cn } from "cn";
import { formatAgo, formatTokens } from "@/utils/format";
import type { Who } from "./agent-card";
import { health, pct, toneText } from "./parts";
import { Spark, WindowCard } from "./window-card";

// SessionRow is a session: its agent, title or the head of its id and
// model, its prompts' line against the window, how full it got, its
// requests and compactions, and when it was last used; open, its latest
// request's context window under it.
function SessionRow({ s, who, open, onToggle }: { s: CtxSession; who: Who; open: boolean; onToggle: () => void }) {
  const fill = s.window ? s.peak / s.window : 0;
  const h = health(fill);
  const last = s.points[s.points.length - 1];
  const cache = last && s.latest?.counted && last.tokens && !last.cache_unknown ? { read: last.cache ?? 0, total: last.tokens } : null;
  return (
    <div>
      <button
        type="button"
        aria-expanded={open}
        onClick={onToggle}
        className="grid w-full cursor-pointer grid-cols-[18px_minmax(0,1fr)_3.5rem_11px] items-center gap-3 py-2 pr-3 pl-3.5 text-left outline-none hover:bg-surface-2 focus-visible:bg-surface-2 @xl:grid-cols-[18px_minmax(0,1fr)_7.5rem_3.5rem_8.5rem_5rem_11px]"
      >
        <ProviderIcon name={who.icon ?? "generic"} className="size-[18px]" />
        <span className="flex min-w-0 flex-col">
          <span className="truncate text-sm font-medium" title={s.title || s.key}>{s.title || <span className="font-mono text-xs">{s.key.slice(0, 8)}</span>}</span>
          <span className="truncate font-mono text-2xs text-muted-foreground" title={s.model}>{s.model.split("/").pop()}</span>
        </span>
        <Spark points={s.points} window={s.window} className="hidden w-full @xl:block" />
        <span className={cn("text-right text-sm font-semibold tabular-nums", toneText[h.tone])} title={`最大的提示词：${formatTokens(s.peak)} / ${formatTokens(s.window)}`}>{s.window ? pct(fill) : formatTokens(s.peak)}</span>
        <span className="hidden truncate text-right text-2xs text-muted-foreground @xl:block">{s.requests} 个请求{s.compacts ? ` · 压缩 ${s.compacts} 次` : ""}</span>
        <span className="hidden truncate text-right text-2xs text-muted-foreground @xl:block">{formatAgo(s.last)}</span>
        <ChevronRight className={cn("size-[11px] text-text-faint transition-transform duration-200", open && "rotate-90")} strokeWidth={2.4} aria-hidden />
      </button>
      {open && s.latest && (
        <div className="border-t border-hairline bg-surface-2/60 px-3.5 py-3">
          <div className="mb-2.5 text-2xs text-muted-foreground">最新请求 · {formatAgo(s.last)}</div>
          <WindowCard p={s.latest} window={s.window} cache={cache} />
        </div>
      )}
    </div>
  );
}

// SessionList is the range's sessions, the latest first, one open at a
// time.
export function SessionList({ sessions, whoOf }: { sessions: CtxSession[]; whoOf: (agent: string) => Who }) {
  const [open, setOpen] = useState("");
  return (
    <div className="@container divide-y divide-hairline overflow-hidden rounded-card border bg-card">
      {sessions.map((s) => {
        const key = `${s.agent}\u0000${s.key}`;
        return <SessionRow key={key} s={s} who={whoOf(s.agent)} open={open === key} onToggle={() => setOpen(open === key ? "" : key)} />;
      })}
    </div>
  );
}
