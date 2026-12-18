import type { ReactElement } from "react";
import type { Series } from "./model-series.utils";

export type SeriesChip = { id: string; node: ReactElement };

// SeriesChips is a model box's chips under the titles of their series, a
// title staying at the top of the box while its chips scroll under it.
// The title says how many of its series are on, and picks those of it
// pickable (the ones the filter shows), or, all of those on, unpicks them.
// A series none of whose chips is drawn isn't drawn.
export function SeriesChips({ series, chips, isOn, pickable, filtered, onPick }: {
  series: Series[];
  chips: SeriesChip[];
  isOn: (id: string) => boolean;
  pickable: (s: Series) => string[];
  filtered: boolean;
  onPick: (ids: string[], on: boolean) => void;
}) {
  const keyOf = new Map(series.flatMap((s) => s.ids.map((id) => [id, s.key] as const)));
  return (
    <>
      {series.map((s) => {
        const its = chips.filter((c) => keyOf.get(c.id) === s.key);
        if (!its.length) return null;
        const ids = pickable(s);
        const picked = ids.filter(isOn).length;
        const all = picked === ids.length;
        return (
          <div key={s.key} role="group" aria-label={s.label} className="flex flex-col gap-1">
            {/* -top-px: flush with the box's top over its 1px padding */}
            <div className="sticky -top-px z-[1] bg-card">
              <button
                type="button"
                title={ids.length ? `${all ? "取消选中" : "选中"}这组${filtered ? "筛出" : ""}的 ${ids.length} 个模型` : undefined}
                aria-pressed={picked === 0 ? false : all ? true : "mixed"}
                onClick={() => ids.length && onPick(ids, !all)}
                className="inline-flex h-5 cursor-pointer items-center gap-1.5 rounded-[5px] border border-transparent px-1 text-[11px] outline-none transition-colors hover:bg-foreground/[.06] focus-visible:border-primary"
              >
                <span className="font-medium text-text-secondary">{s.label}</span>
                <span className="text-text-faint tabular-nums">{s.ids.filter(isOn).length} / {s.ids.length}</span>
              </button>
            </div>
            <div className="flex flex-wrap gap-1">{its.map((c) => c.node)}</div>
          </div>
        );
      })}
    </>
  );
}
