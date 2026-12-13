import { useQuery } from "@tanstack/react-query";
import { getAllowances, type Allowance, type QuotaWindow } from "@/api/usage.api";
import { ProviderIcon } from "@/components/provider-icon";
import { cn } from "cn";
import { formatPct } from "@/utils/format";

const at = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false });

// when a window starts over, by how far off it is
function resetOf(w: QuotaWindow): string {
  if (w.notReadSince) return "已重置，尚未读取";
  if (!w.resetsAt) return "";
  const ms = new Date(w.resetsAt).getTime() - Date.now();
  if (ms <= 0) return "即将重置";
  const h = ms / 3_600_000;
  if (h < 1) return `${Math.max(1, Math.round(ms / 60_000))} 分钟后重置`;
  if (h < 24) return `${Math.round(h)} 小时后重置`;
  return `${at.format(new Date(w.resetsAt))} 重置`;
}

// the meter's colour by how much is used: the data scale runs from the
// first chart colour to the warning and danger colours near the end
const meter = (used: number) => (used >= 90 ? "bg-destructive" : used >= 70 ? "bg-warning" : "bg-chart-1");

// one window: its name, how much is left as a bar, and when it resets
function Window({ w }: { w: QuotaWindow }) {
  if (w.text) {
    return (
      <div className="grid grid-cols-[minmax(0,7rem)_minmax(0,1fr)] items-center gap-3 text-xs">
        <span className="truncate text-muted-foreground">{w.name}</span>
        <span className="truncate">{w.display}</span>
      </div>
    );
  }
  const used = Math.max(0, Math.min(100, w.used));
  const unknown = !!w.notReadSince;
  return (
    <div className="grid grid-cols-[minmax(0,7rem)_minmax(0,1fr)_3rem] items-center gap-x-3 gap-y-0.5 text-xs">
      <span className="truncate text-muted-foreground" title={w.name}>{w.name}</span>
      <span className="h-1.5 overflow-hidden rounded-full bg-foreground/[.07]" aria-hidden>
        {!w.unlimited && !unknown && <i className={cn("block h-full rounded-full", meter(used))} style={{ width: `${used}%` }} />}
      </span>
      <span className="text-right font-medium tabular-nums">{w.unlimited ? "不限" : unknown ? "—" : formatPct(used / 100)}</span>
      <span />
      <span className="col-span-2 truncate text-2xs text-text-faint">{[w.display, resetOf(w)].filter(Boolean).join(" · ")}</span>
    </div>
  );
}

function Account({ a }: { a: Allowance }) {
  const err = a.error || a.readError;
  return (
    <div className="flex min-w-0 flex-col gap-2.5 p-3.5">
      <div className="flex min-w-0 items-center gap-2.5">
        <ProviderIcon name={a.icon} />
        <div className="min-w-0 flex-1">
          <div className="truncate text-sm font-medium">{a.name}{a.plan && <span className="ml-1.5 text-xs font-normal text-muted-foreground">{a.plan}</span>}</div>
          {a.user && <div className="truncate text-sub text-muted-foreground">{a.user}</div>}
        </div>
        {a.balance && <span className="shrink-0 text-sm font-semibold tabular-nums">{a.balance}</span>}
      </div>
      {a.windows.length > 0 && <div className="flex flex-col gap-2">{a.windows.map((w) => <Window key={w.name} w={w} />)}</div>}
      {err && <p className="truncate text-xs text-destructive" title={err}>{err}</p>}
    </div>
  );
}

// Allowances is what each subscription account and key has left: its
// windows as meters with when they reset, or its balance; none when no
// account reports any.
export function Allowances() {
  const q = useQuery({ queryKey: ["usage", "allowances"], queryFn: ({ signal }) => getAllowances(signal), refetchInterval: 60_000 });
  const list = q.data ?? [];
  if (!list.length) return null;
  return (
    <section className="@container flex flex-col overflow-hidden rounded-card border bg-card">
      <div className="flex min-h-11 items-center gap-2 border-b border-hairline px-3.5 py-1.5">
        <span className="text-sm font-semibold">额度与余额</span>
      </div>
      <div className="-mr-px -mb-px grid grid-cols-1 *:border-r *:border-b *:border-hairline @2xl:grid-cols-2 @5xl:grid-cols-3">
        {list.map((a) => <Account key={`${a.provider}|${a.user ?? ""}|${a.name}`} a={a} />)}
      </div>
    </section>
  );
}
