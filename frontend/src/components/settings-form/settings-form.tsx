import type { ReactNode } from "react";
import { List, SectionLabel } from "@/components/list";
import { cn } from "cn";

// SettingsSection is one card of settings rows under its label: every
// group is named, a section of one group too.
export function SettingsSection({ title, children, aside }: { title: string; children: ReactNode; aside?: ReactNode }) {
  return (
    <section className="flex flex-col gap-1.5">
      <SectionLabel aside={aside}>{title}</SectionLabel>
      <List>{children}</List>
    </section>
  );
}

// SettingRow is magpie's settings row: its name, and a line of what it
// does where one is needed, at the left, its control at the row's end
// (DESIGN.md). hint says what the picked option does, on hover; the
// settings search finds the row by its label.
// stack is a row whose control is something typed: the name with that
// line at its other end, and the field across the whole row below.
// find is what the search finds it by where its label is not enough, as
// for a row of the same name in another group.
export function SettingRow({ label, htmlFor, sub, hint, children, className, stack, find = label }: { label: string; htmlFor?: string; sub?: ReactNode; hint?: string; children: ReactNode; className?: string; stack?: boolean; find?: string }) {
  if (stack) {
    return (
      <div data-setting={find} className={cn("flex flex-col gap-2 px-3.5 py-3 transition-colors duration-200 ease-out data-found:bg-primary-soft", className)}>
        <div className="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-0.5" title={hint}>
          <label htmlFor={htmlFor} className="shrink-0 text-sm font-medium">{label}</label>
          {sub && <div className="min-w-0 flex-[1_1_16em] text-sub text-text-secondary sm:text-right">{sub}</div>}
        </div>
        {children}
      </div>
    );
  }
  return (
    <div data-setting={find} className={cn("flex min-h-12 flex-wrap items-center gap-x-3.5 gap-y-2 px-3.5 py-3 transition-colors duration-200 ease-out data-found:bg-primary-soft", className)}>
      <div className="min-w-0 flex-[1_1_14em]" title={hint}>
        <label htmlFor={htmlFor} className="text-sm font-medium">{label}</label>
        {sub && <div className="mt-0.5 text-sub text-text-secondary">{sub}</div>}
      </div>
      {/* beside the name the control sits at the row's end, the name taking
          the room between; wrapped under it, at its start, under the name */}
      <div className="flex max-w-full min-w-0 items-center gap-2">{children}</div>
    </div>
  );
}
