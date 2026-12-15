import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Check, GripVertical, Plus } from "lucide-react";
import { getLoginUsage, loginAction, providerAction, type Login, type QuotaWindow, type SubscriptionQuota } from "@/api/providers.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { SortableList, type Handle } from "@/components/sortable-list";
import { Switch } from "@/components/ui/switch";
import { cn } from "cn";
import { SignInBox, subscriptions, useSignIn } from "../sign-in";
import { useProviderChange } from "../use-providers";
import type { EditorProvider } from "./draft";
import { UsageCap } from "./usage-cap";

// AccountsField is a subscription's accounts in its editor, as the
// original's renderAccounts lists them: each one ticked on or off, the one
// the agent is signed in to first, its plan, allowance and state; Make
// first, Sign in again and Remove on its line; dragged into the order the
// gateway tries them; another added under them, its sign-in drawn there.

const WINDOWS: Record<string, string> = { "5 hours": "5 小时", "5h": "5 小时", "7 days": "7 天", Weekly: "每周", Daily: "每日", Month: "本月", Monthly: "每月", Credits: "积分", credits: "积分", "Extra usage": "额外用量" };

// dayOf is a date as a plan's end says it (1月7日); timeOf adds the hour
const dayOf = (t: string) => new Date(t).toLocaleDateString("zh-CN", { month: "long", day: "numeric" });
const timeOf = (t: string) => new Date(t).toLocaleString("zh-CN", { month: "long", day: "numeric", hour: "2-digit", minute: "2-digit" });

// in: how long until t, as a window's reset says it
function untilText(t: string) {
  const ms = new Date(t).getTime() - Date.now();
  if (!(ms > 0)) return "";
  const m = Math.round(ms / 6e4);
  if (m < 60) return `${m} 分钟后重置`;
  const h = Math.round(m / 60);
  if (h < 48) return `${h} 小时后重置`;
  return `${dayOf(t)}重置`;
}

// Meter is one allowance window: its name, a bar filled as it is used,
// from success to danger, the share used and when it resets
function Meter({ w }: { w: QuotaWindow }) {
  const name = WINDOWS[w.name] ?? w.name;
  if (w.text || w.unlimited) {
    return <span className="whitespace-nowrap">{name} {w.unlimited ? "不限" : w.display}</span>;
  }
  if (w.notReadSince) return <span className="whitespace-nowrap" title="窗口已重置，之后还没读到新的用量">{name} 未读到</span>;
  const used = Math.max(0, Math.min(100, w.used));
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap" title={w.resetsAt ? untilText(w.resetsAt) : undefined}>
      {name}
      <span className="h-1 w-10 overflow-hidden rounded-full bg-pill" aria-hidden>
        <span className={cn("block h-full rounded-full", used < 70 ? "bg-success" : used < 90 ? "bg-warning" : "bg-destructive")} style={{ width: `${used}%` }} />
      </span>
      <span className="tabular-nums">{Math.round(used)}%</span>
    </span>
  );
}

type Removing = { l: Login; signOut: boolean };

