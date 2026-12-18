import type { ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import type { SettingsState } from "@/api/settings.api";
import type { Allowance, Period, QuotaLine, QuotaWindow } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import type { Handle } from "@/components/sortable-list";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { AutoReset, Credits, ErrorLine, HeadButton, OwnCalls, Refresh, Resets, SignInEnds, StaleLine, Warm, warmable } from "./account-parts";
import { acctKey, lastServed, longestLine, pastCycles, planText, withoutHiddenRows, type CardGroup, type Range, type Recorded } from "./allowances.utils";
import { BalanceCurve } from "./balance-curve";
import { CreditDays } from "./credit-days";
import { Fold } from "./fold";
import { QuotaCurve } from "./quota-curve";
import { QuotaWindowMeter } from "./quota-window";

// CardView is what every card is drawn by: the page's settings and
// choices, the readings, and the accounts folded
export type CardView = {
  left: boolean;
  hide: string[];
  now: number;
  s?: SettingsState;
  range: Range;
  period: Period;
  hiddenRows: Set<string>;
  linesOf: (a: Allowance) => QuotaLine[];
  ownOf: (a: Allowance) => number;
  folded: Record<string, boolean>;
  setFolded: (list: Allowance[], open: boolean) => void;
  allShown: string[];
  setAllShown: (provider: string, on: boolean) => void;
  picks: Record<string, string>;
  setPick: (a: Allowance, id: string | null) => void;
  shut: string[];
  setShut: (provider: string, shut: boolean) => void;
};

// many accounts on one card: past ACCTS_FOLD, the first ACCTS_SHOWN and any
// in full, the rest behind the card's button
const ACCTS_FOLD = 8;
const ACCTS_SHOWN = 5;

// isOpen is whether an account of several is in full: as it was folded,
// else the one that answered last
function isOpen(a: Allowance, subs: Allowance[], v: CardView) {
  const k = v.folded[acctKey(a)];
  return typeof k === "boolean" ? k : a === lastServed(subs);
}

// a card's figure on a line of its own: its name at the start, the amount
// at the end, as the card's largest number
function Figure({ label, value, title }: { label: string; value: string; title?: string }) {
  return (
    <div className="flex min-w-0 items-baseline justify-between gap-2" title={title}>
      <span className="shrink-0 text-2xs text-muted-foreground">{label}</span>
      <span className="min-w-0 truncate text-[15px] leading-6 font-semibold tabular-nums" title={value}>{value}</span>
    </div>
  );
}

// pastWindows are a's windows as a past cycle left them: each its last
// reading in the cycle, recordedAt when that was, null with none
function pastWindows(a: Allowance, lines: QuotaLine[], c: Recorded): (QuotaWindow & { recordedAt: string | null })[] {
  return a.windows.map((w) => {
    const l = lines.find((x) => x.name === w.name || x.name === `${w.pool} · ${w.name}`);
    const pts = (l?.points ?? []).filter((p) => {
      const t = new Date(p.at).getTime();
      return t >= c.start && t <= c.end;
    });
    const last = pts[pts.length - 1];
    if (!last) return { ...w, recordedAt: null };
    const reset = Math.min(last.resetsAt ? new Date(last.resetsAt).getTime() : c.end, c.end);
    return { ...w, used: 100 - last.left, resetsAt: new Date(reset).toISOString(), runsOutAt: undefined, recordedAt: last.at };
  });
}

// the windows as meters, two to a row where the card is wide enough
function Meters({ a, v, brief, past }: { a: Allowance; v: CardView; brief?: boolean; past?: Recorded | null }) {
  const lines = v.linesOf(a);
  const ws = past ? pastWindows(a, lines, past) : a.windows.filter((w) => !w.aside).map((w) => ({ ...w, recordedAt: undefined }));
  if (!ws.length) return null;
  return (
    <div className="grid grid-cols-1 gap-x-3.5 gap-y-2.5 @[17rem]:grid-cols-2">
      {ws.map((w) => (
        <QuotaWindowMeter key={w.name} w={w} provider={a.provider} left={v.left} hide={v.hide} brief={brief} recordedAt={w.recordedAt} />
      ))}
    </div>
  );
}

// AccountBody is one account's or key's figures: its windows as meters,
// its balance, and what needs saying (it can't be read, its sign-in ends);
// then, in full, the windows' curve, its credits a day, its balance's
// curve, its say on its credits and reset cards, magpie's own calls to it,
// and an older reading the latest couldn't replace. In brief (brief) the
// meters keep their names, figures and bars, the rest folding away.
function AccountBody({ a: raw, v, brief = false }: { a: Allowance; v: CardView; brief?: boolean }) {
  const money = useMoney();
  const a = withoutHiddenRows(raw, v.hiddenRows);
  const lines = v.linesOf(a);
  const shown = lines.filter((l) => a.windows.some((w) => !w.aside && (l.name === w.name || l.name === `${w.pool} · ${w.name}`)));
  const cycles = shown.length ? pastCycles(longestLine(shown).points, v.now) : [];
  const past = v.range === "cycle" && !brief ? (cycles.find((c) => c.id === v.picks[acctKey(a)]) ?? null) : null;
  const curve = v.range !== "off" && !a.error && shown.length > 0;
  const days = !a.error && !past && a.daily ? [a.daily, ...(a.moreDaily ?? [])] : [];
  const codex = a.provider === "codex" && !!a.user;
  const meters = <Meters a={a} v={v} past={past} brief={brief} />;
  const hasMeters = a.windows.some((w) => !w.aside);
  // over the meters: the curve and the credits a day
  const upper = [
    curve && <QuotaCurve key="curve" lines={shown} range={v.range} pick={{ cycles, picked: past, onPick: (id) => v.setPick(a, id) }} />,
    ...days.map((d, i) => <CreditDays key={`days-${d.window ?? i}`} daily={d} named={days.length > 1} period={v.period} />),
  ].filter(Boolean);
  // under the balance: its curve, then what the account says on its
  // credits and reset cards, and the rest
  const lower = past
    ? []
    : [
        v.range !== "off" && a.balanceTrend && <BalanceCurve key="trend" trend={a.balanceTrend} range={v.range} amount={(n) => money(n, a.provider)} />,
        codex && <Credits key="credits" a={a} s={v.s} />,
        a.resets && a.resets.count > 0 && !v.hide.includes("resets") && <Resets key="resets" a={a} />,
        codex && !a.resets?.byWindow && <AutoReset key="auto" a={a} s={v.s} />,
        v.ownOf(a) > 0 && <OwnCalls key="own" n={v.ownOf(a)} />,
        <StaleLine key="stale" a={a} />,
      ].filter(Boolean);
  const balance = !past && a.balance;
  // spaced by what is there: a block after another 10px under it, a fold
  // keeping its 10px inside, so a shut one takes none
  const blocks: ReactNode[] = [];
  const add = (node: ReactNode, key: string) => blocks.push(<div key={key} className={cn(blocks.length > 0 && "pt-2.5")}>{node}</div>);
  const fold = (nodes: ReactNode[], key: string) =>
    nodes.length > 0 &&
    blocks.push(
      <Fold key={key} open={!brief} className={cn("flex min-w-0 flex-col gap-2.5", blocks.length > 0 && "pt-2.5")}>
        {nodes}
      </Fold>,
    );
  if (hasMeters) add(meters, "meters");
  fold(upper, "upper");
  if (balance) add(<Figure label="余额" value={a.balance!} title={a.windows.length ? "账户里除周期额度外的其他余额或积分" : undefined} />, "balance");
  fold(lower, "lower");
  if (a.signInEnds) add(<SignInEnds at={a.signInEnds} now={v.now} />, "signin");
  if (a.error) add(<ErrorLine a={a} />, "error");
  return blocks.length ? <div className="flex min-w-0 flex-col">{blocks}</div> : null;
}

// who an account is: its alias first, its account and seat after it faint
function Who({ a }: { a: Allowance }) {
  const who = a.alias || a.user;
  const sub = [a.alias && a.user, a.seat && `≡ ${a.seat}`].filter(Boolean).join(" ");
  if (!who && !sub) return null;
  return (
    <span className="min-w-0 truncate text-text-secondary" title={[who, sub].filter(Boolean).join(" · ")}>
      {who && <span className={cn(sub && "font-medium text-foreground")}>{who}</span>}
      {sub && <span className="text-muted-foreground"> {sub}</span>}
    </span>
  );
}

// an account's line: who, warming its window when it isn't running, the
// plan at the end, and on a card of several its fold
function AccountLine({ a, v, fold }: { a: Allowance; v: CardView; fold?: { open: boolean; onFold: () => void } }) {
  const plan = planText(a);
  return (
    <div className="flex min-h-5 min-w-0 items-center gap-1.5 text-2xs">
      <Who a={a} />
      {warmable(a, v.s, v.now) && <Warm a={a} />}
      {plan && <span className="ml-auto shrink-[100] truncate text-muted-foreground" title={plan}>{plan}</span>}
      {fold && (
        <button
          type="button"
          aria-expanded={fold.open}
          title={fold.open ? "收起这个账号" : "展开这个账号"}
          aria-label={`${fold.open ? "收起" : "展开"} ${a.alias || a.user}`}
          className={cn("-my-1 flex size-5 shrink-0 cursor-pointer items-center justify-center rounded-sm text-text-faint transition-colors hover:bg-foreground/[.06] hover:text-foreground", !plan && "ml-auto")}
          onClick={fold.onFold}
        >
          <ChevronDown className={cn("size-3 transition-transform duration-200", fold.open && "rotate-180")} />
        </button>
      )}
    </div>
  );
}

// one account of several: its line, then its figures, in full or in brief;
// all in brief while the card is (shut), its own fold then put away
function AccountPart({ a, subs, v, shut }: { a: Allowance; subs: Allowance[]; v: CardView; shut: boolean }) {
  const open = subs.length === 1 || isOpen(a, subs, v);
  return (
    <div className="flex min-w-0 flex-col gap-2.5 py-2.5 first:pt-0 last:pb-0">
      <AccountLine a={a} v={v} fold={subs.length > 1 && !shut ? { open, onFold: () => v.setFolded([a], !open) } : undefined} />
      <AccountBody a={a} v={v} brief={shut || !open} />
    </div>
  );
}

// a text action at a card's foot
function FootButton({ children, open, onClick }: { children: string; open?: boolean; onClick: () => void }) {
  return (
    <button type="button" aria-expanded={open} className="-mx-1.5 self-start cursor-pointer rounded-sm px-1.5 py-0.5 text-xs text-text-secondary transition-colors hover:bg-foreground/[.06] hover:text-foreground" onClick={onClick}>
      {children}
    </button>
  );
}

// Accounts are a provider's accounts on its card, a hairline between each:
// the one that answered last in full, the rest in brief, each folding on
// its own; the card's foot opens the rest or folds them back, and past
// ACCTS_FOLD accounts shows the rest of them. The card shut, every one is
// in brief and the foot folds away.
function Accounts({ subs, v, shut }: { subs: Allowance[]; v: CardView; shut: boolean }) {
  const many = subs.length > ACCTS_FOLD && !v.allShown.includes(subs[0].provider);
  const shown = many ? subs.filter((a, i) => i < ACCTS_SHOWN || isOpen(a, subs, v)) : subs;
  const closed = shown.filter((a) => !isOpen(a, subs, v));
  const pick = lastServed(subs);
  return (
    <div className="flex min-w-0 flex-col">
      <div className="flex min-w-0 flex-col divide-y divide-border/70">
        {shown.map((a) => (
          <AccountPart key={acctKey(a)} a={a} subs={subs} v={v} shut={shut} />
        ))}
      </div>
      {subs.length > 1 && (
        <Fold open={!shut} className="flex flex-wrap gap-x-3 pt-2">
          {closed.length > 0 ? (
            <FootButton onClick={() => v.setFolded(closed, true)}>{closed.length === shown.length ? `展开全部 ${closed.length} 个账号` : `展开其余 ${closed.length} 个账号`}</FootButton>
          ) : (
            shown.length > 1 && <FootButton open onClick={() => v.setFolded(subs.filter((a) => a !== pick), false)}>收起其他账号</FootButton>
          )}
          {subs.length > ACCTS_FOLD && (
            <FootButton open={!many} onClick={() => v.setAllShown(subs[0].provider, many)}>{many ? `显示另外 ${subs.length - shown.length} 个账号` : `只显示前 ${ACCTS_SHOWN} 个账号`}</FootButton>
          )}
        </Fold>
      )}
    </div>
  );
}

// the card's head: its logo (the drag handle where cards can be dragged),
// its name, how many accounts it holds, and at its end its actions: fold
// it, read it again, its menu
function Head({ icon, name, count, handle, actions }: { icon: string; name: string; count?: number; handle?: Handle; actions?: ReactNode }) {
  const logo = <ProviderIcon name={icon} className="size-[17px]" />;
  return (
    <div className="flex h-5 min-w-0 items-center gap-[7px]">
      {handle ? handle(logo) : logo}
      <span className="min-w-0 truncate text-ctl font-semibold">{name}</span>
      {count !== undefined && count > 1 && <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">{count} 个账号</span>}
      <span className="ml-auto flex shrink-0 items-center gap-0.5">{actions}</span>
    </div>
  );
}

// CardFrame is a card of the grid, as tall as the row it stands in
export function CardFrame({ children }: { children: ReactNode }) {
  return <div className="@container flex h-full min-w-0 flex-col gap-2.5 rounded-card border bg-card px-3 pt-2.5 pb-3">{children}</div>;
}

// foldable is whether a card holds more than its meters to fold away
const foldable = (subs: Allowance[]) => subs.length > 1 || subs.some((a) => a.windows.length > 0 || !!a.balanceTrend || !!a.daily || (a.provider === "codex" && !!a.user));

// one provider's accounts on a card: the one's line and figures, or the
// several one under another
function ProviderAccounts({ subs, v, shut }: { subs: Allowance[]; v: CardView; shut: boolean }) {
  const one = subs.length === 1 ? subs[0] : null;
  if (!one) return <Accounts subs={subs} v={v} shut={shut} />;
  return (
    <>
      {(one.alias || one.user || planText(one) || warmable(one, v.s, v.now)) && <AccountLine a={one} v={v} />}
      <AccountBody a={one} v={v} brief={shut} />
    </>
  );
}

// QuotaCard is a provider's card: one account's figures, or several
// accounts' one under another; then the providers shown inside it, each
// under its own small head with its own refresh. Its head reads it again
// and folds it to its meters (kept by provider), its fold's arrow turning
// as the rest eases away.
export function QuotaCard({ g, v, handle, menu }: { g: CardGroup; v: CardView; handle?: Handle; menu?: ReactNode }) {
  const shut = v.shut.includes(g.provider);
  const all = [...g.subs, ...g.bound.flat()];
  const one = g.subs.length === 1 ? g.subs[0] : null;
  return (
    <CardFrame>
      <div>
        <Head
          icon={g.icon}
          name={g.name}
          count={g.subs.length}
          handle={handle}
          actions={
            <>
              {foldable(all) && (
                <HeadButton label={`${shut ? "展开" : "收起"} ${g.name} 的卡片`} title={shut ? "展开卡片" : "收起卡片，只看额度条"} aria-expanded={!shut} onClick={() => v.setShut(g.provider, !shut)}>
                  <ChevronDown className={cn("size-3.5 transition-transform duration-200 ease-[cubic-bezier(.2,.8,.2,1)]", !shut && "rotate-180")} />
                </HeadButton>
              )}
              <Refresh provider={g.provider} name={g.name} subs={g.subs} now={v.now} />
              {menu}
            </>
          }
        />
        {one && (one.alias || one.user || planText(one) || warmable(one, v.s, v.now)) && (
          <div className="mt-1.5">
            <AccountLine a={one} v={v} />
          </div>
        )}
      </div>
      {one ? <AccountBody a={one} v={v} brief={shut} /> : <Accounts subs={g.subs} v={v} shut={shut} />}
      {g.bound.map((subs) => (
        <div key={subs[0].provider} className="flex min-w-0 flex-col gap-2.5 border-t border-border/70 pt-2.5">
          <div className="flex min-w-0 items-center gap-1.5 text-xs font-medium">
            <ProviderIcon name={subs[0].icon} className="size-3.5" />
            <span className="truncate">{subs[0].name}</span>
            <span className="ml-auto" />
            <Refresh provider={subs[0].provider} name={subs[0].name} subs={subs} now={v.now} />
          </div>
          <ProviderAccounts subs={subs} v={v} shut={shut} />
        </div>
      ))}
    </CardFrame>
  );
}

export { Figure, Head };
