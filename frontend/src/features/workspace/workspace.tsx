import { useState } from "react";
import { ApiError } from "../../api/client";
import { api } from "../../api/endpoints";
import type { Session } from "../../api/types";
import { Btn, ErrorNote, Field, PageHead, Status, Stepper, Table } from "../../components/ui";
import { defaultsFor, ParameterFields } from "../../components/parameter-fields";
import type { ParameterSchema } from "../../api/types";
import { UUID } from "../../lib/format";
import { go } from "../../lib/router";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

export function ProjectsModels({ session }: { session: Session }) {
  const projects = useQuery(() => api.projects(), []);
  const templates = useQuery(() => api.templates(), []);
  const [projectName, setProjectName] = useState("");
  const [projectId, setProjectId] = useState("");
  const [modelName, setModelName] = useState("");
  const [template, setTemplate] = useState("logreg_softmax@1");
  const [mode, setMode] = useState("standard");
  const [error, setError] = useState<ApiError | null>(null);
  const createProject = async () => { try { await api.createProject(projectName); setProjectName(""); projects.reload(); } catch (e) { setError(e as ApiError); } };
  const createModel = async () => { try { const [template_name, template_version] = template.split("@"); const out = await api.createModel({ project_id: projectId, name: modelName, template_name, template_version, training_mode: mode }); go(`models/${out.id}`); } catch (e) { setError(e as ApiError); } };
  return <><PageHead title="Projects and models" sub="Create bounded model lineages from installed templates" />
    <ErrorNote error={error ?? projects.error ?? templates.error} />
    <Table head={["Project", "ID", "Created"]}>{(projects.data?.items ?? []).map((p) => <tr key={p.id}><td>{p.name}</td><td className="mono">{p.id}</td><td>{new Date(p.created_at).toLocaleString()}</td></tr>)}</Table>
    {can(session, "operator") && <div className="grid2 section-gap"><div className="card"><h2>New project</h2><Field label="Name"><input className="input" value={projectName} onChange={(e) => setProjectName(e.target.value)} /></Field><Btn kind="primary" disabled={!projectName} onClick={() => void createProject()}>Create project</Btn></div>
      <div className="card"><h2>New model</h2><Field label="Project"><select className="select" value={projectId} onChange={(e) => setProjectId(e.target.value)}><option value="">Select…</option>{projects.data?.items.map((p) => <option value={p.id} key={p.id}>{p.name}</option>)}</select></Field>
        <Field label="Name"><input className="input" value={modelName} onChange={(e) => setModelName(e.target.value)} /></Field>
        <Field label="Template"><select className="select" value={template} onChange={(e) => setTemplate(e.target.value)}>{(templates.data?.templates ?? []).map((t) => <option key={`${String(t.name)}@${String(t.version)}`} value={`${String(t.name)}@${String(t.version)}`}>{String(t.name)}@{String(t.version)}</option>)}</select></Field>
        <Field label="Training mode"><select className="select" value={mode} onChange={(e) => setMode(e.target.value)}><option value="standard">standard</option><option value="sisa">sisa</option></select></Field>
        <Btn kind="primary" disabled={!projectId || !modelName} onClick={() => void createModel()}>Create model</Btn></div></div>}
  </>;
}

