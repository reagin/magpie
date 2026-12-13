import { useState } from "react";
import { Link } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { Copy, FileX2, Waypoints } from "lucide-react";
import { toast } from "sonner";
import { getPromptText, getReply, goneOf, type PromptPiece } from "@/api/context.api";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { cn } from "cn";
import { formatBytes, formatTokens } from "@/utils/format";
import { dayOf, routeHref } from "@/utils/links";
import { itemName, partColor, partName } from "./prompt-parts";

// what a request's text being out of reach means, by the server's word
const gone: Record<string, string> = {
  hidden: "设置里关闭了显示请求内容",
  off: "网关已不再保留这个请求，也没有存档",
  missing: "这个请求的存档已不在",
  cut: "存档只保留了请求的开头，读不出这一部分",
  unread: "读不出这个请求的提示词",
};

const roleName: Record<string, string> = {
  system: "系统",
  user: "用户",
  assistant: "助手",
  thinking: "思考",
  call: "调用",
  result: "结果",
  tool: "工具",
  image: "图片",
  sealed: "已加密",
};

// a piece's text as it reads best: JSON indented
function pretty(t: string): string {
  const s = t.trim();
  if (!(s.startsWith("{") || s.startsWith("["))) return t;
  try {
    return JSON.stringify(JSON.parse(s), null, 2);
  } catch {
    return t;
  }
}

const textOf = (pieces: PromptPiece[]) => pieces.map((p) => (p.text ? pretty(p.text) : "")).filter(Boolean).join("\n\n");

// Pieces is an item's text, a piece each: its role and name, then its
// text, picture or size
function Pieces({ pieces }: { pieces: PromptPiece[] }) {
  if (!pieces.length) return <RegionEmpty icon={FileX2} title="没有内容" />;
  return (
    <div className="flex flex-col divide-y divide-hairline">
      {pieces.map((p, i) => {
        const code = p.role === "call" || p.role === "result" || p.role === "tool";
        return (
          <div key={i} className="flex flex-col gap-1.5 px-5 py-3">
            {(p.role || p.name) && (
              <span className="text-2xs text-muted-foreground">
                {p.role ? roleName[p.role] ?? p.role : ""}
                {p.name && <span className="ml-1.5 font-mono text-text-secondary">{p.name}</span>}
              </span>
            )}
            {p.src ? (
              <img src={p.src} alt={p.name || "图片"} className="max-h-72 max-w-full self-start rounded-md border" />
            ) : p.role === "sealed" ? (
              <span className="text-xs text-text-faint">服务商加密的内容{p.size ? ` · ${formatBytes(p.size)}` : ""}</span>
            ) : (
              <pre className={cn("text-xs leading-relaxed whitespace-pre-wrap select-text [overflow-wrap:anywhere]", code ? "font-mono" : "font-sans")}>{pretty(p.text ?? "")}</pre>
            )}
          </div>
        );
      })}
    </div>
  );
}

// a failure to read: why, where the server says, else the error
function Failed({ error, what }: { error: unknown; what: string }) {
  const why = goneOf(error);
  return why ? <RegionEmpty icon={FileX2} title={gone[why] ?? "读不到这个请求的内容"} /> : <RegionError title={`读取${what}失败`} error={error} />;
}

export type PromptOpen = { id: number; time: string; kinds: string[]; kind: string };

