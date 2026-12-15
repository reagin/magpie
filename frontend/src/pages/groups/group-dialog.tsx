import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { Plus, X } from "lucide-react";
import { toast } from "sonner";
import { deleteGroup, saveGroup, type Group, type GroupDraft, type ModelRef } from "@/api/groups.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { ModelPicker } from "@/components/model-picker";
import { NameLink, type Opener } from "@/components/name-link";
import { ProviderIcon } from "@/components/provider-icon";
import { SortableList } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { groupRoutings, routingName } from "@/constants/routings";
import { useGroupChange } from "./use-groups";

// Radix's Select takes no "" value: quota first is sent as this
const quota = "__quota";

const slug = (s: string) => s.toLowerCase().trim().replace(/[^a-z0-9.-]+/g, "-").replace(/^-+|-+$/g, "");

function Row({ id, label, children }: { id: string; label: string; children: React.ReactNode }) {
  return (
    <div className="grid grid-cols-[72px_1fr] items-center gap-3">
      <Label htmlFor={id} className="text-muted-foreground">{label}</Label>
      {children}
    </div>
  );
}

// GroupDialog adds a routing group, or edits one: its name, id, how it
// routes, and its members in the order they are tried. seed fills in a
// new one, a template's, keeping what the form doesn't show. A member's
// provider opens its editor over this one (openProvider), the group's
// changes left as they are.
export function GroupDialog({ group, seed, open, onOpenChange, models, onDelete, openProvider }: { group: Group | null; seed?: GroupDraft | null; open: boolean; onOpenChange: (o: boolean) => void; models: ModelRef[]; onDelete?: () => void; openProvider?: Opener }) {
  const [name, setName] = useState("");
  const [id, setID] = useState("");
  const [idTouched, setIDTouched] = useState(false);
  const [routing, setRouting] = useState("");
  const [output, setOutput] = useState("");
  const [badOutput, setBadOutput] = useState(false);
  const outputInput = useRef<HTMLInputElement>(null);
  const [members, setMembers] = useState<string[]>([]);

  useEffect(() => {
    if (!open) return;
    const base = group ?? seed;
    setName(base?.name ?? "");
    setID(base?.id ?? "");
    setIDTouched(!!base);
    setRouting(base?.routing ?? "");
    setOutput(base?.output ? String(base.output) : "");
    setBadOutput(false);
    setMembers(base?.members ?? []);
  }, [open, group, seed]);

  const byID = useMemo(() => {
    const m = new Map(models.map((x) => [x.id, x]));
    for (const info of group?.memberInfo ?? []) {
      if (!m.has(info.id)) m.set(info.id, { id: info.id, name: info.name || info.model || info.id, provider: info.provider ?? "", providerName: info.provider ?? "", icon: info.icon });
    }
    return m;
  }, [models, group]);

  const save = useGroupChange<GroupDraft>("保存路由组失败", saveGroup);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (save.isPending) return;
    const text = output.trim();
    const maxOutput = Number(text);
    if (text && (!/^\d+$/.test(text) || !Number.isSafeInteger(maxOutput) || maxOutput < 1)) {
      setBadOutput(true);
      outputInput.current?.focus();
      toast.error("保存路由组失败", { description: "最大输出应为正整数，留空时使用成员的上限" });
      return;
    }
    const { ready: _r, memberInfo: _m, ref: _f, ...was } = (group ?? seed ?? {}) as Group;
    void _r; void _m; void _f;
    const draft: GroupDraft = { ...was, id: slug(id || name), name: name.trim(), members, routing, output: maxOutput, from: group?.id };
    if (!draft.id) {
      toast.error("保存路由组失败", { description: "请填写名称" });
      return;
    }
    save.mutate(draft, {
      onSuccess: () => {
        toast.success(group ? `已保存 ${draft.name || draft.id}` : `已添加 ${draft.name || draft.id}`);
        onOpenChange(false);
      },
    });
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="top-[10vh] flex max-h-[80vh] translate-y-0 flex-col gap-0 p-0 sm:max-w-xl">
        <DialogHeader className="border-b p-5 pb-4">
          <DialogTitle>{group ? "编辑路由组" : "添加路由组"}</DialogTitle>
          <DialogDescription className="sr-only">路由组把多个模型合成一个，请求按路由方式交给其中的成员</DialogDescription>
        </DialogHeader>
        <form id="group-form" onSubmit={submit} className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-5">
          <Row id="group-name" label="名称">
            <Input id="group-name" value={name} autoFocus onChange={(e) => { setName(e.target.value); if (!idTouched) setID(slug(e.target.value)); }} />
          </Row>
          <Row id="group-id" label="模型 ID">
            <div className="flex items-center gap-1.5">
              <span className="font-mono text-xs text-muted-foreground">group/</span>
              <Input id="group-id" className="font-mono" value={id} onChange={(e) => { setID(e.target.value); setIDTouched(true); }} autoComplete="off" spellCheck={false} />
            </div>
          </Row>
          <Row id="group-routing" label="路由方式">
            <Select value={routing || quota} onValueChange={(v) => setRouting(v === quota ? "" : v)}>
              <SelectTrigger id="group-routing" className="w-full" title={groupRoutings.find((r) => r.id === routing)?.note}><SelectValue /></SelectTrigger>
              <SelectContent>
                {groupRoutings.map((r) => (
                  <SelectItem key={r.id || quota} value={r.id || quota} title={r.note}>
                    {r.name}
                  </SelectItem>
                ))}
                {!groupRoutings.some((r) => r.id === routing) && <SelectItem value={routing}>{routingName(routing)}</SelectItem>}
              </SelectContent>
            </Select>
          </Row>
          <Row id="group-output" label="最大输出">
            <Input id="group-output" ref={outputInput} inputMode="numeric" placeholder="Token，留空使用成员的上限" value={output}
              aria-invalid={badOutput || undefined} onChange={(e) => { setOutput(e.target.value); setBadOutput(false); }} />
          </Row>
          <div className="mt-2 flex items-center justify-between">
            <span className="text-xs font-medium text-muted-foreground">成员</span>
            <ModelPicker models={models} exclude={members} onPick={(m) => setMembers((ms) => [...ms, m.id])}>
              <Button type="button" variant="ghost"><Plus />添加成员</Button>
            </ModelPicker>
          </div>
          <div className="overflow-hidden rounded-lg border">
            {members.length === 0 ? (
              <p className="px-3 py-6 text-center text-sm text-muted-foreground">还没有成员</p>
            ) : (
              <SortableList
                className="divide-y divide-hairline"
                ids={members}
                itemLabel={(m) => byID.get(m)?.name ?? m}
                onReorder={setMembers}
                renderItem={(m, handle) => {
                  const ref = byID.get(m);
                  return (
                    <div className="flex h-10 items-center gap-2.5 bg-card px-3">
                      {handle(<ProviderIcon name={ref?.icon} className="size-4" />)}
                      <span className="min-w-0 flex-1 truncate" title={m}>{ref?.name ?? m}</span>
                      <span className="max-w-36 truncate text-xs text-muted-foreground"><NameLink onOpen={openProvider?.(ref?.provider)}>{ref?.providerName}</NameLink></span>
                      <Button type="button" variant="ghost" size="icon-xs" aria-label="移除成员" onClick={() => setMembers((ms) => ms.filter((x) => x !== m))}>
                        <X />
                      </Button>
                    </div>
                  );
                }}
              />
            )}
          </div>
        </form>
        <DialogFooter className="border-t px-5 py-3">
          {group && onDelete && <Button type="button" variant="destructive" className="mr-auto" onClick={onDelete}>删除</Button>}
          <Button type="button" variant="ghost" onClick={() => onOpenChange(false)}>取消</Button>
          <Button type="submit" form="group-form">保存</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// GroupRemoveDialog asks before a group goes, naming the id its clients
// call it by; onRemoved runs once it is gone
export function GroupRemoveDialog({ group, onClose, onRemoved }: { group: Group | null; onClose: () => void; onRemoved?: () => void }) {
  const remove = useGroupChange<string>("删除路由组失败", deleteGroup);
  return (
    <ConfirmDialog
      open={!!group}
      onOpenChange={(o) => !o && onClose()}
      title={`删除 ${group?.name || group?.id || ""}？`}
      description={`调用 ${group?.ref ?? ""} 的客户端将收到模型不存在的错误。`}
      action="删除"
      onConfirm={() => {
        if (!group) return;
        const g = group;
        remove.mutate(g.id, { onSuccess: () => { toast.success(`已删除 ${g.name || g.id}`); onRemoved?.(); } });
        onClose();
      }}
    />
  );
}
