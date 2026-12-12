import type { ReactNode } from "react";
import { NavLink, useLocation } from "react-router";
import { ChevronRight } from "lucide-react";
import { MagpieLogo } from "@/components/magpie-logo";
import { useSettings } from "@/hooks/use-settings";
import { cn } from "cn";
import { vt } from "./nav-morph";
import { groups, isCurrent, settingsSection, type Page, type Section } from "./sections";

const item =
  "flex h-[30px] w-full items-center gap-[9px] rounded-md px-2 text-left text-sm whitespace-nowrap text-text-secondary outline-none hover:bg-pill hover:text-foreground focus-visible:ring-1 focus-visible:ring-primary pointer-coarse:h-11";
const current = "bg-card font-medium text-foreground shadow-thumb hover:bg-card";

function SubPages({ pages, path, onPick }: { pages: Page[]; path: string; onPick?: () => void }) {
  return (
    <div className="relative mt-0.5 mb-1.5 ml-4 flex flex-col gap-px pl-2 before:absolute before:top-[3px] before:bottom-[3px] before:left-0 before:w-px before:bg-border">
      {pages.map((p) => {
        const on = isCurrent(path, p);
        return (
          <NavLink
            key={p.to}
            to={p.to}
            end={p.end}
            onClick={onPick}
            {...vt(`sub-${p.to.slice(1).replace(/\//g, "-")}`)}
            className={cn("flex h-[26px] items-center gap-1.5 rounded-sm px-2.5 text-ctl whitespace-nowrap text-ctl outline-none hover:bg-pill hover:text-foreground focus-visible:ring-1 focus-visible:ring-primary pointer-coarse:h-10", on && "bg-pill text-foreground")}
          >
            <p.icon className={cn("-ml-0.5 size-3.5 text-muted-foreground", on && "text-current")} aria-hidden />
            <span className="truncate">{p.label}</span>
          </NavLink>
        );
      })}
    </div>
  );
}

function SectionLink({ s, path, onPick, foot }: { s: Section; path: string; onPick?: () => void; foot?: boolean }) {
  const here = isCurrent(path, s);
  // a page with pages of its own opens on its first, and shows them while
  // it is the one shown: under it in the list, above it at the foot
  const subs = s.pages && here && <SubPages pages={s.pages} path={path} onPick={onPick} />;
  return (
    <>
      {foot && subs}
      <NavLink to={s.to} onClick={onPick} {...vt(`nav-${s.to.slice(1)}`)} className={cn(item, here && (!s.pages || foot) && current, here && s.pages && !foot && "bg-pill font-medium text-foreground")}>
        <s.icon className={cn("size-4 shrink-0 text-muted-foreground", here && "text-mark")} aria-hidden />
        <span className="min-w-0 flex-1 truncate">{s.label}</span>
        {s.pages && <ChevronRight className={cn("size-3 text-muted-foreground transition-transform duration-200", here && (foot ? "-rotate-90" : "rotate-90"))} aria-hidden />}
      </NavLink>
      {!foot && subs}
    </>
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

// where the gateway answers, from its settings: a green dot while the
// page can reach it
function GatewayLine() {
  const q = useSettings();
  const addr = q.data?.gateway.replace(/^https?:\/\//, "") ?? "";
  return (
    <div className="flex h-7 items-center gap-2 px-2 text-2xs text-muted-foreground" title={q.data?.gateway}>
      <span className={cn("size-1.5 shrink-0 rounded-full", q.isError ? "bg-destructive" : q.data ? "bg-success" : "bg-text-faint")} aria-hidden />
      <span className="truncate">网关 {addr || "—"}</span>
    </div>
  );
}

// Sidebar is magpie's: the groups of pages, settings and the gateway at
// its foot (DESIGN.md).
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
      <div className="flex shrink-0 flex-col gap-px border-t-[.5px] border-hairline px-2.5 pt-2 pb-2.5">
        <SectionLink s={settingsSection} path={pathname} onPick={onPick} foot />
        <GatewayLine />
      </div>
    </nav>
  );
}
