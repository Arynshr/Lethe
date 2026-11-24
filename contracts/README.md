Single source of truth for wire shapes, enums and error codes. Any change: update here first, bump `VERSION`, update Go and Python in one PR. Breaking change = new version, never edit in place.

**v1.1 (Phase 2, additive):** repair statuses/types and new error codes in `enums.json`; `worker/plan.response.schema.json`; job specs `sisa_unlearn.v1` and `evaluate.v1` (see `docs/lethe_implementation.md` §2/§5); `DatasetRef.exclusion`.

**v2.0 (evidence-first MVP):** bounded model-template catalogue; Parquet dataset validation; evaluation kinds,
metric catalogue and interval naming grammar; justification, influence, rule, residual-risk and strategy-ineligibility
enums; linked repair attempts; evidence-report DTO; strategy manifest v2 compatibility and parameter-schema fields.
