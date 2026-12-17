import { highlight, type Piece } from "@/components/code-block";

// what a body is, read off its text: JSON, an event stream, or text
export type BodyKind = "json" | "sse" | "text";
export type Body = { text: string; kind: BodyKind };

// past this, a body is shown as it is, uncoloured: a span for every key
// of a long request's history would slow the window more than it helps
const tintMost = 200_000;

// jsonOf is t as indented JSON; null when it isn't JSON
export function jsonOf(t: string): string | null {
  const s = t.trim();
  if (!(s.startsWith("{") || s.startsWith("["))) return null;
  try {
    return JSON.stringify(JSON.parse(s), null, 2);
  } catch {
    return null;
  }
}

// bodyOf is a body laid out by what it is: JSON indented; an event stream
// (a streamed reply) an event a block, as it came; anything else as it came
export function bodyOf(raw: string): Body {
  const j = jsonOf(raw);
  if (j !== null) return { text: j, kind: "json" };
  const t = raw.replace(/\r\n/g, "\n");
  if (/^(event|data|id|retry|):/.test(t.trimStart())) return { text: t.trim(), kind: "sse" };
  return { text: raw, kind: "text" };
}

// an event stream's line: its field faint, an event's name as a word, and
// a data line's JSON coloured as JSON
function streamLine(line: string, out: Piece[]) {
  const m = /^([a-z]*):( ?)(.*)$/.exec(line);
  if (!m) return out.push({ text: line });
  out.push({ text: `${m[1]}:${m[2]}`, tone: "comment" });
  const v = m[3];
  if (m[1] === "event") out.push({ text: v, tone: "keyword" });
  else if (m[1] === "data" && (v.startsWith("{") || v.startsWith("["))) out.push(...highlight(v, "json"));
  else out.push({ text: v });
}

// tintOf is a body's pieces to colour
export function tintOf(b: Body): Piece[] {
  if (b.kind === "text" || b.text.length > tintMost) return [{ text: b.text }];
  if (b.kind === "json") return highlight(b.text, "json");
  const out: Piece[] = [];
  b.text.split("\n").forEach((line, i) => {
    if (i) out.push({ text: "\n" });
    streamLine(line, out);
  });
  return out;
}
