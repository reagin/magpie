import { useState } from "react";
import { Link } from "react-router";
import type { TraceRoute } from "@/api/trace.api";
import { Button } from "@/components/ui/button";
import { useSettings } from "@/hooks/use-settings";
import { dayOf, requestsHref } from "@/utils/links";
import { CallDialog } from "./call-dialog";
import { headOf } from "./explain";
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
// routed among, with the ways into its text and its calls; the diagram
// shows who was asked and how each did; the steps under it say why the
// first went first and what each try answered, once each.
export function Stage({ route: r, loading }: { route: TraceRoute | null; loading: boolean }) {
  const address = useSettings().data?.gateway.replace(/^https?:\/\//, "") ?? "";
  const [reading, setReading] = useState<number | null>(null);
  const head = r ? headOf(r) : null;
  return (
    <section className="rounded-card border bg-card px-4 pt-2.5 pb-3" aria-label="当前请求的路由">
      <div className="flex min-h-8 items-center gap-2">
        <p className="min-w-0 flex-1 truncate text-sm text-muted-foreground">
          {r && head ? (
            <>
              <span className="mr-2 tabular-nums">{whenOf(r.time)}</span>
              <b className="font-semibold text-foreground">{head.name}</b>
              {head.tail}
            </>
          ) : (
            <b className="font-semibold text-foreground">{loading ? "正在读取" : "等待请求"}</b>
          )}
        </p>
        {r && (
          <div className="flex shrink-0 items-center">
            {r.done && <Button variant="ghost" size="sm" onClick={() => setReading(r.id)}>查看原文</Button>}
            <Button variant="ghost" size="sm" asChild>
              <Link to={requestsOfRoute(r)}>查看请求</Link>
            </Button>
          </div>
        )}
      </div>
      <StageDiagram route={r} address={address} mode={head?.mode ?? ""} idle={loading ? "正在读取" : "经 magpie 的请求会在这里实时显示"} />
      {r && <RouteLog route={r} />}
      {r && <CallDialog route={reading} title={`${whenOf(r.time)} 的请求 · ${r.model}`} onOpenChange={(o) => !o && setReading(null)} />}
    </section>
  );
}
