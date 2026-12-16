import { useState } from "react";
import { ChevronDown, X } from "lucide-react";
import { post } from "@/api/client";
import type { Provider } from "@/api/providers.api";
import { Segmented } from "@/components/segmented";
import { DropdownMenu, DropdownMenuContent, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { cn } from "cn";
import { several, type Draft, type EditorProvider, type ProxyMode } from "./draft";
import { ActionButton, AdvHead, EdInput, EdTextarea, Field, Fold, Pill, TextButton, Tick } from "@/components/editor-dialog";
import { routings } from "@/constants/routings";

type Set = (d: Partial<Draft>) => void;

// SizesField is a size by model, typed or picked from the usual ones
function SizesField({ name, value, placeholder, picks, set }: { name: string; value: string; placeholder: string; picks: string[]; set: (v: string) => void }) {
  return (
    <div className="flex flex-col gap-1.5">
      <EdInput data-field={name} value={value} placeholder={placeholder} onChange={(e) => set(e.target.value)} />
      <div className="flex flex-wrap gap-1">
        {picks.map((x) => <Pill key={x} onClick={() => set(x.toLowerCase())}>{x}</Pill>)}
      </div>
    </div>
  );
}

const whole = (name: string, value: string, placeholder: string, set: (v: string) => void, { wide, disabled }: { wide?: boolean; disabled?: boolean } = {}) => (
  <EdInput data-field={name} type="text" inputMode="numeric" className={cn(!wide && "max-w-[96px]", "disabled:text-muted-foreground")} value={value} placeholder={placeholder} onChange={(e) => set(e.target.value)} disabled={disabled} />
);

// FallbackField is where requests go when this provider can't take them,
// in order: other providers' models and routing groups
function FallbackField({ p, all, list, set }: { p: Provider; all: Provider[]; list: string[]; set: (v: string[]) => void }) {
  const [typed, setTyped] = useState("");
  const options = all.filter((x) => x.id !== p.id).flatMap((x) => x.models.filter((m) => m.on).map((m) => `${x.id}/${m.id}`));
  const add = (v: string) => {
    const s = v.trim();
    if (s && !list.includes(s)) set([...list, s]);
    setTyped("");
  };
  return (
    <div className="flex flex-col gap-1">
      {list.length > 0 && (
        <div className="divide-y divide-hairline overflow-hidden rounded-lg border bg-card">
          {list.map((x, i) => (
            <div key={x} className="flex h-7 items-center gap-2 pr-1 pl-2.5 text-xs">
              <span className="w-4 text-right text-[11px] text-muted-foreground tabular-nums">{i + 1}</span>
              <span className="min-w-0 flex-1 truncate font-mono text-[11.5px]">{x}</span>
              <button type="button" aria-label={`移除 ${x}`} title="移除" onClick={() => set(list.filter((y) => y !== x))} className="inline-flex size-5 cursor-pointer items-center justify-center rounded-md text-muted-foreground hover:bg-foreground/[.06] hover:text-foreground">
                <X className="size-3" />
              </button>
            </div>
          ))}
        </div>
      )}
      <EdInput list={`fallback-${p.id}`} value={typed} placeholder="添加模型或路由组：筛选，或输入模型 ID…" onChange={(e) => setTyped(e.target.value)} onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); add(typed); } }} onBlur={() => options.includes(typed) && add(typed)} />
      <datalist id={`fallback-${p.id}`}>{options.map((o) => <option key={o} value={o} />)}</datalist>
    </div>
  );
}

