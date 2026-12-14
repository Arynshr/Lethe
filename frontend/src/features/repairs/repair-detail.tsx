import { useState } from "react";
import { IntervalPlot } from "../../components/charts";
import { api } from "../../api/endpoints";
import { ApiError } from "../../api/client";
import type { EvidenceReport, QualityInterval, Repair, Session } from "../../api/types";
import { Btn, Confirm, ErrorNote, Field, Guarantee, PageHead, Status, StatusTrack, Table } from "../../components/ui";
import { defaultsFor, ParameterFields } from "../../components/parameter-fields";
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

const qualityValue = (v: QualityInterval | undefined, kind: "pts" | "pct" | "ratio") => {
  if (!v) return "—";
  const scale = kind === "ratio" ? 1 : 100;
  const digits = kind === "ratio" ? 3 : 1;
  const unit = kind === "pts" ? " pts" : kind === "pct" ? "%" : "";
  const number = (x: number) => (x * scale).toFixed(digits);
  return `${number(v.point)}${unit} [${number(v.ci_low)}, ${number(v.ci_high)}] · n=${v.n}`;
};

export function QualitySummary({ quality }: { quality: EvidenceReport["quality"] }) {
  if (!quality || Object.keys(quality).length === 0) return null;
  const asr = quality.asr_base && quality.asr_candidate && quality.asr_reference;
  return <div className="card quality-section"><h2>Unlearning quality</h2>
    <p className="hint">Positive retained accuracy change means higher utility; accuracy gap near zero and lower prediction divergence mean closer to the reference retrain. Intervals show sampling uncertainty, not proof of removal.</p>
    <div className="quality-grid">
      <section><h3>Retained utility</h3>{quality.retain_accuracy_change ? <IntervalPlot label="Retained accuracy change" value={quality.retain_accuracy_change} unit="points" /> : <p className="muted">No retained accuracy result measured.</p>}</section>
      <section><h3>Reference comparison</h3>{quality.holdout_accuracy_gap_to_reference && <IntervalPlot label="Holdout accuracy gap to reference" value={quality.holdout_accuracy_gap_to_reference} unit="points" />}{quality.prediction_divergence && <IntervalPlot label="Prediction divergence to reference" value={quality.prediction_divergence} unit="ratio" />}</section>
    </div>
    {quality.mia_advantage && quality.holdout_member_rate && <section className="probe-section"><h3>Membership signal</h3>
      <p className="hint">Signed forget minus holdout member rate, using a shared threshold fixed from the base model’s retained rows. A global loss shift after repair can change both rates; this signal alone does not verify removal.</p>
      <div className="quality-grid">
        <p>Advantage: <span className="mono">{qualityValue(quality.mia_advantage, "pts")}</span></p>
        <p>Holdout member rate: <span className="mono">{qualityValue(quality.holdout_member_rate, "pct")}</span></p>
      </div>
    </section>}
    {asr && <section className="probe-section"><h3>Probe attack success rate</h3><p className="hint">Measured only for a supplied trigger; lower candidate rate is favorable. This is supporting evidence, not proof of removal.</p><div className="quality-grid"><IntervalPlot label="Base" value={quality.asr_base!} unit="percent" /><IntervalPlot label="Candidate" value={quality.asr_candidate!} unit="percent" /><IntervalPlot label="Reference" value={quality.asr_reference!} unit="percent" /></div></section>}
    <details><summary>View exact values</summary>
    <Table head={["Measure", "Result"]}>
      {quality.retain_accuracy_change && <tr><td>Retained accuracy change</td><td className="mono">{qualityValue(quality.retain_accuracy_change, "pts")}</td></tr>}
      {quality.holdout_accuracy_gap_to_reference && <tr><td>Holdout accuracy gap to reference</td><td className="mono">{qualityValue(quality.holdout_accuracy_gap_to_reference, "pts")}</td></tr>}
      {quality.prediction_divergence && <tr><td>Prediction divergence to reference</td><td className="mono">{qualityValue(quality.prediction_divergence, "ratio")}</td></tr>}
    </Table>
    {asr && <><p className="hint">Paired changes use the same triggered holdout rows.</p>
      <Table head={["Base", "Candidate", "Reference"]}><tr>
        <td className="mono">{qualityValue(quality.asr_base, "pct")}</td>
        <td className="mono">{qualityValue(quality.asr_candidate, "pct")}</td>
        <td className="mono">{qualityValue(quality.asr_reference, "pct")}</td>
      </tr></Table>
      {(quality.asr_change || quality.asr_gap_to_reference) && <Table head={["Paired comparison", "Result"]}>
        {quality.asr_change && <tr><td>Candidate change from base</td><td className="mono">{qualityValue(quality.asr_change, "pts")}</td></tr>}
        {quality.asr_gap_to_reference && <tr><td>Candidate gap to reference</td><td className="mono">{qualityValue(quality.asr_gap_to_reference, "pts")}</td></tr>}
      </Table>}</>}
    </details>
  </div>;
}

