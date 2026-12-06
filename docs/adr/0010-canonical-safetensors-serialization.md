# ADR-0010: Canonical safetensors serialization

Status: proposed (artifact-format area; needs human review, SEC-ART).

## Context
`safetensors.numpy.save` writes header entries in an internal hash order. Training the same template on the same data
produced 2 distinct byte strings in 30 runs for logreg, MLP and Gaussian NB, so equal models had different SHA-256 checksums.
Artifact checksums are used for integrity (SEC-ART-10) and for SISA's "unaffected shards identical by checksum" check; equality
of independently produced models by checksum was unsound.

## Decision
Add `canonical_save`: standard safetensors layout (readable by the reference loader) with names sorted, data offsets in
sorted order, little-endian data, string-only metadata, fixed-width numeric dtypes only (F32, F64, I32, I64, U8), header padded to 8 bytes.
Used by worker `templates.train`, the plugin common model and SISA. Plugins depend on `ctx` only (and SISA declares no dependency on the common package),
so each package carries an identical copy; a test fails if the copies drift. Extracting a shared package is a packaging decision for the human.

## Consequences
- Same tensors give the same bytes and checksum. Reading is unchanged (`safetensors.numpy.load`); loaders and format restrictions are not relaxed.
- Artifacts written before this change keep their old bytes/checksums and remain valid.
- Tests: 151 worker+plugin tests pass, including 30-run determinism per template, round-trip for all dtypes, big-endian input, rejection of unsupported dtypes/names/metadata, and copy parity.
- Not verified: Go side and real-stack demos. Re-run `make demo-evidence` since checksums of newly trained models now differ in value (not in meaning) from earlier runs.
