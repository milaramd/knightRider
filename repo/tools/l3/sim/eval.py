"""Synthetic evaluation of L3 option A: accuracy, sensitivity sweeps, Monte-Carlo.

    cd worker && uv run --extra sim python ../tools/l3/sim/eval.py --exp all --out ../out/l3sim
    (then)      uv run python ../tools/l3/sim/eval.py --summarize ../out/l3sim

Every row of <out>/rows.jsonl is one photo: ground truth of the aimed groove,
raw worker measurement with and without the perspective (tangent) correction,
confidence, warnings and the capture parameters. Seeds are shared across the
levels of a sweep, so the levels are paired (same tyres, same noise).
These are SYNTHETIC numbers: they bound the geometry/optics error of the
method; they do not replace the Saturday bench with the RODI gauge.
"""

from __future__ import annotations

import argparse
import dataclasses
import json
import math
import sys
import time
from pathlib import Path

import cv2
import numpy as np

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parents[2] / "worker"))

from scenarios import Capture, random_tyre, shoot  # noqa: E402
from rodi_worker import tread_aruco as tread  # noqa: E402

BASE_CARD = Capture("card", img_w=1280, img_h=960, dist=300.0, elev_deg=1.5)
BASE_STICK = Capture("stick", img_w=1280, img_h=960, dist=250.0, elev_deg=10.0, gap=1.2)


def one(cap: Capture, seed: int, exp: str, level, groove_pick: int | None = None, save: Path | None = None) -> dict:
    rng = np.random.default_rng(seed)
    tyre, depths = random_tyre(rng)
    # phase of TWI / lateral grooves differs per photo
    rng2 = np.random.default_rng(seed * 7919 + 13)
    tyre.twi_theta = (rng2.uniform(0, 2 * math.pi) + np.arange(6) * 2 * math.pi / 6).tolist()
    tyre.lat_phase = float(rng2.uniform(0, 28))
    gi = groove_pick if groove_pick is not None else int(rng.integers(0, len(tyre.grooves)))
    gx, gwt, gwb, gd = tyre.grooves[gi]
    cap = dataclasses.replace(cap)
    cap.img_h = int(round(cap.img_w * 3 / 4))
    if cap.method == "card":
        cap.aim_x = gx + cap.aim_x  # aim_x in the base capture = aiming error
    else:
        cap.groove = gi
    t0 = time.time()
    img = shoot(cap, tyre, seed=seed)
    t_render = time.time() - t0
    ok, buf = cv2.imencode(".jpg", img, [cv2.IMWRITE_JPEG_QUALITY, 97])
    data = buf.tobytes()
    if save is not None:
        save.mkdir(parents=True, exist_ok=True)
        cv2.imwrite(str(save / f"{exp}_{level}_{seed}.jpg"), img)
    row = {"exp": exp, "level": level, "seed": seed, "method": cap.method, "groove": gi, "gt_mm": gd,
           "gt_x": gx, "gt_wt": gwt, "R": tyre.R, "cap": dataclasses.asdict(cap), "render_s": round(t_render, 1)}
    for corr in (True, False):
        zs, info = tread.measure_one("x.jpg", data, {"perspective_correction": corr, "debug": False,
                                                    "tyre_radius_mm": 315.0})
        key = "corr" if corr else "raw"
        m, conf, warns, extra = None, None, list(info.get("warnings", [])), {}
        if cap.method == "card":
            cands = [z for z in zs if z.get("x_mm") is not None and abs(z["x_mm"] - gx) < 5.0]
            if cands:
                z = min(cands, key=lambda z: abs(z["x_mm"] - gx))
                m, conf = z["mm"], z["confidence"]
                warns += z["warnings"]
                extra = {"x_mm": z["x_mm"], "ray_slope": z["ray_slope"], "limit": z["visible_limit_mm"]}
        else:
            if zs:
                m, conf = zs[0]["mm"], zs[0]["confidence"]
                warns += zs[0]["warnings"]
        row[f"mm_{key}"] = m
        row[f"conf_{key}"] = conf
        row[f"warn_{key}"] = warns
        row[f"extra_{key}"] = extra
        if corr:
            row["cam_est"] = info.get("camera_mm")
    return row


DONE: set = set()


def sweep(name: str, base: Capture, field: str, levels: list, n: int, seed0: int, out, save=None):
    for lv in levels:
        cap = dataclasses.replace(base, **{field: lv})
        for s in range(n):
            if (name, str(lv), seed0 + s) in DONE:
                continue
            r = one(cap, seed0 + s, name, lv, save=save)
            out.write(json.dumps(r) + "\n")
            out.flush()
            e = None if r["mm_corr"] is None else r["mm_corr"] - r["gt_mm"]
            print(f"{name} {field}={lv} seed={seed0+s} gt={r['gt_mm']:.2f} corr={r['mm_corr']} raw={r['mm_raw']} "
                  f"err={e if e is None else round(e,3)} ({r['render_s']}s)", flush=True)


