"""L3 method router: which reference object is in this tread photo?

    ARUCO -> option A (printed ArUco card / depth stick, module tread_aruco)
    COIN  -> option B (EUR 1 coin in the groove, module tread_coin)
    NONE  -> option C (no reference: TWI ratio / VLM, module tread_noref)

Detection only; it never measures. Cheap (< 100 ms on a 12 MP photo, downscaled).

ArUco: cv2.aruco, dictionary DICT_4X4_50 by default (RODI_ARUCO_DICT to override).
  Must match the dictionary option A prints. Any decoded marker => ARUCO.
Coin: Hough circles (+ bright-blob circles for coins half hidden in a groove), then a
  bimetal colour test: EUR 1 = silver (low saturation) centre + gold (yellow hue) ring;
  EUR 2 (reverse) only with RODI_COIN_EUR2=1. Brightness is judged relative to the gold part; the rim must be
  surrounded by dark rubber; gold must cover >= half of the angular sectors.
"""

from __future__ import annotations

import os
from typing import Any

import cv2
import numpy as np

ARUCO_DICT = os.environ.get("RODI_ARUCO_DICT", "DICT_4X4_50")  # = L3-A l3_targets.ARUCO_DICT
COIN_EUR2 = os.environ.get("RODI_COIN_EUR2") == "1"
MAX_SIDE = 1280


def _downscale(bgr: np.ndarray) -> tuple[np.ndarray, float]:
    h, w = bgr.shape[:2]
    s = min(1.0, MAX_SIDE / max(h, w))
    if s < 1.0:
        bgr = cv2.resize(bgr, (int(w * s), int(h * s)), interpolation=cv2.INTER_AREA)
    return bgr, s


def detect_aruco(bgr: np.ndarray) -> dict[str, Any] | None:
    gray = cv2.cvtColor(bgr, cv2.COLOR_BGR2GRAY) if bgr.ndim == 3 else bgr
    d = cv2.aruco.getPredefinedDictionary(getattr(cv2.aruco, ARUCO_DICT))
    params = cv2.aruco.DetectorParameters()
    params.cornerRefinementMethod = cv2.aruco.CORNER_REFINE_SUBPIX
    det = cv2.aruco.ArucoDetector(d, params)
    corners, ids, _ = det.detectMarkers(gray)
    if ids is None or len(ids) == 0:
        return None
    # False-positive guard (measured: 1 tiny 18x9 px "marker" in 226 real RODI frames):
    # a printed 20 mm marker in a tread close-up is large and roughly square.
    min_side = max(16.0, 0.02 * min(gray.shape[:2]))
    keep_ids, keep_c = [], []
    for c, i in zip(corners, ids.ravel()):
        q = c.reshape(4, 2)
        sides = np.linalg.norm(q - np.roll(q, 1, axis=0), axis=1)
        if sides.min() >= min_side and sides.max() / max(sides.min(), 1e-6) <= 2.5:
            keep_ids.append(int(i))
            keep_c.append(q.round(2).tolist())
    if not keep_ids:
        return None
    return {"dict": ARUCO_DICT, "ids": keep_ids, "corners": keep_c}


def _coin_colour(hsv: np.ndarray, cx: float, cy: float, r: float) -> dict[str, Any] | None:
    """Bimetal test inside a candidate circle. Brightness is judged RELATIVE to the gold
    part (same light falls on both metals); rubber (occlusion) is darker and grey."""
    h, w = hsv.shape[:2]
    x0, x1 = int(max(0, cx - r)), int(min(w, cx + r + 1))
    y0, y1 = int(max(0, cy - r)), int(min(h, cy + r + 1))
    if x1 - x0 < 6 or y1 - y0 < 6:
        return None
    yy, xx = np.mgrid[y0:y1, x0:x1]
    rr = (np.hypot(xx - cx, yy - cy) / r).ravel()
    px = hsv[y0:y1, x0:x1].reshape(-1, 3).astype(np.float32)
    hue, sat, val = px[:, 0], px[:, 1], px[:, 2]
    ring = (rr > 0.76) & (rr < 0.95)
    centre = rr < 0.6
    if ring.sum() < 20 or centre.sum() < 20:
        return None
    gold = (hue >= 14) & (hue <= 36) & (sat >= 55) & (val >= 50)
    # Context: the coin is pushed into black rubber. A good part of the ring just outside
    # the rim must be much darker than the metal (kills grey/yellow car paint, signs, rims:
    # the measured FP source). Only a part: in a low side view the top is background.
    yy2, xx2 = np.mgrid[int(max(0, cy - 1.3 * r)):int(min(h, cy + 1.3 * r + 1)), int(max(0, cx - 1.3 * r)):int(min(w, cx + 1.3 * r + 1))]
    rr2 = np.hypot(xx2 - cx, yy2 - cy) / r
    out_v = hsv[yy2, xx2, 2][(rr2 > 1.08) & (rr2 < 1.3)].astype(np.float32)
    ang = (np.degrees(np.arctan2(yy - cy, xx - cx)).ravel() + 360) % 360
    best = None
    kinds = [("EUR1", ring, centre)]
    if COIN_EUR2:  # off by default: option B measures EUR 1 only, and "gold blob in a grey
        kinds.append(("EUR2", centre, ring))  # ring" was 13/13 of the real-frame false positives
    for kind, gpart, spart in kinds:
        g_frac = float((gpart & gold).sum()) / gpart.sum()
        if g_frac < 0.3:
            continue
        vg = float(np.median(val[gpart & gold]))
        if out_v.size < 20 or float(np.mean(out_v < 0.5 * vg)) < 0.25:
            continue
        # the gold part must cover >= 50% of the angular sectors (a coin pushed edge-first
        # into a groove still shows more than half of its rim)
        sect = np.floor(ang / 22.5).astype(int)
        cov = np.mean([((gpart & (sect == k)).sum() > 0 and (gpart & gold & (sect == k)).sum() / max(1, (gpart & (sect == k)).sum()) > 0.5) for k in range(16)])
        if cov < 0.5:
            continue
        silver = (sat < 60) & (val >= 0.6 * vg)
        s_frac = float((spart & silver).sum()) / spart.sum()
        wrong = float((spart & gold).sum()) / spart.sum()  # a plain brass disc is not a EUR coin
        sc = min(g_frac, s_frac) - wrong
        if s_frac >= 0.3 and wrong < 0.2 and sc >= 0.35 and (best is None or sc > best["score"]):
            best = {"type": kind, "score": round(float(sc), 3), "gold_frac": round(float(g_frac), 2),
                    "silver_frac": round(float(s_frac), 2)}
    return best


