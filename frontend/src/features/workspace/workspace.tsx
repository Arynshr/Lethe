import { useState } from "react";
import { ApiError } from "../../api/client";
import { api } from "../../api/endpoints";
import type { Session } from "../../api/types";
import { Btn, ErrorNote, Field, PageHead, Status, Stepper } from "../../components/ui";
import { defaultsFor, ParameterFields } from "../../components/parameter-fields";
import type { ParameterSchema } from "../../api/types";
import { UUID } from "../../lib/format";
import { go } from "../../lib/router";
import { can } from "../../lib/roles";
import { useQuery } from "../../lib/use-query";

export function ProjectsModels({ session }: { session: Session }) {
  const [projectCursor, setProjectCursor] = useState("");
  const projects = useQuery(() => api.projects(projectCursor), [projectCursor]);
  const templates = useQuery(() => api.templates(), []);
  const [projectName, setProjectName] = useState("");
  const [projectId, setProjectId] = useState("");
  const [modelName, setModelName] = useState("");
  const [template, setTemplate] = useState("logreg_softmax@1");
  const [mode, setMode] = useState("standard");
  const [error, setError] = useState<ApiError | null>(null);
  const createProject = async () => { try { await api.createProject(projectName); setProjectName(""); projects.reload(); } catch (e) { setError(e as ApiError); } };
  const createModel = async () => { try { const [template_name, template_version] = template.split("@"); const out = await api.createModel({ project_id: projectId, name: modelName, template_name, template_version, training_mode: mode }); go(`models/${out.id}`); } catch (e) { setError(e as ApiError); } };
  return <><PageHead title="Projects and models" sub="Organize model lineages within a project" />
    <ErrorNote error={error ?? projects.error ?? templates.error} />
    <section className="card" aria-labelledby="projects-heading"><h2 id="projects-heading">Your projects</h2><p className="hint">Choose a project in Models to browse its lineages.</p><ul className="project-list">{(projects.data?.items ?? []).map((p) => <li key={p.id}><span><strong>{p.name}</strong><small>Project workspace</small></span></li>)}</ul>{!projects.loading && !projects.data?.items.length && <p>No projects yet. Create one to get started.</p>}{projects.data?.next_cursor && <Btn onClick={() => setProjectCursor(projects.data!.next_cursor ?? "")}>More projects</Btn>}<a className="btn" href="#/models">Browse models →</a></section>
    {can(session, "operator") && <div className="grid2 section-gap"><div className="card"><h2>New project</h2><Field label="Name"><input className="input" value={projectName} onChange={(e) => setProjectName(e.target.value)} /></Field><Btn kind="primary" disabled={!projectName} onClick={() => void createProject()}>Create project</Btn></div>
      <div className="card"><h2>New model</h2><Field label="Project"><select className="select" value={projectId} onChange={(e) => setProjectId(e.target.value)}><option value="">Select…</option>{projectId && !projects.data?.items.some((p) => p.id === projectId) && <option value={projectId}>Selected project</option>}{projects.data?.items.map((p) => <option value={p.id} key={p.id}>{p.name}</option>)}</select></Field>
        <Field label="Name"><input className="input" value={modelName} onChange={(e) => setModelName(e.target.value)} /></Field>
        <Field label="Template"><select className="select" value={template} onChange={(e) => setTemplate(e.target.value)}>{(templates.data?.templates ?? []).map((t) => <option key={`${String(t.name)}@${String(t.version)}`} value={`${String(t.name)}@${String(t.version)}`}>{String(t.name)}@{String(t.version)}</option>)}</select></Field>
        <Field label="Training mode"><select className="select" value={mode} onChange={(e) => setMode(e.target.value)}><option value="standard">standard</option><option value="sisa">sisa</option></select></Field>
        <Btn kind="primary" disabled={!projectId || !modelName} onClick={() => void createModel()}>Create model</Btn></div></div>}
  </>;
}

