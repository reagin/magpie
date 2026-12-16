import { useRef, useState, type ComponentProps } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { KeyRound, Plus, X } from "lucide-react";
import { toast } from "sonner";
import { changeGatewayKey, gatewayKeysKey, limitsOf, type GatewayKey, type KeyUse } from "@/api/caller-keys.api";
import { MotionRoot } from "@/components/dialog-motion";
import { EdInput, EditorShell, Field, TextButton, Tick, edSelect } from "@/components/editor-dialog";
import { Tag } from "@/components/list";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { cn } from "cn";
import { formatMoney, formatPct, formatTokens } from "@/utils/format";
import { EndPicker } from "./end-picker";
import { blankLimit, draftOf, limitsFrom, periodChoices, type LimitDraft, type Period } from "./limit-draft";
import { shareOf } from "./key-facts";

// a key can have this many limits (access.MaxLimits)
const maxLimits = 5;
const at = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });

type Draft = { name: string; limits: LimitDraft[]; cacheReads: boolean; end: string; at: string; noQueue: boolean };

function draftOfKey(k?: GatewayKey): Draft {
  const ls = k ? limitsOf(k) : [];
  return {
    name: k?.name ?? "",
    limits: ls.map((l, i) => draftOf(l, i)),
    cacheReads: ls.some((l) => l.cacheReads),
    end: k?.expires ?? "",
    at: k?.maxConcurrency ? String(k.maxConcurrency) : "",
    noQueue: k?.noQueue ?? false,
  };
}

// UnitInput is a number typed with its unit inside the field, at its end
function UnitInput({ unit, className, ...props }: ComponentProps<"input"> & { unit: string }) {
  return (
    <span className={cn("relative flex min-w-0", className)}>
      <EdInput inputMode="decimal" className={cn("tabular-nums", unit.length > 2 ? "pr-11" : "pr-8")} {...props} />
      <span className="pointer-events-none absolute inset-y-0 right-[9px] flex items-center text-2xs text-text-faint">{unit}</span>
    </span>
  );
}

// Used is what a kept limit has used of its window, its share as a thin
// bar, when the window starts again, and starting it again now
function Used({ u, onReset }: { u: KeyUse; onReset: () => void }) {
  const share = Math.min(1, shareOf(u));
  const tone = u.spent || share >= 0.9 ? "bad" : share >= 0.7 ? "warn" : "";
  const parts = [
    u.costLimit ? `${formatMoney(u.cost, "USD")} / ${formatMoney(u.costLimit, "USD")}` : "",
    u.tokenLimit ? `${formatTokens(u.tokens)} / ${formatTokens(u.tokenLimit)} token` : "",
  ].filter(Boolean);
  // a total never starts again by itself (its reset is a century off)
  const resets = u.period === "total" ? "不会自动重置" : `${at.format(new Date(u.reset))} 重置`;
  return (
    <div className="flex min-h-[23px] min-w-0 items-center gap-2 pl-0.5 text-[11px] text-text-secondary">
      <span className="h-1 w-12 shrink-0 overflow-hidden rounded-full bg-foreground/[.07]" aria-hidden>
        <i className={cn("block h-full rounded-full", tone === "bad" ? "bg-destructive" : tone === "warn" ? "bg-warning" : "bg-chart-1")} style={{ width: `${share * 100}%` }} />
      </span>
      <span className={cn("shrink-0 tabular-nums", tone === "bad" ? "text-destructive" : tone === "warn" && "text-warning")}>{u.spent ? "已用完" : formatPct(share)}</span>
      <span className="min-w-0 truncate tabular-nums" title={`${parts.join(" · ")} · ${resets}`}>{parts.join(" · ")} · {resets}</span>
      <TextButton className="-my-1 ml-auto h-[21px]" onClick={onReset}>重置用量</TextButton>
    </div>
  );
}

