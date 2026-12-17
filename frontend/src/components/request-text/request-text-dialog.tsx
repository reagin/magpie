import { useMemo, useState, type KeyboardEvent } from "react";
import { Link } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { FileSearch, FileX2 } from "lucide-react";
import { getPromptText, getReply, getTurns, goneOf } from "@/api/context.api";
import { getCallText } from "@/api/trace.api";
import { Tinted } from "@/components/code-block";
import { CopyButton } from "@/components/copy-button";
import { itemName, partColor, partName } from "@/components/prompt";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue } from "@/components/ui/select";
import { cn } from "cn";
import { formatBytes, formatTokens } from "@/utils/format";
import { dayOf, requestHref } from "@/utils/links";
import { bodyOf, tintOf } from "./body";
import { Headers } from "./headers";
import { Pieces } from "./pieces";
import { Thread, TurnList, turnsOf, type Reply } from "./talk";
import { gone, headersText, piecesText } from "./request-text.utils";

// TextOpen is a request whose text is opened: its prompt's parts that
// have text, in the prompt's order with their tokens, and its turns; the
// section to open at (a part's kind, the conversation's "chat" or
// "reply", or "raw:headers", "raw:request", "raw:response"; else the
// conversation, or the first there is); the line under the title; the
// archive its raw text is kept in past the gateway's memory; and whether
// it is done, which a reply and the raw text wait on.
export type TextOpen = { id: number; time: string; parts: { kind: string; tokens: number }[]; turns?: number; at?: string; title?: string; archive?: string; done?: boolean };

type Row = { key: string; label: string; dot?: string; value?: string };
type Group = { label: string; rows: Row[] };

// as it went over the wire: where and how it was sent, then what was sent
// and what came back
const raws: Row[] = [
  { key: "raw:headers", label: "请求头" },
  { key: "raw:request", label: "请求体" },
  { key: "raw:response", label: "回复体" },
];

// groupsOf is what a request has to read: first the conversation, turn by
// turn with this request's reply on the last; then the rest of the prompt
// it sent, part by part; then both as they went over the wire with the
// headers
function groupsOf(o: TextOpen): Group[] {
  const done = o.done !== false;
  const chat = o.parts.find((p) => p.kind === "chat");
  const rest = o.parts.filter((p) => p.kind !== "chat");
  const out: Group[] = [];
  if (chat || (done && o.parts.length)) out.push({ label: "", rows: [{ key: "talk", label: "对话", dot: partColor.chat, value: o.turns ? `${o.turns} 轮` : chat ? formatTokens(chat.tokens) : undefined }] });
  if (rest.length) out.push({ label: "提示词", rows: rest.map((p) => ({ key: p.kind, label: partName[p.kind] ?? p.kind, dot: partColor[p.kind], value: formatTokens(p.tokens) })) });
  if (done) out.push({ label: "原文", rows: raws });
  return out;
}

// hasText says a request has anything to open (TextOpen)
export const hasText = (o: TextOpen) => groupsOf(o).length > 0;

// the section an opening starts at: the one asked for (the conversation's
// part or its reply open the conversation), else the conversation, else
// the first there is
function startOf(o: TextOpen): string {
  const keys = groupsOf(o).flatMap((g) => g.rows.map((r) => r.key));
  const at = o.at === "chat" || o.at === "reply" ? "talk" : o.at;
  if (at && keys.includes(at)) return at;
  return keys.includes("talk") ? "talk" : keys[0] ?? "";
}

// arrows moves a list's pick: up and down, Home and End, focus following
function arrows(e: KeyboardEvent<HTMLElement>, keys: string[], at: string, pick: (k: string) => void) {
  const i = keys.indexOf(at);
  const to = e.key === "ArrowDown" ? i + 1 : e.key === "ArrowUp" ? i - 1 : e.key === "Home" ? 0 : e.key === "End" ? keys.length - 1 : null;
  if (to === null) return;
  e.preventDefault();
  const k = keys[Math.max(0, Math.min(keys.length - 1, to))];
  pick(k);
  const list = e.currentTarget;
  requestAnimationFrame(() => list.querySelector<HTMLElement>(`[data-key="${CSS.escape(k)}"]`)?.focus());
}

