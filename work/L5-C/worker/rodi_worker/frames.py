"""L5 option C: classical per-frame cues for a walk-around video.

The worker measures pixels only. It returns raw cues per sampled frame; the Go
side (internal/intake/views.go) turns them into vehicle-frame views/sides with
an HMM. Nothing here names LEFT/RIGHT (ARCHITECTURE.md §6: the worker decides
nothing).

Cues per sample (all coordinates normalised to [0,1] of the upright frame):
  sharpness    variance of the Laplacian (blur gate / keyframe choice)
  flow_dx      median horizontal Farneback flow in the lower 60 % of the frame
               (car body + near ground), in frame-widths per second. Sign gives
               the walk direction: + = content moves right.
  flow_bg_dx   same for the top 25 % (background, moves the opposite way)
  plate        best licence-plate candidate {x, y, w, h, score} or null
  red_frac     fraction of saturated red pixels (tail lights)
  red_cx       x centroid of the red pixels (null if none)
  plate_red    red fraction in a band around the plate (front ≈ 0, rear > 0)
  brightness   mean V

CLI:  python -m rodi_worker.frames VIDEO [--fps 4] [--keyframes DIR] > cues.json
"""

from __future__ import annotations

import json
import os
import sys
from typing import Any

import cv2
import numpy as np

VERSION = "l5c-cues-3"
WORK_W = 240  # analysis width (upright frame), px
PLATE_W = 480  # plate search width; plates are ~40-90 px wide here


def _resize(frame: np.ndarray, w: int) -> np.ndarray:
    h = int(round(frame.shape[0] * w / frame.shape[1]))
    return cv2.resize(frame, (w, h), interpolation=cv2.INTER_AREA)


def _textured_median(fx: np.ndarray, mag: np.ndarray, y0: int, y1: int, W: int, dt: float) -> float | None:
    f, m = fx[y0:y1], mag[y0:y1]
    thr = max(8.0, float(np.percentile(m, 80)))
    sel = f[m >= thr]
    if sel.size < 30:
        return None
    return round(float(np.median(sel)) / W / dt, 4)


