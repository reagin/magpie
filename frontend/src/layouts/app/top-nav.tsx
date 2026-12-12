import { NavLink, useLocation } from "react-router";
import { useThumb } from "@/components/segmented";
import { cn } from "cn";
import { vt } from "./nav-morph";
import { groups, isCurrent, type Page } from "./sections";

const sections = groups.flatMap((g) => g.sections);

// TopNav is the pages as tabs across the top bar, where the sidebar was
// once it is put away; the current one sits on the sliding thumb.
export function TopNav({ className }: { className?: string }) {
  const { pathname } = useLocation();
  const here = sections.find((s) => isCurrent(pathname, s))?.to;
  const { ref, thumb, animate } = useThumb(here);
  return (
    <nav aria-label="页面" className={cn("min-w-0", className)}>
      <div ref={ref} className="relative flex items-center overflow-x-auto rounded-lg p-0.5 [scrollbar-width:none]">
        <span
          aria-hidden
          className={cn("absolute top-0.5 bottom-0.5 rounded-sm bg-mark-fill shadow-thumb", animate && "transition-[left,width] duration-200 ease-in-out", !thumb.shown && "opacity-0")}
          style={{ left: thumb.left, width: thumb.width }}
        />
        {sections.map((s) => (
          <NavLink
            key={s.to}
            to={s.to}
            data-segment
            data-current={s.to === here}
            {...vt(`nav-${s.to.slice(1)}`)}
            className="relative z-10 flex h-6 shrink-0 items-center rounded-sm px-3 text-ctl whitespace-nowrap text-muted-foreground transition-colors duration-150 outline-none hover:text-foreground focus-visible:ring-1 focus-visible:ring-primary data-[current=true]:text-foreground"
          >
            {s.label}
          </NavLink>
        ))}
      </div>
    </nav>
  );
}

// SubTabs is a page's own pages as a row of tabs under the top bar, as
// the sidebar lists them under the page.
export function SubTabs({ pages }: { pages: Page[] }) {
  const { pathname } = useLocation();
  return (
    <nav aria-label="子页面" className="flex h-[34px] shrink-0 items-center gap-0.5 overflow-x-auto px-4 [scrollbar-width:none]">
      {pages.map((p) => (
        <NavLink
          key={p.to}
          to={p.to}
          end={p.end}
          {...vt(`sub-${p.to.slice(1).replace(/\//g, "-")}`)}
          className={cn(
            "flex h-[22px] shrink-0 items-center rounded-sm px-[7px] text-2xs font-semibold whitespace-nowrap text-muted-foreground outline-none hover:text-foreground focus-visible:ring-1 focus-visible:ring-primary",
            isCurrent(pathname, p) && "bg-mark-fill text-foreground shadow-thumb",
          )}
        >
          {p.label}
        </NavLink>
      ))}
    </nav>
  );
}
