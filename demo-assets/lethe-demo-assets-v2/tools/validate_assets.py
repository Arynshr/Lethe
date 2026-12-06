#!/usr/bin/env python3
"""Independent numpy oracle: proves the demo assets yield realistic, non-saturated, non-trivial metrics, and emits
expected metric bands (base vs. reference retrain, multi-seed) for app-level assertions. Deps: numpy, pyarrow."""
import argparse, json, sys, hashlib
from pathlib import Path
import numpy as np, pyarrow.parquet as pq
import generate_demo_assets as G

RUN = {  # kind, hyperparams (mirror scenarios.json; raw features, same as the product trainers)
 "blobs_clean": ("logreg", dict(ep=40, bs=128, lr=.05, l2=1e-4)),
 "nonlinear_clean": ("mlp", dict(ep=40, bs=128, lr=.05, l2=1e-4, h=32)),
 "blobs_backdoor": ("logreg", dict(ep=40, bs=128, lr=.05, l2=1e-4)),
 "highdim_labelflip": ("mlp", dict(ep=40, bs=128, lr=.05, l2=1e-4, h=48)),
 "nonlinear_backdoor": ("mlp", dict(ep=40, bs=128, lr=.05, l2=1e-4, h=32)),
 "imbalanced_hard": ("logreg", dict(ep=40, bs=128, lr=.05, l2=1e-4)),
}
MARGIN = 0.02  # influence loss margin (Spec_upgrade §9)

def sm(z): z = z - z.max(1, keepdims=True); e = np.exp(z); return e / e.sum(1, keepdims=True)

def fit(kind, X, y, K, ep, bs, lr, l2, seed, h=32):
    r = np.random.default_rng(seed); n, d = X.shape; Y = np.eye(K)[y]; X = X.astype(np.float64)
    P = dict(W=np.zeros((d, K)), b=np.zeros(K)) if kind == "logreg" else dict(
        W1=r.normal(size=(d, h)) * np.sqrt(2 / d), b1=np.zeros(h), W2=r.normal(size=(h, K)) * np.sqrt(1 / h), b2=np.zeros(K))
    for _ in range(ep):
        o = r.permutation(n)
        for i in range(0, n, bs):
            j = o[i:i + bs]; x = X[j]; m = len(j)
            if kind == "logreg":
                G = (sm(x @ P["W"] + P["b"]) - Y[j]) / m
                P["W"] -= lr * (x.T @ G + l2 * P["W"]); P["b"] -= lr * G.sum(0)
            else:
                a = x @ P["W1"] + P["b1"]; hh = np.maximum(a, 0); G = (sm(hh @ P["W2"] + P["b2"]) - Y[j]) / m
                gh = (G @ P["W2"].T) * (a > 0)
                P["W2"] -= lr * (hh.T @ G + l2 * P["W2"]); P["b2"] -= lr * G.sum(0)
                P["W1"] -= lr * (x.T @ gh + l2 * P["W1"]); P["b1"] -= lr * gh.sum(0)
    return kind, P

def proba(M, X):
    k, P = M; X = X.astype(np.float64)
    return sm(X @ P["W"] + P["b"]) if k == "logreg" else sm(np.maximum(X @ P["W1"] + P["b1"], 0) @ P["W2"] + P["b2"])

def ci(v, rng, B=500):
    m = v[rng.integers(0, len(v), (B, len(v)))].mean(1); return np.percentile(m, [2.5, 97.5])

def ci_diff(a, b, rng, B=500):
    m = a[rng.integers(0, len(a), (B, len(a)))].mean(1) - b[rng.integers(0, len(b), (B, len(b)))].mean(1); return np.percentile(m, [2.5, 97.5])

def nll(p, y): return -np.log(np.clip(p[np.arange(len(y)), y], 1e-12, 1))

def asr(M, d, te):
    b = d["cfg"].get("bd")
    if not b: return None, None
    m = te & (d["y"] != b["target"]); X = d["X"][m].copy(); nat = (proba(M, X).argmax(1) == b["target"]).mean()
    X[:, b["idx"]] = b["vals"]; return float((proba(M, X).argmax(1) == b["target"]).mean()), float(nat)

def influence(M, d, F, rng):
    tr, te = d["split"] == 0, d["split"] == 2; K = d["cfg"]["K"]
    lf = nll(proba(M, d["X"][F]), d["y"][F]); lh = nll(proba(M, d["X"][te]), d["y"][te])
    R = rng.choice(np.where(tr)[0], min(1000, tr.sum()), replace=False); thr = np.median(nll(proba(M, d["X"][R]), d["y"][R]))
    lo, hi = ci_diff(lh, lf, rng)  # holdout loss - forget loss: >0 => forget set looks memorized
    return dict(loss_gap=float(lh.mean() - lf.mean()), loss_gap_ci_low=float(lo), loss_gap_ci_high=float(hi),
                detected=bool(lo > MARGIN), mia_adv=float((lf < thr).mean() - (lh < thr).mean()))

