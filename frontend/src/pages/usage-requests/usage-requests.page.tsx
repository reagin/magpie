import { useCallback, useLayoutEffect, useMemo, useRef, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useLocation, useNavigate, useSearchParams } from "react-router";
import { ArrowLeftRight, ChevronLeft, ChevronRight } from "lucide-react";
import { getRequests, requestsCSV, type LedgerFilter, type RequestRow } from "@/api/usage.api";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { Button } from "@/components/ui/button";
import { usePeriod } from "@/hooks/use-period";
import { Page } from "@/components/page";
import { formatInt } from "@/utils/format";
import { dayOf, requestsParams } from "@/utils/links";
import { type Filter, type FilterKey } from "./filter-bar";
import { RequestDetail } from "./request-detail";
import { RequestsBar, statusItems, type Status } from "./requests-bar";
import { RequestsTable, rowKeys } from "./requests-table";

const pageSize = 100;

// UsageRequestsPage is every request of a period the ledger keeps, a page
// at a time newest first; the Usage page charts and ranks them. What it keeps is all in the
// address (period, status and utils/links' parameters), so every other
// page links here for a closer look, and every count here narrows it
// further; new requests come in every 5 seconds on the first page.
//
// A row opens its request's details in the list's place (RequestDetail),
// the list kept where it was under them. One with a route is in the
// address too (?req=&at=, utils/links requestHref), so other pages link
// to it and the browser's Back takes it away; one read from an agent's own
// files has none, and is opened from the list alone.
export function UsageRequestsPage() {
  const [period, setPeriod] = usePeriod();
  const [params, setParams] = useSearchParams();
  const status = (statusItems.find((s) => s.value === params.get("status"))?.value ?? "all") as Status;
  const offset = Math.max(0, Number(params.get("offset")) || 0);
  const filter: Filter = {};
  for (const k of requestsParams) {
    const v = params.get(k);
    if (v) filter[k] = v;
  }
  const setMany = useCallback(
    (change: Partial<Record<FilterKey | "status" | "offset" | "period" | "req" | "at", string | null>>) =>
      setParams((q) => {
        for (const [k, v] of Object.entries(change)) {
          if (v === null || v === undefined) q.delete(k);
          else q.set(k, v);
        }
        if (!("offset" in change)) q.delete("offset");
        return q;
      }, { replace: true }),
    [setParams],
  );
  const set = useCallback((k: FilterKey | "status" | "offset", v: string | null) => setMany({ [k]: v }), [setMany]);
  // the request whose details are open: by its route in the address, or
  // a row opened from the list (key is its name there)
  const reqId = Number(params.get("req")) || null;
  const at = params.get("at") ?? undefined;
  const [opened, setOpened] = useState<{ row: RequestRow; key: string } | null>(null);
  const openedShown = opened && (opened.row.route_id ? opened.row.route_id === reqId : reqId === null) ? opened : null;
  const detail = !!openedShown || reqId !== null;
  // the row last opened, marked in the list come back, and where the list
  // was scrolled to then
  const [picked, setPicked] = useState<string | null>(null);
  const scroll = useRef<HTMLDivElement>(null);
  const scrolled = useRef(0);
  const location = useLocation();
  const navigate = useNavigate();
  const ledgerFilter: LedgerFilter = { ...filter, failed: status === "failed", retried: status === "retried" };
  const q = useQuery({
    queryKey: ["usage", "requests", period, ledgerFilter, offset],
    queryFn: ({ signal }) => getRequests(period, ledgerFilter, { offset, limit: pageSize }, signal),
    placeholderData: keepPreviousData,
    // a later page or a request open stays put: new calls would push it down
    refetchInterval: offset > 0 || detail ? false : 5_000,
  });
  const l = q.data;
  const keys = useMemo(() => rowKeys(l?.rows ?? []), [l]);
  // the address's request among the list's rows, else read by its route
  // and day: a request just answered is written to the ledger as its
  // reply ends, so one not there yet is looked for again
  const listed = reqId !== null && !openedShown ? (l?.rows.findIndex((r) => r.route_id === reqId && (!at || dayOf(r.t) === at)) ?? -1) : -1;
  const lookup = useQuery({
    queryKey: ["usage", "request", reqId, at],
    queryFn: ({ signal }) => getRequests("all", { route: String(reqId), day: at }, { offset: 0, limit: 1 }, signal),
    enabled: reqId !== null && !openedShown && listed < 0 && !q.isPending,
    refetchInterval: (x) => (x.state.data?.rows.length ? false : 3_000),
  });
  const shownRow = openedShown?.row ?? (listed >= 0 ? l!.rows[listed] : lookup.data?.rows[0] ?? null);
  const shownKey = openedShown?.key ?? (listed >= 0 ? keys[listed] : null);
  const at_ = shownKey ? keys.indexOf(shownKey) : -1;
  const openRow = (r: RequestRow, key: string, from: "list" | "step") => {
    if (from === "list") scrolled.current = scroll.current?.scrollTop ?? 0;
    setPicked(key);
    setOpened({ row: r, key });
    if (!r.route_id) {
      if (reqId !== null) setParams((x) => { x.delete("req"); x.delete("at"); return x; }, { replace: true, state: location.state });
      return;
    }
    // opened from the list, a step back is the list; a step through the
    // list stays that one step
    setParams((x) => { x.set("req", String(r.route_id)); x.set("at", dayOf(r.t)); return x; }, from === "list" && reqId === null ? { state: { fromList: true } } : { replace: true, state: location.state });
  };
  const closeDetail = () => {
    setOpened(null);
    if (reqId === null) return;
    if ((location.state as { fromList?: boolean } | null)?.fromList) navigate(-1);
    else setParams((x) => { x.delete("req"); x.delete("at"); return x; }, { replace: true });
  };
  const step = {
    prev: at_ > 0 ? () => openRow(l!.rows[at_ - 1], keys[at_ - 1], "step") : undefined,
    next: at_ >= 0 && l && at_ < l.rows.length - 1 ? () => openRow(l.rows[at_ + 1], keys[at_ + 1], "step") : undefined,
  };
  // the list come back is where it was left
  useLayoutEffect(() => {
    if (!detail && scroll.current) scroll.current.scrollTop = scrolled.current;
  }, [detail]);
  const last = l ? Math.max(0, Math.ceil(l.total / pageSize) - 1) : 0;
  const page = Math.floor(offset / pageSize);
  const filtered = status !== "all" || Object.keys(filter).length > 0;
  // the range and its pages only where there is more than one, or a later
  // page to come back from
  const paged = !!l && (l.total > pageSize || offset > 0);

  if (detail)
    return (
      <Page>
        <RequestDetail
          row={shownRow}
          icon={shownRow ? (l?.providers ?? lookup.data?.providers ?? []).find((p) => p.id === shownRow.provider)?.icon : undefined}
          reading={lookup.isFetching || q.isPending}
          error={lookup.error}
          step={step}
          onClose={closeDetail}
          onFilter={(k, v) => {
            setOpened(null);
            setMany({ [k]: v, req: null, at: null });
          }}
        />
      </Page>
    );

  return (
    <Page>
      <RequestsBar
        period={period}
        onPeriod={setPeriod}
        status={status}
        onStatus={(v) => set("status", v === "all" ? null : v)}
        filter={filter}
        ledger={l}
        onFilter={set}
        read={q}
        csv={requestsCSV(period, ledgerFilter)}
      />
      {/* the table grows with its rows as any list does, to the view's
          bottom at most, where its header and foot stay and the rows
          scroll inside, giving up their height first in a short window
          (shrink! over Page's shrink-0); a period or filter without
          requests says so under the header, as high as the saying */}
      <div className="flex min-h-0 shrink! flex-col overflow-hidden rounded-card border bg-card">
        <RequestsTable
          rows={l?.rows ?? []}
          providers={l?.providers ?? []}
          picked={picked}
          onOpen={(r, key) => openRow(r, key, "list")}
          scroll={scroll}
          state={
            q.isPending ? (
              <RegionLoading />
            ) : q.isError && !l ? (
              <RegionError title="读取请求失败" error={q.error} />
            ) : !l || l.rows.length === 0 ? (
              <RegionEmpty icon={ArrowLeftRight} title={filtered ? "没有符合条件的请求" : "这段时间没有请求"} />
            ) : undefined
          }
        />
        {paged && (
          <div className="flex h-9 shrink-0 items-center gap-1 border-t border-hairline px-3 text-xs text-muted-foreground tabular-nums">
            <span className="mr-1 ml-auto shrink-0">{l.total ? `${formatInt(offset + 1)}–${formatInt(Math.min(offset + pageSize, l.total))} / ${formatInt(l.total)}` : "0"}</span>
            <Button variant="ghost" size="icon-sm" aria-label="上一页" onClick={() => set("offset", String(Math.max(0, offset - pageSize)))}><ChevronLeft /></Button>
            <Button variant="ghost" size="icon-sm" aria-label="下一页" onClick={() => set("offset", String(Math.min(last, page + 1) * pageSize))}><ChevronRight /></Button>
          </div>
        )}
      </div>
    </Page>
  );
}