export function Evidence({ report }: { report: EvidenceReport }) {
  const evidenceValue = (row: Record<string, unknown>, key: string) => {
    if (key === "base") return row.base; if (key === "cand") return row.cand; if (key === "ref") return row.ref;
    if (key === "delta") return row.delta; return row.gap;
  };
  return <>
    <div className="card decision-evidence"><h2>Decision evidence</h2><p className="decision-statement">{report.statement}</p>
      <div className="row"><Status value={report.reference.status} /><span className="hint">{report.reference.caveat}</span></div>
      <p className="hint">Pre-check: <span className="mono">{report.influence_precheck.outcome ?? "pending"}</span></p>
      <p className="hint">Pre-check reference: <span className="mono">{report.influence_precheck.reference_status}</span></p>
    </div>
    <QualitySummary quality={report.quality} />
    {report.residual_risk.length > 0 && <div className="card"><h2>Residual risk</h2><div className="row">{report.residual_risk.map((risk) => <span className="badge warn" key={risk}>{label(risk)}</span>)}</div></div>}
    <details className="technical-evidence"><summary>Inspect rules, comparisons, and attempt history</summary>
    <div className="card"><h2>Evaluation profile</h2><p className="hint"><span className="mono">{String(report.profile.id)}@{String(report.profile.version)}</span> · reference retrains: <span className="mono">{String(report.profile.reference_seeds ?? 1)}</span> · bootstrap resamples: <span className="mono">{String(report.profile.bootstrap_b)}</span> · confidence: <span className="mono">{String(report.profile.confidence)}</span> · seed: <span className="mono">{String(report.profile.evaluation_seed)}</span></p></div>
    <div className="card"><h2>Rules</h2><Table head={["Rule", "Kind", "State", "Threshold"]}>{report.rules.map((rule) =>
      <tr key={rule.id}><td>{label(rule.id)}</td><td>{rule.kind}</td><td><Status value={rule.state} /></td><td className="mono">{rule.threshold}</td></tr>)}</Table></div>
    <div className="card"><h2>Base vs candidate vs reference</h2><Table head={["Set", "Metric", "Base", "Candidate", "Reference", "Δ base", "Gap ref"]}>
      {report.comparison.map((row, i) => <tr key={i}><td>{String(row.set)}</td><td>{String(row.metric)}</td>{["base", "cand", "ref", "delta", "gap"].map((key) => {
        const value = evidenceValue(row, key) as { point?: number; ci_low?: number; ci_high?: number } | undefined;
        return <td key={key} className="mono">{value?.point === undefined ? "—" : `${value.point.toFixed(3)} [${value.ci_low?.toFixed(3)}, ${value.ci_high?.toFixed(3)}]`}</td>;
      })}</tr>)}
    </Table></div>
    <div className="card"><h2>Attempt chain · {report.repair.attempts_total}/3</h2><Table head={["Attempt", "Strategy", "Status", "Guarantee"]}>
      {report.attempts.map((attempt, i) => { const strategy = attempt.strategy as { name?: string; version?: string } | undefined; return <tr key={i}><td>{String(attempt.attempt_no)}</td><td>{strategy ? `${strategy.name}@${strategy.version}` : "—"}</td><td><Status value={String(attempt.status)} /></td><td><Guarantee value={(attempt.guarantee as string | null) ?? null} /></td></tr>; })}
    </Table></div>
    </details>
  </>;
}

