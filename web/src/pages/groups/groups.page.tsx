import { useMemo, useState } from "react";
import { Plus, Waypoints } from "lucide-react";
import { toast } from "sonner";
import { arrangeGroups, deleteGroup, type Group } from "@/api/groups.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { RegionEmpty, RegionError, RegionLoading } from "@/components/region-state";
import { SortableList } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { GroupDialog } from "./group-dialog";
import { GroupRow } from "./group-row";
import { useGroupChange, useGroups } from "./use-groups";

export function GroupsPage() {
  const q = useGroups();
  const [editing, setEditing] = useState<Group | null>(null);
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<Group | null>(null);
  const arrange = useGroupChange<string[]>("调整顺序失败", arrangeGroups);
  const remove = useGroupChange<string>("删除路由组失败", deleteGroup);

  const groups = useMemo(() => (q.data?.groups ?? []).filter((g) => !g.hidden), [q.data]);
  const byID = useMemo(() => new Map(groups.map((g) => [g.id, g])), [groups]);
  const ids = useMemo(() => groups.map((g) => g.id), [groups]);

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 px-3 pb-4 sm:px-4">
      <div className="flex min-h-8 shrink-0 items-center gap-2">
        <div className="flex-1" />
        <Button onClick={() => setAdding(true)}><Plus /><span className="max-sm:sr-only">添加路由组</span></Button>
      </div>
      <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border bg-card">
        {q.isPending ? (
          <RegionLoading />
        ) : q.isError ? (
          <RegionError title="读取路由组失败" error={q.error} />
        ) : groups.length === 0 ? (
          <RegionEmpty icon={Waypoints} title="还没有路由组" />
        ) : (
          <div className="min-h-0 flex-1 overflow-y-auto">
            <SortableList
              className="divide-y divide-hairline"
              ids={ids}
              itemLabel={(id) => byID.get(id)?.name ?? id}
              onReorder={(order) => arrange.mutate(order)}
              renderItem={(id, grip) => {
                const g = byID.get(id);
                return g ? <GroupRow group={g} grip={grip} onOpen={() => setEditing(g)} onDelete={() => setRemoving(g)} /> : null;
              }}
            />
          </div>
        )}
      </div>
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
