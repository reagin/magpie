import { useState, type FormEvent } from "react";
import { Plus, Trash2 } from "lucide-react";
import { setRedactRules, type RedactRule } from "@/api/settings.api";
import { SettingsSection } from "@/components/settings-form";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useSettingsChange } from "@/hooks/use-settings";

// MaskingRules are the user's own rules for secrets magpie doesn't know,
// a prefix or a regular expression each, saved as a whole list.
export function MaskingRules({ rules }: { rules: RedactRule[] }) {
  const [kind, setKind] = useState("");
  const [match, setMatch] = useState("");
  const save = useSettingsChange<RedactRule[]>("保存脱敏规则失败", setRedactRules);
  const add = (e: FormEvent) => {
    e.preventDefault();
    const m = match.trim();
    if (!m || save.isPending) return;
    // a pattern with regular-expression characters is a regex, else a prefix
    const rule: RedactRule = /[\\^$.*+?()[\]{}|]/.test(m) ? { kind: kind.trim() || "CUSTOM", regex: m } : { kind: kind.trim() || "CUSTOM", prefix: m };
    save.mutate([...rules, rule], { onSuccess: () => { setKind(""); setMatch(""); } });
  };
  return (
    <SettingsSection title="自定义规则">
      {rules.map((r, i) => (
        <div key={`${r.kind}-${r.prefix ?? r.regex}-${i}`} className="flex h-11 items-center gap-3 px-4">
          <span className="w-32 shrink-0 truncate font-mono text-xs">{r.kind}</span>
          <span className="w-12 shrink-0 text-xs text-muted-foreground">{r.regex ? "正则" : "前缀"}</span>
          <span className="min-w-0 flex-1 truncate font-mono text-xs select-text" title={r.regex ?? r.prefix}>{r.regex ?? r.prefix}</span>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label={`删除规则 ${r.kind}`} onClick={() => save.mutate(rules.filter((_, j) => j !== i))}><Trash2 /></Button>
            </TooltipTrigger>
            <TooltipContent>删除</TooltipContent>
          </Tooltip>
        </div>
      ))}
      <form onSubmit={add} className="flex flex-col gap-2 px-4 py-3 sm:flex-row sm:items-center">
        <Input className="font-mono sm:w-40" placeholder="类别，如 OC_KEY" value={kind} onChange={(e) => setKind(e.target.value)} aria-label="类别" autoComplete="off" spellCheck={false} />
        <Input className="font-mono sm:flex-1" placeholder="前缀 oc_sk_，或正则 oc_sk_[A-Za-z0-9]{32}" value={match} onChange={(e) => setMatch(e.target.value)} aria-label="前缀或正则" autoComplete="off" spellCheck={false} />
        <Button type="submit" variant="outline"><Plus />添加规则</Button>
      </form>
    </SettingsSection>
  );
}
