import { useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { RotateCw } from "lucide-react";
import { toast } from "sonner";
import { setCodexAutoReset, setCodexCredits, type SettingsState } from "@/api/settings.api";
import { refreshAllowance, spendCodexReset, warmNow, type Allowance } from "@/api/usage.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { Segmented } from "@/components/segmented";
import { Switch } from "@/components/ui/switch";
import { allowancesKey } from "@/hooks/use-allowances";
import { useSettingsChange } from "@/hooks/use-settings";
import { cn } from "cn";
import { formatInt } from "@/utils/format";
import { atOf } from "@/utils/quota";
import { agoText, fullTime, resetClock, untilText } from "./allowances.utils";

export const historyKey = ["usage", "quota-history"] as const;

// whoOf is how an account is named in a message: its alias, else its user
export const whoOf = (a: Allowance) => a.alias || a.user || a.name;

// staleOf is what a card's shown reading is when it isn't the latest: an
// older one the latest read couldn't replace, or one not read again this
// time; "" when it is the latest
export function staleOf(a: Allowance): string {
  if (!a.readError && !(a.asOf && a.readDeferred)) return "";
  return `截至 ${a.asOf ? atOf(a.asOf) : "上次"}，${a.readError ? `暂时无法获取最新额度 · ${a.readError}` : "本次未主动刷新"}`;
}

// HeadButton is an icon action at the end of a card's head
export function HeadButton({ label, title, className, onClick, children, ...rest }: { label: string; title: string; className?: string; onClick: () => void; children: ReactNode; "aria-expanded"?: boolean }) {
  return (
    <button
      type="button"
      title={title}
      aria-label={label}
      className={cn("-my-1 flex size-5 shrink-0 cursor-pointer items-center justify-center rounded-sm text-text-faint transition-colors hover:bg-foreground/[.06] hover:text-foreground", className)}
      onClick={onClick}
      {...rest}
    >
      {children}
    </button>
  );
}

// Refresh reads a card's accounts again (the one, or every one of the
// provider's), spinning till the read is back; its title says when they
// were read, the oldest first, and it turns the warning colour while one
// shows an older reading than the latest
export function Refresh({ provider, name, subs, now }: { provider: string; name: string; subs: Allowance[]; now: number }) {
  const qc = useQueryClient();
  const [busy, setBusy] = useState(false);
  const read = async () => {
    if (busy) return;
    setBusy(true);
    try {
      qc.setQueryData(allowancesKey, await refreshAllowance(provider, subs.length === 1 ? subs[0].user : undefined));
      qc.invalidateQueries({ queryKey: historyKey });
    } catch (e) {
      toast.error(`重新读取 ${name} 的额度失败`, { description: (e as Error).message });
    } finally {
      setBusy(false);
    }
  };
  const read_ = subs.map((a) => a.readAt).filter((t): t is string => !!t).sort()[0];
  const stale = subs.map(staleOf).find(Boolean);
  const when = stale ?? (read_ ? `${agoText(read_, now)}更新（${fullTime(read_)}）` : "");
  return (
    <HeadButton
      label={`重新读取 ${name} 的额度`}
      title={[when, subs.length > 1 ? "点击重新读取这张卡片的所有账号" : "点击只重新读取这张卡片"].filter(Boolean).join("\n")}
      className={cn(stale && "text-warning")}
      onClick={() => void read()}
    >
      <RotateCw className={cn("size-3", busy && "animate-spin motion-reduce:animate-none")} />
    </HeadButton>
  );
}

// StaleLine says a card's account shows an older reading than the latest
export function StaleLine({ a }: { a: Allowance }) {
  const text = staleOf(a);
  return text ? <p className="truncate text-2xs text-warning" title={text}>{text}</p> : null;
}

// ErrorLine is a card that couldn't be read, and why
export function ErrorLine({ a }: { a: Allowance }) {
  return <p className="truncate text-xs text-muted-foreground" title={a.error}>暂时无法获取额度：{a.error}</p>;
}

// a quiet text action on a card's line
function LineButton({ children, title, onClick, busy }: { children: string; title?: string; onClick: () => void; busy?: boolean }) {
  return (
    <button
      type="button"
      title={title}
      aria-busy={busy || undefined}
      className={cn("shrink-0 cursor-pointer rounded-sm px-1.5 py-0.5 text-xs text-text-secondary transition-colors hover:bg-foreground/[.06] hover:text-foreground", busy && "cursor-default opacity-60")}
      onClick={() => !busy && onClick()}
    >
      {children}
    </button>
  );
}

// Resets is a ChatGPT account's reset cards: how many, until when the
// soonest holds, and spending one, which starts its windows over now
export function Resets({ a }: { a: Allowance }) {
  const qc = useQueryClient();
  const [asking, setAsking] = useState(false);
  const r = a.resets!;
  const tip = (r.each ?? []).map((e, i) => (e.until ? `第 ${i + 1} 张 ${fullTime(e.until)} 到期` : "")).filter(Boolean).join("\n");
  const spend = async () => {
    try {
      await spendCodexReset(a.provider, a.user ?? "");
      toast.success(`已为 ${whoOf(a)} 用掉一张重置卡`);
      qc.invalidateQueries({ queryKey: allowancesKey });
    } catch (e) {
      toast.error("使用重置卡失败", { description: (e as Error).message });
    }
  };
  return (
    <div className="flex min-w-0 items-center gap-2 text-2xs tabular-nums">
      <span className="min-w-0 truncate text-muted-foreground" title={tip || undefined}>
        <span className="text-text-secondary">↺ {r.count} 张重置卡</span>
        {r.until && ` · ${resetClock(r.until)} 前有效`}
      </span>
      <span className="ml-auto" />
      <LineButton onClick={() => setAsking(true)}>用一张重置卡</LineButton>
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        title="用一张重置卡？"
        description={`${whoOf(a)} 的额度窗口会立即重新开始，这张卡不能退回`}
        action="使用"
        onConfirm={() => {
          setAsking(false);
          void spend();
        }}
      />
    </div>
  );
}

const lower = (a: Allowance) => (a.user ?? "").toLowerCase();

// a switch on a card's line, its words before it
function LineSwitch({ label, on, title, onChange }: { label: string; on: boolean; title: string; onChange: (on: boolean) => void }) {
  return (
    <label className="flex min-w-0 cursor-pointer items-center gap-1.5" title={title}>
      <span className="truncate">{label}</span>
      <Switch size="sm" checked={on} onCheckedChange={onChange} aria-label={label} />
    </label>
  );
}

// leadText is how long before a reset runs out it is used, as the
// gateway reads codexResetLead: half an hour unless set in range
function leadText(s?: SettingsState) {
  const m = s?.codexResetLead;
  const lead = Number.isInteger(m) && m! >= 3 && m! <= 1440 ? m! : 30;
  return lead < 60 || lead % 60 ? `${lead} 分钟` : `${lead / 60} 小时`;
}

const usedWhy = (why: string) => (why === "week" ? "周额度用完时自动使用" : why === "expiring" ? "快过期前自动使用" : "手动使用");

// AutoReset is a ChatGPT account's say on using its reset cards by
// itself: when its week is used up, and before one runs out; and the last
// one magpie used, every one in its title
export function AutoReset({ a, s }: { a: Allowance; s?: SettingsState }) {
  const save = useSettingsChange("切换自动使用重置卡失败", (v: { on: boolean; when: "week" | "expiring" }) => setCodexAutoReset(a.user!, v.on, v.when));
  const kept = (s?.codexAutoReset ?? []).includes(lower(a));
  const only = s?.codexAutoResetOnly?.[lower(a)];
  const week = kept && only !== "expiring";
  const expiring = kept && only !== "week";
  const used = a.resetsUsed ?? [];
  const lead = leadText(s);
  return (
    <div className="flex min-w-0 flex-col gap-1 text-2xs text-muted-foreground">
      <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
        <span className="text-text-secondary">自动使用重置卡</span>
        <LineSwitch
          label="周额度用完时"
          on={week}
          title={week ? "开：这个账号的周额度用完、又没有别的账号能接手时，自动用一张，每周最多一张；5 小时窗口用完不会用" : "关：周额度用完就等它自己重置，请求转给你的其他账号，或说明原因后拒绝"}
          onChange={(on) => save.mutate({ on, when: "week" })}
        />
        <LineSwitch
          label="快过期前"
          on={expiring}
          title={expiring ? `开：最先过期的那张在过期前 ${lead} 自动使用（账号用过额度时），账号被挡到那之后时立即使用` : "关：没用掉的重置卡过期就作废"}
          onChange={(on) => save.mutate({ on, when: "expiring" })}
        />
      </div>
      {used.length > 0 && (
        <span className="truncate text-text-faint" title={used.map((u) => `${fullTime(u.at)} · ${usedWhy(u.why)}`).join("\n")}>
          上次用卡：{atOf(used[0].at)} · {usedWhy(used[0].why)}
        </span>
      )}
    </div>
  );
}

type CreditsMode = "on" | "first" | "last";

// Credits is a ChatGPT account's say on its credits once a window is used
// up: spent so a task goes on, or held; and when spent, before routing
// moves to another account, when routing comes to it, or after all else
export function Credits({ a, s }: { a: Allowance; s?: SettingsState }) {
  const save = useSettingsChange("切换积分使用失败", (v: { on: boolean; mode?: { first?: boolean; last?: boolean } }) => setCodexCredits(a.user!, v.on, v.mode));
  const on = !(s?.codexNoCredits ?? []).includes(lower(a));
  const last = on && (s?.codexCreditsLast ?? []).includes(lower(a));
  const first = on && !last && (s?.codexCreditsFirst ?? []).includes(lower(a));
  const mode: CreditsMode = first ? "first" : last ? "last" : "on";
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-2xs text-muted-foreground">
      <LineSwitch
        label="使用积分"
        on={on}
        title={
          on
            ? "开：这个账号有窗口用完后，ChatGPT 用账号里的积分继续回答，任务不中断"
            : "关：窗口用完后 magpie 按最近的读数暂停这个账号到重置，请求转给你的其他账号、分组和后备，不花积分；都没有时说明原因后拒绝"
        }
        onChange={(v) => save.mutate({ on: v })}
      />
      {on && (
        <Segmented
          size="sm"
          label="何时使用积分"
          value={mode}
          onChange={(v) => save.mutate({ on: true, mode: { first: v === "first", last: v === "last" } })}
          items={[
            { value: "first", label: "换号前", title: "窗口用完后先用积分，不切到别的账号，Codex 的登录也留在这个账号" },
            { value: "on", label: "轮到时", title: "窗口用完后，路由轮到这个账号时用积分回答" },
            { value: "last", label: "最后", title: "窗口用完后排在其他所有账号、密钥和后备之后，积分最后才用" },
          ]}
        />
      )}
    </div>
  );
}

