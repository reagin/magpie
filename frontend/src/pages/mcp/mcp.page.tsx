import { useMemo, useState } from "react";
import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Plug, Plus, Search } from "lucide-react";
import { toast } from "sonner";
import { arrangeMCP, changeMCP, getMCPActivity, mcpKey, saveMCP, setMCPTool, type MCPPeriod, type MCPServer } from "@/api/mcp.api";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { CopyButton } from "@/components/copy-button";
import { List, ListSkeleton, RowEditor } from "@/components/list";
import { Page } from "@/components/page";
import { PickBar, PickRow } from "@/components/pick-bar";
import { RegionEmpty, RegionError } from "@/components/region-state";
import { SortableList, type Handle } from "@/components/sortable-list";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useArrive } from "@/hooks/use-arrive";
import { usePicking } from "@/hooks/use-picking";
import { useSettings } from "@/hooks/use-settings";
import { gatewayURL } from "@/utils/gateway-url";
import { runEach } from "@/utils/run-each";
import { cn } from "cn";
import { BuiltinTools } from "./builtin-tools";
import { MCPActivityCard, mcpPeriods } from "./mcp-activity";
import { MCPEditor } from "./mcp-editor";
import { MCPRow, ServerIcon, serverSub } from "./mcp-row";
import { useMCP, useMCPChange } from "./use-mcp";

