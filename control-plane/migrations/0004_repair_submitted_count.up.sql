-- Phase 2 review fix: retain the number of unique forget IDs a request submitted (a count, never the IDs) so /plan can
-- reconcile the worker's classification counts against it before any guarantee is derived (SEC-WRK-05, SEC-DATA-09).
-- NULL (rows created before this migration) is denied at /plan: missing data fails closed (SEC-AUTHZ-07).
-- lethe_app already holds table-level INSERT on repair_requests; the column is never updated, so no UPDATE grant.
ALTER TABLE repair_requests ADD COLUMN submitted_count INT
  CONSTRAINT repair_requests_submitted_count_range CHECK (submitted_count BETWEEN 1 AND 10000);
