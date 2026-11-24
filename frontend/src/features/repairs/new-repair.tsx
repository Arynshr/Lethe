import { useMemo, useState } from "react";
import { api } from "../../api/endpoints";
import { ApiError } from "../../api/client";
import type { NewRepairInput } from "../../api/types";
import { Btn, ErrorNote, Field, PageHead } from "../../components/ui";
import { UUID } from "../../lib/format";
import { go } from "../../lib/router";
import { useQuery } from "../../lib/use-query";

const MAX_IDS = 10_000; // mirrors MAX_FORGET_IDS; server re-enforces (SEC-API-03)
const MAX_ID_BYTES = 256;
const enc = new TextEncoder();
const CONTROL = /[\u0000-\u001f\u007f]/;

function parseIds(raw: string): { ids: string[]; problem: string | null } {
  const ids = [...new Set(raw.split("\n").map((l) => l.trim()).filter(Boolean))];
  if (ids.length > MAX_IDS) return { ids, problem: `At most ${MAX_IDS} IDs per request` };
  if (ids.some((i) => enc.encode(i).length > MAX_ID_BYTES || CONTROL.test(i))) return { ids, problem: `IDs must be ≤ ${MAX_ID_BYTES} bytes with no control characters` };
  return { ids, problem: null };
}

export function NewRepair() {
  const projects = useQuery(() => api.projects(), []);
  const [type, setType] = useState<"forget" | "rollback">("forget");
  const [projectId, setProjectId] = useState("");
  const [modelId, setModelId] = useState("");
  const [raw, setRaw] = useState("");
  const [rollbackTo, setRollbackTo] = useState("");
  const [guarantee, setGuarantee] = useState<"any" | "exact">("any");
  const [backend, setBackend] = useState<"local" | "remote">("local");
  const [reason, setReason] = useState("");
  const [justification, setJustification] = useState<"data_subject_request" | "poisoned_data" | "backdoor" | "licence_revoked">("data_subject_request");
  const [probeFeatures, setProbeFeatures] = useState("0");
  const [probeValues, setProbeValues] = useState("1");
  const [probeTarget, setProbeTarget] = useState("1");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<ApiError | null>(null);

  const modelOk = UUID.test(modelId);
  const versions = useQuery(() => (modelOk && type === "rollback" ? api.modelVersions(modelId) : Promise.resolve({ items: [] })), [modelId, type, modelOk]);
  const parsed = useMemo(() => parseIds(raw), [raw]);

  const valid = projectId && modelOk && (type === "forget" ? parsed.ids.length > 0 && !parsed.problem : !!rollbackTo);

  const submit = async () => {
    setBusy(true); setError(null);
    const body: NewRepairInput = { type, project_id: projectId, model_id: modelId, required_guarantee: guarantee, backend_type: backend, ...(reason ? { reason } : {}) };
    if (type === "forget") {
      body.ids = parsed.ids;
      body.justification_category = justification;
      if (justification === "backdoor") body.backdoor_probe = {
        feature_indices: probeFeatures.split(",").map(Number), values: probeValues.split(",").map(Number), target_class: Number(probeTarget),
      };
    } else body.rollback_to_version_id = rollbackTo;
    try {
      const r = await api.createRepair(body);
      setRaw(""); // sample IDs never linger in client state after submit
      go(`repairs/${r.id}`);
    } catch (e) { setError(e instanceof ApiError ? e : new ApiError("error", "Request failed")); }
    finally { setBusy(false); }
  };

  return (
    <>
      <PageHead title="New repair request" sub="Move a model to a target influence state"><Btn kind="ghost" onClick={() => go("repairs")}>Cancel</Btn></PageHead>
      <div className="card">
        <Field label="Type">
          <div className="seg">
            <button className={type === "forget" ? "on" : ""} onClick={() => setType("forget")}>Forget</button>
            <button className={type === "rollback" ? "on" : ""} onClick={() => setType("rollback")}>Rollback</button>
          </div>
        </Field>
        <div className="grid2">
          <Field label="Project">
            <select className="select" value={projectId} onChange={(e) => setProjectId(e.target.value)}>
              <option value="">Select…</option>
              {projects.data?.items.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>
          </Field>
          <Field label="Model ID"><input className="input mono" value={modelId} onChange={(e) => setModelId(e.target.value.trim())} placeholder="UUID" /></Field>
        </div>
        {type === "forget" ? (
          <>
            <Field label="Justification category">
              <select className="select" value={justification} onChange={(e) => setJustification(e.target.value as typeof justification)}>
                <option value="data_subject_request">Data subject request</option><option value="licence_revoked">Licence revoked</option>
                <option value="poisoned_data">Poisoned data</option><option value="backdoor">Backdoor</option>
              </select>
            </Field>
            {justification === "backdoor" && <div className="grid2">
              <Field label="Probe feature indices" hint="Comma-separated, at most 16"><input className="input mono" value={probeFeatures} onChange={(e) => setProbeFeatures(e.target.value)} /></Field>
              <Field label="Probe values"><input className="input mono" value={probeValues} onChange={(e) => setProbeValues(e.target.value)} /></Field>
              <Field label="Target class"><input className="input mono" type="number" min={0} max={19} value={probeTarget} onChange={(e) => setProbeTarget(e.target.value)} /></Field>
            </div>}
            <Field label="Sample IDs" hint={parsed.problem ?? `${parsed.ids.length} unique · one per line · IDs are not shown again after submit`}>
              <textarea className="area" value={raw} onChange={(e) => setRaw(e.target.value)} spellCheck={false} autoComplete="off" />
            </Field>
          </>
        ) : (
          <Field label="Roll back to version" hint={modelOk ? undefined : "Enter a model ID to load its versions"}>
            <select className="select" value={rollbackTo} onChange={(e) => setRollbackTo(e.target.value)}>
              <option value="">Select…</option>
              {versions.data?.items.map((v) => <option key={v.id} value={v.id}>v{v.version_no} · {v.status}</option>)}
            </select>
          </Field>
        )}
        <div className="grid2">
          <Field label="Required guarantee" hint="“exact” fails rather than accept an approximate path">
            <select className="select" value={guarantee} onChange={(e) => setGuarantee(e.target.value as "any" | "exact")}>
              <option value="any">any</option><option value="exact">exact</option>
            </select>
          </Field>
          <Field label="Backend">
            <select className="select" value={backend} onChange={(e) => setBackend(e.target.value as "local" | "remote")}>
              <option value="local">local (cpu)</option><option value="remote">remote</option>
            </select>
          </Field>
        </div>
        <Field label="Reason" hint="Visible to operators and admins only">
          <input className="input" maxLength={1024} value={reason} onChange={(e) => setReason(e.target.value)} />
        </Field>
        <ErrorNote error={error} />
        <div className="field" />
        <Btn kind="primary" disabled={!valid || busy} onClick={() => void submit()}>{busy ? "Submitting…" : "Submit request"}</Btn>
      </div>
    </>
  );
}
