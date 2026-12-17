import { useState, type ReactNode } from "react";
import { Link } from "react-router";
import { FileSearch, FileText, PinOff, Route } from "lucide-react";
import type { TraceRoute } from "@/api/trace.api";
import { RegionEmpty, RegionLoading } from "@/components/region-state";
import { NameLink, type Opener } from "@/components/name-link";
import { hasText, RequestTextDialog, type TextOpen } from "@/components/request-text";
import { headOf, RouteContext, RouteDiagram, RouteSteps, RouteTimes, textOpenOf } from "@/components/route";
import { Button } from "@/components/ui/button";
import { cn } from "cn";
import { requestHref } from "@/utils/links";

const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
const dayClock = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
// a request's time, its day too when it is not today's
const whenOf = (t: string) => (new Date(t).toDateString() === new Date().toDateString() ? clock : dayClock).format(new Date(t));

// Stage is the routing of one request: the newest as it happens, or one
// picked from the list. Its head names when it came and whom it was
// routed among, with its text, all of it in one window, and the way into
// its details on the Requests page; the diagram shows who was asked and how
// each did; under it the steps say why the first went first and what
// each try answered, beside where each try's time went; last is its
// context window, whose requests of the same session (among routes) pin
// theirs on the stage (onPick). A request pinned has the way back to the
// newest first among its head's actions (back), there even when it can't
// be found. With no request to show, its head says idle and its body
// empty. The group or provider it names opens its editor (openGroup,
// openProvider).
export function Stage({ route: r, routes, loading, idle = "等待请求", empty, back, onPick, openProvider, openGroup }: { route: TraceRoute | null; routes: TraceRoute[]; loading: boolean; idle?: string; empty?: ReactNode; back?: { label: string; go: () => void }; onPick: (id: number) => void; openProvider?: Opener; openGroup?: Opener }) {
  const [text, setText] = useState<TextOpen | null>(null);
  const head = r ? headOf(r) : null;
  const open = (at?: string) => r && setText(textOpenOf(r, at));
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
            <b className="font-semibold text-foreground">{loading ? "正在读取" : idle}</b>
          )}
        </p>
        {(r || back) && (
          <div className="flex shrink-0 items-center">
            {back && <Button variant="ghost" size="sm" onClick={back.go} {...act(back.label)}><PinOff /><span className="@max-xl:hidden">{back.label}</span></Button>}
            {r && hasText(textOpenOf(r)) && <Button variant="ghost" size="sm" onClick={() => open()} {...act("请求内容")}><FileText /><span className="@max-xl:hidden">请求内容</span></Button>}
            {r?.done && (
              <Button variant="ghost" size="sm" asChild {...act("请求详情")}>
                <Link to={requestHref(r.id, r.time)}><FileSearch /><span className="@max-2xl:hidden">请求详情</span></Link>
              </Button>
            )}
          </div>
        )}
      </div>
      {r ? (
        <>
          <RouteDiagram route={r} mode={head?.mode ?? ""} openProvider={openProvider} openGroup={openGroup} />
          {/* the steps beside where the time went, side by side on a wide
              stage; keyed by the request, so another one starts at the top */}
          <div key={r.id} className="grid max-h-[220px] content-start gap-x-8 gap-y-2.5 overflow-y-auto border-t pt-2.5 @4xl:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
            <RouteSteps route={r} />
            <RouteTimes route={r} className="pl-5 @4xl:pl-0" />
          </div>
          {r.prompt && (
            <div className="mt-2.5 flex flex-col gap-2 border-t pt-2.5" aria-label="上下文窗口">
              <span className="text-xs font-semibold">上下文窗口</span>
              <RouteContext route={r} routes={routes} onPart={open} onOpen={onPick} />
            </div>
          )}
        </>
      ) : loading ? (
        <RegionLoading />
      ) : (
        (empty ?? <RegionEmpty icon={Route} title="经 magpie 的请求会在这里实时显示" />)
      )}
      <RequestTextDialog open={text} onOpenChange={(o) => !o && setText(null)} />
    </section>
  );
}
