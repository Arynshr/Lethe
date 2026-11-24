-- Phase 1: strategy registry (lethe_implementation.md §2). Manifests are immutable: lethe_app may only UPDATE (enabled).

CREATE TABLE unlearning_strategies (
  id UUID PRIMARY KEY,
  name TEXT NOT NULL, version TEXT NOT NULL, api_version TEXT NOT NULL,
  manifest JSONB NOT NULL CHECK (pg_column_size(manifest) <= 32768),
  enabled BOOLEAN NOT NULL DEFAULT false,
  registered_by UUID NOT NULL REFERENCES workers(id),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (name, version)
);
ALTER TABLE jobs ADD COLUMN strategy_id UUID REFERENCES unlearning_strategies(id);
GRANT SELECT, INSERT ON unlearning_strategies TO lethe_app;
GRANT UPDATE (enabled) ON unlearning_strategies TO lethe_app;
