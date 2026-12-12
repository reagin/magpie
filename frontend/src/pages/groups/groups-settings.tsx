import { useState } from "react";
import { ChevronDown, ChevronRight, Plus, X } from "lucide-react";
import { setGroupDefaults, setGroupsFound, setGroupsOfOne, setGroupsSkip, type GroupDefaults, type GroupsState } from "@/api/groups.api";
import { List, SectionLabel } from "@/components/list";
import { ProviderIcon } from "@/components/provider-icon";
import { ChoiceField, SettingRow, SettingsSection, ToggleField } from "@/components/settings-form";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { useGroupChange } from "./use-groups";

// what every group does that says nothing of its own, each option with
// what it does; a patience of 60 is the default, named 1 min
const sinkChoices = [
  { value: "", label: "保持原位", note: "仍有额度却被限流的账号按厂商要求休息，之后回到原位继续使用。" },
  { value: "sink", label: "排到最后", note: "仍有额度却被限流（429）的账号排到最后，位于此后所有未被限流的账号之后；前面的账号依次被限流后才再轮到它，负载因此轮转，而非每次回到第一个。额度用完的照常休息。此顺序保留到 magpie 重启。" },
];
const firstChoices = [
  { value: "0", label: "一直等", note: "每个成员都会一直等到它开始回答，不论多久。" },
  { value: "30", label: "30 秒", note: "成员超过 30 秒 仍未开始回答（无文字、思考或工具调用）时，改问下一个，此时尚无内容发给 Agent。偶尔一次不休息；连续两次，该模型在这个账号上休息，从一分钟起每次更久，直到它再次回答。最后一个会在新连接上重问一次，之后等到底。仅对流式请求生效。" },
  { value: "60", label: "1 分钟", note: "成员超过 1 分钟 仍未开始回答（无文字、思考或工具调用）时，改问下一个，此时尚无内容发给 Agent。偶尔一次不休息；连续两次，该模型在这个账号上休息，从一分钟起每次更久，直到它再次回答。最后一个会在新连接上重问一次，之后等到底。仅对流式请求生效。" },
  { value: "120", label: "2 分钟", note: "成员超过 2 分钟 仍未开始回答（无文字、思考或工具调用）时，改问下一个，此时尚无内容发给 Agent。偶尔一次不休息；连续两次，该模型在这个账号上休息，从一分钟起每次更久，直到它再次回答。最后一个会在新连接上重问一次，之后等到底。仅对流式请求生效。" },
];
const busy = "每个成员都因暂时性错误（过载、暂不可用、短暂限流）失败，而回复还一点都没到 Agent 时，过一会儿依次再问一遍每个成员，间隔一次比一次长，也不短于厂商要求的等待";
const patienceChoices = [
  { value: "-1", label: "关闭", note: "每个成员都失败时，Agent 立刻拿到最后一个的错误。" },
  { value: "0", label: "1 分钟", note: `${busy}，最多再等 1 分钟。` },
  { value: "120", label: "2 分钟", note: `${busy}，最多再等 2 分钟。` },
  { value: "240", label: "4 分钟", note: `${busy}，最多再等 4 分钟。` },
];
const noteOf = (cs: { value: string; note: string }[], v: string) => cs.find((c) => c.value === v)?.note;

