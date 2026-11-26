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
  justification_category?: string | null; precheck_outcome?: string | null; attempt_no?: number;
  retry_of_repair_id?: string | null; strategy_params?: Record<string, unknown> | null;
  evaluation?: { metrics: Record<string, number>; advisories: Advisory[]; advisory_only: boolean; note: string };
}
export interface Job {
  id: string; type: string; status: JobStatus; backend_type: "local" | "remote"; attempt: number;
  error_code: string | null; created_at: string; updated_at: string; metrics?: Record<string, number>;
}
export interface Project { id: string; name: string; created_at: string }
export interface ParameterRule {
  type: "integer" | "number" | "enum";
  minimum?: number;
  maximum?: number;
  default?: number | string;
  enum?: string[];
}
export type ParameterSchema = Record<string, ParameterRule>;
export interface ModelTemplate {
  name: string; version: string; task: string; training_modes: string[];
  max_features: number; max_classes: number; max_parameters: number;
  parameter_schema: ParameterSchema;
}
export interface Model { id: string; project_id: string; name: string; current_version_id: string | null; template_name?: string; template_version?: string; training_mode?: string }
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
  justification_category?: "data_subject_request" | "poisoned_data" | "backdoor" | "licence_revoked";
  strategy_id?: string; strategy_params?: Record<string, unknown>; retry_of_repair_id?: string;
  backdoor_probe?: { feature_indices: number[]; values: number[]; target_class: number };
}
export interface EligibleStrategy { id: string; name: string; version: string; eligible: boolean; reason: string | null; stored_guarantee: Guarantee; min_hardware: "cpu" | "gpu"; parameter_schema: ParameterSchema }
export interface Evaluation { job_id: string; evaluation_kind: string; status: string; metrics: Record<string, number>; created_at: string }
export interface EvidenceReport {
  repair: { id: string; status: string; attempt_no: number; attempts_total: number; justification_category: string; required_guarantee: string };
  model: Record<string, unknown>; dataset: Record<string, unknown>; forget_set: Record<string, number | null>;
  profile: Record<string, unknown>; influence_precheck: { outcome: string | null; metrics: Record<string, number> };
  candidate: Record<string, unknown>; reference: { status: string; caveat: string };
  comparison: Array<Record<string, unknown>>; rules: Array<{ id: string; kind: string; state: string; threshold: number }>;
  residual_risk: string[]; attempts: Array<Record<string, unknown>>; statement: string;
}
