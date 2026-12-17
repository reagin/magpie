import type { TraceRoute } from "@/api/trace.api";
import type { TextOpen } from "@/components/request-text";
import { formatDateTime } from "@/utils/format";
import { readableParts } from "./route-context";

// textOpenOf is a routed request's text to open (RequestTextDialog): its
// prompt's parts that have text with their tokens and its turns, at the
// section asked for, named by its time and model
export function textOpenOf(r: TraceRoute, at?: string): TextOpen {
  return {
    id: r.id,
    time: r.time,
    parts: readableParts(r).map((kind) => ({ kind, tokens: r.prompt?.parts.find((x) => x.kind === kind)?.tokens ?? 0 })),
    turns: r.prompt?.turns,
    at,
    title: `${formatDateTime(r.time)} · ${r.model}`,
    archive: r.archive,
    done: r.done,
  };
}
