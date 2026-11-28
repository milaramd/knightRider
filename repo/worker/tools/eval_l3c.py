"""Synthetic evaluation of L3 option C (TWI ratio on a relative-depth map).

    uv run python tools/eval_l3c.py --n 60 --out /tmp/l3c-eval

Renders N synthetic treads (depth uniform 1.0-8.5 mm, random phone pose, TWI in
frame), then runs the estimator on a depth-network PROXY at several noise levels.
Prints a table; also writes per-case CSV. These are synthetic numbers: an upper
bound for real photos (see docs/03-levels/L3/C.md).
"""
from __future__ import annotations

import argparse
import csv
import os
import sys
import time
from multiprocessing import Pool

import numpy as np

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))
from rodi_worker import synth_tread as st  # noqa: E402
from rodi_worker import tread_noref as nr  # noqa: E402

CONDITIONS = {
    # name: (blur_px at 518, low-frequency warp, white noise) as fractions of in-image relief
    "ideal": (0.0, 0.0, 0.0),
    "blur1": (1.0, 0.0, 0.0),
    "blur2+n1%": (2.0, 0.0, 0.01),
    "blur2+lf3%+n2%": (2.0, 0.03, 0.02),
    "blur3+lf5%+n3%": (3.0, 0.05, 0.03),
    "blur4+lf10%+n5%": (4.0, 0.10, 0.05),
}


def status(mm: float) -> str:
    return "ILLEGAL" if mm < 1.6 else "CHANGE" if mm < 3.0 else "PLAN" if mm <= 4.0 else "OK"


def render_case(args):
    i, depth, cache = args
    path = os.path.join(cache, f"c{i:03d}.npz")
    if os.path.exists(path):
        z = np.load(path)
        return i, depth, z["zdepth"], z["valid"]
    r = st.scene(depth, 1000 + i)
    np.savez_compressed(path, zdepth=r["zdepth"], valid=r["valid"], gray=r["gray"])
    return i, depth, r["zdepth"], r["valid"]


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--n", type=int, default=60)
    ap.add_argument("--out", default="/tmp/l3c-eval")
    ap.add_argument("--procs", type=int, default=2)
    a = ap.parse_args()
    os.makedirs(a.out, exist_ok=True)
    rng = np.random.default_rng(7)
    depths = rng.uniform(1.0, 8.5, a.n)
    t0 = time.time()
    with Pool(a.procs) as p:
        cases = p.map(render_case, [(i, float(d), a.out) for i, d in enumerate(depths)])
    print(f"rendered {a.n} scenes in {time.time() - t0:.0f}s", file=sys.stderr)
    rows = []
    print("| condition | coverage | MAE mm | median AE | <=0.5 | <=1.0 | bias | MAE d<3 | MAE d>=3 | status acc | prior MAE |")
    print("|---|---|---|---|---|---|---|---|---|---|---|")
    for name, (blur, lf, wn) in CONDITIONS.items():
        errs, gts, ests = [], [], []
        n_ok = 0
        for i, d, zd, v in cases:
            g = np.random.default_rng(5000 + i)
            disp = st.depth_net_proxy(zd, v, g, blur_px=blur, lowfreq=lf, white=wn)
            e = nr.twi_ratio_from_disparity(disp, v)
            rows.append({"cond": name, "case": i, "gt": round(d, 2), "est": None if e.mm is None else round(e.mm, 2),
                         "sigma": None if e.sigma_mm is None else round(e.sigma_mm, 2), "n_grooves": len(e.grooves)})
            if e.mm is None:
                continue
            n_ok += 1
            errs.append(e.mm - d)
            gts.append(d)
            ests.append(e.mm)
        errs, gts, ests = np.array(errs), np.array(gts), np.array(ests)
        ae = np.abs(errs)
        lo = gts < 3
        acc = np.mean([status(x) == status(y) for x, y in zip(ests, gts)]) if len(ests) else float("nan")
        prior = float(np.mean(np.abs(depths - np.median(depths))))
        print(f"| {name} | {n_ok}/{a.n} | {ae.mean():.2f} | {np.median(ae):.2f} | {np.mean(ae <= 0.5):.0%} | {np.mean(ae <= 1.0):.0%} | "
              f"{errs.mean():+.2f} | {ae[lo].mean() if lo.any() else float('nan'):.2f} | {ae[~lo].mean() if (~lo).any() else float('nan'):.2f} | "
              f"{acc:.0%} | {prior:.2f} |")
    with open(os.path.join(a.out, "cases.csv"), "w", newline="") as f:
        w = csv.DictWriter(f, fieldnames=list(rows[0].keys()))
        w.writeheader()
        w.writerows(rows)


if __name__ == "__main__":
    main()
