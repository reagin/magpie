import { useState } from "react";
import type { QuotaWindow, WindowHolds } from "@/api/usage.api";
import { useMoney } from "@/hooks/use-money";
import { cn } from "cn";
import { formatPct, formatTokens } from "@/utils/format";
import { atOf, windowElapsed, windowName } from "@/utils/quota";
import { Fold } from "./fold";
import { fillOf, fullTime, paceOf, paceText, paceTip, resetClock, saidOf, untilText } from "./allowances.utils";

const units: Record<string, string> = { credits: "积分", requests: "请求", tokens: "token" };
const count = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 2 });
const unitOf = (w: QuotaWindow) => (w.unit ? ` ${units[w.unit] ?? w.unit}` : "");

// why a window's whole can't be told, by the server's reason; a reason not
// here says nothing
const holdsWhy: Record<string, string> = {
  low: "用掉的不到 5%：这么小的取整比例放大后太粗",
  clock: "不知道它何时重置，也就不知道它何时开始",
  span: "不知道它有多长，也就不知道它何时开始",
  log: "它开始于 magpie 的请求记录之前，有些调用没看到",
  none: "这个窗口里 magpie 还没有经这个账号发过请求",
  credits: "其中的调用可能用的是积分或额外用量，而不是这个窗口",
};

// what is lost of a window before its reset, or with none at all, and
// when; warning-coloured within a week
function lapseOf(w: QuotaWindow): { text: string; soon: boolean } | null {
  const end = w.runsOutAt ? new Date(w.runsOutAt).getTime() : NaN;
  if (!(end > Date.now()) || !(w.runsOut && w.runsOut > 0)) return null;
  return { text: `${count.format(w.runsOut)}${unitOf(w)} 过期于 ${atOf(end)} · ${untilText(end)}`, soon: end - Date.now() < 7 * 86_400_000 };
}

// Holds is the whole window at the period's pace: its tokens and their API
// price, the price at base rates a click away where it differs
function Holds({ h, provider, priced }: { h: WindowHolds; provider: string; priced: boolean }) {
  const money = useMoney();
  const [base, setBase] = useState(false);
  const cost = (c?: number) => money(c, provider);
  const two = h.priced && !!h.baseCost && h.baseCost > 0;
  const tip = [
    h.priced ? `整个窗口约 ${formatTokens(h.tokens)} token 输入与输出，按 API 标价约 ${cost(h.cost)}` : `整个窗口约 ${formatTokens(h.tokens)} token 输入与输出；其中有模型没有 API 价格`,
    two && `按基础价（不含长上下文加价）约 ${cost(h.baseCost)}，便于比较各周期；两者都不是官方的金额额度，点击切换`,
    "按 magpie 经这个账号发出的请求推算：账号在别处也用的话会偏低；更重的模型会更快用满窗口",
  ].filter(Boolean).join("\n");
  return (
    <span className="basis-full truncate" title={tip}>
      整窗 ≈ {formatTokens(h.tokens)} token
      {h.priced && priced && (two ? (
        <>
          {" · "}
          <button type="button" className="cursor-pointer underline decoration-dotted underline-offset-2 hover:text-foreground" onClick={() => setBase((b) => !b)}>
            ≈ {cost(base ? h.baseCost : h.cost)}（{base ? "基础价" : "API 价"}）
          </button>
        </>
      ) : ` · ≈ ${cost(h.cost)}`)}
    </span>
  );
}

