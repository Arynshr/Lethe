# ADR-0011: Immutable evidence snapshot at approval (roadmap item 2)

Status: implemented; migration, route, and audit key integrated under the v6 upgrade request.

## Decision
When a forget repair is approved, the evidence report for the completed decision is stored once, in the same transaction as the decision. It is built after the status transition, so its status is `completed`.
- Migration `0008_evidence_snapshot`: `repair_requests.evidence_snapshot TEXT` (exact canonical JSON, <= 64 KiB) and `evidence_snapshot_sha256 BYTEA` (32 bytes). Constraints: both or neither; only `completed` `forget` repairs; a write-once trigger refuses any change or clearing. `lethe_app` gets column-level UPDATE on those two columns only.
- Text, not JSONB, so the digest can be re-verified byte for byte (JSONB normalizes). The digest is verified on every read; mismatch -> `artifact_corrupt` (SEC-ART-10).
- `Service.Approve` calls `recordSnapshot` after the status transition, using `buildEvidence` over the transaction's own reads. Failure (including oversize) aborts the approval (fail closed).
- `GET /v1/repair-requests/{id}/evidence/snapshot` (operator): `{repair_id, sha256, snapshot}`; 404 until approved.
- The `forget_applied` audit entry gains the key `evidence_sha256` (hex digest only).
- The snapshot is the existing allowlisted evidence DTO plus `{"snapshot": {"version": "1", "kind": "approval"}}`: no URIs, sample IDs, reason, payloads, hashes of data or lease data.

## Consequences
- Verified locally: `go build ./...`, `go test ./...`, `make check` (including migration down/up and database integration tests), and `make demo-evidence`. The demo checks pre-approval absence, approved content, replay stability, the audit digest, and the sample-ID canary.
- Rollback/drift repairs do not get snapshots (their evidence is not a forget report); a later ADR can extend.
- Existing completed repairs have no snapshot (404); there is no backfill because their approval-time state is unrecoverable.
