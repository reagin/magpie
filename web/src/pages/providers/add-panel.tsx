import { useMemo, useState, type FormEvent, type ReactNode } from "react";
import { useMutation } from "@tanstack/react-query";
import { ExternalLink, Plus } from "lucide-react";
import { toast } from "sonner";
import { addProvider, startSignIn, type NewProvider, type Preset, type SignIn } from "@/api/providers.api";
import { SectionLabel } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import { Segmented } from "@/components/segmented";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { SignInPanel } from "./sign-in-panel";
import { useProviderChange } from "./use-providers";

// the subscriptions magpie signs in to itself (provider.StartSignInWith)
const subscriptions = [
  { agent: "claude", name: "Claude", icon: "claude-color" },
  { agent: "codex", site: "device", name: "ChatGPT", icon: "openai" },
  { agent: "copilot", name: "Copilot", icon: "githubcopilot" },
  { agent: "gemini", name: "Gemini CLI", icon: "gemini-color" },
  { agent: "antigravity", name: "Antigravity", icon: "antigravity-color" },
];

const protocols = [
  { value: "chat", label: "Chat Completions" },
  { value: "responses", label: "Responses" },
  { value: "anthropic", label: "Anthropic" },
] as const;
type Protocol = (typeof protocols)[number]["value"];

type Picked = { kind: "preset"; preset: Preset } | { kind: "custom" } | { kind: "signin"; signIn: SignIn; name: string; icon: string };

function Grid({ title, note, children }: { title: string; note: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-1">
      <div className="flex items-baseline gap-2 px-1.5 pt-1">
        <span className="text-ctl font-semibold">{title}</span>
        <span className="text-sub text-muted-foreground">{note}</span>
      </div>
      <div className="grid grid-cols-1 gap-x-4 sm:grid-cols-2 lg:grid-cols-3">{children}</div>
    </section>
  );
}

function Item({ icon, name, aside, onClick }: { icon: string; name: string; aside?: ReactNode; onClick: () => void }) {
  return (
    <button type="button" onClick={onClick} className="flex h-[27px] min-w-0 cursor-pointer items-center gap-2.5 rounded-md px-1.5 text-left text-sm outline-none hover:bg-pill focus-visible:ring-1 focus-visible:ring-primary pointer-coarse:h-11">
      <ProviderIcon name={icon} className="size-4" />
      <span className="min-w-0 truncate">{name}</span>
      {aside}
    </button>
  );
}

