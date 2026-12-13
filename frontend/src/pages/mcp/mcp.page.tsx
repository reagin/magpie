import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Plug, Plus } from "lucide-react";
import { toast } from "sonner";
import { arrangeMCP, changeMCP, getMCPActivity, saveMCP, type MCPPeriod, type MCPServer } from "@/api/mcp.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { CopyButton } from "@/components/copy-button";
import { List, ListSkeleton, RowEditor } from "@/components/list";
import { RegionEmpty, RegionError } from "@/components/region-state";
import { SortableList, type Handle } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { useArrive } from "@/hooks/use-arrive";
import { useSettings } from "@/hooks/use-settings";
import { MCPActivityCard, MCPFailures, mcpPeriods } from "./mcp-activity";
import { MCPEditor } from "./mcp-editor";
import { MCPRow } from "./mcp-row";
import { useMCP, useMCPChange } from "./use-mcp";

// the router's own address, the one agents are given
function RouterCard({ path }: { path: string }) {
  const s = useSettings();
  const url = s.data ? `${s.data.gateway}${path}` : "";
  return (
    <List>
      <div className="flex min-h-14 items-center gap-3 py-2.5 pr-3 pl-3.5">
        <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-pill text-text-secondary"><Plug className="size-4" /></span>
        <div className="min-w-0 flex-1">
          <div className="text-sm font-medium">MCP router</div>
          <div className="mt-px truncate text-sub text-muted-foreground">客户端用网关密钥连接这个地址，就能使用下面所有服务器的工具</div>
        </div>
      </div>
      <div className="flex min-h-10 items-center gap-2 px-3.5 py-1.5">
        <span className="w-12 shrink-0 text-xs text-muted-foreground">地址</span>
        <span className="min-w-0 flex-1 truncate font-mono text-xs select-text">{url || "—"}</span>
        {url && (
          <CopyButton text={url} label="复制地址" />
        )}
      </div>
    </List>
  );
}

// MCPPage is the MCP router: its address, how its tool calls went over a
// period and which failed, then its servers, each with its calls, put in
// order, checked, signed in to, edited and its tools turned on or off.
export function MCPPage() {
  const q = useMCP();
  const [period, setPeriod] = useState<MCPPeriod>("7d");
  const act = useQuery({ queryKey: ["mcp", "activity", period], queryFn: ({ signal }) => getMCPActivity(period, signal), refetchInterval: 15_000 });
  const periodName = mcpPeriods.find((p) => p.value === period)?.label ?? "";
  const [openName, setOpenName] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<MCPServer | null>(null);
  const save = useMCPChange<{ server: MCPServer; from?: string }>("保存 MCP 服务器失败", ({ server, from }) => saveMCP(server, from));
  const change = useMCPChange<{ action: "remove" | "on" | "off" | "signout"; name: string }>("修改 MCP 服务器失败", ({ action, name }) => changeMCP(action, name));
  const arrange = useMCPChange<string[]>("调整顺序失败", arrangeMCP);

  const servers = q.data?.servers ?? [];
  const byName = useMemo(() => new Map(servers.map((s) => [s.name, s])), [servers]);
  const names = useMemo(() => servers.map((s) => s.name), [servers]);
  const arrive = useArrive(q.isSuccess ? names : null);

  const row = (s: MCPServer, handle?: Handle) => (
    <MCPRow
      server={s}
      handle={handle}
      activity={act.data?.servers.find((x) => x.name === s.name)}
      period={periodName}
      onTools={(disabled) => save.mutate({ server: { ...s, disabledTools: disabled }, from: s.name })}
      open={openName === s.name}
      onOpen={() => setOpenName((o) => (o === s.name ? null : s.name))}
      onToggle={(on) => change.mutate({ action: on ? "on" : "off", name: s.name })}
      onSave={(next) => save.mutate({ server: next, from: s.name }, { onSuccess: () => { toast.success(`已保存 ${next.name}`); setOpenName(null); } })}
      onDelete={() => setRemoving(s)}
      onSignOut={() => change.mutate({ action: "signout", name: s.name })}
    />
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-4 pt-1 pb-4 *:shrink-0">
      {q.isPending ? (
        <ListSkeleton rows={3} />
      ) : q.isError ? (
        <RegionError title="读取 MCP 服务器失败" error={q.error} />
      ) : (
        <>
          <RouterCard path={q.data.path} />
          {act.data && act.data.calls + act.data.prev_calls > 0 && (
            <>
              <MCPActivityCard a={act.data} period={period} onPeriod={setPeriod} />
              <MCPFailures failures={act.data.failures} />
            </>
          )}
          <div className="pt-1" />
          {servers.length === 0 && !adding ? (
            <List><RegionEmpty icon={Plug} title="还没有 MCP 服务器" className="py-10" /></List>
          ) : (
            servers.length > 0 && (
              <SortableList
                className="divide-y divide-hairline overflow-hidden rounded-card border bg-card"
                ids={names}
                arrive={arrive}
                itemLabel={(n) => n}
                onReorder={(order) => arrange.mutate(order)}
                renderItem={(n, handle) => {
                  const s = byName.get(n);
                  return s ? row(s, handle) : null;
                }}
              />
            )
          )}
          {adding ? (
            <List>
              <RowEditor>
                <MCPEditor
                  onSave={(s) => save.mutate({ server: s }, { onSuccess: () => { toast.success(`已添加 ${s.name}`); setAdding(false); } })}
                  onCancel={() => setAdding(false)}
                />
              </RowEditor>
            </List>
          ) : (
            <div><Button variant="ghost" onClick={() => setAdding(true)}><Plus />添加 MCP 服务器</Button></div>
          )}
        </>
      )}
      <ConfirmDialog
        open={!!removing}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={`删除 ${removing?.name ?? ""}？`}
        description="它的工具会从 MCP router 中移除，magpie 对它的登录也一并忘记。"
        action="删除"
        onConfirm={() => {
          if (removing) change.mutate({ action: "remove", name: removing.name }, { onSuccess: () => setOpenName(null) });
          setRemoving(null);
        }}
      />
    </div>
  );
}
