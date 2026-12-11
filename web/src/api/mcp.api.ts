import { get, post } from "./client";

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

export type MCPState = { servers: MCPServer[]; path: string };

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
