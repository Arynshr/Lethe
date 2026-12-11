# ADR-0013: Gaussian naive Bayes wiring and the `nb_decrement` strategy (completes ADR-0009)

Status: implemented. The guarantee decision (section 3) remains open: the strategy ships stored as `approximate`.

## 1. What is wired
- `contracts/model-templates.json`: `gaussian_nb@1` (standard mode only, <= 128 features, <= 20 classes, <= 5,200 tensor values). The Go registry is catalogue-driven, so no Go template change was needed. The parameter schema carries the same fields as the other templates because the control plane validates them for every template; only `seed` affects naive Bayes (training is a closed-form fit). The UI therefore shows epochs/batch/learning-rate/L2 that are ignored - a template-specific schema needs a Go validation change and is a follow-up.
- Plugin `plugins/unlearning_strategies/nb_decrement` (`lethe-nb-decrement` 1.0.0): subtracts the forgotten train rows' per-class count/sum/sum-of-squares from the base model, refuses to empty a class, validates tensor layout and bounds before use, writes the canonical safetensors model and the cumulative exclusion list, and takes no parameters. It reads exactly the rows the base model was trained on (`read_dataset` is train-only with prior exclusions applied), so every subtracted row was previously added.
- Worker allowlist (`strategies.py`), `pyproject.toml` + `uv.lock` (only the new package added), pytest paths.
- Server guarantee table (`policy.go`): `nb_decrement` path -> `Approximate`. The table is a platform constant, so a worker cannot declare its own path exact.
- Demos: `nb_decrement` is enabled in `demo_setup.sh`/`demo_evidence.sh`; the evidence demo trains and promotes a Gaussian NB model, checks eligibility and guarantee labels, executes `nb_decrement` through the real worker to a pending approval candidate, then rejects that candidate so the shared dataset head remains available for the existing approval scenario.

## 2. Verification
The integration run verifies the worker and plugin suite (164 tests), `make check`, frozen lockfile resolution, and the real-stack evidence demo, including an actual NB unlearning job. Decrement matches retraining on the remaining rows within 1e-9 on statistics and probabilities; repeat output has identical canonical bytes. Refusal tests cover malformed statistics, classes and smoothing as well as incompatible or empty forget sets.

## 3. Open decision: should `nb_decrement` ever be `exact`?
Decrement matches retraining to float64 rounding, not bit-for-bit; lethe.md section 7.5 defines `exact` for SISA with checksum-identical unaffected shards. Options: (a) define `exact` for this path as "within 1e-9 of the reference retrain, shown by the platform evaluation" - needs a server-side rule that checks that evidence before storing `exact`, not just a table flag; (b) keep `approximate`. Until you choose, nothing here can produce `exact`. To switch to (a): new manifest version 1.1.0 with `exact_unlearning: true` (manifests are immutable per version), the policy table entry to `Exact`, and the evidence-based rule plus tests; the stored guarantee must still never be upgraded by anything but the server rule (SEC-DATA-09).

## 4. Consequences
A second template and an exact-style strategy are selectable end to end, honestly labelled approximate. SISA is not offered for this template. Frontend needs no change (schema-driven).
