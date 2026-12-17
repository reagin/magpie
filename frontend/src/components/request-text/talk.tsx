import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { Brain, CornerDownRight, Image as ImageIcon, Lock, MessageSquare, Settings2, Sparkles, User, Wrench, type LucideIcon } from "lucide-react";
import type { PromptEntry, PromptPiece } from "@/api/context.api";
import { Tinted, type Piece } from "@/components/code-block";
import { itemName, partColor } from "@/components/prompt";
import { cn } from "cn";
import { formatBytes, formatTokens } from "@/utils/format";
import { bodyOf, tintOf } from "./body";
import { roleName } from "./request-text.utils";

// Reply is this request's reply as the last turn shows it: its pieces, or
// a word on why there are none yet
export type Reply = { pieces?: PromptPiece[]; note?: string };

// Turn is a turn of the conversation: what the user said and all the
// model did on it, its calls each followed by the tool's result; the last
// one carries this request's reply, the next step of it
export type Turn = { key: string; label: string; preview: string; tokens?: number; pieces: PromptPiece[]; reply?: Reply };

// the first words a turn opens with: what the user said, its system
// reminders left out
function previewOf(pieces: PromptPiece[]): string {
  const p = pieces.find((x) => x.role === "user" && x.text?.trim()) ?? pieces.find((x) => x.text?.trim());
  return (p?.text ?? "").replace(/<system-reminder>[\s\S]*?<\/system-reminder>/g, " ").replace(/\s+/g, " ").trim().slice(0, 160);
}

// turnsOf is the conversation turn by turn, oldest first, this request's
// reply on the last; with no conversation read, the reply alone
export function turnsOf(items: PromptEntry[], reply?: Reply): Turn[] {
  const out: Turn[] = items.map((it) => ({ key: it.name, label: itemName(it), preview: previewOf(it.pieces ?? []), tokens: it.tokens, pieces: it.pieces ?? [] }));
  if (reply) {
    const last = out.at(-1);
    if (last) last.reply = reply;
    else out.push({ key: "reply", label: "这个请求", preview: previewOf(reply.pieces ?? []), pieces: [], reply });
  }
  return out;
}

// a piece's mark, by who it is of
const icons: Record<string, LucideIcon> = { user: User, assistant: Sparkles, thinking: Brain, call: Wrench, result: CornerDownRight, tool: Wrench, image: ImageIcon, sealed: Lock, system: Settings2 };

// Clamp is a long text cut to its first lines, faded, until opened; JSON
// in its colours
function Clamp({ text, pieces, mono, tone }: { text: string; pieces?: Piece[]; mono?: boolean; tone?: string }) {
  const [open, setOpen] = useState(false);
  const lines = text.split("\n").length;
  const long = lines > 16 || text.length > 1600;
  return (
    <div className="flex min-w-0 flex-col items-start gap-1">
      <pre className={cn("w-full text-xs leading-relaxed whitespace-pre-wrap select-text [overflow-wrap:anywhere]", mono ? "font-mono" : "font-sans", tone, long && !open && "max-h-64 overflow-hidden [mask-image:linear-gradient(to_bottom,black_75%,transparent)]")}>{pieces ? <code><Tinted pieces={pieces} /></code> : text}</pre>
      {long && (
        <button type="button" onClick={() => setOpen(!open)} className="cursor-pointer rounded-xs text-2xs text-muted-foreground outline-none hover:text-foreground focus-visible:text-foreground">
          {open ? "收起" : `展开全部 · ${lines} 行`}
        </button>
      )}
    </div>
  );
}

