import { useEffect, useState } from "react";
import { getTrace, type Trace, type TraceRoute } from "@/api/trace.api";
import { signedOut } from "@/lib/query-client";

const kept = 200;

// useTrace follows the gateway's routes live: it reads them all once, then
// waits on the gateway for each change, a route updated in place as its
// tries go on.
export function useTrace() {
  const [routes, setRoutes] = useState<TraceRoute[]>([]);
  const [totals, setTotals] = useState<Trace["totals"] | null>(null);
  const [error, setError] = useState<Error | null>(null);
  useEffect(() => {
    const stop = new AbortController();
    let seq = 0;
    const byID = new Map<number, TraceRoute>();
    const loop = async () => {
      while (!stop.signal.aborted) {
        try {
          const t = await getTrace(seq, seq > 0, stop.signal);
          if (t.seq < seq) byID.clear(); // the gateway started again
          seq = t.seq;
          for (const r of t.routes) byID.set(r.id, r);
          if (t.ids) {
            const live = new Set(t.ids);
            for (const id of byID.keys()) if (!live.has(id)) byID.delete(id);
          }
          const list = [...byID.values()].sort((a, b) => b.id - a.id).slice(0, kept);
          for (const id of byID.keys()) if (!list.some((r) => r.id === id)) byID.delete(id);
          setRoutes(list);
          setTotals(t.totals);
          setError(null);
        } catch (e) {
          if (stop.signal.aborted || signedOut(e)) return;
          setError(e as Error);
          await new Promise((r) => setTimeout(r, 3000));
        }
      }
    };
    void loop();
    return () => stop.abort();
  }, []);
  return { routes, totals, error, loading: totals === null && !error };
}
