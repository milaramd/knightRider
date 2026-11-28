"""Run the REAL Depth Anything V2 (Small, CPU ok) on the synthetic renders and score
option C end-to-end (image -> network -> TWI ratio). Needs the gpu extra (torch,
transformers) and HF access or a warm cache.

    uv run python tools/eval_l3c_dav2.py --cache /tmp/l3c-eval [--n 60]

Also reports how much of the true relief the network recovers: Pearson r between the
network's residual (after the same surface removal) and the true residual.
"""
from __future__ import annotations

import argparse
import glob
import os
import sys
import time

import cv2
import numpy as np

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))
from rodi_worker import tread_noref as nr  # noqa: E402

os.environ.setdefault("RODI_L3C_DEPTH", "1")  # the voter is off by default in the worker


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--cache", default="/tmp/l3c-eval")
    ap.add_argument("--n", type=int, default=60)
    a = ap.parse_args()
    rng = np.random.default_rng(7)
    depths = rng.uniform(1.0, 8.5, 60)  # same draw as eval_l3c.py
    prov = nr.get_depth_provider()
    if prov is None:
        sys.exit(f"no depth provider: {nr._PROVIDER_ERR}")
    errs, gts, corrs, n_ok, t_inf = [], [], [], 0, []
    files = sorted(glob.glob(os.path.join(a.cache, "c*.npz")))[: a.n]
    for p in files:
        i = int(os.path.basename(p)[1:4])
        z = np.load(p)
        v = z["valid"]
        bgr = cv2.cvtColor(z["gray"], cv2.COLOR_GRAY2BGR)
        t0 = time.time()
        disp = prov.predict(bgr)
        t_inf.append(time.time() - t0)
        # relief recovery: residual of net vs residual of truth (same surface removal)
        rt, _ = nr._surface_residual(np.where(v, z["zdepth"], np.nanmedian(z["zdepth"][v])), v)
        rn, _ = nr._surface_residual(-disp, v)
        corrs.append(float(np.corrcoef(rt[v], rn[v])[0, 1]))
        e = nr.twi_ratio_from_disparity(disp, v)
        if e.mm is not None:
            n_ok += 1
            errs.append(e.mm - depths[i])
            gts.append(depths[i])
        print(f"case {i:3d} gt {depths[i]:.2f} est {e.mm if e.mm is None else round(e.mm, 2)} relief_r {corrs[-1]:.2f}", file=sys.stderr)
    errs = np.array(errs)
    ae = np.abs(errs)
    print(f"| DA-V2 Small ({prov.name}) | {n_ok}/{len(files)} | "
          f"{ae.mean() if len(ae) else float('nan'):.2f} | {np.median(ae) if len(ae) else float('nan'):.2f} | "
          f"{np.mean(ae <= 0.5) if len(ae) else 0:.0%} | {np.mean(ae <= 1.0) if len(ae) else 0:.0%} | "
          f"{errs.mean() if len(errs) else float('nan'):+.2f} | relief r median {np.median(corrs):.2f} | "
          f"{np.median(t_inf):.1f} s/img CPU |")


if __name__ == "__main__":
    main()
