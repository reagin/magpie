// How a dialog comes and goes, as magpie's own window draws it: it grows
// out of what was pressed to open it (a provider's row, a button) and
// folds back into it when it closes; with nothing to grow from it rises
// into place. The backdrop fades by itself, so the dialog never fades
// with it.

// Press is what was last pressed, kept to find where a dialog came from.
export type Press = { el: Element; x: number; time: number };

let last: Press | null = null;

// what a press can open a dialog from, besides a row: any control, or
// what says it opens one
const CONTROL = "[data-morph-from], button, [role=button], [role=menuitem], a";

// trackPresses notes every press, before anything acts on it.
export function trackPresses() {
  document.addEventListener(
    "pointerdown",
    (e) => {
      if (!(e.target instanceof Element)) return;
      const ctl = e.target.closest(CONTROL);
      // a row that opens its editor is pressed anywhere but on a control
      // of its own (its switch, its actions); its name is the row
      const row = e.target.closest("[data-morph-row]");
      const el = row && (!ctl || ctl.contains(row) || ctl.closest("[data-morph-who]")) ? row : ctl;
      if (el && !el.closest("[role=dialog]")) last = { el, x: e.clientX, time: performance.now() };
    },
    true,
  );
}

// takePress is the press a dialog opening now came from, if it was just now.
export function takePress(): Press | null {
  const p = last;
  last = null;
  return p && performance.now() - p.time < 1000 ? p : null;
}

// calm: the reader asked for less motion; then a dialog only fades
export const calm = () => matchMedia("(prefers-reduced-motion: reduce)").matches;

const IOS_EASE = "cubic-bezier(.32, .72, 0, 1)";
const SPRING = CSS.supports?.("animation-timing-function", "linear(0, 1)")
  ? "linear(0, 0.0203, 0.0723, 0.1448, 0.2292, 0.3188, 0.4086, 0.4951, 0.576, 0.6498, 0.7157, 0.7735, 0.8232, 0.8654, 0.9005, 0.9293, 0.9525, 0.9708, 0.9849, 0.9956, 1.0033, 1.0087, 1.0122, 1.0142, 1.015, 1.0151, 1.0146, 1.0136, 1.0124, 1.0111, 1.0097, 1.0084, 1.0071, 1.0059, 1.0049, 1.0039, 1.0031, 1.0024, 1.0018, 1.0013, 1)"
  : "cubic-bezier(.2, .9, .25, 1.02)";
// at rest the clip stands clear of the dialog, so its shadow shows whole
const MORPH_REST = "inset(-100px round 14px)";
// the backdrop gone: its colour and blur, faded on their own
const VEIL_OFF: Keyframe = { backgroundColor: "rgba(0, 0, 0, 0)", backdropFilter: "blur(0px) saturate(1)" };

// rowOwnRect: a row's logo and name, or that much of it round the press,
// for the dialog to grow out of rather than the whole width of the row
function rowOwnRect(row: Element, x: number): DOMRect {
  const r = row.getBoundingClientRect();
  const who = row.querySelector("[data-morph-who]");
  if (!who) return r;
  // where its words end: a range over the block itself spans its width
  let end = who.getBoundingClientRect().left;
  const text = document.createRange();
  const walk = document.createTreeWalker(who, NodeFilter.SHOW_TEXT);
  for (let n = walk.nextNode(); n; n = walk.nextNode()) {
    text.selectNodeContents(n);
    end = Math.max(end, text.getBoundingClientRect().right);
  }
  const w = Math.min(r.right, end + 12) - r.left;
  const left = x > r.left + w ? Math.max(r.left, Math.min(r.right - w, x - w / 2)) : r.left;
  return new DOMRect(left, r.top, w, r.height);
}

// originRect: where the dialog came from, as it is now, or null once it's
// gone or out of sight
function originRect(p: Press | null): DOMRect | null {
  if (!p || !p.el.isConnected) return null;
  const r = p.el.matches("[data-morph-row]") ? rowOwnRect(p.el, p.x) : p.el.getBoundingClientRect();
  return r.width && r.height && r.bottom > 0 && r.top < innerHeight ? r : null;
}

// morphFrom: the dialog drawn as the rect it grows out of: moved over it,
// scaled, and clipped to its shape
function morphFrom(from: DOMRect, to: { left: number; top: number; width: number; height: number }): Keyframe {
  const s = Math.max(0.3, Math.min(1, from.width / to.width));
  const dx = from.left + from.width / 2 - (to.left + to.width / 2);
  const dy = from.top + from.height / 2 - (to.top + to.height / 2);
  const w = Math.min(to.width, from.width / s);
  const h = Math.min(to.height, from.height / s);
  const r = Math.min(10, from.height / 2) / s;
  return { transform: `translate(${dx}px, ${dy}px) scale(${s})`, clipPath: `inset(${(to.height - h) / 2}px ${(to.width - w) / 2}px round ${r}px)` };
}

// growIn opens the dialog d over its backdrop m, out of the press p.
export function growIn(d: HTMLElement, m: HTMLElement | null, p: Press | null) {
  m?.animate([{ ...VEIL_OFF, offset: 0 }], { duration: 280, easing: "ease-out" });
  if (calm()) {
    d.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 160 });
    return;
  }
  const to = d.getBoundingClientRect();
  const from = originRect(p);
  d.animate(from ? [morphFrom(from, to), { transform: "none", clipPath: MORPH_REST }] : [{ transform: "translateY(24px) scale(.94)" }, { transform: "none" }], { duration: 400, easing: SPRING });
  d.animate([{ opacity: 0 }, { opacity: 1 }], { duration: from ? 140 : 240, easing: "ease-out" });
}

// foldOut closes the dialog back into the press p it came from, or lets it
// sink away; it resolves once it is gone.
export function foldOut(d: HTMLElement, m: HTMLElement | null, p: Press | null): Promise<void> {
  const all = [...(m?.getAnimations() ?? []), ...d.getAnimations()];
  // where an opening cut short left it, held while it turns back
  for (const a of all) {
    (a as Animation & { commitStyles?: () => void }).commitStyles?.();
    a.cancel();
  }
  d.style.pointerEvents = "none";
  const was = d.style.transform;
  d.style.transform = "none";
  const to = d.getBoundingClientRect();
  d.style.transform = was;
  const still = calm();
  const from = still ? null : originRect(p);
  const clip = d.style.clipPath || MORPH_REST;
  const shape: KeyframeAnimationOptions = { duration: from ? 300 : 200, easing: IOS_EASE, fill: "forwards" };
  const moves: Animation[] = [];
  if (m) moves.push(m.animate([VEIL_OFF], { ...shape, easing: "ease-out" }));
  if (still) moves.push(d.animate([{ opacity: 0 }], { duration: 140, fill: "forwards" }));
  else {
    moves.push(d.animate(from ? [{ transform: was || "none", clipPath: clip }, morphFrom(from, to)] : [{ transform: "translateY(14px) scale(.95)" }], shape));
    // it fades as it lands, linear: on the iOS curve it was all but gone halfway
    moves.push(d.animate([{ offset: from ? 0.6 : 0.2, opacity: getComputedStyle(d).opacity, easing: "ease-in" }, { opacity: 0 }], { ...shape, easing: "linear" }));
  }
  return Promise.all(moves.map((a) => a.finished)).then(
    () => undefined,
    () => undefined,
  );
}
