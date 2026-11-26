# ADR-0007 — Bounded model templates, CPU strategies and MVP browser UI

Status: **accepted** (human approval recorded 2026-11-24; `spec_upgrade.md` A-2, A-5, A-10–A-13).

## Decision

Lethe installs two immutable tabular-classification templates: `logreg_softmax@1` and `mlp_small@1`. Training uses
the in-house, bounded numpy implementations shared by training, unlearning and the evaluation-only oracle. Models
are fixed to `standard` or `sisa`; parameters, seeds, epochs and resource limits are validated against server-owned
schemas. Datasets are Parquet and validation executes as a fenced worker evaluation job.

The existing SISA strategy is reused. Immutable `gradient_reversal@1.0.0` and `fisher_diag@1.0.0` implementations
are build-time installed and initially disabled. Both are CPU-bounded and always approximate. `fine_tune` and
`full_retrain` remain unavailable stubs; the UI displays the server-provided `requires_gpu` reason.

## Testing and UI

Hypothesis is approved for `DataReader` properties, Vitest for component tests, and Playwright for browser e2e.
The nine MVP screens, schema-driven parameter forms, required read projections and `make demo-setup` are approved.
The client keeps its dependency-free router and treats server policy as authoritative. It never renders, logs or
persists forget IDs.

No chart or UI framework is added. Evidence uses semantic tables, meters and existing CSS. The SPA remains a
static Vite build embedded by the Go binary with the existing CSP and session-storage authentication model.
