import { Outlet, useLocation } from "react-router";
import { MagpieLogo } from "@/components/magpie-logo";
import { SegmentedNav } from "@/components/segmented";
import { AccountMenu } from "./account-menu";
import { sections } from "./sections";

// AppLayout is every working screen's shell: the brand, the sections as a
// segmented switch, and the account menu in one 48px bar; the section's
// view fills the rest and scrolls inside itself.
export function AppLayout() {
  const { pathname } = useLocation();
  const current = sections.find((s) => pathname === s.to || pathname.startsWith(`${s.to}/`));
  return (
    <div className="flex h-full flex-col">
      <header className="flex h-12 pointer-coarse:h-14 shrink-0 items-center gap-3 px-3 sm:gap-4 sm:px-4">
        <a href={import.meta.env.BASE_URL} className="flex shrink-0 items-center gap-1.5 font-semibold text-foreground">
          <MagpieLogo className="size-[18px]" />
          <span className="max-sm:hidden">magpie</span>
        </a>
        <div className="min-w-0 flex-1 overflow-x-auto [scrollbar-width:none]">
          <SegmentedNav
            label="版块"
            current={current?.to}
            items={sections.map((s) => ({ to: s.to, label: s.label, icon: <s.icon className="size-4 sm:hidden" aria-hidden /> }))}
          />
        </div>
        <AccountMenu />
      </header>
      <h1 className="sr-only">{current?.label ?? "magpie"}</h1>
      <main className="flex min-h-0 flex-1 flex-col">
        <Outlet />
      </main>
    </div>
  );
}
