import { useState } from "react";
import { Server } from "lucide-react";
import { CopyButton } from "@/components/copy-button";
import { List } from "@/components/list";
import { useSettings } from "@/hooks/use-settings";
import { useProviders } from "@/pages/providers/use-providers";
import { cn } from "cn";
import { ConnectSection } from "./connect-section";
import { GatewayKeys } from "./gateway-keys";
import { gatewayModels } from "./gateway-models";
import { ModelsSection } from "./models-section";
import { useGatewayKeys } from "./use-gateway-keys";

// the model Connect's example uses, kept per browser
function keptModel() {
  try {
    return localStorage.getItem("magpie.model") ?? "";
  } catch {
    return "";
  }
}

// the gateway's own card: that it runs, what it serves, and where clients
// reach it
function GatewayCard({ models }: { models: number | null }) {
  const s = useSettings();
  const url = s.data?.gateway ?? "";
  const sub = [models !== null && `${models} 个模型`, "OpenAI、Anthropic、Gemini 兼容接口，一个地址"].filter(Boolean).join(" · ");
  return (
    <List>
      <div className="flex min-h-14 items-center gap-3 py-2.5 pr-3 pl-3.5">
        <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-pill text-text-secondary"><Server className="size-4" /></span>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <span className="text-sm font-medium">网关</span>
            <span className={cn("text-xs", s.isError ? "text-destructive" : s.data ? "text-success" : "text-muted-foreground")}>{s.isError ? "无法连接" : s.data ? "运行中" : ""}</span>
          </div>
          <div className="mt-px truncate text-sub text-muted-foreground">{sub}</div>
        </div>
      </div>
      <div className="flex min-h-10 items-center gap-2 px-3.5 py-1.5">
        <span className="w-12 shrink-0 text-xs text-muted-foreground">地址</span>
        <span className="min-w-0 flex-1 truncate font-mono text-xs select-text">{url || "—"}</span>
        {url && <CopyButton text={url} label="复制地址" />}
      </div>
    </List>
  );
}

// GatewayPage is the gateway itself: that it runs and where, the keys
// clients call it with, how a client connects, and the models it serves.
export function GatewayPage() {
  const settings = useSettings();
  const providers = useProviders();
  const keys = useGatewayKeys();
  const models = gatewayModels(providers.data);
  const [model, setModel] = useState(keptModel);
  const pick = (id: string) => {
    setModel(id);
    try {
      localStorage.setItem("magpie.model", id);
    } catch {
      /* private mode keeps nothing */
    }
  };
  const picked = models.some((m) => m.id === model) ? model : models[0]?.id ?? "";
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pt-1 pb-4 *:shrink-0">
      <GatewayCard models={providers.data ? models.length : null} />
      <GatewayKeys />
      <ConnectSection url={settings.data?.gateway ?? ""} models={models} model={picked} onModel={pick} keys={keys.data?.keys ?? []} />
      <ModelsSection models={models} picked={picked} onPick={pick} />
    </div>
  );
}
