import { useEffect, useLayoutEffect, useRef, useState, type ReactElement, type ReactNode } from "react";
import { Outlet, useLocation } from "react-router";
import { useQueryClient } from "@tanstack/react-query";
import { PanelLeft, RotateCw } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetTitle } from "@/components/ui/sheet";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "cn";
import { useSettingsDialog } from "@/hooks/use-settings-dialog";
import { AccountMenu } from "./account-menu";
import { navMorph, vt } from "./nav-morph";
import { crumbs, sectionOf } from "./sections";
import { Brand, Sidebar } from "./sidebar";
import { SubTabs, TopNav } from "./top-nav";

// Tip is an icon action named by its tooltip.
function Tip({ label, children }: { label: string; children: ReactElement }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>{children}</TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}

// AppLayout is magpie's window: the sidebar at the left, and beside it the
// page under a top bar that names it by its crumbs (DESIGN.md). Put away
// on a wide window, the sidebar's pages move into the top bar as tabs and
// a page's own pages into a row under it; below 768px the sidebar is a
// drawer its toggle opens. The settings are a dialog over the page, which
// the account menu and ⌘, open.
export function AppLayout({ settings }: { settings: ReactNode }) {
  const { pathname } = useLocation();
  const qc = useQueryClient();
  const [drawer, setDrawer] = useState(false);
  // the sidebar put away on a wide window stays away, as the app's did
  const [shut, setShut] = useState(() => localStorage.getItem("magpie.sidebar") === "shut");
  useEffect(() => localStorage.setItem("magpie.sidebar", shut ? "shut" : "open"), [shut]);
  const path = crumbs(pathname);
  const subs = sectionOf(pathname)?.pages;
  // ⌘, (Ctrl+, elsewhere) opens the settings, as a Mac app's do
  const dialog = useSettingsDialog();
  const openSettings = useRef(dialog.open);
  openSettings.current = dialog.section === null ? dialog.open : () => {};
  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      if (e.key !== "," || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return;
      e.preventDefault();
      openSettings.current();
    };
    window.addEventListener("keydown", on);
    return () => window.removeEventListener("keydown", on);
  }, []);
  // each page comes in with a short rise (a fade where motion is reduced)
  const main = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const calm = matchMedia("(prefers-reduced-motion: reduce)").matches;
    main.current?.animate(
      calm ? [{ opacity: 0 }, { opacity: 1 }] : [{ opacity: 0, transform: "translateY(5px)" }, { opacity: 1, transform: "none" }],
      { duration: calm ? 160 : 240, easing: "cubic-bezier(.2, .8, .2, 1)" },
    );
  }, [pathname]);
  const toggle = (onClick: () => void, label: string) => (
    <Tip label={label}>
      <Button variant="ghost" size="icon-sm" aria-label={label} onClick={onClick}><PanelLeft /></Button>
    </Tip>
  );
  return (
    <div className="flex h-full">
      {!shut && (
        <aside {...vt("side")} className="hidden w-[184px] shrink-0 border-r-[.5px] border-border bg-background md:block min-[860px]:w-[212px]">
          <Sidebar toggle={<span {...vt("side-toggle")} className="flex">{toggle(() => navMorph(() => setShut(true)), "隐藏侧边栏")}</span>} />
        </aside>
      )}
      <Sheet open={drawer} onOpenChange={setDrawer}>
        <SheetContent side="left" className="w-[240px] gap-0 bg-background p-0">
          <SheetTitle className="sr-only">页面</SheetTitle>
          <SheetDescription className="sr-only">magpie 的各个页面</SheetDescription>
          <Sidebar onPick={() => setDrawer(false)} />
        </SheetContent>
      </Sheet>
      <div className="flex min-w-0 flex-1 flex-col">
        <header className={cn("relative flex h-[46px] shrink-0 items-center gap-2 pr-2.5 pl-3", shut ? "md:pl-2.5" : "md:pl-5")}>
          <span className="md:hidden">{toggle(() => setDrawer(true), "显示侧边栏")}</span>
          {shut && (
            <span className="flex items-center gap-2 max-md:hidden">
              <span {...vt("side-toggle")} className="flex">{toggle(() => navMorph(() => setShut(false)), "显示侧边栏")}</span>
              <Brand />
            </span>
          )}
          {/* the page's name; with the pages across the bar, for assistive
              technology only */}
          <h1 className={cn("flex min-w-0 flex-1 items-baseline gap-[7px] overflow-hidden text-crumb whitespace-nowrap", shut && "md:sr-only")}>
            {path.map((c, i) =>
              i < path.length - 1 ? (
                <span key={c} className="flex items-baseline gap-[7px] text-muted-foreground">
                  {c}
                  <i className="text-text-faint not-italic" aria-hidden>/</i>
                </span>
              ) : (
                <b key={c} className="truncate font-semibold text-foreground">{c}</b>
              ),
            )}
          </h1>
          {shut && (
            <>
              <span className="flex-1 max-md:hidden" />
              <TopNav className="absolute left-1/2 -translate-x-1/2 max-md:hidden" />
            </>
          )}
          <div {...vt("actions")} className="flex shrink-0 items-center gap-1">
            <Tip label="刷新">
              <Button variant="ghost" size="icon" aria-label="刷新" onClick={() => qc.invalidateQueries()}>
                <RotateCw />
              </Button>
            </Tip>
            <AccountMenu />
          </div>
        </header>
        {shut && subs && (
          <div className="max-md:hidden">
            <SubTabs pages={subs} />
          </div>
        )}
        <main ref={main} {...vt("page")} className="flex min-h-0 flex-1 flex-col">
          <Outlet />
        </main>
      </div>
      {settings}
    </div>
  );
}
