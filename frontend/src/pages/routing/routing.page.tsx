import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router";
import { ChevronRight } from "lucide-react";
import { getHistory, getRoute, type Trace, type TraceRoute } from "@/api/trace.api";
import { ListSkeleton } from "@/components/list";
import { Button } from "@/components/ui/button";
import { RegionError } from "@/components/region-state";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useArrive } from "@/hooks/use-arrive";
import { cn } from "cn";
import { formatInt } from "@/utils/format";
import { AccountsCard } from "./accounts-card";
import { stateOf } from "./explain";
import { RequestList } from "./request-list";
import { Stage } from "./stage";
import { useTrace } from "./use-trace";

const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
const dayClock = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
const dayName = new Intl.DateTimeFormat("zh-CN", { month: "long", day: "numeric", weekday: "short" });
// a route's time, its day too when it is not today's
const whenOf = (t: string) => (new Date(t).toDateString() === new Date().toDateString() ? clock : dayClock).format(new Date(t));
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
// history.
export function RoutingPage() {
  const trace = useTrace();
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
  const lastFailed = routes.find((r) => stateOf(r) === "bad");
  const days = hist.data?.days ?? [];
  const error = date ? hist.error : trace.error;
  const aside = date ? `这一天的 ${formatInt(routes.length)} 个${hist.data?.cut ? "，只列出最近的" : ""}` : `网关保留的最近 ${formatInt(routes.length)} 个`;
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-4 pb-4 *:shrink-0">
      <div className="flex min-h-8 shrink-0 items-center gap-2 text-xs text-muted-foreground">
        <Select value={date ?? live} onValueChange={setDate}>
          <SelectTrigger size="sm" aria-label="看哪一天"><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value={live}>实时</SelectItem>
            {days.map((d) => (
              <SelectItem key={d.day} value={d.day}>
                {dayName.format(parse(d.day))}
                <span className="text-muted-foreground tabular-nums"> · {formatInt(d.requests)} 个</span>
              </SelectItem>
            ))}
            {date && !days.some((d) => d.day === date) && <SelectItem value={date}>{dayName.format(parse(date))}</SelectItem>}
          </SelectContent>
        </Select>
        {pinned ? (
          <>
            <span className="text-foreground tabular-nums">{whenOf(pinned.time)} 的请求</span>
            <Button variant="ghost" size="sm" onClick={() => setPicked(null)}>{date ? "回到这一天最新的" : "回到实时"}</Button>
          </>
        ) : date ? (
          <span>回看这一天经过网关的请求</span>
        ) : (
          <span className="flex items-center gap-2">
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
      </div>
      {picked !== null && !pinned && past.isError ? (
        <RegionError title="找不到这个请求的路由" error={past.error} />
      ) : error && !routes.length && !loading ? (
        <RegionError title="读取路由失败" error={error} />
      ) : (
        <>
          <Stage route={shown} totals={totals} loading={loading || reading} pinned={!!pinned} onLive={() => setPicked(null)} onLastFailed={lastFailed ? () => setPicked(lastFailed.id) : undefined} />
          {loading ? <ListSkeleton rows={5} /> : <RequestList routes={routes} picked={pinned?.id ?? null} onPick={setPicked} arrive={arrive} aside={aside} />}
          {!date && <AccountsCard routes={routes} tallies={hist.data?.tallies} />}
        </>
      )}
    </div>
  );
}
