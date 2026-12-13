import { useEffect, useRef, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "cn";

const box = "size-3.5 shrink-0 cursor-pointer accent-foreground";

// PickBar is a list toolbar's own row while picking, up to its search: all
// or none of the rows shown, lined up with the rows' boxes, how many are
// picked, then the action on them and Done, Done where Select was. noun
// names the rows ("供应商"), action what is done to them ("移除").
export function PickBar({ shown, picked, noun, action, onPick, onAct, onDone }: { shown: string[]; picked: Set<string>; noun: string; action: string; onPick: (ids: string[], on: boolean) => void; onAct: () => void; onDone: () => void }) {
  const all = useRef<HTMLInputElement>(null);
  const k = shown.filter((id) => picked.has(id)).length;
  useEffect(() => {
    if (all.current) all.current.indeterminate = k > 0 && k < shown.length;
  }, [k, shown.length]);
  return (
    <>
      <div className="flex min-w-0 flex-1 items-center gap-3 pl-[15px]">
        <input ref={all} type="checkbox" className={box} aria-label={`选择显示的所有${noun}`} checked={k > 0 && k === shown.length} disabled={!shown.length} onChange={(e) => onPick(shown, e.target.checked)} />
        {/* a phone's half row keeps the count alone */}
        <span className="min-w-0 truncate text-xs text-text-secondary" aria-live="polite">
          {picked.size ? <><span className="max-sm:hidden">已选 </span>{picked.size}<span className="max-sm:hidden"> 个</span></> : <span className="max-sm:hidden">勾选要{action}的{noun}</span>}
        </span>
      </div>
      <Button variant="destructive" disabled={!picked.size} onClick={onAct}>{action}</Button>
      <Button variant="ghost" onClick={onDone}>完成</Button>
    </>
  );
}

// PickRow is a list's row while picking, as tall as its own row: a click
// picks it, Shift picks the rows between it and the last one; it neither
// opens nor drags.
export function PickRow({ icon, name, sub, picked, onPick }: { icon: ReactNode; name: string; sub?: ReactNode; picked: boolean; onPick: (range: boolean) => void }) {
  return (
    <div className={cn("flex min-h-12 cursor-pointer items-center gap-3 py-[7px] pr-3 pl-3.5 select-none hover:bg-foreground/[.04]", picked && "bg-surface-2")} onClick={(e) => onPick(e.shiftKey)}>
      <input type="checkbox" className={box} aria-label={name} checked={picked} onClick={(e) => { e.stopPropagation(); onPick(e.shiftKey); }} onChange={() => {}} />
      {icon}
      <div className="min-w-0 flex-1">
        <div className="truncate text-sm font-medium tracking-[-.005em]">{name}</div>
        {sub && <div className="mt-px truncate text-sub text-muted-foreground">{sub}</div>}
      </div>
    </div>
  );
}
