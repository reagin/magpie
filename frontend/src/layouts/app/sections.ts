import type { LucideIcon } from "lucide-react";
import { Activity, ArrowLeftRight, ChartNoAxesColumn, Grid2x2Plus, Key, KeyRound, Layers, Plug, Plus, Server, Shield } from "lucide-react";

export type Page = { to: string; label: string; icon: LucideIcon; end?: boolean };
// views: reached from the page itself, named in the crumbs only; end: the
// page is current at its own address only, another page being under it
export type Section = Page & { group: string; views?: Page[] };

// the sidebar's groups and pages, in its order; the settings are a
// dialog the account menu opens
export const groups: { label: string; sections: Section[] }[] = [
  {
    label: "模型",
    sections: [
      { group: "模型", to: "/providers", label: "供应商", icon: KeyRound, views: [{ to: "/providers/add", label: "添加供应商", icon: Plus }] },
      { group: "模型", to: "/groups", label: "路由组", icon: Grid2x2Plus },
      { group: "模型", to: "/routing", label: "路由", icon: Activity },
    ],
  },
  {
    label: "观测",
    sections: [
      { group: "观测", to: "/usage", label: "用量", icon: ChartNoAxesColumn, end: true },
      { group: "观测", to: "/usage/requests", label: "请求", icon: ArrowLeftRight },
      { group: "观测", to: "/masking", label: "脱敏", icon: Shield },
      { group: "观测", to: "/context", label: "上下文", icon: Layers },
    ],
  },
  {
    label: "扩展",
    sections: [
      { group: "扩展", to: "/keys", label: "密钥", icon: Key },
      { group: "扩展", to: "/gateway", label: "网关", icon: Server },
      { group: "扩展", to: "/mcp", label: "MCP", icon: Plug },
    ],
  },
];

const all = groups.flatMap((g) => g.sections);

const under = (path: string, to: string) => path === to || path.startsWith(`${to}/`);

// crumbs is where path is, as the top bar names it: the group, the page
// and the view of it shown
export function crumbs(path: string): string[] {
  const s = sectionOf(path);
  if (!s) return ["magpie"];
  const view = s.views?.find((p) => under(path, p.to));
  return view ? [s.group, s.label, view.label] : [s.group, s.label];
}

// sectionOf is the page path is on, or under: the nearest, as the
// requests are under usage's address
export function sectionOf(path: string): Section | undefined {
  return all.filter((x) => under(path, x.to)).sort((a, b) => b.to.length - a.to.length)[0];
}

export function isCurrent(path: string, p: Page) {
  return p.end ? path === p.to : under(path, p.to);
}
