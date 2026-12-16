// The admin API's client: magpie serves it under /admin/api/ to a
// signed-in session (internal/admin). A change is a POST with a JSON body,
// which the server requires of every request that isn't a read.

export class ApiError extends Error {
  readonly status: number;
  readonly code?: string;
  // body is the answer as the server wrote it, for an endpoint whose
  // failure says more than its message
  readonly body?: unknown;

  constructor(status: number, message: string, code?: string, body?: unknown) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.body = body;
  }
}

const base = "/admin/api/";

type Query = Record<string, string | number | boolean | undefined>;

function url(path: string, query?: Query) {
  const u = new URL(base + path, window.location.origin);
  for (const [k, v] of Object.entries(query ?? {})) {
    if (v !== undefined && v !== "") u.searchParams.set(k, String(v));
  }
  return u.pathname + u.search;
}

async function send<T>(path: string, init: RequestInit, query?: Query): Promise<T> {
  return (await request<T>(path, init, query)).body;
}

// request is send with the answer's headers, which say more for some
// endpoints than their body does
async function request<T>(path: string, init: RequestInit, query?: Query): Promise<{ body: T; headers: Headers }> {
  const res = await fetch(url(path, query), { credentials: "same-origin", ...init });
  const type = res.headers.get("Content-Type") ?? "";
  const body: unknown = type.includes("application/json") ? await res.json().catch(() => null) : await res.text();
  if (!res.ok) {
    const obj = (typeof body === "object" && body) || {};
    const message =
      ("error" in obj && typeof obj.error === "string" && obj.error) ||
      (typeof body === "string" && body.trim()) ||
      res.statusText;
    const code = "code" in obj && typeof obj.code === "string" ? obj.code : undefined;
    throw new ApiError(res.status, message, code, body);
  }
  return { body: body as T, headers: res.headers };
}

export function get<T>(path: string, query?: Query, signal?: AbortSignal): Promise<T> {
  return send<T>(path, { method: "GET", signal }, query);
}

// getWithHeaders is get with the answer's headers
export function getWithHeaders<T>(path: string, query?: Query, signal?: AbortSignal): Promise<{ body: T; headers: Headers }> {
  return request<T>(path, { method: "GET", signal }, query);
}

export function post<T>(path: string, body: unknown = {}, query?: Query): Promise<T> {
  return send<T>(
    path,
    { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) },
    query,
  );
}
