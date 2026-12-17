import { FileX2 } from "lucide-react";
import type { PromptPiece } from "@/api/context.api";
import { Tinted } from "@/components/code-block";
import { RegionEmpty } from "@/components/region-state";
import { cn } from "cn";
import { formatBytes } from "@/utils/format";
import { jsonOf, tintOf } from "./body";
import { roleName } from "./request-text.utils";

// Pieces is a text a piece each: its role and name over its text, picture
// or size; tool calls and results in the monospace face, JSON indented
// and coloured
export function Pieces({ pieces }: { pieces: PromptPiece[] }) {
  if (!pieces.length) return <RegionEmpty icon={FileX2} title="没有内容" />;
  return (
    <div className="flex flex-col divide-y divide-hairline">
      {pieces.map((p, i) => {
        const j = jsonOf(p.text ?? "");
        const code = j !== null || p.role === "call" || p.role === "result" || p.role === "tool";
        return (
          <div key={i} className="flex flex-col gap-1.5 px-5 py-3">
            {(p.role || p.name) && (
              <span className="text-2xs text-muted-foreground">
                {p.role ? roleName[p.role] ?? p.role : ""}
                {p.name && <span className="ml-1.5 font-mono text-text-secondary">{p.name}</span>}
              </span>
            )}
            {p.src ? (
              <img src={p.src} alt={p.name || "图片"} className="max-h-72 max-w-full self-start rounded-md border" />
            ) : p.role === "sealed" ? (
              <span className="text-xs text-text-faint">服务商加密的内容{p.size ? ` · ${formatBytes(p.size)}` : ""}</span>
            ) : (
              <pre className={cn("text-xs leading-relaxed whitespace-pre-wrap select-text [overflow-wrap:anywhere]", code ? "font-mono" : "font-sans")}>{j !== null ? <code><Tinted pieces={tintOf({ text: j, kind: "json" })} /></code> : p.text}</pre>
            )}
          </div>
        );
      })}
    </div>
  );
}
