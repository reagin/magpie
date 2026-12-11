import { useState, type FormEvent } from "react";
import type { MCPServer, MCPTransport } from "@/api/mcp.api";
import { SectionLabel } from "@/components/list";
import { Segmented } from "@/components/segmented";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";

// pairs are a map as lines of KEY=value, as a .env file has them
function toLines(m?: Record<string, string>) {
  return Object.entries(m ?? {}).map(([k, v]) => `${k}=${v}`).join("\n");
}

function fromLines(s: string, sep = "="): Record<string, string> | undefined {
  const out: Record<string, string> = {};
  for (const line of s.split("\n")) {
    const i = line.indexOf(sep);
    if (i <= 0) continue;
    out[line.slice(0, i).trim()] = line.slice(i + sep.length).trim();
  }
  return Object.keys(out).length ? out : undefined;
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="grid items-start gap-1.5 sm:grid-cols-[88px_1fr] sm:gap-3">
      <span className="pt-1 text-xs text-muted-foreground">{label}</span>
      <div className="min-w-0">{children}</div>
    </div>
  );
}

// MCPEditor edits a server of the router, or adds one: how it is reached,
// a command or a URL, and what it is given. The secrets show masked, and
// one left as it is stays as it was.
export function MCPEditor({ server, onSave, onCancel, onDelete }: { server?: MCPServer; onSave: (s: MCPServer) => void; onCancel: () => void; onDelete?: () => void }) {
  const [name, setName] = useState(server?.name ?? "");
  const [transport, setTransport] = useState<MCPTransport>(server?.transport ?? "stdio");
  const [command, setCommand] = useState(server?.command ?? "");
  const [args, setArgs] = useState((server?.args ?? []).join("\n"));
  const [url, setURL] = useState(server?.url ?? "");
  const [env, setEnv] = useState(toLines(server?.env));
  const [headers, setHeaders] = useState(Object.entries(server?.headers ?? {}).map(([k, v]) => `${k}: ${v}`).join("\n"));
  const [note, setNote] = useState(server?.note ?? "");
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const base = { ...server, name: name.trim(), transport, note: note.trim() || undefined };
    onSave(
      transport === "stdio"
        ? { ...base, command: command.trim(), args: args.split("\n").map((a) => a.trim()).filter(Boolean), env: fromLines(env), url: undefined, headers: undefined }
        : { ...base, url: url.trim(), headers: fromLines(headers, ":"), command: undefined, args: undefined, env: undefined },
    );
  };
  return (
    <form onSubmit={submit} className="flex flex-col gap-3">
      <SectionLabel>{server ? "编辑服务器" : "添加 MCP 服务器"}</SectionLabel>
      <Row label="名称"><Input className="font-mono" value={name} onChange={(e) => setName(e.target.value)} placeholder="字母、数字、- 和 _" autoComplete="off" spellCheck={false} autoFocus={!server} /></Row>
      <Row label="连接方式">
        <Segmented<MCPTransport> label="连接方式" value={transport} onChange={setTransport} items={[{ value: "stdio", label: "命令" }, { value: "http", label: "HTTP" }, { value: "sse", label: "SSE" }]} />
      </Row>
      {transport === "stdio" ? (
        <>
          <Row label="命令"><Input className="font-mono" value={command} onChange={(e) => setCommand(e.target.value)} placeholder="npx" autoComplete="off" spellCheck={false} /></Row>
          <Row label="参数"><Textarea className="min-h-16 font-mono" value={args} onChange={(e) => setArgs(e.target.value)} placeholder={"每行一个\n-y\n@modelcontextprotocol/server-filesystem"} spellCheck={false} /></Row>
          <Row label="环境变量"><Textarea className="min-h-12 font-mono" value={env} onChange={(e) => setEnv(e.target.value)} placeholder="KEY=value，每行一个" spellCheck={false} /></Row>
        </>
      ) : (
        <>
          <Row label="地址"><Input className="font-mono" value={url} onChange={(e) => setURL(e.target.value)} placeholder="https://mcp.example.com/mcp" autoComplete="off" spellCheck={false} /></Row>
          <Row label="请求头"><Textarea className="min-h-12 font-mono" value={headers} onChange={(e) => setHeaders(e.target.value)} placeholder="Authorization: Bearer …，每行一个" spellCheck={false} /></Row>
        </>
      )}
      <Row label="备注"><Input value={note} onChange={(e) => setNote(e.target.value)} placeholder="它是做什么用的" /></Row>
      <div className="flex items-center gap-1">
        {onDelete && <Button type="button" variant="destructive" onClick={onDelete}>删除服务器</Button>}
        <span className="flex-1" />
        <Button type="button" variant="ghost" onClick={onCancel}>取消</Button>
        <Button type="submit">保存</Button>
      </div>
    </form>
  );
}
