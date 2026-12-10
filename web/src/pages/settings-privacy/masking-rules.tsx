import { useState, type FormEvent } from "react";
import { Trash2 } from "lucide-react";
import { setRedactRules, type RedactRule } from "@/api/settings.api";
import { SettingsSection } from "@/components/settings-form";
import { Tag } from "@/components/list";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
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
        <div key={`${r.kind}-${r.prefix ?? r.regex}-${i}`} className="flex min-h-11 items-center gap-3 px-3.5 py-2">
          <Tag mono>{r.kind}</Tag>
          <Tag>{r.regex ? "正则" : "前缀"}</Tag>
          <span className="min-w-0 flex-1 truncate font-mono text-xs select-text" title={r.regex ?? r.prefix}>{r.regex ?? r.prefix}</span>
          <Button variant="destructive" size="icon-sm" aria-label={`删除规则 ${r.kind}`} title="删除" onClick={() => save.mutate(rules.filter((_, j) => j !== i))}><Trash2 /></Button>
        </div>
      ))}
      <form onSubmit={add} className="flex flex-col gap-2 px-3.5 py-3 sm:flex-row sm:items-center">
        <Input className="font-mono sm:w-36" placeholder="类别，如 OC_KEY" value={kind} onChange={(e) => setKind(e.target.value)} aria-label="类别" autoComplete="off" spellCheck={false} />
        <Input className="font-mono sm:flex-1" placeholder="前缀 oc_sk_，或正则 oc_sk_[A-Za-z0-9]{32}" value={match} onChange={(e) => setMatch(e.target.value)} aria-label="前缀或正则" autoComplete="off" spellCheck={false} />
        <Button type="submit" variant="outline" size="action">添加规则</Button>
      </form>
    </SettingsSection>
  );
}
