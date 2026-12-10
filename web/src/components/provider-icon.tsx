import { useState } from "react";
import { Box } from "lucide-react";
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
      <span className={cn(box, "text-text-faint")} aria-hidden>
        <Box className="size-[85%]" strokeWidth={1.6} />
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
