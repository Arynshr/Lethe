import type { Session } from "./types";

const KEY = "lethe.session"; // sessionStorage only (SEC-UI-02)

export class ApiError extends Error {
  constructor(public code: string, message: string, public requestId?: string, public status = 0) { super(message); }
}

export function getSession(): Session | null {
  try {
    const raw = sessionStorage.getItem(KEY);
    if (!raw) return null;
    const s = JSON.parse(raw) as Session;
    if (Date.parse(s.expires_at) > Date.now()) return s;
    clearSession();
    return null;
  } catch { return null; }
}
export function setSession(s: Session): void { sessionStorage.setItem(KEY, JSON.stringify(s)); window.dispatchEvent(new Event("lethe:session")); }
export function clearSession(): void { sessionStorage.removeItem(KEY); window.dispatchEvent(new Event("lethe:session")); }

interface Opts { body?: unknown; idempotent?: boolean }

/** The single network entry point: attaches the JWT, maps the error envelope, clears the session on 401. */
export async function request<T>(method: string, path: string, opts: Opts = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  const s = getSession();
  if (s) headers.Authorization = `Bearer ${s.token}`;
  if (opts.body !== undefined) headers["Content-Type"] = "application/json";
  if (opts.idempotent) headers["Idempotency-Key"] = crypto.randomUUID();
  let res: Response;
  try {
    res = await fetch(path, { method, headers, body: opts.body === undefined ? undefined : JSON.stringify(opts.body), redirect: "error",
      credentials: "omit",
      signal: AbortSignal.timeout(30_000) });
  } catch { throw new ApiError("network_error", "Cannot reach the control plane"); }
  if (res.status === 204) return undefined as T;
  let data: unknown = null;
  try { data = await res.json(); } catch { /* non-JSON error body: safe fallback below */ }
  if (!res.ok) {
    const e = (data ?? {}) as { code?: unknown; message?: unknown; request_id?: unknown };
    if (res.status === 401 && s) clearSession();
    throw new ApiError(
      typeof e.code === "string" ? e.code : "error",
      typeof e.message === "string" ? e.message : `Request failed (${res.status})`,
      typeof e.request_id === "string" ? e.request_id : undefined, res.status);
  }
  return data as T;
}
