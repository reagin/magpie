import { useCallback, useEffect, useRef } from "react";

// Arrive gives a row of a list, by its id, the ref that eases it in.
export type Arrive = (id: string) => (el: HTMLElement | null) => void;

// useArrive eases in each row of a list added after the list was first
// read (.row-in), so a row just added is seen arriving, the first one in
// an empty list too, and only once: drawn again, it stays still. The rows
// it was first read with stay still. ids is null while the list is still
// being read.
export function useArrive(ids: readonly string[] | null): Arrive {
  const base = useRef<Set<string> | null>(null);
  // an element is met once: a ref is handed the same one again on each
  // render that makes a new ref, and twice by StrictMode
  const met = useRef(new WeakSet<Element>());
  useEffect(() => {
    if (ids && !base.current) base.current = new Set(ids);
  }, [ids]);
  return useCallback(
    (id: string) => (el: HTMLElement | null) => {
      if (!el || met.current.has(el)) return;
      met.current.add(el);
      if (!base.current || base.current.has(id)) return;
      base.current.add(id);
      el.classList.add("row-in");
      const done = (e: AnimationEvent) => {
        if (e.target !== el) return;
        el.classList.remove("row-in");
        el.removeEventListener("animationend", done);
      };
      el.addEventListener("animationend", done);
    },
    [],
  );
}
