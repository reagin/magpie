import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Copy, FileX2 } from "lucide-react";
import { toast } from "sonner";
import { getCallText, type Call } from "@/api/trace.api";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { formatBytes, formatMs } from "@/utils/format";

type Part = "request" | "response" | "headers";
const parts: { value: Part; label: string }[] = [
  { value: "request", label: "请求" },
  { value: "response", label: "回复" },
  { value: "headers", label: "请求头" },
];

// a body as it reads best: JSON indented, a stream of events as it came
function pretty(body: string): string {
  try {
    return JSON.stringify(JSON.parse(body), null, 2);
  } catch {
    return body;
  }
}

const lines = (h: Record<string, string[]> | undefined) => Object.entries(h ?? {}).map(([k, v]) => `${k}: ${v.join(", ")}`).join("\n");

// the headers both ways: the agent's request, then each request magpie
// sent on and what came back
function headersText(c: Call): string {
  const out: string[] = [];
  if (c.headers?.request) out.push(`# Agent → magpie\n${lines(c.headers.request)}`);
  if (c.headers?.response) out.push(`# magpie → Agent\n${lines(c.headers.response)}`);
  c.headers?.upstream?.forEach((u, i) => {
    out.push(`# 第 ${i + 1} 次尝试 · ${u.method} ${u.url}${u.status ? ` · ${u.status}` : ""}${u.ms ? ` · ${formatMs(u.ms)}` : ""}${u.proto ? ` · ${u.proto}` : ""}\n${lines(u.request)}`);
    if (u.response) out.push(`# 回复头\n${lines(u.response)}`);
  });
  return out.join("\n\n");
}

// CallDialog shows a request's text as it went: the agent's request, the
// reply, and the headers both ways, masked. The gateway keeps the recent
// ones only, and none when keeping request text is off; past them it is
// read from the request archive, when that was on.
export function CallDialog({ route, archive, title, onOpenChange }: { route: number | null; archive?: string; title: string; onOpenChange: (o: boolean) => void }) {
  const [part, setPart] = useState<Part>("request");
  const q = useQuery({ queryKey: ["gateway", "call", route, archive ?? ""], queryFn: ({ signal }) => getCallText(route!, archive, signal), enabled: route !== null, retry: false, staleTime: Infinity });
  const c = q.data;
  const text = !c || c.hidden && part !== "headers" ? "" : part === "request" ? pretty(c.requestBody ?? "") : part === "response" ? pretty(c.responseBody ?? "") : headersText(c);
  const cut = part === "request" ? c?.requestTruncated : part === "response" ? c?.responseTruncated : false;
  const size = part === "request" ? c?.requestBody?.length : part === "response" ? c?.responseBody?.length : undefined;
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      toast.success("已复制");
    } catch (e) {
      toast.error("复制失败", { description: (e as Error).message });
    }
  };
  return (
    <Dialog open={route !== null} onOpenChange={onOpenChange}>
      <DialogContent className="top-[8vh] flex h-[80vh] translate-y-0 flex-col gap-0 p-0 sm:max-w-4xl">
        <DialogHeader className="border-b p-5 pb-4">
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription className="sr-only">网关保留的这个请求的原文与请求头</DialogDescription>
        </DialogHeader>
        <div className="flex min-h-11 items-center gap-2 border-b border-hairline px-5 py-1.5">
          <Segmented label="看哪一部分" size="sm" value={part} onChange={setPart} items={parts} />
          <span className="truncate text-2xs text-text-faint tabular-nums">{[c?.from === "archive" ? "来自存档" : "", size ? formatBytes(size) : "", cut ? "过长，只保留了开头" : ""].filter(Boolean).join(" · ")}</span>
          <span className="flex-1" />
          <Button variant="ghost" size="sm" onClick={() => void copy()} aria-label="复制"><Copy />复制</Button>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto">
          {q.isPending ? (
            <RegionLoading />
          ) : q.isError ? (
            <RegionError title="读取原文失败" error={q.error} />
          ) : c?.gone ? (
            <RegionEmpty icon={FileX2} title="网关只保留最近 40 个请求的原文，这个请求也没有存档" />
          ) : c?.large && !text && part !== "headers" ? (
            <RegionEmpty icon={FileX2} title="存档里的原文太大，这里不显示" />
          ) : c?.hidden && part !== "headers" ? (
            <RegionEmpty icon={FileX2} title="设置里关闭了保留请求内容，只有请求头" />
          ) : !text ? (
            <RegionEmpty icon={FileX2} title={part === "response" ? "没有保留回复" : "没有内容"} />
          ) : (
            <pre className="p-5 font-mono text-xs leading-relaxed whitespace-pre-wrap select-text [overflow-wrap:anywhere]">{text}</pre>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
