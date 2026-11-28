"""Evaluate the EUR 1 coin estimator on the synthetic sets rendered by make_dataset.py.

    uv run python l3sim/eval_coin.py --data ../../L3-B-data --out ../../L3-B-data/results

Writes results/<variant>.csv (one row per image) and results/summary.json + summary.md
(headline MAE per variant, error-vs-elevation, -lean, -resolution, -parallax tables).
All numbers are measured on synthetic renders: they bound the image-processing + geometry error,
NOT the real-world error (no real coin-in-groove photos with gauge readings exist here).
"""

from __future__ import annotations

import argparse
import csv
import glob
import json
import math
import os
import sys
from collections import defaultdict
from multiprocessing import Pool

import cv2
import numpy as np

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from rodi_worker import coin  # noqa: E402

VARIANTS = {
    # name: (Options overrides, gravity noise deg, focal scale)
    "imu": (dict(thick_model=True), 1.5, 1.0),
    "no_imu": (dict(thick_model=True, assumed_elevation_deg=10.0), None, 1.0),
    "imu_thin": (dict(thick_model=False), 1.5, 1.0),
    "imu_front_or_env": (dict(thick_model=True, silhouette="front_or_envelope"), 1.5, 1.0),
    "imu_no_lean_corr": (dict(thick_model=True, lean_correction=False), 1.5, 1.0),
    "imu_focal+10%": (dict(thick_model=True), 1.5, 1.10),
}


def _perturb(g, deg, rng):
    g = np.asarray(g, float)
    ax = rng.normal(size=3)
    ax -= (ax @ g) * g
    ax /= np.linalg.norm(ax)
    return (coin.rot(ax, math.radians(rng.normal(0, deg))) @ g).tolist()


def eval_one(args):
    path, variant = args
    over, gdeg, fscale = VARIANTS[variant]
    tr = json.load(open(path[:-4] + ".json"))
    img = cv2.imread(path)
    rng = np.random.default_rng(abs(hash(os.path.basename(path))) % 2**31)
    opt = coin.Options(**over)
    opt.focal_px = tr["focal_px"] * fscale
    opt.principal_px = tr["principal_px"]
    opt.tyre_radius_mm = 315.0  # the estimator does not know the rendered radius (290-345)
    if gdeg is not None:
        opt.gravity_cam = _perturb(tr["gravity_cam"], gdeg, rng)
    r = coin.measure_image(img, opt)
    sc = tr["scene"]
    return {
        "set": os.path.basename(os.path.dirname(path)), "id": os.path.basename(path)[:-4], "variant": variant,
        "truth_mm": tr["depth_mm"], "truth_phi": tr["phi_deg"], "truth_dcoin": tr["d_coin_mm"],
        "elev": sc["elev_deg"], "coin_px": sc["coin_px"], "mode": sc["mode"], "vgap": sc["vertical_gap_mm"],
        "glare_blobs": sc["glare_blobs"], "bg": sc["bg_level"],
        "est_mm": r.mm, "est_dcoin": r.d_coin_mm, "est_phi": r.lean_deg, "conf": r.confidence,
        "rim_rms": r.rim_rms_px, "warnings": ";".join(r.warnings),
        "err": None if r.mm is None else r.mm - tr["depth_mm"],
    }


def stats(rows):
    e = np.array([r["err"] for r in rows if r["err"] is not None], float)
    n = len(rows)
    if len(e) == 0:
        return {"n": n, "detected": 0}
    t = np.array([r["truth_mm"] for r in rows if r["err"] is not None])
    lo = np.abs(e[t < 3])
    return {
        "n": n, "detected": int(len(e)), "detect_rate": round(len(e) / n, 3),
        "mae": round(float(np.mean(np.abs(e))), 3), "median_ae": round(float(np.median(np.abs(e))), 3),
        "p90_ae": round(float(np.percentile(np.abs(e), 90)), 3), "bias": round(float(np.mean(e)), 3),
        "within_0_5": round(float(np.mean(np.abs(e) <= 0.5)), 3), "within_1_0": round(float(np.mean(np.abs(e) <= 1.0)), 3),
        "mae_below_3mm": round(float(np.mean(lo)), 3) if len(lo) else None,
    }


def calibrated_cv(rows, k=2, seed=0):
    """k-fold linear gain/bias calibration (what the bench session does with gauge data)."""
    ok = [r for r in rows if r["err"] is not None]
    if len(ok) < 10:
        return None
    rng = np.random.default_rng(seed)
    idx = rng.permutation(len(ok))
    folds = np.array_split(idx, k)
    errs = []
    for f in folds:
        train = [ok[i] for i in idx if i not in set(f)]
        x = np.array([r["est_mm"] for r in train])
        y = np.array([r["truth_mm"] for r in train])
        g, b = np.polyfit(x, y, 1)
        for i in f:
            errs.append(g * ok[i]["est_mm"] + b - ok[i]["truth_mm"])
    errs = np.abs(np.array(errs))
    return {"mae": round(float(errs.mean()), 3), "within_0_5": round(float(np.mean(errs <= 0.5)), 3)}


def table(rows, key, fmt="{:g}"):
    groups = defaultdict(list)
    for r in rows:
        groups[r[key]].append(r)
    out = []
    for k in sorted(groups):
        st = stats(groups[k])
        out.append((fmt.format(k), st))
    return out


