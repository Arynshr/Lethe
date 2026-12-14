import { useState } from "react";
import { api } from "../../api/endpoints";
import { ApiError } from "../../api/client";
import type { Session } from "../../api/types";
import { Confirm, Empty, ErrorNote, PageHead, Status, Table } from "../../components/ui";
import { label, short, when } from "../../lib/format";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

export function JobList() {
  const q = useQuery(() => api.jobs(), [], 5000);
  const rows = q.data?.items ?? [];
  return (
    <>
      <PageHead title="Jobs" sub="Work claimed by workers" />
      <ErrorNote error={q.error} />
      {!q.error && (rows.length === 0 && !q.loading ? <Empty>No jobs yet.</Empty> : (
        <Table head={["ID", "Type", "Status", "Backend", "Attempt", "Updated"]}>
          {rows.map((j) => (
            <tr key={j.id}>
              <td className="mono"><a className="table-link" href={`#/jobs/${j.id}`} aria-label={`Open ${label(j.type)} job ${short(j.id)}`}>{short(j.id)}</a></td><td>{label(j.type)}</td><td><Status value={j.status} /></td>
              <td>{j.backend_type}</td><td className="mono">{j.attempt}</td><td className="muted">{when(j.updated_at)}</td>
            </tr>
          ))}
        </Table>
      ))}
    </>
  );
}

export function JobDetail({ id, session }: { id: string; session: Session }) {
  const q = useQuery(() => api.job(id), [id], 4000);
  const [error, setError] = useState<ApiError | null>(null);
  const j = q.data;
  if (!j) return <><PageHead title="Job" /><ErrorNote error={q.error} /></>;
  const active = j.status === "queued" || j.status === "running";
  const cancel = async () => {
    setError(null);
    try { await api.cancelJob(id); q.reload(); } catch (e) { setError(e instanceof ApiError ? e : new ApiError("error", "Cancel failed")); }
  };
  return (
    <>
      <PageHead title={`${label(j.type)} · ${short(j.id)}`} sub={when(j.created_at)}><Status value={j.status} /></PageHead>
      <div className="card">
        <dl className="kv">
          <dt>Job ID</dt><dd className="mono">{j.id}</dd>
          <dt>Backend</dt><dd>{j.backend_type}</dd>
          <dt>Attempt</dt><dd className="mono">{j.attempt}</dd>
          <dt>Updated</dt><dd>{when(j.updated_at)}</dd>
          {j.error_code && <><dt>Error</dt><dd className="mono">{j.error_code}</dd></>}
        </dl>
      </div>
      {j.metrics && Object.keys(j.metrics).length > 0 && (
        <details className="card technical-evidence">
          <summary>Worker diagnostics</summary>
          <p className="hint">Worker-reported values help diagnose a job. Repair decisions use evaluated evidence in the repair request.</p>
          <div className="grid2">{Object.entries(j.metrics).map(([k, v]) => <div className="stat" key={k}><b className="mono">{v}</b><span className="muted">{label(k)}</span></div>)}</div>
        </details>
      )}
      <ErrorNote error={error} />
      {active && can(session, "operator") && <Confirm kind="danger" onConfirm={() => void cancel()}>Cancel job</Confirm>}
    </>
  );
}
