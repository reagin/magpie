import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router";
import { ChevronRight, Route } from "lucide-react";
import type { Group } from "@/api/groups.api";
import { getHistory, getRoute, type Trace, type TraceRoute } from "@/api/trace.api";
import { ListSkeleton } from "@/components/list";
import type { Opener } from "@/components/name-link";
import { Page, PageBar } from "@/components/page";
import { Button } from "@/components/ui/button";
import { RegionEmpty, RegionError } from "@/components/region-state";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useArrive } from "@/hooks/use-arrive";
import { cn } from "cn";
import { formatInt } from "@/utils/format";
import { dayOf } from "@/utils/links";
import { GroupDialog, GroupRemoveDialog, useGroups } from "@/pages/groups";
import { ProviderSheet, type Editing } from "@/pages/providers/editor";
import { useProviders } from "@/pages/providers/use-providers";
import { AccountsCard } from "./accounts-card";
import { stateOf } from "./explain";
import { RequestList } from "./request-list";
import { Stage } from "./stage";
import { useTrace } from "./use-trace";

const dayName = new Intl.DateTimeFormat("zh-CN", { month: "long", day: "numeric", weekday: "short" });
const parse = (d: string) => {
  const [y, m, n] = d.split("-").map(Number);
  return new Date(y, m - 1, n);
};
const live = "live";

// a past day's counts, as the gateway's are of what it keeps
function totalsOf(routes: TraceRoute[]): Trace["totals"] {
  return { requests: routes.length, rerouted: routes.filter((r) => r.tries.length > 1).length, errors: routes.filter((r) => stateOf(r) === "bad").length };
}

// RoutingPage is the gateway's routing as it happens: the newest request
// drawn on the stage with how it was routed, every request kept under it,
// and each account or key as today found it. A day the gateway kept a
// history of can be looked back on instead (?date=). A route picked is
// in the address (?route=&day=, utils/links routeHref), so other pages
// link to one: one the gateway no longer holds is read from its day's
// history. The providers and groups it names open their editors over it,
// so closing one comes back to where it was.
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
  // today's tallies with the days kept; or a past day's routes
  const hist = useQuery({ queryKey: ["gateway", "history", date ?? ""], queryFn: ({ signal }) => getHistory(date ?? undefined, signal), refetchInterval: date ? false : 15_000 });
  // a past day's routes come as its files have them: newest first, as live
  const dayRoutes = useMemo(() => [...(hist.data?.routes ?? [])].sort((a, b) => Date.parse(b.time) - Date.parse(a.time) || b.id - a.id), [hist.data]);
  const routes = date ? dayRoutes : trace.routes;
  const loading = date ? hist.isPending : trace.loading;
  const totals = date ? (hist.data ? totalsOf(routes) : null) : trace.totals;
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
  const running = !date && routes.some((r) => !r.done);
  const arrive = useArrive(loading || date ? null : routes.map((r) => String(r.id)));
  const days = hist.data?.days ?? [];
  const error = date ? hist.error : trace.error;
  // live, with nothing since the gateway started: one empty state, which
  // leads to today's requests where the gateway kept them
  const quiet = !date && !loading && !error && !routes.length;
  const today = days.find((d) => d.day === dayOf(Date.now()));
  const aside = date ? `这一天的 ${formatInt(routes.length)} 个${hist.data?.cut ? "，只列出最近的" : ""}` : `网关保留的最近 ${formatInt(routes.length)} 个`;
  return (
    <Page>
      <PageBar className="gap-2 text-xs text-muted-foreground">
        <Select value={date ?? live} onValueChange={setDate}>
          {/* the count is the list's to compare days by; the trigger names the day alone */}
          <SelectTrigger size="sm" aria-label="看哪一天"><SelectValue>{date ? dayName.format(parse(date)) : "实时"}</SelectValue></SelectTrigger>
          <SelectContent>
            <SelectItem value={live}>实时</SelectItem>
            {days.map((d) => (
              <SelectItem key={d.day} value={d.day}>
                <span className="min-w-0 flex-1">{dayName.format(parse(d.day))}</span>
                <span className="shrink-0 pl-3 text-xs text-muted-foreground tabular-nums">{formatInt(d.requests)} 个</span>
              </SelectItem>
            ))}
            {date && !days.some((d) => d.day === date) && <SelectItem value={date}>{dayName.format(parse(date))}</SelectItem>}
          </SelectContent>
        </Select>
        {pinned ? (
          <Button variant="ghost" size="sm" onClick={() => setPicked(null)}>{date ? "回到这一天最新的" : "回到实时"}</Button>
        ) : date ? (
          <span className="min-w-0 truncate max-sm:hidden">回看这一天经过网关的请求</span>
        ) : (
          <span className="flex min-w-0 items-center gap-2 whitespace-nowrap">
            <i aria-hidden className={cn("size-1.5 rounded-full", trace.error ? "bg-destructive" : "bg-success", running && "animate-pulse")} />
            网关正在做的决定
          </span>
        )}
        <Button variant="ghost" size="sm" className="ml-auto" asChild>
          <Link to="/groups">
            路由组
            <ChevronRight className="size-3" />
          </Link>
        </Button>
      </PageBar>
      {picked !== null && !pinned && past.isError ? (
        <RegionError title="找不到这个请求的路由" error={past.error} />
      ) : error && !routes.length && !loading ? (
        <RegionError title="读取路由失败" error={error} />
      ) : (
        <>
          <Stage
            route={shown}
            openProvider={openProvider}
            openGroup={openGroup}
            routes={routes}
            loading={loading || reading}
            empty={quiet ? (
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
              the accounts as tall as the requests and scrolling inside;
              quiet, both stand empty where their rows will come */}
          <div className="@container/lists">
            <div className="grid gap-3 @4xl/lists:[&:has(>:nth-child(2))]:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
              {loading ? <ListSkeleton rows={5} /> : <RequestList routes={routes} picked={pinned?.id ?? null} onPick={setPicked} arrive={arrive} aside={aside} totals={totals} />}
              {!date && <AccountsCard routes={routes} tallies={hist.data?.tallies} openProvider={openProvider} />}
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
