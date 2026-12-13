import { useEffect, useState } from "react";
import { Plus } from "lucide-react";
import { accents, defaultAccent } from "@/api/appearance.api";
import { cn } from "cn";

// AccentPicker is the accent's dots, magpie's own graphite first, and a
// colour of the user's own: the ring marks the one in use. Graphite saved
// as its colour is the default's dot, being the same look.
export function AccentPicker({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  // the colour being picked shows on its dot, and is saved once the
  // picker closes rather than at every step of the drag
  const [picking, setPicking] = useState<string | null>(null);
  useEffect(() => setPicking(null), [value]);
  const custom = picking ?? value;
  const isOn = (a: string, v: string) => a === v || (!a && v.toLowerCase() === defaultAccent);
  const own = !!custom && !accents.some((a) => isOn(a.value, custom));
  // the ring outside a dot marks the colour in use; keyboard focus is a
  // ring of the card's colour inside it, so the two never read alike
  const dot = "relative flex size-[18px] cursor-pointer items-center justify-center rounded-full outline-none ring-offset-2 ring-offset-card transition-shadow after:pointer-events-none after:absolute after:inset-[3px] after:rounded-full after:border-2 after:border-card after:opacity-0 focus-visible:after:opacity-100 has-[:focus-visible]:after:opacity-100";
  return (
    <div role="radiogroup" aria-label="强调色" className="flex items-center gap-2">
      {accents.map((a) => (
        <button
          key={a.label}
          type="button"
          role="radio"
          aria-checked={isOn(a.value, value)}
          aria-label={a.label}
          title={a.label}
          className={cn(dot, isOn(a.value, value) && "ring-2 ring-primary")}
          style={{ background: a.color, "--swatch": a.color } as React.CSSProperties}
          onClick={() => onChange(a.value)}
        />
      ))}
      <label
        title="自定义颜色"
        className={cn(dot, "overflow-hidden", own ? "ring-2 ring-[color:var(--swatch)]" : "bg-pill text-muted-foreground hover:bg-pill-hover")}
        style={own ? ({ background: custom, "--swatch": custom } as React.CSSProperties) : undefined}
      >
        {!own && <Plus className="size-3" aria-hidden />}
        <input
          type="color"
          aria-label="自定义颜色"
          className="absolute inset-0 cursor-pointer opacity-0"
          value={own ? custom : defaultAccent}
          onChange={(e) => setPicking(e.target.value)}
          onBlur={() => picking && picking !== value && onChange(picking)}
        />
      </label>
    </div>
  );
}
