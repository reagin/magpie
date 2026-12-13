import { useState, type FormEvent } from "react";
import { toast } from "sonner";
import type { SettingsState } from "@/api/settings.api";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Textarea } from "@/components/ui/textarea";
import { useSettingsChange } from "@/hooks/use-settings";

// ImportMaskingDialog takes every masking setting from the text another
// magpie's Privacy copied, in place of these.
export function ImportMaskingDialog({ open, onOpenChange, onImport }: { open: boolean; onOpenChange: (o: boolean) => void; onImport: (text: string) => Promise<SettingsState> }) {
  const [text, setText] = useState("");
  const run = useSettingsChange<string>("导入脱敏设置失败", onImport);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!text.trim() || run.isPending) return;
    run.mutate(text, {
      onSuccess: () => {
        toast.success("已导入脱敏设置");
        setText("");
        onOpenChange(false);
      },
    });
  };
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <form onSubmit={submit} className="contents">
          <DialogHeader>
            <DialogTitle>导入脱敏设置</DialogTitle>
            <DialogDescription>粘贴另一个 magpie 复制的全部脱敏设置，导入后取代这里现有的。</DialogDescription>
          </DialogHeader>
          <Textarea autoFocus aria-label="脱敏设置" className="h-48 font-mono text-xs" value={text} onChange={(e) => setText(e.target.value)} placeholder='{ "kind": "magpie-masking", … }' spellCheck={false} />
          <DialogFooter>
            <Button type="button" variant="ghost" onClick={() => onOpenChange(false)}>取消</Button>
            <Button type="submit">导入</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
