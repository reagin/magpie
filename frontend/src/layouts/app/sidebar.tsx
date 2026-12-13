import type { ReactNode } from "react";
import { NavLink, useLocation } from "react-router";
import { MagpieLogo } from "@/components/magpie-logo";
import { cn } from "cn";
import { vt } from "./nav-morph";
import { groups, isCurrent, type Section } from "./sections";

const item =
  "flex h-[30px] w-full items-center gap-[9px] rounded-md px-2 text-left text-sm whitespace-nowrap text-text-secondary outline-none hover:bg-pill hover:text-foreground focus-visible:ring-1 focus-visible:ring-primary pointer-coarse:h-11";
const current = "bg-card font-medium text-foreground shadow-thumb hover:bg-card";

function SectionLink({ s, path, onPick }: { s: Section; path: string; onPick?: () => void }) {
  const here = isCurrent(path, s);
  return (
    <NavLink to={s.to} end={s.end} onClick={onPick} {...vt(`nav-${s.to.slice(1).replace(/\//g, "-")}`)} className={cn(item, here && current)}>
      <s.icon className={cn("size-4 shrink-0 text-muted-foreground", here && "text-mark")} aria-hidden />
      <span className="min-w-0 flex-1 truncate">{s.label}</span>
    </NavLink>
  );
}

// Brand is magpie's mark and name, at the top of the sidebar or of the bar
export function Brand() {
  return (
    <a href={import.meta.env.BASE_URL} {...vt("brand")} className="flex shrink-0 items-center gap-1.5 text-crumb font-semibold text-foreground">
      <MagpieLogo className="size-[18px]" />
      magpie
    </a>
  );
}

// Sidebar is magpie's: the groups of pages, one level (DESIGN.md).
export function Sidebar({ onPick, toggle }: { onPick?: () => void; toggle?: ReactNode }) {
  const { pathname } = useLocation();
  return (
    <nav aria-label="页面" className="flex h-full flex-col">
      <div className="flex h-[46px] shrink-0 items-center gap-2 pr-[18px] pl-2.5">
        {toggle}
        <Brand />
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-2.5 pb-2.5 [scrollbar-width:none]">
        {groups.map((g, i) => (
          <div key={g.label} className="flex flex-col gap-px">
            <div className={cn("px-2 pb-1 text-2xs font-medium tracking-[.04em] text-muted-foreground", i === 0 ? "pt-0.5" : "pt-3.5")}>{g.label}</div>
            {g.sections.map((s) => <SectionLink key={s.to} s={s} path={pathname} onPick={onPick} />)}
          </div>
        ))}
      </div>
    </nav>
  );
}