def detect_plate(bgr: np.ndarray) -> dict[str, float] | None:
    """Classical plate localisation by glyph grouping (tilt-tolerant):
    black-hat → dark-on-bright blobs → glyph-shaped components → union of
    aligned neighbours of similar height → ≥4 in a row on a bright
    background. Works on the PLATE_W-wide frame; returns the best group."""
    UH, UW = bgr.shape[:2]
    gray = cv2.cvtColor(bgr, cv2.COLOR_BGR2GRAY)
    med = float(np.median(gray))
    best = None
    for k in (13, 25):
        bh = cv2.morphologyEx(gray, cv2.MORPH_BLACKHAT, cv2.getStructuringElement(cv2.MORPH_RECT, (k, k)))
        _, th = cv2.threshold(bh, 0, 255, cv2.THRESH_BINARY + cv2.THRESH_OTSU)
        if th.mean() > 0.35 * 255:
            continue
        n, _, st, cen = cv2.connectedComponentsWithStats(th, 8)
        g = []  # glyph candidates: x, y, w, h, cx, cy
        for i in range(1, n):
            x, y, w, h, a = st[i]
            if not (7 <= h <= 0.12 * UH) or w > h:
                continue
            if not 1.1 <= h / max(w, 1) <= 6 or not 0.15 <= a / (w * h) <= 0.95:
                continue
            g.append((x, y, w, h, x + w / 2, y + h / 2))
        if len(g) < 4 or len(g) > 400:
            continue
        parent = list(range(len(g)))

        def find(i: int) -> int:
            while parent[i] != i:
                parent[i] = parent[parent[i]]
                i = parent[i]
            return i

        order = sorted(range(len(g)), key=lambda i: g[i][4])
        for ii, i in enumerate(order):
            for j in order[ii + 1 :]:
                dx = g[j][4] - g[i][4]
                hm = max(g[i][3], g[j][3])
                if dx > 2.2 * hm:
                    break
                if max(g[i][3], g[j][3]) / min(g[i][3], g[j][3]) > 1.45:
                    continue
                if abs(g[j][5] - g[i][5]) > 0.25 * dx + 0.3 * hm:
                    continue
                parent[find(j)] = find(i)
        groups: dict[int, list[int]] = {}
        for i in range(len(g)):
            groups.setdefault(find(i), []).append(i)
        for idx in groups.values():
            if not 4 <= len(idx) <= 10:
                continue
            xs0 = min(g[i][0] for i in idx)
            ys0 = min(g[i][1] for i in idx)
            xs1 = max(g[i][0] + g[i][2] for i in idx)
            ys1 = max(g[i][1] + g[i][3] for i in idx)
            mh = float(np.median([g[i][3] for i in idx]))
            if (xs1 - xs0) < 2.0 * mh:
                continue
            # bright plate background around the glyphs
            pad = int(0.25 * mh)
            roi = gray[max(0, ys0 - pad) : ys1 + pad, max(0, xs0 - pad) : xs1 + pad]
            bg = float(np.percentile(roi, 80))
            fg = float(np.percentile(roi, 10))
            contrast = bg - fg
            if contrast < 50 or bg < max(60.0, 1.2 * med):  # relative: dark garages (jordi)
                continue
            # Plate margins above/below the glyph row are plain (grating,
            # gravel and grilles repeat dark blobs there).
            m = max(3, int(0.4 * mh))
            above = th[max(0, ys0 - m) : max(0, ys0 - 1), xs0:xs1]
            below = th[ys1 + 1 : ys1 + m, xs0:xs1]
            busy = max(float(above.mean()) if above.size else 1.0, float(below.mean()) if below.size else 1.0) / 255.0
            if busy > 0.18:
                continue
            score = min(1.0, len(idx) / 6.0) * min(1.0, contrast / 130.0) * (1.0 - busy)
            cand = {"x": xs0 / UW, "y": ys0 / UH, "w": (xs1 - xs0) / UW, "h": (ys1 - ys0) / UH,
                    "score": round(float(score), 3), "n_glyphs": len(idx)}
            cand = {k: (float(v) if k != "n_glyphs" else int(v)) for k, v in cand.items()}
            if best is None or cand["score"] > best["score"]:
                best = cand
    return best


def red_cue(hsv: np.ndarray) -> tuple[float, float | None]:
    h, s, v = hsv[..., 0], hsv[..., 1], hsv[..., 2]
    m = ((h <= 7) | (h >= 172)) & (s >= 170) & (v >= 150)  # strict: lit/saturated tail lights, not red paint stripes
    frac = float(m.mean())
    if frac < 1e-4:
        return frac, None
    xs = np.nonzero(m)[1]
    return frac, float(xs.mean() / hsv.shape[1])


def plate_red(hsv: np.ndarray, plate: dict[str, float]) -> float:
    """Tail-light red in a full-width band from 4 plate-heights above to 2
    below the plate. Rear plates sit between the tail lights; front plates do
    not. Measured on the 5 samples: front ≈ 0, rear ≥ 3e-4 (bea's red parking
    lamp lights the flank, not this band)."""
    H = hsv.shape[0]
    ph = max(plate["h"], 0.02)
    y0 = int(max(0.0, plate["y"] - 4 * ph) * H)
    y1 = int(min(1.0, plate["y"] + 2 * ph) * H)
    b = hsv[y0:y1]
    if b.size == 0:
        return 0.0
    m = ((b[..., 0] <= 7) | (b[..., 0] >= 172)) & (b[..., 1] >= 170) & (b[..., 2] >= 150)
    return float(m.mean())


