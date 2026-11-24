import { request, upload } from "./client";
import type { AuditRow, EligibleStrategy, Evaluation, EvidenceReport, Job, Model, ModelVersion, NewRepairInput, Page, Project, Repair, Session, Strategy } from "./types";

const q = (cursor?: string, limit = 50) => `?limit=${limit}${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ""}`;

export const api = {
  login: (email: string, password: string) => request<Session>("POST", "/v1/auth/login", { body: { email, password } }),
  projects: () => request<Page<Project>>("GET", `/v1/projects${q(undefined, 200)}`),
  createProject: (name: string) => request<{ id: string }>("POST", "/v1/projects", { body: { name } }),
  createDataset: (project_id: string, name: string) => request<{ id: string }>("POST", "/v1/datasets", { body: { project_id, name } }),
  dataset: (id: string) => request<{ id: string; project_id: string; name: string; head_version_id: string | null }>("GET", `/v1/datasets/${id}`),
  datasetVersion: (id: string) => request<Record<string, unknown>>("GET", `/v1/dataset-versions/${id}`),
  uploadDataset: (id: string, file: File, parent?: string) => upload<Record<string, unknown>>(`/v1/datasets/${id}/versions`, file, parent),
  templates: () => request<{ version: string; templates: Array<Record<string, unknown>> }>("GET", "/v1/model-templates"),
  createModel: (body: Record<string, unknown>) => request<{ id: string }>("POST", "/v1/models", { body }),
  train: (body: Record<string, unknown>) => request<{ experiment_id: string; job_id: string; status: string }>("POST", "/v1/experiments", { body, idempotent: true }),
  repairs: (c?: string) => request<Page<Repair>>("GET", `/v1/repair-requests${q(c)}`),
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
  strategies: () => request<{ items: Strategy[] }>("GET", "/v1/strategies"),
  setStrategy: (id: string, enable: boolean) => request<void>("POST", `/v1/strategies/${id}/${enable ? "enable" : "disable"}`),
  audit: (c?: string) => request<Page<AuditRow>>("GET", `/v1/audit-logs${q(c)}`),
};
