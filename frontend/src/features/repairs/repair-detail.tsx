import { useState } from "react";
import { api } from "../../api/endpoints";
import { ApiError } from "../../api/client";
import type { Repair, Session } from "../../api/types";
import { Confirm, ErrorNote, Guarantee, PageHead, Status, Table } from "../../components/ui";
import { label, short, when } from "../../lib/format";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

const TERMINAL = ["completed", "rejected", "cancelled", "infeasible", "failed"];

function Counts({ r }: { r: Repair }) {
  if (r.type !== "forget") return null;
  const items: [string, number | null][] = [["Forgotten", r.forgotten_count], ["Already forgotten", r.already_forgotten_count], ["Unknown", r.unknown_count]];
  return (
    <div className="card">
      <h2>Samples (counts only)</h2>
      <div className="grid2">
        {items.map(([k, v]) => <div className="stat" key={k}><b>{v ?? "—"}</b><span className="muted">{k}</span></div>)}
      </div>
    </div>
  );
}

// Metric pairs from contracts/enums.json eval_metrics: [label, after key, base key, kind].
const PAIRS: [string, string, string, "pct" | "num"][] = [
  ["Forget-set accuracy", "forget_acc", "base_forget_acc", "pct"],
  ["Retain-set accuracy", "retain_acc", "base_retain_acc", "pct"],
  ["Membership-inference advantage", "mia_advantage", "base_mia_advantage", "pct"],
];
const fmt = (v: number | undefined, kind: "pct" | "num") =>
  v === undefined || !Number.isFinite(v) ? "—" : kind === "pct" ? `${(v * 100).toFixed(1)}%` : String(v);

function Evaluation({ r }: { r: Repair }) {
  const ev = r.evaluation;
  if (!ev) return null;
  const m = ev.metrics;
  const metrics = new Map(Object.entries(m));
  const known = new Set(PAIRS.flatMap(([, a, b]) => [a, b]));
  const rest = Object.entries(m).filter(([k]) => !known.has(k));
  return (
    <div className="card">
      <h2>Evaluation</h2>
      <Table head={["Metric", "Base", "After"]}>
        {PAIRS.filter(([, a, b]) => metrics.has(a) || metrics.has(b)).map(([l, a, b, k]) => (
          <tr key={a}><td>{l}</td><td className="mono muted">{fmt(metrics.get(b), k)}</td><td className="mono">{fmt(metrics.get(a), k)}</td></tr>
        ))}
        {rest.map(([k, v]) => <tr key={k}><td>{label(k)}</td><td className="muted">—</td><td className="mono">{fmt(v, "num")}</td></tr>)}
      </Table>
      {ev.advisories.length > 0 && (
        <div className="adv">
          {ev.advisories.map((a) => (
            <div key={a.name} className="row">
              <span className={`badge ${!a.available ? "" : a.pass ? "ok" : "warn"}`}>{!a.available ? "n/a" : a.pass ? "within limit" : "outside limit"}</span>
              <span>{label(a.name)}</span>
              {a.available && <span className="mono muted">{a.value.toFixed(4)} / limit {a.limit}</span>}
            </div>
          ))}
        </div>
      )}
      <p className="hint">{ev.note}</p>
    </div>
  );
}

export function RepairDetail({ id, session }: { id: string; session: Session }) {
  const q = useQuery(() => api.repair(id), [id], 4000);
  const [error, setError] = useState<ApiError | null>(null);
  const r = q.data;

  const act = (fn: () => Promise<void>) => async () => {
    setError(null);
    try { await fn(); q.reload(); } catch (e) { setError(e instanceof ApiError ? e : new ApiError("error", "Action failed")); }
  };

  if (!r) return <><PageHead title="Repair" /><ErrorNote error={q.error} /></>;
  const isRequester = r.requested_by === session.user_id;
  const pending = r.status === "pending_approval";

  return (
    <>
      <PageHead title={`${label(r.type)} · ${short(r.id)}`} sub={when(r.created_at)}>
        <Status value={r.status} />
      </PageHead>

      {pending && r.approximate && <div className="notice warn">Approximate result: this repair does not carry an exact-unlearning guarantee.</div>}
      {r.infeasible_code && <div className="notice bad">Infeasible: <span className="mono">{r.infeasible_code}</span></div>}
      {(pending || !TERMINAL.includes(r.status)) && <div className="field" />}

      <div className="card">
        <h2>Result</h2>
        <dl className="kv">
          <dt>Guarantee</dt><dd><Guarantee value={r.guarantee} /> <span className="muted">required: {r.required_guarantee}</span></dd>
          <dt>Path taken</dt><dd className="mono">{r.path_taken ?? "—"}</dd>
          <dt>Target model</dt><dd className="mono">{r.target_model_id}</dd>
          <dt>Base version</dt><dd className="mono">{r.base_model_version_id}</dd>
          {r.rollback_to_version_id && <><dt>Rollback to</dt><dd className="mono">{r.rollback_to_version_id}</dd></>}
          {r.candidate_model_version_id && <><dt>Candidate version</dt><dd className="mono">{r.candidate_model_version_id}</dd></>}
          <dt>Requested by</dt><dd className="mono">{short(r.requested_by)}{isRequester && <span className="muted"> (you)</span>}</dd>
          {r.approved_by && <><dt>Approved by</dt><dd className="mono">{short(r.approved_by)}{r.approved_at && <span className="muted"> · {when(r.approved_at)}</span>}</dd></>}
          {r.reason && <><dt>Reason</dt><dd>{r.reason}</dd></>}
        </dl>
        {r.summary && <p className="hint">{r.summary}</p>}
      </div>

      <Counts r={r} />
      <Evaluation r={r} />
      <ErrorNote error={error} />

      <div className="row">
        {pending && can(session, "admin") && (
          <>
            <Confirm kind="primary" disabled={isRequester} onConfirm={() => void act(() => api.approve(id))()}>Approve</Confirm>
            <Confirm kind="danger" onConfirm={() => void act(() => api.reject(id))()}>Reject</Confirm>
            {isRequester && <span className="hint">You requested this repair; a different admin must approve it.</span>}
          </>
        )}
        {!TERMINAL.includes(r.status) && can(session, "operator") && (
          <Confirm kind="danger" onConfirm={() => void act(() => api.cancelRepair(id))()}>Cancel request</Confirm>
        )}
      </div>
    </>
  );
}