def md_table(title, tab, keyname):
    lines = [f"**{title}**", "", f"| {keyname} | n | detected | MAE mm | median | p90 | bias | <=0.5 mm |", "|---|---|---|---|---|---|---|---|"]
    for k, st in tab:
        if st.get("detected", 0) == 0:
            lines.append(f"| {k} | {st['n']} | 0 | - | - | - | - | - |")
            continue
        lines.append(f"| {k} | {st['n']} | {st['detected']} | {st['mae']:.2f} | {st['median_ae']:.2f} | {st['p90_ae']:.2f} | {st['bias']:+.2f} | {100*st['within_0_5']:.0f}% |")
    return "\n".join(lines) + "\n"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--data", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--procs", type=int, default=2)
    ap.add_argument("--variants", default=",".join(VARIANTS))
    a = ap.parse_args()
    os.makedirs(a.out, exist_ok=True)
    imgs = sorted(glob.glob(os.path.join(a.data, "*", "*.jpg")))
    variants = a.variants.split(",")
    jobs = [(p, v) for v in variants for p in imgs
            if v == "imu" or "/main/" in p or (v == "no_imu" and ("/elev/" in p or "/lean/" in p))]
    with Pool(a.procs) as pool:
        res = pool.map(eval_one, jobs, chunksize=4)
    by_var = defaultdict(list)
    for r in res:
        by_var[r["variant"]].append(r)
    summary = {}
    md = ["# L3-B synthetic evaluation (measured on renders, not on real tyres)", ""]
    md.append("| variant (main set) | n | detected | MAE mm | median | p90 | bias | <=0.5 | <=1.0 | MAE <3 mm | MAE after 2-fold gain/bias |")
    md.append("|---|---|---|---|---|---|---|---|---|---|---|")
    for v in variants:
        rows = by_var[v]
        with open(os.path.join(a.out, f"{v}.csv"), "w", newline="") as f:
            w = csv.DictWriter(f, fieldnames=list(rows[0].keys()))
            w.writeheader()
            w.writerows(rows)
        main_rows = [r for r in rows if r["set"] == "main"]
        st = stats(main_rows)
        cal = calibrated_cv(main_rows)
        summary[v] = {"main": st, "main_calibrated_2fold": cal}
        if st.get("detected"):
            md.append(f"| {v} | {st['n']} | {st['detected']} | {st['mae']:.3f} | {st['median_ae']:.3f} | {st['p90_ae']:.3f} | {st['bias']:+.3f} | {100*st['within_0_5']:.0f}% | {100*st['within_1_0']:.0f}% | {st['mae_below_3mm'] if st['mae_below_3mm'] is not None else '-'} | {cal['mae'] if cal else '-'} |")
    rows = by_var["imu"]
    md.append("")
    sets = {
        "elev": ("Error vs camera elevation (coin on a 10 deg drafted wall, d = 2 and 5 mm), variant imu", "elev", "elevation deg"),
        "lean": ("Error vs coin lean (elevation 10 deg), variant imu", "truth_phi", "lean deg"),
        "res": ("Error vs resolution (apparent coin diameter), variant imu", "coin_px", "coin px"),
    }
    for sname, (title, key, kn) in sets.items():
        sub = [r for r in rows if r["set"] == sname]
        if key == "truth_phi":
            for r in sub:
                r["_k"] = int(round(r["truth_phi"] / 10.0) * 10)
            tab = table(sub, "_k")
        else:
            tab = table(sub, key, "{:.0f}")
        summary[f"curve_{sname}"] = tab
        md.append(md_table(title, tab, kn))
    for sname, title in [("elev", "Error vs camera elevation WITHOUT IMU (assumed 10 deg)"), ("lean", "Error vs coin lean WITHOUT IMU (assumed 10 deg)")]:
        sub = [r for r in by_var.get("no_imu", []) if r["set"] == sname]
        if not sub:
            continue
        if sname == "lean":
            for r in sub:
                r["_k"] = int(round(r["truth_phi"] / 10.0) * 10)
            tab = table(sub, "_k")
        else:
            tab = table(sub, "elev", "{:.0f}")
        summary[f"curve_{sname}_no_imu"] = tab
        md.append(md_table(title, tab, "elevation deg" if sname == "elev" else "lean deg"))
    sub = [r for r in rows if r["set"] == "vert"]
    for r in sub:
        r["_k"] = f"gap {r['vgap']:.1f} mm, elev {r['elev']:.0f}"
    tab = table(sub, "_k", "{}")
    summary["curve_vertical_parallax"] = tab
    md.append(md_table("Upright coin NOT touching the near wall (parallax), variant imu", tab, "case"))
    # main set breakdowns
    mrows = [r for r in rows if r["set"] == "main"]
    for r in mrows:
        r["_g"] = "glare blob(s)" if r["glare_blobs"] else "no glare blob"
        r["_l"] = "lean<=15" if r["truth_phi"] <= 15 else ("lean 15-30" if r["truth_phi"] <= 30 else "lean>30")
        r["_d"] = "d<3" if r["truth_mm"] < 3 else ("3<=d<6" if r["truth_mm"] < 6 else "d>=6")
    for key, title in [("_g", "glare"), ("_l", "true lean"), ("_d", "true depth")]:
        tab = table(mrows, key, "{}")
        summary[f"main_by{key}"] = tab
        md.append(md_table(f"Main set by {title}, variant imu", tab, title))
    fails = defaultdict(int)
    for r in mrows:
        if r["err"] is None:
            fails[r["warnings"].split(":")[0] + ":" + r["warnings"].split(":")[1][:40] if ":" in r["warnings"] else r["warnings"]] += 1
    summary["main_failures"] = dict(fails)
    md.append("Detection failures (main, imu): " + json.dumps(dict(fails)))
    with open(os.path.join(a.out, "summary.json"), "w") as f:
        json.dump(summary, f, indent=1, default=str)
    with open(os.path.join(a.out, "summary.md"), "w") as f:
        f.write("\n".join(md) + "\n")
    print("\n".join(md))


if __name__ == "__main__":
    main()
