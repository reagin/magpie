import { Fragment, useEffect, useMemo, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { previewMasking, type Count, type PreviewHit } from "@/api/masking.api";
import { SearchX, ShieldCheck } from "lucide-react";
import { RegionEmpty, RegionError } from "@/components/region-state";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "cn";
import { kindName } from "@/utils/mask-kinds";
import { byName, shapeOf, toneOf } from "./kinds";

const action: Record<string, string> = { warn: "按原样发出并提醒", block: "拦下请求" };

// a kind's tone as the ground of its placeholders in the text sent, so a
// placeholder and its row below read as one
const soft: Record<string, string> = {
  "bg-chart-1": "bg-chart-1/15",
  "bg-chart-2": "bg-chart-2/15",
  "bg-chart-3": "bg-chart-3/15",
  "bg-chart-4": "bg-chart-4/15",
  "bg-chart-5": "bg-chart-5/15",
  "bg-chart-6": "bg-chart-6/15",
  "bg-chart-7": "bg-chart-7/15",
};

// the values made up for a first try: two keys, which are masked whenever
// masking is on, and personal details, which are only once those are
const example = `帮我检查这段配置：
OPENAI_API_KEY=sk-proj-EXAMPLE0123456789abcdefGHIJKLmnopqrSTUVwx
GITHUB_TOKEN=ghp_EXAMPLE0123456789abcdefghijklmnopqrst
有问题发邮件到 me@example.com，或打 13800138000`;

const label = "flex h-6 items-center justify-between gap-2 text-2xs font-semibold tracking-[.05em] text-muted-foreground";
// both panes are drawn alike, the one sent on the inset ground; each
// scrolls inside the room the dialog gives it
const pane = "min-h-0 flex-1 overflow-y-auto rounded-lg border px-3 py-2.5 font-mono text-xs leading-relaxed";

// Sent is the text as it would go to the vendor, each placeholder on its
// kind's tone
function Sent({ text, hits, kinds }: { text: string; hits: PreviewHit[]; kinds: Count[] }) {
  const parts = useMemo(() => {
    const by = new Map(hits.map((h) => [h.placeholder, h]));
    if (!by.size) return [text];
    const at = [...by.keys()].sort((a, b) => b.length - a.length).map((p) => p.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|");
    // split keeps what it splits at in the odd places
    return text.split(new RegExp(`(${at})`)).map((s, i) => (i % 2 ? by.get(s) ?? s : s));
  }, [text, hits]);
  return (
    <>
      {parts.map((p, i) =>
        typeof p === "string" ? (
          <Fragment key={i}>{p}</Fragment>
        ) : (
          <mark key={i} className={cn("rounded-[4px] px-0.5 text-foreground", soft[toneOf(p.kind, kinds)])}>{p.placeholder}</mark>
        ),
      )}
    </>
  );
}

// PreviewDialog tries masking on a text: as it is typed, what would go to
// the vendor beside it, each placeholder marked, and under both each
// value found, split as they are: what it starts with, its kind and
// finder under the text typed, what took its place and what is done with
// it under the text sent. Nothing is sent and no record
// kept. scope is what the settings mask now, and personal whether
// personal details are among it: what is not masked here is said to be
// off, not missed. kinds ranks the kinds as the page colours them.
export function PreviewDialog({ open, onOpenChange, scope, personal, kinds }: { open: boolean; onOpenChange: (o: boolean) => void; scope: string[]; personal: boolean; kinds: Count[] }) {
  const [typed, setTyped] = useState("");
  const [text, setText] = useState("");
  useEffect(() => {
    const t = window.setTimeout(() => setText(typed), 300);
    return () => window.clearTimeout(t);
  }, [typed]);
  // closing forgets what was tried: the dialog draws what it held while it
  // goes (MotionRoot), and opens again empty
  useEffect(() => {
    if (open) return;
    setTyped("");
    setText("");
  }, [open]);
  // an answer no longer asked for is dropped at once, so no text tried
  // stays behind in the cache
  const q = useQuery({ queryKey: ["masking", "preview", text], queryFn: () => previewMasking(text), enabled: open && !!text.trim(), placeholderData: keepPreviousData, retry: false, gcTime: 0 });
  const r = text.trim() ? q.data : undefined;
  // a value found twice is one row: it has one placeholder
  const found = useMemo(() => (r ? [...new Map(r.hits.map((h) => [h.placeholder, h])).values()] : []), [r]);
  // a kind the page has no count of yet takes the next colour, in the
  // order found, so the first kinds tried are told apart
  const ranked = useMemo(() => {
    const out = [...kinds];
    for (const h of found) if (!out.some((k) => k.name === h.kind)) out.push({ name: h.kind, n: 0, distinct: 0 });
    return out;
  }, [kinds, found]);
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      {/* one height whatever it holds, so it opens in the middle and stays
          there: the panes take three parts of it and the values two, and
          each scrolls inside its part */}
      <DialogContent className="flex h-170 flex-col gap-0 overflow-hidden p-0 sm:max-w-4xl">
        <DialogHeader className="gap-1 px-5 pt-5 pb-3">
          <DialogTitle>试一试脱敏</DialogTitle>
          <DialogDescription className="text-xs text-muted-foreground">
            {scope.length ? `当前遮${scope.join("、")}${personal ? "" : "，个人信息（邮箱、手机号等）未开启"}` : "当前没有开启脱敏，文字会按原样发出"}；试的文字不会发给厂商，也不留记录
          </DialogDescription>
        </DialogHeader>
        <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-5 pb-5">
          <div className="grid min-h-56 flex-[3_1_0%] grid-rows-2 gap-3 sm:min-h-36 sm:grid-cols-2 sm:grid-rows-1">
            <div className="flex min-h-0 min-w-0 flex-col gap-1">
              <div className={label}>原文</div>
              <div className="relative flex min-h-0 flex-1 flex-col">
                <Textarea
                  value={typed}
                  onChange={(e) => setTyped(e.target.value)}
                  placeholder="粘贴或输入一段文字，例如一份配置或一段对话"
                  aria-label="原文"
                  spellCheck={false}
                  autoFocus
                  className={cn(pane, "border-border bg-card dark:bg-card")}
                />
                {/* an empty box offers a text to try, inside it */}
                {!typed && (
                  <Button variant="ghost" size="sm" className="absolute right-1.5 bottom-1.5" onClick={() => setTyped(example)}>
                    填入示例
                  </Button>
                )}
              </div>
            </div>
            <div className="flex min-h-0 min-w-0 flex-col gap-1">
              <div className={label}>
                <span>发出的内容</span>
                {r?.off && <span className="font-normal tracking-normal text-warning">脱敏未打开，按原样发出</span>}
              </div>
              <div aria-live="polite" className={cn(pane, "bg-surface-2 whitespace-pre-wrap select-text [overflow-wrap:anywhere]")}>
                {!text.trim() ? (
                  <span className="font-sans text-text-faint">发出的文字会显示在这里</span>
                ) : q.isError ? (
                  <div className="font-sans whitespace-normal"><RegionError title="试一试失败" error={q.error} /></div>
                ) : r ? (
                  <Sent text={r.text} hits={r.hits} kinds={ranked} />
                ) : (
                  <span className="font-sans text-text-faint">正在脱敏…</span>
                )}
              </div>
            </div>
          </div>
          {/* always there, empty until there is a value to list; its
              label stays while the values scroll */}
          <section className="flex min-h-32 flex-[2_1_0%] flex-col gap-1">
            <div className={label}>
              <span>
                替换的值{found.length > 0 && <span className="ml-1 font-normal tracking-normal tabular-nums">{found.length}</span>}
              </span>
            </div>
            {/* each value split as the panes above are: what it was under
                the text typed, what took its place under the text sent,
                a hairline where the panes part */}
            <div className="flex min-h-0 flex-1 flex-col divide-y divide-hairline overflow-y-auto rounded-lg border">
              {!r ? (
                <RegionEmpty icon={ShieldCheck} title={!text.trim() ? "输入原文后，这里列出被替换的值" : q.isError ? "没有结果" : "正在脱敏…"} className="py-3" />
              ) : !found.length ? (
                <RegionEmpty icon={SearchX} title="没有找到要脱敏的值" className="py-3" />
              ) : (
                found.map((h) => (
                  <div key={h.placeholder} className="grid min-h-10 shrink-0 text-xs sm:grid-cols-2 sm:gap-x-3">
                    <div className="flex min-w-0 items-center gap-2 px-3 py-2 max-sm:pb-0.5">
                      <i className={cn("size-1.5 shrink-0 rounded-full", toneOf(h.kind, ranked))} aria-hidden />
                      <span className="shrink-0 font-mono text-text-secondary">{shapeOf(h.head, h.len)}</span>
                      <span className="min-w-0 truncate text-sub text-muted-foreground">{[kindName(h.kind), byName(h.by)].join(" · ")}</span>
                    </div>
                    <div className="relative flex min-w-0 items-center gap-3 px-3 py-2 max-sm:pt-0 max-sm:pl-[26px] sm:pl-[13px] sm:before:absolute sm:before:inset-y-0 sm:before:-left-1.5 sm:before:w-px sm:before:bg-hairline">
                      <span className="sr-only">换成</span>
                      <span className="min-w-0 truncate font-mono">{h.placeholder}</span>
                      {h.action && <span className={cn("ml-auto shrink-0 text-sub", h.action === "block" ? "text-destructive" : "text-warning")}>{action[h.action] ?? h.action}</span>}
                    </div>
                  </div>
                ))
              )}
            </div>
          </section>
        </div>
      </DialogContent>
    </Dialog>
  );
}
