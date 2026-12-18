import { useEffect, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Globe, Terminal } from "lucide-react";
import { toast } from "sonner";
import { cancelMCPSignIn, checkMCP, startMCPSignIn, type MCPHealth, type MCPServer, type MCPServerActivity, type MCPSignIn } from "@/api/mcp.api";
import { ListRow, RowEditor, SectionLabel, Tag } from "@/components/list";
import { Sparkline } from "@/components/sparkline";
import type { Handle } from "@/components/sortable-list";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { cn } from "cn";
import { formatInt, formatMs, formatPct } from "@/utils/format";
import { MCPEditor } from "./mcp-editor";
import { MCPSignInPanel } from "./mcp-sign-in";

const why: Record<string, string> = {
  notfound: "找不到命令",
  start: "无法启动",
  exited: "启动后退出",
  timeout: "没有响应",
  http: "HTTP 错误",
  refused: "拒绝连接",
  unreachable: "无法连接",
  protocol: "协议不匹配",
  novar: "缺少环境变量",
  version: "只支持无初始化的协议版本",
};

function healthText(h: MCPHealth): string {
  if (h.state === "ok") return `${h.tools} 个工具`;
  if (h.state === "auth") return h.oauth ? "需要登录" : "需要密钥";
  return why[h.why ?? ""] ?? "出错";
}

// where it is reached: the command it runs, or its address, after its note
export function serverSub(s: MCPServer): string {
  const where = s.transport === "stdio" ? [s.command, ...(s.args ?? [])].join(" ") : (s.url ?? "");
  return s.note ? `${s.note} · ${where}` : where;
}

// ServerIcon is how it is reached: a command or an address
export function ServerIcon({ s }: { s: MCPServer }) {
  const Icon = s.transport === "stdio" ? Terminal : Globe;
  return <span className="flex size-[22px] items-center justify-center text-muted-foreground"><Icon className="size-4" /></span>;
}

type Props = {
  server: MCPServer;
  handle?: Handle;
  // its calls over the page's period, where magpie saw any
  activity?: MCPServerActivity;
  period: string;
  open: boolean;
  onOpen: () => void;
  onToggle: (on: boolean) => void;
  onSave: (s: MCPServer) => void;
  onDelete: () => void;
  onSignOut: () => void;
  // onTool turns one of its tools on or off in the router
  onTool: (tool: string, on: boolean) => Promise<unknown>;
};

