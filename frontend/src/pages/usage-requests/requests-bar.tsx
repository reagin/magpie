import { useLayoutEffect, useRef, useState, type ComponentProps, type RefObject } from "react";
import { Download } from "lucide-react";
import type { Ledger, Period } from "@/api/usage.api";
import { PageBar } from "@/components/page";
import { PeriodPicker } from "@/components/period-picker";
import { Segmented } from "@/components/segmented";
import { StaleMark } from "@/components/stale-mark";
import { Button } from "@/components/ui/button";
import { FilterBar, fitKey, pickedOf, SearchField, type Filter, type FilterKey } from "./filter-bar";

const STATUS = "状态";

export type Status = "all" | "failed" | "retried";
export const statusItems: { value: Status; label: string }[] = [
  { value: "all", label: "全部" },
  { value: "failed", label: "失败" },
  { value: "retried", label: "重试后成功" },
];

// the steps a narrowing bar takes, judged by its own width, each only
// while the one before it doesn't fit: the first WORDS take words off
// (the export's; the filter's and the calendar's; the chips' names),
// the search keeping its SEARCH_W while any of them is left; then the
// search shrinks to its least, then each step folds one more chip, from
// the last, into one that lists them, and the last step lets the
// period's segments scroll
const WORDS = 3;
const SEARCH_W = 200;

type Fit = { words: number; shown: number; squeeze: boolean };
const FULL: Fit = { words: 0, shown: Infinity, squeeze: false };

// a phone's bar wraps, the search on a line of its own: there the status
// and all after it keep to the status's line
function spills(b: HTMLElement, search: HTMLElement) {
  if (getComputedStyle(b).flexWrap !== "wrap") return false;
  const kids = [...b.children] as HTMLElement[];
  const from = kids.findIndex((k) => k.matches(`[aria-label="${STATUS}"]`));
  if (from < 0) return false;
  const mid = (k: HTMLElement) => {
    const r = k.getBoundingClientRect();
    return r.top + r.height / 2;
  };
  const line = mid(kids[from]);
  return kids.slice(from + 1).some((k) => k !== search && k.offsetWidth > 0 && k.childElementCount > 0 && Math.abs(mid(k) - line) > 4);
}

// the step after fit, null past the last
function next(fit: Fit, chips: number): Fit | null {
  if (fit.words < WORDS) return { ...fit, words: fit.words + 1 };
  const shown = Math.min(fit.shown, chips);
  if (shown > 0) return { ...fit, shown: shown - 1 };
  return fit.squeeze ? null : { ...fit, squeeze: true };
}

// useFit is the step the bar fits at: a new width or new content fits
// again from the first, each step rendered and measured before the
// browser paints, so the bar is only ever seen fitting. While hold (the
// folded chips' list is open) it keeps its step, so taking a chip off
// the list leaves the list where it is; letting go fits it again.
function useFit(bar: RefObject<HTMLDivElement | null>, search: RefObject<HTMLInputElement | null>, chips: number, content: string, hold: boolean) {
  const [fit, setFit] = useState(FULL);
  const [width, setWidth] = useState(0);
  const fitted = useRef("");
  useLayoutEffect(() => {
    const key = `${width}|${content}`;
    if (!hold && fitted.current !== key) {
      fitted.current = key;
      if (fit !== FULL) {
        setFit(FULL);
        return;
      }
    }
    const b = bar.current;
    const s = search.current;
    if (!b || !s) return;
    const over = b.scrollWidth > b.clientWidth + 1 || (fit.words < WORDS && s.offsetWidth < SEARCH_W - 1) || spills(b, s);
    const then = over && next(fit, chips);
    if (then) setFit(then);
  });
  useLayoutEffect(() => {
    const b = bar.current;
    if (!b) return;
    const ro = new ResizeObserver(([e]) => setWidth(Math.round(e.contentRect.width)));
    ro.observe(b);
    return () => ro.disconnect();
  }, [bar]);
  return fit;
}

// RequestsBar is the Requests page's bar, one line: the period, the
// status, the filter and its chips, then the search and the export at
// the end, giving up room as it narrows (useFit); a phone wraps it, the
// search on a line of its own, last
export function RequestsBar({ period, onPeriod, status, onStatus, filter, ledger, onFilter, read, csv }: {
  period: Period;
  onPeriod: (p: Period) => void;
  status: Status;
  onStatus: (s: Status) => void;
  filter: Filter;
  ledger: Ledger | undefined;
  onFilter: (k: FilterKey, v: string | null) => void;
  read: ComponentProps<typeof StaleMark>["read"];
  csv: string;
}) {
  const bar = useRef<HTMLDivElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const chips = pickedOf(filter).length;
  const stale = read.isError && read.data !== undefined;
  const [listOpen, setListOpen] = useState(false);
  const fit = useFit(bar, search, chips, `${period}|${stale}|${fitKey(filter, ledger)}`, listOpen);
  const shown = Math.min(fit.shown, chips);
  // a list left with nothing in it is closed
  if (listOpen && shown === chips) setListOpen(false);
  return (
    <PageBar ref={bar} className="gap-2 max-sm:flex-wrap">
      <PeriodPicker value={period} onChange={onPeriod} word={fit.words < 2} squeeze={fit.squeeze} />
      <Segmented label={STATUS} size="sm" value={status} onChange={onStatus} items={statusItems} />
      <FilterBar filter={filter} ledger={ledger} onChange={onFilter} fit={{ word: fit.words < 2, names: fit.words < 3, shown, open: listOpen, onOpen: setListOpen }} />
      <span className="flex-1" />
      <StaleMark read={read} />
      {/* on a phone the search takes a line of its own, last, so the
          export stays beside the filters */}
      <SearchField ref={search} className="min-w-24 shrink max-sm:order-last max-sm:w-full max-sm:flex-none" value={filter.q ?? ""} onChange={(v) => onFilter("q", v)} />
      <Button asChild variant="ghost" title="导出 CSV">
        <a href={csv} download aria-label="导出 CSV">
          <Download />
          {fit.words < 1 && <span className="max-sm:hidden">导出 CSV</span>}
        </a>
      </Button>
    </PageBar>
  );
}
