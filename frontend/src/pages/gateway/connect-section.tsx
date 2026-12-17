import { useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "react-router";
import { ChevronDown, CircleHelp } from "lucide-react";
import { changeGatewayKey, type GatewayKey } from "@/api/caller-keys.api";
import { CodeBlock } from "@/components/code-block";
import { CopyButton } from "@/components/copy-button";
import { List, SectionLabel } from "@/components/list";
import { ModelPicker } from "@/components/model-picker";
import { Segmented } from "@/components/segmented";
import { StatusMark } from "@/components/status-mark";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useSettings } from "@/hooks/use-settings";
import { cn } from "cn";
import type { Address } from "./gateway-addresses";
import type { GatewayModel } from "./gateway-models";
import { flavors, homeShell, langsFor, shells, snippet, type Endpoint, type Flavor, type FlavorID, type Lang, type Shell } from "./snippets";

// the choices made here, kept per browser
const kept = {
  get: (k: string) => {
    try {
      return localStorage.getItem(k) ?? "";
    } catch {
      return "";
    }
  },
  set: (k: string, v: string) => {
    try {
      localStorage.setItem(k, v);
    } catch {
      /* private mode keeps nothing */
    }
  },
};

const code = "min-w-0 truncate font-mono text-xs select-text";
// a value shown as text stands as tall as a control, so a row is as tall
// whichever it shows
const slot = "flex h-6 min-w-0 items-center pointer-coarse:h-11";
// the model picker's trigger, drawn as a select's, as every picker here is
const trigger = "flex h-6 max-w-full min-w-0 cursor-pointer items-center gap-1 rounded-md bg-pill pr-1.5 pl-[9px] text-xs text-text-secondary outline-none transition-colors hover:bg-pill-hover hover:text-foreground focus-visible:ring-1 focus-visible:ring-primary pointer-coarse:h-11";
const link = "text-primary hover:underline";

// MediaModel is the model a media endpoint uses when a request names none,
// as the MCP page's built-in tools pick it: that model, or why there is
// none, so an endpoint that would only refuse says so here
function MediaModel({ media }: { media: NonNullable<Endpoint["media"]> }) {
  const q = useSettings();
  const s = q.data;
  if (!s) return <span className={cn(slot, "text-xs text-muted-foreground")}>—</span>;
  const picked = s[media.setting];
  const model = picked && picked !== "off" ? picked : picked === "off" ? "" : s[`${media.setting}Auto`];
  const mcp = <Link to="/mcp" className={link}>MCP 页</Link>;
  if (model) {
    return (
      <span className={cn(slot, "gap-1.5 text-xs text-muted-foreground")}>
        <code className={cn(code, "text-foreground")} title={model}>{model}</code>
        <span className="shrink-0">· {picked ? "" : "自动选的，"}在 {mcp}内置工具里换</span>
      </span>
    );
  }
  return (
    <span className={cn(slot, "gap-1.5 text-xs text-muted-foreground")}>
      <StatusMark status={picked === "off" ? "off" : "warn"} />
      {picked === "off" ? (
        <span className="truncate">{media.tool}的模型已关闭，这个接口会报错；在 {mcp}内置工具里选「自动」或一个模型</span>
      ) : (
        <span className="truncate">还没有能{media.does}的模型，这个接口会报错；先在<Link to="/providers" className={link}>供应商页</Link>添加</span>
      )}
    </span>
  );
}
// the card's two parts share a label column, so their labels line up
const part = "grid grid-cols-[5.25rem_minmax(0,1fr)] gap-x-4 gap-y-3.5 px-3.5 py-3.5 max-sm:grid-cols-1";

// Row is one line of Connect: its name in the label column, with what to
// do with its value in a help mark's tooltip beside it, and the value and
// its copy in the column after
function Row({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <div className="contents max-sm:flex max-sm:flex-col max-sm:gap-1">
      <div className="flex h-6 items-center justify-end gap-1 text-xs whitespace-nowrap text-text-secondary max-sm:h-5 max-sm:justify-start sm:pointer-coarse:h-11">
        {label}
        {hint && (
          <span role="img" aria-label={hint} title={hint} className="flex text-text-faint transition-colors hover:text-text-secondary">
            <CircleHelp className="size-3" />
          </span>
        )}
      </div>
      <div className="min-w-0">{children}</div>
    </div>
  );
}

function Line({ children }: { children: ReactNode }) {
  return <div className="flex min-w-0 flex-wrap items-center gap-1">{children}</div>;
}

