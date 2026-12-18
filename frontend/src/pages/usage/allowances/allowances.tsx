import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Eye } from "lucide-react";
import { arrangeUsage, setQuotaLeft } from "@/api/settings.api";
import { getQuotaHistory, type Allowance, type Period, type Slice } from "@/api/usage.api";
import { SectionLabel } from "@/components/list";
import { Segmented } from "@/components/segmented";
import { SortableList } from "@/components/sortable-list";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useAllowances } from "@/hooks/use-allowances";
import { useMoney } from "@/hooks/use-money";
import { useSettings, useSettingsChange } from "@/hooks/use-settings";
import { formatInt, formatTokens } from "@/utils/format";
import { windowName } from "@/utils/quota";
import { historyKey, whoOf } from "./account-parts";
import { acctKey, groupCards, hideKey, RANGES, spendKey, type CardGroup, type Range } from "./allowances.utils";
import { CardMenu, SpentMenu, type Arrange } from "./card-menu";
import { CardFrame, Figure, Head, QuotaCard, type CardView } from "./quota-card";
import { QuotaTable } from "./quota-table";
import { useKept } from "./use-kept";

// useQuotaHistory is what was left of every account's windows over the
// last 45 days, read again as the cards are
function useQuotaHistory(since: number) {
  const q = useQuery({ queryKey: historyKey, queryFn: ({ signal }) => getQuotaHistory(45, signal), staleTime: 60_000 });
  const qc = useQueryClient();
  useEffect(() => {
    if (since) qc.invalidateQueries({ queryKey: historyKey });
  }, [since, qc]);
  return q.data ?? [];
}

// useNow is the time, again every 30 s, for the cards' "3 分钟前更新"
function useNow() {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 30_000);
    return () => clearInterval(t);
  }, []);
  return now;
}

const isRange = (v: unknown) => RANGES.some((r) => r.value === v);
const isView = (v: unknown) => v === "cards" || v === "table";
const isRecord = (v: unknown) => !!v && typeof v === "object" && !Array.isArray(v);
const isList = (v: unknown) => Array.isArray(v);

// a provider that tells no balance or allowance: what the period's calls
// to it cost (their count while none is priced), and their tokens
function Spent({ s, handle, menu }: { s: Slice; handle?: Parameters<typeof Head>[0]["handle"]; menu: React.ReactNode }) {
  const money = useMoney();
  const priced = s.cost > 0 || !s.unpriced;
  const tokens = s.input + s.output;
  return (
    <CardFrame>
      <div>
        <Head icon={s.icon ?? s.id} name={s.name ?? s.id} handle={handle} actions={menu} />
        <p className="mt-1.5 truncate text-2xs text-text-secondary">{[`${formatInt(s.calls)} 个请求`, tokens > 0 && `${formatTokens(tokens)} token`].filter(Boolean).join(" · ")}</p>
      </div>
      <Figure label={priced ? "费用" : "请求"} value={priced ? money(s.cost, s.id) : `${formatInt(s.calls)} 个`} />
    </CardFrame>
  );
}

