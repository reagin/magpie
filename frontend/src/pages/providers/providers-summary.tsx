import type { Provider } from "@/api/providers.api";
import type { Allowance, UsageState } from "@/api/usage.api";
import { Readout } from "@/components/readout";
import { callsHint } from "@/constants/counts";
import { useMoney } from "@/hooks/use-money";
import { formatInt, formatPct, formatTokens } from "@/utils/format";
import { windowName } from "@/utils/quota";
import { cardOf, issuesOf } from "./provider-facts";

// ProvidersSummary is the providers at a glance: how many serve, what
// they served and cost today, the fullest allowance window, and how many
// need a look.
export function ProvidersSummary({ providers, usage, allowances }: { providers: Provider[]; usage?: UsageState; allowances: Allowance[] }) {
  const money = useMoney();
  const on = providers.filter((p) => !p.off);
  const ready = on.filter((p) => p.ready).length;
  const fullest = allowances
    .flatMap((a) => a.windows.filter((w) => !w.text && !w.unlimited && !w.notReadSince).map((w) => ({ a, w })))
    .sort((x, y) => y.w.used - x.w.used)[0];
  // each provider's issues, as its row says them
  const issues = providers.map((p) => ({ p, issues: issuesOf(p, cardOf(p, allowances.filter((a) => a.provider === p.id))) })).filter((x) => x.issues.length > 0);
  const failRate = usage?.calls ? usage.errors / usage.calls : 0;
  return (
    <div className="@container shrink-0 overflow-hidden rounded-card border bg-card">
      <div className="grid grid-cols-2 gap-px bg-hairline *:bg-card @xl:grid-cols-3 @5xl:grid-cols-6">
        <Readout value={`${formatInt(ready)} / ${formatInt(providers.length)}`} label="可用供应商" sub={on.length < providers.length ? `${formatInt(providers.length - on.length)} 个已关闭` : "全部开启"} />
        <Readout value={formatInt(usage?.calls ?? 0)} label="今天调用" hint={callsHint} tone={failRate >= 0.2 ? "bad" : failRate >= 0.05 ? "warn" : undefined} sub={usage?.errors ? `${formatInt(usage.errors)} 次失败` : "没有失败"} />
        <Readout value={formatTokens((usage?.input ?? 0) + (usage?.output ?? 0))} label="今天 TOKEN" sub={usage ? `缓存读取 ${formatTokens(usage.cache_read)}` : ""} />
        <Readout value={usage && (usage.cost || !usage.unpriced) ? money(usage.cost) : null} empty={usage ? "未计价" : undefined} label="今天费用" sub={usage?.unpriced ? `${formatInt(usage.unpriced)} 次${usage.cost ? "未计价" : "调用的模型没有价格"}` : "全部已计价"} />
        <Readout
          value={fullest ? formatPct(fullest.w.used / 100) : null}
          label="最紧的额度"
          meter={fullest ? fullest.w.used / 100 : null}
          used
          sub={fullest ? `${fullest.a.name} · ${windowName(fullest.w.name)}` : "没有账号报告额度"}
        />
        <Readout value={formatInt(issues.length)} label="需要处理" tone={issues.length ? "warn" : undefined} sub={issues.length ? `${issues[0].p.name}：${issues[0].issues[0].text}` : "都正常"} />
      </div>
    </div>
  );
}
