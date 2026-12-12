import type { LucideIcon } from "lucide-react";
import { Activity, ArrowLeftRight, ChartNoAxesColumn, Cpu, Grid2x2Plus, KeyRound, Plug, Plus, Server, Settings, Shield, SlidersHorizontal } from "lucide-react";

export type Page = { to: string; label: string; icon: LucideIcon; end?: boolean };
// pages: listed under it in the sidebar; views: reached from the page
// itself, named in the crumbs only
export type Section = Page & { group: string; pages?: Page[]; views?: Page[] };

// the sidebar's groups and pages, in its order; settings sit at its foot
export const groups: { label: string; sections: Section[] }[] = [
  {
    label: "模型",
    sections: [
      { group: "模型", to: "/providers", label: "供应商", icon: KeyRound, views: [{ to: "/providers/add", label: "添加供应商", icon: Plus }] },
      { group: "模型", to: "/routing", label: "路由", icon: Activity },
      { group: "模型", to: "/groups", label: "路由组", icon: Grid2x2Plus },
      { group: "模型", to: "/gateway", label: "网关", icon: Server },
    ],
  },
  {
    label: "观测",
    sections: [
      {
        group: "观测",
        to: "/usage",
        label: "用量",
        icon: ChartNoAxesColumn,
        pages: [
          { to: "/usage", label: "概览", icon: ChartNoAxesColumn, end: true },
          { to: "/usage/requests", label: "请求", icon: ArrowLeftRight },
        ],
      },
      { group: "观测", to: "/masking", label: "脱敏", icon: Shield },
    ],
  },
  {
    label: "扩展",
    sections: [{ group: "扩展", to: "/mcp", label: "MCP", icon: Plug }],
  },
];

export const settingsSection: Section = {
  group: "设置",
  to: "/settings",
  label: "设置",
  icon: Settings,
  pages: [
    { to: "/settings", label: "常规", icon: SlidersHorizontal, end: true },
    { to: "/settings/models", label: "模型", icon: Cpu },
    { to: "/settings/privacy", label: "隐私", icon: Shield },
  ],
};

const all = [...groups.flatMap((g) => g.sections), settingsSection];

const under = (path: string, to: string) => path === to || path.startsWith(`${to}/`);

// crumbs is where path is, as the top bar names it: the group, the page
// and, under a page with pages of its own, the one shown
export function crumbs(path: string): string[] {
  const s = sectionOf(path);
  if (!s) return ["magpie"];
  const page = s.pages?.find((p) => (p.end ? path === p.to : under(path, p.to))) ?? s.views?.find((p) => under(path, p.to));
  if (s === settingsSection) return ["设置", page?.label ?? "常规"];
  return page ? [s.group, s.label, page.label] : [s.group, s.label];
}

// sectionOf is the page path is on, or under
export function sectionOf(path: string): Section | undefined {
  return all.find((x) => under(path, x.to));
}

export function isCurrent(path: string, p: Page) {
  return p.end ? path === p.to : under(path, p.to);
}
