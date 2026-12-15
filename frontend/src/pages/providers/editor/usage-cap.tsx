import { useRef, useState, type ReactNode } from "react";
import { EdInput, TextButton } from "@/components/editor-dialog";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { providerAction } from "@/api/providers.api";
import { useProviderChange } from "../use-providers";

type Props = { id: string; account: string; window?: string; label: string; cap?: number; amount?: number; children?: ReactNode };

export function UsageCap({ id, account, window, label, cap, amount, children }: Props) {
  const [open, setOpen] = useState(false);
  const [value, setValue] = useState("");
  const [invalid, setInvalid] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  const change = useProviderChange<number>("修改用量上限失败", (cap) =>
    providerAction(window ? "windowcap" : "accountcap", { id, account, window, cap }),
  );
  const save = (cap: number) => {
    if (!change.isPending) change.mutate(cap, { onSuccess: () => setOpen(false) });
  };
  const submit = () => {
    const text = value.trim().replace(/%$/, "").trim().replace(",", ".");
    const cap = Number(text);
    if (text && (!/^(?:\d+(?:\.\d)?|\.\d)$/.test(text) || cap < 0.1 || cap > 99.9)) {
      setInvalid(true);
      input.current?.focus();
      return;
    }
    save(cap);
  };
  return (
    <Popover open={open} onOpenChange={(next) => {
      if (next) {
        setValue(cap && cap < 100 ? String(cap) : "");
        setInvalid(false);
      }
      setOpen(next);
    }}>
      <PopoverTrigger asChild>
        <button type="button" aria-label={label} className="inline-flex shrink-0 cursor-pointer items-center gap-1 whitespace-nowrap rounded-full border border-border px-1.5 text-sub text-ctl outline-none hover:bg-pill focus-visible:border-primary">
          {children}
          {cap === 100 ? "不限" : cap ? `上限 ${cap}%` : amount ? `上限 ${amount}` : children ? null : "用量上限"}
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-60 p-2.5" aria-label={label}>
        <div className="flex flex-col gap-2">
          <label className="text-xs text-text-secondary">
            {label}
            <EdInput ref={input} inputMode="decimal" value={value} aria-invalid={invalid || undefined} className="mt-1 aria-invalid:border-destructive"
              placeholder={window ? "留空跟随账号" : "留空不限"}
              onChange={(e) => { setValue(e.target.value); setInvalid(false); }}
              onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); e.stopPropagation(); submit(); } }} />
          </label>
          <div role="status" className="min-h-4 text-sub text-muted-foreground">
            {invalid ? <span className="text-destructive">请输入 0.1–99.9%，最多一位小数</span> : "0.1–99.9%，最多一位小数"}
          </div>
          <div className="flex justify-end gap-1">
            {window && <TextButton onClick={() => save(100)}>此窗口不限</TextButton>}
            <TextButton tone="primary" aria-busy={change.isPending || undefined} onClick={submit}>保存</TextButton>
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
}
