import type { ReactNode } from "react";
import { CircleHelp } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "cn";

// SettingsSection is one card of rows divided by hairlines.
export function SettingsSection({ title, children, aside }: { title: string; children: ReactNode; aside?: ReactNode }) {
  return (
    <section className="flex flex-col gap-2">
      <div className="flex h-6 items-center justify-between px-1">
        <h2 className="text-xs font-medium text-muted-foreground">{title}</h2>
        {aside}
      </div>
      <div className="divide-y divide-hairline overflow-hidden rounded-lg border bg-card">{children}</div>
    </section>
  );
}

// SettingRow is one setting: its label in a fixed column with any
// explanation in a tooltip, and its control filling the rest. A row whose
// value is changed and not saved marks its start edge.
export function SettingRow({ label, htmlFor, help, changed, children, className }: { label: string; htmlFor?: string; help?: string; changed?: boolean; children: ReactNode; className?: string }) {
  return (
    <div className={cn("flex min-h-12 flex-col gap-2 border-l-2 border-l-transparent px-4 py-2.5 sm:flex-row sm:items-center sm:gap-4", changed && "border-l-primary", className)}>
      <div className="flex shrink-0 items-center gap-1 sm:w-44">
        <label htmlFor={htmlFor} className="text-sm">{label}</label>
        {help && (
          <Tooltip>
            <TooltipTrigger asChild>
              <button type="button" className="inline-flex cursor-help rounded-sm text-text-faint outline-none hover:text-muted-foreground focus-visible:text-foreground" aria-label={`${label}的说明`}>
                <CircleHelp className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent className="max-w-72">{help}</TooltipContent>
          </Tooltip>
        )}
      </div>
      <div className="flex min-w-0 flex-1 items-center gap-2">{children}</div>
    </div>
  );
}

// SaveBar ends a form whose rows save together: how many are changed,
// and its discard and save.
export function SaveBar({ changed, saving, onDiscard, onSave }: { changed: number; saving: boolean; onDiscard: () => void; onSave: () => void }) {
  return (
    <div className="sticky bottom-0 z-10 -mx-3 mt-auto flex h-12 shrink-0 items-center gap-2 border-t bg-background/95 px-3 backdrop-blur-none sm:-mx-4 sm:px-4">
      <span className="flex-1 text-xs text-muted-foreground">{changed ? `${changed} 项更改未保存` : "所有更改都已保存"}</span>
      <Button variant="ghost" onClick={() => changed && onDiscard()}>放弃</Button>
      <Button onClick={() => changed && !saving && onSave()}>保存</Button>
    </div>
  );
}