// Hidden is the line under the cards when any are left out of the
// Overview: how many, each to show again, and all of them
function Hidden({ items, onShow }: { items: { key: string; name: string; row: boolean }[]; onShow: (keys: string[]) => void }) {
  if (!items.length) return null;
  return (
    <div className="flex items-center gap-1 px-0.5 text-2xs text-text-faint">
      <span>已从概览中隐藏 {items.length} 项</span>
      <DropdownMenu>
        <DropdownMenuTrigger className="cursor-pointer rounded-sm px-1.5 py-0.5 text-xs text-text-secondary outline-none hover:bg-foreground/[.06] hover:text-foreground focus-visible:bg-foreground/[.06]">显示…</DropdownMenuTrigger>
        <DropdownMenuContent align="start" className="max-h-80 min-w-48 overflow-y-auto">
          {items.map((it) => (
            <DropdownMenuItem key={it.key} onSelect={() => onShow([it.key])}>
              <Eye />
              <span className="truncate">{it.name}</span>
              {it.row && <span className="ml-auto pl-3 text-2xs text-muted-foreground">额度行</span>}
            </DropdownMenuItem>
          ))}
          {items.length > 1 && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuItem onSelect={() => onShow(items.map((it) => it.key))}>全部显示</DropdownMenuItem>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );
}

type Item = { id: string; g?: CardGroup; s?: Slice };

// Allowances is what each provider has, a card each under the section's
// name: an account's or key's windows as meters with when they reset and
// their pace, their curve, its balance, and its say on reset cards and
// credits; a provider's several accounts on one card, the one that
// answered last in full; a provider that tells neither, what the period's
// calls to it (providers) cost. The cards are dragged into the order kept
// in the settings, hidden from the Overview, or shown inside another
// provider's card; or drawn as a table. The section's row picks used or
// left, cards or table, and how far back the curves go. The cards stand in
// as many equal columns as fit at 20rem, each card one column wide however
// few there are, so every provider's card is the same width; the cards of
// a row are as tall as its tallest, folded or open. None while there is
// nothing of either.
export function Allowances({ providers = [], accounts = [], period }: { providers?: Slice[]; accounts?: Slice[]; period: Period }) {
  const q = useAllowances(true);
  const settings = useSettings().data;
  const flip = useSettingsChange("切换额度显示失败", setQuotaLeft);
  const arrange = useSettingsChange("调整额度卡片失败", arrangeUsage);
  const history = useQuotaHistory(q.dataUpdatedAt);
  const now = useNow();
  const [range, setRange] = useKept<Range>("quotaRange", "cycle", isRange);
  const [view, setView] = useKept<"cards" | "table">("quotaView", "cards", isView);
  const [folded, setFoldedKept] = useKept<Record<string, boolean>>("usageAccounts", {}, isRecord);
  const [allShown, setAllShownKept] = useKept<string[]>("usageAcctsAll", [], isList);
  const [shut, setShutKept] = useKept<string[]>("usageCardsShut", [], isList);
  const [picks, setPicks] = useState<Record<string, string>>({});
  const list = useMemo(() => q.data ?? [], [q.data]);
  const order = settings?.usageOrder ?? [];
  const cardsHidden = new Set(settings?.usageCardsHidden ?? []);
  const rowsHidden = new Set(settings?.usageWindowsHidden ?? []);
  const has = new Set(list.map((a) => a.provider));
  const spentAll = providers.filter((s) => s.calls > 0 && !has.has(s.id));
  const shownList = list.filter((a) => !cardsHidden.has(hideKey(a)));
  const groups = groupCards(shownList, settings?.usageBound ?? {});
  const spent = spentAll.filter((s) => !cardsHidden.has(spendKey(s.id)));
  const rank = (id: string) => {
    const i = order.indexOf(id);
    return i < 0 ? order.length : i;
  };
  const items: Item[] = [...groups.map((g) => ({ id: g.provider, g })), ...spent.map((s) => ({ id: s.id, s }))]
    .map((it, i) => ({ it, i }))
    .sort((x, y) => rank(x.it.id) - rank(y.it.id) || x.i - y.i)
    .map((x) => x.it);
  const ids = useMemo(() => items.map((it) => it.id), [items.map((it) => it.id).join("\n")]); // eslint-disable-line react-hooks/exhaustive-deps
  if (!list.length && !spentAll.length) return null;

  const left = !!settings?.quotaLeft;
  const hide = settings?.cardHide ?? [];
  const metered = list.some((a) => a.windows.some((w) => !w.text));
  const act: Arrange = {
    hideCards: (keys) => arrange.mutate({ cardsHidden: [...new Set([...cardsHidden, ...keys])] }),
    hideRows: (keys) => arrange.mutate({ windowsHidden: [...new Set([...rowsHidden, ...keys])] }),
    bind: (from, to) => arrange.mutate({ bound: { from, to } }),
  };
  const show = (keys: string[]) => {
    const cards = [...cardsHidden].filter((k) => !keys.includes(k));
    const rows = [...rowsHidden].filter((k) => !keys.includes(k));
    arrange.mutate({ cardsHidden: cards, windowsHidden: rows });
  };
  const view_: CardView = {
    left,
    hide,
    now,
    s: settings,
    range,
    period,
    hiddenRows: rowsHidden,
    linesOf: (a: Allowance) => history.find((h) => h.provider === a.provider && (h.user ?? "").toLowerCase() === (a.user ?? "").toLowerCase())?.lines ?? [],
    ownOf: (a: Allowance) => accounts.filter((g) => g.provider === a.provider && (!a.user || (g.account ?? "").toLowerCase() === a.user.toLowerCase())).reduce((n, g) => n + (g.own?.calls ?? 0), 0),
    folded,
    setFolded: (accts, open) => setFoldedKept({ ...folded, ...Object.fromEntries(accts.map((a) => [acctKey(a), open])) }),
    allShown,
    setAllShown: (p, on) => setAllShownKept(on ? [...new Set([...allShown, p])] : allShown.filter((x) => x !== p)),
    shut,
    setShut: (p, on) => setShutKept(on ? [...new Set([...shut, p])] : shut.filter((x) => x !== p)),
    picks,
    setPick: (a, id) => {
      const next = { ...picks };
      if (id) next[acctKey(a)] = id;
      else delete next[acctKey(a)];
      setPicks(next);
    },
  };

  // what was left out, by name where a card here still has it
  const providerName = new Map([...list.map((a) => [a.provider, a.name] as const), ...providers.map((s) => [s.id, s.name ?? s.id] as const)]);
  const hiddenItems = [
    ...list.filter((a) => cardsHidden.has(hideKey(a))).map((a) => ({ key: hideKey(a), name: a.user || a.alias ? `${a.name} · ${whoOf(a)}` : a.name, row: false })),
    ...spentAll.filter((s) => cardsHidden.has(spendKey(s.id))).map((s) => ({ key: spendKey(s.id), name: s.name ?? s.id, row: false })),
    ...[...rowsHidden]
      .map((k) => {
        const at = k.indexOf("|");
        const p = k.slice(0, at);
        return has.has(p) ? { key: k, name: `${providerName.get(p) ?? p} · ${windowName(k.slice(at + 1))}`, row: true } : null;
      })
      .filter((x): x is { key: string; name: string; row: boolean } => !!x),
  ];
  // a card shown inside another's goes to one with no card inside it, never
  // to one shown inside another itself
  const bound = settings?.usageBound ?? {};
  const into = (g: CardGroup) => groups.filter((x) => x.provider !== g.provider && !bound[x.provider]).map((x) => ({ provider: x.provider, name: x.name, icon: x.icon }));
  const title = list.length && spentAll.length ? "额度与用量" : list.length ? "额度" : "供应商用量";
  const draggable = items.length > 1;

  const card = (id: string, handle?: Parameters<typeof Head>[0]["handle"]) => {
    const it = items.find((x) => x.id === id);
    if (!it) return null;
    if (it.g) return <QuotaCard g={it.g} v={view_} handle={handle} menu={<CardMenu g={it.g} into={into(it.g)} act={act} />} />;
    const s = it.s!;
    return <Spent s={s} handle={handle} menu={<SpentMenu name={s.name ?? s.id} onHide={() => act.hideCards([spendKey(s.id)])} />} />;
  };
  const grid = "grid grid-cols-[repeat(auto-fill,minmax(min(100%,20rem),1fr))] gap-2";

  return (
    <section className="flex flex-col gap-1">
      <SectionLabel
        aside={
          <div className="flex min-w-0 items-center gap-2">
            {view === "cards" && list.length > 0 && (
              <Select value={range} onValueChange={(v) => setRange(v as Range)}>
                <SelectTrigger size="sm" aria-label="走势范围" title="额度与余额走势画多久的读数" className="bg-transparent hover:bg-pill">
                  <span className="text-muted-foreground">走势</span>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent align="end">
                  {RANGES.map((r) => (
                    <SelectItem key={r.value} value={r.value}>
                      {r.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
            {items.length > 0 && list.length > 0 && (
              <Segmented
                size="sm"
                label="额度的展示方式"
                value={view}
                onChange={(v) => setView(v as "cards" | "table")}
                items={[
                  { value: "cards", label: "卡片" },
                  { value: "table", label: "表格", title: "每个账号一行，便于对比很多账号" },
                ]}
              />
            )}
            {metered && (
              <Segmented
                size="sm"
                label="额度显示"
                value={left ? "left" : "used"}
                onChange={(v) => flip.mutate(v === "left")}
                items={[
                  { value: "used", label: "已用", title: "显示每个额度窗口用了多少" },
                  { value: "left", label: "剩余", title: "显示每个额度窗口还剩多少" },
                ]}
              />
            )}
          </div>
        }
      >
        {title}
      </SectionLabel>
      {view === "table" && groups.length > 0 ? (
        <QuotaTable groups={items.flatMap((it) => (it.g ? [it.g] : []))} left={left} />
      ) : draggable ? (
        <SortableList
          grid
          ids={ids}
          className={grid}
          itemLabel={(id) => providerName.get(id) ?? id}
          onReorder={(next) => arrange.mutate({ order: next })}
          renderItem={(id, handle) => card(id, handle)}
        />
      ) : (
        items.length > 0 && <div className={grid}>{card(items[0].id)}</div>
      )}
      <Hidden items={hiddenItems} onShow={show} />
    </section>
  );
}