// the router's own address, the one agents are given
function RouterCard({ path }: { path: string }) {
  const s = useSettings();
  const base = gatewayURL(s.data?.gateway);
  const url = base ? `${base}${path}` : "";
  return (
    <List>
      <div className="flex min-h-14 items-center gap-3 py-2.5 pr-3 pl-3.5">
        <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-pill text-text-secondary"><Plug className="size-4" /></span>
        <div className="min-w-0 flex-1">
          <div className="text-sm font-medium">MCP router</div>
          <div className="mt-px truncate text-sub text-muted-foreground">用网关密钥连接，即可使用内置工具和所有服务器的工具</div>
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

// MCPPage is the MCP router: its address, magpie's own tools it gives
// with the model each runs on, its servers under their own bar (adding
// one, its editor in the list's place; picking some to delete; finding
// one), each with its calls, put in order, checked, signed in to, edited
// and its tools turned on or off, and last how its tool calls went over
// a period, so the card's height, whatever the period holds, moves
// nothing above it.
export function MCPPage() {
  const q = useMCP();
  const [period, setPeriod] = useState<MCPPeriod>("7d");
  // a period switched to keeps the last one's figures until its own come
  const act = useQuery({ queryKey: ["mcp", "activity", period], queryFn: ({ signal }) => getMCPActivity(period, signal), refetchInterval: 15_000, placeholderData: keepPreviousData });
  const periodName = mcpPeriods.find((p) => p.value === period)?.label ?? "";
  const [openName, setOpenName] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<MCPServer | null>(null);
  const [query, setQuery] = useState("");
  const [removingPicked, setRemovingPicked] = useState(false);
  const qc = useQueryClient();
  const save = useMCPChange<{ server: MCPServer; from?: string }>("保存 MCP 服务器失败", ({ server, from }) => saveMCP(server, from));
  const change = useMCPChange<{ action: "remove" | "on" | "off" | "signout"; name: string }>("修改 MCP 服务器失败", ({ action, name }) => changeMCP(action, name));
  const arrange = useMCPChange<string[]>("调整顺序失败", arrangeMCP);
  // a tool turned on or off is that one change on the server, so two
  // switched at once both hold; the list is read again after, the last
  // read winning, where an answer coming late would put back what it held
  const switchTool = useMutation({
    mutationFn: ({ name, tool, on }: { name: string; tool: string; on: boolean }) => setMCPTool(name, tool, on),
    onSettled: () => qc.invalidateQueries({ queryKey: mcpKey }),
    onError: (e, { tool, on }) => toast.error(`${on ? "开启" : "关闭"} ${tool} 失败`, { description: e.message }),
  });

  const servers = q.data?.servers ?? [];
  const byName = useMemo(() => new Map(servers.map((s) => [s.name, s])), [servers]);
  const names = useMemo(() => servers.map((s) => s.name), [servers]);
  const arrive = useArrive(q.isSuccess ? names : null);
  const needle = query.trim().toLowerCase();
  const filtered = needle ? servers.filter((s) => `${s.name} ${serverSub(s)}`.toLowerCase().includes(needle)) : null;
  const shown = (filtered ?? servers).map((s) => s.name);
  // Select: the servers picked to delete together
  const { picked, pick, pickRow, start: startPicking, end: endPicking, keep } = usePicking(shown, removingPicked);
  const pickedList = picked ? servers.filter((s) => picked.has(s.name)) : [];
  const removePicked = async () => {
    const gone = pickedList;
    setRemovingPicked(false);
    const failed = await runEach(gone.map((s) => s.name), (name) => changeMCP("remove", name));
    await qc.invalidateQueries({ queryKey: mcpKey });
    const removed = gone.filter((s) => !failed.some((f) => f.id === s.name));
    const ok = removed.length === 1 ? `已删除 ${removed[0].name}` : `已删除 ${removed.length} 个 MCP 服务器`;
    if (!failed.length) {
      endPicking();
      toast.success(ok);
      return;
    }
    keep(failed.map((f) => f.id));
    const first = `${failed[0].id} 未能删除：${failed[0].error}`;
    if (removed.length) toast.warning(ok, { description: first });
    else toast.error("删除 MCP 服务器失败", { description: first });
  };
  const openAdding = () => {
    endPicking();
    setAdding(true);
  };

  const row = (s: MCPServer, handle?: Handle) => picked ? (
    <PickRow
      icon={<ServerIcon s={s} />}
      name={s.name}
      sub={<span className="font-mono">{serverSub(s)}</span>}
      picked={picked.has(s.name)}
      onPick={(range) => pickRow(s.name, range)}
    />
  ) : (
    <MCPRow
      server={s}
      handle={handle}
      activity={act.data?.servers.find((x) => x.name === s.name)}
      period={periodName}
      onTool={(tool, on) => switchTool.mutateAsync({ name: s.name, tool, on })}
      open={openName === s.name}
      onOpen={() => setOpenName((o) => (o === s.name ? null : s.name))}
      onToggle={(on) => change.mutate({ action: on ? "on" : "off", name: s.name })}
      onSave={(next) => save.mutate({ server: next, from: s.name }, { onSuccess: () => { toast.success(`已保存 ${next.name}`); setOpenName(null); } })}
      onDelete={() => setRemoving(s)}
      onSignOut={() => change.mutate({ action: "signout", name: s.name })}
    />
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <Page>
        {q.isPending ? (
          <ListSkeleton rows={3} />
        ) : q.isError ? (
          <RegionError title="读取 MCP 服务器失败" error={q.error} />
        ) : (
          <>
            <RouterCard path={q.data.path} />
            <BuiltinTools own={q.data.own ?? {}} />
            {/* the servers: their heading and bar, then their list */}
            <section className="flex flex-col gap-1.5">
              {/* the servers' own bar, on their heading: adding, Select
                  and last the search at its end, as the keys' bar ends;
                  while the editor takes the list's place (adding) only the
                  heading is left, and picking takes the heading's and
                  adding's place, Done where Select was */}
              <div className="flex min-h-8 items-center gap-1 px-0.5">
                {/* a phone gives the search what the heading and its actions
                    leave, the picking bar half */}
                <div className={cn("flex min-w-0 flex-1 items-center gap-1", !picked && "max-sm:flex-none")}>
                  {picked ? (
                    <PickBar shown={shown} picked={picked} noun=" MCP 服务器" action="删除" onPick={pick} onAct={() => setRemovingPicked(true)} onDone={endPicking} />
                  ) : (
                    <>
                      <span className="mr-1 shrink-0 text-2xs font-semibold tracking-[.05em] whitespace-nowrap text-muted-foreground">MCP 服务器</span>
                      <span className="flex-1" />
                      {!adding && <Button variant="ghost" aria-label="添加 MCP 服务器" onClick={openAdding}><Plus />添加</Button>}
                      {servers.length > 0 && !adding && <Button variant="ghost" title="勾选 MCP 服务器，一起删除" onClick={startPicking}>选择</Button>}
                    </>
                  )}
                </div>
                {servers.length > 0 && !adding && <Input className="w-[220px] max-sm:w-auto max-sm:flex-1" placeholder="查找 MCP 服务器" value={query} onChange={(e) => setQuery(e.target.value)} aria-label="查找 MCP 服务器" />}
              </div>
              {/* the new server's editor takes the list's place until it is
                  saved or cancelled */}
              {adding ? (
                <List>
                  <RowEditor>
                    <MCPEditor
                      onSave={(s) => save.mutate({ server: s }, { onSuccess: () => { toast.success(`已添加 ${s.name}`); setAdding(false); } })}
                      onCancel={() => setAdding(false)}
                    />
                  </RowEditor>
                </List>
              ) : servers.length === 0 ? (
                <List><RegionEmpty icon={Plug} title="还没有 MCP 服务器" /></List>
              ) : filtered && !filtered.length ? (
                <List><RegionEmpty icon={Search} title="没有匹配的 MCP 服务器" /></List>
              ) : filtered || picked ? (
                <List>{(filtered ?? servers).map((s) => <div key={s.name}>{row(s)}</div>)}</List>
              ) : (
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
              )}
            </section>
            <MCPActivityCard a={act.data} error={act.isError ? act.error : undefined} period={period} onPeriod={setPeriod} />
          </>
        )}
      </Page>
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
      <ConfirmDialog
        open={removingPicked}
        onOpenChange={setRemovingPicked}
        title={pickedList.length === 1 ? `删除 ${pickedList[0].name}？` : `删除 ${pickedList.length} 个 MCP 服务器？`}
        description={`${pickedList.length === 1 ? "它的" : "它们的"}工具会从 MCP router 中移除，magpie 对${pickedList.length === 1 ? "它" : "它们"}的登录也一并忘记。\n${pickedList.map((s) => s.name).join("、")}`}
        action="删除"
        onConfirm={removePicked}
      />
    </div>
  );
}
