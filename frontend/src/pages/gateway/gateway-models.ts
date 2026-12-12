import type { ProvidersState } from "@/api/providers.api";

// GatewayModel is a model the gateway serves, by the id an agent sends:
// a routing group's, or provider/model.
export type GatewayModel = {
  id: string;
  name: string;
  providerName: string;
  icon?: string;
  icons?: string[];
  group: boolean;
  efforts: string[];
  images: boolean;
  context?: number;
  output?: number;
  members: string[];
};

// gatewayModels lists every model the gateway serves: the routing groups
// first, as agents' pickers list them, then each provider's that is on;
// a provider switched off is left out, as the gateway refuses its models
export function gatewayModels(st: ProvidersState | undefined): GatewayModel[] {
  if (!st) return [];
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
      out.push({ id: `${p.id}/${m.id}`, name: m.name, providerName: p.name, icon: p.icon, group: false, efforts, images: !!m.images, context: m.context, output: m.output, members: [] });
    }
  }
  return out;
}

const effortWords: Record<string, string> = { none: "不思考", minimal: "最低", low: "低", medium: "中", high: "高", xhigh: "很高", max: "最高" };
export const effortWord = (l: string) => effortWords[l] ?? l;

// effortSpan names a model's reasoning levels, first to last past two
export function effortSpan(levels: string[]) {
  const say = levels.map(effortWord);
  return say.length > 2 ? `${say[0]}–${say[say.length - 1]}` : say.join(" / ");
}

// ctxShort is a context window in thousands or millions of tokens
export const ctxShort = (n?: number) => (!n ? "" : n >= 1e6 ? `${n % 1e6 ? (n / 1e6).toFixed(1) : n / 1e6}M` : `${Math.round(n / 1e3)}K`);

// infoOf is what a model's badges say, in full, for their tooltip
export function infoOf(m: GatewayModel): string {
  const lines = [
    m.efforts.length ? `推理强度：${m.efforts.map(effortWord).join("、")}${m.group ? "（组内每个模型都有的档位）" : ""}` : "推理强度：未知",
    m.images ? (m.group ? "支持图片输入（组内有一个模型支持）" : "支持图片输入") : "仅文本",
  ];
  if (m.context) lines.push(`上下文：${m.context.toLocaleString("zh-CN")} tokens`);
  if (m.output) lines.push(`输出：最多 ${m.output.toLocaleString("zh-CN")} tokens`);
  if (m.group && m.members.length) lines.push(`模型：${m.members.join("、")}`);
  return lines.join("\n");
}
