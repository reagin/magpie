import { useRef, useState } from "react";
import { ChevronDown } from "lucide-react";
import { post } from "@/api/client";
import { ProviderIcon } from "@/components/provider-icon";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { cn } from "cn";
import { EdInput, TextButton } from "@/components/editor-dialog";

// Icons no preset uses, there to be picked for a provider of one's own,
// with the presets' own (the window's providericons.js)
const moreIcons = ["ai21", "ai360-color", "alibaba-color", "alibabacloud-color", "anyscale-color", "aws", "azureai-color", "baichuan-color", "baidu-color", "bailian-color", "baseten", "burncloud-color", "bytedance-color", "cerebras", "chatglm-color", "chutes", "codebuddy-color", "cohere-color", "cometapi-color", "copilot-color", "coze", "deepinfra-color", "deepmind-color", "doubao-color", "featherless-color", "friendli", "gemma-color", "giteeai", "github", "glama", "gmicloud", "google-color", "grok", "huawei-color", "huggingface-color", "hunyuan-color", "hyperbolic-color", "iflytekcloud-color", "inference", "infinigence-color", "internlm-color", "jina", "kilocode", "kling-color", "lambda", "leptonai-color", "liquid", "llmapi", "longcat", "metaai-color", "microsoft-color", "monica-color", "morph-color", "nebius", "newapi-color", "nousresearch", "nova-color", "novita-color", "openwebui", "parasail", "perplexity-color", "phala-color", "poe", "ppio-color", "qiniu-color", "reka", "replicate", "roocode", "sambanova-color", "sensenova-color", "snowflake-color", "sophnet-color", "spark-color", "straico-color", "submodel-color", "targon-color", "tencent-color", "tiangong-color", "upstage-color", "venice-color", "vertexai-color", "vllm-color", "voyage-color", "wenxin-color", "windsurf", "workersai-color", "xiaomimimo", "xinference-color", "yi", "yuanbao-color", "zenmux", "zeroone"];

type Got = { icon: string; failed?: string };

// IconField is a provider of the user's own's icon: a picture, the site's
// own, a picture's or site's address, the name's letters, or a built-in one
export function IconField({ icon, name, base, presetIcons, onIcon, onNote }: { icon: string; name: string; base: string; presetIcons: string[]; onIcon: (icon: string, from: string) => void; onNote: (note: string, kind?: "warn" | "err") => void }) {
  const file = useRef<HTMLInputElement>(null);
  const [looking, setLooking] = useState(false);
  const [asking, setAsking] = useState(false);
  const [url, setURL] = useState("");
  const [open, setOpen] = useState(false);

  const get = async (path: string, body: Record<string, unknown>) => {
    setLooking(true);
    try {
      const r = await post<Got>(path, { name, ...body });
      const typed = path === "icons/url" && typeof body.url === "string" ? body.url : "";
      onIcon(r.icon, typed && !r.failed ? typed : "");
      onNote(r.failed ? `这个地址用不了，图标改用名称的文字：${r.failed}` : "", "warn");
      if (!r.failed) setAsking(false);
    } catch (e) {
      onNote(e instanceof Error ? e.message : String(e), "err");
    } finally {
      setLooking(false);
    }
  };

  const upload = async (f: File) => {
    try {
      const bytes = new Uint8Array(await f.arrayBuffer());
      let bin = "";
      for (let i = 0; i < bytes.length; i += 0x8000) bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
      const r = await post<Got>("icons", { data: btoa(bin) });
      onIcon(r.icon, "");
      onNote("");
      setAsking(false);
    } catch (e) {
      onNote(e instanceof Error ? e.message : String(e), "err");
    }
  };

  const builtins = [...new Set([...presetIcons, ...moreIcons])].filter((n) => n && n !== "generic");

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2.5">
        <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-lg border border-border">
          <ProviderIcon name={icon || "generic"} className="size-5" />
        </span>
        <input ref={file} type="file" hidden accept="image/png,image/jpeg,image/gif,image/webp,image/x-icon,image/svg+xml,.ico,.svg" onChange={(e) => { const f = e.target.files?.[0]; if (f) void upload(f); e.target.value = ""; }} />
        <TextButton onClick={() => file.current?.click()}>选择图片…</TextButton>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <TextButton disabled={looking}>{looking ? "正在查找…" : "获取图标"}<ChevronDown className="size-[11px]" /></TextButton>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="w-64">
            <DropdownMenuItem onSelect={() => get("icons/favicon", { url: base })} className="flex-col items-start gap-0">
              <span>自动</span><span className="text-[11px] text-muted-foreground">从 Base URL 查找网站自己的图标</span>
            </DropdownMenuItem>
            <DropdownMenuItem onSelect={() => setAsking(true)} className="flex-col items-start gap-0">
              <span>图片或网站地址…</span><span className="text-[11px] text-muted-foreground">图片的地址，或要用其图标的网站</span>
            </DropdownMenuItem>
            <DropdownMenuItem onSelect={() => get("icons/url", { base })} className="flex-col items-start gap-0">
              <span>文字图标</span><span className="text-[11px] text-muted-foreground">名称的首字放在彩色方块上</span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        <TextButton aria-expanded={open} className={cn(open && "bg-foreground/[.06] text-foreground")} onClick={() => setOpen((o) => !o)}>内置图标</TextButton>
        {icon && icon !== "generic" && <TextButton onClick={() => { onIcon("", ""); setAsking(false); }}>默认</TextButton>}
      </div>
      {asking && (
        <div className="flex gap-2">
          <EdInput autoFocus type="url" inputMode="url" value={url} placeholder="https://… 图片或网站的地址" onChange={(e) => setURL(e.target.value)} onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); if (url.trim()) void get("icons/url", { url: url.trim(), base }); } if (e.key === "Escape") { e.stopPropagation(); setAsking(false); } }} />
          <TextButton disabled={!url.trim() || looking} onClick={() => get("icons/url", { url: url.trim(), base })}>使用</TextButton>
        </div>
      )}
      {open && (
        <div className="grid max-h-[176px] grid-cols-[repeat(auto-fill,minmax(32px,1fr))] gap-1 overflow-y-auto rounded-lg border bg-card p-1.5">
          {builtins.map((n) => (
            <button key={n} type="button" title={n} aria-label={n} aria-pressed={n === icon} onClick={() => { onIcon(n, ""); setOpen(false); }} className={cn("inline-flex size-8 cursor-pointer items-center justify-center rounded-md outline-none hover:bg-foreground/[.06] focus-visible:bg-foreground/[.06]", n === icon && "bg-primary-soft ring-1 ring-primary/45")}>
              <ProviderIcon name={n} className="size-5" />
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