def _fit_circle(pts: np.ndarray) -> tuple[float, float, float] | None:
    if len(pts) < 8:
        return None
    A = np.c_[2 * pts, np.ones(len(pts))]
    try:
        (cx, cy, k), *_ = np.linalg.lstsq(A, (pts ** 2).sum(1), rcond=None)
    except np.linalg.LinAlgError:
        return None
    r2 = k + cx * cx + cy * cy
    return (float(cx), float(cy), float(np.sqrt(r2))) if r2 > 0 else None


def detect_coin(bgr: np.ndarray) -> dict[str, Any] | None:
    if bgr.ndim != 3:
        return None
    small, s = _downscale(bgr)
    h, w = small.shape[:2]
    hsv = cv2.cvtColor(small, cv2.COLOR_BGR2HSV)
    gray = cv2.cvtColor(small, cv2.COLOR_BGR2GRAY)
    rmin, rmax = min(h, w) * 0.03, min(h, w) * 0.6
    cands: list[tuple[float, float, float]] = []
    circ = cv2.HoughCircles(cv2.medianBlur(gray, 5), cv2.HOUGH_GRADIENT_ALT, dp=1.5, minDist=min(h, w) * 0.05,
                            param1=150, param2=0.6, minRadius=int(rmin), maxRadius=int(rmax))
    if circ is not None:
        cands += [tuple(map(float, c)) for c in circ.reshape(-1, 3)]
    # Coins half hidden in a groove: Hough often misses them; the gold part is distinctive.
    gold = (((hsv[..., 0] >= 14) & (hsv[..., 0] <= 36) & (hsv[..., 1] >= 55) & (hsv[..., 2] >= 50))).astype(np.uint8)
    gold = cv2.morphologyEx(gold, cv2.MORPH_CLOSE, np.ones((5, 5), np.uint8))
    cnts, _ = cv2.findContours(gold, cv2.RETR_EXTERNAL, cv2.CHAIN_APPROX_NONE)
    for c in cnts:
        if cv2.contourArea(c) < (rmin ** 2) * 0.5:
            continue
        hull = cv2.convexHull(c).reshape(-1, 2).astype(np.float64)
        fit = _fit_circle(hull)
        if fit is None:
            continue
        cx, cy, r = fit
        d = np.hypot(hull[:, 0] - cx, hull[:, 1] - cy)
        arc = hull[np.abs(d - r) < 0.08 * r]  # drop the straight occlusion chord
        fit2 = _fit_circle(arc)
        if fit2 is not None:
            cx, cy, r = fit2
        for rr in (r, r / 0.71):  # EUR1: gold ring = outer edge; EUR2: gold centre = inner disc
            if rmin < rr < rmax:
                cands.append((cx, cy, rr))
    best = None
    for cx, cy, r in cands:
        if min(cx, cy, w - cx, h - cy) < 0.5 * r:
            continue  # the coin's centre and most of its disc must be in frame
        col = _coin_colour(hsv, cx, cy, r)
        if col and (best is None or col["score"] > best["score"]):
            best = {**col, "cx": round(cx / s, 1), "cy": round(cy / s, 1), "r": round(r / s, 1)}
    return best


def detect_reference(bgr: np.ndarray) -> dict[str, Any]:
    """-> {"reference": "ARUCO"|"COIN"|"NONE", "option": "A"|"B"|"C", "aruco": ..., "coin": ...}"""
    small, s = _downscale(bgr)
    ar = detect_aruco(small)
    if ar is not None:
        ar["corners"] = [[[x / s, y / s] for x, y in c] for c in ar["corners"]]
    coin = detect_coin(bgr)
    if ar is not None:
        ref, opt = "ARUCO", "A"
    elif coin is not None:
        ref, opt = "COIN", "B"
    else:
        ref, opt = "NONE", "C"
    return {"reference": ref, "option": opt, "aruco": ar, "coin": coin}
