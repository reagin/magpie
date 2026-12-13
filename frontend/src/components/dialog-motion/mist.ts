// How a dialog comes and goes. Opening, its backdrop fades in, a mist
// drifts in where the dialog will rest and thickens, and the dialog
// condenses out of it, from a blur to sharp; closing, the dialog blurs
// back into mist that drifts apart and thins away while the backdrop
// clears. Only transform, opacity and blur move, so it all runs on the
// compositor and stays smooth while the page mounts what the dialog holds.

// calm: the reader asked for less motion; then a dialog only fades
export const calm = () => matchMedia("(prefers-reduced-motion: reduce)").matches;

// the appear curve (DESIGN.md)
const MOVE = "cubic-bezier(.23, 1, .32, 1)";
// how long a puff of mist drifts, and how many make the mist
const DRIFT = 680;
const PUFFS = 11;

// the mist each dialog has about it now, to clear when it turns back
const mists = new WeakMap<HTMLElement, HTMLElement>();

// clouds: three shapes of mist in one colour, drawn once a colour: soft
// lumps of uneven density, thick at the heart and clear at the edge
const clouds = new Map<string, string[]>();
function cloudsIn(tint: string): string[] {
  let c = clouds.get(tint);
  if (!c) clouds.set(tint, (c = [7, 19, 41].map((seed) => drawCloud(tint, seed))));
  return c;
}

function drawCloud(tint: string, seed: number): string {
  const S = 128;
  const c = document.createElement("canvas");
  c.width = c.height = S;
  const g = c.getContext("2d");
  if (!g) return "none";
  let s = seed;
  const rnd = () => (s = (s * 16807) % 2147483647) / 2147483647;
  for (let i = 0; i < 24; i++) {
    const a = rnd() * 2 * Math.PI;
    const d = Math.sqrt(rnd()) * S * 0.22;
    const x = S / 2 + Math.cos(a) * d;
    const y = S / 2 + Math.sin(a) * d;
    const r = S * (0.1 + rnd() * 0.16);
    const lump = g.createRadialGradient(x, y, 0, x, y, r);
    lump.addColorStop(0, `rgba(255,255,255,${0.16 + rnd() * 0.2})`);
    lump.addColorStop(1, "rgba(255,255,255,0)");
    g.fillStyle = lump;
    g.fillRect(x - r, y - r, 2 * r, 2 * r);
  }
  // the lumps' density kept, in the mist's colour
  g.globalCompositeOperation = "source-in";
  g.fillStyle = tint;
  g.fillRect(0, 0, S, S);
  return `url(${c.toDataURL()})`;
}

type Puff = { el: HTMLElement; dx: number; dy: number; turn: number; delay: number };

// mistOver lays a mist over the rect r, just behind the dialog d: puffs
// strewn like the seeds of a sunflower, so any shape is covered evenly
function mistOver(d: HTMLElement, r: DOMRect): { layer: HTMLElement; puffs: Puff[] } {
  const layer = document.createElement("div");
  layer.setAttribute("aria-hidden", "true");
  layer.style.cssText = `position:fixed;left:${r.left}px;top:${r.top}px;width:${r.width}px;height:${r.height}px;z-index:50;pointer-events:none`;
  const shapes = cloudsIn(getComputedStyle(d).getPropertyValue("--mist").trim() || "#fff");
  const size = Math.sqrt(r.width * r.height);
  const puffs: Puff[] = [];
  for (let i = 0; i < PUFFS; i++) {
    const k = Math.sqrt((i + 0.5) / PUFFS);
    const a = i * 2.39996 + Math.random() * 0.6;
    const dx = Math.cos(a) * k * r.width * 0.42;
    const dy = Math.sin(a) * k * r.height * 0.42;
    const w = size * (0.5 + Math.random() * 0.25);
    const h = w * (0.65 + Math.random() * 0.25);
    const el = document.createElement("div");
    el.style.cssText = `position:absolute;left:${r.width / 2 + dx - w / 2}px;top:${r.height / 2 + dy - h / 2}px;width:${w}px;height:${h}px;opacity:0;background:${shapes[i % shapes.length]} center/100% 100% no-repeat`;
    layer.append(el);
    puffs.push({ el, dx, dy, turn: (Math.random() - 0.5) * 28, delay: i * 10 });
  }
  clear(d, true);
  d.before(layer);
  mists.set(d, layer);
  return { layer, puffs };
}

// drift runs the puffs' moves, and takes the mist away once they end
function drift(d: HTMLElement, layer: HTMLElement, moves: Animation[]) {
  const drop = () => {
    if (mists.get(d) !== layer) return;
    mists.delete(d);
    layer.remove();
  };
  Promise.all(moves.map((a) => a.finished)).then(drop, drop);
}