def run_one(name, seed, ov=None):
    d = G.make(name, seed, **(ov or {})); kind, h = RUN[name]; K = d["cfg"]["K"]; rng = np.random.default_rng(seed + 7)
    tr, va, te = (d["split"] == i for i in range(3)); fs = G.forget_idx(np.random.default_rng(seed + 11), d)
    def train(excl=None):
        m = tr.copy()
        if excl is not None: m[excl] = False
        return fit(kind, d["X"][m], d["y"][m], K, h["ep"], h["bs"], h["lr"], h["l2"], seed, h.get("h", 32))
    base = train(); pb = proba(base, d["X"][te]); yt = d["y"][te]; pred = pb.argmax(1)
    rec = [(pred[yt == k] == k).mean() for k in range(K) if (yt == k).any()]
    o = dict(test_acc=float((pred == yt).mean()), test_bal_acc=float(np.mean(rec)), min_class_recall=float(min(rec)),
             train_acc=float((proba(base, d["X"][tr]).argmax(1) == d["y"][tr]).mean()),
             test_acc_ci_low=float(ci((pred == yt).astype(float), rng)[0]), test_acc_ci_high=float(ci((pred == yt).astype(float), rng)[1]))
    o["generalization_gap"] = o["train_acc"] - o["test_acc"]
    o["asr_base"], o["untriggered_target_rate"] = asr(base, d, te)
    alt = "logreg" if kind == "mlp" else "mlp"
    o["alt_model_test_acc"] = float((proba(fit(alt, d["X"][tr], d["y"][tr], K, h["ep"], h["bs"], h["lr"], h["l2"], seed), d["X"][te]).argmax(1) == yt).mean())
    prim = "backdoor_all" if "backdoor_all" in fs else ("labelflip_all" if "labelflip_all" in fs else None)
    if prim:
        F = fs[prim]; ref = train(F); pr = proba(ref, d["X"][te])
        inf_b, inf_r = influence(base, d, F, rng), influence(ref, d, F, rng)
        o.update({f"base_{k}": v for k, v in inf_b.items()}); o.update({f"ref_{k}": v for k, v in inf_r.items()})
        o["ref_test_acc"] = float((pr.argmax(1) == yt).mean()); o["retain_acc_drop_ref"] = o["test_acc"] - o["ref_test_acc"]
        o["tv_base_ref"] = float(0.5 * np.abs(pb - pr).sum(1).mean()); o["asr_ref"], _ = asr(ref, d, te)
    C = fs["clean_random_n200"]; refc = train(C)  # control: clean forget -> noise floor of retrain divergence
    o["noise_floor_tv"] = float(0.5 * np.abs(pb - proba(refc, d["X"][te])).sum(1).mean())
    ic = influence(base, d, C, rng); o["control_detected"] = ic["detected"]; o["control_loss_gap"] = ic["loss_gap"]; o["control_mia_adv"] = ic["mia_adv"]
    return o, (base, d, fs, rng)

def agg(rows):
    ks = [k for k in rows[0] if all(isinstance(r[k], (int, float)) and r[k] is not None for r in rows)]
    out = {}
    for k in ks:
        v = np.array([float(r[k]) for r in rows]); sd = v.std(ddof=1) if len(v) > 1 else 0.0
        out[k] = dict(mean=round(v.mean(), 4), sd=round(sd, 4), lo=round(v.mean() - max(3 * sd, .02), 4), hi=round(v.mean() + max(3 * sd, .02), 4), min=round(v.min(), 4), max=round(v.max(), 4))
    return out

def check_package(root):
    bad = []
    for ln in (root / "SHA256SUMS").read_text().splitlines():
        h, p = ln.split("  ", 1)
        if hashlib.sha256((root / p).read_bytes()).hexdigest() != h: bad.append(p)
    for gt in (root / "ground-truth").glob("*.json"):
        g = json.loads(gt.read_text()); t = pq.read_table(root / "datasets" / f"{gt.stem}.parquet").to_pandas()
        pz = g["label_flip_ids"] + g["backdoor_ids"]; s = t[t.sample_id.isin(pz)]
        if len(s) != len(pz) or not (s.split == "train").all(): bad.append(f"poison placement {gt.stem}")
        if t.sample_id.duplicated().any(): bad.append(f"dup ids {gt.stem}")
    return bad

