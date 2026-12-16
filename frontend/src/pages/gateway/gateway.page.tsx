import { useState } from "react";
import { Server } from "lucide-react";
import { CopyButton } from "@/components/copy-button";
import { List } from "@/components/list";
import { Page } from "@/components/page";
import { useGatewayKeys } from "@/hooks/use-gateway-keys";
import { useProviders } from "@/pages/providers/use-providers";
import { cn } from "cn";
import { ConnectSection } from "./connect-section";
import { gatewayAddresses } from "./gateway-addresses";
import { gatewayModels, type GatewayModel } from "./gateway-models";
import { ModelsSection } from "./models-section";
import { endpointOf, flavors, type FlavorID } from "./snippets";

// the API Connect's examples speak, and the models they use (a chat model
// and a decision model), kept per browser
const kept = (k: string) => {
  try {
    return localStorage.getItem(k) ?? "";
  } catch {
    return "";
  }
};
const keep = (k: string, v: string) => {
  try {
    localStorage.setItem(k, v);
  } catch {
    /* private mode keeps nothing */
  }
};

// the gateway's own card: that it runs, what it serves, and where clients
// reach it first
function GatewayCard({ models, url, failed, loaded }: { models: number | null; url: string; failed: boolean; loaded: boolean }) {
  const sub = [models !== null && `${models} 个模型`, "OpenAI、Anthropic、Gemini 与 System One 接口，一个地址"].filter(Boolean).join(" · ");
  return (
    <List>
      <div className="flex min-h-14 items-center gap-3 py-2.5 pr-3 pl-3.5">
        <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-pill text-text-secondary"><Server className="size-4" /></span>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <span className="text-sm font-medium">网关</span>
            <span className={cn("text-xs", failed ? "text-destructive" : loaded ? "text-success" : "text-muted-foreground")}>{failed ? "无法连接" : loaded ? "运行中" : ""}</span>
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

// GatewayPage is the gateway itself: that it runs and where, how a client
// connects with one of the keys, and the models it serves.
export function GatewayPage() {
  const providers = useProviders();
  const keys = useGatewayKeys();
  const models = gatewayModels(providers.data);
  const addresses = gatewayAddresses(providers.data?.gateway);
  const chatModels = models.filter((m) => !m.decides);
  const deciders = models.filter((m) => m.decides);
  const [flavor, setFlavor] = useState<FlavorID>(() => {
    const v = kept("magpie.flavor");
    return v in flavors ? (v as FlavorID) : "openai";
  });
  // the endpoint asked, within the protocol: another protocol starts at
  // its first
  const [endpointWant, setEndpointWant] = useState(() => kept("magpie.endpoint"));
  const endpoint = endpointOf(flavors[flavor], endpointWant);
  const aim = (id: string) => {
    setEndpointWant(id);
    keep("magpie.endpoint", id);
  };
  const speak = (id: FlavorID) => {
    setFlavor(id);
    keep("magpie.flavor", id);
    aim("");
  };
  const [chatWant, setChatWant] = useState(() => kept("magpie.model"));
  const [decideWant, setDecideWant] = useState(() => kept("magpie.decideModel"));
  const chat = chatModels.some((m) => m.id === chatWant) ? chatWant : chatModels[0]?.id ?? "";
  const decide = deciders.some((m) => m.id === decideWant) ? decideWant : deciders[0]?.id ?? "";
  // a model picked in the list goes into the example that takes it, which
  // is shown if another API's was
  const pick = (m: GatewayModel) => {
    if (m.decides) {
      setDecideWant(m.id);
      keep("magpie.decideModel", m.id);
      if (endpoint.pick !== "decide") speak("systemone");
    } else {
      setChatWant(m.id);
      keep("magpie.model", m.id);
      if (endpoint.pick !== "chat") speak("openai");
    }
  };
  const inExample = endpoint.pick === "decide" ? decide : endpoint.pick === "chat" ? chat : "";
  return (
    <Page>
      <GatewayCard models={providers.data ? models.length : null} url={addresses[0]?.url ?? ""} failed={providers.isError} loaded={!!providers.data} />
      <ConnectSection flavor={flavor} onFlavor={speak} endpoint={endpoint} onEndpoint={aim} addresses={addresses} keys={keys.data?.keys ?? []} chatModels={chatModels} deciders={deciders} chat={chat} decide={decide} onPick={pick} />
      <ModelsSection models={models} picked={inExample} onPick={pick} />
    </Page>
  );
}
