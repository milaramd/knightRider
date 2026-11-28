"""Render the synthetic L3-B evaluation sets (deterministic seeds).

    uv run python l3sim/make_dataset.py --out ../../L3-B-data --procs 2

Sets (one sub-directory each, <id>.jpg + <id>.json with the ground truth):
  main  : 150 protocol-compliant but messy captures (random_scene)          -> headline MAE
  elev  : camera elevation 0..30 deg, coin resting on a drafted wall (phi=10)  -> error vs tilt (camera)
  lean  : coin lean 0..40 deg at elevation 10 deg                             -> error vs tilt (coin)
  res   : apparent coin diameter 60..500 px                                   -> error vs resolution
  vert  : upright coin with a gap to the near wall (parallax), elev 0..20     -> why the protocol leans the coin
"""

from __future__ import annotations

import argparse
import json
import math
import os
import sys
from multiprocessing import Pool

import cv2
import numpy as np

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from l3sim.coin_render import Scene, random_scene, render  # noqa: E402

T = 2.33


def jobs():
    out = []
    rng = np.random.default_rng(20261128)
    for i in range(150):
        out.append(("main", f"m{i:03d}", random_scene(rng)))
    k = 0
    for el in [0, 5, 10, 15, 20, 25, 30]:
        for d in [2.0, 5.0]:
            for rep in range(4):
                s = random_scene(np.random.default_rng(1000 + k), depth_mm=d, elev_deg=float(el),
                                 lean_gap_mm=d * math.tan(math.radians(10)))
                out.append(("elev", f"e{el:02d}_d{d:.0f}_{rep}", s))
                k += 1
    for ph in [0, 10, 20, 30, 40]:
        for d in [2.0, 5.0]:
            for rep in range(4):
                s = random_scene(np.random.default_rng(2000 + k), depth_mm=d, elev_deg=10.0,
                                 lean_gap_mm=max(1e-3, d * math.tan(math.radians(ph))))
                s.groove_w_mm = max(s.groove_w_mm, s.lean_gap_mm + T + 0.5)
                out.append(("lean", f"l{ph:02d}_d{d:.0f}_{rep}", s))
                k += 1
    for px in [60, 90, 130, 180, 250, 350, 500]:
        for rep in range(8):
            s = random_scene(np.random.default_rng(3000 + k), coin_px=float(px))
            out.append(("res", f"r{px:03d}_{rep}", s))
            k += 1
    for gap in [0.0, 1.5, 3.0]:
        for el in [0, 10, 20]:
            for rep in range(3):
                s = random_scene(np.random.default_rng(4000 + k), mode="vertical", vertical_gap_mm=gap, elev_deg=float(el))
                s.groove_w_mm = max(s.groove_w_mm, gap + T + 0.5)
                out.append(("vert", f"v{gap:.1f}_e{el:02d}_{rep}", s))
                k += 1
    return out


def run(job):
    root, (sub, name, s) = job
    d = os.path.join(root, sub)
    os.makedirs(d, exist_ok=True)
    p = os.path.join(d, name + ".jpg")
    if os.path.exists(p) and os.path.exists(p[:-4] + ".json"):
        return name
    img, truth = render(s)
    cv2.imwrite(p, img, [cv2.IMWRITE_JPEG_QUALITY, 97])  # already JPEG-degraded inside render()
    with open(p[:-4] + ".json", "w") as f:
        json.dump(truth, f)
    return name


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", required=True)
    ap.add_argument("--procs", type=int, default=2)
    ap.add_argument("--only", default="")
    a = ap.parse_args()
    js = [(a.out, j) for j in jobs() if not a.only or j[0] in a.only.split(",")]
    with Pool(a.procs) as pool:
        for i, name in enumerate(pool.imap_unordered(run, js)):
            if i % 20 == 0:
                print(i, "/", len(js), name, flush=True)


if __name__ == "__main__":
    main()
