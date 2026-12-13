import { useEffect, useState } from "react";

// usePicking is a list's Select mode: the rows picked, null while not
// picking. A row's click picks it, Shift the rows shown between it and the
// last one picked; Escape ends it unless held (while its dialog is open).
export function usePicking(shown: string[], hold = false) {
  const [picked, setPicked] = useState<Set<string> | null>(null);
  const [last, setLast] = useState<string | null>(null);
  const pick = (ids: string[], on: boolean) => setPicked((s) => {
    const next = new Set(s);
    for (const id of ids) if (on) next.add(id); else next.delete(id);
    return next;
  });
  const pickRow = (id: string, range: boolean) => {
    if (!picked) return;
    const on = !picked.has(id);
    const i = shown.indexOf(id), j = range && last ? shown.indexOf(last) : -1;
    pick(i >= 0 && j >= 0 ? shown.slice(Math.min(i, j), Math.max(i, j) + 1) : [id], on);
    setLast(id);
  };
  const end = () => { setPicked(null); setLast(null); };
  useEffect(() => {
    if (!picked) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape" && !e.defaultPrevented && !hold) { e.preventDefault(); end(); } };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  }, [picked, hold]);
  return {
    picked,
    pick,
    pickRow,
    start: () => setPicked(new Set()),
    end,
    // keep picks those of ids still to act on, as after some failed
    keep: (ids: string[]) => setPicked(new Set(ids)),
  };
}