// clear takes away the mist still about the dialog d, thinning it out
// when soft
function clear(d: HTMLElement, soft: boolean) {
  const layer = mists.get(d);
  if (!layer) return;
  mists.delete(d);
  if (!soft) return layer.remove();
  for (const p of layer.children)
    for (const a of p.getAnimations()) {
      a.commitStyles();
      a.cancel();
    }
  const gone = () => layer.remove();
  layer.animate([{ opacity: 0 }], { duration: 200, easing: "ease-out", fill: "forwards" }).finished.then(gone, gone);
}

// gather opens the dialog d over its backdrop m: the mist drifts in and
// thickens, and the dialog condenses out of it.
export function gather(d: HTMLElement, m: HTMLElement | null) {
  m?.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 260, easing: "ease-out" });
  if (calm()) {
    d.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 160 });
    return;
  }
  const { layer, puffs } = mistOver(d, d.getBoundingClientRect());
  drift(
    d,
    layer,
    puffs.flatMap(({ el, dx, dy, turn, delay }) => [
      // from further out, larger and turned, each puff drifts in and
      // thins away as the dialog thickens over it
      el.animate(
        [
          { transform: `translate(${dx * 0.7}px, ${dy * 0.7}px) scale(1.5) rotate(${turn}deg)` },
          { transform: `translate(${-dx * 0.15}px, ${-dy * 0.15}px) scale(.8)` },
        ],
        { duration: DRIFT, delay: 40 + delay, easing: MOVE },
      ),
      el.animate([{ opacity: 0 }, { opacity: 0.6, offset: 0.4 }, { opacity: 0 }], { duration: DRIFT, delay: 40 + delay }),
    ]),
  );
  // the dialog condenses: from a blur and a little larger, to sharp
  d.animate([{ transform: "scale(1.04)" }, { transform: "none" }], { duration: 620, delay: 150, easing: MOVE, fill: "backwards" });
  d.animate([{ opacity: 0, filter: "blur(22px)" }, { opacity: 1, filter: "blur(0px)" }], { duration: 520, delay: 150, easing: "cubic-bezier(.3, .6, .35, 1)", fill: "backwards" });
}

// scatter closes the dialog d: it blurs and swells into mist that drifts
// apart, and the backdrop clears; it resolves once the dialog and its
// backdrop are gone, while the last of the mist thins away on its own.
export function scatter(d: HTMLElement, m: HTMLElement | null): Promise<void> {
  // where an opening cut short left it, held while it turns back
  for (const a of [...(m?.getAnimations() ?? []), ...d.getAnimations()]) {
    a.commitStyles();
    a.cancel();
  }
  // inert, not pointer-events, which the dialog's own style sets
  d.inert = true;
  const moves: Animation[] = [];
  if (m) moves.push(m.animate([{ opacity: 0 }], { duration: 360, delay: 140, easing: "ease-out", fill: "forwards" }));
  if (calm()) {
    clear(d, true);
    moves.push(d.animate([{ opacity: 0 }], { duration: 140, fill: "forwards" }));
  } else {
    const { layer, puffs } = mistOver(d, d.getBoundingClientRect());
    drift(
      d,
      layer,
      puffs.flatMap(({ el, dx, dy, turn, delay }) => [
        el.animate(
          [
            { transform: `translate(${-dx * 0.1}px, ${-dy * 0.1}px) scale(.75)` },
            { transform: `translate(${dx * 0.8}px, ${dy * 0.8}px) scale(1.6) rotate(${turn}deg)` },
          ],
          { duration: DRIFT, delay, easing: MOVE },
        ),
        el.animate([{ opacity: 0 }, { opacity: 0.55, offset: 0.3 }, { opacity: 0 }], { duration: DRIFT, delay }),
      ]),
    );
    // the dialog loosens into the mist: it blurs and swells as it thins
    moves.push(d.animate([{ transform: "scale(1.05)" }], { duration: 460, easing: MOVE, fill: "forwards" }));
    moves.push(d.animate([{ filter: "blur(24px)" }], { duration: 440, easing: "cubic-bezier(.2, .6, .35, 1)", fill: "forwards" }));
    moves.push(d.animate([{ opacity: 0 }], { duration: 440, easing: "cubic-bezier(.5, 0, .75, 0)", fill: "forwards" }));
  }
  return Promise.all(moves.map((a) => a.finished)).then(
    () => undefined,
    () => undefined,
  );
}

// settle puts a dialog and its backdrop back at rest at once, its mist gone
export function settle(d: HTMLElement | null, m: HTMLElement | null) {
  for (const el of [d, m]) {
    if (!el) continue;
    for (const a of el.getAnimations()) a.cancel();
    el.inert = false;
    el.style.transform = el.style.filter = el.style.opacity = "";
  }
  if (d) clear(d, false);
}
