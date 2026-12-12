import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Outlet, useLocation } from "react-router";
import { useQueryClient } from "@tanstack/react-query";
import { PanelLeft, RotateCw } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetTitle } from "@/components/ui/sheet";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { AccountMenu } from "./account-menu";
import { crumbs } from "./sections";
import { Sidebar } from "./sidebar";

// AppLayout is magpie's window: the sidebar at the left, and beside it the
// page under a top bar that names it by its crumbs (DESIGN.md). Below
// 768px the sidebar is a drawer its toggle opens.
export function AppLayout() {
  const { pathname } = useLocation();
  const qc = useQueryClient();
  const [drawer, setDrawer] = useState(false);
  // the sidebar put away on a wide window stays away, as the app's did
  const [shut, setShut] = useState(() => localStorage.getItem("magpie.sidebar") === "shut");
  useEffect(() => localStorage.setItem("magpie.sidebar", shut ? "shut" : "open"), [shut]);
  const path = crumbs(pathname);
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
    <Tooltip>
      <TooltipTrigger asChild>
        <Button variant="ghost" size="icon-sm" aria-label={label} onClick={onClick}><PanelLeft /></Button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
  return (
    <div className="flex h-full">
      {!shut && (
        <aside className="hidden w-[184px] shrink-0 border-r-[.5px] border-border bg-background md:block min-[860px]:w-[212px]">
          <Sidebar toggle={toggle(() => setShut(true), "隐藏侧边栏")} />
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
        <header className="flex h-[46px] shrink-0 items-center gap-2 pr-2.5 pl-3 md:pl-5">
          <span className="md:hidden">{toggle(() => setDrawer(true), "显示侧边栏")}</span>
          {shut && <span className="max-md:hidden">{toggle(() => setShut(false), "显示侧边栏")}</span>}
          <h1 className="flex min-w-0 flex-1 items-baseline gap-[7px] overflow-hidden text-crumb whitespace-nowrap">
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
          <Tooltip>
            <TooltipTrigger asChild>
              <Button variant="ghost" size="icon" aria-label="刷新" onClick={() => qc.invalidateQueries()}>
                <RotateCw />
              </Button>
            </TooltipTrigger>
            <TooltipContent>刷新</TooltipContent>
          </Tooltip>
          <AccountMenu />
        </header>
        <main ref={main} className="flex min-h-0 flex-1 flex-col">
          <Outlet />
        </main>
      </div>
    </div>
  );
}
