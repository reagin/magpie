import { useEffect, useState } from "react";
import { Segmented } from "@/components/segmented";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "cn";

// A typed value is saved when the field is left or Enter is pressed, and
// only when it changed.
function useCommitted<T>(value: T, commit: (v: T) => void) {
  const [draft, setDraft] = useState(value);
  useEffect(() => setDraft(value), [value]);
  return { draft, setDraft, done: () => draft !== value && commit(draft) };
}

export function TextField({ id, value, onCommit, placeholder, className, label }: { id?: string; value: string | undefined; onCommit: (v: string) => void; placeholder?: string; className?: string; label?: string }) {
  const f = useCommitted(value ?? "", (v) => onCommit(v.trim()));
  return (
    <Input
      id={id}
      aria-label={label}
      className={cn("w-full font-mono", className)}
      value={f.draft}
      placeholder={placeholder}
      onChange={(e) => f.setDraft(e.target.value)}
      onBlur={f.done}
      onKeyDown={(e) => e.key === "Enter" && (e.currentTarget as HTMLInputElement).blur()}
      autoComplete="off"
      spellCheck={false}
    />
  );
}

// a number typed into a field, its unit after it, kept from min to max.
// With empty, the default a 0 stands for: 0 shows as an empty field with
// the default in it, and a field emptied saves 0.
export function NumberField({ id, value, onCommit, unit, min = 0, max, empty, label }: { id?: string; value: number | undefined; onCommit: (v: number) => void; unit?: string; min?: number; max?: number; empty?: number; label?: string }) {
  const f = useCommitted(empty !== undefined && !value ? "" : String(value ?? 0), (v) => {
    if (empty !== undefined && !v.trim()) return onCommit(0);
    const n = Math.max(min, Number(v) || 0);
    onCommit(max === undefined ? n : Math.min(max, n));
  });
  return (
    <span className="flex items-center gap-1.5">
      <Input
        id={id}
        type="number"
        inputMode="numeric"
        min={min}
        max={max}
        placeholder={empty === undefined ? undefined : String(empty)}
        aria-label={label}
        className="h-6 w-[72px] text-right tabular-nums"
        value={f.draft}
        onChange={(e) => f.setDraft(e.target.value)}
        onBlur={f.done}
        onKeyDown={(e) => e.key === "Enter" && (e.currentTarget as HTMLInputElement).blur()}
      />
      {unit && <span className="text-xs text-muted-foreground">{unit}</span>}
    </span>
  );
}

// LinesField is a list typed one item a line, saved whole when the field
// is left and only when it changed; blank lines and spaces around an item
// are dropped. It grows with its lines up to 12rem, then scrolls.
export function LinesField({ id, value, onCommit, placeholder, label, className }: { id?: string; value: string[] | undefined; onCommit: (v: string[]) => void; placeholder?: string; label?: string; className?: string }) {
  const text = (value ?? []).join("\n");
  return (
    <Textarea
      id={id}
      key={text}
      aria-label={label}
      className={cn("max-h-48 min-h-20 w-full font-mono", className)}
      defaultValue={text}
      placeholder={placeholder}
      onBlur={(e) => {
        const next = e.target.value.split("\n").map((w) => w.trim()).filter(Boolean);
        if (next.join("\n") !== text) onCommit(next);
      }}
      spellCheck={false}
    />
  );
}

export function ToggleField({ id, checked, onChange, label }: { id?: string; checked: boolean | undefined; onChange: (v: boolean) => void; label: string }) {
  return <Switch id={id} checked={!!checked} onCheckedChange={onChange} aria-label={label} />;
}

export type Choice = { value: string; label: string };

// Radix's Select takes no "" value: the default is sent as this and
// read back as ""
const none = "__default";

// ChoiceField is a few choices as segments, more as the grey pick, as
// magpie's settings rows offer them.
// select keeps it a select however few and short its choices are, as a
// column of them in a list's rows reads as one kind of control.
export function ChoiceField({ id, value, onChange, choices, label, className, select }: { id?: string; value: string | undefined; onChange: (v: string) => void; choices: Choice[]; label: string; className?: string; select?: boolean }) {
  const short = !select && choices.length <= 5 && choices.every((c) => c.label.length <= 10);
  if (short) {
    return <Segmented label={label} value={value ?? ""} onChange={onChange} items={choices.map((c) => ({ value: c.value, label: c.label }))} />;
  }
  return (
    <Select value={value || none} onValueChange={(v) => onChange(v === none ? "" : v)}>
      <SelectTrigger id={id} aria-label={label} title={choices.find((c) => c.value === (value ?? ""))?.label} className={cn("max-w-64", className)}><SelectValue /></SelectTrigger>
      <SelectContent align="end">
        {choices.map((c) => <SelectItem key={c.value || none} value={c.value || none}>{c.label}</SelectItem>)}
      </SelectContent>
    </Select>
  );
}
