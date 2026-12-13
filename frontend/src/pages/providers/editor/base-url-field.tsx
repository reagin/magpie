import { useState } from "react";
import { Check, X } from "lucide-react";
import { post } from "@/api/client";
import { Segmented } from "@/components/segmented";
import { cn } from "cn";
import { apiField, apis, asTyped, type Api, type Draft, type UrlKey } from "./draft";
import { ActionButton, EdInput, Hint } from "@/components/editor-dialog";

// what Detect APIs and Each picked model said (provider/detect)
type Answer = { protocol: UrlKey; base?: string; ok: boolean; ms?: number; status?: number; error?: string; model?: string };
type Detected = { results: Answer[]; models?: { model: string; results: Answer[] }[] };

const protos: Record<string, [string, string]> = {
  chat: ["OpenAI", "Chat Completions — 大多数 Agent 使用"],
  responses: ["Responses", "OpenAI Responses — Codex 使用"],
  anthropic: ["Anthropic", "Anthropic Messages — Claude Code 使用"],
  gemini: ["Gemini", "Gemini generateContent — Gemini CLI 使用"],
  decide: ["System One", "System One 上的决策 API — 路由组在每轮开始时询问"],
};

export const took = (ms = 0) => ((ms = Math.round(ms) || 0) < 1000 ? `${ms} ms` : `${(ms / 1000).toFixed(ms < 10e3 ? 1 : 0)} s`);
export const said = (x: { status?: number; error?: string }) => (x.status ? `${x.status} · ${x.error ?? ""}` : (x.error ?? ""));

const DETECT_MAX = 30;

