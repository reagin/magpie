import { useEffect, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { ShieldCheck } from "lucide-react";
import { previewMasking } from "@/api/masking.api";
import { RegionEmpty, RegionError } from "@/components/region-state";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "cn";
import { kindName } from "@/utils/mask-kinds";
import { byName, shapeOf } from "./kinds";

const action: Record<string, string> = { warn: "按原样发出并提醒", block: "拦下请求" };

// PreviewDialog tries masking on a text: as it is typed, what would go to
// the vendor and each value found, by its kind, finder and what is done
// with it. Nothing is sent and no record kept.
// scope is what the settings mask now, and personal whether personal
// details are among it: what is not masked here is said to be off, not
// missed.
export function PreviewDialog({ open, onOpenChange, scope, personal }: { open: boolean; onOpenChange: (o: boolean) => void; scope: string[]; personal: boolean }) {
  const [typed, setTyped] = useState("");
  const [text, setText] = useState("");
  useEffect(() => {
    const t = window.setTimeout(() => setText(typed), 300);
    return () => window.clearTimeout(t);
  }, [typed]);
  const q = useQuery({ queryKey: ["masking", "preview", text], queryFn: () => previewMasking(text), enabled: open && !!text.trim(), placeholderData: keepPreviousData, retry: false });
  const r = text.trim() ? q.data : undefined;
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="top-[8vh] flex h-[80vh] translate-y-0 flex-col gap-0 overflow-hidden p-0 sm:max-w-4xl">
        <DialogHeader className="border-b p-5 pb-4">
          <DialogTitle>试一试脱敏</DialogTitle>
          <DialogDescription className="text-xs text-muted-foreground">粘贴一段文字，看按当前设置会发出什么；不会发给厂商，也不留记录</DialogDescription>
          <p className="text-xs text-muted-foreground">
            当前遮的是{scope.length ? scope.join("、") : "——没有开启任何一类"}
            {scope.length > 0 && !personal && <span className="text-text-faint">；个人信息（邮箱、手机号等）未开启，不会被遮</span>}
          </p>
        </DialogHeader>
        <div className="grid min-h-0 flex-1 grid-rows-2 sm:grid-cols-2 sm:grid-rows-1">
          <div className="flex min-h-0 flex-col border-hairline max-sm:border-b sm:border-r">
            <span className="px-5 pt-3 text-2xs font-semibold tracking-[.05em] text-muted-foreground">原文</span>
            <Textarea
              value={typed}
              onChange={(e) => setTyped(e.target.value)}
              placeholder="例如：我的 OpenAI 密钥是 sk-…，邮箱 me@example.com"
              aria-label="原文"
              spellCheck={false}
              className="min-h-0 flex-1 resize-none rounded-none border-0 bg-transparent px-5 py-2 font-mono text-xs shadow-none focus-visible:ring-0 dark:bg-transparent"
            />
          </div>
          <div className="flex min-h-0 flex-col">
            <span className="px-5 pt-3 text-2xs font-semibold tracking-[.05em] text-muted-foreground">发出的内容</span>
            <div className="min-h-0 flex-1 overflow-y-auto">
              {!text.trim() ? (
                <RegionEmpty icon={ShieldCheck} title="在左边输入文字" />
              ) : q.isError ? (
                <RegionError title="试一试失败" error={q.error} />
              ) : r ? (
                <>
                  {r.off && <div className="mx-5 mt-2 text-xs text-warning">脱敏没有打开，会按原样发出</div>}
                  <pre className="px-5 py-2 font-mono text-xs leading-relaxed whitespace-pre-wrap select-text [overflow-wrap:anywhere]">{r.text}</pre>
                  <div className="flex flex-col divide-y divide-hairline border-t border-hairline">
                    {r.hits.length === 0 ? (
                      <span className="px-5 py-3 text-xs text-text-faint">没有找到要脱敏的值</span>
                    ) : (
                      r.hits.map((h, i) => (
                        <div key={i} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 px-5 py-2 text-xs">
                          <span className="flex min-w-0 flex-col">
                            <span className="truncate font-mono">{h.placeholder}</span>
                            <span className="truncate text-sub text-text-secondary">{[kindName(h.kind), byName(h.by), shapeOf(h.head, h.len)].join(" · ")}</span>
                          </span>
                          <span className={cn("text-right", h.action === "block" ? "text-destructive" : h.action === "warn" ? "text-warning" : "text-muted-foreground")}>{h.action ? action[h.action] ?? h.action : "换成占位符"}</span>
                        </div>
                      ))
                    )}
                  </div>
                </>
              ) : null}
            </div>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
