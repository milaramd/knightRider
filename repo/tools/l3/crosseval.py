"""L3 cross-evaluation (reviewer): stress every method with the SAME photo perturbations,
through the SAME merged pipeline (router -> option -> Go zones -> LOTO calibration).

The three options were evaluated on their own renderers. Here the existing renders are
re-degraded in image space with one shared set of perturbations, modelled on the other
agent's renderer style (B: glare blobs, JPEG q75, blur up to 1.4 px, small coin;
A: blur 2 px, half resolution, distance), and every condition is scored with the venue
calibration CLI (rodi-l3-calib), so the numbers are the bake-off's own statistics.

    # 1. build one bench folder per condition (A bench: card + stick; B renders: coin)
    python tools/l3/crosseval.py prep --a-bench out/calib-data-sim --b-renders ../L3-B-data/main \
        --out /tmp/xeval --n-coin 90
    # 2. score (worker running): rodi-l3-calib per condition -> <out>/<cond>/l3.report.json
    python tools/l3/crosseval.py run --out /tmp/xeval --calib-bin /tmp/rodi-l3-calib --worker http://127.0.0.1:8395
    # 3. table
    python tools/l3/crosseval.py table --out /tmp/xeval

All numbers are SYNTHETIC. Coin photos carry the phone gravity (perturbed 1.5 deg), focal
and principal point in the JPEG COM segment, as the capture screen writes them; condition
"noimu" drops the gravity. The image-space glare is additive white specular blobs, an
approximation of B's in-renderer glare, not a ray-traced highlight.
"""

from __future__ import annotations

import argparse
import csv
import glob
import json
import math
import os
import shutil
import subprocess
import sys
import zlib
from pathlib import Path

import cv2
import numpy as np

CONDS = {
    # name: list of (op, arg)
    "base": [],
    "blur2": [("blur", 2.0)],
    "half_res": [("scale", 0.5)],
    "jpeg60": [("jpeg", 60)],
    "glare": [("glare", 2)],
    "noise6": [("noise", 6.0)],
    "bad_phone": [("blur", 1.5), ("scale", 0.5), ("noise", 4.0), ("glare", 1), ("jpeg", 70)],
    "noimu": [("noimu", None)],  # coin only: no gravity in the COM segment
}


def _rng(path: str, cond: str) -> np.random.Generator:
    return np.random.default_rng(zlib.crc32(f"{path}|{cond}".encode()))


def perturb(img: np.ndarray, ops, rng) -> tuple[np.ndarray, float, int]:
    """-> (image, scale factor applied, jpeg quality)."""
    scale, q = 1.0, 92
    out = img.astype(np.float32)
    for op, a in ops:
        if op == "blur":
            out = cv2.GaussianBlur(out, (0, 0), a)
        elif op == "scale":
            h, w = out.shape[:2]
            out = cv2.resize(out, (int(round(w * a)), int(round(h * a))), interpolation=cv2.INTER_AREA)
            scale *= a
        elif op == "noise":
            out = out + rng.normal(0, a, out.shape)
        elif op == "glare":
            h, w = out.shape[:2]
            yy, xx = np.mgrid[0:h, 0:w]
            for _ in range(int(a)):
                cx, cy = rng.uniform(0.2, 0.8) * w, rng.uniform(0.2, 0.8) * h
                s = rng.uniform(0.03, 0.08) * min(h, w)
                pk = rng.uniform(120, 220)
                out = out + (pk * np.exp(-((xx - cx) ** 2 + (yy - cy) ** 2) / (2 * s * s)))[..., None]
        elif op == "jpeg":
            q = int(a)
    return np.clip(out, 0, 255).astype(np.uint8), scale, q


def jpeg_bytes(img: np.ndarray, q: int, com: dict | None = None) -> bytes:
    ok, buf = cv2.imencode(".jpg", img, [cv2.IMWRITE_JPEG_QUALITY, q])
    b = buf.tobytes()
    if com is None:
        return b
    payload = json.dumps(com).encode()
    seg = b"\xff\xfe" + (len(payload) + 2).to_bytes(2, "big") + payload
    return b[:2] + seg + b[2:]


def _perturb_gravity(g, deg, rng):
    g = np.asarray(g, float)
    ax = rng.normal(size=3)
    ax -= (ax @ g) * g
    ax /= np.linalg.norm(ax)
    a = math.radians(rng.normal(0, deg))
    K = np.array([[0, -ax[2], ax[1]], [ax[2], 0, -ax[0]], [-ax[1], ax[0], 0]])
    R = np.eye(3) + math.sin(a) * K + (1 - math.cos(a)) * K @ K
    return (R @ g).tolist()


def gauge(truth: float, rng) -> list[float]:
    """Simulated bench gauge: truth + N(0, 0.08), 0.1 mm display, 3 readings (as A's bench)."""
    return [round(truth + rng.normal(0, 0.08), 1) for _ in range(3)]


