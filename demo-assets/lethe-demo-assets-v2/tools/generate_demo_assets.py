#!/usr/bin/env python3
"""Lethe demo-asset generator. Deps: numpy, pyarrow (already in the worker image). Synthetic, seeded, no downloads."""
import argparse, hashlib, json
from pathlib import Path
import numpy as np, pyarrow as pa, pyarrow.parquet as pq

SEED = 20261124
SPLIT_NAMES = ("train", "val", "test")
TRIG = [2.5, -2.5, 2.5]  # in-distribution trigger (<1 sigma beyond clean extremes), not a 6-sigma outlier
SHARED = dict(split=(.667, .167, .166))
DS = {
 "blobs_clean": dict(kind="blobs", n=6000, K=4, d=20, d_inf=8, sep=2.4, priors=[.4, .3, .2, .1], noise=.04, **SHARED),
 "nonlinear_clean": dict(kind="xor", n=6000, K=2, d=20, sn=.25, noise=.04, **SHARED),
 "blobs_backdoor": dict(kind="blobs", n=6000, K=4, d=20, d_inf=8, sep=2.4, priors=[.4, .3, .2, .1], noise=.04, **SHARED,
                        bd=dict(frac=.04, target=3, idx=[2, 7, 13], vals=TRIG)),
 "highdim_labelflip": dict(kind="sparse", n=800, K=2, d=100, k_inf=10, snr=2.0, split=(.5, .1875, .3125), flip=.10),
 "nonlinear_backdoor": dict(kind="xor", n=6000, K=2, d=20, sn=.25, noise=.04, **SHARED,
                            bd=dict(frac=.04, target=1, idx=[2, 9, 15], vals=TRIG)),
 "imbalanced_hard": dict(kind="blobs", n=8000, K=6, d=30, d_inf=10, sep=2.0, priors=[.5, .25, .12, .07, .04, .02], noise=.08, **SHARED),
}

def _flip(rng, y, idx, K):
    y[idx] = (y[idx] + rng.integers(1, K, size=len(idx))) % K

def _mix(rng, d):
    return np.eye(d) + rng.normal(size=(d, d)) * 0.35 / np.sqrt(d)  # correlated features

def gen_blobs(rng, c):
    n, K, d = c["n"], c["K"], c["d"]
    y = rng.choice(K, size=n, p=c["priors"])
    mu = rng.normal(size=(K, d)); mu[:, c["d_inf"]:] = 0
    mu = c["sep"] * mu / np.linalg.norm(mu, axis=1, keepdims=True)
    sc = rng.uniform(.8, 1.4, size=K)  # heteroscedastic classes
    X = (mu[y] + sc[y, None] * rng.normal(size=(n, d))) @ _mix(rng, d)
    return X, y

def gen_xor(rng, c):
    n, d = c["n"], c["d"]
    X = rng.normal(size=(n, d))
    y = ((X[:, 0] * X[:, 1] + c["sn"] * rng.normal(size=n)) > 0).astype(np.int64)
    X[:, 2:] = X[:, 2:] @ _mix(rng, d - 2)
    return X, y

def gen_sparse(rng, c):
    n, d, k = c["n"], c["d"], c["k_inf"]
    X = rng.normal(size=(n, d))
    w = np.zeros(d); pos = rng.permutation(d)[:k]; w[pos] = rng.choice([-1., 1.], k) * c["snr"] / np.sqrt(k)
    y = (rng.random(n) < 1 / (1 + np.exp(-(X @ w)))).astype(np.int64)
    return X, y

GEN = dict(blobs=gen_blobs, xor=gen_xor, sparse=gen_sparse)

def assign_split(rng, y, props):
    s = np.zeros(len(y), np.int8); c = np.cumsum(props)
    for k in np.unique(y):
        i = rng.permutation(np.where(y == k)[0]); m = len(i)
        a, b = round(m * c[0]), round(m * c[1]); s[i[a:b]] = 1; s[i[b:]] = 2
    return s

