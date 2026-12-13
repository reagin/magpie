import { useState, type ReactNode } from "react";
import { EdInput, TextButton } from "@/components/editor-dialog";

// hostOf: a site's host for the header's link
export function hostOf(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return "";
  }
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
