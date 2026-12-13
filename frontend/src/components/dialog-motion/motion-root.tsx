import { createContext, useContext, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Dialog as DialogPrimitive } from "radix-ui";
import { foldOut, growIn, takePress, type Press } from "./morph";

type Motion = {
  // attach takes the dialog's box as it mounts, overlay its backdrop
  attach: (el: HTMLElement | null) => void;
  overlay: (el: HTMLElement | null) => void;
  // ready: the box is where it will rest, so it may grow there now
  ready: () => void;
};

const MotionContext = createContext<Motion | null>(null);

// useDialogMotion is the motion of the dialog this is drawn in, when it
// has one.
export function useDialogMotion(): Motion | null {
  return useContext(MotionContext);
}

// rest puts a box back as it is when nothing moves it
function rest(el: HTMLElement | null) {
  if (!el) return;
  for (const a of el.getAnimations()) a.cancel();
  el.style.pointerEvents = el.style.transform = el.style.clipPath = el.style.opacity = "";
}

type Props = {
  open: boolean;
  onOpenChange?: (open: boolean) => void;
  children: ReactNode;
};

// MotionRoot is a dialog's root that plays its coming and going: it opens
// out of what was pressed and, asked to close, keeps the dialog as it was
// while it folds back, and only then lets it go.
export function MotionRoot({ open, onOpenChange, children }: Props) {
  const [shown, setShown] = useState(false);
  // what the dialog held when it was last open, drawn while it folds away
  const held = useRef(children);
  if (open) held.current = children;
  const box = useRef<HTMLElement | null>(null);
  const veil = useRef<HTMLElement | null>(null);
  const origin = useRef<Press | null>(null);
  const grown = useRef(false);
  // each close counts, so a fold a reopening cut short lets nothing go
  const closing = useRef(0);

  useLayoutEffect(() => {
    if (open) {
      closing.current++;
      if (shown) {
        // reopened while folding: it stays, at rest
        rest(box.current);
        rest(veil.current);
        return;
      }
      // a second run (StrictMode) finds the press taken: keep the first
      origin.current = takePress() ?? origin.current;
      grown.current = false;
      setShown(true);
      return;
    }
    if (!shown) return;
    const n = ++closing.current;
    const gone = () => {
      if (closing.current !== n) return;
      origin.current = null;
      setShown(false);
    };
    if (!box.current) return gone();
    if (veil.current) veil.current.style.pointerEvents = "none";
    foldOut(box.current, veil.current, origin.current).then(gone);
  }, [open, shown]);

  const motion = useRef<Motion>({
    attach: (el) => {
      box.current = el;
    },
    overlay: (el) => {
      veil.current = el;
    },
    ready: () => {
      if (grown.current || !box.current) return;
      grown.current = true;
      growIn(box.current, veil.current, origin.current);
    },
  }).current;

  return (
    <MotionContext.Provider value={motion}>
      <DialogPrimitive.Root open={shown} onOpenChange={onOpenChange}>
        {/* what it held stays only while it folds away: once gone, a
            reopening starts from what it is given again */}
        {open ? children : shown ? held.current : null}
      </DialogPrimitive.Root>
    </MotionContext.Provider>
  );
}
