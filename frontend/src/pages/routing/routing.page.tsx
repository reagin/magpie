import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router";
import { ChevronRight, Route } from "lucide-react";
import type { Group } from "@/api/groups.api";
import { getHistory, getRoute, type Trace, type TraceRoute } from "@/api/trace.api";
import type { Opener } from "@/components/name-link";
import { Page, PageBar } from "@/components/page";
import { Button } from "@/components/ui/button";
import { RegionEmpty, RegionError } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useArrive, type Arrive } from "@/hooks/use-arrive";
import { stateOf } from "@/components/route";
import { cn } from "cn";
import { formatAxis, formatInt } from "@/utils/format";
import { dayOf } from "@/utils/links";
import { GroupDialog, GroupRemoveDialog, useGroups } from "@/pages/groups";
import { ProviderSheet, type Editing } from "@/pages/providers/editor";
import { useProviders } from "@/pages/providers/use-providers";
import { AccountsCard } from "./accounts-card";
import { RequestList } from "./request-list";
import { Stage } from "./stage";
import { useTrace } from "./use-trace";

const dayName = new Intl.DateTimeFormat("zh-CN", { month: "long", day: "numeric", weekday: "short" });
const parse = (d: string) => {
  const [y, m, n] = d.split("-").map(Number);
  return new Date(y, m - 1, n);
};
const live = "live";
// a past day's rows are read, not arriving: they come in still
const still: Arrive = () => () => {};
const dayShort = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric" });
// the days the requests' line lists by name; the rest are under Earlier
const shownDays = 2;
// a day as the line names it: today, yesterday, else its month and day
function dayLabel(d: string): string {
  const day = parse(d).getTime();
  const today = parse(dayOf(Date.now())).getTime();
  if (day === today) return "今天";
  if (Math.round((today - day) / 86_400_000) === 1) return "昨天";
  return dayShort.format(parse(d));
}

// a past day's counts, as the gateway's are of what it keeps
function totalsOf(routes: TraceRoute[]): Trace["totals"] {
  return { requests: routes.length, rerouted: routes.filter((r) => r.tries.length > 1).length, errors: routes.filter((r) => stateOf(r) === "bad").length };
}

