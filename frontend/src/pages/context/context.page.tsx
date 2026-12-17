import { useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Layers } from "lucide-react";
import { contextKey, getContext } from "@/api/context.api";
import { List, SectionLabel } from "@/components/list";
import { Page, PageBar } from "@/components/page";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Segmented } from "@/components/segmented";
import { StaleMark } from "@/components/stale-mark";
import { ctxSessionsHint } from "@/constants/counts";
import { periodItems, rangeOf, usePeriod } from "@/hooks/use-period";
import type { Period } from "@/api/usage.api";
import { AgentCard, type Who } from "./agent-card";
import { SessionList } from "./session-list";

// the periods the context is read over: the routing history it reads
// keeps 30 days, counted back from today
const shown: Period[] = ["today", "7d", "30d"];
const ranges = periodItems.filter((i) => shown.includes(i.value));
const daysOf: Record<string, number> = { today: 1, "7d": 7, "30d": 30 };

// the range shown for the period the other pages picked: the shortest
// that holds it, all of the history kept for one it can't
function rangeFor(p: Period): Period {
  if (shown.includes(p)) return p;
  if (p === "last:24h") return "7d";
  const r = rangeOf(p);
  if (r) {
    const ago = Math.round((Date.now() - new Date(`${r[0]}T00:00`).getTime()) / 86_400_000);
    return ago < 7 ? "7d" : "30d";
  }
  return "30d";
}

// ContextPage is how the agents use their context windows, as the gateway
// read their prompts over the range: each agent's score, tags and what its
// prompts hold, then its sessions' fill, each opening its latest request's
// window.
export function ContextPage() {
  const [picked, setPeriod] = usePeriod();
  const period = rangeFor(picked);
  const days = daysOf[period];
  const [agent, setAgent] = useState("all");
  const q = useQuery({
    queryKey: [...contextKey, days],
    queryFn: ({ signal }) => getContext(days, signal),
    placeholderData: keepPreviousData,
    refetchInterval: 5_000,
  });
  const c = q.data;
  const whoOf = (id: string): Who => (id === "scripts" ? { name: "脚本" } : (c?.names[id] ?? { name: id || "你的 Agent" }));
  const agents = [...new Set((c?.sessions ?? []).map((s) => s.agent))];
  const only = agent !== "all" && agents.includes(agent) ? agent : "all";
  const sessions = (c?.sessions ?? []).filter((s) => only === "all" || s.agent === only);

  return (
    <Page>
      <PageBar className="flex-wrap gap-2">
        <Segmented label="时间范围" value={period} onChange={setPeriod} items={ranges} />
        <span className="flex-1" />
        <StaleMark read={q} />
      </PageBar>
      {q.isPending ? (
        <RegionLoading />
      ) : q.isError && !c ? (
        <RegionError title="读取上下文失败" error={q.error} />
      ) : !c?.agents.length ? (
        <List><RegionEmpty icon={Layers} title="还没有读到提示词" /></List>
      ) : (
        <>
          <section className="flex flex-col gap-1.5">
            <SectionLabel>Agent</SectionLabel>
            {/* equal columns at least 20rem wide, as the Usage page's
                allowance cards: a few agents leave the row's end empty
                rather than each card the width of the page */}
            <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,20rem),1fr))] items-start gap-2">
              {c.agents.map((a) => <AgentCard key={a.agent} a={a} who={whoOf(a.agent)} period={period} />)}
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
              <SessionList sessions={sessions} whoOf={whoOf} period={period} />
            ) : (
              <List><RegionEmpty icon={Layers} title="这个时间范围内没有会话" /></List>
            )}
          </section>
        </>
      )}
    </Page>
  );
}