// QuotaWindowMeter is one window as a meter: its name and figure (used,
// or left with left), a bar with a tick where its time has got to, and
// under it when it resets, how far off, and its pace against an even
// burn; then what of it lapses, and the whole window at the period's pace.
// hide leaves out the parts Settings › 额度 hides (pace, whole, cost);
// brief keeps the name, figure and bar alone (an account folded); a past
// cycle's window (recordedAt, its last reading then) says when that was in
// place of its reset and pace.
export function QuotaWindowMeter({ w, provider, left, hide, brief, recordedAt }: { w: QuotaWindow; provider: string; left: boolean; hide: string[]; brief?: boolean; recordedAt?: string | null }) {
  const name = windowName(w.name);
  if (w.text) {
    return (
      <div className="col-span-full flex min-w-0 items-baseline justify-between gap-2 text-2xs">
        <span className="min-w-0 truncate text-muted-foreground">{name}</span>
        <span className="min-w-0 truncate text-text-secondary" title={w.display}>{w.display}</span>
      </div>
    );
  }
  const used = Math.max(0, Math.min(100, w.used));
  const unknown = !!w.notReadSince || (recordedAt === null);
  const elapsed = windowElapsed(w);
  const share = left ? 100 - used : used;
  const amount = w.limit && w.limit > 0 ? `${count.format(left ? w.limit - (w.amount ?? 0) : (w.amount ?? 0))} / ${count.format(w.limit)}${unitOf(w)} · ` : "";
  const figure = w.unlimited ? "不限" : unknown ? "—" : `${amount}${left ? "剩余" : "已用"} ${formatPct(share / 100)}`;
  const past = recordedAt !== undefined;
  const pace = !past && !hide.includes("pace") && !w.unlimited && !unknown ? paceOf(w, left) : null;
  const lapse = past ? null : lapseOf(w);
  const whole = !past && !hide.includes("whole");
  const holds = whole ? w.holds : undefined;
  const why = whole && w.holdsWhy ? holdsWhy[w.holdsWhy] : undefined;
  const reset = past ? (recordedAt ? `最后采样于 ${atOf(recordedAt)}` : "这个周期没有读数") : w.resetsAt ? (new Date(w.resetsAt).getTime() > Date.now() ? `重置于 ${resetClock(w.resetsAt)}` : "重置时间已过") : "";
  return (
    <div className="flex min-w-0 flex-col" title={brief && w.resetsAt ? `${name}：重置于 ${fullTime(w.resetsAt)}（${untilText(w.resetsAt)}）` : w.resetsAt && !past ? `${name}：重置于 ${fullTime(w.resetsAt)}` : undefined}>
      <div className="mb-1 flex items-baseline justify-between gap-1.5 text-2xs">
        <span className="min-w-0 truncate text-muted-foreground">{name}</span>
        <span className={cn("min-w-0 truncate font-semibold tabular-nums", w.unlimited || unknown ? "text-text-secondary" : saidOf(used))}>{figure}</span>
      </div>
      <span className="relative h-1 rounded-full bg-foreground/[.07]" title={elapsed === null ? undefined : `时间已过 ${formatPct(elapsed)}`}>
        {!w.unlimited && !unknown && <i className={cn("absolute inset-y-0 left-0 rounded-full", fillOf(used))} style={{ width: `${share}%` }} />}
        {elapsed !== null && <span aria-hidden className="absolute -top-0.5 h-2 w-px -translate-x-1/2 bg-muted-foreground" style={{ left: `${(left ? 1 - elapsed : elapsed) * 100}%` }} />}
      </span>
      {(unknown || reset || lapse || holds || why) && (
        <Fold open={!brief}>
          <div className="flex min-w-0 flex-wrap gap-x-2 pt-1.5 text-2xs text-text-faint tabular-nums">
            {w.notReadSince && !past ? (
              <span className="truncate">{atOf(w.notReadSince)} 已重置，之后还没读过</span>
            ) : (
              reset && (
                <span className="whitespace-nowrap">
                  {reset}
                  {!past && new Date(w.resetsAt!).getTime() > Date.now() && ` · ${untilText(w.resetsAt!)}`}
                </span>
              )
            )}
            {pace && (
              <span className={cn("whitespace-nowrap", pace.over && "text-warning")} title={paceTip(pace)}>
                配速 {paceText(pace.n)}
              </span>
            )}
            {lapse && <span className={cn("basis-full truncate", lapse.soon && "text-warning")} title={lapse.text}>{lapse.text}</span>}
            {holds ? <Holds h={holds} provider={provider} priced={!hide.includes("cost")} /> : why && <span className="basis-full truncate" title={`magpie 的调用还不足以推算整个窗口\n${why}`}>整窗：数据不足</span>}
          </div>
        </Fold>
      )}
    </div>
  );
}
