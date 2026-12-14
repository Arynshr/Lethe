import { useState } from "react";
import { DriftTrend } from "../../components/charts";
import { api } from "../../api/endpoints";
import { ApiError } from "../../api/client";
import type { DriftEvent, Session } from "../../api/types";
import { Btn, Empty, ErrorNote, Status, Table } from "../../components/ui";
import { short, when } from "../../lib/format";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

const pct = (v: number | null) => (v === null ? "—" : `${(v * 100).toFixed(1)}%`);

/** What each recommendation means, shown beside the table so an approver never has to guess. */
export const RECOMMENDATION_HELP: Record<string, string> = {
  none: "No drift and no measurable regression.",
  rollback: "A safe earlier version exists and the evidence supports it. A rollback repair awaits a different admin.",
  review: "Something changed, but rolling back is unsupported, unsafe, stale or measurably unhelpful. No repair was created.",
};

export function basisNote(e: DriftEvent): string {
  if (e.evidence_basis === "labelled") return "Labelled batch: both models scored on the same rows.";
  if (e.evidence_basis === "covariate_only") return "Features only: nothing shows an earlier version performs better.";
  return "Recorded before routing existed.";
}

function interval(e: DriftEvent) {
  if (!e.delta_accuracy_ci) return "—";
  const { low, high } = e.delta_accuracy_ci;
  return `${(low * 100).toFixed(1)} to ${(high * 100).toFixed(1)} pts`;
}

export function DriftPanel({ projectId, modelId, session }: { projectId: string; modelId: string; session: Session }) {
  const events = useQuery(() => api.driftEvents(projectId, modelId), [projectId, modelId], 6000);
  const [file, setFile] = useState<File | null>(null);
  const [error, setError] = useState<ApiError | null>(null);
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    if (!file) return;
    setBusy(true); setError(null); setNote("");
    try {
      await api.uploadDriftBatch(projectId, modelId, file);
      setNote("Batch queued. The result appears below when the check finishes.");
      setFile(null); events.reload();
    } catch (e) { setError(e instanceof ApiError ? e : new ApiError("error", "Upload failed")); } finally { setBusy(false); }
  };

  const rows = events.data?.items ?? [];
  return (
    <div className="card" aria-labelledby="drift-h">
      <h2 id="drift-h">Drift and regression</h2>
      <p className="hint">
        Upload a safetensors batch with tensor <span className="mono">X</span> and, optionally, integer labels <span className="mono">y</span>.
        With labels, the current model and the previous safe version are scored on the same rows; a rollback is only recommended when the
        previous version is measurably better. A drift signal can only ever propose a rollback; it never creates a forget request.
      </p>
      <ErrorNote error={events.error ?? error} />
      {can(session, "operator") && (
        <div className="row">
          <input className="input" type="file" accept=".safetensors" aria-label="Drift batch file" onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
          <Btn kind="primary" disabled={!file || busy} onClick={() => void submit()}>Check batch</Btn>
        </div>
      )}
      {note && <p className="hint" role="status">{note}</p>}
      {rows.length > 0 && <div className="drift-visual"><h3>Recent drift signal</h3><p className="hint">The KS score is compared with the threshold recorded for each check. A crossed threshold calls for review, not an automatic model change.</p><DriftTrend events={rows} /></div>}
      {rows.length === 0 && !events.loading ? <Empty>No drift checks yet.</Empty> : rows.length > 0 ? <details className="technical-evidence"><summary>Inspect check details</summary>
        <Table name="Drift check details" head={["Time", "KS score", "Drift", "Evidence", "Rows", "Current", "Baseline", "Earlier version", "Difference (95% interval)", "Recommendation", "Repair"]}>
          {rows.map((e) => (
            <tr key={e.id}>
              <td className="muted">{when(e.detected_at)}</td>
              <td className="mono">{e.score.toFixed(3)}</td>
              <td>{e.triggered ? <Status value="triggered" /> : <span className="muted">no</span>}</td>
              <td className="muted" title={basisNote(e)}>{e.evidence_basis ?? "—"}</td>
              <td className="mono">{e.batch_n ?? "—"}</td>
              <td className="mono">{pct(e.current_accuracy)}</td>
              <td className="mono" title="Frozen baseline test accuracy of this version">{pct(e.baseline_accuracy ?? null)}{e.baseline_degraded && <> <Status value="below_baseline" /></>}</td>
              <td className="mono">{pct(e.rollback_accuracy)}</td>
              <td className="mono muted">{interval(e)}</td>
              <td title={e.recommendation ? RECOMMENDATION_HELP[e.recommendation] : undefined}>{e.recommendation ? <Status value={e.recommendation} /> : <span className="muted">—</span>}</td>
              <td className="mono">{e.repair_id ? <a href={`#/repairs/${e.repair_id}`}>{short(e.repair_id)}</a> : "—"}</td>
            </tr>
          ))}
        </Table>
      </details> : <p role="status">Loading drift checks…</p>}
    </div>
  );
}
