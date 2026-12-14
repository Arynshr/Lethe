import { useState } from "react";
import { DriftPanel } from "./drift-panel";
import { api } from "../../api/endpoints";
import { ApiError } from "../../api/client";
import type { Session } from "../../api/types";
import { Btn, Confirm, Empty, ErrorNote, Field, Guarantee, PageHead, Status } from "../../components/ui";
import { short, UUID, when } from "../../lib/format";
import { go } from "../../lib/router";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

export function ModelLookup() {
  const [projectCursor, setProjectCursor] = useState("");
  const projects = useQuery(() => api.projects(projectCursor), [projectCursor]);
  const [projectId, setProjectId] = useState("");
  const [cursor, setCursor] = useState("");
  const [id, setId] = useState("");
  const models = useQuery(() => projectId ? api.models(projectId, cursor) : Promise.resolve({ items: [], next_cursor: "" }), [projectId, cursor]);
  const ok = UUID.test(id);
  return (
    <>
      <PageHead title="Models" sub="Choose a project to browse its model lineages" />
      <ErrorNote error={projects.error ?? models.error} />
      <div className="browser-head"><Field label="Project"><select className="select" value={projectId} onChange={(e) => { setProjectId(e.target.value); setCursor(""); }}><option value="">Choose a project</option>{projectId && !projects.data?.items.some((p) => p.id === projectId) && <option value={projectId}>Selected project</option>}{projects.data?.items.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}</select></Field>{projects.data?.next_cursor && <Btn onClick={() => setProjectCursor(projects.data!.next_cursor ?? "")}>More projects</Btn>}</div>
      {projectId && (models.loading && !models.data ? <p role="status">Loading models…</p> : models.data?.items.length ? <div className="model-browser">{models.data.items.map((m) => <a className="model-choice" key={m.id} href={`#/models/${m.id}`}><strong>{m.name}</strong><span>{m.current_version_id ? "Current version available" : "Awaiting first version"}</span></a>)}</div> : <Empty>No models in this project yet. Create one under Projects.</Empty>)}
      {models.data?.next_cursor && <Btn onClick={() => setCursor(models.data!.next_cursor ?? "")}>Next page</Btn>}
      <div className="card lookup-fallback"><h2>Have a model ID?</h2><div className="row">
        <input className="input mono" aria-label="Model ID" placeholder="Model ID (UUID)" value={id} onChange={(e) => setId(e.target.value.trim())} onKeyDown={(e) => e.key === "Enter" && ok && go(`models/${id}`)} />
        <Btn kind="primary" disabled={!ok} onClick={() => go(`models/${id}`)}>Open model</Btn>
      </div>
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
      <div className="section-heading"><h2>Model lineage</h2><p>Versions stay in the record when a new one becomes current.</p></div>
      {rows.length === 0 && !v.loading ? <Empty>No versions yet. Train a model to create the first candidate.</Empty> : (
        <ol className="version-rail" aria-label="Model lineage">{rows.slice().reverse().map((x) => <li key={x.id} className={x.status === "current" ? "current" : ""}>
          <div className="version-top"><strong>v{x.version_no}</strong><Status value={x.status} /></div>
          <p>{x.status === "current" ? "Currently serving" : x.status === "ready" ? "Ready for baseline review and promotion" : x.status === "candidate" ? "Evaluation in progress" : "Recorded model version"}</p>
          <div className="row"><Guarantee value={x.guarantee} /><span className="hint">{x.path_taken ?? "Path pending"}</span></div>
          <div className="row version-actions"><Btn kind="ghost" onClick={() => setEvidenceVersion(x.id)}>Baseline</Btn>{x.status === "ready" && can(session, "admin") && <Confirm onConfirm={() => void promote(x.id)}>Promote</Confirm>}</div>
          <details><summary>Version details</summary><dl className="kv"><dt>ID</dt><dd className="mono">{x.id}</dd><dt>Checksum</dt><dd className="mono">{x.checksum ?? "—"}</dd><dt>Created</dt><dd>{when(x.created_at)}</dd></dl></details>
        </li>)}</ol>
      )}
      {m.data && <DriftPanel projectId={m.data.project_id} modelId={id} session={session} />}
      {evidenceVersion && <div className="card"><h2>Frozen evaluation history</h2>
        {(evaluations.data?.items ?? []).map((evaluation) => <div className="stat" key={evaluation.job_id}><div className="row"><Status value={evaluation.status} /><b>{evaluation.evaluation_kind}</b></div>
          <dl className="kv">{Object.entries(evaluation.metrics).map(([name, value]) => <><dt key={`${name}-k`}>{name}</dt><dd key={name} className="mono">{value.toFixed(4)}</dd></>)}</dl></div>)}
        {!evaluations.loading && !evaluations.data?.items.length && <div className="empty">No evaluation evidence yet.</div>}
      </div>}
    </>
  );
}
