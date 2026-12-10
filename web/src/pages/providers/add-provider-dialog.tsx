import { useMemo, useState, type FormEvent } from "react";
import { useMutation } from "@tanstack/react-query";
import { ExternalLink, Search } from "lucide-react";
import { toast } from "sonner";
import { addProvider, startSignIn, type NewProvider, type Preset, type ProvidersState, type SignIn } from "@/api/providers.api";
import { ProviderIcon } from "@/components/provider-icon";
import { Segmented } from "@/components/segmented";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { cn } from "cn";
import { SignInPanel } from "./sign-in-panel";
import { useProviderChange } from "./use-providers";

type Tab = "key" | "subscription" | "custom";

// the subscriptions magpie signs in to itself (provider.StartSignInWith)
const subscriptions = [
  { agent: "claude", name: "Claude", note: "Claude Pro / Max 订阅", icon: "claude-color" },
  { agent: "codex", site: "device", name: "ChatGPT", note: "ChatGPT Plus / Pro 订阅，用设备码登录", icon: "openai" },
  { agent: "copilot", name: "GitHub Copilot", note: "Copilot 订阅", icon: "githubcopilot" },
  { agent: "gemini", name: "Gemini", note: "Google 账号", icon: "gemini-color" },
  { agent: "antigravity", name: "Antigravity", note: "Google 账号", icon: "antigravity-color" },
];

const protocols = [
  { value: "chat", label: "OpenAI Chat Completions" },
  { value: "responses", label: "OpenAI Responses" },
  { value: "anthropic", label: "Anthropic Messages" },
] as const;

type Protocol = (typeof protocols)[number]["value"];

function Field({ id, label, children }: { id: string; label: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[80px_1fr] items-center gap-3">
      <Label htmlFor={id} className="text-muted-foreground">{label}</Label>
      {children}
    </div>
  );
}