def prep(a: argparse.Namespace) -> None:
    out = Path(a.out)
    conds = a.conds.split(",") if a.conds else list(CONDS)
    a_bench = Path(a.a_bench) if a.a_bench else None
    a_labels = list(csv.DictReader(open(a_bench / "labels.csv"))) if a_bench else []
    coin = sorted(glob.glob(os.path.join(a.b_renders, "*.jpg")))[: a.n_coin] if a.b_renders else []
    zones = ["INNER", "CENTER", "OUTER"]
    for cond in conds:
        ops = CONDS[cond]
        d = out / cond
        if d.exists():
            shutil.rmtree(d)
        d.mkdir(parents=True)
        rows = []
        if a_bench and cond != "noimu":
            rows += a_labels
            for p in sorted(a_bench.glob("t*/*/*/*.jpg")):
                rel = p.relative_to(a_bench)
                img, _, q = perturb(cv2.imread(str(p)), ops, _rng(str(rel), cond))
                dst = d / rel
                dst.parent.mkdir(parents=True, exist_ok=True)
                dst.write_bytes(jpeg_bytes(img, q))
        for k, p in enumerate(coin):
            t = f"c{k // 3:03d}"
            z = zones[k % 3]
            tr = json.load(open(p[:-4] + ".json"))
            rng = _rng(os.path.basename(p), cond)
            img, s, q = perturb(cv2.imread(p), [o for o in ops if o[0] != "noimu"], rng)
            com = {"rodi": 1, "focal_px": tr["focal_px"] * s, "principal_px": [v * s for v in tr["principal_px"]], "tread_plane": "top"}
            if cond != "noimu":
                com["gravity_cam"] = _perturb_gravity(tr["gravity_cam"], 1.5, rng)
            dst = d / t / "coin" / "opA" / f"{z.lower()}.jpg"
            dst.parent.mkdir(parents=True, exist_ok=True)
            dst.write_bytes(jpeg_bytes(img, q, com))
            g = gauge(tr["depth_mm"], np.random.default_rng(zlib.crc32(p.encode())))
            rows.append({"tyre_id": t, "zone": z, "gauge1_mm": g[0], "gauge2_mm": g[1], "gauge3_mm": g[2],
                         "tyre_size": "", "notes": f"truth={tr['depth_mm']:.3f}"})
        with open(d / "labels.csv", "w", newline="") as f:
            w = csv.DictWriter(f, ["tyre_id", "zone", "gauge1_mm", "gauge2_mm", "gauge3_mm", "tyre_size", "notes"])
            w.writeheader()
            for r in rows:
                w.writerow({k: r.get(k, "") for k in w.fieldnames})
        print(f"{cond}: {len(rows)} labels", flush=True)


def run(a: argparse.Namespace) -> None:
    for d in sorted(Path(a.out).iterdir()):
        if not (d / "labels.csv").exists() or (a.conds and d.name not in a.conds.split(",")):
            continue
        if (d / "l3.report.json").exists() and not a.force:
            continue
        with open(d / "calib.log", "w") as log:
            subprocess.run([a.calib_bin, "--data", str(d), "--worker", a.worker, "--out", str(d / "l3.json")],
                           stdout=log, stderr=subprocess.STDOUT, check=False)
        print(d.name, "done", flush=True)


def table(a: argparse.Namespace) -> None:
    order = [c for c in CONDS]
    rows = []
    for c in order:
        rp = Path(a.out) / c / "l3.report.json"
        if not rp.exists():
            continue
        rep = json.load(open(rp))
        cand = {x["method"]: x for x in rep["decision"]["candidates"]}
        for m in rep["methods"]:
            ch = next(x for x in m["models"] if x["model"] == m["chosen"])
            rows.append((c, m["method"], cand.get(m["method"], {}).get("coverage"), m["raw_uncalibrated"]["mae_mm"],
                         ch["loto_cv"]["mae_mm"], ch["loto_cv"]["pct_le_0_5"], ch["loto_cv"]["pct_le_1_0"],
                         ch["loto_cv"]["mae_below_3mm"], m["chosen"], m["raw_uncalibrated"]["n"]))
    print("| condition | method | coverage | n | raw MAE | LOTO MAE | <=0.5 | <=1.0 | MAE <3 mm | model |")
    print("|---|---|---|---|---|---|---|---|---|---|")
    for c, m, cov, n_raw, lo, w5, w10, l3, ch, n in sorted(rows, key=lambda r: (r[1], order.index(r[0]))):
        cv = "-" if cov is None else f"{100 * cov:.0f} %"
        print(f"| {c} | {m} | {cv} | {n} | {n_raw:.3f} | {lo:.3f} | {w5:.0f} % | {w10:.0f} % | {l3:.2f} | {ch} |")


if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    sp = ap.add_subparsers(dest="cmd", required=True)
    p = sp.add_parser("prep")
    p.add_argument("--a-bench")
    p.add_argument("--b-renders")
    p.add_argument("--n-coin", type=int, default=90)
    p.add_argument("--out", required=True)
    p.add_argument("--conds", default="")
    p = sp.add_parser("run")
    p.add_argument("--out", required=True)
    p.add_argument("--calib-bin", required=True)
    p.add_argument("--worker", default="http://127.0.0.1:8395")
    p.add_argument("--conds", default="")
    p.add_argument("--force", action="store_true")
    p = sp.add_parser("table")
    p.add_argument("--out", required=True)
    a = ap.parse_args()
    {"prep": prep, "run": run, "table": table}[a.cmd](a)
    sys.exit(0)