// the providers kept out of found groups, as chips, and the rest to add
function SkipField({ st }: { st: GroupsState }) {
  const skip = useGroupChange<string[]>("更改不参与自动成组的供应商失败", setGroupsSkip);
  const byID = new Map(st.skippable.map((p) => [p.id, p]));
  const left = st.skippable.filter((p) => !st.skip.includes(p.id));
  return (
    <div className="flex flex-wrap items-center justify-end gap-1">
      {st.skip.map((id) => (
        <span key={id} className="inline-flex h-[23px] items-center gap-1 rounded-sm bg-pill pr-0.5 pl-1.5 text-xs">
          <ProviderIcon name={byID.get(id)?.icon} className="size-3.5" />
          {byID.get(id)?.name ?? id}
          <Button variant="ghost" size="icon-xs" aria-label={`让 ${byID.get(id)?.name ?? id} 参与自动成组`} onClick={() => skip.mutate(st.skip.filter((x) => x !== id))}><X /></Button>
        </span>
      ))}
      {left.length > 0 && (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost"><Plus />排除供应商</Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            {left.map((p) => (
              <DropdownMenuItem key={p.id} onSelect={() => skip.mutate([...st.skip, p.id])}>
                <ProviderIcon name={p.icon} className="size-4" />
                {p.name}
              </DropdownMenuItem>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      )}
    </div>
  );
}

// GroupsSettings is what holds for every group: whether magpie finds
// groups on its own and from which providers, and what a group that sets
// none of its own does when a member is rate limited, slow to start, or
// every member is busy; what few change folds under Advanced.
export function GroupsSettings({ st }: { st: GroupsState }) {
  const found = useGroupChange<boolean>("切换自动创建失败", setGroupsFound);
  const ofOne = useGroupChange<boolean>("切换单个供应商成组失败", setGroupsOfOne);
  const defaults = useGroupChange<GroupDefaults>("保存默认设置失败", setGroupDefaults);
  const [more, setMore] = useState(false);
  const def = st.defaults;
  const sink = def.sink ? "sink" : "";
  const first = String(def.firstToken);
  const patience = String(def.patience === 60 ? 0 : def.patience);
  return (
    <>
      <SettingsSection title="设置">
        <SettingRow
          label="自动创建路由组"
          hint={st.found ? "两个及以上供应商都提供的模型会自动成组（auto/…）。关闭后只列出和提供你新建或改过的组。" : "关闭：只列出和提供你新建或改过的组。设为自动组的 Agent 改用其中一家供应商的模型。"}
        >
          <ToggleField label="自动创建路由组" checked={st.found} onChange={(v) => found.mutate(v)} />
        </SettingRow>
        {st.found && st.skippable.length > 0 && (
          <SettingRow label="不参与自动成组" hint="这些供应商的模型不进入自动创建的路由组">
            <SkipField st={st} />
          </SettingRow>
        )}
        <SettingRow label="被限流时" hint={noteOf(sinkChoices, sink)}>
          <ChoiceField label="被限流时" value={sink} onChange={(v) => defaults.mutate({ ...def, sink: v === "sink" })} choices={sinkChoices} />
        </SettingRow>
        <SettingRow label="迟迟不出字" hint={noteOf(firstChoices, first)}>
          <ChoiceField label="迟迟不出字" value={first} onChange={(v) => defaults.mutate({ ...def, firstToken: Number(v) })} choices={firstChoices} />
        </SettingRow>
        <SettingRow label="成员全都忙" hint={noteOf(patienceChoices, patience)}>
          <ChoiceField label="成员全都忙" value={patience} onChange={(v) => defaults.mutate({ ...def, patience: Number(v) })} choices={patienceChoices} />
        </SettingRow>
      </SettingsSection>
      {st.found && (
        <section className="flex flex-col gap-1.5">
          <SectionLabel>
            <button type="button" className="flex cursor-pointer items-center gap-1 outline-none hover:text-foreground focus-visible:text-foreground" aria-expanded={more} onClick={() => setMore(!more)}>
              高级
              {more ? <ChevronDown className="size-3" /> : <ChevronRight className="size-3" />}
            </button>
          </SectionLabel>
          {more && (
            <List>
              <SettingRow label="单个供应商也成组" hint="只有一个供应商提供的模型也会成组（auto/…），这样增加或移除供应商时，Agent 用的名称不变。">
                <ToggleField label="单个供应商也成组" checked={st.ofOne} onChange={(v) => ofOne.mutate(v)} />
              </SettingRow>
            </List>
          )}
        </section>
      )}
    </>
  );
}
