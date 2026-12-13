import type { ReactNode } from "react";
import { List, SectionLabel } from "@/components/list";
import { cn } from "cn";

// SettingsSection is one card of settings rows under its label.
export function SettingsSection({ title, children, aside }: { title?: string; children: ReactNode; aside?: ReactNode }) {
  return (
    <section className="flex flex-col gap-1.5">
      {title && <SectionLabel aside={aside}>{title}</SectionLabel>}
      <List>{children}</List>
    </section>
  );
}

// SettingRow is magpie's settings row: its name, and a line of what it
// does where one is needed, at the left, its control at the row's end
// (DESIGN.md). hint says what the picked option does, on hover; the
// settings search finds the row by its label.
export function SettingRow({ label, htmlFor, sub, hint, children, className }: { label: string; htmlFor?: string; sub?: ReactNode; hint?: string; children: ReactNode; className?: string }) {
  return (
    <div data-setting={label} className={cn("flex min-h-12 flex-wrap items-center gap-x-3.5 gap-y-2 px-3.5 py-3 transition-colors duration-200 ease-out data-found:bg-primary-soft", className)}>
      <div className="min-w-0 flex-[1_1_14em]" title={hint}>
        <label htmlFor={htmlFor} className="text-sm font-medium">{label}</label>
        {sub && <div className="mt-0.5 text-sub text-text-secondary">{sub}</div>}
      </div>
      <div className="ml-auto flex max-w-full min-w-0 items-center justify-end gap-2">{children}</div>
    </div>
  );
}
