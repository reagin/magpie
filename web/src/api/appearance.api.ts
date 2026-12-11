import { get } from "./client";

export type Theme = "system" | "light" | "dark";

// the page's look as magpie's settings have it: read before signing in
// too, the sign-in page being drawn in it
export type Appearance = { theme: Theme; accent: string; css: string };

export const appearanceKey = ["appearance"] as const;

export function getAppearance(signal?: AbortSignal) {
  return get<Appearance>("appearance", undefined, signal);
}

// magpie's own accent and the ones its window offered
export const accents = [
  { value: "", label: "默认", color: "#4f46e5" },
  { value: "#2563eb", label: "蓝色", color: "#2563eb" },
  { value: "#0d9488", label: "青色", color: "#0d9488" },
  { value: "#16a34a", label: "绿色", color: "#16a34a" },
  { value: "#ea580c", label: "橙色", color: "#ea580c" },
  { value: "#db2777", label: "粉色", color: "#db2777" },
  { value: "#52525b", label: "石墨", color: "#52525b" },
];
