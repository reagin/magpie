import { createContext, useContext, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Dialog as DialogPrimitive } from "radix-ui";
import { gather, scatter, settle } from "./mist";

type Motion = {
  // attach takes the dialog's box as it mounts, overlay its backdrop
  attach: (el: HTMLElement | null) => void;
  overlay: (el: HTMLElement | null) => void;
  // ready: the box is where it will rest, so the mist may gather there now
  ready: () => void;
};

const MotionContext = createContext<Motion | null>(null);

// useDialogMotion is the motion of the dialog this is drawn in, when it
// has one.
export function useDialogMotion(): Motion | null {
  return useContext(MotionContext);
}

type Props = {
  open: boolean;
  onOpenChange?: (open: boolean) => void;
  children: ReactNode;
};

// MotionRoot is a dialog's root that plays its coming and going: it
// condenses out of mist as it opens and, asked to close, keeps the dialog
// as it was while it breaks back into mist, and only then lets it go.
export function MotionRoot({ open, onOpenChange, children }: Props) {
  const [shown, setShown] = useState(false);
  // what the dialog held when it was last open, drawn while it breaks up
  const held = useRef(children);
  if (open) held.current = children;
  const box = useRef<HTMLElement | null>(null);
  const veil = useRef<HTMLElement | null>(null);
  const gathered = useRef(false);
  // each close counts, so a close a reopening cut short lets nothing go
  const closing = useRef(0);

  useLayoutEffect(() => {
    if (open) {
      closing.current++;
      if (shown) {
        // reopened while it was breaking up: it stays, at rest
        settle(box.current, veil.current);
        return;
      }
      gathered.current = false;
      setShown(true);
      return;
    }
    if (!shown) return;
    const n = ++closing.current;
    const gone = () => {
      if (closing.current !== n) return;
      setShown(false);
    };
    if (!box.current) return gone();
    if (veil.current) veil.current.inert = true;
    scatter(box.current, veil.current).then(gone);
  }, [open, shown]);

  const motion = useRef<Motion>({
    attach: (el) => {
      box.current = el;
    },
    overlay: (el) => {
      veil.current = el;
    },
    ready: () => {
      if (gathered.current || !box.current) return;
      gathered.current = true;
      gather(box.current, veil.current);
    },
  }).current;

  return (
    <MotionContext.Provider value={motion}>
      <DialogPrimitive.Root open={shown} onOpenChange={onOpenChange}>
        {/* what it held stays only while it breaks up: once gone, a
            reopening starts from what it is given again */}
        {open ? children : shown ? held.current : null}
      </DialogPrimitive.Root>
    </MotionContext.Provider>
  );
}
