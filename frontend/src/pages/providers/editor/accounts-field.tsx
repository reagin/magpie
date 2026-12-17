import { useEffect, useId, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Check, Gauge, GripVertical, LogOut, MoreHorizontal, Star, Trash2 } from "lucide-react";
import { getLoginUsage, loginAction, providerAction, type Login, type QuotaWindow, type SubscriptionQuota } from "@/api/providers.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { QuotaMeter } from "@/components/quota-meter";
import { SortableList, type Handle } from "@/components/sortable-list";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Switch } from "@/components/ui/switch";
import { cn } from "cn";
import { planName, windowLength, windowLines, windowName, windowElapsed } from "@/utils/quota";
import { SignInBox, subscriptions, type SignInState } from "../sign-in";
import { useProviderChange } from "../use-providers";
import type { EditorProvider } from "./draft";
import { AccountCaps } from "./usage-cap";

// AccountsField is a subscription's accounts in its editor, as the
// original's renderAccounts lists them: each one ticked on or off, the one
// the agent is signed in to first; its plan and state, when its plan ends,
// and its allowance windows as meters under it; Sign in again on its line
// when it lapsed, the rest in its more menu; dragged into the order the
// gateway tries them. Another is added from the editor's foot, its
// sign-in drawn under the list, where switching between them is turned
// on or off.

const DAY = 86_400_000;

// dayOf is a date as a plan's end says it (1月7日); timeOf adds the hour
const dayOf = (t: string) => new Date(t).toLocaleDateString("zh-CN", { month: "long", day: "numeric" });
const timeOf = (t: string) => new Date(t).toLocaleString("zh-CN", { month: "long", day: "numeric", hour: "2-digit", minute: "2-digit" });

// the windows a row's meters show, shortest first: the on-demand ones
// (aside) are not the allowance
const shownWindows = (q?: SubscriptionQuota) =>
  (q?.windows ?? []).filter((w) => !w.aside).sort((x, y) => (windowLength(x) ?? Infinity) - (windowLength(y) ?? Infinity));

// Plain is a window read as words, not a share (unlimited, a count with no
// total): its name and what it says, standing where a meter would
function Plain({ w }: { w: QuotaWindow }) {
  const name = windowName(w.name);
  const said = w.unlimited ? "不限" : (w.display ?? "");
  return (
    <span className="grid min-w-0 grid-cols-[minmax(0,1fr)_auto] gap-x-1.5 text-2xs text-muted-foreground" title={`${name} · ${said}`}>
      <span className="truncate">{name}</span>
      <span className="truncate tabular-nums">{said}</span>
    </span>
  );
}

type Removing = { l: Login; signOut: boolean };

