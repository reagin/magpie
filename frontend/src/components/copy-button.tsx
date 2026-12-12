import { useEffect, useRef, useState, type ReactNode } from "react";
import { Check, Copy } from "lucide-react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { copyText } from "@/utils/copy-text";
import { cn } from "cn";

type Props = {
  // text is what goes on the clipboard, or how to fetch it (a key the
  // server keeps); nothing fetched copies nothing
  text: string | (() => Promise<string | null | undefined>);
  // label names the action, as the tooltip says it: 复制地址
  label: string;
  // children is a visible label beside the icon; without it the button is
  // the icon alone
  children?: ReactNode;
  variant?: "ghost" | "outline" | "default";
  className?: string;
};

// CopyButton copies and answers on itself: its icon turns to a tick, it
// takes the success colour with a small pop, and goes back on its own. A
// failure says so in a toast.
export function CopyButton({ text, label, children, variant = "ghost", className }: Props) {
  const [done, setDone] = useState(false);
  const btn = useRef<HTMLButtonElement>(null);
  const timer = useRef(0);
  useEffect(() => () => clearTimeout(timer.current), []);

  const copy = async () => {
    try {
      const value = typeof text === "string" ? text : await text();
      if (!value) return;
      await copyText(value);
    } catch (e) {
      toast.error(`${label}失败`, { description: e instanceof Error ? e.message : String(e) });
      return;
    }
    setDone(true);
    // pressed again, it pops again and stays a tick a while longer
    if (!matchMedia("(prefers-reduced-motion: reduce)").matches)
      btn.current?.animate([{ transform: "scale(.55)" }, { transform: "scale(1.16)", offset: 0.55 }, { transform: "scale(1)" }], { duration: 260, easing: "cubic-bezier(.23, 1, .32, 1)" });
    clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setDone(false), 1200);
  };

  const icon = done ? <Check /> : <Copy />;
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          ref={btn}
          type="button"
          variant={variant}
          size={children ? "default" : "icon-sm"}
          aria-label={children ? undefined : label}
          onClick={(e) => {
            e.stopPropagation();
            void copy();
          }}
          className={cn(done && "bg-success-soft text-success hover:bg-success-soft hover:text-success", className)}
        >
          {icon}
          {children && (done ? "已复制" : children)}
        </Button>
      </TooltipTrigger>
      <TooltipContent>{done ? "已复制" : label}</TooltipContent>
    </Tooltip>
  );
}
