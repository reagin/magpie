import type { ProvidersState } from "@/api/providers.api";
import { effortWord } from "@/utils/effort-word";
import { formatWindow } from "@/utils/format";

// GatewayModel is a model the gateway serves, by the id an agent sends:
// a routing group's, or provider/model.
export type GatewayModel = {
  id: string;
  name: string;
  providerName: string;
  icon?: string;
  icons?: string[];
  group: boolean;
  // decides: a decision model, which System One asks and agents never see
  decides?: boolean;
  efforts: string[];
  images: boolean;
  context?: number;
  // whole: the window prompt and reply share, when larger than context
  whole?: number;
  output?: number;
  members: string[];
};

// gatewayModels lists every model the gateway serves: the routing groups
// first, as agents' pickers list them, then each provider's that is on;
// a provider switched off is left out, as the gateway refuses its models.
// Last come the decision models no provider lists (a gateway's Jev served
// beside its chat models), each marked, as are those a provider lists.
export function gatewayModels(st: ProvidersState | undefined): GatewayModel[] {
  if (!st) return [];
  const deciding = new Set((st.deciders ?? []).map((d) => d.id));
  const out: GatewayModel[] = (st.gateway?.groups ?? [])
    .filter((g) => g && typeof g.id === "string")
    .map((g) => ({
      id: g.id,
      name: g.name || g.id,
      providerName: ["路由组", (g.providers ?? []).join("、")].filter(Boolean).join(" · "),
      icons: g.icons ?? [],
      group: true,
      efforts: g.efforts ?? [],
      images: !!g.images,
      context: g.context,
      output: g.output,
      members: g.members ?? [],
    }));
  for (const p of st.providers) {
    if (p.off) continue;
    for (const m of p.models) {
      if (!m.on) continue;
      // the levels agents are offered: those kept, else all it has; only
      // those it was given when its levels aren't known; none when it is
      // sent no reasoning field
      const efforts = m.reasonless ? [] : m.kept?.length || m.given ? m.kept ?? m.efforts ?? [] : m.efforts ?? [];
      const id = `${p.id}/${m.id}`;
      out.push({ id, name: m.name, providerName: p.name, icon: p.icon, group: false, decides: deciding.has(id), efforts: deciding.has(id) ? [] : efforts, images: !!m.images, context: m.context, whole: m.whole, output: m.output, members: [] });
    }
  }
  for (const d of st.deciders ?? []) {
    if (out.some((m) => m.id === d.id)) continue;
    out.push({ id: d.id, name: d.name, providerName: d.providerName, icon: d.icon, group: false, decides: true, efforts: [], images: false, members: [] });
  }
  return out;
}

// effortSpan names a model's reasoning levels, first to last past two
export function effortSpan(levels: string[]) {
  const say = levels.map(effortWord);
  return say.length > 2 ? `${say[0]}–${say[say.length - 1]}` : say.join(" / ");
}

// ctxShort is a context window in thousands or millions of tokens
export const ctxShort = (n?: number) => (!n ? "" : n >= 1e6 ? `${n % 1e6 ? (n / 1e6).toFixed(1) : n / 1e6}M` : `${Math.round(n / 1e3)}K`);

// infoOf is what a model's badges say, in full, for their tooltip
export function infoOf(m: GatewayModel): string {
  if (m.decides) return "决策模型：System One 和路由组向它提问，Agent 看不到它";
  const lines = [
    m.efforts.length ? `推理强度：${m.efforts.map(effortWord).join("、")}` : "推理强度：未知",
    m.images ? (m.group ? "支持图片输入（组内有一个模型支持）" : "支持图片输入") : "仅文本",
  ];
  if (m.context) lines.push(`上下文：${formatWindow(m.context, m.whole)}`);
  if (m.output) lines.push(`输出：最多 ${m.output.toLocaleString("zh-CN")} tokens`);
  if (m.group && m.members.length) lines.push(`模型：${m.members.join("、")}`);
  return lines.join("\n");
}
