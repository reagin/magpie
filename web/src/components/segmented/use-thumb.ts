import { useLayoutEffect, useRef, useState } from "react";

type Thumb = { left: number; width: number; shown: boolean };

// useThumb places a segmented control's thumb under its current item
// (the element in the container marked data-current), again whenever the
// container or that item changes size.
export function useThumb(current: string | undefined) {
  const ref = useRef<HTMLDivElement>(null);
  const [thumb, setThumb] = useState<Thumb>({ left: 0, width: 0, shown: false });
  const [moved, setMoved] = useState(false);

  useLayoutEffect(() => {
    const box = ref.current;
    if (!box) return;
    const place = () => {
      const el = box.querySelector<HTMLElement>("[data-current='true']");
      setThumb(el ? { left: el.offsetLeft, width: el.offsetWidth, shown: true } : (t) => ({ ...t, shown: false }));
    };
    // a control wider than its room scrolls inside itself: the current
    // item is brought into view
    box.querySelector<HTMLElement>("[data-current='true']")?.scrollIntoView({ block: "nearest", inline: "nearest" });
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

  return { ref, thumb, animate: moved };
}
