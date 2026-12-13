import { get } from "./client";

export type Theme = "system" | "light" | "dark";

// the page's look as magpie's settings have it: read before signing in
// too, the sign-in page being drawn in it
export type Appearance = { theme: Theme; accent: string; css: string };

export const appearanceKey = ["appearance"] as const;

export function getAppearance(signal?: AbortSignal) {
  return get<Appearance>("appearance", undefined, signal);
}

// the accent without one of the user's, worked out by magpie as any
// colour picked is (internal/admin/appearance.go defaultAccent)
export const defaultAccent = "#52525b";

// the accents offered: magpie's own graphite, "", first, then colours
// around the hue wheel from blue
export const accents = [
  { value: "", label: "石墨（默认）", color: defaultAccent },
  { value: "#2563eb", label: "蓝色", color: "#2563eb" },
  { value: "#4f46e5", label: "靛蓝", color: "#4f46e5" },
  { value: "#7c3aed", label: "紫色", color: "#7c3aed" },
  { value: "#db2777", label: "粉色", color: "#db2777" },
  { value: "#ea580c", label: "橙色", color: "#ea580c" },
  { value: "#16a34a", label: "绿色", color: "#16a34a" },
  { value: "#0d9488", label: "青色", color: "#0d9488" },
];
