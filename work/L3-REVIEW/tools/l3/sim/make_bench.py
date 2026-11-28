"""Synthetic stand-in for the Saturday bench: calib-data/ in the real layout.

    cd worker && uv run --extra sim python ../tools/l3/sim/make_bench.py --out ../out/calib-data-sim --tyres 12

Writes
    <out>/labels.csv                         gauge readings: truth + N(0, 0.08) rounded to 0.1, x3
    <out>/truth.csv                          exact depths (never available on the real bench)
    <out>/<tyre>/card/<op>/p<k>_<zone>.jpg   A1: 1 photo per groove, 2 passes (tyre turned) per operator
    <out>/<tyre>/stick/<op>/<zone>.jpg       A2: 1 photo per groove per operator
    <out>/../grade-in-sim/<tyre>_<op>_<m>/   same photos, one element per folder, for rodi-grade l3
Operators are independent random draws of the receptionist error model (eval.py CARD_MC / STICK_MC).
"""

from __future__ import annotations

import argparse
import csv
import dataclasses
import math
import os
import sys
from pathlib import Path

import cv2
import numpy as np

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
from eval import BASE_CARD, BASE_STICK, CARD_MC, STICK_MC  # noqa: E402
from scenarios import random_tyre, shoot  # noqa: E402

ZONES = ("inner", "center", "outer")


def zone_grooves(n: int) -> dict[str, int]:
    # bench rule (A.md): CENTER = middle groove; on 4-groove tyres the 2nd from the inner side
    return {"inner": 0, "center": 1 if n in (3, 4) else n // 2, "outer": n - 1}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", default="out/calib-data-sim")
    ap.add_argument("--tyres", type=int, default=12)
    ap.add_argument("--methods", default="card,stick")
    ap.add_argument("--operators", default="opA,opB")
    ap.add_argument("--seed", type=int, default=5000)
    ap.add_argument("--res", type=int, default=1280)
    ap.add_argument("--skip-existing", action="store_true")
    a = ap.parse_args()
    out = Path(a.out)
    gin = out.parent / "grade-in-sim"
    out.mkdir(parents=True, exist_ok=True)
    gin.mkdir(parents=True, exist_ok=True)
    rng_g = np.random.default_rng(a.seed + 1)
    lab = open(out / "labels.csv", "w", newline="")
    tru = open(out / "truth.csv", "w", newline="")
    lw, tw = csv.writer(lab), csv.writer(tru)
    lw.writerow(["tyre_id", "zone", "gauge1_mm", "gauge2_mm", "gauge3_mm", "tyre_size", "notes"])
    tw.writerow(["tyre_id", "zone", "depth_mm", "groove_x_mm"])
    for ti in range(a.tyres):
        tid = f"t{ti+1:02d}"
        seed = a.seed + ti
        tyre, depths = random_tyre(np.random.default_rng(seed))
        zg = zone_grooves(len(tyre.grooves))
        for z in ZONES:
            g = tyre.grooves[zg[z]]
            reads = [round(g[3] + rng_g.normal(0, 0.08), 1) for _ in range(3)]
            lw.writerow([tid, z.upper(), *reads, "", "synthetic"])
            tw.writerow([tid, z.upper(), f"{g[3]:.3f}", f"{g[0]:.2f}"])
        for m in a.methods.split(","):
            for oi, op in enumerate(a.operators.split(",")):
                d = out / tid / m / op
                d.mkdir(parents=True, exist_ok=True)
                gd = gin / f"{tid}_{op}_{m}"
                gd.mkdir(parents=True, exist_ok=True)
                passes = 2 if m == "card" else 1
                for z in ZONES:
                    gi = zg[z]
                    for p in range(passes):
                        r = np.random.default_rng(seed * 100 + oi * 10 + p * 3 + ZONES.index(z))
                        if m == "card":
                            kw = {k: float(f(r)) for k, f in CARD_MC.items()}
                            cap = dataclasses.replace(BASE_CARD, img_w=a.res, img_h=a.res * 3 // 4, **kw)
                            cap.aim_x = tyre.grooves[gi][0] + cap.aim_x
                        else:
                            kw = {k: float(f(r)) for k, f in STICK_MC.items()}
                            cap = dataclasses.replace(BASE_STICK, img_w=a.res, img_h=a.res * 3 // 4, **kw)
                            cap.groove = gi
                        # new TWI / block phase per photo (tyre turned between passes)
                        tyre.twi_theta = (r.uniform(0, 2 * math.pi) + np.arange(6) * 2 * math.pi / 6).tolist()
                        tyre.lat_phase = float(r.uniform(0, 28))
                        name = f"p{p+1}_{z}.jpg" if m == "card" else f"{z}.jpg"
                        if a.skip_existing and (d / name).exists():
                            continue
                        img = shoot(cap, tyre, seed=int(r.integers(1 << 30)))
                        cv2.imwrite(str(d / name), img, [cv2.IMWRITE_JPEG_QUALITY, 92])
                        link = gd / name
                        if link.exists() or link.is_symlink():
                            link.unlink()
                        os.symlink(os.path.relpath(d / name, gd), link)
                print(tid, m, op, "done", flush=True)
        lab.flush()
        tru.flush()


if __name__ == "__main__":
    main()
