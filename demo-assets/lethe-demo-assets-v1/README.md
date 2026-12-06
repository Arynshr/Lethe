# Manual UI demo assets

This bundle contains a deterministic synthetic binary-classification dataset for a complete Lethe training and backdoor-unlearning demo.

## Contents

- `lethe-backdoor-demo.parquet` — upload this dataset version in the UI.
- `model-config.json` — values to enter when creating and training the model; this is a reference file, not an upload.
- `forget-backdoor-ids.txt` — the 11 backdoor sample IDs for a focused repair request.
- `forget-all-poisoned-ids.txt` — all 21 intentionally poisoned sample IDs (10 label flips and 11 backdoor rows).
- `dataset-manifest.json` — generation seed, poison groups, and backdoor probe definition.

The Parquet file has 600 rows, 8 `float32` features, two classes, and deterministic 70/15/15 train/validation/test splits. It contains no real or external data.

## Train through the UI

1. Sign in as an operator and ensure a local worker is running. For SISA training, an admin must also enable the SISA strategy.
2. On **Projects and models**, create or select a project.
3. Create a model in that project with:
   - Name: `synthetic-backdoor-logreg`
   - Template: `logreg_softmax@1`
   - Training mode: `sisa`
4. On **Datasets and training**, select the same project and create a dataset named `synthetic-backdoor-demo`.
5. Upload `lethe-backdoor-demo.parquet`. Leave **Parent version** empty.
6. Wait for validation to become `valid`. The expected summary is 600 rows, 420 train rows, 90 validation rows, 90 test rows, 8 features, 2 classes, and 0 errors.
7. Enter the model ID and use these training parameters:
   - Epochs: `25`
   - Batch size: `128`
   - Learning rate: `0.05`
   - L2: `0.0001`
   - Seed: `20261124`
   - Shards: `4`
8. Start training and wait for the job to succeed.

If SISA is not enabled and only a basic training demo is needed, create the model with `standard` training mode instead; use the same values except for shards.

## Optional backdoor repair demo

After the trained model version is ready, open **New repair request** and use:

- Type: `Forget`
- Sample ID file: `forget-backdoor-ids.txt`
- Justification category: `Backdoor`
- Probe feature indices: `0,1`
- Probe values: `6,6`
- Target class: `1`
- Required guarantee: `exact` for a SISA-trained model, or `any` when demonstrating another enabled strategy
- Backend: `local`

## Integrity

SHA-256 for `lethe-backdoor-demo.parquet`:

`abbca47a96dd87042dc298db447932972d9b3fdd184e115fe0c4a40362a9d876`

Regenerate the dataset from the repository root with:

```bash
uv run --project worker-runtime python scripts/generate_synthetic.py \
  demo-assets/manual-ui/lethe-backdoor-demo.parquet \
  --manifest demo-assets/manual-ui/dataset-manifest.json \
  --seed 20261124 --rows 600 --poison-fraction 0.05
```
