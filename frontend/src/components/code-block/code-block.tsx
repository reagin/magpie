import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { cn } from "cn";
import { CopyButton } from "@/components/copy-button";
import { ScrollArea } from "@/components/ui/scroll-area";
import { highlight, type CodeLang, type Piece, type Tone } from "./highlight";

const tones: Record<Tone, string> = {
  keyword: "text-code-keyword",
  string: "text-code-string",
  name: "text-code-name",
  comment: "text-muted-foreground",
};

// Tinted is code's pieces, each in its tone's colour
export function Tinted({ pieces }: { pieces: Piece[] }) {
  return pieces.map((p, i) => (p.tone ? <span key={i} className={tones[p.tone]}>{p.text}</span> : p.text));
}

// the most a block is tall; a longer example scrolls inside it
const most = 320;

// CodeBlock shows a short example to copy, coloured for its language. It
// is as tall as its lines up to its most, easing to a new height when the
// example changes, and wraps a long line rather than scroll sideways. A
// muted block is a state (reading, say): plain and with nothing to copy.
// copyText is what the copy button takes when it differs from what is
// shown: an example shows a key masked and copies it whole.
export function CodeBlock({ code, copyText, lang, copyLabel, muted, className }: { code: string; copyText?: string; lang: CodeLang; copyLabel?: string; muted?: boolean; className?: string }) {
  const pre = useRef<HTMLPreElement>(null);
  const [height, setHeight] = useState<number>();
  useLayoutEffect(() => {
    const el = pre.current;
    if (!el) return;
    const fit = () => setHeight(Math.min(el.offsetHeight, most));
    fit();
    const watch = new ResizeObserver(fit);
    watch.observe(el);
    return () => watch.disconnect();
  }, []);
  const pieces = useMemo(() => (muted ? [{ text: code }] : highlight(code, lang)), [code, lang, muted]);
  return (
    <div className={cn("relative", className)}>
      <ScrollArea className="rounded-md bg-surface-2 transition-[height] duration-240 ease-(--ease-out)" style={{ height }}>
        <pre ref={pre} className={cn("px-3 py-2.5 pr-10 font-mono text-xs leading-[1.6] whitespace-pre-wrap select-text [overflow-wrap:anywhere]", muted && "text-muted-foreground")}>
          <code><Tinted pieces={pieces} /></code>
        </pre>
      </ScrollArea>
      {/* the button's corner covers to the box's edge, so a line scrolled
          under it does not show beside it */}
      {copyLabel && !muted && (
        <span className="absolute top-0 right-0 flex rounded-tr-md bg-surface-2 p-1.5">
          <CopyButton text={copyText ?? code} label={copyLabel} />
        </span>
      )}
    </div>
  );
}
