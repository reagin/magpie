import { useState } from "react";
import { Check, Copy } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";

// SecretDialog shows a key's secret just made, to copy into the client
// that will use it.
export function SecretDialog({ secret, title, onClose }: { secret: string | null; title: string; onClose: () => void }) {
  const [copied, setCopied] = useState(false);
  return (
    <Dialog open={!!secret} onOpenChange={(o) => { if (!o) { onClose(); setCopied(false); } }}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>在客户端里把它作为 API 密钥使用，之后也可以在列表里复制。</DialogDescription>
        </DialogHeader>
        <code className="block rounded-md border bg-surface-2 px-3 py-2 font-mono text-sm break-all select-all">{secret}</code>
        <DialogFooter>
          <Button variant="ghost" onClick={onClose}>关闭</Button>
          <Button onClick={() => secret && navigator.clipboard.writeText(secret).then(() => setCopied(true))}>
            {copied ? <Check /> : <Copy />}
            {copied ? "已复制" : "复制"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