export function DataTrain({ session }: { session: Session }) {
  const projects = useQuery(() => api.projects(), []);
  const templates = useQuery(() => api.templates(), []);
  const strategies = useQuery(() => api.strategies(), []);
  const [projectId, setProjectId] = useState(""); const [datasetName, setDatasetName] = useState("");
  const [datasetId, setDatasetId] = useState(""); const [parent, setParent] = useState(""); const [file, setFile] = useState<File | null>(null);
  const [modelId, setModelId] = useState(""); const [datasetVersionId, setDatasetVersionId] = useState("");
  const model = useQuery(() => UUID.test(modelId) ? api.model(modelId) : Promise.resolve(null), [modelId]);
  const [params, setParams] = useState<Record<string, number | string>>({});
  const [validation, setValidation] = useState<Record<string, unknown> | null>(null);
  const [job, setJob] = useState(""); const [error, setError] = useState<ApiError | null>(null);
  const createDataset = async () => { try { const out = await api.createDataset(projectId, datasetName); setDatasetId(out.id); } catch (e) { setError(e as ApiError); } };
  const upload = async () => { if (!file) return; try { const out = await api.uploadDataset(datasetId, file, parent || undefined); setDatasetVersionId(String(out.id)); } catch (e) { setError(e as ApiError); } };
  const template = templates.data?.templates.find((item) => item.name === model.data?.template_name && item.version === model.data?.template_version);
  const schema: ParameterSchema = template?.parameter_schema ?? {};
  const train = async () => { try {
    if (!model.data?.template_name || !model.data.template_version || !model.data.training_mode) throw new ApiError("validation_failed", "Open a templated model before training");
    const sisa = strategies.data?.items.find((item) => item.name === "sisa" && item.enabled);
    if (model.data.training_mode === "sisa" && !sisa) throw new ApiError("strategy_ineligible", "The SISA strategy is not enabled");
    const out = await api.train({ project_id: projectId, model_id: modelId, dataset_version_id: datasetVersionId, backend_type: "local",
      template_name: model.data.template_name, template_version: model.data.template_version, training_mode: model.data.training_mode,
      ...(sisa && model.data.training_mode === "sisa" ? { strategy_id: sisa.id } : {}),
      params: { ...defaultsFor(schema), ...params, max_iter: 100, shard_delay_ms: 0, shards: model.data.training_mode === "sisa" ? Number(params.shards ?? 4) : 0 } });
    setJob(out.job_id);
  } catch (e) { setError(e as ApiError); } };
  const refreshValidation = async () => { try { setValidation(await api.datasetVersion(datasetVersionId)); } catch (e) { setError(e as ApiError); } };
  return <><PageHead title="Datasets and training" sub="Upload Parquet, wait for validation, then train" /><ErrorNote error={error} />
    <Stepper steps={["Dataset", "Upload", "Validate", "Train"]} current={!datasetId ? 0 : !datasetVersionId ? 1 : validation?.validation_status !== "valid" ? 2 : 3} />
    {!can(session, "operator") ? <div className="empty">Operator access is required.</div> : <div className="grid2">
      <div className="card"><h2>1 · Dataset</h2><Field label="Project"><select className="select" value={projectId} onChange={(e) => setProjectId(e.target.value)}><option value="">Select…</option>{projects.data?.items.map((p) => <option value={p.id} key={p.id}>{p.name}</option>)}</select></Field><Field label="Dataset name"><input className="input" value={datasetName} onChange={(e) => setDatasetName(e.target.value)} /></Field><Btn disabled={!projectId || !datasetName} onClick={() => void createDataset()}>Create</Btn><Field label="Dataset ID"><input className="input mono" value={datasetId} onChange={(e) => setDatasetId(e.target.value)} /></Field></div>
      <div className="card"><h2>2 · Upload version</h2><Field label="Parquet file"><input className="input" type="file" accept=".parquet,application/octet-stream" onChange={(e) => setFile(e.target.files?.[0] ?? null)} /></Field><Field label="Parent version (for append)"><input className="input mono" value={parent} onChange={(e) => setParent(e.target.value)} /></Field><Btn disabled={!datasetId || !file} onClick={() => void upload()}>Upload and validate</Btn><Field label="Dataset version ID"><input className="input mono" value={datasetVersionId} onChange={(e) => setDatasetVersionId(e.target.value)} /></Field></div>
      <div className="card"><h2>3 · Train</h2><Field label="Model ID"><input className="input mono" value={modelId} onChange={(e) => setModelId(e.target.value.trim())} /></Field>
        {model.data && <p className="hint">{model.data.template_name}@{model.data.template_version} · {model.data.training_mode}</p>}
        {template && <ParameterFields schema={schema} values={params} onChange={setParams} omit={model.data?.training_mode === "standard" ? ["shards"] : []} />}
        <Btn kind="primary" disabled={!projectId || !model.data || !datasetVersionId || !template} onClick={() => void train()}>Start training</Btn>{job && <p className="hint">Job <button className="link" onClick={() => go(`jobs/${job}`)}>{job}</button></p>}</div>
      <div className="card"><h2>Validation status</h2><p className="hint">Training remains server-gated until validation is valid.</p>{datasetVersionId && <Btn onClick={() => void refreshValidation()}>Refresh validation</Btn>}
        {validation && <dl className="kv"><dt>Status</dt><dd><Status value={String(validation.validation_status ?? "pending")} /></dd><dt>Summary</dt><dd><pre className="mono wrap">{JSON.stringify(validation.validation_summary ?? {}, null, 2)}</pre></dd></dl>}</div>
    </div>}
  </>;
}
