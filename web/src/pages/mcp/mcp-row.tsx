import { useEffect, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Globe, Terminal } from "lucide-react";
import { toast } from "sonner";
import { cancelMCPSignIn, checkMCP, startMCPSignIn, type MCPHealth, type MCPServer, type MCPSignIn } from "@/api/mcp.api";
import { ListRow, RowEditor, SectionLabel, Tag } from "@/components/list";
import type { Handle } from "@/components/sortable-list";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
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

// where it is reached: the command it runs, or its address
function sub(s: MCPServer): string {
  const where = s.transport === "stdio" ? [s.command, ...(s.args ?? [])].join(" ") : (s.url ?? "");
  return s.note ? `${s.note} · ${where}` : where;
}

type Props = {
  server: MCPServer;
  handle?: Handle;
  open: boolean;
  onOpen: () => void;
  onToggle: (on: boolean) => void;
  onSave: (s: MCPServer) => void;
  onDelete: () => void;
  onSignOut: () => void;
};

// MCPRow is a server of the router: what checking it found, its switch,
// and its editor in place while open.
export function MCPRow({ server: s, handle, open, onOpen, onToggle, onSave, onDelete, onSignOut }: Props) {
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
  const Icon = s.transport === "stdio" ? Terminal : Globe;
  const icon = <span className="flex size-[22px] items-center justify-center text-muted-foreground"><Icon className="size-4" /></span>;
  return (
    <div>
      <ListRow
        icon={handle ? handle(icon) : icon}
        name={<span className={s.off ? "text-muted-foreground" : ""}>{s.name}</span>}
        nameAside={<Tag>{s.transport === "stdio" ? "命令" : s.transport.toUpperCase()}</Tag>}
        sub={<span className="font-mono">{sub(s)}</span>}
        open={open}
        onOpen={onOpen}
        end={
          <>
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
          {health?.toolList && health.toolList.length > 0 && (
            <div className="flex flex-col gap-1.5">
              <SectionLabel>工具</SectionLabel>
              <div className="max-h-56 divide-y divide-hairline overflow-y-auto rounded-lg border bg-card">
                {health.toolList.map((t) => (
                  <div key={t.name} className="flex min-h-8 items-baseline gap-3 px-3 py-1.5">
                    <span className="shrink-0 font-mono text-2xs">{t.name}</span>
                    <span className="min-w-0 truncate text-sub text-muted-foreground" title={t.description}>{t.description}</span>
                  </div>
                ))}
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
