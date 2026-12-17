import { useState } from "react";
import { Link } from "react-router";
import { KeyRound } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { unrest, type Tally, type TraceRoute } from "@/api/trace.api";
import { NameLink, type Opener } from "@/components/name-link";
import { ProviderIcon } from "@/components/provider-icon";
import { SectionLabel } from "@/components/list";
import { RegionEmpty, RegionLoading } from "@/components/region-state";
import { StatusMark, type Status } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { cn } from "cn";
import { formatAgo, formatInt, formatPct } from "@/utils/format";
import { failWord, seatOf, tryOk } from "@/components/route";

// a row of the card: one account or key, or a provider asked as a whole
type Row = { key: string; id: string; provider: string; name: string; own: string; icon?: string; tried: number; ok: number; fails: Record<string, number>; last?: number; rest?: Tally["rest"]; models?: string[] };

// rowsOf is the card's rows from today's tallies, the gateway's count of
// the day; without them, from the requests the page keeps
function rowsOf(tallies: Record<string, Tally> | undefined, routes: TraceRoute[]): Row[] {
  if (tallies) {
    return Object.values(tallies).map((t) => ({
      key: t.id,
      id: t.id,
      provider: t.provider,
      name: t.name || t.provider,
      own: t.kind === "provider" ? (t.models?.length ? t.models.join("、") : t.model ?? "") : t.who || t.user || t.id,
      icon: t.icon,
      tried: t.tried,
      ok: t.ok,
      fails: t.fails ?? {},
      last: t.last,
      rest: t.rest,
      models: t.models,
    }));
  }
  const by = new Map<string, Row>();
  for (const r of [...routes].reverse()) {
    for (const t of r.tries) {
      if (!t.done) continue;
      const seat = seatOf(r, t);
      if (!seat) continue;
      const key = seat.kind === "provider" ? `${seat.id}\u0000${seat.model}` : seat.id;
      const n = by.get(key) ?? { key, id: seat.id, provider: seat.provider, name: seat.name, own: seat.kind === "provider" ? seat.model : seat.who || seat.user || seat.id, icon: seat.icon, tried: 0, ok: 0, fails: {} };
      n.tried++;
      if (tryOk(t)) {
        n.ok++;
        n.last = new Date(t.start).getTime();
        n.rest = undefined;
      } else if (t.fail !== "canceled") {
        const kind = t.status === 429 ? "rate" : t.fail || "other";
        n.fails[kind] = (n.fails[kind] ?? 0) + 1;
        n.rest = t.rest;
      }
      by.set(key, n);
    }
  }
  return [...by.values()];
}

const until = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });
const resting = (x: Row) => !!x.rest && new Date(x.rest.until).getTime() > Date.now();

// a row's mark: resting, last failed, or answering
function markOf(x: Row): Status {
  if (resting(x)) return "warn";
  if (!x.tried) return "off";
  return x.ok ? "ok" : "fail";
}