// AddPanel is magpie's Add provider: subscriptions to sign in to, and
// vendors' and relays' APIs to give a key, searched together; or a
// custom provider by its address.
export function AddPanel({ presets, onClose }: { presets: Preset[]; onClose: () => void }) {
  const [query, setQuery] = useState("");
  const [picked, setPicked] = useState<Picked | null>(null);
  const [key, setKey] = useState("");
  const [name, setName] = useState("");
  const [base, setBase] = useState("");
  const [protocol, setProtocol] = useState<Protocol>("chat");
  const add = useProviderChange<NewProvider>("添加供应商失败", addProvider);
  const start = useMutation({
    mutationFn: (s: (typeof subscriptions)[number]) => startSignIn(s.agent, s.site),
    onSuccess: (st, s) => setPicked({ kind: "signin", signIn: st, name: s.name, icon: s.icon }),
    onError: (e) => toast.error("无法开始登录", { description: e.message }),
  });

  const q = query.trim().toLowerCase();
  const match = (n: string, id = "") => !q || n.toLowerCase().includes(q) || id.includes(q);
  const vendors = useMemo(() => presets.filter((p) => p.kind === "vendor" && match(p.name, p.id)), [presets, q]); // eslint-disable-line react-hooks/exhaustive-deps
  const relays = useMemo(() => presets.filter((p) => p.kind === "relay" && match(p.name, p.id)), [presets, q]); // eslint-disable-line react-hooks/exhaustive-deps
  const subs = subscriptions.filter((s) => match(s.name, s.agent));

  const back = () => { setPicked(null); setKey(""); setName(""); setBase(""); };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (add.isPending || !picked) return;
    const done = (what: string) => () => { toast.success(`已添加 ${what}`); onClose(); };
    if (picked.kind === "preset") add.mutate({ preset: picked.preset.id, key: key.trim() }, { onSuccess: done(picked.preset.name) });
    if (picked.kind === "custom") add.mutate({ name: name.trim(), key: key.trim(), [protocol]: base.trim() }, { onSuccess: done(name.trim()) });
  };

  return (
    <section className="flex flex-col gap-2">
      <SectionLabel
        aside={
          <span className="flex items-center gap-1">
            <Input className="w-[220px] max-sm:w-36" placeholder="查找供应商" value={query} onChange={(e) => setQuery(e.target.value)} aria-label="查找供应商" autoFocus />
            <Button variant="ghost" onClick={() => setPicked({ kind: "custom" })}><Plus />自定义供应商</Button>
            <Button variant="ghost" onClick={onClose}>关闭</Button>
          </span>
        }
      >
        添加供应商
      </SectionLabel>

      {picked && (
        <form onSubmit={submit} className="flex flex-col gap-3 rounded-card border bg-card px-3.5 py-3">
          {picked.kind === "preset" && (
            <>
              <div className="flex items-center gap-2.5">
                <ProviderIcon name={picked.preset.icon} className="size-[18px]" />
                <span className="flex-1 text-sm font-medium">{picked.preset.name}</span>
                {picked.preset.keysUrl && (
                  <Button asChild variant="link" size="sm">
                    <a href={picked.preset.keysUrl} target="_blank" rel="noreferrer noopener">获取密钥<ExternalLink /></a>
                  </Button>
                )}
              </div>
              {!picked.preset.noKey && (
                <Input className="font-mono" placeholder={picked.preset.keyHint || "API 密钥"} value={key} onChange={(e) => setKey(e.target.value)} autoComplete="off" spellCheck={false} autoFocus aria-label="API 密钥" />
              )}
            </>
          )}
          {picked.kind === "custom" && (
            <>
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-sm font-medium">自定义供应商</span>
                <span className="flex-1" />
                <Segmented<Protocol> label="接口" value={protocol} onChange={setProtocol} items={protocols.map((p) => ({ value: p.value, label: p.label }))} />
              </div>
              <div className="grid gap-2 sm:grid-cols-[160px_1fr]">
                <Input placeholder="名称" value={name} onChange={(e) => setName(e.target.value)} aria-label="名称" autoFocus />
                <Input className="font-mono" placeholder="https://api.example.com/v1" value={base} onChange={(e) => setBase(e.target.value)} aria-label="地址" autoComplete="off" spellCheck={false} />
              </div>
              <Input className="font-mono" placeholder="API 密钥" value={key} onChange={(e) => setKey(e.target.value)} aria-label="API 密钥" autoComplete="off" spellCheck={false} />
            </>
          )}
          {picked.kind === "signin" && (
            <>
              <div className="flex items-center gap-2.5">
                <ProviderIcon name={picked.icon} className="size-[18px]" />
                <span className="flex-1 text-sm font-medium">登录 {picked.name}</span>
              </div>
              <SignInPanel start={picked.signIn} onDone={onClose} />
            </>
          )}
          <div className="flex justify-end gap-1">
            <Button type="button" variant="ghost" onClick={back}>取消</Button>
            {picked.kind !== "signin" && <Button type="submit">添加</Button>}
          </div>
        </form>
      )}

      {subs.length > 0 && (
        <Grid title="订阅" note="登录即可，无需密钥">
          {subs.map((s) => <Item key={s.agent} icon={s.icon} name={s.name} onClick={() => !start.isPending && start.mutate(s)} />)}
        </Grid>
      )}
      {vendors.length > 0 && (
        <Grid title="供应商" note="模型厂商的 API">
          {vendors.map((p) => <Item key={p.id} icon={p.icon} name={p.name} aside={p.added && <span className="ml-auto shrink-0 text-2xs text-text-faint">已添加</span>} onClick={() => setPicked({ kind: "preset", preset: p })} />)}
        </Grid>
      )}
      {relays.length > 0 && (
        <Grid title="中转" note="转发多家模型的服务">
          {relays.map((p) => <Item key={p.id} icon={p.icon} name={p.name} aside={p.added && <span className="ml-auto shrink-0 text-2xs text-text-faint">已添加</span>} onClick={() => setPicked({ kind: "preset", preset: p })} />)}
        </Grid>
      )}
      {!subs.length && !vendors.length && !relays.length && <p className="py-6 text-center text-xs text-muted-foreground">没有匹配的供应商</p>}
    </section>
  );
}
