import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "react-router";
import { ChevronDown, ChevronRight } from "lucide-react";
import { changeGatewayKey, type GatewayKey } from "@/api/caller-keys.api";
import { CopyButton } from "@/components/copy-button";
import { List } from "@/components/list";
import { ModelPicker } from "@/components/model-picker";
import { Segmented } from "@/components/segmented";
import { SettingRow } from "@/components/settings-form";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { cn } from "cn";
import type { GatewayModel } from "./gateway-models";
import { flavors, langs, snippet, type Flavor, type FlavorID, type Lang } from "./snippets";

// the choices made here, kept per browser
const kept = {
  get: (k: string, or: string) => {
    try {
      return localStorage.getItem(k) ?? or;
    } catch {
      return or;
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
// slot holds a row's text at its controls' height (a select, a copy
// button), so a row is as tall whichever of them it shows
const slot = "flex h-6 items-center pointer-coarse:h-11";

// ConnectSection is how a client connects: the API it speaks, the base
// URL, the gateway key it sends, a model, and, once there is a key to put
// in it, a first request to copy.
// It is set up once and seldom read again, so it folds away under its
// heading, the base URL kept beside it.
export function ConnectSection({ url, models, model, onModel, keys }: { url: string; models: GatewayModel[]; model: string; onModel: (id: string) => void; keys: GatewayKey[] }) {
  const [folded, setFolded] = useState(() => kept.get("magpie.gwConnectFolded", "1") !== "0");
  const [flavor, setFlavor] = useState<FlavorID>(() => {
    const v = kept.get("magpie.flavor", "openai");
    return v in flavors ? (v as FlavorID) : "openai";
  });
  const [lang, setLang] = useState<Lang>(() => (kept.get("magpie.lang", "shell") as Lang) || "shell");
  const on = keys.filter((k) => !k.off);
  const [keyID, setKeyID] = useState("");
  const key = on.find((k) => k.id === keyID) ?? on[0];
  const secret = useQuery({
    queryKey: ["caller-key-secret", key?.id],
    queryFn: () => changeGatewayKey("copy-key", { key: key!.id }).then((st) => st.secret ?? ""),
    enabled: !folded && !!key,
    staleTime: Infinity,
  });
  const f: Flavor = flavors[flavor];
  const base = url ? f.base(url) : "";
  const shownModel = model || models[0]?.id || "provider/model";
  const example = secret.isPending ? "正在读取网关密钥…" : snippet(f, lang, base, shownModel, secret.data ?? "");
  const ready = !!key && !!secret.data;
  const fold = () => {
    setFolded(!folded);
    kept.set("magpie.gwConnectFolded", folded ? "0" : "1");
  };
  return (
    <section className="flex flex-col gap-1.5">
      <div className="flex min-h-6 items-center gap-2 px-0.5">
        <button type="button" className="flex cursor-pointer items-center gap-1 text-2xs font-semibold tracking-[.05em] text-muted-foreground outline-none hover:text-foreground focus-visible:text-foreground" aria-expanded={!folded} title={folded ? "展开接入" : "收起接入"} onClick={fold}>
          接入
          {folded ? <ChevronRight className="size-3" /> : <ChevronDown className="size-3" />}
        </button>
        {folded && base && (
          <span className="ml-auto flex min-w-0 items-center gap-1">
            <code className={cn(code, "text-text-secondary")}>{base}</code>
            <CopyButton text={base} label="复制 API 地址" />
          </span>
        )}
      </div>
      {!folded && (
        <List>
          <SettingRow label="API" hint={f.note}>
            <Segmented<FlavorID>
              label="API"
              value={flavor}
              onChange={(v) => {
                setFlavor(v);
                kept.set("magpie.flavor", v);
              }}
              items={(Object.keys(flavors) as FlavorID[]).map((id) => ({ value: id, label: flavors[id].name }))}
            />
          </SettingRow>
          <SettingRow label="API 地址" hint={`填入 ${f.baseEnv}。`}>
            <code className={code}>{base || "—"}</code>
            {base && <CopyButton text={base} label="复制 API 地址" />}
          </SettingRow>
          <SettingRow label="网关密钥" hint={`选择填入 ${f.keyEnv} 的网关密钥，用量按密钥统计。`}>
            {on.length ? (
              <>
                <Select value={key?.id} onValueChange={setKeyID}>
                  <SelectTrigger aria-label="网关密钥" className="max-w-64"><SelectValue placeholder="选择网关密钥" /></SelectTrigger>
                  <SelectContent align="end">
                    {on.map((k) => <SelectItem key={k.id} value={k.id}>{k.name || "未命名"}</SelectItem>)}
                  </SelectContent>
                </Select>
                {ready && <CopyButton text={secret.data ?? ""} label="复制密钥" />}
              </>
            ) : (
              <span className={cn(slot, "text-xs text-muted-foreground")}>请先在<Link to="/keys" className="text-primary hover:underline">密钥页</Link>添加网关密钥</span>
            )}
          </SettingRow>
          <SettingRow label="模型" hint={f.media ? "图片和视频请求不写 model，网关用 MCP 页内置工具里选的模型。" : "格式为 provider/model，见下方列表。点击某个模型即可放入示例。"}>
            {f.media ? (
              <span className={cn(slot, "text-xs text-muted-foreground")}>
                <Link to="/mcp" className="text-primary hover:underline">MCP 页</Link>内置工具里选的{f.media}模型
              </span>
            ) : models.length ? (
              <ModelPicker models={models.map((m) => ({ id: m.id, name: m.name, providerName: m.providerName, provider: m.group ? "" : m.id.split("/")[0], icon: m.icon ?? "" }))} onPick={(m) => onModel(m.id)}>
                <button type="button" className="flex h-6 max-w-72 min-w-0 cursor-pointer items-center rounded-sm bg-pill px-2 outline-none hover:bg-pill-hover focus-visible:ring-1 focus-visible:ring-primary pointer-coarse:h-11" aria-label="模型" title={shownModel}>
                  <code className={code}>{shownModel}</code>
                  <ChevronDown className="ml-1 size-3 shrink-0 text-muted-foreground" />
                </button>
              </ModelPicker>
            ) : (
              <span className={cn(slot, "min-w-0")}><code className={code}>{shownModel}</code></span>
            )}
            {!f.media && <CopyButton text={shownModel} label="复制模型 ID" />}
          </SettingRow>
          {/* an example needs a key in it: with none, the key's row says
              where to add one and no example is shown */}
          {key && (
            <div className="flex flex-col gap-2 px-3.5 py-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-sm font-medium" title={lang === "shell" ? "将这些写入 shell（或工具设置），工具即改连 magpie，而非直连供应商。" : undefined}>示例</span>
                <Segmented<Lang>
                  label="示例语言"
                  size="sm"
                  value={lang}
                  onChange={(v) => {
                    setLang(v);
                    kept.set("magpie.lang", v);
                  }}
                  items={langs}
                />
              </div>
              <div className="relative">
                <pre className={cn("h-60 overflow-auto rounded-md bg-surface-2 px-3 py-2.5 pr-10 font-mono text-xs leading-[1.6] select-text", !ready && "text-muted-foreground")}>
                  <code>{example}</code>
                </pre>
                {/* the button's corner covers to the box's edge, so a line
                  scrolled under it does not show beside it */}
                {ready && (
                  <span className="absolute top-0 right-0 flex rounded-tr-md bg-surface-2 p-1.5">
                    <CopyButton text={example} label="复制代码片段" />
                  </span>
                )}
              </div>
            </div>
          )}
        </List>
      )}
    </section>
  );
}
