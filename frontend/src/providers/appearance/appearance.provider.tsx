import { useEffect, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { appearanceKey, getAppearance, type Appearance, type Theme } from "@/api/appearance.api";
import { AppearanceContext } from "./appearance.context";

const dark = () => window.matchMedia("(prefers-color-scheme: dark)");

// what the served page carries in its head already (internal/admin
// appearance.go, or the dev server's plugin): the first paint is drawn
// in it, and this only follows the settings as they change
function served(): Appearance {
  const theme = (document.documentElement.dataset.theme as Theme | undefined) ?? "system";
  return { theme, accent: "", css: document.getElementById("magpie-appearance")?.textContent ?? "" };
}

function apply(a: Appearance) {
  const root = document.documentElement;
  root.dataset.theme = a.theme;
  root.classList.toggle("dark", a.theme === "dark" || (a.theme === "system" && dark().matches));
  let style = document.getElementById("magpie-appearance");
  if (!style) {
    style = document.createElement("style");
    style.id = "magpie-appearance";
    document.head.append(style);
  }
  if (style.textContent !== a.css) style.textContent = a.css;
}

// AppearanceProvider draws the page in magpie's look: the theme and the
// accent its settings pick, the same for every browser that opens it.
export function AppearanceProvider({ children }: { children: ReactNode }) {
  const q = useQuery({ queryKey: appearanceKey, queryFn: ({ signal }) => getAppearance(signal), initialData: served, initialDataUpdatedAt: 0, staleTime: 60_000 });
  const look = q.data;
  const [system, setSystem] = useState(() => (dark().matches ? "dark" : "light"));
  useEffect(() => {
    const m = dark();
    const follow = () => setSystem(m.matches ? "dark" : "light");
    m.addEventListener("change", follow);
    return () => m.removeEventListener("change", follow);
  }, []);
  useEffect(() => apply(look), [look, system]);
  const resolved = look.theme === "system" ? (system as "light" | "dark") : look.theme;
  return <AppearanceContext.Provider value={{ theme: look.theme, accent: look.accent, resolved }}>{children}</AppearanceContext.Provider>;
}
