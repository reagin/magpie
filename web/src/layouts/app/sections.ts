import type { LucideIcon } from "lucide-react";
import { Boxes, ChartColumn, KeyRound, Settings, ShieldCheck, Waypoints, Wrench } from "lucide-react";

export type Section = { to: string; label: string; icon: LucideIcon };

// the page's sections, in the top bar's order
export const sections: Section[] = [
  { to: "/providers", label: "供应商", icon: Boxes },
  { to: "/groups", label: "路由", icon: Waypoints },
  { to: "/keys", label: "密钥", icon: KeyRound },
  { to: "/usage", label: "用量", icon: ChartColumn },
  { to: "/masking", label: "脱敏", icon: ShieldCheck },
  { to: "/tools", label: "工具", icon: Wrench },
  { to: "/settings", label: "设置", icon: Settings },
];
