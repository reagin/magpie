import type { ModelRef, Template } from "@/api/groups.api";
import { SectionLabel } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import { Button } from "@/components/ui/button";
import { cn } from "cn";
import { tplIcons, tplMembers, tplName, tplNeed, tplNote } from "./templates";

// TemplateCards offers groups for common needs, made of the user's own
// models, while they have no group of their own: one added in a click, or
// opened in the editor first. One that can't be made says what it needs.
export function TemplateCards({ templates, models, onAdd, onEdit }: { templates: Template[]; models: ModelRef[]; onAdd: (t: Template) => void; onEdit: (t: Template) => void }) {
  return (
    <section className="flex flex-col gap-1.5">
      <SectionLabel>从模板开始：用你自己的模型组成，一键添加</SectionLabel>
      <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,240px),1fr))] gap-2">
        {templates.map((t) => {
          const off = !!t.need;
          return (
            <div key={t.kind} className="flex min-h-36 flex-col gap-1 rounded-card border bg-card px-3.5 pt-3 pb-2.5">
              <div className="flex items-start gap-2">
                <span className={cn("min-w-0 flex-1 text-sm font-medium", off && "text-text-secondary")}>{tplName(t)}</span>
                {!off && (
                  <span className="flex shrink-0 -space-x-1">
                    {tplIcons(t, models).slice(0, 3).map((ic) => <ProviderIcon key={ic} name={ic} className="size-4 rounded-full bg-card" />)}
                  </span>
                )}
              </div>
              <p className="line-clamp-2 text-sub text-text-secondary">{tplNote(t)}</p>
              {off ? (
                <p className="mt-auto pt-1 text-sub text-text-faint">{tplNeed(t)}</p>
              ) : (
                <>
                  <p className="truncate text-sub text-muted-foreground" title={t.group.members.join("\n")}>{tplMembers(t, models)}</p>
                  <div className="mt-auto flex gap-1 pt-1.5">
                    <Button onClick={() => onAdd(t)}>添加</Button>
                    <Button variant="ghost" onClick={() => onEdit(t)}>先编辑</Button>
                  </div>
                </>
              )}
            </div>
          );
        })}
      </div>
    </section>
  );
}
