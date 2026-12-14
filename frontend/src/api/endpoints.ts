import { request, upload } from "./client";
import type { AdminUser, AdminWorker, AuditRow, BrowseDataset, BrowseDatasetVersion, DriftEvent, EligibleStrategy, Evaluation, EvidenceReport, Job, Model, ModelTemplate, ModelVersion, NewRepairInput, OverviewData, Page, Project, Repair, Session, Strategy } from "./types";

const q = (cursor?: string, limit = 50) => `?limit=${limit}${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ""}`;

export const api = {
  login: (email: string, password: string) => request<Session>("POST", "/v1/auth/login", { body: { email, password } }),
  projects: (cursor?: string) => request<Page<Project>>("GET", `/v1/projects${q(cursor, 200)}`),
  overview: () => request<OverviewData>("GET", "/v1/overview"),
  models: (projectId: string, cursor?: string) => request<Page<Model>>("GET", `/v1/models?project_id=${encodeURIComponent(projectId)}&limit=200${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ""}`),
  datasets: (projectId: string, cursor?: string) => request<Page<BrowseDataset>>("GET", `/v1/datasets?project_id=${encodeURIComponent(projectId)}&limit=200${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ""}`),
  datasetVersions: (datasetId: string, cursor?: string) => request<Page<BrowseDatasetVersion>>("GET", `/v1/datasets/${datasetId}/versions${q(cursor, 200)}`),
  createProject: (name: string) => request<{ id: string }>("POST", "/v1/projects", { body: { name } }),
  createDataset: (project_id: string, name: string) => request<{ id: string }>("POST", "/v1/datasets", { body: { project_id, name } }),
  dataset: (id: string) => request<{ id: string; project_id: string; name: string; head_version_id: string | null }>("GET", `/v1/datasets/${id}`),
  datasetVersion: (id: string) => request<Record<string, unknown>>("GET", `/v1/dataset-versions/${id}`),
  driftEvents: (project: string, model: string) =>
    request<{ items: DriftEvent[]; next_cursor: string }>("GET", `/v1/drift-events?project_id=${encodeURIComponent(project)}&model_id=${encodeURIComponent(model)}&limit=50`),
  uploadDriftBatch: (project: string, model: string, file: File) =>
    upload<Record<string, unknown>>(`/v1/drift-events?project_id=${encodeURIComponent(project)}&model_id=${encodeURIComponent(model)}`, file),
  uploadDataset: (id: string, file: File, parent?: string) => upload<Record<string, unknown>>(`/v1/datasets/${id}/versions`, file, parent),
  templates: () => request<{ version: string; templates: ModelTemplate[] }>("GET", "/v1/model-templates"),
  createModel: (body: Record<string, unknown>) => request<{ id: string }>("POST", "/v1/models", { body }),
  train: (body: Record<string, unknown>) => request<{ experiment_id: string; job_id: string; status: string }>("POST", "/v1/experiments", { body, idempotent: true }),
  repairs: (c?: string, status?: "pending_approval") => request<Page<Repair>>("GET", `/v1/repair-requests${q(c)}${status ? `&status=${status}` : ""}`),
  repair: (id: string) => request<Repair>("GET", `/v1/repair-requests/${id}`),
  evidence: (id: string) => request<EvidenceReport>("GET", `/v1/repair-requests/${id}/evidence`),
  createRepair: (b: NewRepairInput) => request<{ id: string; status: string; job_id?: string }>("POST", "/v1/repair-requests", { body: b, idempotent: true }),
  approve: (id: string) => request<void>("POST", `/v1/repair-requests/${id}/approve`),
  reject: (id: string) => request<void>("POST", `/v1/repair-requests/${id}/reject`),
  cancelRepair: (id: string) => request<void>("POST", `/v1/repair-requests/${id}/cancel`),
  jobs: (c?: string) => request<Page<Job>>("GET", `/v1/jobs${q(c)}`),
  job: (id: string) => request<Job>("GET", `/v1/jobs/${id}`),
  cancelJob: (id: string) => request<void>("POST", `/v1/jobs/${id}/cancel`),
  model: (id: string) => request<Model>("GET", `/v1/models/${id}`),
  modelVersions: (id: string) => request<{ items: ModelVersion[] }>("GET", `/v1/models/${id}/versions`),
  evaluations: (id: string) => request<{ items: Evaluation[] }>("GET", `/v1/model-versions/${id}/evaluations`),
  eligibleStrategies: (id: string, guarantee = "any") => request<{ items: EligibleStrategy[] }>("GET", `/v1/model-versions/${id}/eligible-strategies?required_guarantee=${guarantee}`),
  promote: (versionId: string) => request<void>("POST", `/v1/model-versions/${versionId}/promote`),
  users: (cursor?: string) => request<{ items: AdminUser[]; next_cursor: string }>("GET", `/v1/users${q(cursor, 200)}`),
  createUser: (body: { email: string; password: string; role: string }) => request<{ id: string }>("POST", "/v1/users", { body }),
  workers: (cursor?: string) => request<{ items: AdminWorker[]; next_cursor: string }>("GET", `/v1/workers${q(cursor, 200)}`),
  createWorker: (body: { name: string; backend_type: string }) => request<{ id: string; token: string }>("POST", "/v1/workers", { body }),
  rotateWorker: (id: string) => request<{ token: string }>("POST", `/v1/workers/${id}/rotate`),
  revokeWorker: (id: string) => request<void>("POST", `/v1/workers/${id}/revoke`),
  strategies: () => request<{ items: Strategy[] }>("GET", "/v1/strategies"),
  setStrategy: (id: string, enable: boolean) => request<void>("POST", `/v1/strategies/${id}/${enable ? "enable" : "disable"}`),
  audit: (c?: string) => request<Page<AuditRow>>("GET", `/v1/audit-logs${q(c)}`),
};