export function AccountsField({ p }: { p: EditorProvider }) {
  const a = p.account!;
  const sub = subscriptions.find((s) => s.agent === a.agent);
  const signIn = useSignIn(() => {});
  const [removing, setRemoving] = useState<Removing | null>(null);
  // the accounts magpie keeps; a single-account CLI's (Cursor) is its sign-in alone
  const kept = !!a.logins?.length;
  const all: Login[] = kept ? a.logins! : a.user ? [{ agent: a.agent, user: a.user, plan: a.plan, active: true, on: true }] : [];
  // the one the agent is signed in to first, unless the agent is kept on one (the order is the accounts')
  const ls = p.keepLogin ? all : [...all].sort((x, y) => Number(y.active) - Number(x.active));
  const byUser = new Map(ls.map((l) => [l.user, l]));
  const lapsed = (l: Login) => !!l.lapsed;
  const isOn = (l: Login) => !lapsed(l) && !l.paused && (l.active || l.on);
  const several = ls.filter(isOn).length > 1;
  // the one in use pauses while another is on (#263)
  const pausable = (a.agent === "claude" || a.agent === "codex") && ls.some((l) => !lapsed(l) && !l.active && l.on);
  // signed out while spent, back once it has room (#408)
  const back = ls.find((l) => l.returns && !l.active);

  const usage = useQuery({
    queryKey: ["login-usage", a.agent],
    queryFn: ({ signal }) => getLoginUsage(a.agent, signal),
    enabled: ls.length > 0,
    staleTime: 30_000,
  });
  const act = useProviderChange<{ action: "switch" | "forget" | "on" | "off"; user: string }>("更改账号失败", ({ action, user }) => loginAction(action, a.agent, user));
  const arrange = useProviderChange<string[]>("调整账号顺序失败", (order) => providerAction("arrange", { id: p.id, accountOrder: order }));
  const autoSwitch = useProviderChange<boolean>("更改自动切换失败", (on) =>
    p.switchOnly ? providerAction("autoswitch", { id: p.id, autoSwitch: on }) : providerAction("keeplogin", { id: p.id, keepLogin: !on }),
  );
  const switchOn = p.switchOnly ? p.autoSwitch !== false : !p.keepLogin;

  const quotaOf = (user: string): SubscriptionQuota | undefined => usage.data?.[user] ?? usage.data?.[user.toLowerCase()];

  const row = (l: Login, handle?: Handle) => {
    const on = isOn(l);
    const q = quotaOf(l.user);
    const key = l.user.trim().toLowerCase();
    const tickTitle = lapsed(l) ? "重新登录后才能使用此账号"
      : l.active && l.paused ? "恢复：网关重新优先使用这个账号"
      : l.active && pausable ? `暂停：网关改用其他账号，${a.agentName} 仍登录在这个账号上`
      : l.active ? `${a.agentName} 当前登录的就是这个账号`
      : on ? "停用这个账号" : "同时启用这个账号";
    const fixed = lapsed(l) || (l.active && !l.paused && !pausable);
    const tick = () => {
      if (fixed) return;
      if (l.active) act.mutate({ action: l.paused ? "on" : "off", user: l.user });
      else act.mutate({ action: on ? "off" : "on", user: l.user });
    };
    const status = lapsed(l) ? "需要重新登录"
      : l.active ? (l.paused ? "已暂停" : back ? "暂为首选" : ls.length > 1 ? "首选" : "使用中")
      : l.offUntil ? `${timeOf(l.offUntil)} 恢复使用`
      : l.accessOnly ? "仅 magpie" : "";
    // the one in use alone is signed out of; another one is removed, the agent moving to the next
    const only = l.active && ls.length === 1;
    const until = l.until || q?.until;
    return (
      <div className={cn("flex flex-col gap-1 py-2 pr-2 pl-[11px]", !on && "text-muted-foreground")}>
        <div className="flex min-h-6 items-center gap-2">
          {handle?.(<GripVertical className="size-3.5 text-text-faint" />)}
          <button
            type="button"
            role="checkbox"
            aria-checked={on}
            aria-label={tickTitle}
            title={tickTitle}
            onClick={tick}
            className={cn(
              "grid size-4 shrink-0 place-items-center rounded-full border outline-none focus-visible:border-primary",
              on ? "border-mark bg-mark text-card" : "border-border-strong",
              fixed ? "cursor-default" : "cursor-pointer",
            )}
          >
            {on && <Check className="size-2.5" strokeWidth={3} />}
          </button>
          <span className={cn("min-w-0 truncate text-[12.5px] select-text", on && "text-foreground")}>{l.user}</span>
          {l.plan && <span className="shrink-0 rounded-full px-1.5 text-[10.5px] leading-4 text-text-secondary ring-1 ring-border ring-inset">{l.plan}</span>}
          {status && <span className={cn("shrink-0 text-[11px]", lapsed(l) ? "text-warning" : "text-text-secondary")} title={lapsed(l) ? l.lapsed : undefined}>{status}</span>}
          <UsageCap id={p.id} account={l.user} label={`${l.user} 的用量上限`} cap={p.accountCaps?.[key]} />
          <span className="flex-1" />
          {lapsed(l) && sub && (
            <AccountButton onClick={() => (l.token ? signIn.ask(sub, "token") : signIn.begin(sub, { where: true, user: l.user }))}>重新登录</AccountButton>
          )}
          {!l.active && !lapsed(l) && !l.token && !l.accessOnly && (
            <AccountButton title={`让 ${a.agentName} 登录到这个账号`} onClick={() => act.mutate({ action: "switch", user: l.user })}>设为首选</AccountButton>
          )}
          <AccountButton danger title={only ? `让 ${a.agentName} 退出这个账号` : "magpie 移除这个账号的登录信息；账号本身不受影响"} onClick={() => setRemoving({ l, signOut: only })}>
            {only ? "退出登录" : "移除"}
          </AccountButton>
        </div>
        {!lapsed(l) && (
          <div className={cn("flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[11px] text-muted-foreground", handle ? "pl-[46px]" : "pl-6")}>
            {usage.isPending ? <span>正在读取额度…</span>
              : usage.isError ? <span className="text-warning" title={usage.error.message}>读取额度失败</span>
              : q?.error ? <span title={q.error} className="truncate">{q.error}</span>
              : q?.windows?.some((w) => !w.aside) ? q.windows.filter((w) => !w.aside).map((w, i) => {
                const windowKey = w.name.trim().toLowerCase();
                return w.unlimited || w.text ? <Meter key={`${w.name}-${i}`} w={w} /> : (
                  <UsageCap key={`${w.name}-${i}`} id={p.id} account={l.user} window={w.name}
                    label={`${WINDOWS[w.name] ?? w.name}窗口的用量上限`} cap={p.accountWindowCaps?.[key]?.[windowKey]} amount={p.accountWindowAmounts?.[key]?.[windowKey]}>
                    <Meter w={w} />
                  </UsageCap>
                );
              })
              : q?.balance ? <span>余额 {q.balance}</span>
              : <span>暂无额度信息</span>}
            {until && <span className="whitespace-nowrap">{dayOf(until)}到期</span>}
          </div>
        )}
      </div>
    );
  };

  return (
    <div className="flex flex-col gap-2">
      <div className="overflow-hidden rounded-[10px] border bg-card">
        {ls.length === 0 ? (
          <p className="px-[11px] py-2.5 text-xs text-muted-foreground">没有已登录的账号</p>
        ) : kept && ls.length > 1 ? (
          <SortableList
            className="divide-y divide-hairline"
            ids={ls.map((l) => l.user)}
            itemLabel={(u) => u}
            onReorder={(order) => arrange.mutate(order)}
            renderItem={(u, handle) => {
              const l = byUser.get(u);
              return l ? row(l, handle) : null;
            }}
          />
        ) : (
          <div className="divide-y divide-hairline">{ls.map((l) => <div key={l.user}>{row(l)}</div>)}</div>
        )}
        {sub && !signIn.signing && (
          <div className="flex flex-wrap gap-x-1 border-t border-hairline px-1.5 py-1">
            <AccountButton onClick={() => signIn.begin(sub, { where: true })}>
              <Plus className="size-3" />
              {sub.single ? `换一个 ${sub.name} 账号登录` : `添加另一个 ${sub.name} 账号`}
            </AccountButton>
            {a.agent === "claude" && <AccountButton onClick={() => signIn.ask(sub, "token")}>用 setup-token 添加账号…</AccountButton>}
          </div>
        )}
      </div>
      {signIn.signing && <SignInBox signing={signIn.signing} begin={signIn.begin} cancel={signIn.cancel} ask={signIn.ask} addToken={signIn.addToken} />}
      {(a.agent === "codex" || a.agent === "claude") && several && (
        <label
          className="flex cursor-pointer items-center justify-between gap-3 text-xs text-text-secondary"
          title={
            a.agent === "codex"
              ? "账号额度快用完时，magpie 把 Codex 登录到你的下一个账号，和 codex login 一样。已经打开的会话继续用原来的账号，直到重新启动。\n请求仍由 Codex 自己发出。请只用你自己的账号：共享账号违反 OpenAI 的条款。"
              : "账号额度快用完时，magpie 把 Claude Code 登录到你的下一个账号，和 /login 一样。已经打开的会话继续用原来的账号，直到重新启动。\n请求仍由 Claude Code 直接发往 Anthropic，原样不改。请只用你自己的账号：共享账号违反 Anthropic 的条款。"
          }
        >
          自动切换 {a.agentName} 的账号
          <Switch checked={switchOn} onCheckedChange={(v) => autoSwitch.mutate(v)} aria-label={`自动切换 ${a.agentName} 的账号`} />
        </label>
      )}
      <ConfirmDialog
        open={!!removing}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={removing?.signOut ? `退出 ${removing.l.user}？` : `移除 ${removing?.l.user ?? ""}？`}
        description={
          removing?.signOut
            ? `${a.agentName} 将退出这个账号，之后需要重新登录才能使用 ${sub?.name ?? a.agentName}。`
            : removing?.l.active
              ? `magpie 移除这个账号的登录信息，${a.agentName} 改用下一个账号；账号本身不受影响。`
              : "magpie 移除这个账号的登录信息；账号本身不受影响。"
        }
        action={removing?.signOut ? "退出登录" : "移除"}
        onConfirm={() => {
          if (removing) act.mutate({ action: "forget", user: removing.l.user });
          setRemoving(null);
        }}
      />
    </div>
  );
}

// AccountButton is an account row's text action, or one under the list
function AccountButton({ danger, className, ...props }: React.ComponentProps<"button"> & { danger?: boolean }) {
  return (
    <button
      type="button"
      className={cn(
        "inline-flex h-[23px] shrink-0 cursor-pointer items-center gap-1 rounded-sm px-[7px] text-xs whitespace-nowrap text-ctl outline-none hover:bg-pill hover:text-foreground focus-visible:bg-pill",
        danger && "hover:bg-destructive-soft hover:text-destructive",
        className,
      )}
      {...props}
    />
  );
}
