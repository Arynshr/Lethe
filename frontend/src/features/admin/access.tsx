import { useState } from "react";
import { api } from "../../api/endpoints";
import { ApiError } from "../../api/client";
import type { Session } from "../../api/types";
import { Btn, Confirm, Empty, ErrorNote, Field, PageHead, Status, Table } from "../../components/ui";
import { when } from "../../lib/format";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

const ROLES = ["viewer", "operator", "admin"] as const;
const MIN_PASSWORD = 12; // UX hint only; the server enforces 12 to 128 characters (SEC-AUTH-01)

/**
 * A secret the server shows exactly once. It lives only in this component's state: never in storage, a URL, the
 * console or an error message, and it is dropped on dismiss and on unmount (ADR-0017). Copy it manually from the box.
 */
function OneTimeToken({ label, token, onDismiss }: { label: string; token: string; onDismiss: () => void }) {
  return (
    <div className="card" role="alert" aria-label={`${label} (shown once)`}>
      <h3>{label}</h3>
      <p className="hint">This token is shown once and cannot be retrieved later. Store it in the worker's environment now.</p>
      <input className="input mono" readOnly value={token} aria-label="Worker token" autoComplete="off" spellCheck={false}
        onFocus={(e) => e.currentTarget.select()} />
      <div className="row"><Btn kind="primary" onClick={onDismiss}>I have stored it</Btn></div>
    </div>
  );
}

function Workers() {
  const [pages, setPages] = useState([""]);
  const cursor = pages[pages.length - 1];
  const q = useQuery(() => api.workers(cursor), [cursor]);
  const [name, setName] = useState("");
  const [backend, setBackend] = useState("local");
  const [error, setError] = useState<ApiError | null>(null);
  const [secret, setSecret] = useState<{ label: string; token: string } | null>(null);
  const fail = (e: unknown) => setError(e instanceof ApiError ? e : new ApiError("error", "Request failed"));

  const create = async () => {
    setError(null);
    try { const r = await api.createWorker({ name, backend_type: backend }); setName(""); setSecret({ label: "New worker token", token: r.token }); q.reload(); } catch (e) { fail(e); }
  };
  const rotate = async (id: string) => {
    setError(null);
    try { const r = await api.rotateWorker(id); setSecret({ label: "Rotated worker token", token: r.token }); q.reload(); } catch (e) { fail(e); }
  };
  const revoke = async (id: string) => {
    setError(null);
    try { await api.revokeWorker(id); q.reload(); } catch (e) { fail(e); }
  };
  const rows = q.data?.items ?? [];
  return (
    <div className="card">
      <h2>Workers</h2>
      <p className="hint">Rotating or revoking takes effect immediately: the running worker is rejected on its next call. Reported hardware is a routing hint, never a grant.</p>
      <ErrorNote error={q.error} /><ErrorNote error={error} />
      {secret && <OneTimeToken label={secret.label} token={secret.token} onDismiss={() => setSecret(null)} />}
      <div className="row">
        <Field label="Name"><input className="input" value={name} maxLength={64} onChange={(e) => setName(e.target.value)} /></Field>
        <Field label="Backend"><select className="select" value={backend} onChange={(e) => setBackend(e.target.value)}><option value="local">local (CPU)</option><option value="remote">remote</option></select></Field>
        <Btn kind="primary" disabled={!name.trim()} onClick={() => void create()}>Create worker</Btn>
      </div>
      {rows.length === 0 && !q.loading ? <Empty>No workers.</Empty> : (
        <Table head={["Name", "Backend", "Reported hardware", "Last seen", "State", ""]}>
          {rows.map((w) => (
            <tr key={w.id}>
              <td>{w.name}</td><td className="mono">{w.backend_type}</td>
              <td className="muted">{w.cuda_available ? `${w.gpu_count} GPU${w.total_vram_mb ? `, ${w.total_vram_mb} MB` : ""}` : "CPU"}</td>
              <td className="muted">{w.last_seen_at ? when(w.last_seen_at) : "never"}</td>
              <td><Status value={w.revoked ? "disabled" : "enabled"} /></td>
              <td>{!w.revoked && <span className="row"><Confirm onConfirm={() => void rotate(w.id)}>Rotate token</Confirm><Confirm kind="danger" onConfirm={() => void revoke(w.id)}>Revoke</Confirm></span>}</td>
            </tr>
          ))}
        </Table>
      )}
      <div className="row"><Btn disabled={pages.length === 1} onClick={() => setPages((p) => p.slice(0, -1))}>Previous workers</Btn>
        <Btn disabled={!q.data?.next_cursor} onClick={() => setPages((p) => [...p, q.data?.next_cursor ?? ""])}>Next workers</Btn></div>
    </div>
  );
}

function Users() {
  const [pages, setPages] = useState([""]);
  const cursor = pages[pages.length - 1];
  const q = useQuery(() => api.users(cursor), [cursor]);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [role, setRole] = useState<(typeof ROLES)[number]>("viewer");
  const [error, setError] = useState<ApiError | null>(null);
  const [done, setDone] = useState("");

  const create = async () => {
    setError(null); setDone("");
    const body = { email, password, role };
    setPassword(""); // cleared before the request: it is never kept, whatever the outcome
    try { await api.createUser(body); setEmail(""); setDone("User created. Share the password through a separate secure channel."); q.reload(); }
    catch (e) { setError(e instanceof ApiError ? e : new ApiError("error", "Request failed")); }
  };
  const rows = q.data?.items ?? [];
  return (
    <div className="card">
      <h2>Users</h2>
      <p className="hint">Role changes, disabling and password resets have no API yet, so they are not offered here.</p>
      <ErrorNote error={q.error} /><ErrorNote error={error} />
      {done && <p className="hint" role="status">{done}</p>}
      <div className="row">
        <Field label="Email"><input className="input" type="email" autoComplete="off" value={email} onChange={(e) => setEmail(e.target.value)} /></Field>
        <Field label="Initial password" hint={`At least ${MIN_PASSWORD} characters`}><input className="input" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} /></Field>
        <Field label="Role"><select className="select" value={role} onChange={(e) => setRole(e.target.value as (typeof ROLES)[number])}>{ROLES.map((r) => <option key={r} value={r}>{r}</option>)}</select></Field>
        <Btn kind="primary" disabled={!email.includes("@") || password.length < MIN_PASSWORD} onClick={() => void create()}>Create user</Btn>
      </div>
      {rows.length === 0 && !q.loading ? <Empty>No users.</Empty> : (
        <Table head={["Email", "Role", "State", "Created"]}>
          {rows.map((u) => (
            <tr key={u.id}>
              <td>{u.email}{u.system && <span className="badge"> system</span>}</td><td className="mono">{u.role}</td>
              <td><Status value={u.enabled ? "enabled" : "disabled"} /></td><td className="muted">{when(u.created_at)}</td>
            </tr>
          ))}
        </Table>
      )}
      <div className="row"><Btn disabled={pages.length === 1} onClick={() => setPages((p) => p.slice(0, -1))}>Previous users</Btn>
        <Btn disabled={!q.data?.next_cursor} onClick={() => setPages((p) => [...p, q.data?.next_cursor ?? ""])}>Next users</Btn></div>
    </div>
  );
}

export function Access({ session }: { session: Session }) {
  if (!can(session, "admin")) return <><PageHead title="Access" /><Empty>Administrators only.</Empty></>;
  return (
    <>
      <PageHead title="Access" sub="Users and workers. The server enforces every action; hiding this page is cosmetic." />
      <Workers />
      <Users />
    </>
  );
}
