import { useState } from "react";
import { api } from "../../api/endpoints";
import { ApiError } from "../../api/client";
import type { Session } from "../../api/types";
import { Btn, Confirm, Empty, ErrorNote, Guarantee, PageHead, Status, Table } from "../../components/ui";
import { short, UUID, when } from "../../lib/format";
import { go } from "../../lib/router";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

export function ModelLookup() {
  const [id, setId] = useState("");
  const ok = UUID.test(id);
  return (
    <>
      <PageHead title="Models" sub="Open a model by ID" />
      <div className="card row">
        <input className="input mono" placeholder="Model ID (UUID)" value={id} onChange={(e) => setId(e.target.value.trim())} onKeyDown={(e) => e.key === "Enter" && ok && go(`models/${id}`)} />
        <Btn kind="primary" disabled={!ok} onClick={() => go(`models/${id}`)}>Open</Btn>
      </div>
    </>
  );
}

export function ModelPage({ id, session }: { id: string; session: Session }) {
  const m = useQuery(() => api.model(id), [id]);
  const v = useQuery(() => api.modelVersions(id), [id], 6000);
  const [error, setError] = useState<ApiError | null>(null);
  const [evidenceVersion, setEvidenceVersion] = useState("");
  const evaluations = useQuery(() => evidenceVersion ? api.evaluations(evidenceVersion) : Promise.resolve({ items: [] }), [evidenceVersion]);
  const promote = async (vid: string) => {
    setError(null);
    try { await api.promote(vid); m.reload(); v.reload(); } catch (e) { setError(e instanceof ApiError ? e : new ApiError("error", "Promote failed")); }
  };
  const rows = v.data?.items ?? [];
  return (
    <>
      <PageHead title={m.data?.name ?? "Model"} sub={m.data ? `Current version ${short(m.data.current_version_id)}` : undefined} />
      <ErrorNote error={m.error ?? v.error} />
      <ErrorNote error={error} />
      {rows.length === 0 && !v.loading ? <Empty>No versions.</Empty> : (
        <Table head={["Version", "Status", "Guarantee", "Path", "Checksum", "Created", ""]}>
          {rows.map((x) => (
            <tr key={x.id}>
              <td className="mono">v{x.version_no}</td><td><Status value={x.status} /></td><td><Guarantee value={x.guarantee} /></td>
              <td className="mono muted">{x.path_taken ?? "—"}</td><td className="mono muted">{short(x.checksum)}</td><td className="muted">{when(x.created_at)}</td>
              <td><div className="row"><Btn kind="ghost" onClick={() => setEvidenceVersion(x.id)}>Baseline</Btn>{x.status === "ready" && can(session, "admin") && <Confirm onConfirm={() => void promote(x.id)}>Promote</Confirm>}</div></td>
            </tr>
          ))}
        </Table>
      )}
      {evidenceVersion && <div className="card"><h2>Frozen evaluation history</h2>
        {(evaluations.data?.items ?? []).map((evaluation) => <div className="stat" key={evaluation.job_id}><div className="row"><Status value={evaluation.status} /><b>{evaluation.evaluation_kind}</b></div>
          <dl className="kv">{Object.entries(evaluation.metrics).map(([name, value]) => <><dt key={`${name}-k`}>{name}</dt><dd key={name} className="mono">{value.toFixed(4)}</dd></>)}</dl></div>)}
        {!evaluations.loading && !evaluations.data?.items.length && <div className="empty">No evaluation evidence yet.</div>}
      </div>}
    </>
  );
}