// LimitsField is a key's limits in a list of their own, each its window
// and its caps, in US dollars and tokens: each holds the key on its own,
// and a request goes only while every one has something left. Its foot
// adds one, and says whether tokens count the cache's reads.
function LimitsField({ d, set, k, onReset }: { d: Draft; set: (c: Partial<Draft>) => void; k?: GatewayKey; onReset: (index: number) => void }) {
  const kept = k ? limitsOf(k) : [];
  const change = (i: number, c: Partial<LimitDraft>) => set({ limits: d.limits.map((l, j) => (j === i ? { ...l, ...c } : l)) });
  const hasTokens = d.limits.some((l) => l.tokens.trim());
  const more = d.limits.length < maxLimits;
  return (
    <div className="flex flex-col overflow-hidden rounded-[10px] border bg-card">
      {d.limits.map((l, i) => {
        const was = l.at !== undefined ? kept[l.at] : undefined;
        // what it has used shows while it counts in the window it was kept with
        const use = was && was.period === l.period && String(was.hours ?? was.days ?? "") === (l.period === "hours" || l.period === "days" ? l.n : "") ? k?.usedAll?.[l.at!] : undefined;
        const choices = l.period === "account" ? [{ value: "account" as Period, label: "随账号窗口" }] : periodChoices;
        return (
          <div key={i} className="flex flex-col gap-1 p-[5px] [&+&]:border-t [&+&]:border-hairline">
            <div className="flex flex-wrap items-center gap-1.5">
              <Select value={l.period} onValueChange={(v) => change(i, { period: v as Period, n: v === "hours" ? l.n || "5" : v === "days" ? l.n || "7" : "" })} disabled={l.period === "account"}>
                <SelectTrigger aria-label={`第 ${i + 1} 条限额的周期`} className={cn(edSelect, "w-[112px] shrink-0 hover:bg-card hover:text-foreground focus-visible:ring-0 data-[size=default]:h-[27px] pointer-coarse:data-[size=default]:h-[27px] [&_svg:not([class*='size-'])]:size-3.5 [&_svg]:text-muted-foreground [&_svg]:opacity-100")}><SelectValue /></SelectTrigger>
                <SelectContent>{choices.map((c) => <SelectItem key={c.value} value={c.value}>{c.label}</SelectItem>)}</SelectContent>
              </Select>
              {(l.period === "hours" || l.period === "days") && (
                <UnitInput data-field={`limit-${i}-n`} aria-label="周期长度" inputMode="numeric" unit={l.period === "hours" ? "小时" : "天"} className="w-[76px]" value={l.n} onChange={(e) => change(i, { n: e.target.value })} />
              )}
              <UnitInput data-field={`limit-${i}-cost`} aria-label="费用上限" unit="美元" placeholder="费用上限" className="min-w-[104px] flex-1" value={l.cost} onChange={(e) => change(i, { cost: e.target.value })} />
              <UnitInput data-field={`limit-${i}-tokens`} aria-label="Token 上限" unit="token" placeholder="Token 上限" className="min-w-[112px] flex-1" value={l.tokens} onChange={(e) => change(i, { tokens: e.target.value })} />
              <TextButton aria-label={`删除第 ${i + 1} 条限额`} title="删除这条限额" tone="danger" className="w-[27px] justify-center px-0" onClick={() => set({ limits: d.limits.filter((_, j) => j !== i) })}>
                <X className="size-3.5" />
              </TextButton>
            </div>
            {(l.rest.account || l.rest.models?.length) && (
              <div className="flex flex-wrap items-center gap-1 pl-0.5">
                {l.rest.account && <Tag className="h-4">随 {l.rest.account} 的 {l.rest.accountWindow} 窗口{l.rest.usedPct ? `，用到 ${l.rest.usedPct}% 停` : ""}</Tag>}
                {!!l.rest.models?.length && <Tag className="h-4"><span title={l.rest.models.join("\n")}>只计 {l.rest.models.length} 个模型</span></Tag>}
              </div>
            )}
            {use && <Used u={use} onReset={() => onReset(l.at!)} />}
          </div>
        );
      })}
      {(more || hasTokens) && (
        <div className="flex min-h-[31px] flex-wrap items-center justify-between gap-x-3 gap-y-1 py-1 pr-[11px] pl-1 first:min-h-[25px] first:py-0 [&:not(:first-child)]:border-t [&:not(:first-child)]:border-hairline">
          {more ? (
            <TextButton onClick={() => set({ limits: [...d.limits, blankLimit(d.limits)] })}>
              <Plus className="size-3.5" />添加限额
            </TextButton>
          ) : <span />}
          {hasTokens && <Tick checked={d.cacheReads} onChange={(cacheReads) => set({ cacheReads })}>Token 计入缓存读取</Tick>}
        </div>
      )}
    </div>
  );
}

