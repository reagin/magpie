// The series a provider's models are grouped under in its editor: the
// first word of a model's name without its version (Claude, GPT, Gemini,
// Grok), or the vendor of a vendor/model id (anthropic/claude-opus-4.5).
// A series of a single model joins the others at the end.

export type Named = { id: string; name?: string };
export type Series = { key: string; label: string; ids: string[] };

// the key of the series of single models, which no first word makes
export const OTHERS = " others";

const shownName = (m: Named) => (m.name && m.name !== m.id ? m.name : m.id);

function seriesOf(m: Named): { key: string; label: string } {
  const slash = m.id.indexOf("/");
  if (slash > 0) {
    const vendor = m.id.slice(0, slash);
    // OpenRouter names its vendor before a colon: "Anthropic: Claude Opus 4.5"
    const said = m.name?.match(/^([^:/]+):\s/)?.[1];
    return { key: vendor.toLowerCase(), label: said ?? vendor };
  }
  const word = shownName(m).trim().split(/[\s_:-]+/)[0] ?? "";
  // the version a word ends in: Qwen3, o4
  const bare = word.replace(/\d+(?:\.\d+)*$/, "") || word;
  return { key: bare.toLowerCase(), label: bare.length > 1 ? bare : `${bare} 系列` };
}

// seriesIn groups models by series in the order each first appears in
// the list, the series of a single model last, together under OTHERS
export function seriesIn(models: Named[]): Series[] {
  const by = new Map<string, Series>();
  for (const m of models) {
    const { key, label } = seriesOf(m);
    let s = by.get(key);
    if (!s) by.set(key, (s = { key, label, ids: [] }));
    s.ids.push(m.id);
  }
  const out: Series[] = [];
  const rest: Series = { key: OTHERS, label: "其他", ids: [] };
  for (const s of by.values()) {
    if (s.ids.length > 1) out.push(s);
    else rest.ids.push(...s.ids);
  }
  if (rest.ids.length) out.push(rest);
  return out;
}

// a name's words, without what it says in brackets, (NO ZDR), which
// orders models only where all else is the same
const words = (s: string) => s.toLowerCase().replace(/\([^)]*\)/g, " ").split(/[\s_:/-]+/).filter(Boolean);
const version = /^v?(\d+(?:\.\d+)*)$/;

// how far version a is ahead of b
function ahead(a: string, b: string): number {
  const x = a.split(".").map(Number), y = b.split(".").map(Number);
  for (let i = 0; i < Math.max(x.length, y.length); i++) {
    const d = (x[i] ?? 0) - (y[i] ?? 0);
    if (d) return d;
  }
  return 0;
}

// byLine orders a series' models line by line, the newest version of a
// line first and its variants right after it: Opus 5.5, Opus 5.5 Fast,
// Opus 5, Opus 5 Thinking, Opus 4.8
export function byLine(a: Named, b: Named): number {
  const x = words(shownName(a)), y = words(shownName(b));
  for (let i = 0; i < Math.min(x.length, y.length); i++) {
    if (x[i] === y[i]) continue;
    const vx = version.exec(x[i])?.[1], vy = version.exec(y[i])?.[1];
    if (vx && vy) {
      const d = ahead(vy, vx);
      if (d) return d;
      continue;
    }
    if (vx || vy) return vx ? -1 : 1;
    return x[i].localeCompare(y[i], "en", { numeric: true });
  }
  return x.length - y.length || shownName(a).localeCompare(shownName(b), "en", { numeric: true });
}
