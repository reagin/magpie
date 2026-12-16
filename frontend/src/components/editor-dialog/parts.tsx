import { forwardRef, useEffect, useId, useRef, useState, type ComponentProps, type FocusEvent, type PointerEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { ChevronRight } from "lucide-react";
import { cn } from "cn";

// The edit dialog's own small parts, sized as magpie's window draws its
// provider editor: 12px labels right-aligned in a column of their own,
// 27px fields, 11px hints under them.

export const edInput =
  "h-[27px] w-full min-w-0 rounded-[7px] border border-border bg-card px-[9px] text-[12.5px] text-foreground outline-none transition-colors placeholder:text-muted-foreground hover:border-border-strong focus-visible:border-primary aria-invalid:border-destructive pointer-coarse:text-[16px]";

// a select's trigger among the fields: drawn as they are, its value at the
// start and its chevron at the end
export const edSelect =
  "flex h-[27px] w-full min-w-0 cursor-pointer items-center justify-between gap-1 rounded-[7px] border border-border bg-card px-[9px] text-[12.5px] text-foreground outline-none transition-colors hover:border-border-strong focus-visible:border-primary pointer-coarse:text-[16px]";

export const EdInput = forwardRef<HTMLInputElement, ComponentProps<"input">>(function EdInput({ className, ...props }, ref) {
  return <input ref={ref} spellCheck={false} autoComplete="off" className={cn(edInput, className)} {...props} />;
});

export function EdTextarea({ className, ...props }: ComponentProps<"textarea">) {
  return <textarea spellCheck={false} className={cn(edInput, "h-auto min-h-[60px] resize-y py-1.5 font-mono text-[11.5px] leading-[1.5]", className)} {...props} />;
}

// a field taller than this puts its card under the line pointed at, not
// under the whole field (settingshints.js's lineOf)
const TALL = 96;

// Field is one row of the form: its label, then its control. Its hint, the
// line that explains it, rests out of sight where there is a pointer to
// hover with: resting on the field, or reaching it by key, shows it in a
// card under the field, over the page, so no row moves. A touch screen
// keeps it under the field. A hint marked keep (a state, an id to type
// by) stays in sight everywhere.
// labelClassName moves the label down to the first line of a control
// that sits inside a box of its own. A checkbox that is the field's
// control (Tick) stands on a line as tall as a field, so its words sit
// level with the label as a field's do.
export function Field({ label, hint, keep, children, className, labelClassName, htmlFor }: { label: ReactNode; hint?: ReactNode; keep?: boolean; children: ReactNode; className?: string; labelClassName?: string; htmlFor?: string }) {
  const id = useId();
  const ctl = useRef<HTMLDivElement>(null);
  const timer = useRef(0);
  const [at, setAt] = useState<{ left: number; top: number; up: boolean } | null>(null);
  const tip = !!hint && !keep;

  const hide = () => {
    clearTimeout(timer.current);
    setAt(null);
  };
  const show = (x: number, y: number) => {
    const el = ctl.current;
    if (!el) return;
    const box = el.getBoundingClientRect();
    const under = box.height <= TALL || y < 0 ? box : { top: y - 10, bottom: y + 14, left: box.left };
    const h = 80;
    const up = under.bottom + 4 + h > innerHeight - 8;
    setAt({ left: Math.max(16, Math.min(x >= 0 ? x - 12 : box.left - 11, innerWidth - 16 - 380)), top: up ? under.top - 4 : under.bottom + 4, up });
  };
  const enter = (e: PointerEvent) => {
    if (!tip || e.pointerType === "touch" || !matchMedia("(hover: hover)").matches) return;
    clearTimeout(timer.current);
    const { clientX: x, clientY: y } = e;
    // a pointer passing over rows on its way shows nothing; resting does
    timer.current = window.setTimeout(() => show(x, y), 450);
  };
  const leave = (e: PointerEvent) => {
    const to = e.relatedTarget as Node | null;
    if (to && (ctl.current?.contains(to) || ctl.current?.previousElementSibling?.contains(to))) return;
    hide();
  };
  const focus = (e: FocusEvent) => {
    if (!tip || !matchMedia("(hover: hover)").matches) return;
    let key = true;
    try { key = e.target.matches(":focus-visible"); } catch { /* Safari before 15.4 */ }
    if (key) show(-1, -1);
  };
  // it goes when the page scrolls or a key is pressed
  useEffect(() => {
    if (!at) return;
    const off = () => hide();
    addEventListener("scroll", off, true);
    addEventListener("keydown", off, true);
    return () => {
      removeEventListener("scroll", off, true);
      removeEventListener("keydown", off, true);
    };
  }, [at]);
  useEffect(() => () => clearTimeout(timer.current), []);

  return (
    <>
      <label htmlFor={htmlFor} onPointerEnter={enter} onPointerLeave={leave} className={cn("pt-[5px] text-right text-xs leading-[17px] whitespace-nowrap text-text-secondary max-sm:-mb-1.5 max-sm:pt-0 max-sm:text-left", labelClassName)}>
        {label}
      </label>
      <div ref={ctl} role="group" aria-describedby={hint ? id : undefined} onPointerEnter={enter} onPointerLeave={leave} onPointerDown={hide} onFocus={focus} onBlur={hide} className={cn("min-w-0 [&>label:first-child]:min-h-[27px]", className)}>
        {children}
        {hint && <Hint id={id} className={cn(tip && "[@media(hover:hover)]:sr-only")}>{hint}</Hint>}
      </div>
      {at &&
        createPortal(
          <div
            aria-hidden
            data-side={at.up ? "top" : "bottom"}
            style={at.up ? { left: at.left, bottom: innerHeight - at.top } : { left: at.left, top: at.top }}
            className={cn("tip pointer-events-none fixed z-[60]", at.up ? "origin-bottom-left" : "origin-top-left")}
          >
            {hint}
          </div>,
          document.body,
        )}
    </>
  );
}

export function Hint({ children, className, id }: { children: ReactNode; className?: string; id?: string }) {
  return <div id={id} className={cn("mt-1 text-[11px] leading-[1.4] text-text-secondary", className)}>{children}</div>;
}

// ActionButton is a bordered button beside a field (Detect APIs, Fetch models)
export function ActionButton({ className, busy, ...props }: ComponentProps<"button"> & { busy?: boolean }) {
  return (
    <button
      type="button"
      aria-busy={busy || undefined}
      className={cn(
        "inline-flex h-[27px] shrink-0 cursor-pointer items-center gap-1 rounded-md border border-border bg-card px-2.5 text-xs whitespace-nowrap text-text-secondary transition-colors outline-none hover:border-border-strong hover:text-foreground focus-visible:border-primary disabled:cursor-default disabled:opacity-50 aria-busy:opacity-60",
        className,
      )}
      {...props}
    />
  );
}

// TextButton is a borderless button, a word to click (Remove, Choose a picture…)
export function TextButton({ className, tone, ...props }: ComponentProps<"button"> & { tone?: "danger" | "primary" }) {
  return (
    <button
      type="button"
      className={cn(
        "inline-flex h-[23px] shrink-0 cursor-pointer items-center gap-1 rounded-md px-[7px] text-xs whitespace-nowrap text-muted-foreground transition-colors outline-none hover:bg-foreground/[.06] hover:text-foreground focus-visible:bg-foreground/[.06] disabled:cursor-default disabled:opacity-50",
        tone === "danger" && "hover:text-destructive",
        tone === "primary" && "border border-primary-line bg-primary-soft font-medium text-primary hover:border-primary/70 hover:bg-primary-soft hover:text-primary focus-visible:border-primary focus-visible:bg-primary-soft",
        className,
      )}
      {...props}
    />
  );
}

// Tick is a checkbox and its words
export function Tick({ checked, onChange, children, title, className }: { checked: boolean; onChange: (v: boolean) => void; children: ReactNode; title?: string; className?: string }) {
  return (
    <label title={title} className={cn("inline-flex cursor-pointer items-center gap-[7px] text-xs text-text-secondary select-none", className)}>
      <input type="checkbox" className="size-3.5 shrink-0 cursor-pointer accent-primary" checked={checked} onChange={(e) => onChange(e.target.checked)} />
      <span>{children}</span>
    </label>
  );
}

// Pill is a rounded choice that opens or picks something (All keys, 128K)
export function Pill({ className, ...props }: ComponentProps<"button">) {
  return (
    <button
      type="button"
      className={cn("inline-flex h-[22px] shrink-0 cursor-pointer items-center rounded-full border border-border bg-card px-[9px] text-[11.5px] text-muted-foreground transition-colors outline-none hover:border-muted-foreground hover:text-foreground focus-visible:border-primary", className)}
      {...props}
    />
  );
}

// FieldRule parts the form's groups of rows, edge to edge: who and where
// above it, what is served below
export function FieldRule() {
  return <div aria-hidden className="col-span-full -mx-[18px] my-1 border-t border-hairline" />;
}

// AdvHead heads a group of rows under Advanced
export function AdvHead({ children }: { children: ReactNode }) {
  return <div className="col-span-full text-[11px] font-semibold text-muted-foreground">{children}</div>;
}

// Fold is Advanced or More endpoints: its words under the fields, its
// rows a form of their own when open
export function Fold({ label, open, onOpenChange, children }: { label: string; open: boolean; onOpenChange: (open: boolean) => void; children: ReactNode }) {
  return (
    <div className="col-span-full grid grid-cols-subgrid">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => onOpenChange(!open)}
        className="col-start-2 inline-flex w-fit max-sm:col-start-1 cursor-pointer items-center gap-[5px] rounded-sm py-[3px] text-xs text-text-secondary outline-none hover:text-foreground focus-visible:text-foreground"
      >
        {label}
        <ChevronRight className={cn("size-3 transition-transform duration-150", open && "rotate-90")} aria-hidden />
      </button>
      {open && <div className="col-span-full grid grid-cols-[auto_minmax(0,1fr)] gap-x-3.5 gap-y-2.5 pt-2 max-sm:grid-cols-1">{children}</div>}
    </div>
  );
}
