import { useState } from "react";
import { Activity } from "lucide-react";
import { List } from "@/components/list";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { formatInt } from "@/utils/format";
import { RouteRow } from "./route-row";
import { useTrace } from "./use-trace";

// RoutingPage is the gateway's routing as it happens: each request, the
// model it asked for and where magpie sent it, updated live.
export function RoutingPage() {
  const { routes, totals, error, loading } = useTrace();
  const [open, setOpen] = useState<number | null>(null);
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-4 pb-4">
      <div className="flex min-h-7 shrink-0 items-center gap-1 text-xs text-muted-foreground tabular-nums">
        {totals && (
          <span>
            {formatInt(totals.requests)} 次请求 · {formatInt(totals.rerouted)} 次改道 ·{" "}
            <span className={totals.errors ? "text-destructive" : ""}>{formatInt(totals.errors)} 次失败</span>
          </span>
        )}
      </div>
      {loading ? (
        <RegionLoading />
      ) : error && routes.length === 0 ? (
        <RegionError title="读取路由失败" error={error} />
      ) : routes.length === 0 ? (
        <List><RegionEmpty icon={Activity} title="还没有请求经过网关，请求到来时会实时出现在这里" className="py-10" /></List>
      ) : (
        <List>
          {routes.map((r) => <RouteRow key={r.id} route={r} open={open === r.id} onOpen={() => setOpen((o) => (o === r.id ? null : r.id))} />)}
        </List>
      )}
    </div>
  );
}
