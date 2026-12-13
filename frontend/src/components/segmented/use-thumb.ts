import { useLayoutEffect, useRef, useState, type CSSProperties } from "react";

type Thumb = { left: number; width: number; shown: boolean };

// the sides a control scrolled inside itself has more of beyond its edge
type Clip = { start: boolean; end: boolean };

// edgeMask fades a scrolling control out at the sides that have more, so
// an item cut at its edge reads as more to scroll to, not as missing
export function edgeMask(c: Clip): CSSProperties | undefined {
  if (!c.start && !c.end) return undefined;
  const m = `linear-gradient(to right, ${c.start ? "transparent, #000 20px" : "#000"}, ${c.end ? "#000 calc(100% - 20px), transparent" : "#000"})`;
  return { maskImage: m, WebkitMaskImage: m };
}

// useThumb places a segmented control's thumb under its current item
// (the element in the container marked data-current), again whenever the
// container or that item changes size; clip says which of its sides have
// more beyond them when it is too wide for its room.
export function useThumb(current: string | undefined) {
  const ref = useRef<HTMLDivElement>(null);
  const [thumb, setThumb] = useState<Thumb>({ left: 0, width: 0, shown: false });
  const [moved, setMoved] = useState(false);
  const [clip, setClip] = useState<Clip>({ start: false, end: false });

  useLayoutEffect(() => {
    const box = ref.current;
    if (!box) return;
    const measure = () => {
      const start = box.scrollLeft > 1;
      const end = box.scrollLeft + box.clientWidth < box.scrollWidth - 1;
      setClip((c) => (c.start === start && c.end === end ? c : { start, end }));
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(box);
    box.addEventListener("scroll", measure, { passive: true });
    return () => {
      ro.disconnect();
      box.removeEventListener("scroll", measure);
    };
  }, []);

  useLayoutEffect(() => {
    const box = ref.current;
    if (!box) return;
    const place = () => {
      const el = box.querySelector<HTMLElement>("[data-current='true']");
      setThumb(el ? { left: el.offsetLeft, width: el.offsetWidth, shown: true } : (t) => ({ ...t, shown: false }));
    };
    // a control wider than its room scrolls inside itself, sideways only:
    // the current item is brought into view without moving the page
    const cur = box.querySelector<HTMLElement>("[data-current='true']");
    if (cur && box.scrollWidth > box.clientWidth) {
      if (cur.offsetLeft < box.scrollLeft) box.scrollLeft = cur.offsetLeft;
      else if (cur.offsetLeft + cur.offsetWidth > box.scrollLeft + box.clientWidth) box.scrollLeft = cur.offsetLeft + cur.offsetWidth - box.clientWidth;
    }
    place();
    const ro = new ResizeObserver(place);
    ro.observe(box);
    box.querySelectorAll("[data-segment]").forEach((el) => ro.observe(el));
    return () => ro.disconnect();
  }, [current]);

  // the first placing doesn't slide in from the left
  useLayoutEffect(() => {
    if (thumb.shown && !moved) requestAnimationFrame(() => setMoved(true));
  }, [thumb.shown, moved]);

  return { ref, thumb, animate: moved, clip };
}
