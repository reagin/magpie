import type { CSSProperties } from "react";
import { flushSync } from "react-dom";

// vt names an element for the morph between the sidebar and the top bar:
// the same page's entry in each layout carries the same name, so it flies
// from one place to the other (globals.css, .nav-morph)
export const vt = (name: string) => ({ "data-vt": "", style: { "--vt": name } as CSSProperties });

// navMorph trades the sidebar for the top bar, or back, as one motion; at
// once where motion is reduced or view transitions are missing. One cut
// short past 1.5s ends where it was going.
export function navMorph(change: () => void) {
  if (matchMedia("(prefers-reduced-motion: reduce)").matches || !document.startViewTransition) return change();
  const root = document.documentElement;
  root.classList.add("nav-morph");
  const t = document.startViewTransition(() => flushSync(change));
  const stuck = setTimeout(() => t.skipTransition(), 1500);
  t.finished.finally(() => {
    clearTimeout(stuck);
    root.classList.remove("nav-morph");
  });
}
