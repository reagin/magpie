import { useState, type FormEvent } from "react";
import { Plus, Trash2 } from "lucide-react";
import { changeSearchAPI, type SearchAPI, type SearchVendor } from "@/api/settings.api";
import { ChoiceField, SettingsSection } from "@/components/settings-form";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useSettingsChange } from "@/hooks/use-settings";

// SearchAPIs are the web search APIs magpie asks for models that can't
// search: each with its keys, switched on or off, added or removed.
export function SearchAPIs({ apis, vendors }: { apis: SearchAPI[]; vendors: SearchVendor[] }) {
  const free = vendors.filter((v) => !apis.some((a) => a.vendor === v.id));
  const [vendor, setVendor] = useState("");
  const [key, setKey] = useState("");
  const [url, setURL] = useState("");
  const change = useSettingsChange<Parameters<typeof changeSearchAPI>[0]>("修改搜索 API 失败", changeSearchAPI);
  const picked = vendors.find((v) => v.id === (vendor || free[0]?.id));
  const add = (e: FormEvent) => {
    e.preventDefault();
    if (!picked || change.isPending) return;
    change.mutate({ vendor: picked.id, key: key.trim(), url: url.trim() || undefined }, { onSuccess: () => { setKey(""); setURL(""); setVendor(""); } });
  };
  return (
    <SettingsSection title="搜索 API">
      {apis.map((a) => (
        <div key={a.vendor} className="flex h-11 items-center gap-3 px-4">
          <StatusMark status={a.off ? "off" : a.ready ? "ok" : "fail"} />
          <span className="w-36 shrink-0 truncate font-medium">{a.name}</span>
          <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground">
            {a.keyList.map((k) => k.masked).join("  ") || a.url || "—"}
          </span>
          <Switch checked={!a.off} aria-label={`${a.name} 启用`} onCheckedChange={(on) => change.mutate({ vendor: a.vendor, on })} />
          <Tooltip>
            <TooltipTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label={`移除 ${a.name}`} onClick={() => change.mutate({ vendor: a.vendor, remove: true })}><Trash2 /></Button>
            </TooltipTrigger>
            <TooltipContent>移除</TooltipContent>
          </Tooltip>
        </div>
      ))}
      {free.length > 0 && (
        <form onSubmit={add} className="flex flex-col gap-2 px-4 py-3 sm:flex-row sm:items-center">
          <ChoiceField value={picked?.id} onChange={setVendor} choices={free.map((v) => ({ value: v.id, label: v.name }))} className="sm:w-44" />
          {picked?.needURL && <Input className="font-mono sm:w-56" placeholder="服务地址" value={url} onChange={(e) => setURL(e.target.value)} aria-label="服务地址" autoComplete="off" spellCheck={false} />}
          <Input className="font-mono sm:flex-1" placeholder={picked?.keyOptional ? "API 密钥（可不填）" : "API 密钥"} value={key} onChange={(e) => setKey(e.target.value)} aria-label="API 密钥" autoComplete="off" spellCheck={false} />
          <Button type="submit" variant="outline"><Plus />添加</Button>
        </form>
      )}
    </SettingsSection>
  );
}