// warmable is whether an account's 5-hour window isn't running, which one
// tiny request starts: signed in here, nothing used and its reset a whole
// window away or gone by; a Claude account never read too
export function warmable(a: Allowance, s?: SettingsState, now = Date.now()) {
  const users = a.provider === "codex" ? s?.codexUsers : a.provider === "claude" ? s?.claudeUsers : undefined;
  if (!a.user || a.error || !(users ?? []).some((u) => u.toLowerCase() === lower(a))) return false;
  const w = a.windows.find((x) => x.name === "5 hours");
  if (!w) return a.provider === "claude" && !a.windows.length;
  const at = w.resetsAt ? new Date(w.resetsAt).getTime() : 0;
  return (!!at && at <= now) || (w.used <= 0 && !(at && at - now < 5 * 3_600_000 - 600_000));
}

// Warm starts an account's 5-hour window now
export function Warm({ a }: { a: Allowance }) {
  const qc = useQueryClient();
  const [busy, setBusy] = useState(false);
  const warm = async () => {
    setBusy(true);
    try {
      await warmNow(a.provider, a.user!);
      toast.success(`已预热 ${whoOf(a)}`);
      qc.invalidateQueries({ queryKey: allowancesKey });
    } catch (e) {
      toast.error(`预热 ${whoOf(a)} 失败`, { description: (e as Error).message });
    } finally {
      setBusy(false);
    }
  };
  return (
    <LineButton title="5 小时窗口还没开始：发一个很小的请求让它现在开始" busy={busy} onClick={() => void warm()}>
      预热
    </LineButton>
  );
}

// OwnCalls is how many of the period's requests to the account magpie
// made by itself
export function OwnCalls({ n }: { n: number }) {
  return (
    <p
      className="truncate text-2xs text-muted-foreground"
      title="magpie 自己发出、不是 Agent 发出的请求：路由分组的分类、网页搜索、识图等。它们和其他请求一样计入这个密钥或账号的额度"
    >
      本期 {formatInt(n)} 次请求是 magpie 自身发出的
    </p>
  );
}

// SignInEnds is when a Claude account's sign-in ends, soon or past
export function SignInEnds({ at, now }: { at: string; now: number }) {
  const past = new Date(at).getTime() <= now;
  return (
    <p className={cn("truncate text-2xs", past ? "text-destructive" : "text-warning")} title={`登录状态 ${fullTime(at)} 失效，之后需要重新登录`}>
      {past ? `登录已于 ${atOf(at)} 失效，需要重新登录` : `登录将在 ${untilText(at, now).replace("后", "")}后失效`}
    </p>
  );
}