type Props = {
  k?: GatewayKey;
  onClose: () => void;
  onAdded: (name: string, secret: string) => void;
  onRemove: (k: GatewayKey) => void;
};

// Editor adds a gateway key, or edits one: its name, its limits, when it
// ends and how many of its requests go at once. A new key is made with
// all of them in one step, so a key handed out is never without its
// limits; an edit saves what changed.
function Editor({ k, onClose, onAdded, onRemove }: Props) {
  const qc = useQueryClient();
  const adding = !k;
  const [initial] = useState(() => draftOfKey(k));
  const [d, setD] = useState(initial);
  const [say, setSay] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const body = useRef<HTMLDivElement>(null);
  const dirty = JSON.stringify(d) !== JSON.stringify(initial);
  const most = d.at.trim() ? Number(d.at) : 0;
  const validConcurrency = Number.isInteger(most) && most >= 0 && most <= 1000;
  const set = (c: Partial<Draft>) => setD((x) => ({ ...x, ...c }));

  const fault = (field: string, message: string) => {
    const el = body.current?.querySelector<HTMLInputElement>(`[data-field="${field}"]`);
    el?.setAttribute("aria-invalid", "true");
    el?.focus();
    setSay(message);
  };
  // typing clears what was marked
  const typed = () => {
    if (!say) return;
    body.current?.querySelectorAll("[aria-invalid]").forEach((el) => el.removeAttribute("aria-invalid"));
    setSay(null);
  };
  const keep = (keys: GatewayKey[]) => qc.setQueryData(gatewayKeysKey, { keys });
  const reset = (index: number) =>
    changeGatewayKey("reset-limit-key", { key: k!.id, index }).then(
      (st) => { keep(st.keys); toast.success("已重置这条限额的用量"); },
      (e: Error) => toast.error("重置用量失败", { description: e.message }),
    );

  const submit = async () => {
    if (busy) return;
    const name = d.name.trim();
    if (!name) return fault("name", "先起个名字");
    const limits = limitsFrom(d.limits, d.cacheReads);
    if (!Array.isArray(limits)) return fault(limits.field, limits.message);
    if (!validConcurrency) return fault("at-once", "同时请求是 0 到 1000 之间的整数，留空不限");
    const expires = d.end || null;
    setSay(null);
    setBusy(true);
    try {
      if (!k) {
        const st = await changeGatewayKey("add-key", { name, limits, expires, maxConcurrency: most, noQueue: d.noQueue });
        keep(st.keys);
        onAdded(name, st.secret ?? "");
        return;
      }
      let st;
      if (name !== initial.name) st = await changeGatewayKey("rename-key", { key: k.id, name });
      if (JSON.stringify([d.limits, d.cacheReads]) !== JSON.stringify([initial.limits, initial.cacheReads])) st = await changeGatewayKey("limits-key", { key: k.id, limits });
      if (d.end !== initial.end) st = await changeGatewayKey("expires-key", { key: k.id, expires });
      if (d.at !== initial.at || d.noQueue !== initial.noQueue) {
        st = await changeGatewayKey("concurrency-key", { key: k.id, maxConcurrency: most, noQueue: d.noQueue !== initial.noQueue ? d.noQueue : undefined });
      }
      if (st) keep(st.keys);
      onClose();
    } catch (e) {
      setSay(`${adding ? "添加" : "保存"}失败：${(e as Error).message}`);
      // a part may have been saved before the one that failed
      if (!adding) qc.invalidateQueries({ queryKey: gatewayKeysKey });
    } finally {
      setBusy(false);
    }
  };

  return (
    <EditorShell
      icon={<KeyRound className="size-[18px] shrink-0 text-muted-foreground" />}
      title={adding ? "添加网关密钥" : k.name || "未命名"}
      narrow
      headEnd={
        k && (
          <Switch
            checked={!k.off}
            aria-label={`启用 ${k.name}`}
            onCheckedChange={(on) => changeGatewayKey(on ? "on-key" : "off-key", { key: k.id }).then((st) => keep(st.keys), (e: Error) => toast.error("修改网关密钥失败", { description: e.message }))}
          />
        )
      }
      dirty={dirty}
      discardName={d.name || k?.name || "新的网关密钥"}
      onClose={onClose}
      bodyRef={body}
      onBodyInput={typed}
      foot={(leave) => (
        <>
          {k && <TextButton tone="danger" className="-ml-[7px]" onClick={() => onRemove(k)}>删除</TextButton>}
          <span role="status" className="min-w-0 flex-1 truncate text-xs text-destructive" title={say ?? undefined}>{say}</span>
          <TextButton onClick={() => leave(onClose)}>{dirty || adding ? "取消" : "关闭"}</TextButton>
          <TextButton tone="primary" aria-busy={busy || undefined} onClick={submit} className="px-2.5">
            {busy ? (adding ? "添加中…" : "保存中…") : adding ? "添加" : "保存"}
          </TextButton>
        </>
      )}
    >
      <Field label="名称" htmlFor="key-name">
        <EdInput id="key-name" data-field="name" autoFocus={adding} value={d.name} placeholder="例如：小王的 Claude Code" onChange={(e) => set({ name: e.target.value })} />
      </Field>
      <Field label="限额" labelClassName={d.limits.length ? "pt-[11px]" : undefined} hint="每条限额各自计算，任何一条用完都会暂停这个密钥，直到它的周期重新开始。费用按用量页的价格估算，单位美元">
        <LimitsField d={d} set={set} k={k} onReset={reset} />
      </Field>
      <Field label="到期" hint="到期后密钥停用，仍留在列表里，改到更晚的日期即可继续使用">
        <EndPicker value={d.end} onChange={(end) => { set({ end }); typed(); }} />
      </Field>
      <Field label="同时请求" htmlFor="at-once" hint={d.noQueue && most > 0 ? "达到上限时立即返回 429" : "达到上限时排队，按顺序发出；留空不限"}>
        <div className="flex items-center gap-2.5">
          <UnitInput id="at-once" data-field="at-once" inputMode="numeric" unit="个" placeholder="不限" className="flex-1" value={d.at} onChange={(e) => set({ at: e.target.value })} />
          {validConcurrency && most > 0 && <Tick className="shrink-0 whitespace-nowrap" checked={d.noQueue} onChange={(noQueue) => set({ noQueue })} title="达到上限时立即返回 429">不排队</Tick>}
        </div>
      </Field>
    </EditorShell>
  );
}

// KeyEditor is the key dialog, open while editing names one: a key to
// edit, or none to add one.
export function KeyEditor({ editing, ...rest }: { editing: { k?: GatewayKey } | null } & Omit<Props, "k">) {
  return (
    <MotionRoot open={!!editing} onOpenChange={(o) => !o && rest.onClose()}>
      {editing && <Editor key={editing.k?.id ?? "new"} k={editing.k} {...rest} />}
    </MotionRoot>
  );
}