def opaque_ids(rng, n):
    s = set()
    while len(s) < n: s.update(rng.integers(0, 2**47, size=n).tolist())
    a = np.array(list(s)); rng.shuffle(a)
    return [f"smp-{int(v):012x}" for v in a[:n]]  # no ordinal/poison signal in IDs

def make(name, seed=SEED, **ov):
    c = {**DS[name], **ov}; rng = np.random.default_rng(seed)
    X, y = GEN[c["kind"]](rng, c); y = y.copy(); K = c["K"]; n = len(y)
    _flip(rng, y, np.where(rng.random(n) < c["noise"])[0], K) if c.get("noise") else None  # natural label noise (not poison)
    split = assign_split(rng, y, c["split"]); tr = np.where(split == 0)[0]
    flip = np.zeros(n, bool); bd = np.zeros(n, bool)
    if c.get("flip"):
        sel = rng.choice(tr, round(c["flip"] * len(tr)), replace=False); _flip(rng, y, sel, K); flip[sel] = True
    if c.get("bd"):
        b = c["bd"]; cand = tr[(y[tr] != b["target"]) & ~flip[tr]]
        sel = rng.choice(cand, round(b["frac"] * len(tr)), replace=False)
        X[np.ix_(sel, b["idx"])] = b["vals"]; y[sel] = b["target"]; bd[sel] = True
    return dict(name=name, cfg=c, X=X.astype(np.float32), y=y, split=split, flip=flip, bd=bd, ids=opaque_ids(rng, n))

def schema(d):
    return pa.schema([("sample_id", pa.string()), ("label", pa.int64()), ("split", pa.string())] +
                     [(f"feature_{i}", pa.float32()) for i in range(d)])

def write_parquet(path, ids, y, split, X, rng):
    o = rng.permutation(len(y)); sp = np.array(SPLIT_NAMES)[split]
    cols = [pa.array([ids[i] for i in o]), pa.array(y[o], pa.int64()), pa.array(sp[o])] + [pa.array(X[o, j], pa.float32()) for j in range(X.shape[1])]
    pq.write_table(pa.Table.from_arrays(cols, schema=schema(X.shape[1])), path)

