"""L2-B evaluation helpers (run by hand; not part of pytest).

  geometry:  python tests/eval_l2b.py geom  --synth /tmp/l2b/synth  [--real-gt gt_points.json --frames DIR]
  ocr:       python tests/eval_l2b.py score --labels /tmp/l2b/synth/labels.csv --out /tmp/l2b/out_both

`score` compares rodi-grade l2 outputs (one JSON per element) with labels.csv
(id,size,load_speed,dot_week,dot_year). `geom` reports rim-ellipse IoU / centre error.
"""

from __future__ import annotations

import argparse
import csv
import json
import math
import os
import sys
import time

import cv2
import numpy as np

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))
from rodi_worker import preprocess as P  # noqa: E402


def _mask(shape, cx, cy, a, b, ang_deg):
    m = np.zeros(shape, np.uint8)
    cv2.ellipse(m, ((cx, cy), (2 * a, 2 * b), ang_deg), 1, -1)
    return m


def _iou(shape, e1, e2):
    m1, m2 = _mask(shape, *e1), _mask(shape, *e2)
    return float((m1 & m2).sum()) / max(1, int((m1 | m2).sum()))


def geom(args):
    rows = []
    if args.synth:
        gt = json.load(open(os.path.join(args.synth, "geometry.json")))
        for eid, g in sorted(gt.items()):
            img = cv2.imread(os.path.join(args.synth, eid + ".jpg"))
            t = time.perf_counter()
            wh = P.find_wheel(img)
            dt = (time.perf_counter() - t) * 1000
            ge = (g["cx"], g["cy"], g["a_x"], g["b_y"], g["angle_deg"])
            if wh is None:
                rows.append(("synth", eid, 0.0, None, None, dt, 0.0))
                continue
            iou = _iou(img.shape[:2], ge, (wh.cx, wh.cy, wh.a, wh.b, wh.phi_deg))
            cerr = math.hypot(wh.cx - g["cx"], wh.cy - g["cy"]) / g["b_y"]
            terr = abs((wh.s_tyre or 0) - g["s_tyre"]) if wh.s_tyre else None
            rows.append(("synth", eid, iou, cerr, terr, dt, wh.score))
    if args.real_gt:
        gt = json.load(open(args.real_gt))
        for k, pts in gt.items():
            if k.startswith("_"):
                continue
            img = cv2.imread(os.path.join(args.frames, k + ".png"))
            (cx, cy), (w, h), ang = cv2.fitEllipse(np.array(pts, np.float32).reshape(-1, 1, 2))
            t = time.perf_counter()
            wh = P.find_wheel(img)
            dt = (time.perf_counter() - t) * 1000
            if wh is None:
                rows.append(("real", k, 0.0, None, None, dt, 0.0))
                continue
            iou = _iou(img.shape[:2], (cx, cy, w / 2, h / 2, ang), (wh.cx, wh.cy, wh.a, wh.b, wh.phi_deg))
            cerr = math.hypot(wh.cx - cx, wh.cy - cy) / (max(w, h) / 2)
            rows.append(("real", k, iou, cerr, None, dt, wh.score))
    for r in rows:
        print(f"{r[0]:5s} {r[1]:28s} IoU {r[2]:.2f}  centre_err/R {'-' if r[3] is None else f'{r[3]:.3f}'}"
              f"  s_tyre_err {'-' if r[4] is None else f'{r[4]:.2f}'}  score {r[6]:.2f}  {r[5]:.0f} ms")
    for kind in ("synth", "real"):
        rs = [r for r in rows if r[0] == kind]
        if rs:
            ious = [r[2] for r in rs]
            print(f"{kind}: n={len(rs)} IoU>=0.8: {sum(i >= 0.8 for i in ious)}/{len(rs)}  median IoU {np.median(ious):.2f}"
                  f"  median ms {np.median([r[5] for r in rs]):.0f}")


def score(args):
    labels = {r["id"]: r for r in csv.DictReader(open(args.labels))}
    n = ok_size = ok_ls = ok_dot = ok_all = 0
    secs = []
    groups: dict[str, list[int]] = {}
    for eid, lab in sorted(labels.items()):
        p = os.path.join(args.out, eid + ".json")
        if not os.path.exists(p):
            continue
        r = json.load(open(p))
        n += 1
        size = f"{r['width_mm']}/{r['aspect_pct']}R{r['rim_in']:g}" if r.get("width_mm") else None
        ls = f"{r['load_index']}{r['speed_symbol']}" if r.get("load_index") else None
        s_ok, l_ok = size == lab["size"], ls == lab["load_speed"]
        d_ok = r.get("dot_week") == int(lab["dot_week"]) and r.get("dot_year") == int(lab["dot_year"])
        ok_size += s_ok
        ok_ls += l_ok
        ok_dot += d_ok
        ok_all += s_ok and l_ok and d_ok
        secs.append(r.get("elapsed_ms", 0) / 1000)
        for tag in eid.split("_")[1:]:
            groups.setdefault(tag, [0, 0])
            groups[tag][0] += s_ok
            groups[tag][1] += 1
        if args.verbose:
            print(f"{eid:28s} size {size!s:12s} {'OK ' if s_ok else 'BAD'} ls {ls!s:5s} {'OK ' if l_ok else 'BAD'}"
                  f" dot {r.get('dot_week')}/{r.get('dot_year')} {'OK' if d_ok else 'BAD'} conf {r.get('confidence')}")
    print(f"n={n} size {ok_size}/{n}  load+speed {ok_ls}/{n}  DOT week+year {ok_dot}/{n}  all {ok_all}/{n}"
          f"  median s/image {np.median(secs) if secs else 0:.1f}")
    print("size accuracy by factor:", {k: f"{v[0]}/{v[1]}" for k, v in sorted(groups.items())})


if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)
    g = sub.add_parser("geom")
    g.add_argument("--synth")
    g.add_argument("--real-gt")
    g.add_argument("--frames")
    s = sub.add_parser("score")
    s.add_argument("--labels", required=True)
    s.add_argument("--out", required=True)
    s.add_argument("-v", "--verbose", action="store_true")
    a = ap.parse_args()
    geom(a) if a.cmd == "geom" else score(a)
