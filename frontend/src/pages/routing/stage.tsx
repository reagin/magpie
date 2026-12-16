import { useState, type ReactNode } from "react";
import { Link } from "react-router";
import { FileCode2, FileText, ListFilter, MessageSquareText, Route } from "lucide-react";
import type { TraceRoute } from "@/api/trace.api";
import { PromptDialog, type PromptOpen } from "@/components/prompt";
import { RegionEmpty, RegionLoading } from "@/components/region-state";
import { NameLink, type Opener } from "@/components/name-link";
import { Button } from "@/components/ui/button";
import { cn } from "cn";
import { dayOf, requestsHref } from "@/utils/links";
import { CallDialog } from "./call-dialog";
import { headOf } from "./explain";
import { readableParts, RouteContext } from "./route-context";
import { RouteLog } from "./route-log";
import { StageDiagram } from "./stage-diagram";

const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
const dayClock = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
// a request's time, its day too when it is not today's
const whenOf = (t: string) => (new Date(t).toDateString() === new Date().toDateString() ? clock : dayClock).format(new Date(t));

// the Requests page with the route's calls: of its day, today's within
// today so the page keeps its usual period
function requestsOfRoute(r: TraceRoute) {
  const day = dayOf(r.time);
  return day === dayOf(Date.now()) ? requestsHref({ period: "today", route: String(r.id) }) : requestsHref({ period: "all", day, route: String(r.id) });
}

// Stage is the routing of one request: the newest as it happens, or one
// picked from the list. Its head names when it came and whom it was
// routed among, with the ways into its prompt, its reply, its text as it
// went and its calls; the diagram shows who was asked and how each did;
// the steps under it say why the first went first and what each try
// answered, once each; last is its context window among its session's.
// empty is what it says with no request to show. The group or provider
// it names opens its editor (openGroup, openProvider).
export function Stage({ route: r, routes, loading, empty, openProvider, openGroup }: { route: TraceRoute | null; routes: TraceRoute[]; loading: boolean; empty?: ReactNode; openProvider?: Opener; openGroup?: Opener }) {
  const [reading, setReading] = useState<number | null>(null);
  const [prompt, setPrompt] = useState<PromptOpen | null>(null);
  const head = r ? headOf(r) : null;
  const kinds = r ? readableParts(r) : [];
  const largest = [...(r?.prompt?.parts ?? [])].filter((x) => kinds.includes(x.kind)).sort((a, b) => b.tokens - a.tokens)[0]?.kind;
  const open = (kind: string) => r && setPrompt({ id: r.id, time: r.time, kinds, kind });
  // an action's label goes on a narrow stage, its name kept
  const act = (label: string) => ({ "aria-label": label, title: label });
  return (
    // without a request, loading or waiting, it keeps one height with its
    // state centred, the lists below it standing where they will
    <section className={cn("@container rounded-card border bg-card px-4 pt-2.5 pb-3", !r && "flex min-h-75 flex-col")} aria-label="当前请求的路由">
      <div className="flex min-h-8 items-center gap-2">
        <p className="min-w-0 flex-1 truncate text-sm text-muted-foreground">
          {r && head ? (
            <>
              <span className="mr-2 tabular-nums">{whenOf(r.time)}</span>
              <b className="font-semibold text-foreground"><NameLink onOpen={head.group ? openGroup?.(head.group) : openProvider?.(head.provider)}>{head.name}</NameLink></b>
              {head.tail}
            </>
          ) : (
            <b className="font-semibold text-foreground">{loading ? "正在读取" : "等待请求"}</b>
          )}
        </p>
        {r && (
          <div className="flex shrink-0 items-center">
            {largest && <Button variant="ghost" size="sm" onClick={() => open(largest)} {...act("提示词")}><FileText /><span className="@max-xl:hidden">提示词</span></Button>}
            {r.done && r.prompt && <Button variant="ghost" size="sm" onClick={() => open("reply")} {...act("回复")}><MessageSquareText /><span className="@max-xl:hidden">回复</span></Button>}
            {r.done && <Button variant="ghost" size="sm" onClick={() => setReading(r.id)} {...act("原文")}><FileCode2 /><span className="@max-xl:hidden">原文</span></Button>}
            <Button variant="ghost" size="sm" asChild {...act("请求")}>
              <Link to={requestsOfRoute(r)}><ListFilter /><span className="@max-xl:hidden">请求</span></Link>
            </Button>
          </div>
        )}
      </div>
      {r ? (
        <StageDiagram route={r} mode={head?.mode ?? ""} openProvider={openProvider} openGroup={openGroup} />
      ) : loading ? (
        <RegionLoading />
      ) : (
        (empty ?? <RegionEmpty icon={Route} title="经 magpie 的请求会在这里实时显示" />)
      )}
      {r && <RouteLog route={r} />}
      {r && <RouteContext route={r} routes={routes} onPart={open} />}
      {r && <CallDialog route={reading} archive={r.archive} title={`${whenOf(r.time)} 的请求 · ${r.model}`} onOpenChange={(o) => !o && setReading(null)} />}
      <PromptDialog open={prompt} onOpenChange={(o) => !o && setPrompt(null)} />
    </section>
  );
}
