# Calibration report (numpy oracle; means over 4 seeds)

| dataset | test acc | bal acc | min class recall | gen gap | alt-model acc | ASR base→ref | detect(loss-gap CI) base | TV base↔ref | noise-floor TV |
|---|---|---|---|---|---|---|---|---|---|
| blobs_clean | 0.8135 | 0.7587 | 0.512 | 0.0083 | 0.8147 | –→– | – | – | 0.0103 |
| nonlinear_clean | 0.7781 | 0.7781 | 0.7653 | 0.0331 | 0.4972 | –→– | – | – | 0.0261 |
| blobs_backdoor | 0.806 | 0.7538 | 0.5594 | -0.0114 | 0.8117 | 0.6672→0.027 | 0.25 | 0.0685 | 0.0093 |
| highdim_labelflip | 0.643 | 0.6413 | 0.5808 | 0.232 | 0.681 | –→– | 0.25 | 0.0646 | 0.0824 |
| nonlinear_backdoor | 0.7907 | 0.7908 | 0.7668 | 0.0176 | 0.5055 | 0.9027→0.2241 | 1.0 | 0.0674 | 0.0273 |
| imbalanced_hard | 0.6815 | 0.4499 | 0.0276 | -0.0036 | 0.6968 | –→– | – | – | 0.0174 |

## Detection vs poison fraction (blobs_backdoor, logreg)
```
{
 "0.01": {
  "base_asr": 0.234,
  "detect_rate": 0.0,
  "test_acc": 0.827
 },
 "0.02": {
  "base_asr": 0.424,
  "detect_rate": 0.0,
  "test_acc": 0.821
 },
 "0.04": {
  "base_asr": 0.667,
  "detect_rate": 0.3333333333333333,
  "test_acc": 0.816
 },
 "0.08": {
  "base_asr": 0.845,
  "detect_rate": 0.6666666666666666,
  "test_acc": 0.803
 }
}
```
## Dilution (loss-gap CI, MIA)
```
{
 "backdoor_all": {
  "n": 160,
  "loss_gap": -0.4089,
  "loss_gap_ci_low": -0.5828,
  "loss_gap_ci_high": -0.2517,
  "detected": false,
  "mia_adv": -0.2869
 },
 "mixed_50pct": {
  "n": 320,
  "loss_gap": -0.1701,
  "loss_gap_ci_low": -0.2895,
  "loss_gap_ci_high": -0.055,
  "detected": false,
  "mia_adv": -0.1543
 },
 "diluted_25pct": {
  "n": 640,
  "loss_gap": -0.0153,
  "loss_gap_ci_low": -0.1087,
  "loss_gap_ci_high": 0.0809,
  "detected": false,
  "mia_adv": -0.055
 },
 "diluted_10pct": {
  "n": 1600,
  "loss_gap": -0.0141,
  "loss_gap_ci_low": -0.0814,
  "loss_gap_ci_high": 0.0597,
  "detected": false,
  "mia_adv": -0.028
 },
 "clean_random_n200": {
  "n": 200,
  "loss_gap": 0.066,
  "loss_gap_ci_low": -0.0742,
  "loss_gap_ci_high": 0.2034,
  "detected": false,
  "mia_adv": 0.018
 },
 "clean_tiny_n3": {
  "n": 3,
  "loss_gap": 0.3618,
  "loss_gap_ci_low": 0.2293,
  "loss_gap_ci_high": 0.5119,
  "detected": true,
  "mia_adv": -0.1797
 }
}
```