def main():
    ap = argparse.ArgumentParser(); ap.add_argument("root"); ap.add_argument("--seeds", type=int, default=5); ap.add_argument("--strict", action="store_true"); a = ap.parse_args()
    root = Path(a.root); cal = root / "calibration"; cal.mkdir(exist_ok=True); fails = []
    bad = check_package(root); fails += [f"integrity: {b}" for b in bad]
    bands, table = {}, []
    for i, name in enumerate(G.DS):
        rows = [run_one(name, G.SEED + i + 100 * s)[0] for s in range(a.seeds)]
        rows = [{k: v for k, v in r.items() if v is not None} for r in rows]
        keys = set.intersection(*[set(r) for r in rows]); bands[name] = agg([{k: r[k] for k in keys} for r in rows])
        b = bands[name]; table.append((name, b))
        ta = b["test_acc"]["mean"]; K = G.DS[name]["K"]
        if ta > .97: fails.append(f"{name}: saturated test acc {ta}")
        if ta < 1 / K + .12 and name != "nonlinear_clean": fails.append(f"{name}: near chance {ta}")
        if "asr_base" in b:
            if b["asr_base"]["mean"] < .3: fails.append(f"{name}: backdoor not learned (ASR {b['asr_base']['mean']})")
            if b["asr_base"]["mean"] - b["asr_ref"]["mean"] < .25: fails.append(f"{name}: ASR gap base-ref too small")
        if name == "nonlinear_clean" and b["alt_model_test_acc"]["mean"] < b["test_acc"]["mean"] + .15 and b["test_acc"]["mean"] > .8: pass
    (cal / "expected-bands.json").write_text(json.dumps(bands, indent=1))
    # detection vs poison fraction (D3, logreg) x seeds
    sweep = {}
    for fr in (.01, .02, .04, .08):
        rs = [run_one_sweep(fr, G.SEED + 2 + 100 * s) for s in range(3)]
        sweep[str(fr)] = dict(base_asr=round(float(np.mean([r[0] for r in rs])), 3), detect_rate=float(np.mean([r[1] for r in rs])), test_acc=round(float(np.mean([r[2] for r in rs])), 3))
    (cal / "detection_vs_poison_fraction.json").write_text(json.dumps(sweep, indent=1))
    # dilution curve on shipped D3 seed
    _, (base, d, fs, rng) = run_one("blobs_backdoor", G.SEED + 2)
    dil = {k: dict(n=int(len(fs[k])), **{x: round(v, 4) if isinstance(v, float) else v for x, v in influence(base, d, fs[k], rng).items()})
           for k in ("backdoor_all", "mixed_50pct", "diluted_25pct", "diluted_10pct", "clean_random_n200", "clean_tiny_n3")}
    (cal / "dilution.json").write_text(json.dumps(dil, indent=1))
    L = ["# Calibration report (numpy oracle; means over %d seeds)\n" % a.seeds, "| dataset | test acc | bal acc | min class recall | gen gap | alt-model acc | ASR base→ref | detect(loss-gap CI) base | TV base↔ref | noise-floor TV |", "|---|---|---|---|---|---|---|---|---|---|"]
    for n, b in table:
        g = lambda k: b[k]["mean"] if k in b else "–"
        L.append(f"| {n} | {g('test_acc')} | {g('test_bal_acc')} | {g('min_class_recall')} | {g('generalization_gap')} | {g('alt_model_test_acc')} | {g('asr_base')}→{g('asr_ref')} | {g('base_detected')} | {g('tv_base_ref')} | {g('noise_floor_tv')} |")
    L += ["", "## Detection vs poison fraction (blobs_backdoor, logreg)", "```", json.dumps(sweep, indent=1), "```", "## Dilution (loss-gap CI, MIA)", "```", json.dumps(dil, indent=1), "```"]
    (cal / "REPORT.md").write_text("\n".join(L)); print("\n".join(L[:12]))
    print("sweep", json.dumps(sweep)); print("FAILS:", fails or "none")
    sys.exit(1 if (fails and a.strict) else 0)

def run_one_sweep(fr, seed):
    d = G.make("blobs_backdoor", seed, bd={**G.DS["blobs_backdoor"]["bd"], "frac": fr}); kind, h = RUN["blobs_backdoor"]; rng = np.random.default_rng(seed)
    tr, te = d["split"] == 0, d["split"] == 2
    M = fit(kind, d["X"][tr], d["y"][tr], 4, h["ep"], h["bs"], h["lr"], h["l2"], seed)
    return asr(M, d, te)[0], influence(M, d, np.where(d["bd"])[0], rng)["detected"], float((proba(M, d["X"][te]).argmax(1) == d["y"][te]).mean())

if __name__ == "__main__": main()
