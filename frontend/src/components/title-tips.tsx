import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";

// a target taller than this gets its card under the line pointed at, not
// under all of it
const TALL = 96;
// the card's distance from its target, and from the window's edges
const GAP = 6;
const EDGE = 8;
// resting this long shows a card; one shown this recently lets the next
// show at once, as the tooltips (TooltipProvider) do
const DELAY = 400;
const SKIP = 300;

type Tip = { text: string; box: DOMRect; x: number; y: number };

const flat = (s: string) => s.replace(/\s+/g, " ").trim();
// cut is whether the element or anything in it shows less than it holds:
// an ellipsis, a clamp
const cut = (el: Element) => [el, ...el.querySelectorAll("*")].some((x) => x instanceof HTMLElement && (x.scrollWidth > x.clientWidth + 1 || x.scrollHeight > x.clientHeight + 1));
// says is whether a title would only say again what its element shows
// whole: the value on a truncated label is a tip while it is cut, and
// none once it fits; an action's name, while its label is hidden
const says = (el: Element, title: string) => flat((el instanceof HTMLElement ? el.innerText : el.textContent) ?? "") === flat(title) && !cut(el);

// TitleTips draws every title attribute as magpie's tooltip card (.tip)
// in place of the browser's own: resting the pointer on an element with
// a title shows its card under the element, over it when there is no
// room. A title that only repeats what its element shows in full shows
// nothing, the browser's own included. While the pointer is on it the element's title is emptied, so
// the browser draws none, its own or an ancestor's, and on leaving it is
// put back unless the page has set a title of its own meanwhile. The
// card goes on leaving, pressing, a key or scrolling, and comes back
// only once the pointer has left; a touch shows none.
export function TitleTips() {
  const [tip, setTip] = useState<Tip | null>(null);
  const card = useRef<HTMLDivElement>(null);

  useEffect(() => {
    let el: Element | null = null;
    let text = "";
    let timer = 0;
    let shown = false;
    let hidAt = 0;
    let x = 0;
    let y = 0;

    // the card goes; the title stays empty while the pointer is still on
    // its element, so the browser does not draw it after a click
    const dismiss = () => {
      clearTimeout(timer);
      if (shown) {
        shown = false;
        hidAt = performance.now();
        setTip(null);
      }
    };
    const release = () => {
      dismiss();
      if (el?.getAttribute("title") === "") el.setAttribute("title", text);
      el = null;
    };
    const show = () => {
      if (!el?.isConnected) return release();
      shown = true;
      setTip({ text, box: el.getBoundingClientRect(), x, y });
    };
    const over = (e: PointerEvent) => {
      if (e.pointerType === "touch") return;
      const t = e.target instanceof Element ? e.target.closest("[title]") : null;
      if (t === el) return;
      release();
      const v = t?.getAttribute("title");
      if (!t || !v?.trim()) return;
      el = t;
      text = v;
      t.setAttribute("title", "");
      if (says(t, v)) return;
      x = e.clientX;
      y = e.clientY;
      if (performance.now() - hidAt < SKIP) show();
      else timer = window.setTimeout(show, DELAY);
    };
    const move = (e: PointerEvent) => {
      x = e.clientX;
      y = e.clientY;
    };
    const out = (e: PointerEvent) => {
      const to = e.relatedTarget as Node | null;
      if (el && !(to && el.contains(to))) release();
    };

    const opts = { capture: true, passive: true };
    addEventListener("pointerover", over, opts);
    addEventListener("pointermove", move, opts);
    addEventListener("pointerout", out, opts);
    addEventListener("pointerdown", dismiss, opts);
    addEventListener("keydown", dismiss, opts);
    addEventListener("scroll", dismiss, opts);
    addEventListener("blur", dismiss);
    return () => {
      release();
      removeEventListener("pointerover", over, opts);
      removeEventListener("pointermove", move, opts);
      removeEventListener("pointerout", out, opts);
      removeEventListener("pointerdown", dismiss, opts);
      removeEventListener("keydown", dismiss, opts);
      removeEventListener("scroll", dismiss, opts);
      removeEventListener("blur", dismiss);
    };
  }, []);

  // placed before it is painted, once its size is known
  useLayoutEffect(() => {
    const c = card.current;
    if (!tip || !c) return;
    const { box, x, y } = tip;
    const at = box.height <= TALL ? box : { top: y - 10, bottom: y + 14 };
    const w = c.offsetWidth;
    const h = c.offsetHeight;
    const down = at.bottom + GAP + h <= innerHeight - EDGE;
    c.style.left = `${Math.max(EDGE, Math.min(x - 12, innerWidth - EDGE - w))}px`;
    c.style.top = `${down ? at.bottom + GAP : Math.max(EDGE, at.top - GAP - h)}px`;
    c.style.transformOrigin = down ? "12px top" : "12px bottom";
    c.dataset.side = down ? "bottom" : "top";
  }, [tip]);

  if (!tip) return null;
  return createPortal(
    <div ref={card} aria-hidden className="tip pointer-events-none fixed top-0 left-0 z-[60]">
      {tip.text}
    </div>,
    document.body,
  );
}
