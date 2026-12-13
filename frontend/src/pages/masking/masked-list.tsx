import type { Count, MaskRecord, Seen } from "@/api/masking.api";
import { Tag } from "@/components/list";
import { cn } from "cn";
import { formatInt } from "@/utils/format";
import { kindName } from "@/utils/mask-kinds";
import { byName, shapeOf, toneOf } from "./kinds";
import { ValueMenu } from "./value-menu";

const sameDay = (t: string) => new Date(t).toDateString() === new Date().toDateString();
const clock = new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
const dayClock = new Intl.DateTimeFormat("zh-CN", { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });
const whenOf = (t: string) => (sameDay(t) ? clock : dayClock).format(new Date(t));

const what: Record<string, string> = { chat: "对话", search: "搜索", image: "图片", video: "视频", embeddings: "向量", audio: "音频", count: "计数" };

function Dot({ tone }: { tone: string }) {
  return <span aria-hidden className={cn("inline-block size-1.5 shrink-0 rounded-full", tone)} />;
}

// RecordRows is each request masking changed, newest first: when, what it
// was and where it went, and the values it had masked, by their shape;
// a row opens the request's details
export function RecordRows({ records, kinds, onOpen }: { records: MaskRecord[]; kinds: Count[]; onOpen: (r: MaskRecord) => void }) {
  return (
    <>
      {records.map((r) => {
        const values = r.hits?.length ? (r.values ?? []).filter((v) => r.hits!.includes(v.p)) : (r.values ?? []);
        const where = [r.agent, [r.provider, r.model].filter(Boolean).join(" / ")].filter(Boolean).join(" → ");
        return (
          <div key={r.key} className="relative grid min-h-12 cursor-pointer grid-cols-[4.5rem_minmax(0,1fr)_auto] items-center gap-x-3 border-b border-hairline px-3.5 py-2 select-none last:border-b-0 hover:bg-surface-2 has-[button:focus-visible]:bg-surface-2">
            <span className="text-xs text-muted-foreground tabular-nums">{whenOf(r.t)}</span>
            <div className="min-w-0">
              <div className="flex min-w-0 items-center gap-2">
                <button type="button" onClick={() => onOpen(r)} className="min-w-0 cursor-pointer truncate text-left text-sm outline-none after:absolute after:inset-0">{where || what[r.what] || r.what}</button>
                {r.blocked && <Tag className="shrink-0 text-destructive">已拦截</Tag>}
              </div>
              <div className="mt-0.5 flex min-w-0 flex-wrap gap-x-3 gap-y-0.5 text-sub text-text-secondary">
                {values.slice(0, 4).map((v) => (
                  <span key={v.p} className="flex min-w-0 items-center gap-1.5" title={`${kindName(v.k)} · ${byName(v.b)} · ${v.l} 个字符`}>
                    <Dot tone={toneOf(v.k, kinds)} />
                    <span className="shrink-0">{kindName(v.k)}</span>
                    <span className="truncate font-mono text-text-faint">{shapeOf(v.h, v.l)}</span>
                  </span>
                ))}
                {values.length > 4 && <span className="text-text-faint">还有 {values.length - 4} 个</span>}
              </div>
            </div>
            <span className="text-right text-xs text-muted-foreground tabular-nums">{formatInt(r.n)} 处</span>
          </div>
        );
      })}
    </>
  );
}

// ValueRows is each value masked in the period, the most masked first,
// by its shape, kind and finder, with its actions at the end
export function ValueRows({ values, kinds, onAllow }: { values: Seen[]; kinds: Count[]; onAllow: (p: string) => void }) {
  return (
    <>
      {values.map((v) => (
        <div key={v.p} className="grid min-h-12 grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-x-3 border-b border-hairline py-2 pr-2 pl-3.5 last:border-b-0">
          <div className="min-w-0">
            <div className="truncate font-mono text-sm">{shapeOf(v.head, v.len)}</div>
            <div className="mt-0.5 flex min-w-0 items-center gap-1.5 text-sub text-text-secondary">
              <Dot tone={toneOf(v.kind, kinds)} />
              <span className="truncate">{[kindName(v.kind), byName(v.by), `${v.len} 个字符`].join(" · ")}</span>
            </div>
          </div>
          <div className="text-right">
            <div className="text-xs tabular-nums">{formatInt(v.n)} 处 · {formatInt(v.requests)} 个请求</div>
            <div className="text-sub text-text-faint tabular-nums">最近 {whenOf(v.last)}</div>
          </div>
          <ValueMenu p={v.p} label={kindName(v.kind)} onAllow={onAllow} />
        </div>
      ))}
    </>
  );
}