function HeadersField({ rows, set }: { rows: [string, string][]; set: (v: [string, string][]) => void }) {
  const put = (i: number, at: 0 | 1, v: string) => set(rows.map((r, j) => (j === i ? (at ? [r[0], v] : [v, r[1]]) : r)));
  return (
    <div className="flex flex-col gap-1.5">
      {rows.map(([k, v], i) => (
        <div key={i} className="flex gap-1.5">
          <EdInput className="flex-1" value={k} placeholder="请求头名称" onChange={(e) => put(i, 0, e.target.value)} />
          <EdInput className="flex-[1.4]" value={v} placeholder="值" onChange={(e) => put(i, 1, e.target.value)} />
          <TextButton tone="danger" title="删除请求头" aria-label="删除请求头" onClick={() => set(rows.filter((_, j) => j !== i))}>×</TextButton>
        </div>
      ))}
      {/* on a field's line, level with the label */}
      <div className="flex min-h-[27px] items-center"><TextButton onClick={() => set([...rows, ["", ""]])}>＋ 添加请求头</TextButton></div>
    </div>
  );
}

const proxyHints: Record<ProxyMode, string> = {
  "": "跟随设置里的代理",
  direct: "发往它的请求直连，不走设置里的代理",
  custom: "发往它的请求走这个代理：http://、https:// 或 socks5://",
  saved: "发往它的请求走这个已保存的代理，在设置中维护",
};