def monte_carlo(name: str, base: Capture, n: int, seed0: int, out, rand, save=None):
    """Receptionist-like: all error sources drawn at once (distributions in `rand`)."""
    for s in range(n):
        if (name, "mc", seed0 + s) in DONE:
            continue
        rng = np.random.default_rng(10_000 + seed0 + s)
        kw = {k: float(f(rng)) for k, f in rand.items()}
        cap = dataclasses.replace(base, **kw)
        r = one(cap, seed0 + s, name, "mc", save=save)
        r["draw"] = kw
        out.write(json.dumps(r) + "\n")
        out.flush()
        e = None if r["mm_corr"] is None else r["mm_corr"] - r["gt_mm"]
        print(f"{name} seed={seed0+s} gt={r['gt_mm']:.2f} corr={r['mm_corr']} err={e if e is None else round(e,3)} "
              f"{ {k: round(v,2) for k,v in kw.items()} }", flush=True)


CARD_MC = {
    "elev_deg": lambda r: r.normal(1.5, 2.0),
    "yaw_deg": lambda r: r.normal(0, 1.5),
    "roll_deg": lambda r: r.normal(0, 4.0),
    "lean_deg": lambda r: r.normal(0, 2.0),
    "aim_x": lambda r: r.normal(0, 6.0),
    "dist": lambda r: r.uniform(250, 380),
    "fmul": lambda r: r.uniform(0.68, 0.85),
    "blur": lambda r: r.uniform(0.7, 1.8),
    "noise": lambda r: r.uniform(1.5, 4.0),
}
# Same receptionist, but the card is glued on a rigid 90-degree block (fold error ~0.5 deg)
# and the overlay asks for a re-take when the aimed groove is off-axis (aim/yaw tighter).
CARD_MC_RIGID = dict(CARD_MC, lean_deg=lambda r: r.normal(0, 0.5), yaw_deg=lambda r: r.normal(0, 1.0),
                     aim_x=lambda r: r.normal(0, 4.0))
STICK_MC = {
    "elev_deg": lambda r: max(2.0, r.normal(10.0, 3.0)),  # protocol: look slightly down, 8-15 deg
    "yaw_deg": lambda r: r.normal(0, 10.0),
    "roll_deg": lambda r: r.normal(0, 4.0),
    "lean_deg": lambda r: r.normal(0, 4.0),
    "gap": lambda r: r.uniform(0.9, 2.2),
    "dist": lambda r: r.uniform(180, 320),
    "fmul": lambda r: r.uniform(0.68, 0.85),
    "blur": lambda r: r.uniform(0.7, 1.8),
    "noise": lambda r: r.uniform(1.5, 4.0),
}


def run(exp: str, out_dir: Path, n: int, save_imgs: bool, n_mc: int = 60):
    out_dir.mkdir(parents=True, exist_ok=True)
    save = out_dir / "img" if save_imgs else None
    rows_path = out_dir / "rows.jsonl"
    if rows_path.exists():  # resume: skip (exp, level, seed) already measured
        for line in open(rows_path):
            r = json.loads(line)
            DONE.add((r["exp"], str(r["level"]), r["seed"]))
    with open(rows_path, "a") as f:
        # Baseline = BASE_CARD (elev 1.5 deg, aim 0, yaw 0, lean 0, 1280 px, 300 mm, f exact) = card_aim level 0.
        if exp in ("card_sweeps", "all"):
            sweep("card_elev", BASE_CARD, "elev_deg", [-3.0, 0.0, 1.5, 3.0, 5.0, 8.0], n, 100, f, save)
            sweep("card_aim", BASE_CARD, "aim_x", [0.0, 10.0, 20.0, 35.0], n, 200, f, save)
            sweep("card_yaw", BASE_CARD, "yaw_deg", [2.0, 4.0], n, 200, f, save)
            sweep("card_lean", BASE_CARD, "lean_deg", [-5.0, 5.0], n, 200, f, save)
            sweep("card_res", BASE_CARD, "img_w", [960, 2880], n, 200, f, save)
            sweep("card_fmul", BASE_CARD, "fmul", [0.62, 0.9], n, 200, f, save)
            sweep("card_blur", BASE_CARD, "blur", [2.0], n, 200, f, save)
            sweep("card_dist", BASE_CARD, "dist", [450.0], n, 200, f, save)
        if exp in ("card_mc", "all"):
            monte_carlo("card_mc", BASE_CARD, n_mc, 1000, f, CARD_MC, save)
        if exp in ("card_mc_rigid", "all"):
            monte_carlo("card_mc_rigid", BASE_CARD, n_mc, 1000, f, CARD_MC_RIGID, save)
        if exp in ("stick_sweeps", "all"):
            sweep("stick_elev", BASE_STICK, "elev_deg", [2.0, 6.0, 10.0, 15.0, 20.0], n, 2100, f, save)
            sweep("stick_gap", BASE_STICK, "gap", [2.0, 3.0], n, 2100, f, save)
        if exp in ("stick_mc", "all"):
            monte_carlo("stick_mc", BASE_STICK, n_mc, 3000, f, STICK_MC, save)


