import { useMemo, useState } from "react";
import { Plus, Waypoints } from "lucide-react";
import { toast } from "sonner";
import { arrangeGroups, deleteGroup, saveGroup, setGroupDefaults, setGroupsFound, type Group, type GroupDefaults, type GroupDraft } from "@/api/groups.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { List, ListSkeleton } from "@/components/list";
import { RegionEmpty, RegionError } from "@/components/region-state";
import { ChoiceField, SettingRow, SettingsSection, ToggleField } from "@/components/settings-form";
import { SortableList } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { useArrive } from "@/hooks/use-arrive";
import { GroupDialog } from "./group-dialog";
import { GroupRow } from "./group-row";
import { useGroupChange, useGroups } from "./use-groups";

// what every group does that says nothing of its own, as magpie's own
// page offers it; a patience of 60 is the default, named 1 min
const sinkChoices = [{ value: "", label: "保持原位" }, { value: "sink", label: "排到最后" }];
const firstChoices = [{ value: "0", label: "一直等" }, { value: "30", label: "30 秒" }, { value: "60", label: "1 分钟" }, { value: "120", label: "2 分钟" }];
const patienceChoices = [{ value: "-1", label: "关闭" }, { value: "0", label: "1 分钟" }, { value: "120", label: "2 分钟" }, { value: "240", label: "4 分钟" }];

export function GroupsPage() {
  const q = useGroups();
  const [editing, setEditing] = useState<Group | null>(null);
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<Group | null>(null);
  const arrange = useGroupChange<string[]>("调整顺序失败", arrangeGroups);
  const remove = useGroupChange<string>("删除路由组失败", deleteGroup);
  const save = useGroupChange<GroupDraft>("保存路由组失败", saveGroup);
  const found = useGroupChange<boolean>("切换自动创建失败", setGroupsFound);
  const defaults = useGroupChange<GroupDefaults>("保存默认设置失败", setGroupDefaults);

  const groups = useMemo(() => (q.data?.groups ?? []).filter((g) => !g.hidden), [q.data]);
  const byID = useMemo(() => new Map(groups.map((g) => [g.id, g])), [groups]);
  const ids = useMemo(() => groups.map((g) => g.id), [groups]);
  const arrive = useArrive(q.isSuccess ? ids : null);
  const def = q.data?.defaults;
  const on = groups.filter((g) => !g.disabled).length;

  const toggle = (g: Group, enabled: boolean) => {
    const { ready: _r, memberInfo: _m, ref: _f, ...was } = g;
    void _r; void _m; void _f;
    save.mutate({ ...was, routing: g.routing ?? "", disabled: !enabled, from: g.id });
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-4 pb-4">
      <div className="flex min-h-7 shrink-0 items-center gap-1">
        <span className="flex-1 text-xs text-text-faint">{groups.length ? `${groups.length} 个组 · ${on} 个开启` : ""}</span>
        <Button onClick={() => setAdding(true)}><Plus />新建组</Button>
      </div>
      {q.isPending ? (
        <ListSkeleton rows={3} />
      ) : q.isError ? (
        <RegionError title="读取路由组失败" error={q.error} />
      ) : (
        <>
          {groups.length === 0 ? (
            <List><RegionEmpty icon={Waypoints} title="还没有路由组" className="py-10" /></List>
          ) : (
            <SortableList
              className="divide-y divide-hairline overflow-hidden rounded-card border bg-card"
              ids={ids}
              arrive={arrive}
              itemLabel={(id) => byID.get(id)?.name ?? id}
              onReorder={(order) => arrange.mutate(order)}
              renderItem={(id, handle) => {
                const g = byID.get(id);
                return g ? <GroupRow group={g} handle={handle} onEdit={() => setEditing(g)} onToggle={(v) => toggle(g, v)} /> : null;
              }}
            />
          )}
          {def && (
            <div className="pt-3">
              <SettingsSection title="设置">
                <SettingRow label="自动创建路由组" sub="多个供应商都有的模型，自动合成一个路由组">
                  <ToggleField label="自动创建路由组" checked={q.data?.found} onChange={(v) => found.mutate(v)} />
                </SettingRow>
                <SettingRow label="被限流时" hint={def.sink ? "被限流但仍有额度的成员排到最后再试" : "被限流的成员保持原来的位置"}>
                  <ChoiceField label="被限流时" value={def.sink ? "sink" : ""} onChange={(v) => defaults.mutate({ ...def, sink: v === "sink" })} choices={sinkChoices} />
                </SettingRow>
                <SettingRow label="迟迟不出字" hint={def.firstToken > 0 ? "成员超过这个时间还没开始回答，就换下一个成员" : "无论多久，都等成员开始回答"}>
                  <ChoiceField label="迟迟不出字" value={String(def.firstToken)} onChange={(v) => defaults.mutate({ ...def, firstToken: Number(v) })} choices={firstChoices} />
                </SettingRow>
                <SettingRow label="成员全都忙" hint={def.patience < 0 ? "所有成员都失败时，立即返回最后一个错误" : "所有成员都暂时不可用时，稍等后再依次重试"}>
                  <ChoiceField label="成员全都忙" value={String(def.patience === 60 ? 0 : def.patience)} onChange={(v) => defaults.mutate({ ...def, patience: Number(v) })} choices={patienceChoices} />
                </SettingRow>
              </SettingsSection>
            </div>
          )}
        </>
      )}
      <GroupDialog
        open={adding || !!editing}
        group={editing}
        models={q.data?.models ?? []}
        onOpenChange={(o) => { if (!o) { setAdding(false); setEditing(null); } }}
        onDelete={() => editing && setRemoving(editing)}
      />
      <ConfirmDialog
        open={!!removing}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={`删除 ${removing?.name || removing?.id || ""}？`}
        description={`调用 ${removing?.ref ?? ""} 的客户端将收到模型不存在的错误。`}
        action="删除"
        onConfirm={() => {
          if (!removing) return;
          const g = removing;
          remove.mutate(g.id, { onSuccess: () => { toast.success(`已删除 ${g.name || g.id}`); setEditing(null); } });
          setRemoving(null);
        }}
      />
    </div>
  );
}