export function AddProviderDialog({ open, onOpenChange, presets }: { open: boolean; onOpenChange: (o: boolean) => void; presets: Preset[] }) {
  const [tab, setTab] = useState<Tab>("key");
  const [query, setQuery] = useState("");
  const [preset, setPreset] = useState<Preset | null>(null);
  const [key, setKey] = useState("");
  const [name, setName] = useState("");
  const [protocol, setProtocol] = useState<Protocol>("chat");
  const [base, setBase] = useState("");
  const [signIn, setSignIn] = useState<SignIn | null>(null);

  const reset = () => {
    setPreset(null); setKey(""); setName(""); setBase(""); setQuery(""); setSignIn(null); setProtocol("chat");
  };
  const close = () => { onOpenChange(false); reset(); };

  const add = useProviderChange<NewProvider>("添加供应商失败", (p) => addProvider(p));
  const start = useMutation({
    mutationFn: (s: (typeof subscriptions)[number]) => startSignIn(s.agent, s.site),
    onSuccess: setSignIn,
    onError: (e) => toast.error("无法开始登录", { description: e.message }),
  });

  const shown = useMemo(() => {
    const q = query.trim().toLowerCase();
    return presets
      .filter((p) => p.kind === "vendor" || p.kind === "relay")
      .filter((p) => !q || p.name.toLowerCase().includes(q) || p.id.includes(q));
  }, [presets, query]);

  const done = (st: ProvidersState, what: string) => {
    toast.success(`已添加 ${what}`);
    void st;
    close();
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (add.isPending) return;
    if (tab === "key" && preset) {
      add.mutate({ preset: preset.id, key: key.trim() }, { onSuccess: (st) => done(st, preset.name) });
    } else if (tab === "custom") {
      add.mutate({ name: name.trim(), key: key.trim(), [protocol]: base.trim() }, { onSuccess: (st) => done(st, name.trim()) });
    }
  };

  return (
    <Dialog open={open} onOpenChange={(o) => (o ? onOpenChange(true) : close())}>
      <DialogContent className="top-[10vh] flex max-h-[min(640px,80vh)] translate-y-0 flex-col gap-0 p-0 sm:max-w-lg">
        <DialogHeader className="gap-3 border-b p-5 pb-4">
          <DialogTitle>添加供应商</DialogTitle>
          <DialogDescription className="sr-only">用 API 密钥、订阅账号或自定义地址添加一个供应商</DialogDescription>
          <Segmented<Tab>
            label="添加方式"
            value={tab}
            onChange={(t) => { setTab(t); reset(); }}
            items={[{ value: "key", label: "API 密钥" }, { value: "subscription", label: "订阅账号" }, { value: "custom", label: "自定义" }]}
          />
        </DialogHeader>
        <form id="add-provider" onSubmit={submit} className="flex min-h-0 flex-1 flex-col">
          {tab === "key" && !preset && (
            <div className="flex min-h-0 flex-1 flex-col">
              <div className="relative border-b px-5 py-3">
                <Search className="pointer-events-none absolute top-1/2 left-7.5 size-4 -translate-y-1/2 text-text-faint" />
                <Input className="pl-8" placeholder="搜索供应商" value={query} onChange={(e) => setQuery(e.target.value)} autoFocus />
              </div>
              <div className="min-h-0 flex-1 overflow-y-auto py-1">
                {shown.map((p) => (
                  <button key={p.id} type="button" onClick={() => setPreset(p)} className="flex w-full cursor-pointer items-center gap-3 px-5 py-2 text-left outline-none hover:bg-accent focus-visible:bg-accent">
                    <ProviderIcon name={p.icon} />
                    <span className="min-w-0 flex-1 truncate">{p.name}</span>
                    {p.added && <span className="text-xs text-muted-foreground">已添加</span>}
                    {p.kind === "relay" && <span className="text-xs text-text-faint">中转</span>}
                  </button>
                ))}
                {shown.length === 0 && <p className="py-10 text-center text-sm text-muted-foreground">没有匹配的供应商</p>}
              </div>
            </div>
          )}
          {tab === "key" && preset && (
            <div className="flex flex-col gap-4 p-5">
              <div className="flex items-center gap-3">
                <ProviderIcon name={preset.icon} className="size-6" />
                <span className="flex-1 text-base font-medium">{preset.name}</span>
                {preset.keysUrl && (
                  <Button asChild variant="link" size="sm" className="px-0">
                    <a href={preset.keysUrl} target="_blank" rel="noreferrer noopener">获取密钥<ExternalLink className="size-3.5" /></a>
                  </Button>
                )}
              </div>
              {!preset.noKey && (
                <Field id="preset-key" label="API 密钥">
                  <Input id="preset-key" className="font-mono" value={key} onChange={(e) => setKey(e.target.value)} placeholder={preset.keyHint} autoComplete="off" spellCheck={false} autoFocus />
                </Field>
              )}
            </div>
          )}
          {tab === "subscription" && !signIn && (
            <div className="py-1">
              {subscriptions.map((s) => (
                <button key={s.agent} type="button" onClick={() => !start.isPending && start.mutate(s)} className="flex w-full cursor-pointer items-center gap-3 px-5 py-2.5 text-left outline-none hover:bg-accent focus-visible:bg-accent">
                  <ProviderIcon name={s.icon} />
                  <span className="w-32 shrink-0 font-medium">{s.name}</span>
                  <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">{s.note}</span>
                </button>
              ))}
            </div>
          )}
          {tab === "subscription" && signIn && (
            <div className="p-5">
              <SignInPanel start={signIn} onDone={close} />
            </div>
          )}
          {tab === "custom" && (
            <div className="flex flex-col gap-3 p-5">
              <Field id="custom-name" label="名称">
                <Input id="custom-name" value={name} onChange={(e) => setName(e.target.value)} autoFocus />
              </Field>
              <Field id="custom-protocol" label="接口">
                <Select value={protocol} onValueChange={(v) => setProtocol(v as Protocol)}>
                  <SelectTrigger id="custom-protocol" className="w-full"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    {protocols.map((p) => <SelectItem key={p.value} value={p.value}>{p.label}</SelectItem>)}
                  </SelectContent>
                </Select>
              </Field>
              <Field id="custom-base" label="地址">
                <Input id="custom-base" className="font-mono" placeholder="https://api.example.com/v1" value={base} onChange={(e) => setBase(e.target.value)} autoComplete="off" spellCheck={false} />
              </Field>
              <Field id="custom-key" label="API 密钥">
                <Input id="custom-key" className="font-mono" value={key} onChange={(e) => setKey(e.target.value)} autoComplete="off" spellCheck={false} />
              </Field>
            </div>
          )}
        </form>
        <DialogFooter className={cn("border-t px-5 py-3", tab === "subscription" && "hidden")}>
          {tab === "key" && preset && <Button type="button" variant="ghost" className="mr-auto" onClick={() => { setPreset(null); setKey(""); }}>返回</Button>}
          <Button type="button" variant="ghost" onClick={close}>取消</Button>
          {!(tab === "key" && !preset) && <Button type="submit" form="add-provider">添加</Button>}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