def _img_h(row):
    return row["cap"]["img_w"]


def twi_shadow(row: dict) -> bool:
    """True if a wear bar (TWI) of the aimed groove lies near the tangent/contact point.

    Card: the silhouette is formed within ~sqrt(2 R 1.6) = 32 mm of arc of the tangent
    point (bar 10 mm long) -> a bar there hides the groove bottom (reads ~1.6 mm shallow).
    Stick: the strip rests on a bar if the bar is under its 30 mm bottom edge.
    Recomputed from the seed exactly as one() built the scene.
    """
    seed = row["seed"]
    rng = np.random.default_rng(seed)
    tyre, _ = random_tyre(rng)
    rng2 = np.random.default_rng(seed * 7919 + 13)
    twi = rng2.uniform(0, 2 * math.pi) + np.arange(6) * 2 * math.pi / 6
    if row["gt_mm"] <= 1.6:
        return False
    cap = row["cap"]
    if row["method"] == "card":
        th_t = math.radians(cap["elev_deg"] + cap["lean_deg"])  # tangent point moves towards the camera
        win = math.sqrt(2 * tyre.R * 1.6) + 5.0
    else:
        th_t = 0.0
        win = 15.0 + 5.0
    a = (twi - th_t + math.pi) % (2 * math.pi) - math.pi
    return bool(np.any(np.abs(a) * tyre.R < win))


def summarize(out_dir: Path) -> str:
    rows = [json.loads(l) for l in open(out_dir / "rows.jsonl")]
    # img_h follows img_w at 4:3 in sweeps (fix up for the resolution sweep)
    from collections import OrderedDict

    groups: "OrderedDict[tuple, list]" = OrderedDict()
    for r in rows:
        groups.setdefault((r["exp"], str(r["level"])), []).append(r)
    lines = ["| experiment | level | n | miss | TWI | MAE | bias | P90 abs | <=0.5 | <=1.0 | MAE w/o TWI | bias w/o TWI | MAE no-corr w/o TWI |",
             "|---|---|---|---|---|---|---|---|---|---|---|---|---|"]
    for (exp, lv), rs in groups.items():
        tw = [twi_shadow(r) for r in rs]
        e = np.array([r["mm_corr"] - r["gt_mm"] for r in rs if r["mm_corr"] is not None])
        ef = np.array([r["mm_corr"] - r["gt_mm"] for r, t in zip(rs, tw) if r["mm_corr"] is not None and not t])
        e2f = np.array([r["mm_raw"] - r["gt_mm"] for r, t in zip(rs, tw) if r["mm_raw"] is not None and not t])
        miss = sum(r["mm_corr"] is None for r in rs)
        if len(e) == 0:
            lines.append(f"| {exp} | {lv} | {len(rs)} | {miss} | {sum(tw)} | - | - | - | - | - | - | - | - |")
            continue
        f = lambda a, fn: (f"{fn(a):.3f}" if len(a) else "-")
        lines.append(
            f"| {exp} | {lv} | {len(rs)} | {miss} | {sum(tw)} | {np.mean(np.abs(e)):.3f} | {np.mean(e):+.3f} | "
            f"{np.percentile(np.abs(e), 90):.3f} | {np.mean(np.abs(e) <= 0.5)*100:.0f}% | {np.mean(np.abs(e) <= 1.0)*100:.0f}% | "
            f"{f(np.abs(ef), np.mean)} | {f(ef, np.mean)} | {f(np.abs(e2f), np.mean)} |"
        )
    return "\n".join(lines)


if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    ap.add_argument("--exp", default="all")
    ap.add_argument("--out", default="out/l3sim")
    ap.add_argument("--n", type=int, default=8)
    ap.add_argument("--n-mc", type=int, default=60)
    ap.add_argument("--save-images", action="store_true")
    ap.add_argument("--summarize", default=None)
    a = ap.parse_args()
    if a.summarize:
        print(summarize(Path(a.summarize)))
    else:
        run(a.exp, Path(a.out), a.n, a.save_images, a.n_mc)
        print(summarize(Path(a.out)))
