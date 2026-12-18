import { useMemo, useState } from "react";
import { Cpu, Image, Search } from "lucide-react";
import { CopyButton } from "@/components/copy-button";
import { List } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import { RegionEmpty } from "@/components/region-state";
import { Input } from "@/components/ui/input";
import { cn } from "cn";
import { ctxShort, effortSpan, infoOf, type GatewayModel } from "./gateway-models";

const badge = "inline-flex h-[18px] shrink-0 items-center rounded-xs bg-surface-2 px-[5px] text-2xs font-medium text-text-secondary tabular-nums";

// ModelsSection is every model the gateway serves, by the id a client
// sends: its reasoning levels, whether it takes images, its window, and
// the decision models System One asks. A row puts its model in Connect's
// example (a decision model in System One's), and the one the example
// shown uses is marked; past a screenful the list is searched. The list
// takes the rows' own height, the page scrolling past it.
export function ModelsSection({ models, picked, onPick }: { models: GatewayModel[]; picked: string; onPick: (m: GatewayModel) => void }) {
  const [query, setQuery] = useState("");
  const searchable = models.length >= 5;
  const shown = useMemo(() => {
    const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
    if (!searchable || !words.length) return models;
    return models.filter((m) => {
      const hay = `${m.id} ${m.name} ${m.providerName} ${m.members.join(" ")}`.toLowerCase();
      return words.every((w) => hay.includes(w));
    });
  }, [models, query, searchable]);
  return (
    <section className="flex flex-col gap-1.5">
      <div className="flex min-h-8 items-center gap-2 px-0.5">
        <span className="flex items-center gap-1 text-2xs font-semibold tracking-[.05em] whitespace-nowrap text-muted-foreground">
          模型
          {models.length > 0 && <span className="font-normal tracking-normal tabular-nums">{models.length}</span>}
        </span>
        <span className="flex-1" />
        {searchable && (
          <div className="relative w-[220px] max-sm:w-auto max-sm:flex-1">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-text-faint" />
            <Input className="h-[27px] pl-8" placeholder="查找模型…" value={query} onChange={(e) => setQuery(e.target.value)} onKeyDown={(e) => e.key === "Escape" && setQuery("")} aria-label="查找模型" title="按模型 ID、名称、供应商或模型组里的模型查找" />
          </div>
        )}
        {shown.length > 0 && (
          <CopyButton text={shown.map((m) => m.id).join("\n")} label="复制全部 ID">
            复制全部 ID
          </CopyButton>
        )}
      </div>
      <List>
        {!models.length ? (
          <RegionEmpty icon={Cpu} title="尚未暴露任何模型" />
        ) : !shown.length ? (
          <RegionEmpty icon={Search} title={`没有和“${query.trim()}”匹配的模型`} />
        ) : (
          <div>
            {shown.map((m) => {
              const sub = [m.decides && "决策模型", m.name && m.name !== m.id.split("/")[1] && m.name, m.providerName].filter(Boolean).join(" · ");
              const on = m.id === picked;
              return (
                <div
                  key={m.id}
                  className={cn("flex min-h-12 cursor-pointer items-center gap-3 border-b border-hairline py-[7px] pr-3 pl-3.5 last:border-b-0 hover:bg-surface-2", on && "bg-primary-soft hover:bg-primary-soft")}
                  onClick={() => onPick(m)}
                >
                  {m.group ? (
                    <span className="flex size-5 shrink-0 items-center justify-center -space-x-1.5">
                      {(m.icons?.length ? m.icons.slice(0, 2) : [""]).map((ic, i) => <ProviderIcon key={i} name={ic} className="size-3.5 rounded-full bg-card" />)}
                    </span>
                  ) : (
                    <ProviderIcon name={m.icon} />
                  )}
                  <div className="min-w-0 flex-1">
                    <button type="button" className="block max-w-full cursor-pointer truncate text-left font-mono text-ctl font-medium outline-none focus-visible:underline" aria-pressed={on} title={m.decides ? "在 System One 的示例中使用此模型" : "在示例中使用此模型"} onClick={(e) => { e.stopPropagation(); onPick(m); }}>
                      {m.id}
                    </button>
                    <div className="mt-px truncate text-sub text-muted-foreground">{sub}</div>
                  </div>
                  <span className="flex shrink-0 items-center gap-1 max-sm:hidden" title={infoOf(m)}>
                    {m.efforts.length > 0 && <span className={badge}>{effortSpan(m.efforts)}</span>}
                    {m.images && <span className={badge}><Image className="size-[11px]" strokeWidth={1.6} aria-label="支持图片输入" /></span>}
                    {m.context ? <span className={badge}>{ctxShort(m.whole ?? m.context)}</span> : null}
                  </span>
                  <span onClick={(e) => e.stopPropagation()}>
                    <CopyButton text={m.id} label="复制模型 ID" />
                  </span>
                </div>
              );
            })}
          </div>
        )}
      </List>
    </section>
  );
}
