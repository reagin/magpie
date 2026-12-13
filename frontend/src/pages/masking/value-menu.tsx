import { Copy, MoreHorizontal, ShieldOff } from "lucide-react";
import { toast } from "sonner";
import { ApiError } from "@/api/client";
import { getMaskedValue } from "@/api/masking.api";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { copyText } from "@/utils/copy-text";

// copyMasked puts what a placeholder stood for on the clipboard, while
// the masker still knows it
export async function copyMasked(p: string) {
  try {
    const { value } = await getMaskedValue(p);
    await copyText(value);
    toast.success("已复制原值");
  } catch (e) {
    toast.error("复制原值失败", { description: e instanceof ApiError && e.status === 404 ? "网关重启后不再记得这个值" : (e as Error).message });
  }
}

// ValueMenu is a masked value's actions: copy what it was, or have it
// never masked again
export function ValueMenu({ p, label, onAllow }: { p: string; label: string; onAllow: (p: string) => void }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={`${label} 更多操作`} onClick={(e) => e.stopPropagation()}><MoreHorizontal /></Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuItem onSelect={() => void copyMasked(p)}><Copy />复制原值</DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={() => onAllow(p)}><ShieldOff />永不脱敏…</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
