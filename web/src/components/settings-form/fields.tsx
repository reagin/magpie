import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { cn } from "cn";

// a number typed into a field, its unit inside the field at the end
export function NumberField({ id, value, onChange, unit, className, min = 0 }: { id?: string; value: number | undefined; onChange: (v: number) => void; unit?: string; className?: string; min?: number }) {
  return (
    <div className={cn("relative w-36", className)}>
      <Input
        id={id}
        type="number"
        inputMode="numeric"
        min={min}
        className={cn("tabular-nums", unit && "pr-12")}
        value={value ?? 0}
        onChange={(e) => onChange(Math.max(min, Number(e.target.value) || 0))}
      />
      {unit && <span className="pointer-events-none absolute top-1/2 right-3 -translate-y-1/2 text-xs text-muted-foreground">{unit}</span>}
    </div>
  );
}

export function ToggleField({ id, checked, onChange, label }: { id?: string; checked: boolean | undefined; onChange: (v: boolean) => void; label: string }) {
  return <Switch id={id} checked={!!checked} onCheckedChange={onChange} aria-label={label} />;
}

export type Choice = { value: string; label: string };

// Radix's Select takes no "" value: the default is sent as this and
// read back as ""
const none = "__default";

export function ChoiceField({ id, value, onChange, choices, className }: { id?: string; value: string | undefined; onChange: (v: string) => void; choices: Choice[]; className?: string }) {
  return (
    <Select value={value || none} onValueChange={(v) => onChange(v === none ? "" : v)}>
      <SelectTrigger id={id} className={cn("w-56", className)}><SelectValue /></SelectTrigger>
      <SelectContent>
        {choices.map((c) => <SelectItem key={c.value || none} value={c.value || none}>{c.label}</SelectItem>)}
      </SelectContent>
    </Select>
  );
}