// MCPRow is a server of the router: its calls over the period as a line
// and a count, what checking it found, its switch, and, open, its tools
// each with its calls and a switch, then its editor.
export function MCPRow({ server: s, handle, activity: act, period, open, onOpen, onToggle, onSave, onDelete, onSignOut, onTool }: Props) {
  const [health, setHealth] = useState<MCPHealth | null>(null);
  const [signIn, setSignIn] = useState<MCPSignIn | null>(null);
  const check = useMutation({ mutationFn: () => checkMCP(s.name), onSuccess: setHealth, onError: (e) => toast.error(`检查 ${s.name} 失败`, { description: e.message }) });
  // the sign-in waiting on the browser: a new one, or the row going away, gives it up
  const waiting = useRef<string | undefined>(undefined);
  const giveUp = () => {
    if (waiting.current) cancelMCPSignIn(waiting.current).catch(() => {});
    waiting.current = undefined;
  };
  // nothing waits when this mounts, so React's development remount cancels nothing
  useEffect(() => () => giveUp(), []); // eslint-disable-line react-hooks/exhaustive-deps
  const start = useMutation({
    mutationFn: () => startMCPSignIn(s.name),
    onSuccess: (st) => {
      giveUp();
      waiting.current = st.id;
      setSignIn(st);
    },
    onError: (e) => toast.error("无法开始登录", { description: e.message }),
  });
  // the tools switched and not yet saved: each shows as switched until
  // the server's list agrees, or its save fails
  const [switching, setSwitching] = useState<Record<string, boolean>>({});
  const savedOff = s.disabledTools ?? [];
  useEffect(() => {
    setSwitching((p) => {
      const left = Object.entries(p).filter(([t, on]) => savedOff.includes(t) === on);
      return left.length === Object.keys(p).length ? p : Object.fromEntries(left);
    });
  }, [savedOff.join("\n")]); // eslint-disable-line react-hooks/exhaustive-deps
  const switchTool = (tool: string, on: boolean) => {
    setSwitching((p) => ({ ...p, [tool]: on }));
    onTool(tool, on).catch(() =>
      setSwitching((p) => {
        const { [tool]: _, ...rest } = p;
        void _;
        return rest;
      }),
    );
  };
  // its tools: those checking listed, else those called or turned off,
  // each turned off kept so it can be turned back on
  const off = new Set(savedOff);
  for (const [t, on] of Object.entries(switching)) {
    if (on) off.delete(t);
    else off.add(t);
  }
  const listed = health?.toolList ?? act?.tools.map((t) => ({ name: t.name, description: undefined as string | undefined })) ?? [];
  const tools = [...listed, ...[...off].filter((n) => !listed.some((t) => t.name === n)).map((name) => ({ name, description: undefined as string | undefined }))];
  const icon = <ServerIcon s={s} />;
  return (
    <div>
      <ListRow
        icon={handle ? handle(icon) : icon}
        name={<span className={s.off ? "text-muted-foreground" : ""}>{s.name}</span>}
        nameAside={<Tag>{s.transport === "stdio" ? "命令" : s.transport.toUpperCase()}</Tag>}
        sub={<span className="font-mono">{serverSub(s)}</span>}
        open={open}
        onOpen={onOpen}
        end={
          <>
            {act && act.calls > 0 && (
              <>
                <Sparkline values={act.series} className="max-md:hidden" label={`${period}内 ${formatInt(act.calls)} 次调用`} title={`${period}内 ${formatInt(act.calls)} 次调用 · 中位 ${formatMs(act.p50)}`} />
                <span className="w-24 text-right text-xs text-muted-foreground tabular-nums max-md:hidden">
                  {formatInt(act.calls)} 次{act.failed ? <span className="text-destructive"> · 失败 {formatPct(act.failed / act.calls)}</span> : null}
                </span>
              </>
            )}
            {health && (
              <span className="flex items-center gap-1.5 text-xs text-muted-foreground" title={health.detail}>
                <StatusMark status={health.state === "ok" ? "ok" : health.state === "auth" ? "warn" : "fail"} />
                {healthText(health)}
              </span>
            )}
            {s.signIn?.signedIn && <span className="text-xs text-muted-foreground">{s.signIn.dead ? "登录已失效" : "已登录"}</span>}
            <Button variant="ghost" onClick={() => !check.isPending && check.mutate()}>{check.isPending ? "检查中…" : "检查"}</Button>
            <Switch checked={!s.off} aria-label={`使用 ${s.name}`} onCheckedChange={onToggle} />
          </>
        }
      />
      {open && (
        <RowEditor className="border-t border-hairline">
          {s.transport === "http" && (
            <div className="flex flex-col gap-2">
              <SectionLabel
                aside={
                  <span className="flex gap-1">
                    <Button variant="ghost" onClick={() => !start.isPending && start.mutate()}>{s.signIn?.signedIn ? "重新登录" : "登录"}</Button>
                    {s.signIn?.signedIn && <Button variant="destructive" onClick={onSignOut}>退出登录</Button>}
                  </span>
                }
              >
                OAuth 登录
              </SectionLabel>
              {signIn && <MCPSignInPanel key={signIn.id} start={signIn} onDone={() => { waiting.current = undefined; setSignIn(null); }} />}
            </div>
          )}
          {tools.length > 0 && (
            <div className="flex flex-col gap-1.5">
              <SectionLabel aside={!health && <span className="text-2xs text-text-faint">检查后列出全部工具</span>}>工具{off.size ? ` · 关闭 ${off.size} 个` : ""}</SectionLabel>
              <div className="max-h-56 divide-y divide-hairline overflow-y-auto rounded-lg border bg-card">
                {tools.map((t) => {
                  const calls = act?.tools.find((x) => x.name === t.name);
                  return (
                    <div key={t.name} className="flex min-h-9 items-center gap-3 py-1 pr-2 pl-3">
                      <span className={cn("shrink-0 font-mono text-2xs", off.has(t.name) && "text-muted-foreground line-through decoration-text-faint")}>{t.name}</span>
                      <span className="min-w-0 flex-1 truncate text-sub text-muted-foreground" title={t.description}>{t.description}</span>
                      {calls && calls.calls > 0 && (
                        <span className="shrink-0 text-2xs text-muted-foreground tabular-nums" title={calls.last_error ? `最近的错误：${calls.last_error}` : undefined}>
                          {formatInt(calls.calls)} 次{calls.failed ? <span className="text-destructive"> · {formatInt(calls.failed)} 失败</span> : null}{calls.rejected ? <span className="text-warning"> · {formatInt(calls.rejected)} 被拒</span> : null}
                        </span>
                      )}
                      <Switch
                        checked={!off.has(t.name)}
                        aria-label={`在 router 中提供 ${t.name}`}
                        onCheckedChange={(on) => switchTool(t.name, on)}
                      />
                    </div>
                  );
                })}
              </div>
            </div>
          )}
          {health?.state === "error" && health.detail && <p className="text-xs text-destructive select-text">{health.detail}</p>}
          <MCPEditor server={s} onSave={onSave} onCancel={onOpen} onDelete={onDelete} />
        </RowEditor>
      )}
    </div>
  );
}
