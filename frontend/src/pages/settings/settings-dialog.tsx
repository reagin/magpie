import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useNavigate } from "react-router";
import { X } from "lucide-react";
import { RegionError, RegionLoading } from "@/components/region-state";
import { Button } from "@/components/ui/button";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { useSettings } from "@/hooks/use-settings";
import { useSettingsDialog } from "@/hooks/use-settings-dialog";
import { cn } from "cn";
import { settingsGroups, settingsSections } from "./sections";
import { SettingsSearch } from "./settings-search";

// the sidebar's own item, current one and icon (DESIGN.md)
const item =
  "flex h-[30px] w-full shrink-0 items-center gap-[9px] rounded-md px-2 text-left text-sm whitespace-nowrap text-text-secondary outline-none hover:bg-pill hover:text-foreground focus-visible:ring-1 focus-visible:ring-primary pointer-coarse:h-11 max-sm:w-auto max-sm:px-2.5";
const current = "bg-card font-medium text-foreground shadow-thumb hover:bg-card";

// the row a search went to, brought into view and lit for a moment once
// its section shows it: a section still reading is waited for
function useFoundRow(found: string | null, done: () => void, region: React.RefObject<HTMLElement | null>) {
  useEffect(() => {
    if (!found) return;
    let tries = 0;
    let t = 0;
    const look = () => {
      const row = region.current?.querySelector(`[data-setting="${CSS.escape(found)}"]`);
      if (!row && ++tries < 30) {
        t = window.setTimeout(look, 100);
        return;
      }
      if (row) {
        row.scrollIntoView({ block: "center", behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" });
        row.setAttribute("data-found", "");
        window.setTimeout(() => row.removeAttribute("data-found"), 1600);
      }
      done();
    };
    t = window.setTimeout(look, 60);
    return () => window.clearTimeout(t);
  }, [found, done, region]);
}

// SettingsDialog is magpie's settings, over whatever page is shown: its
// sections in groups at the left, the one shown at the right under its
// name; every change saves at once. Where it is open is in the address
// (useSettingsDialog).
export function SettingsDialog() {
  const { section, open, close } = useSettingsDialog();
  const navigate = useNavigate();
  const q = useSettings();
  // the section shown stays while the dialog folds away
  const [last, setLast] = useState(settingsSections[0].id);
  const id = section === null ? last : (settingsSections.find((x) => x.id === section)?.id ?? settingsSections[0].id);
  if (section !== null && id !== last) setLast(id);
  const shown = settingsSections.find((x) => x.id === id)!;

  const body = useRef<HTMLDivElement>(null);
  const here = useRef<HTMLButtonElement>(null);
  const [found, setFound] = useState<string | null>(null);
  const [clear] = useState(() => () => setFound(null));
  useFoundRow(found, clear, body);

  // a section comes in with the page's short rise, not on opening
  const was = useRef<string | null>(null);
  useLayoutEffect(() => {
    if (section === null) {
      was.current = null;
      return;
    }
    if (was.current !== null && was.current !== id) {
      const calm = matchMedia("(prefers-reduced-motion: reduce)").matches;
      body.current?.animate(
        calm ? [{ opacity: 0 }, { opacity: 1 }] : [{ opacity: 0, transform: "translateY(5px)" }, { opacity: 1, transform: "none" }],
        { duration: calm ? 160 : 240, easing: "cubic-bezier(.2, .8, .2, 1)" },
      );
    }
    was.current = id;
  }, [section, id]);

  return (
    <Dialog open={section !== null} onOpenChange={(o) => !o && close()}>
      <DialogContent
        showCloseButton={false}
        className="flex h-[min(620px,calc(100dvh-5.75rem))] w-[min(880px,calc(100vw-4rem))] gap-0 overflow-hidden bg-background p-0 sm:max-w-none max-sm:h-[calc(100dvh-1.5rem)] max-sm:w-[calc(100vw-1.5rem)] max-sm:max-w-none max-sm:flex-col"
        // the section shown takes focus, not the search field
        onOpenAutoFocus={(e) => {
          e.preventDefault();
          here.current?.focus({ preventScroll: true });
        }}
      >
        <nav aria-label="设置" className="flex shrink-0 flex-col gap-2.5 sm:w-[196px] sm:border-r-[.5px] sm:border-border max-sm:border-b-[.5px] max-sm:border-hairline max-sm:pb-2.5">
          <div className="flex h-12 shrink-0 items-center px-4 sm:h-[60px]">
            <DialogTitle className="text-lg font-semibold">设置</DialogTitle>
            <DialogDescription className="sr-only">magpie 的设置，改动立即保存</DialogDescription>
          </div>
          <SettingsSearch
            st={q.data}
            className="mx-2.5"
            onPick={(f) => {
              // one set up on its own page is shown there, the dialog shut
              if (f.href) return void navigate(f.href);
              open(f.section);
              setFound(f.label);
            }}
          />
          <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-2.5 pb-2.5 [scrollbar-width:none] max-sm:flex-row max-sm:gap-1 max-sm:overflow-x-auto max-sm:pb-0">
            {settingsGroups.map((g, i) => (
              <div key={g.label} className="flex flex-col gap-px max-sm:contents">
                <div className={cn("px-2 pb-1 text-2xs font-medium tracking-[.04em] text-muted-foreground max-sm:hidden", i === 0 ? "pt-1.5" : "pt-3.5")}>{g.label}</div>
                {g.sections.map((x) => {
                  const on = x.id === id;
                  return (
                    <button key={x.id} ref={on ? here : undefined} type="button" aria-current={on ? "page" : undefined} className={cn(item, on && current)} onClick={() => open(x.id)}>
                      <x.icon className={cn("size-4 shrink-0 text-muted-foreground", on && "text-mark")} aria-hidden />
                      <span className="min-w-0 flex-1 truncate">{x.label}</span>
                    </button>
                  );
                })}
              </div>
            ))}
          </div>
        </nav>
        <section aria-labelledby="settings-section" className="flex min-h-0 min-w-0 flex-1 flex-col">
          <h2 id="settings-section" className="flex h-[60px] shrink-0 items-center px-6 pr-14 text-xl font-semibold tracking-[-.01em] max-sm:sr-only">{shown.label}</h2>
          <div ref={body} key={id} className="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-6 pb-6 *:shrink-0 max-sm:px-3 max-sm:pt-3">
            {q.isPending ? <RegionLoading /> : q.isError ? <RegionError title="读取设置失败" error={q.error} /> : <shown.Body s={q.data} />}
          </div>
        </section>
        <DialogClose asChild>
          <Button variant="ghost" size="icon" aria-label="关闭" className="absolute top-2.5 right-2.5 sm:top-4 sm:right-4">
            <X />
          </Button>
        </DialogClose>
      </DialogContent>
    </Dialog>
  );
}
