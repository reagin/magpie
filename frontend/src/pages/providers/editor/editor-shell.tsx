import { useCallback, useLayoutEffect, useState, type ReactNode, type Ref } from "react";
import { Dialog as DialogPrimitive } from "radix-ui";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { useDialogMotion } from "@/components/dialog-motion";
import { ProviderIcon } from "@/components/provider-icon";
import { cn } from "cn";
import { EdInput, TextButton } from "./parts";

// hostOf: a site's host for the header's link
export function hostOf(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return "";
  }
}

type Props = {
  icon: string;
  title: string;
  // the site the header links to, and what it says
  site?: string;
  siteText?: string;
  headEnd?: ReactNode;
  // narrow: a new preset's few fields; else the editor's room
  narrow?: boolean;
  // dirty: Escape, a click outside and Cancel ask before dropping it
  dirty: boolean;
  discardName: string;
  onClose: () => void;
  bodyRef?: Ref<HTMLDivElement>;
  onBodyInput?: () => void;
  children: ReactNode;
  // foot: the bar's own actions; leave runs one after asking, when dirty
  foot: (leave: (then: () => void) => void) => ReactNode;
};

// EditorShell is the dialog a provider is edited or added in, as magpie's
// own window draws it: a head with its icon, name and site, the fields in
// a grid of their own that scrolls, and the bar at its foot. It opens
// centred, then holds its top while what it holds grows or shrinks.
export function EditorShell({ icon, title, site, siteText, headEnd, narrow, dirty, discardName, onClose, bodyRef, onBodyInput, children, foot }: Props) {
  const [leaving, setLeaving] = useState<(() => void) | null>(null);
  const [top, setTop] = useState<number | null>(null);
  const edge = window.innerWidth < 640 ? 12 : 46;
  const motion = useDialogMotion();
  // measured once its portal has put it in the page
  const box = useCallback((el: HTMLDivElement | null) => {
    motion?.attach(el);
    if (el) setTop((t) => t ?? Math.max(edge, Math.round((window.innerHeight - el.offsetHeight) / 2)));
  }, [edge, motion]);
  // placed: it grows out of what opened it, where it will rest
  useLayoutEffect(() => {
    if (top !== null) motion?.ready();
  }, [top, motion]);
  const leave = (then: () => void) => (dirty ? setLeaving(() => then) : then());

  return (
    <>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay ref={motion?.overlay} className="fixed inset-0 z-50 bg-overlay backdrop-blur-[8px] backdrop-saturate-[1.1]" />
        <DialogPrimitive.Content
          ref={box}
          aria-describedby={undefined}
          style={{ top: top ?? edge, maxHeight: `calc(100dvh - ${(top ?? edge) + edge}px)`, visibility: top === null ? "hidden" : undefined }}
          onEscapeKeyDown={(e) => { e.preventDefault(); leave(onClose); }}
          onPointerDownOutside={(e) => { e.preventDefault(); leave(onClose); }}
          onOpenAutoFocus={(e) => {
            // the first field takes focus where one asks for it (autoFocus)
            if (!(e.currentTarget as HTMLElement).querySelector("[autofocus]")) e.preventDefault();
          }}
          className={cn(
            "fixed left-1/2 z-50 flex -translate-x-1/2 flex-col overflow-hidden rounded-[14px] bg-card text-foreground shadow-modal outline-none max-sm:w-[calc(100vw-24px)]",
            narrow ? "w-[min(600px,calc(100vw-48px))]" : "w-[min(max(600px,56vw),880px,calc(100vw-48px))]",
          )}
        >
          <div className="flex h-12 shrink-0 items-center gap-2 border-b border-hairline px-[18px]">
            <ProviderIcon name={icon || "generic"} className="size-5 shrink-0" />
            <DialogPrimitive.Title className="min-w-0 truncate text-sm font-semibold">{title}</DialogPrimitive.Title>
            <span className="flex-1" />
            {site && (
              <a href={site} target="_blank" rel="noreferrer" className="shrink-0 truncate text-xs text-primary outline-none hover:underline focus-visible:underline max-sm:hidden" title={site}>
                {siteText || hostOf(site)} ↗
              </a>
            )}
            {headEnd}
          </div>
          <div ref={bodyRef} onInput={onBodyInput} className="grid min-h-0 flex-1 grid-cols-[auto_minmax(0,1fr)] content-start gap-x-3.5 gap-y-2.5 overflow-y-auto overscroll-contain px-[18px] py-3.5 max-sm:grid-cols-1">
            {children}
          </div>
          <div className="flex h-12 shrink-0 items-center gap-1 border-t border-hairline px-[18px]">{foot(leave)}</div>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
      <ConfirmDialog
        open={!!leaving}
        onOpenChange={(o) => !o && setLeaving(null)}
        title="放弃未保存的更改？"
        description={`对 ${discardName} 的修改还没有保存，离开后会丢失。`}
        action="放弃"
        onConfirm={() => {
          const then = leaving;
          setLeaving(null);
          then?.();
        }}
      />
    </>
  );
}

// KeyInput is a key's box, its Show, and what follows them (Get a key)
export function KeyInput({ value, onChange, placeholder, autoFocus, field, children }: { value: string; onChange: (v: string) => void; placeholder: string; autoFocus?: boolean; field?: string; children?: ReactNode }) {
  const [shown, setShown] = useState(false);
  return (
    <div className="flex items-center gap-2">
      <EdInput
        data-field={field}
        autoFocus={autoFocus}
        type={shown ? "text" : "password"}
        value={value}
        placeholder={placeholder}
        onChange={(e) => onChange(e.target.value)}
        className="font-mono text-[12px] placeholder:font-sans"
      />
      <TextButton aria-pressed={shown} onClick={() => setShown((s) => !s)}>{shown ? "隐藏" : "显示"}</TextButton>
      {children}
    </div>
  );
}