export function DataTrain({ session }: { session: Session }) {
  const [projectCursor, setProjectCursor] = useState("");
  const projects = useQuery(() => api.projects(projectCursor), [projectCursor]);
  const templates = useQuery(() => api.templates(), []);
  const strategies = useQuery(() => api.strategies(), []);
  const [projectId, setProjectId] = useState(""); const [datasetName, setDatasetName] = useState("");
  const [datasetId, setDatasetId] = useState(""); const [parent, setParent] = useState(""); const [file, setFile] = useState<File | null>(null);
  const [modelId, setModelId] = useState(""); const [datasetVersionId, setDatasetVersionId] = useState("");
  const [modelCursor, setModelCursor] = useState(""); const [datasetCursor, setDatasetCursor] = useState(""); const [versionCursor, setVersionCursor] = useState("");
  const models = useQuery(() => projectId ? api.models(projectId, modelCursor) : Promise.resolve({ items: [], next_cursor: "" }), [projectId, modelCursor]);
  const datasets = useQuery(() => projectId ? api.datasets(projectId, datasetCursor) : Promise.resolve({ items: [], next_cursor: "" }), [projectId, datasetCursor]);
  const versions = useQuery(() => datasetId ? api.datasetVersions(datasetId, versionCursor) : Promise.resolve({ items: [], next_cursor: "" }), [datasetId, versionCursor]);
  const model = useQuery(() => UUID.test(modelId) ? api.model(modelId) : Promise.resolve(null), [modelId]);
  const [params, setParams] = useState<Record<string, number | string>>({});
  const [validation, setValidation] = useState<Record<string, unknown> | null>(null);
  const [job, setJob] = useState(""); const [error, setError] = useState<ApiError | null>(null);
  const createDataset = async () => { try { const out = await api.createDataset(projectId, datasetName); setDatasetId(out.id); datasets.reload(); } catch (e) { setError(e as ApiError); } };
  const upload = async () => { if (!file) return; try { const out = await api.uploadDataset(datasetId, file, parent || undefined); setDatasetVersionId(String(out.id)); versions.reload(); } catch (e) { setError(e as ApiError); } };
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
    <Stepper steps={["Dataset", "Upload", "Validate", "Train"]} current={!datasetId ? 0 : !datasetVersionId ? 1 : validation?.validation_status !== "valid" && !versions.data?.items.find((v) => v.id === datasetVersionId && v.validation_status === "valid") ? 2 : 3} />
    {!can(session, "operator") ? <div className="empty">Operator access is required.</div> : <div className="grid2">
      <div className="card"><h2>1 · Choose or create a dataset</h2><p className="hint">A dataset belongs to one project. Training uses a validated version of it.</p><Field label="Project"><select className="select" value={projectId} onChange={(e) => { setProjectId(e.target.value); setDatasetId(""); setDatasetVersionId(""); setModelId(""); setDatasetCursor(""); setModelCursor(""); }}><option value="">Select…</option>{projectId && !projects.data?.items.some((p) => p.id === projectId) && <option value={projectId}>Selected project</option>}{projects.data?.items.map((p) => <option value={p.id} key={p.id}>{p.name}</option>)}</select></Field>
        {projects.data?.next_cursor && <Btn onClick={() => setProjectCursor(projects.data!.next_cursor ?? "")}>More projects</Btn>}
        <Field label="Existing dataset"><select className="select" value={datasetId} onChange={(e) => { setDatasetId(e.target.value); setDatasetVersionId(""); setVersionCursor(""); }}><option value="">Choose a dataset</option>{datasetId && !datasets.data?.items.some((d) => d.id === datasetId) && <option value={datasetId}>Selected dataset</option>}{datasets.data?.items.map((d) => <option value={d.id} key={d.id}>{d.name}</option>)}</select></Field>
        {datasets.data?.next_cursor && <Btn onClick={() => setDatasetCursor(datasets.data!.next_cursor ?? "")}>More datasets</Btn>}
        <details><summary>Create a dataset</summary><Field label="Dataset name"><input className="input" value={datasetName} onChange={(e) => setDatasetName(e.target.value)} /></Field><Btn disabled={!projectId || !datasetName} onClick={() => void createDataset()}>Create</Btn></details>
        <details><summary>Use a dataset ID</summary><Field label="Dataset ID"><input className="input mono" value={datasetId} onChange={(e) => setDatasetId(e.target.value.trim())} /></Field></details></div>
      <div className="card"><h2>2 · Choose or upload a version</h2><Field label="Existing version"><select className="select" value={datasetVersionId} onChange={(e) => setDatasetVersionId(e.target.value)}><option value="">Choose a version</option>{datasetVersionId && !versions.data?.items.some((v) => v.id === datasetVersionId) && <option value={datasetVersionId}>Selected version</option>}{versions.data?.items.map((v) => <option value={v.id} key={v.id}>Version {v.version_no} · {v.validation_status}</option>)}</select></Field>
        {versions.data?.next_cursor && <Btn onClick={() => setVersionCursor(versions.data!.next_cursor ?? "")}>More versions</Btn>}
        <p className="hint">Only validated versions can be used for training.</p><Field label="Parquet file"><input className="input" type="file" accept=".parquet,application/octet-stream" onChange={(e) => setFile(e.target.files?.[0] ?? null)} /></Field><details><summary>Append to a parent version</summary><Field label="Parent version (for append)"><input className="input mono" value={parent} onChange={(e) => setParent(e.target.value)} /></Field></details><Btn disabled={!datasetId || !file} onClick={() => void upload()}>Upload and validate</Btn><details><summary>Use a version ID</summary><Field label="Dataset version ID"><input className="input mono" value={datasetVersionId} onChange={(e) => setDatasetVersionId(e.target.value.trim())} /></Field></details></div>
      <div className="card"><h2>3 · Train a model</h2><Field label="Model"><select className="select" value={modelId} onChange={(e) => setModelId(e.target.value)}><option value="">Choose a model</option>{modelId && !models.data?.items.some((m) => m.id === modelId) && <option value={modelId}>Selected model</option>}{models.data?.items.map((m) => <option value={m.id} key={m.id}>{m.name}</option>)}</select></Field>
        {models.data?.next_cursor && <Btn onClick={() => setModelCursor(models.data!.next_cursor ?? "")}>More models</Btn>}
        <details><summary>Use a model ID</summary><Field label="Model ID"><input className="input mono" value={modelId} onChange={(e) => setModelId(e.target.value.trim())} /></Field></details>
        {model.data && <p className="hint">{model.data.template_name}@{model.data.template_version} · {model.data.training_mode}</p>}
        {template && <ParameterFields schema={schema} values={params} onChange={setParams} omit={model.data?.training_mode === "standard" ? ["shards"] : []} />}
        <Btn kind="primary" disabled={!projectId || !model.data || !datasetVersionId || !template} onClick={() => void train()}>Start training</Btn>{job && <p className="hint">Job <button className="link" onClick={() => go(`jobs/${job}`)}>{job}</button></p>}</div>
      <div className="card"><h2>Validation status</h2><p className="hint">Training remains server-gated until validation is valid.</p>{datasetVersionId && <Btn onClick={() => void refreshValidation()}>Refresh validation</Btn>}
        {validation && <dl className="kv"><dt>Status</dt><dd><Status value={String(validation.validation_status ?? "pending")} /></dd><dt>Summary</dt><dd><pre className="mono wrap">{JSON.stringify(validation.validation_summary ?? {}, null, 2)}</pre></dd></dl>}</div>
    </div>}
  </>;
}
