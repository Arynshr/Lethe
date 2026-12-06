# Lethe demo assets v2 (realistic validation pack)

Synthetic, seeded, no downloads. Deps: numpy + pyarrow only.

    python tools/generate_demo_assets.py assets          # regenerate (deterministic, SHA256SUMS included)
    python tools/validate_assets.py assets --seeds 5 --strict   # oracle: realism + bands -> assets/calibration/

## Layout
- `datasets/` 6 Parquet sets: blobs_clean, nonlinear_clean, blobs_backdoor, highdim_labelflip, nonlinear_backdoor, imbalanced_hard
- `forget-sets/<dataset>/` ID files: backdoor_all, labelflip_all, mixed_50pct, diluted_25/10pct, clean_random_n200, clean_tiny_n3, valtest_only_n30, partial_unknown_20pct
- `negative/` 15 invalid/edge Parquets + `expected.json`; `negative-forget-sets/` empty, control-char, oversize ID, 10,001 IDs, duplicates
- `scenarios.json` S1-S15 (dataset, model, params, forget set, category, probe, expected behaviour)
- `calibration/` expected-bands.json (base vs reference retrain, multi-seed), detection_vs_poison_fraction.json, dilution.json, REPORT.md
- `ground-truth/` poison IDs + trigger. Test-only: gitignore, never log or commit.

## Assertion policy
Assert directions and bands from `expected-bands.json`, never point values. A candidate should sit between the reference band and the base band. `noise_floor_tv` is the retrain-divergence floor: a candidate-to-reference gap below it is indistinguishable from seed noise.
`hidden_units` (MLP) and the `shards` parameter name are assumed; confirm against `GET /v1/model-templates` parameter_schema, and clamp S8 to the server caps.
