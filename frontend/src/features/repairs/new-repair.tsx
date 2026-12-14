import { useRef, useState } from "react";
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

export function parseIds(raw: string): { ids: string[]; problem: string | null } {
  const ids = [...new Set(raw.split("\n").map((l) => l.trim()).filter(Boolean))];
  if (ids.length > MAX_IDS) return { ids, problem: `At most ${MAX_IDS} IDs per request` };
  if (ids.some((i) => enc.encode(i).length > MAX_ID_BYTES || CONTROL.test(i))) return { ids, problem: `IDs must be ≤ ${MAX_ID_BYTES} bytes with no control characters` };
  return { ids, problem: null };
}

export function NewRepair() {
  const [projectCursor, setProjectCursor] = useState("");
  const projects = useQuery(() => api.projects(projectCursor), [projectCursor]);
  const [type, setType] = useState<"forget" | "rollback">("forget");
  const [projectId, setProjectId] = useState("");
  const [modelId, setModelId] = useState("");
  const [modelCursor, setModelCursor] = useState("");
  const models = useQuery(() => projectId ? api.models(projectId, modelCursor) : Promise.resolve({ items: [], next_cursor: "" }), [projectId, modelCursor]);
  const [ids, setIds] = useState<string[]>([]);
  const [idProblem, setIdProblem] = useState<string | null>(null);
  const fileInput = useRef<HTMLInputElement>(null);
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
  const valid = projectId && modelOk && (type === "forget" ? ids.length > 0 && !idProblem : !!rollbackTo);

  const clearIds = () => {
    setIds([]); setIdProblem(null);
    if (fileInput.current) fileInput.current.value = "";
  };
  const loadIds = async (file: File | undefined) => {
    clearIds();
    if (!file) return;
    const parsed = parseIds(await file.text());
    setIds(parsed.ids); setIdProblem(parsed.problem);
  };

  const submit = async () => {
    setBusy(true); setError(null);
    const body: NewRepairInput = { type, project_id: projectId, model_id: modelId, required_guarantee: guarantee, backend_type: backend, ...(reason ? { reason } : {}) };
    if (type === "forget") {
      body.ids = ids;
      body.justification_category = justification;
      if (justification === "backdoor") body.backdoor_probe = {
        feature_indices: probeFeatures.split(",").map(Number), values: probeValues.split(",").map(Number), target_class: Number(probeTarget),
      };
    } else body.rollback_to_version_id = rollbackTo;
    try {
      const r = await api.createRepair(body);
      clearIds(); // sample IDs never linger in client state after submit
      go(`repairs/${r.id}`);
    } catch (e) { setError(e instanceof ApiError ? e : new ApiError("error", "Request failed")); }
    finally { setBusy(false); }
  };

  return (
    <>
      <PageHead title="New repair request" sub="Move a model to a target influence state"><Btn kind="ghost" onClick={() => { clearIds(); go("repairs"); }}>Cancel</Btn></PageHead>
      <div className="card">
        <Field label="Type">
          <div className="seg">
            <button className={type === "forget" ? "on" : ""} onClick={() => setType("forget")}>Forget</button>
            <button className={type === "rollback" ? "on" : ""} onClick={() => setType("rollback")}>Rollback</button>
          </div>
        </Field>
        <div className="grid2">
          <Field label="Project">
            <select className="select" value={projectId} onChange={(e) => { setProjectId(e.target.value); setModelId(""); setRollbackTo(""); setModelCursor(""); }}>
              <option value="">Select…</option>
              {projectId && !projects.data?.items.some((p) => p.id === projectId) && <option value={projectId}>Selected project</option>}{projects.data?.items.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>
          </Field>
          <Field label="Model"><select className="select" value={modelId} onChange={(e) => { setModelId(e.target.value); setRollbackTo(""); }}><option value="">Choose a model</option>{modelId && !models.data?.items.some((m) => m.id === modelId) && <option value={modelId}>Selected model</option>}{models.data?.items.map((m) => <option key={m.id} value={m.id}>{m.name}</option>)}</select></Field>
        </div>
        {projects.data?.next_cursor && <Btn onClick={() => setProjectCursor(projects.data!.next_cursor ?? "")}>More projects</Btn>}
        {models.data?.next_cursor && <Btn onClick={() => setModelCursor(models.data!.next_cursor ?? "")}>More models</Btn>}
        <details><summary>Use a model ID</summary><Field label="Model ID"><input className="input mono" value={modelId} onChange={(e) => setModelId(e.target.value.trim())} placeholder="UUID" /></Field></details>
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
            <Field label="Sample ID file" hint={idProblem ?? (ids.length ? `${ids.length} unique IDs loaded; values are never displayed` : "Plain text, one ID per line")}>
              <input ref={fileInput} className="input" type="file" accept=".txt,text/plain" onChange={(e) => void loadIds(e.target.files?.[0])} />
            </Field>
            {ids.length > 0 && <div className="row"><span className="badge ok">{ids.length} IDs loaded</span><Btn kind="ghost" onClick={clearIds}>Remove file</Btn></div>}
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
