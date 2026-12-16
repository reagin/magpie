import { useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { EdInput, TextButton } from "@/components/editor-dialog";
import { Popover, PopoverAnchor, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { providerAction, type ProvidersState } from "@/api/providers.api";
import { windowName } from "@/utils/quota";
import { useProviderChange } from "../use-providers";

// a window the caps may be set on: its name as the vendor gives it, and
// what is kept for it (a share 0.1–99.9, 100 for none on it, or a fixed
// amount of its unit)
export type CapWindow = { name: string; cap?: number; amount?: number };

type Props = {
  id: string;
  account: string;
  // the account's own cap on every window, a share 0.1–99.9
  cap?: number;
  windows: CapWindow[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  // what the popover opens from: the row's more button, which it stands
  // by, or, with trigger, the control that opens it itself
  children: ReactNode;
  trigger?: boolean;
};

const shareText = (v?: number) => (v && v < 100 ? String(v) : "");

// a field's text as a cap: "" for none (the account's: no cap; a window's:
// the account's), 100 for none on this window, else a share 0.1–99.9 with
// one decimal place at most; undefined when it is none of those
function parse(text: string, window: boolean): number | undefined {
  const t = text.trim().replace(/%$/, "").trim().replace(",", ".");
  if (!t) return 0;
  if (window && (t === "不限" || t === "100")) return 100;
  const n = Number(t);
  return /^(?:\d+(?:\.\d)?|\.\d)$/.test(t) && n >= 0.1 && n <= 99.9 ? n : undefined;
}

// AccountCaps is an account's usage caps in one popover: the share of
// every window it is used to at most, and each window's own where it is
// set apart; past one, routing leaves the account until that window
// resets. A window kept at a fixed amount shows it until a share replaces
// it.
export function AccountCaps({ id, account, cap, windows, open, onOpenChange, children, trigger }: Props) {
  const [all, setAll] = useState("");
  const [each, setEach] = useState<string[]>([]);
  const [invalid, setInvalid] = useState(-2);
  const fields = useRef<(HTMLInputElement | null)[]>([]);
  // the caps sent in turn, the providers' state after the last answering
  const change = useProviderChange<Record<string, unknown>[]>("修改用量上限失败", async (sends) => {
    let st!: ProvidersState;
    for (const { action, ...body } of sends) st = await providerAction(action as "accountcap" | "windowcap", body);
    return st;
  });
  const submit = () => {
    const bad = [all, ...windows.map((_, i) => each[i] ?? "")].findIndex((t, i) => parse(t, i > 0) === undefined);
    if (bad >= 0) {
      setInvalid(bad - 1);
      fields.current[bad]?.focus();
      return;
    }
    const sends: Record<string, unknown>[] = [];
    const next = parse(all, false)!;
    if (next !== (cap ?? 0)) sends.push({ action: "accountcap", id, account, cap: next });
    windows.forEach((w, i) => {
      const v = parse(each[i] ?? "", true)!;
      // a window kept at an amount keeps it while its field is left empty
      if (w.amount ? v > 0 : v !== (w.cap ?? 0)) sends.push({ action: "windowcap", id, account, window: w.name, cap: v });
    });
    if (!sends.length) onOpenChange(false);
    else if (!change.isPending) change.mutate(sends, { onSuccess: () => onOpenChange(false) });
  };
  const keys = (e: KeyboardEvent) => {
    if (e.key === "Enter") {
      e.preventDefault();
      e.stopPropagation();
      submit();
    }
  };
  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        if (next) {
          setAll(shareText(cap));
          setEach(windows.map((w) => (w.cap === 100 ? "不限" : shareText(w.cap))));
          setInvalid(-2);
        }
        onOpenChange(next);
      }}
    >
      {trigger ? <PopoverTrigger asChild>{children}</PopoverTrigger> : <PopoverAnchor asChild>{children}</PopoverAnchor>}
      <PopoverContent align="end" className="w-64 p-2.5" aria-label={`${account} 的用量上限`}>
        <div className="flex flex-col gap-1.5">
          <CapRow label="账号上限" title="这个账号每个窗口最多用到的比例；用到后不再把请求路由到这个账号，直到窗口重置">
            <EdInput ref={(el) => { fields.current[0] = el; }} inputMode="decimal" value={all} placeholder="不限"
              aria-invalid={invalid === -1 || undefined} className="pr-6 tabular-nums aria-invalid:border-destructive"
              onChange={(e) => { setAll(e.target.value); setInvalid(-2); }} onKeyDown={keys} />
          </CapRow>
          {windows.map((w, i) => (
            <CapRow key={w.name} label={windowName(w.name)} title={`只对${windowName(w.name)}窗口生效；留空跟随账号上限，填 100 表示这个窗口不限`}>
              <EdInput ref={(el) => { fields.current[i + 1] = el; }} inputMode="decimal" value={each[i] ?? ""}
                placeholder={w.amount ? `已设 ${w.amount}` : "跟随账号"}
                aria-invalid={invalid === i || undefined} className="pr-6 tabular-nums aria-invalid:border-destructive"
                onChange={(e) => { setEach((xs) => windows.map((_, j) => (j === i ? e.target.value : (xs[j] ?? "")))); setInvalid(-2); }} onKeyDown={keys} />
            </CapRow>
          ))}
          <div className="mt-0.5 flex items-center gap-1">
            <span role="status" className="min-w-0 flex-1 truncate text-2xs text-muted-foreground">
              {invalid > -2 ? <span className="text-destructive">需为 0.1–99.9，一位小数</span> : "0.1–99.9，一位小数"}
            </span>
            <TextButton onClick={() => onOpenChange(false)}>取消</TextButton>
            <TextButton tone="primary" aria-busy={change.isPending || undefined} onClick={submit}>保存</TextButton>
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
}

// CapRow is one cap: its name in a fixed column, its field with % inside
// at the end
function CapRow({ label, title, children }: { label: string; title: string; children: ReactNode }) {
  return (
    <label className="grid grid-cols-[5.5rem_minmax(0,1fr)] items-center gap-2 text-xs text-text-secondary">
      <span className="truncate" title={title}>{label}</span>
      <span className="relative flex min-w-0">
        {children}
        <span className="pointer-events-none absolute inset-y-0 right-[9px] flex items-center text-2xs text-text-faint">%</span>
      </span>
    </label>
  );
}

// CapPill is a key's cap where its row shows it, as a pill that opens the
// caps: the share set, or "用量上限" for none
export function CapPill({ id, account, cap, label }: { id: string; account: string; cap?: number; label: string }) {
  const [open, setOpen] = useState(false);
  return (
    <AccountCaps id={id} account={account} cap={cap} windows={[]} open={open} onOpenChange={setOpen} trigger>
      <button type="button" aria-label={label}
        className="inline-flex shrink-0 cursor-pointer items-center gap-1 whitespace-nowrap rounded-full border border-border px-1.5 text-sub text-ctl outline-none hover:bg-pill focus-visible:border-primary">
        {cap ? `上限 ${cap}%` : "用量上限"}
      </button>
    </AccountCaps>
  );
}