export function RepairDetail({ id, session }: { id: string; session: Session }) {
  const q = useQuery(() => api.repair(id), [id], 4000);
  const evidence = useQuery(() => api.evidence(id), [id], 5000);
  const [error, setError] = useState<ApiError | null>(null);
  const r = q.data;
  const eligible = useQuery(() => r ? api.eligibleStrategies(r.base_model_version_id, r.required_guarantee) : Promise.resolve({ items: [] }), [r?.base_model_version_id, r?.required_guarantee]);
  const [strategy, setStrategy] = useState("");
  const [params, setParams] = useState<Record<string, number | string>>({});
  const selectedStrategy = eligible.data?.items.find((item) => item.id === strategy);

  const act = (fn: () => Promise<void>) => async () => {
    setError(null);
    try { await fn(); q.reload(); } catch (e) { setError(e instanceof ApiError ? e : new ApiError("error", "Action failed")); }
  };

  if (!r) return <><PageHead title="Repair" /><ErrorNote error={q.error} /></>;
  const isRequester = r.requested_by === session.user_id;
  const pending = r.status === "pending_approval";
  const retryable = pending || r.status === "rejected" || (r.status === "infeasible" && r.infeasible_code === "hard_rule_failed");
  const retry = async () => {
    setError(null);
    try {
      const out = await api.createRepair({ type: "forget", project_id: r.project_id, model_id: r.target_model_id,
        required_guarantee: r.required_guarantee, backend_type: "local", retry_of_repair_id: r.id, strategy_id: strategy, strategy_params: params });
      window.location.hash = `#/repairs/${out.id}`;
    } catch (e) { setError(e instanceof ApiError ? e : new ApiError("validation_failed", "Strategy parameters are invalid")); }
  };

  return (
    <>
      <PageHead title={`${label(r.type)} · ${short(r.id)}`} sub={when(r.created_at)}>
        <Status value={r.status} />
      </PageHead>

      <StatusTrack status={r.status} />
      {pending && r.approximate && <div className="notice warn">Approximate result: this repair does not carry an exact-unlearning guarantee.</div>}
      {r.infeasible_code && <div className="notice bad">Infeasible: <span className="mono">{r.infeasible_code}</span></div>}
      {(pending || !TERMINAL.includes(r.status)) && <div className="field" />}

      <div className="card result-card">
        <h2>Repair outcome</h2>
        <p>Stored guarantee and executed path. A candidate becomes current only after a separate approval.</p>
        <div className="row"><Guarantee value={r.guarantee} /><span>{r.path_taken ?? "Path pending"}</span></div>
        {r.summary && <p className="hint">{r.summary}</p>}
        <details><summary>View request and version IDs</summary>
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
        </details>
      </div>

      <Counts r={r} />
      {evidence.data && <Evidence report={evidence.data} />}
      <ErrorNote error={evidence.error} />
      {r.evaluation && <details className="technical-evidence"><summary>Inspect basic evaluation metrics</summary><Evaluation r={r} /></details>}
      <div className="card"><h2>Strategy eligibility</h2><Table head={["Strategy", "Guarantee", "Availability"]}>
        {(eligible.data?.items ?? []).map((item) => <tr key={item.id}><td>{item.name}@{item.version}</td><td><Guarantee value={item.stored_guarantee} />{item.guarantee_basis === "reference_evidence" && <span className="hint"> exact only if the reference retrain matches</span>}</td>
          <td>{item.eligible ? <span className="badge ok">Eligible</span> : <span className="badge bad">{item.reason === "requires_gpu" ? "Requires GPU — unavailable on CPU" : label(item.reason ?? "ineligible")}</span>}</td></tr>)}
      </Table></div>
      {retryable && can(session, "operator") && <div className="card"><h2>Create another attempt</h2>
        <Field label="Eligible strategy"><select className="select" value={strategy} onChange={(e) => { const id = e.target.value; setStrategy(id); const item = eligible.data?.items.find((x) => x.id === id); setParams(defaultsFor(item?.parameter_schema ?? {})); }}><option value="">Select…</option>
          {(eligible.data?.items ?? []).filter((item) => item.eligible).map((item) => <option value={item.id} key={item.id}>{item.name}@{item.version}</option>)}</select></Field>
        {selectedStrategy && <ParameterFields schema={selectedStrategy.parameter_schema} values={params} onChange={setParams} />}
        <Btn kind="primary" disabled={!strategy} onClick={() => void retry()}>Create attempt</Btn>
      </div>}
      <ErrorNote error={error} />

      <div className="row actionbar">
        {pending && can(session, "admin") && (
          <>
            <Confirm kind="primary" onConfirm={() => void act(() => api.approve(id))()}>Approve</Confirm>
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
