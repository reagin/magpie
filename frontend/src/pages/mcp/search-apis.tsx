import { useState, type FormEvent } from "react";
import { Trash2 } from "lucide-react";
import { changeSearchAPI, type SearchAPI, type SearchVendor } from "@/api/settings.api";
import { MaskedKey } from "@/components/list";
import { ChoiceField } from "@/components/settings-form";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { useSettingsChange } from "@/hooks/use-settings";

// SearchAPIs are the web search APIs magpie asks for models that can't
// search, as lines in web search's opened row: each with its keys,
// switched on or off, removed; then a line to add one.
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
    <div className="flex flex-col gap-1.5">
      {apis.map((a) => (
        <div key={a.vendor} className="flex min-h-7 items-center gap-2.5">
          <StatusMark status={a.off ? "off" : a.ready ? "ok" : "fail"} />
          <span className="w-32 shrink-0 truncate text-xs font-medium" title={a.name}>{a.name}</span>
          <span className="flex min-w-0 flex-1 gap-x-3 overflow-hidden">
            {a.keyList.length ? a.keyList.map((k) => <MaskedKey key={k.ref} masked={k.masked} on={!k.off} />) : <span className="truncate font-mono text-2xs text-muted-foreground">{a.url || "—"}</span>}
          </span>
          <Switch checked={!a.off} aria-label={`使用 ${a.name}`} onCheckedChange={(on) => change.mutate({ vendor: a.vendor, on })} />
          <Button variant="destructive" size="icon-sm" aria-label={`移除 ${a.name}`} title="移除" onClick={() => change.mutate({ vendor: a.vendor, remove: true })}><Trash2 /></Button>
        </div>
      ))}
      {free.length > 0 && (
        <form onSubmit={add} className="flex flex-col gap-2 sm:flex-row sm:items-center">
          <ChoiceField select label="搜索服务" value={picked?.id} onChange={setVendor} choices={free.map((v) => ({ value: v.id, label: v.name }))} className="sm:w-40" />
          {picked?.needURL && <Input className="font-mono sm:w-48" placeholder="服务地址" value={url} onChange={(e) => setURL(e.target.value)} aria-label="服务地址" autoComplete="off" spellCheck={false} />}
          <Input className="font-mono sm:flex-1" placeholder={picked?.keyOptional ? "API 密钥（可不填）" : "API 密钥"} value={key} onChange={(e) => setKey(e.target.value)} aria-label="API 密钥" autoComplete="off" spellCheck={false} />
          <Button type="submit" variant="outline" size="action">添加</Button>
        </form>
      )}
    </div>
  );
}
