import { toast } from "sonner";
import { setQuotaEvery, setQuotaReads, setSiteCheckin, type Checkin, type CheckinSite, type SettingsState } from "@/api/settings.api";
import { ChoiceField, ClockField, ClocksField, SettingRow, SettingsSection, ToggleField } from "@/components/settings-form";
import { useSettingSave, useSettingsChange } from "@/hooks/use-settings";
import { formatAgo, formatDateTime } from "@/utils/format";

const warmups = [{ value: "off", label: "关闭" }, { value: "week", label: "每周窗口" }, { value: "all", label: "每周与 5 小时" }];

const here = Intl.DateTimeFormat().resolvedOptions().timeZone;

// the line under a setting of times of day: what it does, and the zone
// they were set in where that is not this browser's
const inZone = (s: SettingsState, key: string, text: string) => {
  const z = s.clockZones?.[key];
  return z && z !== here ? `${text}；按 ${z} 时间` : text;
};

const outcomes: Record<Checkin["outcome"], string> = {
  claimed: "已签到",
  done: "已签到",
  ineligible: "账号不能参加",
  inactive: "没有进行中的活动",
  failed: "签到失败，稍后再试",
  captcha: "需要在它自己的应用里签到",
  "own-app": "需要在它自己的应用里签到",
};

// what came of a check-in's last answer, and over how many accounts
function lastCheckin(list: Checkin[] | undefined) {
  const last = list?.toSorted((a, b) => b.at.localeCompare(a.at))[0];
  if (!last) return undefined;
  const accounts = list!.length > 1 ? ` · ${list!.length} 个账号` : "";
  return <span title={[formatDateTime(last.at), last.msg].filter(Boolean).join("\n")}>{`${formatAgo(last.at)}${outcomes[last.outcome] ?? last.outcome}${accounts}`}</span>;
}

// how the allowances of subscriptions and keys are read, how the
// subscriptions' windows are started, and the vendors' daily check-ins
export function QuotaSection({ s }: { s: SettingsState }) {
  const save = useSettingSave();
  const quotaEvery = useSettingsChange<number>("保存额度读取间隔失败", (n) => setQuotaEvery(n).then((st) => { toast.success("已保存"); return st; }));
  const quotaReads = useSettingsChange<"" | "asked">("保存额度读取方式失败", setQuotaReads);
  const site = useSettingsChange<{ kind: "relay" | "plugin"; id: string; on: boolean }>("更改签到失败", (c) => setSiteCheckin(c.kind, c.id, c.on));
  const asked = s.quotaReads === "asked";

  const builtins = [
    { on: s.workbuddy, label: "WorkBuddy", key: "workbuddyCheckin" as const, checked: s.workbuddyCheckin, list: s.workbuddyCheckins },
    { on: s.trae, label: "Trae", key: "traeCheckin" as const, checked: s.traeCheckin, list: s.traeCheckins },
    { on: s.minimax, label: "MiniMax", key: "minimaxCheckin" as const, checked: s.minimaxCheckin, list: s.minimaxCheckins },
    { on: s.qoder, label: "Qoder", key: "qoderCheckin" as const, checked: s.qoderCheckin, list: s.qoderCheckins },
  ].filter((b) => b.on);
  const sites: { kind: "relay" | "plugin"; c: CheckinSite }[] = [
    ...(s.checkinRelays ?? []).map((c) => ({ kind: "relay" as const, c })),
    ...(s.checkinPlugins ?? []).map((c) => ({ kind: "plugin" as const, c })),
  ];

  const warm = (who: "codex" | "claude", name: string) => {
    const mode = who === "codex" ? s.codexWarmup : s.claudeWarmup;
    const ats = (who === "codex" ? s.codexWarmAts : s.claudeWarmAts) ?? [];
    const last = who === "codex" ? s.codexWarmed : s.claudeWarmed;
    return (
      <SettingsSection
        title={`${name} 额度预热`}
        aside={last && <span className="truncate text-sub text-text-faint" title={formatDateTime(last)}>上次预热 {formatAgo(last)}</span>}
      >
        <SettingRow label="窗口重置后" find={`${name} 窗口重置后`} sub="重置后立即发送一个很小的请求，让新窗口从那时开始计时">
          <ChoiceField label={`${name} 窗口重置后预热`} value={mode || "off"} onChange={(v) => save(who === "codex" ? "codexWarmup" : "claudeWarmup", v)} choices={warmups} />
        </SettingRow>
        <SettingRow label="每天定时开窗" find={`${name} 每天定时开窗`} sub={inZone(s, `${who}WarmAts`, "到点时没在计时的 5 小时窗口就开始计时，跟着作息排开窗口")}>
          <ClocksField label={`${name} 开窗时刻`} value={ats} onChange={(v) => save(who === "codex" ? "codexWarmAts" : "claudeWarmAts", v)} />
        </SettingRow>
      </SettingsSection>
    );
  };

  return (
    <>
      <SettingsSection title="读取">
        <SettingRow label="读取额度" hint={asked ? "只在打开用量或供应商页、手动刷新时读取；路由与切换账号用上次读到的额度" : "路由、切换账号与页面需要时随时读取各订阅与密钥的额度"}>
          <ChoiceField label="读取额度" value={asked ? "asked" : ""} onChange={(v) => quotaReads.mutate(v === "asked" ? "asked" : "")} choices={[{ value: "", label: "需要时" }, { value: "asked", label: "只在查看时" }]} />
        </SettingRow>
        {!asked && (
          <SettingRow label="后台定时读取" hint="没有页面打开时也按这个间隔读取，额度变化更早被路由用上">
            <ChoiceField label="后台定时读取" value={String(s.quotaEvery ?? 0)} onChange={(v) => quotaEvery.mutate(Number(v))} choices={[0, 5, 10, 15, 20, 30].map((n) => ({ value: String(n), label: n ? `每 ${n} 分钟` : "关闭" }))} />
          </SettingRow>
        )}
      </SettingsSection>

      {warm("codex", "ChatGPT")}
      {warm("claude", "Claude")}

      {(builtins.length > 0 || sites.length > 0) && (
        <SettingsSection title="每日签到">
          <SettingRow label="签到时间" htmlFor="checkin-at" sub={inZone(s, "checkinAt", "每天到这个时刻才去签到；没赶上的当天稍后补签")}>
            <ClockField id="checkin-at" label="签到时间" value={s.checkinAt ?? ""} onChange={(v) => save("checkinAt", v)} empty="日期变更时" />
          </SettingRow>
          {builtins.map((b) => (
            <SettingRow key={b.key} label={b.label} find={`${b.label} 每日签到`} sub={lastCheckin(b.list)}>
              <ToggleField label={`${b.label} 每日签到`} checked={b.checked} onChange={(v) => save(b.key, v)} />
            </SettingRow>
          ))}
          {sites.map(({ kind, c }) => (
            <SettingRow key={`${kind}-${c.id}`} label={c.name} find={`${c.name} 每日签到`} sub={lastCheckin(c.checkins)}>
              <ToggleField label={`${c.name} 每日签到`} checked={c.on} onChange={(on) => site.mutate({ kind, id: c.id, on })} />
            </SettingRow>
          ))}
        </SettingsSection>
      )}
    </>
  );
}