// AccountsCard is each account or key as the day looked at found it: how
// often it was tried and answered, as a bar of its answered share; how it
// failed, by kind; when it last answered; and, while it rests after a
// failure, until when, with a way to ask it again now. Its rows are the
// tallies when given, else counted from routes; note says which, faint
// after its title, and empty what it says with none. Beside the requests
// it is as tall as they are, its rows scrolling inside, reading in place
// (loading). A row's provider opens its editor.
export function AccountsCard({ routes, tallies, note, empty, loading, openProvider }: { routes: TraceRoute[]; tallies?: Record<string, Tally>; note: string; empty: string; loading?: boolean; openProvider?: Opener }) {
  const qc = useQueryClient();
  const [lifting, setLifting] = useState<string | null>(null);
  const rows = rowsOf(tallies, routes).sort((a, b) => Number(resting(b)) - Number(resting(a)) || b.tried - a.tried || a.name.localeCompare(b.name));
  const lift = async (x: Row) => {
    if (lifting) return;
    setLifting(x.key);
    try {
      const { lifted } = await unrest(x.id);
      toast.success(lifted ? `${x.name} 已恢复，下个请求可以用它` : `${x.name} 已不在休息`);
      void qc.invalidateQueries({ queryKey: ["gateway", "history"] });
    } catch (e) {
      toast.error("恢复失败", { description: (e as Error).message });
    } finally {
      setLifting(null);
    }
  };
  return (
    // its title a line over its box, as the requests'; beside them, the
    // box grows to their box's height and scrolls inside, never taller
    <div className="flex min-w-0 flex-col gap-1.5">
      <SectionLabel
        className="min-h-7"
        aside={
          <div className="flex min-w-0 flex-1 items-center gap-2">
            <span className="min-w-0 truncate text-2xs text-text-faint">{note}</span>
            <span className="flex-1" />
            <Button variant="ghost" size="sm" asChild>
              <Link to="/usage">查看用量</Link>
            </Button>
          </div>
        }
      >
        账号与密钥
      </SectionLabel>
      <section className="@container flex flex-col overflow-hidden rounded-card border bg-card @4xl/lists:h-0 @4xl/lists:min-h-54 @4xl/lists:flex-1" aria-label="账号与密钥">
      {loading ? (
        <RegionLoading />
      ) : !rows.length ? (
        <RegionEmpty icon={KeyRound} title={empty} />
      ) : (
        <div className="max-h-[360px] min-h-0 flex-1 divide-y divide-hairline overflow-y-auto @4xl/lists:max-h-none">
          {rows.map((x) => {
            const failed = Object.values(x.fails).reduce((a, n) => a + n, 0);
            const share = x.tried ? x.ok / x.tried : 0;
            const parts = [`尝试 ${formatInt(x.tried)}`, `应答 ${formatInt(x.ok)}`];
            for (const [kind, n] of Object.entries(x.fails).sort((a, b) => b[1] - a[1])) parts.push(`${failWord(kind)} ${formatInt(n)}`);
            if (x.last) parts.push(`最近应答 ${formatAgo(x.last)}`);
            return (
              <div key={x.key} className="grid min-h-14 grid-cols-[12px_16px_minmax(0,1fr)_auto] items-center gap-x-3 px-3.5 py-2 @lg:grid-cols-[12px_16px_minmax(0,1fr)_minmax(0,8rem)_auto]">
                <span className="flex justify-center"><StatusMark status={markOf(x)} /></span>
                <ProviderIcon name={x.icon} className="size-4" />
                <div className="min-w-0">
                  <div className="flex min-w-0 items-baseline gap-1.5 text-sm">
                    <span className="truncate font-medium"><NameLink onOpen={openProvider?.(x.provider)}>{x.name}</NameLink></span>
                    <span className="truncate text-xs text-muted-foreground" title={x.own}>{x.own}</span>
                  </div>
                  <div className="mt-px truncate text-sub text-muted-foreground tabular-nums" title={parts.join(" · ")}>{parts.join(" · ")}</div>
                  {resting(x) && (
                    <div className="mt-px truncate text-sub text-warning" title={x.rest!.why}>
                      休息到 {until.format(new Date(x.rest!.until))}{x.rest!.status ? ` · ${x.rest!.status}` : ""}{x.rest!.failures ? ` · 连续失败 ${x.rest!.failures} 次` : ""}
                    </div>
                  )}
                </div>
                <div className="hidden items-center gap-2 @lg:flex">
                  <span className="h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-foreground/[.06]">
                    <i className={cn("block h-full rounded-full", failed ? "bg-chart-2" : "bg-chart-3")} style={{ width: `${share * 100}%` }} />
                  </span>
                  <span className="w-9 text-right text-2xs text-muted-foreground tabular-nums">{x.tried ? formatPct(share) : "—"}</span>
                </div>
                <span className="flex justify-end">
                  {resting(x) && <Button variant="ghost" size="sm" onClick={() => void lift(x)}>立即恢复</Button>}
                </span>
              </div>
            );
          })}
        </div>
      )}
    </section>
    </div>
  );
}
