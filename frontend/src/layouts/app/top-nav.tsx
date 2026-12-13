import { NavLink, useLocation } from "react-router";
import { edgeMask, useThumb } from "@/components/segmented";
import { cn } from "cn";
import { vt } from "./nav-morph";
import { groups, isCurrent } from "./sections";

const sections = groups.flatMap((g) => g.sections);

// TopNav is the pages as tabs across the top bar, where the sidebar was
// once it is put away; the current one sits on the sliding thumb. A thin
// rule parts the sidebar's groups (models, observing, extending), so the
// row keeps their shape.
export function TopNav({ className }: { className?: string }) {
  const { pathname } = useLocation();
  const here = sections.find((s) => isCurrent(pathname, s))?.to;
  const { ref, thumb, animate, clip } = useThumb(here);
  return (
    <nav aria-label="页面" className={cn("min-w-0", className)}>
      <div ref={ref} style={edgeMask(clip)} className="relative flex items-center overflow-x-auto rounded-lg p-0.5 [scrollbar-width:none]">
        <span
          aria-hidden
          className={cn("absolute top-0.5 bottom-0.5 rounded-sm bg-mark-fill shadow-thumb", animate && "transition-[left,width] duration-200 ease-in-out", !thumb.shown && "opacity-0")}
          style={{ left: thumb.left, width: thumb.width }}
        />
        {sections.map((s, i) => [
          i > 0 && s.group !== sections[i - 1].group && <span key={`rule-${s.group}`} aria-hidden className="mx-1.5 h-3 w-px shrink-0 bg-border" />,
          <NavLink
            key={s.to}
            to={s.to}
            data-segment
            data-current={s.to === here}
            {...vt(`nav-${s.to.slice(1).replace(/\//g, "-")}`)}
            className="relative z-10 flex h-6 shrink-0 items-center rounded-sm px-3 text-ctl whitespace-nowrap text-muted-foreground transition-colors duration-150 outline-none hover:text-foreground focus-visible:ring-1 focus-visible:ring-primary data-[current=true]:text-foreground"
          >
            {s.label}
          </NavLink>,
        ])}
      </div>
    </nav>
  );
}