// signIn is the editor's, as Add account in its foot starts one
export function AccountsField({ p, signIn }: { p: EditorProvider; signIn: SignInState }) {
  const a = p.account!;
  const sub = subscriptions.find((s) => s.agent === a.agent);
  // the sign-in in sight when it starts, the foot it was started from far below
  const box = useRef<HTMLDivElement>(null);
  const signingNow = !!signIn.signing;
  useEffect(() => {
    if (signingNow) box.current?.scrollIntoView({ block: "nearest" });
  }, [signingNow]);
  const [removing, setRemoving] = useState<Removing | null>(null);
  // the account whose caps are open
  const [capsOf, setCapsOf] = useState<string | null>(null);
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
  const switchId = useId();
  // moving the agent's sign-in on as an account runs out: its CLI's own login, so only these two
  const autoSwitchable = (a.agent === "codex" || a.agent === "claude") && several;
  const switchTip =
    a.agent === "codex"
      ? "账号额度快用完时，magpie 把 Codex 登录到你的下一个账号，和 codex login 一样。已经打开的会话继续用原来的账号，直到重新启动。请求仍由 Codex 自己发出。请只用你自己的账号：共享账号违反 OpenAI 的条款。"
      : "账号额度快用完时，magpie 把 Claude Code 登录到你的下一个账号，和 /login 一样。已经打开的会话继续用原来的账号，直到重新启动。请求仍由 Claude Code 直接发往 Anthropic，原样不改。请只用你自己的账号：共享账号违反 Anthropic 的条款。";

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
    // a state worth a word: the tick already says the one in use is on
    const status = lapsed(l) ? "需要重新登录"
      : l.active ? (l.paused ? "已暂停" : back ? "暂为首选" : ls.length > 1 ? "首选" : "")
      : l.offUntil ? `${timeOf(l.offUntil)} 恢复使用`
      : l.accessOnly ? "仅 magpie" : "";
    // the one in use alone is signed out of; another one is removed, the agent moving to the next
    const only = l.active && ls.length === 1;
    const until = l.until || q?.until;
    const left = until ? new Date(until).getTime() - Date.now() : NaN;
    const windows = shownWindows(q);
    const capOf = (w: QuotaWindow) => p.accountWindowCaps?.[key]?.[w.name.trim().toLowerCase()];
    const amountOf = (w: QuotaWindow) => p.accountWindowAmounts?.[key]?.[w.name.trim().toLowerCase()];
    const capped = windows.filter((w) => !w.text && !w.unlimited);
    const switchable = !l.active && !lapsed(l) && !l.token && !l.accessOnly;
    return (
      // the first line's text sits 3px into its 24px, the meters' bars at
      // their foot: less above than below reads as even
      <div className={cn("flex flex-col gap-1.5 pt-1.5 pr-1.5 pl-[11px]", lapsed(l) ? "pb-1.5" : "pb-3", !on && "text-muted-foreground")}>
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
          <span className={cn("min-w-0 truncate text-[12.5px] select-text", on && "text-foreground")} title={l.user}>{l.user}</span>
          {l.plan && <span className="shrink-0 rounded-full px-1.5 text-[10.5px] leading-4 text-text-secondary ring-1 ring-border ring-inset">{planName(l.plan)}</span>}
          {status && <span className={cn("shrink-0 text-[11px] whitespace-nowrap", lapsed(l) ? "text-destructive" : "text-text-secondary")} title={lapsed(l) ? l.lapsed : undefined}>{status}</span>}
          <span className="flex-1" />
          {until && (
            <span className={cn("shrink-0 text-[11px] whitespace-nowrap tabular-nums", left <= 0 ? "text-destructive" : left <= 7 * DAY ? "text-warning" : "text-text-faint")}
              title={left > 0 ? `订阅 ${Math.ceil(left / DAY)} 天后到期` : "订阅已到期"}>
              {left <= 0 ? "已到期" : `${dayOf(until)}到期`}
            </span>
          )}
          {lapsed(l) && sub && (
            <AccountButton onClick={() => (l.token ? signIn.ask(sub, "token") : signIn.begin(sub, { where: true, user: l.user }))}>重新登录</AccountButton>
          )}
          <AccountCaps id={p.id} account={l.user} cap={p.accountCaps?.[key]} open={capsOf === l.user} onOpenChange={(o) => setCapsOf(o ? l.user : null)}
            windows={capped.map((w) => ({ name: w.name, cap: capOf(w), amount: amountOf(w) }))}>
            <span className="shrink-0">
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <AccountButton className="px-1" aria-label={`${l.user} 更多操作`} title="更多操作"><MoreHorizontal className="size-3.5" /></AccountButton>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" onCloseAutoFocus={(e) => capsOf === l.user && e.preventDefault()}>
                  {switchable && (
                    <DropdownMenuItem title={`让 ${a.agentName} 登录到这个账号`} onSelect={() => act.mutate({ action: "switch", user: l.user })}>
                      <Star className="size-4" />设为首选
                    </DropdownMenuItem>
                  )}
                  <DropdownMenuItem onSelect={() => setCapsOf(l.user)}><Gauge className="size-4" />用量上限…</DropdownMenuItem>
                  <DropdownMenuSeparator />
                  <DropdownMenuItem variant="destructive" onSelect={() => setRemoving({ l, signOut: only })}>
                    {only ? <LogOut className="size-4" /> : <Trash2 className="size-4" />}
                    {only ? "退出登录" : "移除"}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </span>
          </AccountCaps>
        </div>
        {!lapsed(l) && (
          <div className={cn("pr-1.5 text-2xs text-muted-foreground", handle ? "pl-[46px]" : "pl-6")}>
            {usage.isPending ? <span>正在读取额度…</span>
              : usage.isError ? <span className="text-warning" title={usage.error.message}>读取额度失败</span>
              : q?.error ? <span title={q.error} className="block truncate text-warning">{q.error}</span>
              : windows.length ? (
                <div className="grid grid-cols-[repeat(auto-fill,minmax(9rem,1fr))] gap-x-5 gap-y-1.5">
                  {windows.map((w, i) => {
                    if (w.unlimited || w.text) return <Plain key={`${w.name}-${i}`} w={w} />;
                    const winCap = capOf(w);
                    const cap = winCap === 100 ? null : (winCap || p.accountCaps?.[key] || null);
                    return (
                      <QuotaMeter key={`${w.name}-${i}`} name={windowName(w.name)} share={w.notReadSince ? null : w.used / 100}
                        elapsed={windowElapsed(w)} cap={cap ? cap / 100 : null} title={windowLines(w, cap, amountOf(w)).join("\n")} />
                    );
                  })}
                </div>
              )
              : q?.balance ? <span>余额 {q.balance}</span>
              : <span>暂无额度信息</span>}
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
      </div>
      {signIn.signing && (
        <div ref={box}>
          <SignInBox signing={signIn.signing} begin={signIn.begin} cancel={signIn.cancel} ask={signIn.ask} addToken={signIn.addToken} />
        </div>
      )}
      {autoSwitchable && (
        <span className="flex items-center gap-2.5 self-end text-xs text-text-secondary">
          <label htmlFor={switchId} className="cursor-pointer" title={switchTip}>自动切换账号</label>
          <Switch id={switchId} checked={switchOn} onCheckedChange={(v) => autoSwitch.mutate(v)} aria-label={`自动切换 ${a.agentName} 的账号`} />
        </span>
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
