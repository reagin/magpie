import { useState } from "react";
import { setRedactActions, type MaskAction, type SettingsState } from "@/api/settings.api";
import { Segmented } from "@/components/segmented";
import { SettingRow, SettingsSection } from "@/components/settings-form";
import { Button } from "@/components/ui/button";
import { useSettingsChange } from "@/hooks/use-settings";
import { kindName, personalKinds, ruleKind, secretKinds } from "@/utils/mask-kinds";

type Act = "mask" | MaskAction;
const acts: { value: Act; label: string }[] = [{ value: "mask", label: "脱敏" }, { value: "warn", label: "提醒" }, { value: "block", label: "拦截" }];
// what a choice other than masking does, said under its kind
const said: Record<MaskAction, string> = { warn: "按原样发送，并记在脱敏记录里", block: "整个请求不发送，告诉客户端原因" };

// the kinds masking finds now: the secrets, the user's rules' and words'
// kinds and any already set first; the personal data's behind a button
function kindsOf(s: SettingsState) {
  const set = s.redactActions ?? {};
  const first: string[] = [];
  const rest: string[] = [];
  const add = (k: string, front: boolean) => {
    if (first.includes(k) || rest.includes(k)) return;
    (front || set[k] ? first : rest).push(k);
  };
  if (s.redact) {
    secretKinds.forEach((k) => add(k, true));
    (s.redactRules ?? []).forEach((r) => add(ruleKind(r.kind), true));
  }
  if (s.redactWords?.length) add("TERM", true);
  if (s.redactPersonal) personalKinds.forEach((k) => add(k, false));
  // a choice kept for a kind not masked now stays, to be undone
  Object.keys(set).forEach((k) => add(k, true));
  return { first, rest };
}

// MaskActions is what is done with each kind of value found: masked, as
// by default, sent as written and recorded, or the request held back.
export function MaskActions({ s }: { s: SettingsState }) {
  const [all, setAll] = useState(false);
  const save = useSettingsChange<Record<string, MaskAction>>("保存处理方式失败", setRedactActions);
  const set = s.redactActions ?? {};
  const { first, rest } = kindsOf(s);
  const shown = all ? [...first, ...rest] : first;
  const pick = (k: string, v: Act) => {
    const next = { ...set };
    if (v === "mask") delete next[k];
    else next[k] = v;
    save.mutate(next);
  };
  return (
    <SettingsSection title="发现敏感值时" aside={all && rest.length > 0 ? <Button variant="ghost" size="sm" onClick={() => setAll(false)}>收起</Button> : undefined}>
      {!first.length && !rest.length && (
        <SettingRow label="对找到的都脱敏" sub="先打开上面的「密钥与凭证」或「个人信息」"><span /></SettingRow>
      )}
      {shown.map((k) => {
        const now: Act = (set[k] as Act | undefined) ?? "mask";
        return (
          <SettingRow key={k} label={kindName(k)} sub={now === "mask" ? undefined : said[now]}>
            <Segmented<Act> label={`${kindName(k)}的处理方式`} value={now} onChange={(v) => pick(k, v)} items={acts} />
          </SettingRow>
        );
      })}
      {!all && rest.length > 0 && (
        <SettingRow label="其他个人信息" sub={`${rest.slice(0, 4).map(kindName).join("、")}等 ${rest.length} 类，都以占位符发送`}>
          <Button variant="ghost" onClick={() => setAll(true)}>逐类设置</Button>
        </SettingRow>
      )}
    </SettingsSection>
  );
}