// a list's row: its dot where it has a colour, its name, and a value at
// its end; the picked one in the accent's soft fill
const rowClass = (on: boolean) =>
  cn("grid w-full cursor-pointer grid-cols-[6px_minmax(0,1fr)_auto] items-center gap-2 rounded-sm px-2 text-left text-xs outline-none hover:bg-pill focus-visible:bg-pill", on && "bg-primary-soft hover:bg-primary-soft focus-visible:bg-primary-soft");

// a failure to read: why, where the server says, else the error
function Failed({ error, what }: { error: unknown; what: string }) {
  const why = goneOf(error);
  return why ? <RegionEmpty icon={FileX2} title={gone[why] ?? "读不到这个请求的内容"} /> : <RegionError title={`读取${what}失败`} error={error} />;
}

// RequestTextDialog is everything of a request there is to read, in one
// window: a list of it by what it is, the conversation turn by turn with
// this request's reply on the last, the rest of the prompt the agent sent
// part by part, and both as they went over the wire with the headers both
// ways; the picked one beside it, the turns beside the picked turn as it
// went, a part's items beside the picked item's text. Its size holds
// whatever is picked. On a phone the list is a select over the text. The gateway keeps the recent
// requests' text in memory and the archive keeps the rest, when it is on;
// it says which it read and when only the start was kept. It leads to the
// request's details unless opened from them (linked false).
export function RequestTextDialog({ open, onOpenChange, linked = true }: { open: TextOpen | null; onOpenChange: (o: boolean) => void; linked?: boolean }) {
  const [at, setAt] = useState("");
  const [item, setItem] = useState(0);
  // the turn picked; null for the last, which this request answers
  const [turn, setTurn] = useState<number | null>(null);
  // the last opened, kept while the window goes so it doesn't empty first
  const [last, setLast] = useState<TextOpen | null>(null);
  if (open && open !== last) {
    setLast(open);
    setAt(startOf(open));
    setItem(0);
    setTurn(null);
  }
  const o = open ?? last;
  const groups = o ? groupsOf(o) : [];
  const keys = groups.flatMap((g) => g.rows.map((r) => r.key));
  const pick = (k: string) => {
    setAt(k);
    setItem(0);
  };
  const group = groups.find((g) => g.rows.some((r) => r.key === at));
  const row = group?.rows.find((r) => r.key === at);

  const id = o?.id ?? 0;
  const day = o ? dayOf(o.time) : "";
  const isPart = !!o?.parts.some((p) => p.kind === at);
  const isTalk = at === "talk";
  const hasChat = !!o?.parts.some((p) => p.kind === "chat");
  const done = o?.done !== false;
  const isRaw = at.startsWith("raw:");
  const list = useQuery({ queryKey: ["context", "text", id, at], queryFn: ({ signal }) => getPromptText(id, at, undefined, day, signal), enabled: !!open && isPart, retry: false, staleTime: Infinity });
  const items = isPart ? list.data?.items ?? [] : [];
  const one = useQuery({ queryKey: ["context", "text", id, at, item], queryFn: ({ signal }) => getPromptText(id, at, item, day, signal), enabled: !!open && isPart && items.length > 0, retry: false, staleTime: Infinity });
  const talkQ = useQuery({ queryKey: ["context", "turns", id], queryFn: ({ signal }) => getTurns(id, day, signal), enabled: !!open && isTalk && hasChat, retry: false, staleTime: Infinity });
  const rep = useQuery({ queryKey: ["context", "reply", id], queryFn: ({ signal }) => getReply(id, day, signal), enabled: !!open && isTalk && done, retry: false, staleTime: Infinity });
  // the reply on the last turn: its pieces, or why there are none
  const reply: Reply | undefined = !done ? undefined : rep.isPending ? { note: "正在读取回复" } : rep.isError ? { note: goneOf(rep.error) ? `读不到回复：${gone[goneOf(rep.error)] ?? "网关已不再保留"}` : "读取回复失败" } : { pieces: rep.data?.pieces ?? [] };
  const turns = isTalk ? turnsOf(talkQ.data?.items ?? [], reply) : [];
  const turnAt = turn ?? turns.length - 1;
  const shownTurn = turns[turnAt];
  const raw = useQuery({ queryKey: ["gateway", "call", id, o?.archive ?? ""], queryFn: ({ signal }) => getCallText(id, o?.archive, signal), enabled: !!open && isRaw, retry: false, staleTime: Infinity });

  const c = raw.data;
  const part = at.slice(4);
  // a body laid out and coloured by what it is: JSON, an event stream, text
  const rawBody = useMemo(() => (!c || c.hidden || (part !== "request" && part !== "response") ? null : bodyOf((part === "request" ? c.requestBody : c.responseBody) ?? "")), [c, part]);
  const tint = useMemo(() => (rawBody ? tintOf(rawBody) : []), [rawBody]);
  const rawText = !c || (c.hidden && part !== "headers") ? "" : part === "headers" ? headersText(c) : rawBody?.text ?? "";
  const rawSize = part === "request" ? c?.requestBody?.length : part === "response" ? c?.responseBody?.length : undefined;
  const rawCut = part === "request" ? c?.requestTruncated : part === "response" ? c?.responseTruncated : false;
  const pieces = isPart ? one.data?.items[item]?.pieces ?? [] : [];
  const text = isRaw ? rawText : isTalk ? piecesText([...(shownTurn?.pieces ?? []), ...(shownTurn?.reply?.pieces ?? [])]) : piecesText(pieces);
  const meta = (isPart
    ? [list.data?.from === "archive" && "来自存档", items.length > 1 && `${items.length} 项`]
    : isTalk
      ? [(talkQ.data?.from ?? rep.data?.from) === "archive" && "来自存档", rep.data?.cut && "回复只保留了开头"]
      : [c?.from === "archive" && "来自存档", rawBody?.kind === "json" && "JSON", rawBody?.kind === "sse" && `事件流 · ${rawBody.text.split(/\n\n+/).length} 个事件`, !!rawSize && formatBytes(rawSize), rawCut && "过长，只保留了开头"]
  ).filter(Boolean).join(" · ");

  const scroll = "flex min-h-0 flex-1 flex-col overflow-y-auto";
  const body = isPart ? (
    list.isPending ? (
      <RegionLoading />
    ) : list.isError ? (
      <Failed error={list.error} what="提示词" />
    ) : !items.length ? (
      <RegionEmpty icon={FileX2} title="这一部分没有内容" />
    ) : (
      <div className="grid min-h-0 flex-1 grid-rows-[minmax(0,9rem)_minmax(0,1fr)] md:grid-cols-[15rem_minmax(0,1fr)] md:grid-rows-1">
        <div
          role="listbox"
          aria-label="条目"
          onKeyDown={(e) => arrows(e, items.map((_, i) => String(i)), String(item), (k) => setItem(Number(k)))}
          className="flex flex-col gap-px overflow-y-auto border-hairline p-1.5 max-md:border-b md:border-r"
        >
          {items.map((it, i) => (
            <button key={i} data-key={String(i)} type="button" role="option" aria-selected={i === item} tabIndex={i === item ? 0 : -1} onClick={() => setItem(i)} className={cn(rowClass(i === item), "min-h-7 shrink-0 py-1")}>
              <i className={cn("size-1.5 rounded-full", partColor[at])} aria-hidden />
              <span className="truncate" title={itemName(it)}>{itemName(it)}{it.n && it.tag !== "turns" && it.tag !== "more" ? ` ×${it.n}` : ""}</span>
              <span className="text-2xs text-muted-foreground tabular-nums">{formatTokens(it.tokens)}</span>
            </button>
          ))}
        </div>
        <div className={scroll}>{one.isPending ? <RegionLoading /> : one.isError ? <Failed error={one.error} what="提示词" /> : <Pieces pieces={pieces} />}</div>
      </div>
    )
  ) : isTalk ? (
    hasChat && talkQ.isPending ? (
      <RegionLoading />
    ) : hasChat && talkQ.isError ? (
      <Failed error={talkQ.error} what="对话" />
    ) : !shownTurn ? (
      <RegionEmpty icon={FileX2} title="没有对话内容" />
    ) : (
      // the turns beside the picked one as it went; one turn alone needs no list
      <div className={cn("grid min-h-0 flex-1", turns.length > 1 && "grid-rows-[minmax(0,9rem)_minmax(0,1fr)] md:grid-cols-[15rem_minmax(0,1fr)] md:grid-rows-1")}>
        {turns.length > 1 && <TurnList turns={turns} at={turnAt} onPick={setTurn} />}
        <div key={shownTurn.key} className={scroll}>
          <Thread turn={shownTurn} />
        </div>
      </div>
    )
  ) : (
    <div className={scroll}>
      {raw.isPending ? (
        <RegionLoading />
      ) : raw.isError ? (
        <RegionError title="读取原文失败" error={raw.error} />
      ) : c?.gone ? (
        <RegionEmpty icon={FileX2} title="网关只保留最近 40 个请求的原文，这个请求也没有存档" />
      ) : c?.large && !rawText && part !== "headers" ? (
        <RegionEmpty icon={FileX2} title="存档里的原文太大，这里不显示" />
      ) : c?.hidden && part !== "headers" ? (
        <RegionEmpty icon={FileX2} title="网关不保留请求内容，只有请求头" />
      ) : !rawText ? (
        <RegionEmpty icon={FileX2} title={part === "response" ? "没有保留回复" : "没有内容"} />
      ) : part === "headers" && c ? (
        <Headers c={c} />
      ) : (
        <pre className="px-5 py-4 font-mono text-xs leading-relaxed whitespace-pre-wrap select-text [overflow-wrap:anywhere]">
          <code><Tinted pieces={tint} /></code>
        </pre>
      )}
    </div>
  );

  return (
    <Dialog open={!!open} onOpenChange={onOpenChange}>
      <DialogContent className="flex h-[min(760px,calc(100dvh-4rem))] flex-col gap-0 overflow-hidden p-0 sm:max-w-6xl">
        <DialogHeader className="gap-1 border-b px-5 py-4">
          <DialogTitle>请求内容</DialogTitle>
          <DialogDescription className="truncate text-xs tabular-nums">{o?.title ?? `请求 #${id}`}</DialogDescription>
        </DialogHeader>
        <div className="grid min-h-0 flex-1 sm:grid-cols-[12rem_minmax(0,1fr)]">
          {/* what there is to read, by what it is: one Tab stop, the arrow
              keys moving the pick */}
          <div role="listbox" aria-label="看哪一部分" onKeyDown={(e) => arrows(e, keys, at, pick)} className="flex flex-col gap-4 overflow-y-auto border-r border-hairline bg-surface-2/60 p-2 max-sm:hidden">
            {groups.map((g) => (
              <div key={g.label} role="group" aria-label={g.label} className="flex flex-col gap-px">
                {g.label && <span className="px-2 pb-1 text-2xs font-semibold tracking-[.05em] text-muted-foreground">{g.label}</span>}
                {g.rows.map((r) => (
                  <button key={r.key} data-key={r.key} type="button" role="option" aria-selected={r.key === at} tabIndex={r.key === at ? 0 : -1} onClick={() => pick(r.key)} className={cn(rowClass(r.key === at), "h-7")}>
                    <i className={cn("size-1.5 rounded-full", r.dot)} aria-hidden />
                    <span className="truncate">{r.label}</span>
                    <span className="text-2xs text-muted-foreground tabular-nums">{r.value}</span>
                  </button>
                ))}
              </div>
            ))}
          </div>
          <div className="flex min-h-0 min-w-0 flex-col">
            <div className="flex h-10 shrink-0 items-center gap-2 border-b border-hairline px-4">
              {/* a phone picks in a select; wider, the list names it */}
              <div className="min-w-0 sm:hidden">
                <Select value={at} onValueChange={pick}>
                  <SelectTrigger size="sm" aria-label="看哪一部分">
                    <SelectValue>{row ? [group?.label, row.label].filter(Boolean).join(" · ") : ""}</SelectValue>
                  </SelectTrigger>
                  <SelectContent>
                    {groups.map((g) => (
                      <SelectGroup key={g.label}>
                        {g.label && <SelectLabel>{g.label}</SelectLabel>}
                        {g.rows.map((r) => (
                          <SelectItem key={r.key} value={r.key}>
                            <span className="min-w-0 flex-1 truncate">{r.label}</span>
                            {r.value && <span className="shrink-0 pl-3 text-xs text-muted-foreground tabular-nums">{r.value}</span>}
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <span className="shrink-0 text-xs max-sm:hidden">
                {group?.label && <span className="text-muted-foreground">{group.label} / </span>}
                <span className="font-semibold">{row?.label}</span>
              </span>
              <span className="min-w-0 truncate text-2xs text-text-faint tabular-nums max-sm:hidden">{meta}</span>
              <span className="flex-1" />
              <CopyButton text={text} label="复制这一部分">复制</CopyButton>
              {o && linked && (
                <Button variant="ghost" asChild aria-label="请求详情" title="请求详情">
                  <Link to={requestHref(o.id, o.time)}><FileSearch /><span className="max-sm:hidden">请求详情</span></Link>
                </Button>
              )}
            </div>
            {body}
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
