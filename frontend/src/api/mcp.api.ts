import { get, post } from "./client";
import { timeZone } from "./usage.api";

export type MCPTransport = "stdio" | "http" | "sse";

export type MCPServer = {
  name: string;
  transport: MCPTransport;
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  url?: string;
  headers?: Record<string, string>;
  disabledTools?: string[];
  callTimeout?: number;
  idleTimeout?: number;
  keepAlive?: boolean;
  off?: boolean;
  note?: string;
  // magpie's OAuth sign-in to a streamable HTTP server
  signIn?: { signedIn: boolean; dead?: boolean; accounts?: { id: string; label?: string; active?: boolean }[] };
};

// own: whether each of magpie's own tools that needs a model is listed
// now, by name (web_search, analyze_image, generate_image, generate_video)
export type MCPState = { servers: MCPServer[]; path: string; own: Record<string, boolean> };

export type MCPHealth = {
  state: "ok" | "auth" | "error";
  tools: number;
  toolList?: { name: string; description?: string }[];
  why?: string;
  code?: number;
  detail?: string;
  oauth?: boolean;
};

export type MCPSignIn = { id: string; server: string; url?: string; state: string; error?: string; pasteCallback?: boolean };

export const mcpKey = ["mcp"] as const;

export function getMCP(signal?: AbortSignal) {
  return get<MCPState>("mcp", undefined, signal);
}

// secrets come masked: one sent back as it came is kept as it was
export function saveMCP(server: MCPServer, from?: string) {
  const { signIn: _s, ...s } = server;
  void _s;
  return post<MCPState>("mcp/save", { server: s, from });
}

export function changeMCP(action: "remove" | "on" | "off" | "signout", name: string) {
  return post<MCPState>(`mcp/${action}`, { name });
}

// one tool of the server turned on or off in the router, alone
export function setMCPTool(name: string, tool: string, on: boolean) {
  return post<MCPState>("mcp/tool", { name, tool, on });
}

export function arrangeMCP(order: string[]) {
  return post<MCPState>("mcp/arrange", { order });
}

export function checkMCP(name: string) {
  return post<MCPHealth>("mcp/check", { name });
}

export function startMCPSignIn(name: string) {
  return post<MCPSignIn>("mcp/signin", { name });
}

export function getMCPSignIn(id: string) {
  return get<MCPSignIn>(`mcp/signin/${encodeURIComponent(id)}`);
}

export function cancelMCPSignIn(id: string) {
  return post<void>(`mcp/signin/${encodeURIComponent(id)}/cancel`);
}

export function finishMCPSignIn(id: string, url: string) {
  return post<MCPSignIn>(`mcp/signin/${encodeURIComponent(id)}/callback`, { url });
}

// MCPStats is a server's, a tool's, an agent's or a period's MCP calls:
// of them, those that failed and those whose input their tool turned
// away (the agent's to mend, not a failure); the median and 95th
// percentile of how long one took, in ms; and each a count a bucket
export type MCPStats = { calls: number; failed: number; rejected: number; p50: number; p95: number; last?: string; series: number[]; failed_series: number[]; rejected_series: number[] };
export type MCPToolActivity = MCPStats & { name: string; last_error?: string; last_error_at?: string };
export type MCPServerActivity = MCPStats & { name: string; tools: MCPToolActivity[] };
export type MCPAgentActivity = MCPStats & { agent: string };
// MCPFailure is the calls of one tool that failed with one message, or
// had their input turned away with it (rejected)
export type MCPFailure = { server: string; tool: string; error: string; rejected?: boolean; count: number; t: string; calls: { t: string; agent?: string; ms: number }[] };

// MCPActivity is the tool calls magpie saw over a period, through the
// router and its own servers: in all, by server and tool, by agent, and
// the ones that failed or were turned away, the last first
export type MCPActivity = MCPStats & {
  period: string;
  starts: string[];
  bucket: "hour" | "day";
  prev_calls: number;
  prev_failed: number;
  servers: MCPServerActivity[];
  agents: MCPAgentActivity[];
  failures: MCPFailure[];
};

export type MCPPeriod = "24h" | "7d" | "30d";

export function getMCPActivity(period: MCPPeriod, signal?: AbortSignal) {
  return get<MCPActivity>("usage/mcp", { period, tz: timeZone }, signal);
}
