import { createContext } from "react";
import type { Theme } from "@/api/appearance.api";

export type AppearanceValue = {
  theme: Theme;
  accent: string;
  // the theme as drawn now: system's resolved
  resolved: "light" | "dark";
};

export const AppearanceContext = createContext<AppearanceValue>({ theme: "system", accent: "", resolved: "light" });
