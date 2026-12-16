import { useCallback, useEffect, useRef, useState, type CSSProperties } from "react";

type Place = { top: number; edge: number };

// where a box's middle sits as it opens: a little above the window's,
// so what grows below it (an editor's Advanced opened) has room before
// it reaches the foot
const RISE = 0.4;

// where a box of this height sits in the window now: its middle at RISE
// of the window's height, at least 46px (12px on a phone) from its top
// and foot. Its height is the one it takes unbound, not the one its last
// place cut it to.
const placeOf = (el: HTMLElement): Place => {
  const edge = window.innerWidth < 640 ? 12 : 46;
  const bound = el.style.maxHeight;
  el.style.maxHeight = "none";
  const height = el.offsetHeight;
  el.style.maxHeight = bound;
  return { edge, top: Math.max(edge, Math.round(window.innerHeight * RISE - height / 2)) };
};

// useHeldTop places a dialog: a little above the window's middle as it opens,
// then holding its top while what it holds grows or shrinks, so nothing
// in it moves under the hand. It grows down to the window's edge, past
// which what it holds scrolls. A window that changes size places it anew.
// measure takes the box once it is in the page; style keeps it hidden
// until then, and placed says it is where it will rest.
export function useHeldTop() {
  const [place, setPlace] = useState<Place | null>(null);
  const box = useRef<HTMLElement | null>(null);
  const measure = useCallback((el: HTMLElement | null) => {
    box.current = el;
    if (el) setPlace((p) => p ?? placeOf(el));
  }, []);
  useEffect(() => {
    const again = () => box.current && setPlace(placeOf(box.current));
    window.addEventListener("resize", again);
    return () => window.removeEventListener("resize", again);
  }, []);
  const edge = place?.edge ?? (window.innerWidth < 640 ? 12 : 46);
  const top = place?.top ?? edge;
  const style: CSSProperties = { top, maxHeight: `calc(100dvh - ${top + edge}px)`, visibility: place ? undefined : "hidden" };
  return { measure, style, placed: place !== null };
}
