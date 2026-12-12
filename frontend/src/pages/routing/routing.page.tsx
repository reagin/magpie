import { useState } from "react";
import { Link } from "react-router";
import { ChevronRight } from "lucide-react";
import { ListSkeleton } from "@/components/list";
import { Button } from "@/components/ui/button";
import { RegionError } from "@/components/region-state";
import { useArrive } from "@/hooks/use-arrive";
import { cn } from "cn";
import { AccountsCard } from "./accounts-card";
import { stateOf } from "./explain";
import { RequestList } from "./request-list";
import { Stage } from "./stage";
import { useTrace } from "./use-trace";

const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });

// RoutingPage is the gateway's routing as it happens: the newest request
// drawn on the stage with how it was routed, every request kept under it,
// and each account or key as those requests found it.
export function RoutingPage() {
  const { routes, totals, error, loading } = useTrace();
  const [picked, setPicked] = useState<number | null>(null);
  const pinned = picked !== null ? routes.find((r) => r.id === picked) ?? null : null;
  const shown = pinned ?? routes[0] ?? null;
  const live = routes.some((r) => !r.done);
  const arrive = useArrive(loading ? null : routes.map((r) => String(r.id)));
  const lastFailed = routes.find((r) => stateOf(r) === "bad");
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-4 pb-4 *:shrink-0">
      <div className="flex min-h-8 shrink-0 items-center gap-2 text-xs text-muted-foreground">
        {pinned ? (
          <>
            <span className="text-foreground tabular-nums">{clock.format(new Date(pinned.time))} 的请求</span>
            <Button variant="ghost" size="sm" onClick={() => setPicked(null)}>回到实时</Button>
          </>
        ) : (
          <span className="flex items-center gap-2">
            <i aria-hidden className={cn("size-1.5 rounded-full", error ? "bg-destructive" : "bg-success", live && "animate-pulse")} />
            实时 · 网关正在做的决定
          </span>
        )}
        <Button variant="ghost" size="sm" className="ml-auto" asChild>
          <Link to="/groups">
            路由组
            <ChevronRight className="size-3" />
          </Link>
        </Button>
      </div>
      {error && !routes.length && !loading ? (
        <RegionError title="读取路由失败" error={error} />
      ) : (
        <>
          <Stage route={shown} totals={totals} loading={loading} pinned={!!pinned} onLive={() => setPicked(null)} onLastFailed={lastFailed ? () => setPicked(lastFailed.id) : undefined} />
          {loading ? <ListSkeleton rows={5} /> : <RequestList routes={routes} picked={pinned?.id ?? null} onPick={setPicked} arrive={arrive} />}
          <AccountsCard routes={routes} />
        </>
      )}
    </div>
  );
}