// BaseUrlField is a provider of the user's own's Base URL: the API it
// speaks, its URL, and asking each API whether it answers there
export function BaseUrlField({ id, draft, set, picked, keySet }: { id: string; draft: Draft; set: (d: Partial<Draft>) => void; picked: string[]; keySet: boolean }) {
  const field = apiField[draft.api];
  const [model, setModel] = useState("");
  const [busy, setBusy] = useState<"" | "go" | "each">("");
  const [out, setOut] = useState<{ say?: [string, "warn" | "err" | ""]; r?: Detected; each?: boolean; taken?: boolean } | null>(null);

  const showApi = (v: Api) => set({ api: v });

  // the APIs a detection found: URLs set, a 404/405 one cleared
  const use = (rs: Answer[]) => {
    const next: Partial<Draft> = {};
    for (const x of rs) {
      if (x.ok && x.base) next[x.protocol] = x.base;
      else if ((x.status === 404 || x.status === 405) && (draft[x.protocol] || "").trim().replace(/\/+$/, "") === x.base) next[x.protocol] = "";
    }
    const merged = { ...draft, ...next };
    const v = merged[apiField[draft.api]] ? draft.api : apis.map((a) => a.value).find((a) => merged[apiField[a]]);
    set({ ...next, api: v ?? draft.api });
  };

  const ask = async (which: "go" | "each", extra: Record<string, unknown>) => {
    const typedBase = draft[field].trim();
    if (!typedBase && !(draft.chat || draft.responses || draft.anthropic || draft.gemini).trim()) {
      setOut({ say: ["请先填写 Base URL", "warn"] });
      return null;
    }
    setBusy(which);
    setOut({ say: ["正在询问每种协议…", ""] });
    try {
      const body: Record<string, unknown> = { ...asTyped(draft), id, base: typedBase, ...extra };
      for (const k of ["chat", "responses", "anthropic", "gemini"]) if (body[k] === typedBase) body[k] = "";
      return await post<Detected>("provider/detect", body);
    } catch (e) {
      setOut({ say: [e instanceof Error ? e.message : String(e), "err"] });
      return null;
    } finally {
      setBusy("");
    }
  };

  const go = async () => {
    const m = model.trim();
    const r = await ask("go", m ? { model: m } : { model: "", picked: picked.slice(0, DETECT_MAX) });
    if (r) setOut({ r });
  };
  const each = async () => {
    if (draft.api === "decide") return setOut({ say: ["决策 API 只用一个模型询问：填好模型后点「检测协议」", "warn"] });
    if (!picked.length) return setOut({ say: ["请先选模型，或填一个模型后点「检测协议」", "warn"] });
    const r = await ask("each", { detectModels: picked.slice(0, DETECT_MAX) });
    if (r) setOut({ r, each: true });
  };

  const ok = out?.r?.results.filter((x) => x.ok) ?? [];
  const asked = out?.r?.results.filter((x) => x.base).map((x) => x.protocol) ?? [];
  const keyless = !draft.key.trim() && !keySet;

  return (
    <div className="flex flex-col gap-1.5">
      <Segmented label="协议" value={draft.api} onChange={showApi} items={apis.map((a) => ({ value: a.value, label: a.label, title: a.title }))} className="self-start" />
      <EdInput
        data-field="base-url"
        type="url"
        inputMode="url"
        value={draft[field]}
        placeholder={apis.find((a) => a.value === draft.api)?.placeholder}
        onChange={(e) => set({ [field]: e.target.value })}
        aria-label="Base URL"
      />
      <div className="flex flex-col gap-1.5">
        {/* what to try with first, then the two ways to try: the field
            reads as a field, its whole note on hover */}
        <div className="flex flex-wrap gap-2">
          <EdInput className="min-w-40 flex-1" value={model} onChange={(e) => setModel(e.target.value)} onKeyDown={(e) => e.key === "Enter" && (e.preventDefault(), go())} placeholder="试用的模型（可留空）" title="留空则从供应商的模型列表中挑选一个来试" aria-label="试用的模型" />
          <ActionButton busy={busy === "go"} onClick={go} title="向此地址的每种协议（OpenAI Chat Completions、Responses、Anthropic Messages、Gemini generateContent）发送最小的请求，看哪些有应答">检测协议</ActionButton>
          <ActionButton busy={busy === "each"} onClick={each} title={`用下方已选的每个模型检测每种协议，查看各模型支持的协议（最多 ${DETECT_MAX} 个，分批并发）`}>逐个检测已选模型</ActionButton>
        </div>
        {out?.say && <Hint className={cn("mt-0", out.say[1] === "warn" && "text-warning", out.say[1] === "err" && "text-destructive")}>{out.say[0]}</Hint>}
        {out?.r && (
          <div className="flex flex-col gap-1.5">
            <div className="divide-y divide-hairline overflow-hidden rounded-lg border bg-card">
              {out.r.results.map((x) => (
                <div key={x.protocol} className="flex h-8 items-center gap-2.5 px-2.5 text-xs">
                  <span className="w-[72px] shrink-0 text-text-secondary" title={protos[x.protocol]?.[1]}>{protos[x.protocol]?.[0] ?? x.protocol}</span>
                  <code className="min-w-0 flex-1 truncate font-mono text-[11px] text-muted-foreground">{x.base || "—"}</code>
                  <span className={cn("flex max-w-[45%] shrink-0 items-center gap-1 truncate", x.ok ? "text-success" : "text-destructive")} title={(x.model ? `模型 ${x.model}` : "") + (x.ok ? "" : `\n${said(x)}`)}>
                    {x.ok ? <Check className="size-2.5 shrink-0" strokeWidth={3} /> : <X className="size-2.5 shrink-0" strokeWidth={3} />}
                    <span className="truncate">{x.ok ? took(x.ms) : said(x)}</span>
                  </span>
                </div>
              ))}
            </div>
            {out.each && out.r.models && (
              <div className="grid gap-x-2 gap-y-1 rounded-lg border bg-card p-2.5 text-[11px]" style={{ gridTemplateColumns: `minmax(0,1.3fr) repeat(${asked.length}, minmax(0,1fr))` }}>
                <span className="font-medium text-muted-foreground">模型</span>
                {asked.map((a) => <span key={a} className="font-medium text-muted-foreground">{protos[a]?.[0] ?? a}</span>)}
                {out.r.models.map((md) => [
                  <code key={md.model} className="truncate font-mono" title={md.model}>{md.model}</code>,
                  ...asked.map((a) => {
                    const x = md.results.find((y) => y.protocol === a) ?? { ok: false, protocol: a };
                    return (
                      <span key={md.model + a} className={cn("flex min-w-0 items-center gap-1", x.ok ? "text-success" : "text-destructive")} title={`${md.model} · ${protos[a]?.[0] ?? a}\n${x.ok ? `${took(x.ms)} 内应答` : said(x)}`}>
                        {x.ok ? <Check className="size-2.5 shrink-0" strokeWidth={3} /> : <X className="size-2.5 shrink-0" strokeWidth={3} />}
                        <span className="truncate">{x.ok ? took(x.ms) : said(x)}</span>
                      </span>
                    );
                  }),
                ])}
              </div>
            )}
            <div className="flex flex-wrap gap-2">
              {ok.length ? (
                <ActionButton disabled={out.taken} title="设置有应答的协议的地址；在那里找不到的会被清空" onClick={() => { use(out.r!.results); setOut({ ...out, taken: true }); }}>
                  {out.taken ? "已采用 · 保存后生效" : "采用这些"}
                </ActionButton>
              ) : (
                <Hint className="mt-0">{keyless ? "都没有应答，也没有填 API 密钥：在「账号」里添加密钥后再检测" : "都没有应答：检查地址和密钥，或填一个供应商提供的模型"}</Hint>
              )}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
