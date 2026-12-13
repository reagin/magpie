import { useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Layers } from "lucide-react";
import { contextKey, getContext } from "@/api/context.api";
import { List, SectionLabel } from "@/components/list";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { StaleMark } from "@/components/stale-mark";
import { ctxSessionsHint } from "@/constants/counts";
import { AgentCard, type Who } from "./agent-card";
import { SessionList } from "./session-list";

type Days = "1" | "7" | "30";
const ranges: { value: Days; label: string }[] = [
  { value: "1", label: "今天" },
  { value: "7", label: "7 天" },
  { value: "30", label: "30 天" },
];
const kept = "magpie.ctxDays";
// the Requests page's period for each range
const periodOf = { "1": "today", "7": "7d", "30": "30d" } as const;

// ContextPage is how the agents use their context windows, as the gateway
// read their prompts over the range: each agent's score, tags and what its
// prompts hold, then its sessions' fill, each opening its latest request's
// window.
export function ContextPage() {
  const [days, setDaysState] = useState<Days>(() => {
    const d = localStorage.getItem(kept);
    return d === "1" || d === "7" || d === "30" ? d : "7";
  });
  const setDays = (d: Days) => {
    localStorage.setItem(kept, d);
    setDaysState(d);
  };
  const [agent, setAgent] = useState("all");
  const q = useQuery({
    queryKey: [...contextKey, days],
    queryFn: ({ signal }) => getContext(Number(days), signal),
    placeholderData: keepPreviousData,
    refetchInterval: 5_000,
  });
  const c = q.data;
  const whoOf = (id: string): Who => (id === "scripts" ? { name: "脚本" } : (c?.names[id] ?? { name: id || "你的 Agent" }));
  const agents = [...new Set((c?.sessions ?? []).map((s) => s.agent))];
  const only = agent !== "all" && agents.includes(agent) ? agent : "all";
  const sessions = (c?.sessions ?? []).filter((s) => only === "all" || s.agent === only);

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4 *:shrink-0">
      <div className="flex min-h-8 flex-wrap items-center gap-2">
        <Segmented label="时间范围" value={days} onChange={setDays} items={ranges} />
        <span className="flex-1" />
        <StaleMark read={q} />
      </div>
      {q.isPending ? (
        <RegionLoading />
      ) : q.isError && !c ? (
        <RegionError title="读取上下文失败" error={q.error} />
      ) : !c?.agents.length ? (
        <List><RegionEmpty icon={Layers} title="还没有读到提示词" className="py-10" /></List>
      ) : (
        <>
          <section className="@container flex flex-col gap-1.5">
            <SectionLabel>Agent</SectionLabel>
            <div className="grid grid-cols-1 gap-3 @3xl:grid-cols-2 @6xl:grid-cols-3">
              {c.agents.map((a) => <AgentCard key={a.agent} a={a} who={whoOf(a.agent)} period={periodOf[days]} />)}
            </div>
          </section>
          <section className="flex flex-col gap-1.5">
            <SectionLabel
              aside={agents.length > 1 && (
                <Segmented label="按 Agent 筛选" size="sm" value={only} onChange={setAgent} items={[{ value: "all", label: "全部" }, ...agents.map((id) => ({ value: id, label: whoOf(id).name }))]} />
              )}
            >
              <span title={ctxSessionsHint}>会话</span>
            </SectionLabel>
            {sessions.length ? (
              <SessionList sessions={sessions} whoOf={whoOf} />
            ) : (
              <List><RegionEmpty icon={Layers} title="这个时间范围内没有会话" className="py-8" /></List>
            )}
          </section>
        </>
      )}
    </div>
  );
}