def analyse(path: str, fps: float = 4.0, keyframes_dir: str | None = None) -> dict[str, Any]:
    cap = cv2.VideoCapture(path)  # OpenCV >= 4.5 applies the rotation side-data
    if not cap.isOpened():
        raise ValueError(f"cannot open {path}")
    src_fps = cap.get(cv2.CAP_PROP_FPS) or 30.0
    n_frames = int(cap.get(cv2.CAP_PROP_FRAME_COUNT) or 0)
    step = 1.0 / fps
    samples: list[dict[str, Any]] = []
    prev_gray = None
    prev_t = None
    next_t = 0.0
    width = height = None
    idx = -1
    while True:
        ok = cap.grab()
        if not ok:
            break
        idx += 1
        t = cap.get(cv2.CAP_PROP_POS_MSEC) / 1000.0
        if t <= 0 and idx > 0:
            t = idx / src_fps
        if t + 1e-6 < next_t:
            continue
        ok, frame = cap.retrieve()
        if not ok:
            break
        next_t += step
        if width is None:
            height, width = frame.shape[:2]
        small = _resize(frame, WORK_W)
        gray = cv2.cvtColor(small, cv2.COLOR_BGR2GRAY)
        hsv = cv2.cvtColor(small, cv2.COLOR_BGR2HSV)
        H, W = gray.shape
        s: dict[str, Any] = {"t": round(t, 3)}
        s["sharpness"] = round(float(cv2.Laplacian(gray, cv2.CV_64F).var()), 1)
        s["brightness"] = round(float(hsv[..., 2].mean()) / 255.0, 3)
        if prev_gray is not None and prev_gray.shape == gray.shape:
            flow = cv2.calcOpticalFlowFarneback(prev_gray, gray, None, 0.5, 4, 21, 3, 5, 1.1, 0)
            dt = max(1e-3, t - prev_t)
            fx = flow[..., 0]
            # Only textured pixels carry flow; plain concrete / dark paint
            # would pull the median to 0 (jordi, bea).
            mag = cv2.magnitude(cv2.Sobel(prev_gray, cv2.CV_32F, 1, 0), cv2.Sobel(prev_gray, cv2.CV_32F, 0, 1))
            s["flow_dx"] = _textured_median(fx, mag, int(H * 0.4), H, W, dt)
            s["flow_bg_dx"] = _textured_median(fx, mag, 0, int(H * 0.25), W, dt)
        else:
            s["flow_dx"] = None
            s["flow_bg_dx"] = None
        s["plate"] = detect_plate(_resize(frame, PLATE_W))
        rf, rcx = red_cue(hsv)
        s["plate_red"] = None if s["plate"] is None else round(plate_red(hsv, s["plate"]), 5)
        s["red_frac"] = round(rf, 4)
        s["red_cx"] = None if rcx is None else round(rcx, 3)
        if keyframes_dir:
            os.makedirs(keyframes_dir, exist_ok=True)
            name = f"f_{int(round(t * 1000)):06d}.jpg"
            cv2.imwrite(os.path.join(keyframes_dir, name), _resize(frame, min(720, frame.shape[1])),
                        [cv2.IMWRITE_JPEG_QUALITY, 85])
            s["frame"] = name
        samples.append(s)
        prev_gray, prev_t = gray, t
    cap.release()
    dur = (n_frames / src_fps) if n_frames else (samples[-1]["t"] if samples else 0.0)
    return {
        "version": VERSION,
        "video": os.path.basename(path),
        "width": width, "height": height,
        "fps": round(src_fps, 3), "duration_s": round(dur, 3),
        "sample_fps": fps,
        "samples": samples,
    }


def main(argv: list[str]) -> int:
    import argparse

    ap = argparse.ArgumentParser()
    ap.add_argument("video")
    ap.add_argument("--fps", type=float, default=4.0)
    ap.add_argument("--keyframes")
    a = ap.parse_args(argv)
    json.dump(analyse(a.video, a.fps, a.keyframes), sys.stdout)
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
