import type { CtxPoint } from "@/api/context.api";
import type { TraceRoute } from "@/api/trace.api";
import { parts, RequestChart, WindowCard } from "@/components/prompt";
import { formatInt } from "@/utils/format";
import { promptOf } from "./explain";

// the session a request is of: the client's own id, else the
// conversation the gateway found; none for a side call (a title, a
// classifier), whose prompt is not the conversation's
const sessionOf = (r: TraceRoute) => (r.kind ? "" : r.session || r.conv || "");

// pointOf is a request as its session's chart draws it
function pointOf(r: TraceRoute): CtxPoint {
  const { prompt, read } = promptOf(r);
  return { id: r.id, time: r.time, tokens: r.prompt?.tokens ?? 0, window: r.prompt?.window, cache: read, cache_unknown: !prompt };
}

// readableParts is a prompt's parts that have text to open, in the
// card's order
export function readableParts(r: TraceRoute): string[] {
  return parts.filter((k) => k !== "upstream" && (r.prompt?.parts.find((x) => x.kind === k)?.tokens ?? 0) > 0);
}

// RouteContext is the request's context window: its session's requests
// the page keeps, a bar each, which open theirs; then the window card,
// whose parts open their text.
export function RouteContext({ route: r, routes, onPart }: { route: TraceRoute; routes: TraceRoute[]; onPart: (kind: string) => void }) {
  if (!r.prompt) return null;
  const key = sessionOf(r);
  const mine = key ? routes.filter((x) => x.prompt && x.agent === r.agent && sessionOf(x) === key) : [];
  if (key && !mine.some((x) => x.id === r.id)) mine.push(r);
  const points = mine.sort((a, b) => a.id - b.id).map(pointOf);
  const { prompt, read } = promptOf(r);
  const window = r.prompt.window ?? 0;
  return (
    <div className="mt-2.5 flex flex-col gap-3 border-t pt-2.5" aria-label="上下文窗口">
      <div className="flex items-baseline gap-2">
        <span className="text-xs font-semibold">上下文窗口</span>
        {points.length > 1 && <span className="text-2xs text-muted-foreground tabular-nums">本会话 {formatInt(points.length)} 个请求</span>}
      </div>
      {points.length > 1 && <RequestChart points={points} window={window} current={r.id} />}
      <WindowCard p={r.prompt} window={window} cache={prompt ? { read, total: prompt } : null} onPart={onPart} />
    </div>
  );
}