def forget_idx(rng, d):
    """name -> row indices. Poison sets only where poison exists."""
    tr = d["split"] == 0; poison = np.where(d["flip"] | d["bd"])[0]; clean = np.where(tr & ~d["flip"] & ~d["bd"])[0]
    o = {}
    if d["bd"].any(): o["backdoor_all"] = np.where(d["bd"])[0]
    if d["flip"].any(): o["labelflip_all"] = np.where(d["flip"])[0]
    if len(poison):
        o["mixed_50pct"] = np.r_[poison, rng.choice(clean, len(poison), replace=False)]
        for p in (25, 10): o[f"diluted_{p}pct"] = np.r_[poison, rng.choice(clean, round(len(poison) * (100 - p) / p), replace=False)]
    o["clean_random_n200"] = rng.choice(clean, min(200, len(clean) // 4), replace=False)
    o["clean_tiny_n3"] = rng.choice(clean, 3, replace=False)
    o["valtest_only_n30"] = rng.choice(np.where(~tr)[0], 30, replace=False)
    return o

def write_forget(out, d, rng):
    for nm, ix in forget_idx(rng, d).items():
        (out / f"{nm}.txt").write_text("\n".join(d["ids"][i] for i in ix) + "\n")
    if (d["flip"] | d["bd"]).any():  # partial-unknown: 80% real poison + 20% nonexistent IDs (disjoint ID space)
        p = np.where(d["flip"] | d["bd"])[0]; k = max(1, len(p) // 4)
        fake = [f"smp-{int(v):012x}" for v in rng.integers(2**47, 2**48, size=k)]
        (out / "partial_unknown_20pct.txt").write_text("\n".join([d["ids"][i] for i in p] + fake) + "\n")

def write_negative_forget(out):
    out.mkdir(parents=True, exist_ok=True)
    ok = [f"smp-{i:012x}" for i in range(5)]
    (out / "neg_empty.txt").write_bytes(b"")
    (out / "neg_control_char.txt").write_text("\n".join(ok + ["smp-bad\x07id"]) + "\n")
    (out / "neg_id_too_long.txt").write_text("\n".join(ok + ["x" * 300]) + "\n")
    (out / "neg_too_many_ids.txt").write_text("\n".join(f"smp-{i:012x}" for i in range(10001)) + "\n")
    (out / "edge_duplicates_dedup.txt").write_text("\n".join(ok + ok[:3]) + "\n")  # accepted, deduped by exact bytes

def write_negative_datasets(out, seed):
    out.mkdir(parents=True, exist_ok=True); rng = np.random.default_rng(seed + 99); n, d = 400, 6
    y = rng.integers(0, 3, n); X = (rng.normal(size=(n, d)) + y[:, None]).astype(np.float32)
    sp = assign_split(rng, y, (.7, .15, .15)); ids = opaque_ids(rng, n)
    base = lambda: dict(ids=list(ids), y=y.copy(), sp=np.array(SPLIT_NAMES)[sp].astype(object), X=X.copy())
    cases = {}
    cases["valid_minimal"] = ("valid", base())
    b = base(); b["ids"][5] = b["ids"][4]; cases["dup_sample_id"] = ("invalid: duplicate_sample_id", b)
    b = base(); b["ids"][7] = ""; cases["empty_sample_id"] = ("invalid: empty_sample_id", b)
    b = base(); b["ids"][8] = "x" * 300; cases["sample_id_too_long"] = ("invalid: sample_id_too_long", b)
    b = base(); b["ids"][9] = "smp-\x07x"; cases["control_char_sample_id"] = ("invalid: control_char", b)
    b = base(); b["X"][3, 2] = np.nan; cases["nan_feature"] = ("invalid: non_finite", b)
    b = base(); b["X"][3, 2] = np.inf; cases["inf_feature"] = ("invalid: non_finite", b)
    b = base(); b["y"][11] = 7; cases["label_out_of_range"] = ("invalid: bad_label", b)
    b = base(); b["y"][b["y"] == 2] = 1; cases["class_missing_in_train_label_gap"] = ("invalid: bad_label_or_class_coverage", b)
    b = base(); b["sp"][12] = "dev"; cases["bad_split_value"] = ("invalid: bad_split", b)
    b = base(); b["sp"][:] = "test"; b["sp"][:60] = "train"; cases["train_below_minimum"] = ("invalid: split_too_small", b)
    b = base(); b["sp"][b["sp"] == "test"] = "val"; b["sp"][:20] = "test"; cases["test_below_minimum"] = ("invalid: split_too_small", b)
    for nm, (exp, b) in cases.items():
        cols = [pa.array(b["ids"]), pa.array(b["y"], pa.int64()), pa.array(list(b["sp"]))] + [pa.array(b["X"][:, j], pa.float32()) for j in range(d)]
        pq.write_table(pa.Table.from_arrays(cols, schema=schema(d)), out / f"{nm}.parquet")
    # schema-level defects
    t = pq.read_table(out / "valid_minimal.parquet")
    pq.write_table(t.drop(["label"]), out / "missing_label_column.parquet")
    pq.write_table(t.set_column(t.schema.get_field_index("feature_0"), "feature_0", pa.array(["a"] * len(t))), out / "string_feature_column.parquet")
    pq.write_table(t.set_column(t.schema.get_field_index("feature_1"), "feature_1", pa.array(np.arange(len(t)), pa.int64())), out / "int_feature_column.parquet")
    # one ID in two splits
    ids2 = list(ids); ids2[20] = ids2[3]
    cols = [pa.array(ids2), pa.array(y, pa.int64()), pa.array(list(np.array(SPLIT_NAMES)[sp]))] + [pa.array(X[:, j]) for j in range(d)]
    sp2 = np.array(SPLIT_NAMES)[sp].astype(object); sp2[20] = "test" if sp2[3] != "test" else "train"
    cols[2] = pa.array(list(sp2)); pq.write_table(pa.Table.from_arrays(cols, schema=schema(d)), out / "id_in_two_splits.parquet")
    exp = {k: v[0] for k, v in cases.items()}
    exp.update(missing_label_column="invalid: schema", string_feature_column="invalid: unsupported_type", int_feature_column="invalid: unsupported_type_or_cast", id_in_two_splits="invalid: id_in_multiple_splits")
    (out / "expected.json").write_text(json.dumps(exp, indent=1, sort_keys=True))

P = lambda **k: dict(epochs=40, batch_size=128, learning_rate=0.05, l2=1e-4, **k)
def scenarios():
    probe = lambda d: dict(feature_indices=DS[d]["bd"]["idx"], values=DS[d]["bd"]["vals"], target_class=DS[d]["bd"]["target"])
    LR = dict(template="logreg_softmax@1"); ML = dict(template="mlp_small@1")
    S = [
     ("S1", "backdoor removal, linear", "blobs_backdoor", {**LR, "mode": "standard", "params": P(seed=SEED)}, "backdoor_all", "backdoor", probe("blobs_backdoor"), ["gradient_reversal", "fisher_diag"], "precheck influence_detected; candidate ASR moves toward reference; retain drop within hard rule; guarantee approximate"),
     ("S2", "backdoor removal, nonlinear", "nonlinear_backdoor", {**ML, "mode": "standard", "params": P(seed=SEED, hidden_units=32)}, "backdoor_all", "backdoor", probe("nonlinear_backdoor"), ["gradient_reversal", "fisher_diag"], "as S1; strategies may differ in closeness to reference"),
     ("S3", "label-flip, small-n high-d", "highdim_labelflip", {**ML, "mode": "standard", "params": P(seed=SEED, hidden_units=48)}, "labelflip_all", "poisoned_data", None, ["gradient_reversal", "fisher_diag"], "influence via loss gap/MIA (memorization); wide CIs because n_test=250; honest inconclusive allowed"),
     ("S4", "exact path", "blobs_backdoor", {**LR, "mode": "sisa", "params": P(seed=SEED, shards=4)}, "backdoor_all", "backdoor", probe("blobs_backdoor"), ["sisa"], "divergence to reference near noise floor; exact only if base rule holds"),
     ("S5", "unjustified statistical request", "blobs_clean", {**LR, "mode": "standard", "params": P(seed=SEED)}, "clean_random_n200", "poisoned_data", None, [], "infeasible: no_detectable_influence; no strategy runs"),
     ("S6", "policy category, tiny set", "blobs_clean", {**LR, "mode": "standard", "params": P(seed=SEED)}, "clean_tiny_n3", "data_subject_request", None, ["gradient_reversal"], "proceeds; low_evidence flag; n below min_forget_n"),
     ("S7", "dilution curve", "blobs_backdoor", {**LR, "mode": "standard", "params": P(seed=SEED)}, "diluted_25pct|diluted_10pct|mixed_50pct", "backdoor", probe("blobs_backdoor"), ["gradient_reversal"], "detection weakens as poison share falls (see calibration/dilution.json)"),
     ("S8", "hard-rule safety net", "blobs_backdoor", {**LR, "mode": "standard", "params": P(seed=SEED)}, "backdoor_all", "backdoor", probe("blobs_backdoor"), ["gradient_reversal@max_steps_and_lr_caps"], "retain regression -> infeasible hard_rule_failed; retry with milder params (attempt 2)"),
     ("S9", "comparison and approval", "blobs_backdoor", {**LR, "mode": "standard", "params": P(seed=SEED)}, "backdoor_all", "backdoor", probe("blobs_backdoor"), ["gradient_reversal", "fisher_diag"], "two attempts pending; approve one -> sibling base_moved; self-approval rejected"),
     ("S10", "governance negatives", "blobs_backdoor", {**LR, "mode": "standard", "params": P(seed=SEED)}, "backdoor_all", "backdoor", probe("blobs_backdoor"), [], "4th attempt -> attempt_budget_exhausted; fine_tune/full_retrain -> requires_gpu; ineligible preference -> strategy_ineligible"),
     ("S11", "forget IDs only in val/test", "blobs_backdoor", {**LR, "mode": "standard", "params": P(seed=SEED)}, "valtest_only_n30", "data_subject_request", None, [], "tombstoned; F empty (structural no influence); metrics exclude them"),
     ("S12", "partial unknown IDs", "blobs_backdoor", {**LR, "mode": "standard", "params": P(seed=SEED)}, "partial_unknown_20pct", "backdoor", probe("blobs_backdoor"), ["gradient_reversal"], "proceeds; only counts of unknown IDs recorded"),
     ("S13", "imbalanced multiclass evaluation", "imbalanced_hard", {**LR, "mode": "standard", "params": P(seed=SEED)}, "clean_random_n200", "data_subject_request", None, [], "balanced acc << accuracy; minority per-class recall CIs wide; evaluation-metric realism check"),
     ("S14", "template justification", "nonlinear_clean", {**LR, "mode": "standard", "params": P(seed=SEED)}, "clean_tiny_n3", "data_subject_request", None, [], "logreg near chance here; train mlp_small@1 on same data to show gap"),
     ("S15", "negative uploads", "negative/*.parquet", {}, "negative-forget-sets/*.txt", None, None, [], "each file rejected per negative/expected.json; forget negatives -> 400"),
    ]
    return [dict(id=a, name=b, dataset=c, model=m, forget_set=f, justification=j, backdoor_probe=p, strategies=s, expect=e) for a, b, c, m, f, j, p, s, e in S]

def sha(p): return hashlib.sha256(Path(p).read_bytes()).hexdigest()

def main():
    ap = argparse.ArgumentParser(); ap.add_argument("out"); ap.add_argument("--seed", type=int, default=SEED); a = ap.parse_args()
    out = Path(a.out); [(out / s).mkdir(parents=True, exist_ok=True) for s in ("datasets", "ground-truth", "forget-sets")]
    for i, nm in enumerate(DS):
        d = make(nm, a.seed + i); rng = np.random.default_rng(a.seed + 1000 + i)
        write_parquet(out / "datasets" / f"{nm}.parquet", d["ids"], d["y"], d["split"], d["X"], rng)
        fs = out / "forget-sets" / nm; fs.mkdir(exist_ok=True); write_forget(fs, d, rng)
        ids = np.array(d["ids"]); c = d["cfg"]
        (out / "ground-truth" / f"{nm}.json").write_text(json.dumps(dict(seed=a.seed + i, rows=len(ids), split_counts={s: int((d["split"] == k).sum()) for k, s in enumerate(SPLIT_NAMES)},
            class_counts=np.bincount(d["y"]).tolist(), natural_label_noise=c.get("noise", 0), label_flip_ids=ids[d["flip"]].tolist(), backdoor_ids=ids[d["bd"]].tolist(),
            backdoor_probe=(dict(feature_indices=c["bd"]["idx"], values=c["bd"]["vals"], target_class=c["bd"]["target"]) if c.get("bd") else None)), indent=1))
    write_negative_datasets(out / "negative", a.seed); write_negative_forget(out / "negative-forget-sets")
    (out / "scenarios.json").write_text(json.dumps(scenarios(), indent=1))
    sums = sorted(p for p in out.rglob("*") if p.is_file() and p.name != "SHA256SUMS")
    (out / "SHA256SUMS").write_text("".join(f"{sha(p)}  {p.relative_to(out)}\n" for p in sums))
    print("wrote", len(sums), "files to", out)

if __name__ == "__main__": main()
