import { request } from "./client";
import type { AuditRow, Job, Model, ModelVersion, NewRepairInput, Page, Project, Repair, Session, Strategy } from "./types";

const q = (cursor?: string, limit = 50) => `?limit=${limit}${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ""}`;

export const api = {
  login: (email: string, password: string) => request<Session>("POST", "/v1/auth/login", { body: { email, password } }),
  projects: () => request<Page<Project>>("GET", `/v1/projects${q(undefined, 200)}`),
  repairs: (c?: string) => request<Page<Repair>>("GET", `/v1/repair-requests${q(c)}`),
  repair: (id: string) => request<Repair>("GET", `/v1/repair-requests/${id}`),
  createRepair: (b: NewRepairInput) => request<{ id: string; status: string; job_id?: string }>("POST", "/v1/repair-requests", { body: b, idempotent: true }),
  approve: (id: string) => request<void>("POST", `/v1/repair-requests/${id}/approve`),
  reject: (id: string) => request<void>("POST", `/v1/repair-requests/${id}/reject`),
  cancelRepair: (id: string) => request<void>("POST", `/v1/repair-requests/${id}/cancel`),
  jobs: (c?: string) => request<Page<Job>>("GET", `/v1/jobs${q(c)}`),
  job: (id: string) => request<Job>("GET", `/v1/jobs/${id}`),
  cancelJob: (id: string) => request<void>("POST", `/v1/jobs/${id}/cancel`),
  model: (id: string) => request<Model>("GET", `/v1/models/${id}`),
  modelVersions: (id: string) => request<{ items: ModelVersion[] }>("GET", `/v1/models/${id}/versions`),
  promote: (versionId: string) => request<void>("POST", `/v1/model-versions/${versionId}/promote`),
  strategies: () => request<{ items: Strategy[] }>("GET", "/v1/strategies"),
  setStrategy: (id: string, enable: boolean) => request<void>("POST", `/v1/strategies/${id}/${enable ? "enable" : "disable"}`),
  audit: (c?: string) => request<Page<AuditRow>>("GET", `/v1/audit-logs${q(c)}`),
};