function BalanceCheck({ p, draft }: { p: Provider; draft: Draft }) {
  const [res, setRes] = useState<{ text: string; tone: "ok" | "bad" | "" } | null>(null);
  const [busy, setBusy] = useState(false);
  const check = async () => {
    setBusy(true);
    setRes({ text: "…", tone: "" });
    const body: Record<string, unknown> = { id: p.id, balanceURL: draft.balanceURL.trim(), balancePath: draft.balancePath.trim(), balanceMethod: draft.balanceMethod, headers: Object.fromEntries(draft.headers.filter(([k]) => k.trim())) };
    if (draft.balanceToken) body.balanceToken = draft.balanceToken;
    try {
      const r = await post<{ ok?: boolean; amount?: string; error?: string; looked?: boolean }>("provider/balance", body);
      setRes(r.error ? { text: r.error, tone: "bad" } : r.ok ? { text: r.amount ? `余额 ${r.amount}` : "", tone: "ok" } : { text: r.looked ? "在 /v1/usage 和 /api/usage/token 都没有查到余额" : "没有余额查询地址", tone: "" });
    } catch (e) {
      setRes({ text: e instanceof Error ? e.message : String(e), tone: "bad" });
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <ActionButton busy={busy} onClick={check} title="按表单当前的填写立即查询一次余额">查询余额</ActionButton>
      {res && <span className={cn("self-center truncate text-[11.5px]", res.tone === "ok" && "text-success", res.tone === "bad" && "text-destructive", !res.tone && "text-muted-foreground")} title={res.text}>{res.text}</span>}
    </>
  );
}

// the fields under Advanced, whose fault opens it
export const advancedFields = ["extra-body", "reply-headers", "pass-headers", "contexts", "outputs", "compacts", "max-images", "proxy", "concurrency", "max-accounts", "queueLimit", "queueWait", "firstToken", "maxRPM", "maxSessions", "price-rate", "top-up-rate"];

// takesBalanceQuery: its editor has the Balance URL and field, a custom provider's or a relay's or partner's preset
export const takesBalanceQuery = (p: EditorProvider, custom: boolean) => custom || !!p.balanceQuery;

// advancedSet: Advanced opens on a provider that has any of it set
export const advancedSet = (d: Draft, balance: boolean) =>
  !!(d.routing || d.passErrors || d.streamOff || d.socket || d.fallback.length || d.contexts || d.outputs || d.compacts || d.maxImages || d.concurrency || d.maxAccounts || d.maxRPM || d.maxSessions || d.queueLimit || d.queueWait || d.firstToken || d.priceRate || d.topUpRate || d.proxyMode || d.unredacted || !d.passUserAgent || d.headers.length || d.extraBody || d.replyHeaders || d.passHeaders || d.countFree || d.billing || d.limitRestOff || d.limitRestCap || d.retryInPlaceOff || d.addresses || d.resolve || (balance && d.balanceURL));

// endpointsSet: More endpoints opens on a provider that has any of it set
export const endpointsSet = (d: Draft) => !!(d.modelsURL || d.mediaURL || d.mediaAPI || d.catalog || (["chat", "responses", "anthropic", "gemini", "decide"] as const).filter((k) => d[k]).length > 1);

// AdvancedSection is Advanced: the rows few change, folded under the form
export function AdvancedSection({ p, all, draft, set, custom, open, onOpenChange }: { p: EditorProvider; all: Provider[]; draft: Draft; set: Set; custom: boolean; open: boolean; onOpenChange: (o: boolean) => void }) {
  const errors = draft.passErrors ? "pass" : "";
  const restChoices = [
    { value: "0", label: "按供应商" }, { value: "5", label: "5 分钟" },
    { value: "30", label: "30 分钟" }, { value: "120", label: "2 小时" },
  ];
  if (p.limitRestCap && !restChoices.some((choice) => Number(choice.value) === p.limitRestCap)) {
    restChoices.push({ value: String(p.limitRestCap), label: `${p.limitRestCap} 分钟` });
  }
  return (
    <Fold label="高级" open={open} onOpenChange={onOpenChange}>
      <AdvHead>路由</AdvHead>
      {several(p) && (
        <Field label="轮换方式" hint={routings.find((r) => r.id === draft.routing)?.note}>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button type="button" className="inline-flex h-[26px] cursor-pointer items-center gap-1.5 rounded-full border border-border bg-surface-2 px-2.5 text-xs text-foreground outline-none hover:border-border-strong focus-visible:border-primary">
                {routings.find((r) => r.id === draft.routing)?.name ?? draft.routing}
                <ChevronDown className="size-[11px] text-muted-foreground" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="w-[340px]">
              <DropdownMenuRadioGroup value={draft.routing} onValueChange={(v) => set({ routing: v })}>
                {routings.map((r) => (
                  <DropdownMenuRadioItem key={r.id || "quota"} value={r.id} className="flex-col items-start gap-0.5">
                    <span>{r.name}</span>
                    <span className="line-clamp-2 text-[11px] leading-snug text-muted-foreground">{r.note}</span>
                  </DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenu>
        </Field>
      )}
      {(p.takesPassErrors ?? custom) && (
        <Field label="错误">
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button type="button" className="inline-flex h-[26px] cursor-pointer items-center gap-1.5 rounded-full border border-border bg-surface-2 px-2.5 text-xs text-foreground outline-none hover:border-border-strong focus-visible:border-primary">
                {draft.passErrors ? "原样转发" : "由 magpie 处理"}
                <ChevronDown className="size-[11px] text-muted-foreground" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start">
              <DropdownMenuRadioGroup value={errors} onValueChange={(v) => set({ passErrors: v === "pass" })}>
                <DropdownMenuRadioItem value="">由 magpie 处理</DropdownMenuRadioItem>
                <DropdownMenuRadioItem value="pass">原样转发</DropdownMenuRadioItem>
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenu>
        </Field>
      )}
      <Field label="流式输出" hint="关闭后：每条回复整条请求，由 magpie 流式发给智能体。适合流式请求会卡住的中转。">
        <Tick checked={!draft.streamOff} onChange={(v) => set({ streamOff: !v })}>让服务商流式返回回复</Tick>
      </Field>
      {(p.takesSocket || (custom && !!draft.responses.trim())) && (
        <Field label="Responses WebSocket" hint="默认仅 ChatGPT 和 OpenAI 官方 HTTPS 端点尝试 WebSocket。自动会在握手失败后暂用 HTTP，每次尝试则不记住握手失败。关闭流式输出时使用 HTTP。">
          <Segmented<Draft["socket"]> label="Responses WebSocket" value={draft.socket} onChange={(socket) => set({ socket })} items={[
            { value: "", label: "默认" }, { value: "auto", label: "自动" }, { value: "on", label: "每次尝试" }, { value: "off", label: "仅 HTTP" },
          ]} />
        </Field>
      )}
      <Field label="备用" hint={`${p.name} 额度用完、限流或不可用时，请求按从上到下的顺序改发给这些模型。仅在回复开始前切换，之后 ${p.name} 暂停使用一分钟。`}>
        <FallbackField p={p} all={all} list={draft.fallback} set={(v) => set({ fallback: v })} />
      </Field>

      <Field label="原地重试" hint="临时限流、繁忙或连接中断时，可以再次请求同一个密钥或账号。关闭后仍可切换到其他账号或路由组成员">
        <Tick checked={!draft.retryInPlaceOff} onChange={(v) => set({ retryInPlaceOff: !v })}>允许原地重试</Tick>
      </Field>

      <AdvHead>模型</AdvHead>
      <Field label="上下文窗口" hint="模型可接受的上下文长度，会告知 Agent；留空则按厂商和 models.dev">
        <SizesField name="contexts" value={draft.contexts} placeholder="如 128k · 或 gpt-6=1m，逗号分隔" picks={["128K", "200K", "256K", "400K", "512K", "1M"]} set={(v) => set({ contexts: v })} />
      </Field>
      <Field label="最大输出" hint="单次回复的最大 token 数，作为 max tokens 告知 Agent，Agent 没给时也作为 max_tokens 发给 Anthropic 的 API；留空则按厂商和 models.dev">
        <SizesField name="outputs" value={draft.outputs} placeholder="如 32k · 或 gpt-6=128k，逗号分隔" picks={["8K", "16K", "32K", "64K", "128K"]} set={(v) => set({ outputs: v })} />
      </Field>
      <Field label="每次请求的图片数" hint="一次请求最多带的图片数：先去掉最早的，保留最新一条消息里的；留空则由服务商决定">
        <EdInput data-field="max-images" value={draft.maxImages} placeholder="例如 8 · 或 gemini-3-flash=10，逗号分隔" onChange={(e) => set({ maxImages: e.target.value })} />
      </Field>
      <Field label="压缩阈值" hint="Codex、Claude Code 和 Grok Build 在这些模型上压缩长对话的位置；留空按「设置」里的「长对话」，大于等于模型窗口则用完整窗口">
        <SizesField name="compacts" value={draft.compacts} placeholder="如 500k · 或 deepseek-v4-flash=272k，逗号分隔" picks={["128K", "200K", "272K", "500K", "1M"]} set={(v) => set({ compacts: v })} />
      </Field>

      <AdvHead>限额与费用</AdvHead>
      <Field label="同时请求数" hint="每个密钥或账号同时处理的对话数。启用不排队后，对话、嵌入、重排序与音频请求共用此上限。0 为不限制">{whole("concurrency", draft.concurrency, "不限制", (v) => set({ concurrency: v }))}</Field>
      <Field label="同时使用的账号数" hint="同时接请求的账号或 Key 数量，按列表顺序取前几个；其中一个额度用完或失败时，由下一个接替。0 为不限制">{whole("max-accounts", draft.maxAccounts, "不限制", (v) => set({ maxAccounts: v }), { wide: true })}</Field>
      <Field label="每分钟请求数" hint="每个密钥或账号在任意一分钟内最多发出的请求数，重试也计入；超出的请求等待空位，最多等 2 分钟。0 或留空为不限制">{whole("maxRPM", draft.maxRPM, "不限制", (v) => set({ maxRPM: v }), { wide: true })}</Field>
      <Field label="同时会话数" hint="每个密钥或账号同时服务的会话数；超出时新会话交给下一个账号，都满时被拒绝。会话空闲 30 分钟后结束。0 或留空为不限制">{whole("maxSessions", draft.maxSessions, "不限制", (v) => set({ maxSessions: v }), { wide: true })}</Field>
      <Field label="排队上限" hint="每个 Key 或账号最多可排队的请求数，0 或留空为不限">
        <div className="flex items-center gap-2.5">
          {whole("queueLimit", draft.queueLimit, "不限", (v) => set({ queueLimit: v }), { disabled: draft.noQueue })}
          <Tick className="shrink-0 whitespace-nowrap" checked={draft.noQueue} onChange={(noQueue) => set({ noQueue })} title="达到并发上限时立即尝试当前路由的下一个候选，都忙则返回 429">不排队</Tick>
        </div>
      </Field>
      <Field label="排队等待" hint="请求等待空位的最长秒数，超时即被拒绝。0 或留空为一直等">{whole("queueWait", draft.queueWait, "一直等", (v) => set({ queueWait: v }), { disabled: draft.noQueue })}</Field>
      <Field label="迟迟不出字" hint="流式回复最多可等多少秒开始出字，超时就换下一个 Key、账号或分组成员；最后一个会重问一次，之后一直等。留空则跟随分组">{whole("firstToken", draft.firstToken, "默认", (v) => set({ firstToken: v }))}</Field>
      <Field label="价格倍率" hint="费用按官方价格乘以此倍率计算，同中转站计费方式，例如 0.8 或 1.5；你为某个模型单独设置的价格保持不变">
        <EdInput data-field="price-rate" inputMode="decimal" className="max-w-[160px]" value={draft.priceRate} placeholder="1，即官方价格" onChange={(e) => set({ priceRate: e.target.value })} />
      </Field>
      <Field label="充值折扣" hint="中转站一美元额度你实际花了多少，比如 ¥7 买 $100 就填 0.07。每个 key 的分组倍率从中转站读取，调用按两者相乘计费">
        <EdInput data-field="top-up-rate" inputMode="decimal" className="max-w-[160px]" value={draft.topUpRate} placeholder="0.07" onChange={(e) => set({ topUpRate: e.target.value })} />
      </Field>
      <Field label="对我免费" hint="适用于免费额度，比如每日免费额度：「免费优先」会先用它的模型，再用付费的；「最便宜优先」把它们算作不花钱。价格和用量统计的费用保持原样。">
        <Tick checked={draft.countFree} onChange={(v) => set({ countFree: v })}>把它的模型算作免费</Tick>
      </Field>
      <Field label="计费方式">
        <Segmented label="计费方式" value={draft.billing} onChange={(v) => set({ billing: v })} items={[{ value: "", label: "自动" }, { value: "plan", label: "套餐" }, { value: "payg", label: "按量付费" }]} />
      </Field>
      {takesBalanceQuery(p, custom) && (
        <>
          <Field label="余额查询地址" hint="查询 Key 余额的接口，像对话请求一样带 Key 请求；地址或请求头中的 {key} 替换为各 Key 自身的值，用于 Key 放在 URL 中的接口（…?key={key}）；结果显示在用量页">
            <div className="flex gap-1.5">
              <Segmented label="余额查询的请求方法" value={draft.balanceMethod || "GET"} onChange={(v) => set({ balanceMethod: v === "GET" ? "" : v })} items={[{ value: "GET", label: "GET" }, { value: "POST", label: "POST" }]} />
              <EdInput type="url" inputMode="url" value={draft.balanceURL} placeholder="https://…/api/usage/token" onChange={(e) => set({ balanceURL: e.target.value })} />
            </div>
          </Field>
          <Field label="余额字段" hint="金额在返回 JSON 中的位置，例如 data.balance；可用 + - * / 和括号计算，例如 data.total / 500000；前加 $ 显示币种符号，后加 % 显示为百分比和进度条；多个金额用 ; 分隔">
            <div className="flex flex-wrap gap-1.5">
              <EdInput className="w-auto flex-1" value={draft.balancePath} placeholder="data.balance" onChange={(e) => set({ balancePath: e.target.value })} />
              <BalanceCheck p={p} draft={draft} />
            </div>
          </Field>
        </>
      )}
      <Field label="账户余额" hint="留空即可查这个 Key 自己的余额：大多数中转站在上面的余额查询地址里就能查到（sub2api 中转站是 …/v1/usage，new-api 中转站是 …/api/usage/token）。只有要查整个账户的余额时才填：new-api 中转站填「系统访问令牌」，sub2api 面板填登录令牌（JWT，会以 Bearer 发送）；不作他用。">
        <EdInput type="password" value={draft.balanceToken} placeholder={p.balanceToken?.set ? "已保存 · 粘贴新的令牌以替换" : "可选 · 账户的系统访问令牌"} onChange={(e) => set({ balanceToken: e.target.value })} />
      </Field>

      <AdvHead>连接</AdvHead>
      <Field label="请求头" hint="发给供应商的额外 HTTP 请求头，在鉴权后应用，用于需要私有鉴权方案的网关。值里的 ${sessionId} 是会话的 ID；${threadId} 是线程的 ID（智能体单独给出时，如 Codex），否则与会话 ID 相同。">
        <HeadersField rows={draft.headers} set={(v) => set({ headers: v })} />
      </Field>
      <Field label="额外请求体" hint={'加进发往供应商的每个请求体里的 JSON 字段。请求里已有的字段会保留；写成 "!name" 则替换它。${sessionId} 是会话的 ID；${threadId} 是线程的 ID（智能体单独给出时，如 Codex），否则与会话 ID 相同。'}>
        <EdTextarea data-field="extra-body" rows={3} value={draft.extraBody} placeholder={'{\n  "prompt_cache_key": "${sessionId}"\n}'} onChange={(e) => set({ extraBody: e.target.value })} />
      </Field>
      <Field label="透传响应头" hint="供应商响应中要透传给 agent 的响应头，用逗号分隔，不区分大小写。请求 ID（X-Request-Id、Request-Id、X-OneAPI-Request-ID）总会透传；Cookie、CORS 和响应体自身的头永不透传。">
        <EdInput data-field="reply-headers" value={draft.replyHeaders} placeholder="X-Trace-Id, X-Foo" onChange={(e) => set({ replyHeaders: e.target.value })} />
      </Field>
      <Field label="透传请求头" hint="agent 请求中要按原值透传给供应商的请求头，用逗号分隔，不区分大小写。与上方「请求头」同名时，以 agent 发来的值为准。密钥、Cookie 和连接自身的头永不透传。">
        <EdInput data-field="pass-headers" value={draft.passHeaders} placeholder="X-Tenant-Id" onChange={(e) => set({ passHeaders: e.target.value })} />
      </Field>
      <Field label="代理" keep hint={proxyHints[draft.proxyMode]}>
        <div className="flex gap-1.5">
          <Segmented<ProxyMode> label="代理" value={draft.proxyMode === "saved" ? "saved" : draft.proxyMode} onChange={(v) => set({ proxyMode: v })} items={[{ value: "", label: "全局代理" }, { value: "direct", label: "直连" }, { value: "custom", label: "自定义" }, ...(draft.proxyMode === "saved" ? [{ value: "saved" as const, label: "已保存" }] : [])]} />
          {draft.proxyMode === "custom" && <EdInput data-field="proxy" autoFocus value={draft.proxyURL} placeholder="http://127.0.0.1:7890" onChange={(e) => set({ proxyURL: e.target.value })} />}
        </div>
      </Field>
      <Field label="User-Agent" hint="关闭时，每个请求都以 magpie 的身份发送。上面请求头里设置的 User-Agent 始终优先。">
        <Tick checked={draft.passUserAgent} onChange={(v) => set({ passUserAgent: v })}>发送 Agent 自己的 User-Agent</Tick>
      </Field>
      <Field label="脱敏" hint="给运行在这台电脑或局域网里的模型：密钥、个人信息和你设的脱敏词按原样发给它。如果它是本地的中转或代理、会把请求转给供应商，请保持关闭。">
        <Tick checked={draft.unredacted} onChange={(v) => set({ unredacted: v })}>请求不脱敏</Tick>
      </Field>
      {(p.takesAddresses ?? custom) && (
        <Field label="其他地址" hint="备用 API 地址，每行一个。一个地址连不上时，自动尝试下一个；服务器返回的错误不会换地址重发。">
          <EdTextarea rows={2} value={draft.addresses} placeholder="https://backup.example.com/v1" onChange={(e) => set({ addresses: e.target.value })} />
        </Field>
      )}
      {(p.takesResolve ?? custom) && (
        <Field label="连接到" hint="指定主机的连接去向，类似 curl --resolve：URL 里的域名仍用于 TLS 和 Host。按顺序尝试；都连不上则照常直连。经过代理时不生效。">
          <EdTextarea rows={2} value={draft.resolve} placeholder="api.example.com = dns:gateway.corp, 10.0.0.1" onChange={(e) => set({ resolve: e.target.value })} />
        </Field>
      )}
      {(p.takesLimitRestOff ?? custom) && (
        <Field label="暂停" hint="关闭后：429 或额度用完的拒绝不会让它暂停，下一个请求照常发给它。">
          <Tick checked={!draft.limitRestOff} onChange={(v) => set({ limitRestOff: !v })}>额度用完或被限流时暂停它</Tick>
        </Field>
      )}
      {!draft.limitRestOff && (
        <Field label="限流暂停上限" hint="密钥或账号在额度用完、余额不足或被限流后，最多暂停多久。按供应商时，优先采用供应商给出的恢复时间">
          <Segmented label="限流暂停上限" value={String(draft.limitRestCap)} onChange={(v) => set({ limitRestCap: Number(v) })} items={restChoices} />
        </Field>
      )}
    </Fold>
  );
}

// EndpointsSection is More endpoints: the other APIs' URLs, where the
// models are listed, the picture and video API, and the catalog
export function EndpointsSection({ draft, set, custom, open, onOpenChange }: { draft: Draft; set: Set; custom: boolean; open: boolean; onOpenChange: (o: boolean) => void }) {
  const others = ([
    ["anthropic", "Anthropic 地址", "https://…", "如果供应商也提供 Anthropic messages"],
    ["responses", "Responses 地址", "https://…/v1", "如果供应商提供 OpenAI Responses API（Codex 原生使用）"],
    ["gemini", "Gemini 地址", "https://…/v1beta", "如果供应商提供 Google 的 Gemini API（generateContent）"],
    ["decide", "System One 地址", "https://…/v1", "如果供应商也提供决策 API（其下的 POST …/systemone）；在“模型设置”里设为 System One 的模型会在这里调用"],
    ["chat", "OpenAI 地址", "https://…/v1", "如果供应商也提供 OpenAI chat completions"],
  ] as const).filter(([k]) => custom && k !== ({ openai: "chat", responses: "responses", anthropic: "anthropic", gemini: "gemini", decide: "decide" } as const)[draft.api]);
  return (
    <Fold label="更多端点" open={open} onOpenChange={onOpenChange}>
      {others.map(([k, label, ph, hint]) => (
        <Field key={k} label={label} hint={hint}>
          <EdInput type="url" inputMode="url" value={draft[k]} placeholder={ph} onChange={(e) => set({ [k]: e.target.value })} />
        </Field>
      ))}
      {custom && (
        <Field label="模型列表地址" hint="供应商的模型列表接口，不在基础地址下时填写；请求时会带上 Key">
          <EdInput type="url" inputMode="url" value={draft.modelsURL} placeholder="https://…/v1/models" onChange={(e) => set({ modelsURL: e.target.value })} />
        </Field>
      )}
      <Field label="图片和视频地址" hint="服务商的图片和视频接口不在 API 地址下时填写，并选它用的格式">
        <div className="flex gap-1.5">
          <Segmented label="图片和视频接口的格式" value={draft.mediaAPI} onChange={(v) => set({ mediaAPI: v })} items={[{ value: "", label: "自动" }, { value: "openai", label: "OpenAI" }, { value: "ark", label: "火山方舟" }]} />
          <EdInput type="url" inputMode="url" value={draft.mediaURL} placeholder="https://…/v3" onChange={(e) => set({ mediaURL: e.target.value })} />
        </div>
      </Field>
      <Field label="目录" hint="模型的显示名称、推理等级与官方价格；网关提供多家厂商的模型时全部列出，先匹配者优先">
        <EdInput value={draft.catalog} placeholder="models.dev 上的 ID，例如 openai, deepseek" onChange={(e) => set({ catalog: e.target.value })} />
      </Field>
    </Fold>
  );
}
