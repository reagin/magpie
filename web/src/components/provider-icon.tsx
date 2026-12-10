import { useState } from "react";
import { cn } from "cn";

// the logos shipped as pictures; every other one is an SVG
const pngIcons = new Set([
  "aigocode", "alma", "app-alma", "app-cc-switch", "atomcode", "avibe", "catpaw", "cindy", "copilot-app", "crush",
  "gpustack", "hanako", "hindsight", "kimi-code-desktop", "kun", "lody", "mlx-serve", "mothx", "nowledge-mem",
  "openbot", "orca", "pi-desktop", "popagent", "rtk", "snow", "typesafe", "zcode", "zoo-code",
]);

const iconBase = `${import.meta.env.BASE_URL}icons/`;

// ProviderIcon is a provider's or model maker's logo by its icon name: a
// colour logo ("-color", or a picture) drawn as it is, a monochrome one
// in the text's colour, a picture the user gave (file:…) from the API,
// and the generic box for none or one that fails to load.
export function ProviderIcon({ name, className }: { name?: string; className?: string }) {
  const [failed, setFailed] = useState(false);
  const box = cn("inline-flex size-5 shrink-0 items-center justify-center", className);
  if (!name || name === "generic" || failed || /[:/]/.test(name.replace(/^file:/, ""))) {
    return (
      <span className={cn(box, "text-muted-foreground")} aria-hidden>
        {/* magpie's own generic logo, a cube */}
        <svg viewBox="0 0 16 16" className="size-full">
          <path d="M8 2.2 13.2 5.1v5.8L8 13.8 2.8 10.9V5.1Z M8 8v5.8 M2.8 5.1 8 8l5.2-2.9" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      </span>
    );
  }
  if (name.startsWith("file:") || name.endsWith("-color") || pngIcons.has(name)) {
    const src = name.startsWith("file:")
      ? `/admin/api/icons/${encodeURIComponent(name.slice(5))}`
      : `${iconBase}${name}.${pngIcons.has(name) ? "png" : "svg"}`;
    return (
      <span className={box} aria-hidden>
        <img src={src} alt="" draggable={false} loading="lazy" className="size-full object-contain" onError={() => setFailed(true)} />
      </span>
    );
  }
  const url = `url("${iconBase}${name}.svg")`;
  return (
    <span className={box} aria-hidden>
      <span className="size-full bg-current" style={{ maskImage: url, WebkitMaskImage: url, maskSize: "contain", WebkitMaskSize: "contain", maskRepeat: "no-repeat", WebkitMaskRepeat: "no-repeat", maskPosition: "center", WebkitMaskPosition: "center" }} />
    </span>
  );
}
