import { useState } from "react";
import { toast } from "sonner";
import { deleteProvider, type Provider } from "@/api/providers.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { useProviderChange, useProviders } from "../use-providers";
import { blankProvider, type EditorProvider } from "./draft";
import { ProviderEditor } from "./provider-editor";

// Editing names the provider an editor is open on and how: its own
// editor, a copy of it (Duplicate), or a new custom one
export type Editing = { id: string; mode?: "copy" | "new" } | null;

// ProviderSheet is a provider's editor over the page that opened it, with
// where its foot leads: Remove asks first, Duplicate opens the copy in
// its place. A provider not in the list opens nothing. onAdded runs after
// a copy or a new one is added.
export function ProviderSheet({ editing, onEditing, onAdded }: { editing: Editing; onEditing: (e: Editing) => void; onAdded?: () => void }) {
  const q = useProviders();
  const providers = q.data?.providers ?? [];
  const [removing, setRemoving] = useState<Provider | null>(null);
  const remove = useProviderChange<string>("移除供应商失败", deleteProvider);
  const p = editing?.mode === "new" ? blankProvider : providers.find((x) => x.id === editing?.id);
  return (
    <>
      <ProviderEditor
        editing={editing && p ? { p: p as EditorProvider, mode: editing.mode } : null}
        all={providers}
        onClose={() => onEditing(null)}
        onRemove={setRemoving}
        onDuplicate={(x) => onEditing({ id: x.id, mode: "copy" })}
        onAdded={onAdded}
      />
      <ConfirmDialog
        open={!!removing}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={`移除 ${removing?.name ?? ""}？`}
        description="它的密钥、账号与模型设置会一并移除，路由组里引用它的成员将不再可用。"
        action="移除"
        onConfirm={() => {
          if (!removing) return;
          const x = removing;
          remove.mutate(x.id, { onSuccess: () => { toast.success(`已移除 ${x.name}`); onEditing(null); } });
          setRemoving(null);
        }}
      />
    </>
  );
}
