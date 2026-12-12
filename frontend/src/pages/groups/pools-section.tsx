import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { groupsKey, type Pool } from "@/api/groups.api";
import { providerAction, providersKey } from "@/api/providers.api";
import { List, SectionLabel } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import { Segmented } from "@/components/segmented";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { routings } from "@/constants/routings";

// how long a conversation stays on the key or account that answered it
// (provider.Affinity)
const stays = [
  { value: "", label: "自动", note: "厂商缓存仍有价值时，会话留在回答过它的账号或 Key 上：一轮之内始终保持，跨轮则在缓存新鲜时保持。" },
  { value: "session", label: "整个会话", note: "会话始终留在回答过它的账号或 Key 上，只要它仍能回答。" },
  { value: "turn", label: "一轮之内", note: "一轮之内（Agent 回传工具结果时）不换；你再次发言时，路由重新决定。" },
  { value: "off", label: "关闭", note: "每个请求都重新路由，不论之前由谁回答。" },
  { value: "strict", label: "严格", note: "会话始终留在回答它的账号或密钥上，绝不换到别的，即使超过其用量上限也一样：它被限流或额度用完时，错误直接交给 Agent。新会话照常路由。" },
];
const sinks = [{ value: "", label: "保持原位" }, { value: "sink", label: "排到最后" }];
// the routings that keep an order a member rate limited can leave
const sinkable = (r: string) => ["", "order", "drain"].includes(r);
// Radix's Select takes no "" value
const quota = "__quota";

// PoolsSection is each provider with several keys or accounts on: how it
// routes over them, how long a conversation stays on one, and where one
// rate limited goes. Every group's member routes over its provider's own.
export function PoolsSection({ pools }: { pools: Pool[] }) {
  const qc = useQueryClient();
  const set = async (p: Pool, action: "route" | "affinity" | "sink", body: Record<string, unknown>) => {
    try {
      await providerAction(action, { id: p.provider, ...body });
      await Promise.all([qc.invalidateQueries({ queryKey: groupsKey }), qc.invalidateQueries({ queryKey: providersKey })]);
    } catch (e) {
      toast.error(`更改 ${p.name} 失败`, { description: (e as Error).message });
    }
  };
  if (!pools.length) return null;
  return (
    <section className="flex flex-col gap-1.5">
      <SectionLabel aside={<span className="text-xs text-text-faint">各供应商在自己的账号或 Key 间路由</span>}>多账号 / 多 Key</SectionLabel>
      <List>
        {pools.map((p) => {
          const r = routings.find((x) => x.id === (p.routing || "")) ?? routings[0];
          const a = stays.find((x) => x.value === (p.affinity || "")) ?? stays[0];
          return (
            <div key={`${p.provider}/${p.protocol ?? ""}`} className="flex flex-col gap-2.5 px-3.5 py-3">
              <div className="flex min-w-0 items-center gap-2.5" title={p.who.join("\n")}>
                <ProviderIcon name={p.icon} />
                <span className="truncate text-sm font-medium">{p.name}</span>
                <span className="shrink-0 text-xs text-muted-foreground">{p.kind === "account" ? `${p.who.length} 个账号` : `${p.who.length} 个密钥`}</span>
              </div>
              <div className="flex flex-wrap items-center gap-x-6 gap-y-2 pl-[30px] max-sm:pl-0">
                <label className="flex items-center gap-2 text-xs whitespace-nowrap text-muted-foreground" title={r.note}>
                  路由
                  <Select value={p.routing || quota} onValueChange={(v) => set(p, "route", { routing: v === quota ? "" : v })}>
                    <SelectTrigger aria-label={`${p.name} 的路由`} className="max-w-48"><SelectValue /></SelectTrigger>
                    <SelectContent align="start">
                      {routings.map((x) => <SelectItem key={x.id || quota} value={x.id || quota} title={x.note}>{x.name}</SelectItem>)}
                    </SelectContent>
                  </Select>
                </label>
                <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground" title={a.note}>
                  <span className="whitespace-nowrap">会话保持</span>
                  <Segmented size="sm" label={`${p.name} 的会话保持`} value={p.affinity || ""} onChange={(v) => set(p, "affinity", { affinity: v })} items={stays} />
                </span>
                {sinkable(p.routing || "") && (
                  <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground" title={p.sink ? "仍有额度却被限流（429）的账号排到最后，位于此后所有未被限流的账号之后；前面的账号依次被限流后才再轮到它，负载因此轮转，而非每次回到第一个。额度用完的照常休息。此顺序保留到 magpie 重启。" : "仍有额度却被限流的账号按厂商要求休息，之后回到原位继续使用。"}>
                    <span className="whitespace-nowrap">被限流时</span>
                    <Segmented size="sm" label={`${p.name} 被限流时`} value={p.sink ? "sink" : ""} onChange={(v) => set(p, "sink", { sink: v === "sink" })} items={sinks} />
                  </span>
                )}
              </div>
            </div>
          );
        })}
      </List>
    </section>
  );
}