// PromptDialog is a request's prompt as the agent sent it, part by part:
// each part's items, largest first or the turns in order, beside the
// picked item's text; and the reply that came back. The gateway keeps
// the recent requests' text in memory and the archive keeps the rest,
// when it is on.
export function PromptDialog({ open, onOpenChange }: { open: PromptOpen | null; onOpenChange: (o: boolean) => void }) {
  const [kind, setKind] = useState("");
  const [item, setItem] = useState(0);
  const [was, setWas] = useState<PromptOpen | null>(null);
  // each opening starts at the part it was opened at
  if (open !== was) {
    setWas(open);
    if (open) {
      setKind(open.kind);
      setItem(0);
    }
  }
  const id = open?.id ?? 0;
  const day = open ? dayOf(open.time) : "";
  const reply = kind === "reply";
  const list = useQuery({ queryKey: ["context", "text", id, kind], queryFn: ({ signal }) => getPromptText(id, kind, undefined, day, signal), enabled: !!open && !reply, retry: false, staleTime: Infinity });
  const one = useQuery({ queryKey: ["context", "text", id, kind, item], queryFn: ({ signal }) => getPromptText(id, kind, item, day, signal), enabled: !!open && !reply && !!list.data?.items.length, retry: false, staleTime: Infinity });
  const rep = useQuery({ queryKey: ["context", "reply", id], queryFn: ({ signal }) => getReply(id, day, signal), enabled: !!open && reply, retry: false, staleTime: Infinity });
  const items = list.data?.items ?? [];
  const pieces = reply ? rep.data?.pieces ?? [] : one.data?.items[item]?.pieces ?? [];
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(textOf(pieces));
      toast.success("已复制");
    } catch (e) {
      toast.error("复制失败", { description: (e as Error).message });
    }
  };
  const tabs = [...(open?.kinds ?? []).map((k) => ({ value: k, label: partName[k] ?? k })), { value: "reply", label: "回复" }];
  const from = reply ? rep.data?.from : list.data?.from;
  return (
    <Dialog open={!!open} onOpenChange={onOpenChange}>
      <DialogContent className="top-[8vh] flex h-[80vh] translate-y-0 flex-col gap-0 p-0 sm:max-w-5xl">
        <DialogHeader className="border-b p-5 pb-4">
          <DialogTitle>请求 #{id} 的提示词</DialogTitle>
          <DialogDescription className="sr-only">这个请求发给模型的内容，按部分和条目，以及它的回复</DialogDescription>
        </DialogHeader>
        <div className="flex min-h-11 items-center gap-2 border-b border-hairline px-5 py-1.5">
          <div className="min-w-0 overflow-x-auto [scrollbar-width:none]">
            <Segmented label="看哪一部分" size="sm" value={kind} onChange={(k) => { setKind(k); setItem(0); }} items={tabs} />
          </div>
          <span className="truncate text-2xs text-text-faint max-sm:hidden">
            {[from === "archive" ? "来自存档" : "", reply && rep.data?.cut ? "只保留了开头" : ""].filter(Boolean).join(" · ")}
          </span>
          <span className="flex-1" />
          <Button variant="ghost" size="sm" onClick={() => void copy()} aria-label="复制这段文字"><Copy /><span className="max-sm:hidden">复制</span></Button>
          {open && (
            <Button variant="ghost" size="sm" asChild>
              <Link to={routeHref(open.id, open.time)} aria-label="查看路由与原文"><Waypoints /><span className="max-sm:hidden">查看路由</span></Link>
            </Button>
          )}
        </div>
        {reply ? (
          <div className="min-h-0 flex-1 overflow-y-auto">
            {rep.isPending ? <RegionLoading /> : rep.isError ? <Failed error={rep.error} what="回复" /> : <Pieces pieces={pieces} />}
          </div>
        ) : list.isPending ? (
          <RegionLoading />
        ) : list.isError ? (
          <Failed error={list.error} what="提示词" />
        ) : !items.length ? (
          <RegionEmpty icon={FileX2} title="这一部分没有内容" />
        ) : (
          <div className="grid min-h-0 flex-1 grid-rows-[minmax(0,10rem)_minmax(0,1fr)] sm:grid-cols-[16rem_minmax(0,1fr)] sm:grid-rows-1">
            <div className="overflow-y-auto border-hairline py-1.5 max-sm:border-b sm:border-r" role="listbox" aria-label="条目">
              {items.map((it, i) => (
                <button
                  key={i}
                  type="button"
                  role="option"
                  aria-selected={i === item}
                  onClick={() => setItem(i)}
                  className={cn("grid w-full cursor-pointer grid-cols-[8px_minmax(0,1fr)_auto] items-center gap-2 px-4 py-1.5 text-left text-xs outline-none hover:bg-surface-2 focus-visible:bg-surface-2", i === item && "bg-primary-soft hover:bg-primary-soft")}
                >
                  <i className={cn("size-1.5 rounded-full", partColor[kind])} aria-hidden />
                  <span className="truncate" title={itemName(it)}>{itemName(it)}{it.n && it.tag !== "turns" && it.tag !== "more" ? ` ×${it.n}` : ""}</span>
                  <span className="text-2xs text-muted-foreground tabular-nums">{formatTokens(it.tokens)}</span>
                </button>
              ))}
            </div>
            <div className="min-h-0 overflow-y-auto">
              {one.isPending ? <RegionLoading /> : one.isError ? <Failed error={one.error} what="提示词" /> : <Pieces pieces={pieces} />}
            </div>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