// ConnectSection is how a client connects, in two parts. Where a request
// goes: the protocol it speaks, the address it reaches the gateway at and
// the endpoint it asks. Then what it carries: the gateway key it sends,
// the model it asks and, once there is a key to put in it, the request to
// copy; the endpoint picks the model and the request.
export function ConnectSection({ flavor, onFlavor, endpoint: e, onEndpoint, addresses, keys, chatModels, deciders, chat, decide, onPick }: { flavor: FlavorID; onFlavor: (id: FlavorID) => void; endpoint: Endpoint; onEndpoint: (id: string) => void; addresses: Address[]; keys: GatewayKey[]; chatModels: GatewayModel[]; deciders: GatewayModel[]; chat: string; decide: string; onPick: (m: GatewayModel) => void }) {
  const [lang, setLang] = useState<Lang>(() => (kept.get("magpie.lang") as Lang) || "shell");
  const [shell, setShell] = useState<Shell>(() => (kept.get("magpie.snipOS") as Shell) || homeShell());
  const [addressWant, setAddressWant] = useState(() => kept.get("magpie.connectAddress"));
  const [keyWant, setKeyWant] = useState(() => kept.get("magpie.connectKey"));
  const f: Flavor = flavors[flavor];
  const address = addresses.find((a) => a.url === addressWant) ?? addresses[0];
  const base = address ? f.base(address.url) : "";
  const on = keys.filter((k) => !k.off);
  const key = on.find((k) => k.id === keyWant) ?? on[0];
  const secret = useQuery({
    queryKey: ["caller-key-secret", key?.id],
    queryFn: () => changeGatewayKey("copy-key", { key: key!.id }).then((st) => st.secret ?? ""),
    enabled: !!key,
    staleTime: Infinity,
  });
  const models = e.pick === "decide" ? deciders : e.pick === "chat" ? chatModels : [];
  const model = (e.pick === "decide" ? decide : chat) || (e.pick === "decide" ? "provider/jev-latest" : "provider/model");
  const langs = langsFor(f, e);
  const shown = langs.some((l) => l.value === lang) ? lang : "curl";
  // the page shows the key masked, as everywhere else (it may be on a
  // shared screen), and the copy button takes it whole
  const example = snippet(f, e, shown, shell, base, model, key?.masked ?? "");
  const ready = !!key && !!secret.data;
  const exampleToCopy = ready ? snippet(f, e, shown, shell, base, model, secret.data ?? "") : undefined;
  const pathOf = (x: Endpoint) => x.call(model, "").path;
  return (
    <section className="flex flex-col gap-1.5">
      <SectionLabel>接入</SectionLabel>
      <List>
        <div className={part}>
          <Row label="协议" hint={f.note}>
            <Segmented<FlavorID>
              label="协议"
              value={flavor}
              onChange={onFlavor}
              items={(Object.keys(flavors) as FlavorID[]).map((id) => ({ value: id, label: flavors[id].name }))}
            />
          </Row>
          <Row label="API 地址" hint={f.baseEnv ? `填入 ${f.baseEnv}` : "各接口都在这个地址之下"}>
            <Line>
              {addresses.length > 1 ? (
                <Select
                  value={address?.url}
                  onValueChange={(u) => {
                    setAddressWant(u);
                    kept.set("magpie.connectAddress", u);
                  }}
                >
                  <SelectTrigger aria-label="API 地址" className="max-w-full min-w-0">
                    <SelectValue>
                      <span className={code}>{base}</span>
                    </SelectValue>
                  </SelectTrigger>
                  <SelectContent align="start">
                    {addresses.map((a) => (
                      <SelectItem key={a.url} value={a.url}>
                        <span className="min-w-0 flex-1 truncate font-mono text-xs">{f.base(a.url)}</span>
                        <span className="shrink-0 pl-3 text-muted-foreground">{a.who}</span>
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              ) : (
                <span className={slot}><code className={code}>{base || "—"}</code></span>
              )}
              {base && <CopyButton text={base} label="复制 API 地址" />}
            </Line>
          </Row>
          <Row label="API 接口" hint={`${e.note ? `${e.note}；` : ""}请求发到 POST ${base}${pathOf(e)}`}>
            <Line>
              {f.endpoints.length > 1 ? (
                <Select value={e.id} onValueChange={onEndpoint}>
                  <SelectTrigger aria-label="API 接口" className="max-w-full min-w-0">
                    <SelectValue>
                      <span className="flex min-w-0 items-center gap-2">
                        <span className="shrink-0">{e.name}</span>
                        <code className={cn(code, "text-muted-foreground")}>{pathOf(e)}</code>
                      </span>
                    </SelectValue>
                  </SelectTrigger>
                  <SelectContent align="start">
                    {f.endpoints.map((x) => (
                      <SelectItem key={x.id} value={x.id}>
                        {/* the names in one column, so the paths line up */}
                        <span className="w-[4.5rem] shrink-0">{x.name}</span>
                        <span className="font-mono text-2xs text-muted-foreground">{pathOf(x)}</span>
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              ) : (
                <span className={slot}><code className={code}>{pathOf(e)}</code></span>
              )}
              {base && <CopyButton text={base + pathOf(e)} label="复制 API 接口地址" />}
            </Line>
          </Row>
        </div>
        <div className={part}>
          <Row label="网关密钥" hint={on.length ? (f.keyEnv ? `填入 ${f.keyEnv}，用量按密钥统计` : `放在 ${f.keyHeader} 请求头里，用量按密钥统计`) : undefined}>
            <Line>
              {on.length ? (
                <>
                  <Select
                    value={key?.id}
                    onValueChange={(id) => {
                      setKeyWant(id);
                      kept.set("magpie.connectKey", id);
                    }}
                  >
                    <SelectTrigger aria-label="网关密钥" className="max-w-64 min-w-0">
                      <SelectValue placeholder="选择网关密钥">{key?.name || "未命名"}</SelectValue>
                    </SelectTrigger>
                    <SelectContent align="start">
                      {on.map((k) => (
                        <SelectItem key={k.id} value={k.id}>
                          <span className="min-w-0 flex-1 truncate">{k.name || "未命名"}</span>
                          <span className="shrink-0 pl-3 font-mono text-2xs text-muted-foreground">{k.masked}</span>
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                  {ready && <CopyButton text={secret.data ?? ""} label="复制密钥" />}
                </>
              ) : (
                <span className={cn(slot, "text-xs text-muted-foreground")}>
                  先在<Link to="/keys" className={link}>密钥页</Link>添加网关密钥
                </span>
              )}
            </Line>
          </Row>
          <Row
            label="模型"
            hint={e.media ? "请求不写 model 时用这个模型；写了 model 就按写的走" : !models.length ? undefined : e.pick === "decide" ? "决策模型，写作「供应商 ID/模型」；点下方列表里的决策模型即放入示例" : "模型 ID 写作「供应商 ID/模型」或路由组的 ID；点下方列表里的模型即放入示例"}
          >
            <Line>
              {e.media ? (
                <MediaModel media={e.media} />
              ) : models.length ? (
                <>
                  <ModelPicker models={models.map((m) => ({ id: m.id, name: m.name, providerName: m.providerName, provider: m.group ? "" : m.id.split("/")[0], icon: m.icon ?? "" }))} onPick={(r) => onPick(models.find((m) => m.id === r.id)!)}>
                    <button type="button" className={trigger} aria-label="模型" title={model}>
                      <code className={code}>{model}</code>
                      <ChevronDown className="size-3 shrink-0 opacity-70" />
                    </button>
                  </ModelPicker>
                  <CopyButton text={model} label="复制模型 ID" />
                </>
              ) : (
                <span className={cn(slot, "text-xs text-muted-foreground")}>
                  {e.pick === "decide" ? "还没有决策模型，先在" : "还没有模型，先在"}
                  <Link to="/providers" className={link}>供应商页</Link>
                  {e.pick === "decide" ? "添加提供 Jev、Clef 的供应商" : "添加供应商"}
                </span>
              )}
            </Line>
          </Row>
          {/* an example needs a key in it: with none, the key's row says
              where to add one and no example is shown */}
          {key && (
            <Row label="示例" hint={shown === "shell" ? "写进 shell 或工具的设置，工具就改连 magpie，而不是直连供应商" : undefined}>
              <div className="flex flex-col gap-2">
                <div className="flex flex-wrap items-center gap-2">
                  <Segmented<Lang>
                    label="示例语言"
                    value={shown}
                    onChange={(v) => {
                      setLang(v);
                      kept.set("magpie.lang", v);
                    }}
                    items={langs}
                  />
                  {(shown === "shell" || shown === "curl") && (
                    <Segmented<Shell>
                      label="示例在哪里运行"
                      value={shell}
                      onChange={(v) => {
                        setShell(v);
                        kept.set("magpie.snipOS", v);
                      }}
                      items={shells}
                    />
                  )}
                </div>
                <CodeBlock code={example} copyText={exampleToCopy} lang={shown === "node" ? "js" : shown === "python" ? "python" : "shell"} copyLabel="复制示例" muted={!ready} />
              </div>
            </Row>
          )}
        </div>
      </List>
    </section>
  );
}