// RoutingPage is the gateway's routing as it happens: the days to look at
// in its bar; the newest request drawn on the stage with how it was routed
// and why, where its time went and its context window; under it every
// request kept beside each account or key as today found it, their titles
// over their boxes and the boxes one height. A day the gateway kept a
// history of can be looked back on instead (?date=), the same blocks in
// the same places, all of that day's. A route picked is in
// the address (?route=&day=, utils/links routeHref), so a request's
// details link to it: one the gateway no longer holds is read from its
// day's history. Its record is told in its details on the Requests page,
// which the stage leads to. The providers and groups it names open their
// editors over it, so closing one comes back to where it was.
export function RoutingPage() {
  const trace = useTrace();
  const providers = useProviders();
  const groups = useGroups();
  // the provider or group a name opened; a group as it was when opened,
  // so the list read again does not reset its form
  const [provider, setProvider] = useState<Editing>(null);
  const [group, setGroup] = useState<Group | null>(null);
  const [removingGroup, setRemovingGroup] = useState<Group | null>(null);
  const openProvider: Opener = (id) => (id && providers.data?.providers.some((p) => p.id === id) ? () => setProvider({ id }) : undefined);
  const openGroup: Opener = (id) => {
    const g = groups.data?.groups.find((x) => x.id === id && !x.hidden);
    return g ? () => setGroup(g) : undefined;
  };
  const [params, setParams] = useSearchParams();
  const date = params.get("date");
  const picked = Number(params.get("route")) || null;
  const day = params.get("day") ?? undefined;
  // the days kept and today's tallies, read whatever day is looked at,
  // so the days' counts stay current and today's accounts are the
  // gateway's count of the whole day; a past day's routes on their own
  const hist = useQuery({ queryKey: ["gateway", "history", ""], queryFn: ({ signal }) => getHistory(undefined, signal), refetchInterval: 15_000 });
  const dayHist = useQuery({ queryKey: ["gateway", "history", date ?? ""], queryFn: ({ signal }) => getHistory(date ?? undefined, signal), enabled: !!date });
  // a past day's routes come as its files have them: newest first, as live
  const dayRoutes = useMemo(() => [...(dayHist.data?.routes ?? [])].sort((a, b) => Date.parse(b.time) - Date.parse(a.time) || b.id - a.id), [dayHist.data]);
  const routes = date ? dayRoutes : trace.routes;
  const loading = date ? dayHist.isPending : trace.loading;
  const totals = date ? (dayHist.data ? totalsOf(routes) : null) : trace.totals;
  const setPicked = (id: number | null) =>
    setParams((q) => {
      if (id === null) q.delete("route");
      else q.set("route", String(id));
      q.delete("day");
      return q;
    }, { replace: true });
  const setDate = (d: string) =>
    setParams((q) => {
      if (d === live) q.delete("date");
      else q.set("date", d);
      q.delete("route");
      q.delete("day");
      return q;
    }, { replace: true });
  const held = picked !== null ? routes.find((r) => r.id === picked) ?? null : null;
  const past = useQuery({
    queryKey: ["gateway", "route", picked, day],
    queryFn: ({ signal }) => getRoute(picked!, day, signal),
    enabled: picked !== null && !held && !loading,
    staleTime: Infinity,
  });
  const pinned = held ?? (picked !== null ? past.data ?? null : null);
  // a linked route the page is still reading shows as loading, not as the newest
  const reading = picked !== null && !pinned && past.isFetching;
  const shown = picked !== null ? pinned : routes[0] ?? null;
  // the gateway's live state, whatever day is looked at
  const running = trace.routes.some((r) => !r.done);
  const arrive = useArrive(loading || date ? null : routes.map((r) => String(r.id)));
  const days = hist.data?.days ?? dayHist.data?.days ?? [];
  const error = date ? dayHist.error : trace.error;
  // live, with nothing since the gateway started: one empty state, which
  // leads to today's requests where the gateway kept them
  const quiet = !date && !loading && !error && !routes.length;
  const today = days.find((d) => d.day === dayOf(Date.now()));
  // the accounts of the day looked at: today's as the gateway counts the
  // whole day, a past day's from its routes listed
  const tallies = !date || date === today?.day ? hist.data?.tallies : undefined;
  const accountsNote = tallies ? "今天" : !date ? "最近的请求" : dayHist.data?.cut ? `最近 ${formatInt(routes.length)} 个请求` : "这一天";
  // the days newest first: the latest few by name in the bar, the rest
  // under Earlier days, where the one looked at names the trigger
  const sorted = [...days].sort((a, b) => b.day.localeCompare(a.day));
  if (date && !sorted.some((d) => d.day === date)) sorted.push({ day: date, requests: 0 });
  const recent = sorted.slice(0, shownDays);
  const older = sorted.slice(shownDays);
  // the day to look at, the page's own scope at the start of its bar,
  // where using it moves nothing: live carries the gateway's state as its
  // dot, and a narrow bar leaves out the days' counts
  const olderOn = !!date && older.some((d) => d.day === date);
  const dayPick = (
    <>
      <Segmented
        label="看哪一天"
        className="min-w-0 shrink @max-sm/bar:[&_[data-note]]:hidden"
        value={date ?? live}
        onChange={setDate}
        items={[
          {
            value: live,
            label: "实时",
            icon: <i aria-hidden className={cn("size-1.5 rounded-full", trace.error ? "bg-destructive" : "bg-success", running && "animate-pulse")} />,
            title: trace.error ? "读不到网关正在做的决定" : "网关正在做的决定",
          },
          ...recent.map((d) => ({ value: d.day, label: dayLabel(d.day), note: d.requests ? formatAxis(d.requests) : undefined, title: `${dayName.format(parse(d.day))} · ${formatInt(d.requests)} 个请求` })),
        ]}
      />
      {older.length > 0 && (
        <Select value={olderOn ? date! : ""} onValueChange={setDate}>
          <SelectTrigger size="sm" aria-label="更早的日期" className="shrink-0">
            <SelectValue placeholder="更早">{olderOn ? dayShort.format(parse(date!)) : "更早"}</SelectValue>
          </SelectTrigger>
          <SelectContent>
            {older.map((d) => (
              <SelectItem key={d.day} value={d.day}>
                <span className="min-w-0 flex-1">{dayName.format(parse(d.day))}</span>
                <span className="shrink-0 pl-3 text-xs text-muted-foreground tabular-nums">{formatInt(d.requests)} 个</span>
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      )}
    </>
  );
  const aside = date ? `这一天的 ${formatInt(routes.length)} 个${dayHist.data?.cut ? "，只列出最近的" : ""}` : `网关保留的最近 ${formatInt(routes.length)} 个`;
  // a linked request the gateway no longer has, told on the stage
  const missing = picked !== null && !pinned && past.isError;
  return (
    <Page>
      <PageBar className="@container/bar gap-2">
        {dayPick}
        <Button variant="ghost" size="sm" className="ml-auto shrink-0" asChild>
          <Link to="/groups">
            路由组
            <ChevronRight className="size-3" />
          </Link>
        </Button>
      </PageBar>
      {error && !routes.length && !loading ? (
        <RegionError title="读取路由失败" error={error} />
      ) : (
        <>
          <Stage
            route={shown}
            routes={routes}
            onPick={setPicked}
            openProvider={openProvider}
            openGroup={openGroup}
            loading={loading || reading}
            back={picked !== null ? { label: date ? "回到最新" : "回到实时", go: () => setPicked(null) } : undefined}
            idle={missing ? "找不到这个请求" : undefined}
            empty={missing ? (
              <RegionError title="读取这个请求的路由失败" error={past.error} />
            ) : quiet ? (
              <RegionEmpty icon={Route} title={today?.requests ? "网关启动后还没有新的请求" : "经 magpie 的请求会在这里实时显示"}>
                {!!today?.requests && (
                  <Button variant="ghost" size="sm" className="text-primary" onClick={() => setDate(today.day)}>
                    查看今天的 {formatInt(today.requests)} 个请求
                    <ChevronRight className="size-3" />
                  </Button>
                )}
              </RegionEmpty>
            ) : undefined}
          />
          {/* the requests and the accounts side by side where there is room,
              live or looking back alike, the requests the wider so their
              columns fit, their titles on one line and their boxes one
              height, the accounts scrolling inside; quiet, both stand empty
              where their rows will come */}
          <div className="@container/lists">
            <div className="grid gap-x-3 gap-y-4 @4xl/lists:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
              <RequestList routes={routes} picked={pinned?.id ?? null} onPick={setPicked} arrive={date ? still : arrive} aside={aside} totals={totals} loading={loading} />
              <AccountsCard
                routes={routes}
                tallies={tallies}
                note={accountsNote}
                empty={tallies ? "今天还没有调用账号或密钥" : date ? "这一天没有调用账号或密钥" : "还没有调用账号或密钥"}
                loading={loading && !tallies}
                openProvider={openProvider}
              />
            </div>
          </div>
        </>
      )}
      <GroupDialog
        open={!!group}
        group={group}
        models={groups.data?.models ?? []}
        onOpenChange={(o) => !o && setGroup(null)}
        onDelete={() => setRemovingGroup(group)}
        openProvider={openProvider}
      />
      <GroupRemoveDialog group={removingGroup} onClose={() => setRemovingGroup(null)} onRemoved={() => setGroup(null)} />
      <ProviderSheet editing={provider} onEditing={setProvider} />
    </Page>
  );
}
