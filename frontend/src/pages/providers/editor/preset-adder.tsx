import { useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { post } from "@/api/client";
import { providersKey, type Preset, type ProvidersState } from "@/api/providers.api";
import { MotionRoot } from "@/components/dialog-motion";
import { Segmented } from "@/components/segmented";
import { cn } from "cn";
import { ProviderIcon } from "@/components/provider-icon";
import { said, took } from "./base-url-field";
import { KeyInput, hostOf } from "./key-input";
import { ActionButton, EdInput, EditorShell, Field, TextButton } from "@/components/editor-dialog";

// the names magpie's presets give their regions and plans, in Chinese
const regionNames: Record<string, string> = {
  Global: "国际",
  China: "中国",
  Auto: "自动",
  "China Mainland": "中国大陆",
  Default: "默认",
  Direct: "直连",
  "Enterprise plan · Global": "企业版套餐 · 国际",
  "Pay as you go": "按量付费",
  "Pay as you go · China": "按量 · 中国",
  "Pay as you go · Global": "按量 · 国际",
  "Plan · China": "套餐 · 中国",
  "Plan · Europe": "套餐 · 欧洲",
  "Plan · Singapore": "套餐 · 新加坡",
  "Token Plan Enterprise": "Token Plan 企业版",
  "Token Plan Personal": "Token Plan 个人版",
  "Token Plan · Beijing": "Token Plan · 北京",
  "Workspace · Beijing": "业务空间 · 北京",
  "Workspace · Singapore": "业务空间 · 新加坡",
};
const regionName = (n: string) => regionNames[n] ?? n;

// the APIs a provider's endpoints speak, as its Endpoints row names them
const protos = [
  ["chat", "OpenAI", "Chat Completions — 多数 Agent"],
  ["responses", "Responses", "OpenAI Responses — Codex 使用"],
  ["anthropic", "Anthropic", "Anthropic Messages — Claude Code 使用"],
  ["gemini", "Gemini", "Gemini generateContent — Gemini CLI 使用"],
  ["decide", "System One", "System One 上的决策 API — 路由分组在一轮开始时询问它"],
] as const;
type Urls = Partial<Record<(typeof protos)[number][0], string>>;
type EndpointResult = { protocol: string; ok: boolean; ms: number; status?: number; error?: string; unserved?: boolean; queued?: string };

// Endpoints lists where a provider is reached, by the API each speaks
export function Endpoints({ urls, results }: { urls: Urls; results?: EndpointResult[] }) {
  const rows = protos.filter(([k]) => urls[k]);
  if (!rows.length) return null;
  return (
    <div className="grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-3 gap-y-1 py-1">
      {rows.map(([k, label, hint]) => {
        const result = results?.find((x) => x.protocol === k);
        const note = result && (result.unserved ? "此密钥不提供此协议" : result.queued || (result.ok ? `${took(result.ms)} 内响应` : said(result)));
        return (
          <div key={k} className="contents">
            <span className="text-xs text-muted-foreground" title={hint}>{label}</span>
            <div className="flex min-w-0 flex-wrap items-baseline gap-x-2">
              <code className="min-w-0 flex-1 truncate font-mono text-[12px] text-text-secondary" title={urls[k]}>{urls[k]}</code>
              {note && <span className={cn("max-w-full truncate text-xs", result.unserved ? "text-muted-foreground" : result.queued ? "text-warning" : result.ok ? "text-success" : "text-destructive")} title={note}>{note}</span>}
            </div>
          </div>
        );
      })}
    </div>
  );
}

type Say = { text: string; kind: "err" | "warn" };

type Props = {
  preset: Preset;
  // pair: a vendor's global and China presets, switched between here
  pair: Preset[] | null;
  keyText: string;
  setKeyText: (k: string) => void;
  onPreset: (id: string) => void;
  onClose: () => void;
  onAdded?: () => void;
};

// Adder adds a provider from one of magpie's presets: its key, and where
// it is reached when the vendor has more than one way in
function Adder({ preset: pr, pair, keyText, setKeyText, onPreset, onClose, onAdded }: Props) {
  const qc = useQueryClient();
  // the region or plan picked, for the preset it was picked at
  const [regionPick, setRegionPick] = useState<{ of: string; id: string } | null>(null);
  const region = pr.regions?.length ? (regionPick?.of === pr.id ? regionPick.id : pr.regions[0].id) : "";
  const r = pr.regions?.find((x) => x.id === region);
  const [endpoint, setEndpoint] = useState("");
  const [org, setOrg] = useState("");
  const [project, setProject] = useState("");
  const [say, setSay] = useState<Say | null>(null);
  const [testing, setTesting] = useState(false);
  const [tested, setTested] = useState<{ form: string; results: EndpointResult[] }>();
  const body = useRef<HTMLDivElement>(null);
  const dirty = !!(keyText || endpoint || org || project);

  const add = useMutation({
    mutationFn: (b: Record<string, unknown>) => post<ProvidersState>("provider/save", b),
    onSuccess: (st) => {
      qc.setQueryData(providersKey, st);
      toast.success(`已添加 ${pr.name}`);
      onClose();
      onAdded?.();
    },
    onError: (e) => setSay({ text: `添加失败：${e.message}`, kind: "err" }),
  });

  const fault = (field: string, text: string) => {
    const el = body.current?.querySelector<HTMLElement>(`[data-field="${field}"]`);
    el?.setAttribute("aria-invalid", "true");
    el?.focus();
    setSay({ text, kind: "warn" });
  };
  const typed = () => {
    if (!say) return;
    body.current?.querySelectorAll("[aria-invalid]").forEach((el) => el.removeAttribute("aria-invalid"));
    setSay(null);
  };

  const ep = endpoint.trim();
  const request = () => {
    const b: Record<string, unknown> = { id: pr.id, name: pr.name, preset: pr.id, key: keyText.trim(), new: true };
    // a region other than the preset's own: its endpoints go with it
    if (r && r.id !== pr.regions?.[0]?.id) Object.assign(b, { chat: r.chat ?? "", responses: r.responses ?? "", anthropic: r.anthropic ?? "", catalog: r.catalog ?? "" });
    if (ep) Object.assign(b, { chat: ep, responses: ep });
    if (pr.zhipuTeam) b.zhipuTeam = org.trim() ? { org: org.trim(), project: project.trim() } : {};
    return b;
  };
  const submit = () => {
    if (add.isPending) return;
    if (pr.endpoint && !ep) return fault("endpoint", pr.endpointNeeded ? "需要填写另一台 magpie 的地址" : "需要填写接口地址");
    setSay(null);
    add.mutate(request());
  };
  const test = async () => {
    if (testing) return;
    const b = request();
    const form = JSON.stringify(b);
    setSay(null);
    setTested(undefined);
    setTesting(true);
    try {
      const { results } = await post<{ results: EndpointResult[] }>("provider/test", b);
      setTested({ form, results });
      if (!results.length) setSay({ text: "没有可测试的端点", kind: "warn" });
    } catch (e) {
      setSay({ text: `测试端点失败：${e instanceof Error ? e.message : String(e)}`, kind: "err" });
    } finally {
      setTesting(false);
    }
  };

  const keysUrl = r?.keysUrl || pr.keysUrl;
  // the head's link to the vendor's site goes where the key field's own
  // link to its keys already leads, so one of them is enough
  const website = r?.website || pr.website || "";
  const site = keysUrl && !pr.noKey && hostOf(keysUrl) === hostOf(website) ? "" : website;
  const urls: Urls = pr.endpoint ? (ep ? { chat: ep, responses: ep } : {}) : (r ?? pr);

  return (
    <EditorShell
      icon={<ProviderIcon name={pr.icon || "generic"} className="size-5 shrink-0" />}
      title={pr.name}
      site={site}
      siteText={hostOf(site)}
      narrow
      dirty={dirty}
      discardName={pr.name}
      onClose={onClose}
      bodyRef={body}
      onBodyInput={typed}
      foot={(leave) => (
        <>
          <span role="status" className={cn("min-w-0 flex-1 truncate text-xs", say?.kind === "err" ? "text-destructive" : "text-warning")} title={say?.text}>
            {say?.text}
          </span>
          <TextButton onClick={() => leave(onClose)}>取消</TextButton>
          <TextButton tone="primary" aria-busy={add.isPending || undefined} onClick={submit} className="px-2.5">
            {add.isPending ? "添加中…" : "添加"}
          </TextButton>
        </>
      )}
    >
      {pair && (
        <Field label="区域">
          <Segmented<string>
            label="区域"
            value={pr.id}
            onChange={(id) => id !== pr.id && onPreset(id)}
            items={pair.map((x, i) => ({ value: x.id, label: i ? "中国" : "国际", title: x.added ? "已添加" : undefined }))}
          />
        </Field>
      )}
      {pr.endpoint && (
        <Field label="接口地址" hint={pr.endpointHint}>
          <EdInput data-field="endpoint" autoFocus className="font-mono text-[12px]" type="url" spellCheck={false} value={endpoint} placeholder={pr.endpoint} onChange={(e) => setEndpoint(e.target.value)} />
        </Field>
      )}
      {!pr.noKey && (
        <Field label="API 密钥">
          <KeyInput field="key" autoFocus={!pr.endpoint} value={keyText} onChange={setKeyText} placeholder={pr.keyHint ? "可不填：免费模型无需密钥" : "粘贴 API 密钥"}>
            {keysUrl && (
              <a href={keysUrl} target="_blank" rel="noreferrer" className="shrink-0 text-xs whitespace-nowrap text-primary outline-none hover:underline focus-visible:underline">
                获取密钥 ↗
              </a>
            )}
          </KeyInput>
        </Field>
      )}
      {pr.zhipuTeam && (
        <>
          <Field label="团队组织 ID">
            <EdInput value={org} placeholder="可选 · 仅团队套餐需要" onChange={(e) => setOrg(e.target.value)} />
          </Field>
          <Field label="团队项目 ID">
            <EdInput value={project} placeholder="可选 · 仅团队套餐需要" onChange={(e) => setProject(e.target.value)} />
          </Field>
        </>
      )}
      {pr.regions && pr.regions.length > 1 && (
        <Field label={pr.regionLabel === "Plan" ? "套餐" : "区域"} hint={pr.splitAccounts ? `按你的 ${pr.name} 账号所在区域选择` : `通过哪个入口访问 ${pr.name}`}>
          <Segmented<string> label={pr.regionLabel === "Plan" ? "套餐" : "区域"} value={region} onChange={(id) => setRegionPick({ of: pr.id, id })} items={pr.regions.map((x) => ({ value: x.id, label: regionName(x.name) }))} />
        </Field>
      )}
      {Object.values(urls).some(Boolean) && (
        <Field label="端点">
          <Endpoints urls={urls} results={tested?.form === JSON.stringify(request()) ? tested.results : undefined} />
          <ActionButton busy={testing} onClick={() => void test()}>测试端点</ActionButton>
        </Field>
      )}
    </EditorShell>
  );
}

// PresetAdder is the dialog a preset of the Add provider sheet opens; the
// key typed stays while a vendor's global and China presets are switched
export function PresetAdder({ preset, pair, onPreset, onClose, onAdded }: { preset: Preset | null; pair: Preset[] | null; onPreset: (id: string) => void; onClose: () => void; onAdded?: () => void }) {
  const [keyText, setKeyText] = useState("");
  const close = () => {
    setKeyText("");
    onClose();
  };
  return (
    <MotionRoot open={!!preset} onOpenChange={(o) => !o && close()}>
      {preset && <Adder key={pair ? pair[0].id : preset.id} preset={preset} pair={pair} keyText={keyText} setKeyText={setKeyText} onPreset={onPreset} onClose={close} onAdded={onAdded} />}
    </MotionRoot>
  );
}