// Step is a piece of a turn: who it is of over its text. What the user
// said sits on a tinted block, the model's calls and the tools' results
// hang under a rule, thinking reads quieter than what was said.
function Step({ p }: { p: PromptPiece }) {
  const Icon = icons[p.role ?? ""] ?? MessageSquare;
  const tool = p.role === "call" || p.role === "result" || p.role === "tool";
  // JSON, a call's input or a tool's answer, indented and coloured
  const b = bodyOf(p.text ?? "");
  const json = b.kind === "json";
  const head = (
    <span className="flex min-w-0 items-center gap-1.5 text-2xs text-muted-foreground">
      <Icon className="size-3.5 shrink-0" aria-hidden />
      {roleName[p.role ?? ""] ?? p.role}
      {p.name && <span className="truncate font-mono text-text-secondary">{p.name}</span>}
    </span>
  );
  const body = p.src ? (
    <img src={p.src} alt={p.name || "图片"} className="max-h-72 max-w-full self-start rounded-md border" />
  ) : p.role === "sealed" ? (
    <span className="text-xs text-text-faint">服务商加密的内容{p.size ? ` · ${formatBytes(p.size)}` : ""}</span>
  ) : !p.text && p.size ? (
    <span className="text-xs text-text-faint">{formatBytes(p.size)}</span>
  ) : (
    <Clamp text={json ? b.text : p.text ?? ""} pieces={json ? tintOf(b) : undefined} mono={tool || json} tone={p.role === "thinking" ? "text-muted-foreground" : p.role === "result" && !json ? "text-text-secondary" : undefined} />
  );
  return (
    <div className={cn("flex min-w-0 flex-col gap-1.5", p.role === "user" && "rounded-lg bg-surface-2 px-3.5 py-2.5", tool && "border-l-2 border-hairline pl-3")}>
      {head}
      {body}
    </div>
  );
}

// Thread is a turn as it went, piece by piece, then this request's reply
// under a rule of its own
export function Thread({ turn }: { turn: Turn }) {
  const r = turn.reply;
  return (
    <div className="flex flex-col gap-4 px-5 py-4">
      {turn.pieces.map((p, i) => <Step key={i} p={p} />)}
      {r && (
        <section aria-label="这个请求的回复" className="flex flex-col gap-4">
          <div className="flex items-center gap-2 text-2xs text-muted-foreground" aria-hidden>
            <span className="h-px flex-1 bg-hairline" />
            这个请求的回复
            <span className="h-px flex-1 bg-hairline" />
          </div>
          {r.pieces?.length ? r.pieces.map((p, i) => <Step key={i} p={p} />) : <p className="text-center text-xs text-text-faint">{r.note ?? "没有回复内容"}</p>}
        </section>
      )}
    </div>
  );
}

// TurnList is the turns to pick from, oldest first: each its name, its
// size and its opening words; the one this request answers marked. One
// Tab stop, the arrow keys moving the pick; the picked one kept in view,
// as the list opens at the last.
export function TurnList({ turns, at, onPick }: { turns: Turn[]; at: number; onPick: (i: number) => void }) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    ref.current?.querySelector<HTMLElement>(`[data-key="${at}"]`)?.scrollIntoView({ block: "nearest" });
  }, [at]);
  const move = (e: KeyboardEvent<HTMLDivElement>) => {
    const to = e.key === "ArrowDown" ? at + 1 : e.key === "ArrowUp" ? at - 1 : e.key === "Home" ? 0 : e.key === "End" ? turns.length - 1 : null;
    if (to === null) return;
    e.preventDefault();
    const i = Math.max(0, Math.min(turns.length - 1, to));
    onPick(i);
    const list = e.currentTarget;
    requestAnimationFrame(() => list.querySelector<HTMLElement>(`[data-key="${i}"]`)?.focus());
  };
  return (
    <div ref={ref} role="listbox" aria-label="轮次" onKeyDown={move} className="flex flex-col gap-px overflow-y-auto border-hairline p-1.5 max-md:border-b md:border-r">
      {turns.map((t, i) => (
        <button
          key={t.key}
          data-key={i}
          type="button"
          role="option"
          aria-selected={i === at}
          tabIndex={i === at ? 0 : -1}
          onClick={() => onPick(i)}
          className={cn("grid w-full shrink-0 cursor-pointer grid-cols-[6px_minmax(0,1fr)_auto] items-center gap-x-2 gap-y-0.5 rounded-sm px-2 py-1.5 text-left text-xs outline-none hover:bg-pill focus-visible:bg-pill", i === at && "bg-primary-soft hover:bg-primary-soft focus-visible:bg-primary-soft")}
        >
          <i className={cn("size-1.5 rounded-full", partColor.chat)} aria-hidden />
          <span className="truncate">
            {t.label}
            {t.reply && <span className="ml-1.5 text-2xs text-muted-foreground">本次</span>}
          </span>
          <span className="text-2xs text-muted-foreground tabular-nums">{t.tokens ? formatTokens(t.tokens) : ""}</span>
          {t.preview && <span className="col-start-2 col-span-2 truncate text-2xs text-muted-foreground">{t.preview}</span>}
        </button>
      ))}
    </div>
  );
}
