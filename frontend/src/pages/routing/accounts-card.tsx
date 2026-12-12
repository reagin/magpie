import { Link } from "react-router";
import type { TraceRoute, Weighed } from "@/api/trace.api";
import { List, SectionLabel } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import { StatusMark, type Status } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { formatAgo, formatInt } from "@/utils/format";
import { seatOf, tryOk } from "./explain";

type Tally = { key: string; seat: Weighed; tried: number; answered: number; failed: number; limited: number; lastOk?: string; last: Status };

// tally counts what each account or key did over the requests kept: a
// provider asked as a whole counts by its model, an account or a key by
// itself
function tally(routes: TraceRoute[]): Tally[] {
  const by = new Map<string, Tally>();
  // oldest first, so the last state is the newest
  for (const r of [...routes].reverse()) {
    for (const t of r.tries) {
      if (!t.done) continue;
      const seat = seatOf(r, t);
      if (!seat) continue;
      const key = seat.kind === "provider" ? `${seat.id}\u0000${seat.model}` : seat.id;
      const n = by.get(key) ?? { key, seat, tried: 0, answered: 0, failed: 0, limited: 0, last: "off" as Status };
      n.tried++;
      if (tryOk(t)) {
        n.answered++;
        n.lastOk = t.start;
        n.last = "ok";
      } else if (t.fail !== "canceled") {
        if (t.fail === "rate" || t.status === 429) n.limited++;
        else n.failed++;
        n.last = t.rest ? "warn" : "fail";
      }
      by.set(key, n);
    }
  }
  return [...by.values()].sort((a, b) => a.seat.name.localeCompare(b.seat.name) || b.tried - a.tried);
}

// AccountsCard is each account or key as the requests kept found it: how
// often it was asked, answered, failed or was rate limited, and when it
// last answered.
export function AccountsCard({ routes }: { routes: TraceRoute[] }) {
  const rows = tally(routes);
  if (!rows.length) return null;
  return (
    <section className="flex flex-col gap-1.5">
      <SectionLabel
        aside={
          <Button variant="ghost" size="sm" asChild>
            <Link to="/usage">查看用量</Link>
          </Button>
        }
      >
        账号与密钥
      </SectionLabel>
      <List>
        {rows.map((n) => {
          const own = n.seat.kind === "provider" ? n.seat.model : n.seat.who || n.seat.user || n.seat.id;
          const parts = [`尝试 ${formatInt(n.tried)}`, `应答 ${formatInt(n.answered)}`];
          if (n.failed) parts.push(`${formatInt(n.failed)} 失败`);
          if (n.limited) parts.push(`${formatInt(n.limited)} 限流`);
          if (n.lastOk) parts.push(`最近应答 ${formatAgo(n.lastOk)}`);
          return (
            <div key={n.key} className="flex min-h-12 items-center gap-3 py-[7px] pr-3 pl-3.5">
              <span className="flex w-3 shrink-0 justify-center">
                <StatusMark status={n.last} />
              </span>
              <ProviderIcon name={n.seat.icon} className="size-4" />
              <div className="min-w-0 flex-1">
                <div className="flex min-w-0 items-baseline gap-1.5 text-sm">
                  <span className="truncate font-medium">{n.seat.name}</span>
                  <span className="truncate text-muted-foreground">{own}</span>
                </div>
                <div className="mt-px truncate text-sub text-muted-foreground tabular-nums">{parts.join(" · ")}</div>
              </div>
            </div>
          );
        })}
      </List>
    </section>
  );
}
