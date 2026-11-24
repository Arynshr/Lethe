// Mirrors response DTO allowlists in control-plane/internal/api. Update contracts/ first on wire changes.
export type Role = "viewer" | "operator" | "admin";
export type Guarantee = "exact" | "approximate";
export type JobStatus = "queued" | "running" | "stale" | "failed" | "succeeded" | "cancelled";
export type RepairStatus =
  | "pending" | "strategy_selected" | "running" | "evaluating" | "pending_approval"
  | "completed" | "rejected" | "cancelled" | "infeasible" | "failed";

export interface Page<T> { items: T[]; next_cursor?: string }
export interface Session { token: string; role: Role; user_id: string; expires_at: string }

export interface Advisory { name: string; value: number; limit: number; available: boolean; pass: boolean }
export interface Repair {
  id: string; type: "forget" | "rollback" | "drift"; status: RepairStatus;
  project_id: string; target_model_id: string; base_model_version_id: string;
  rollback_to_version_id: string | null; strategy_id: string | null;
  required_guarantee: "exact" | "any"; guarantee: Guarantee | null; path_taken: string | null;
  infeasible_code: string | null;
  unknown_count: number | null; already_forgotten_count: number | null; forgotten_count: number | null;
  candidate_model_version_id: string | null; candidate_dataset_version_id: string | null;
  requested_by: string; approved_by: string | null; approved_at?: string; created_at: string;
  approximate: boolean; reason?: string; summary?: string;
  evaluation?: { metrics: Record<string, number>; advisories: Advisory[]; advisory_only: boolean; note: string };
}
export interface Job {
  id: string; type: string; status: JobStatus; backend_type: "local" | "remote"; attempt: number;
  error_code: string | null; created_at: string; updated_at: string; metrics?: Record<string, number>;
}
export interface Project { id: string; name: string; created_at: string }
export interface Model { id: string; project_id: string; name: string; current_version_id: string | null }
export interface ModelVersion {
  id: string; model_id: string; version_no: number; status: string;
  guarantee: Guarantee | null; path_taken: string | null; checksum: string | null; created_at: string;
}
export interface Strategy {
  id: string; name: string; version: string; api_version: string; enabled: boolean;
  exact_unlearning: boolean; min_hardware: "cpu" | "gpu";
  created_at: string;
}
export interface AuditRow {
  id: string; actor_id: string | null; action: string; resource_type: string;
  resource_id: string | null; metadata: unknown; created_at: string;
}
export interface NewRepairInput {
  type: "forget" | "rollback"; project_id: string; model_id: string; ids?: string[];
  rollback_to_version_id?: string; required_guarantee: "exact" | "any"; reason?: string; backend_type: "local" | "remote";
}
