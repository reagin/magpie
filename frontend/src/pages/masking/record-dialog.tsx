import { useState } from "react";
import { Link } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { FileX2, Waypoints } from "lucide-react";
import { ApiError } from "@/api/client";
import { getMaskedSent, type Count, type MaskRecord } from "@/api/masking.api";
import { Tag } from "@/components/list";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { cn } from "cn";
import { useSettings } from "@/hooks/use-settings";
import { formatInt, formatSessionId } from "@/utils/format";
import { routeHref } from "@/utils/links";
import { kindName } from "@/utils/mask-kinds";
import { byName, shapeOf, toneOf } from "./kinds";
import { ValueMenu } from "./value-menu";

type Part = "values" | "sent";
const when = new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
const what: Record<string, string> = { chat: "对话", search: "搜索", image: "图片", video: "视频", embeddings: "向量", audio: "音频", count: "计数" };
const action: Record<string, string> = { warn: "按原样发出", block: "拦下请求" };

function pretty(body: string): string {
  try {
    return JSON.stringify(JSON.parse(body), null, 2);
  } catch {
    return body;
  }
}

// RecordDialog is one request masking changed: when and where it went,
// then each value it masked, with what it was and whether the reply had
// it put back, or the request as it went to the vendor. With Show request
// content off the gateway keeps neither the request nor what a value was.
export function RecordDialog({ record: r, kinds, onOpenChange, onAllow }: { record: MaskRecord | null; kinds: Count[]; onOpenChange: (o: boolean) => void; onAllow: (p: string) => void }) {
  const [part, setPart] = useState<Part>("values");
  const settings = useSettings().data;
  const hidden = !!settings && !settings.showRequestText;
  const sent = useQuery({ queryKey: ["masking", "sent", r?.key], queryFn: ({ signal }) => getMaskedSent(r!.key, signal), enabled: !!r && part === "sent" && !!settings && !hidden, retry: false, staleTime: Infinity });
  const where = r ? [r.agent, [r.provider, r.model].filter(Boolean).join(" / ")].filter(Boolean).join(" → ") : "";
  const values = r?.values ?? [];
  return (
    <Dialog open={!!r} onOpenChange={(o) => { if (!o) setPart("values"); onOpenChange(o); }}>
      <DialogContent className="top-[8vh] flex h-[80vh] translate-y-0 flex-col gap-0 p-0 sm:max-w-3xl">
        <DialogHeader className="border-b p-5 pb-4">
          <DialogTitle className="truncate">{where || (r ? what[r.what] ?? r.what : "")}</DialogTitle>
          <DialogDescription className="text-xs text-muted-foreground tabular-nums">
            {r && [when.format(new Date(r.t)), what[r.what] ?? r.what, `${formatInt(r.n)} 处`, r.session ? `会话 ${formatSessionId(r.session)}` : ""].filter(Boolean).join(" · ")}
          </DialogDescription>
        </DialogHeader>
        <div className="flex min-h-11 items-center gap-2 border-b border-hairline px-5 py-1.5">
          <Segmented label="看哪一部分" size="sm" value={part} onChange={setPart} items={[{ value: "values", label: `遮了什么 ${values.length}` }, { value: "sent", label: "发出的内容" }]} />
          {r?.blocked && <Tag className="text-destructive">已拦截</Tag>}
          <span className="flex-1" />
          {r?.route ? (
            <Button variant="ghost" size="sm" asChild>
              <Link to={routeHref(r.route, r.t)}><Waypoints /><span className="max-sm:hidden">查看路由</span></Link>
            </Button>
          ) : null}
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto">
          {part === "values" ? (
            !values.length ? (
              <RegionEmpty icon={FileX2} title="没有记下遮了哪些值" />
            ) : (
              <div className="flex flex-col divide-y divide-hairline">
                {values.map((v) => {
                  const back = r?.back?.[v.p];
                  return (
                    <div key={v.p} className="grid min-h-11 grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-x-3 px-5 py-2">
                      <div className="min-w-0">
                        <div className="flex min-w-0 items-center gap-2">
                          <i className={cn("size-1.5 shrink-0 rounded-full", toneOf(v.k, kinds))} aria-hidden />
                          <span className="truncate font-mono text-sm">{shapeOf(v.h, v.l)}</span>
                        </div>
                        <div className="mt-0.5 truncate pl-3.5 text-sub text-text-secondary">
                          {[kindName(v.k), byName(v.b), `${v.l} 个字符`, v.a ? action[v.a] ?? v.a : "", v.known || hidden ? "" : "网关已不记得原值"].filter(Boolean).join(" · ")}
                        </div>
                      </div>
                      <span className="text-right text-xs text-muted-foreground tabular-nums">
                        {formatInt(v.n)} 处{back ? ` · 换回 ${formatInt(back)}` : ""}
                      </span>
                      {v.known ? <ValueMenu p={v.p} label={kindName(v.k)} onAllow={onAllow} /> : <span className="size-6" />}
                    </div>
                  );
                })}
              </div>
            )
          ) : hidden ? (
            <RegionEmpty icon={FileX2} title="网关不保留请求内容" />
          ) : sent.isPending ? (
            <RegionLoading />
          ) : sent.isError ? (
            sent.error instanceof ApiError && sent.error.status === 404 ? <RegionEmpty icon={FileX2} title="网关只保留最近请求发出的内容，这个已不在" /> : <RegionError title="读取发出的内容失败" error={sent.error} />
          ) : (
            <pre className="p-5 font-mono text-xs leading-relaxed whitespace-pre-wrap select-text [overflow-wrap:anywhere]">{pretty(sent.data.body)}</pre>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
