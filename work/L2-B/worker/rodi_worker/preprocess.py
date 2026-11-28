"""L2 option B geometry: find the wheel, unwrap the sidewall annulus into a straight strip.

Pipeline (CPU, OpenCV only):

    image -> find_wheel()            rim/tyre boundary ellipse + tyre outer scale
          -> unwrap_annulus()        affine-rectified polar unwrap: curved text -> straight strip
          -> enhance_variants()      illumination flattening + CLAHE (+ inverted)
          -> tiles_mosaic()          wide strip cut into overlapping tiles, stacked for one det call

Wheel model (weak-perspective / affine): the sidewall face is a plane annulus whose concentric
circles project to concentric, equally-shaped ellipses. A point on the sidewall at normalised
radius s (s=1 at the rim/tyre boundary) and angle t is

    p(s, t) = c + R(phi) @ [a * s * cos t, b * s * sin t]

with c the centre, a/b the semi-axes of the rim ellipse and phi its rotation. Under true
perspective the circles are not concentric; for phone shots at >= 1 m the error is a few px
(see docs/03-levels/L2/B.md). TODO(perspective): homography from the rim conic + the tyre conic.

Optional GPU path: `segment_wheel()` uses a YOLO-seg rim/tyre model if RODI_WHEEL_SEG_MODEL points
to one and ultralytics is installed. No such model is trained yet -> it returns None and the CPU
Hough/edge path is used. Nothing here decides business logic.
"""

from __future__ import annotations

import math
import os
from dataclasses import asdict, dataclass, field
from typing import Any

import cv2
import numpy as np

WORK_MAX_SIDE = 800  # detection runs on a downscaled copy; results are mapped back to full res


@dataclass
class Wheel:
    cx: float
    cy: float
    a: float  # semi-axis along phi (px, full-res image)
    b: float  # semi-axis perpendicular to phi
    phi_deg: float  # rotation of the a axis, degrees, image coords (y down)
    s_tyre: float | None  # tyre outer edge / rim edge scale (None = not found)
    support: float  # fraction of visible rim perimeter backed by edges (0..1)
    visible: float  # fraction of the rim perimeter inside the image (0..1)
    contrast: float  # (inside - outside) mean gray at the rim boundary, 0..255
    score: float  # combined detection score 0..1
    method: str  # "arcs+edge" | "seg"
    notes: list[str] = field(default_factory=list)

    def to_json(self) -> dict[str, Any]:
        d = asdict(self)
        for k, v in d.items():
            if isinstance(v, float):
                d[k] = round(v, 3)
        return d


# ----------------------------------------------------------------------------- ellipse helpers


def _ellipse_points(cx, cy, a, b, phi, s, t):
    c, sn = math.cos(phi), math.sin(phi)
    x = a * s * np.cos(t)
    y = b * s * np.sin(t)
    return cx + c * x - sn * y, cy + sn * x + c * y


def _norm_radius(px, py, cx, cy, a, b, phi):
    """Normalised elliptic radius rho (1 on the ellipse) and eccentric angle t of points."""
    c, sn = math.cos(phi), math.sin(phi)
    dx, dy = px - cx, py - cy
    u = (c * dx + sn * dy) / a
    v = (-sn * dx + c * dy) / b
    return np.hypot(u, v), np.arctan2(v, u)


def _from_cv_ellipse(e) -> tuple[float, float, float, float, float]:
    (cx, cy), (w, h), ang = e
    return cx, cy, w / 2.0, h / 2.0, math.radians(ang)


# ----------------------------------------------------------------------------- detection (CPU)


def _edges(gray: np.ndarray) -> tuple[np.ndarray, np.ndarray, np.ndarray]:
    g = cv2.GaussianBlur(gray, (5, 5), 1.4)
    med = float(np.median(g))
    lo, hi = max(10.0, 0.5 * med), min(250.0, max(40.0, 1.2 * med))
    e = cv2.Canny(g, lo, hi, L2gradient=True)
    gx = cv2.Sobel(g, cv2.CV_32F, 1, 0, ksize=3)
    gy = cv2.Sobel(g, cv2.CV_32F, 0, 1, ksize=3)
    return e, gx, gy


def _arcs(edges: np.ndarray, min_len: int, k: int = 4, max_turn_deg: float = 30.0) -> list[np.ndarray]:
    """Split Canny contours into smooth, consistently-curved arcs (spoke junctions break them)."""
    cnts, _ = cv2.findContours(edges, cv2.RETR_LIST, cv2.CHAIN_APPROX_NONE)
    arcs = []
    cos_max = math.cos(math.radians(max_turn_deg))
    for c in cnts:
        if len(c) < min_len:
            continue
        p = c[:, 0, :].astype(np.float32)
        n = len(p)
        if n < 2 * k + 3:
            continue
        d = np.roll(p, -k, 0) - np.roll(p, k, 0)
        d /= np.linalg.norm(d, axis=1, keepdims=True) + 1e-6
        d2 = np.roll(d, -k, 0)
        cosang = (d * d2).sum(1)
        cross = d[:, 0] * d2[:, 1] - d[:, 1] * d2[:, 0]
        sign = np.sign(np.where(np.abs(cross) < 0.02, 0, cross))
        brk = cosang < cos_max
        # inflection: curvature sign flips (ignoring near-straight samples)
        last = 0
        for i in range(n):
            if sign[i] != 0:
                if last != 0 and sign[i] != last:
                    brk[i] = True
                last = sign[i]
        idx = np.flatnonzero(brk)
        if len(idx) == 0:
            segs = [p]
        else:
            segs = [p[idx[j] + 1: idx[j + 1]] for j in range(len(idx) - 1)]
            segs.append(np.concatenate([p[idx[-1] + 1:], p[: idx[0]]]))
        for sgm in segs:
            if len(sgm) >= min_len:
                arcs.append(sgm)
    arcs.sort(key=len, reverse=True)
    return arcs


def _arc_candidates(arcs: list[np.ndarray], shape, n_pair: int = 24) -> list[tuple[float, float, float, float, float]]:
    """Ellipse seeds from single long arcs and from pairs of arcs (handles occlusion by spokes)."""
    h, w = shape
    out = []

    def fit(pts):
        if len(pts) < 6:
            return
        cx, cy, a, b, phi = _from_cv_ellipse(cv2.fitEllipse(pts.reshape(-1, 1, 2)))
        if not all(map(math.isfinite, (cx, cy, a, b))):
            return
        if min(a, b) < 0.08 * min(h, w) or max(a, b) > 1.2 * max(h, w) or min(a, b) / max(a, b) < 0.3:
            return
        out.append((cx, cy, a, b, phi))

    top = arcs[:n_pair]
    for a1 in top:
        fit(a1)
    for i in range(len(top)):
        for j in range(i + 1, len(top)):
            fit(np.concatenate([top[i], top[j]]))
    return out


def _polar_support(gx, gy, ell, n=240, thr=30.0, min_cos=0.8) -> tuple[float, float]:
    """Fraction of the visible perimeter where the image looks like a rim/tyre boundary:
    the gradient is normal to the ellipse (cos >= min_cos, rejects spoke edges crossing it) and
    intensity DROPS outward (bright rim -> dark rubber; rejects the tyre/background edge).
    Returns (support, visible_fraction)."""
    h, w = gx.shape
    t = np.linspace(0, 2 * np.pi, n, endpoint=False)
    cx, cy, a, b, phi = ell
    c, sn = math.cos(phi), math.sin(phi)
    nxl, nyl = np.cos(t) / a, np.sin(t) / b
    nx, ny = c * nxl - sn * nyl, sn * nxl + c * nyl
    nn = np.hypot(nx, ny)
    nx, ny = nx / nn, ny / nn
    ok = np.zeros(n, bool)
    vis_any = np.zeros(n, bool)
    for s in (0.98, 0.99, 1.0, 1.01, 1.02):
        x, y = _ellipse_points(cx, cy, a, b, phi, s, t)
        vis = (x >= 1) & (y >= 1) & (x < w - 2) & (y < h - 2)
        xi, yi = np.clip(x, 0, w - 1).astype(int), np.clip(y, 0, h - 1).astype(int)
        gxs, gys = gx[yi, xi], gy[yi, xi]
        drop = -(gxs * nx + gys * ny)
        ok |= vis & (drop > thr) & (drop > min_cos * np.hypot(gxs, gys))
        vis_any |= vis
    if vis_any.sum() < n * 0.2:
        return 0.0, float(vis_any.mean())
    return float(ok[vis_any].mean()), float(vis_any.mean())


def _refine(edges, gx, gy, seed, iters=4):
    """Re-fit the ellipse on edge pixels near it whose gradient is normal to it and points inward."""
    ys, xs = np.nonzero(edges)
    if len(xs) < 30:
        return None
    xs = xs.astype(np.float32)
    ys = ys.astype(np.float32)
    gxv, gyv = gx[ys.astype(int), xs.astype(int)], gy[ys.astype(int), xs.astype(int)]
    gn = np.hypot(gxv, gyv) + 1e-6
    cx, cy, a, b, phi = seed
    for band in [0.10, 0.06, 0.04, 0.03][:iters]:
        rho, t = _norm_radius(xs, ys, cx, cy, a, b, phi)
        # outward ellipse normal at eccentric angle t (unnormalised): R(phi) @ [cos t / a, sin t / b]
        c, s = math.cos(phi), math.sin(phi)
        nx_l, ny_l = np.cos(t) / a, np.sin(t) / b
        nx, ny = c * nx_l - s * ny_l, s * nx_l + c * ny_l
        nn = np.hypot(nx, ny) + 1e-9
        align = -(nx * gxv + ny * gyv) / (nn * gn)  # polarity: brighter inside
        sel = (np.abs(rho - 1) < band) & (align > 0.8)
        if sel.sum() < 30:
            return None
        pts = np.stack([xs[sel], ys[sel]], 1).reshape(-1, 1, 2)
        cx, cy, a, b, phi = _from_cv_ellipse(cv2.fitEllipse(pts))
        if not all(map(math.isfinite, (cx, cy, a, b))) or min(a, b) < 5:
            return None
    return cx, cy, a, b, phi


def _ring_means(gray, ell, s0, s1, n=180, k=6):
    h, w = gray.shape
    t = np.linspace(0, 2 * np.pi, n, endpoint=False)
    vals = []
    for s in np.linspace(s0, s1, k):
        x, y = _ellipse_points(*ell[:4], ell[4], s, t)
        vis = (x >= 0) & (y >= 0) & (x < w - 1) & (y < h - 1)
        vals.append(np.where(vis, gray[np.clip(y, 0, h - 1).astype(int), np.clip(x, 0, w - 1).astype(int)], np.nan))
    return np.array(vals)  # k x n, nan = outside image


def _radial_profile(gray, ell, s_grid, n=240):
    """Median-over-angles gray value at each normalised radius (robust to spokes / shadow)."""
    h, w = gray.shape
    t = np.linspace(0, 2 * np.pi, n, endpoint=False)
    prof = []
    for s in s_grid:
        x, y = _ellipse_points(*ell[:4], ell[4], s, t)
        vis = (x >= 0) & (y >= 0) & (x < w - 1) & (y < h - 1)
        prof.append(np.median(gray[y[vis].astype(int), x[vis].astype(int)]) if vis.sum() > n * 0.15 else np.nan)
    return np.array(prof, dtype=np.float32)


def _find_tyre_scale(gray, ell) -> float | None:
    """Tyre outer edge: strongest dark->bright step outward at s in [1.15, 1.85] x rim."""
    s = np.linspace(1.05, 1.95, 91)
    p = _radial_profile(gray, ell, s)
    if np.isnan(p).sum() > len(p) * 0.3:
        return None
    p = np.nan_to_num(p, nan=float(np.nanmedian(p)))
    dp = np.gradient(cv2.GaussianBlur(p.reshape(1, -1), (1, 5), 1.0).ravel())
    lo = np.searchsorted(s, 1.15)
    i = lo + int(np.argmax(dp[lo:]))
    # sanity: tyre band (between rim and i) must be darker than what is beyond it
    band = p[2:i].mean() if i > 3 else 255
    beyond = p[i: i + 6].mean()
    if dp[i] < 1.0 or beyond - band < 8:
        return None
    return float(s[i])


def find_wheel(img: np.ndarray, debug: dict | None = None) -> Wheel | None:
    """Best rim/tyre-boundary ellipse in the image, or None. CPU only (~0.2-1 s at 800 px)."""
    seg = segment_wheel(img)
    if seg is not None:
        return seg
    gray_full = cv2.cvtColor(img, cv2.COLOR_BGR2GRAY) if img.ndim == 3 else img
    H, W = gray_full.shape
    k = min(1.0, WORK_MAX_SIDE / max(H, W))
    gray = cv2.resize(gray_full, (int(W * k), int(H * k)), interpolation=cv2.INTER_AREA) if k < 1 else gray_full
    gray = cv2.createCLAHE(clipLimit=2.0, tileGridSize=(8, 8)).apply(gray)  # dark garages / sun glare
    h, w = gray.shape
    edges, gx, gy = _edges(gray)
    arcs = _arcs(edges, min_len=max(20, int(0.06 * min(h, w))))
    seeds = _arc_candidates(arcs, (h, w))
    # cheap pre-score, then refine only the best few
    pre = []
    for ell in seeds:
        sup, vis = _polar_support(gx, gy, ell, n=120)
        if vis >= 0.4 and sup >= 0.3:
            pre.append((sup * (0.5 + 0.5 * vis), ell))
    pre.sort(key=lambda x: x[0], reverse=True)
    cands = []
    for _, seed in pre[:12]:
        for ell in (seed, _refine(edges, gx, gy, seed)):
            if ell is None:
                continue
            cx, cy, a, b, phi = ell
            if not (-0.25 * w < cx < 1.25 * w and -0.25 * h < cy < 1.25 * h):
                continue
            if min(a, b) / max(a, b) < 0.3 or max(a, b) < 0.12 * min(h, w):
                continue
            sup, vis = _polar_support(gx, gy, ell)
            if vis < 0.4 or sup < 0.3:
                continue
            inside = float(np.nanmedian(_ring_means(gray, ell, 0.88, 0.97)))
            outside = float(np.nanmedian(_ring_means(gray, ell, 1.03, 1.12)))
            contrast = inside - outside  # rim brighter than rubber => positive
            dark_ring = 1 / (1 + math.exp(-(contrast - 10) / 6))
            size = min(1.0, max(a, b) / (0.3 * max(h, w)))
            # Inside the rim boundary there is a spoke/gap pattern (high angular variance); inside
            # the sunlit tread-shoulder ellipse (the usual false positive, ~1.1-1.6x the rim) there
            # is plain sidewall rubber.
            spokes = float(np.nanmedian(np.nanstd(_ring_means(gray, ell, 0.78, 0.90, n=240, k=3), axis=1)))
            tex = min(1.0, spokes / 40.0)
            score = sup * (0.8 + 0.2 * dark_ring) * (0.5 + 0.5 * vis) * (0.75 + 0.25 * size) * (0.55 + 0.45 * tex)
            cands.append((score, ell, sup, vis, contrast))
    if debug is not None:
        debug.update(n_arcs=len(arcs), n_seeds=len(seeds), n_cands=len(cands),
                     top=[(round(c[0], 3), [round(v, 1) for v in c[1][:4]]) for c in sorted(cands, key=lambda c: -c[0])[:5]])
    if not cands:
        return None
    cands.sort(key=lambda c: c[0], reverse=True)
    best = cands[0]
    score, ell, sup, vis, contrast = best
    s_t = _find_tyre_scale(gray, ell)
    notes = []
    if s_t is None:
        notes.append("TYRE_EDGE_NOT_FOUND")
    if contrast < 10:
        notes.append("LOW_RIM_TYRE_CONTRAST")  # dark rims / hubcaps: may have locked onto another edge
    cx, cy, a, b, phi = ell
    if b > a:  # canonical: a = major
        a, b, phi = b, a, phi + math.pi / 2
    return Wheel(
        cx=cx / k, cy=cy / k, a=a / k, b=b / k, phi_deg=math.degrees(phi) % 180,
        s_tyre=s_t, support=sup, visible=vis, contrast=contrast, score=min(1.0, score),
        method="arcs+edge", notes=notes,
    )


def segment_wheel(img: np.ndarray) -> Wheel | None:
    """Optional GPU path: YOLO-seg rim mask -> ellipse. Returns None unless a model is configured.

    TODO(L2-B, laptop): train/obtain a 2-class (rim, tyre) YOLOv8n-seg model (Roboflow 'wheel'
    datasets or ~150 hand-labelled frames from RODI videos), export path in RODI_WHEEL_SEG_MODEL.
    """
    path = os.environ.get("RODI_WHEEL_SEG_MODEL")
    if not path:
        return None
    try:
        from ultralytics import YOLO  # type: ignore
    except Exception:
        return None
    model = _SEG_CACHE.get(path) or _SEG_CACHE.setdefault(path, YOLO(path))
    res = model(img, verbose=False)[0]
    if res.masks is None:
        return None
    names = res.names
    best = None
    for m, cls, conf in zip(res.masks.xy, res.boxes.cls.tolist(), res.boxes.conf.tolist()):
        if names.get(int(cls), "") != "rim" or len(m) < 5:
            continue
        if best is None or conf > best[0]:
            best = (conf, m)
    if best is None:
        return None
    cx, cy, a, b, phi = _from_cv_ellipse(cv2.fitEllipse(best[1].astype(np.float32).reshape(-1, 1, 2)))
    if b > a:
        a, b, phi = b, a, phi + math.pi / 2
    gray = cv2.cvtColor(img, cv2.COLOR_BGR2GRAY)
    s_t = _find_tyre_scale(gray, (cx, cy, a, b, phi))
    return Wheel(cx, cy, a, b, math.degrees(phi) % 180, s_t, 1.0, 1.0, 0.0, float(best[0]), "seg")


_SEG_CACHE: dict[str, Any] = {}

# ----------------------------------------------------------------------------- unwrap

DEFAULT_S_TYRE = 1.45  # used when the tyre outer edge was not found (typical 55-series on 16")


@dataclass
class Strip:
    img: np.ndarray  # H x W gray, row 0 = outer (tyre edge), last row = rim side
    map_x: np.ndarray  # H x W float32: strip pixel -> source x
    map_y: np.ndarray
    valid_cols: np.ndarray  # W bool: column mostly inside the source image
    s_in: float
    s_out: float


def unwrap_annulus(gray: np.ndarray, wh: Wheel, s_in: float | None = None, s_out: float | None = None,
                   px_per_unit: float | None = None, max_width: int = 4200, min_height: int = 72) -> Strip:
    """Affine-rectified polar unwrap of the sidewall annulus [s_in, s_out] (rim scale units).

    Columns go clockwise on screen starting at the top of the wheel (t = -90 deg in the rectified
    frame), so text written around the tyre with its tops outward reads left->right, upright.
    A 15 % wrap-around margin is appended so text crossing the seam is not cut.
    """
    s_out = s_out or min((wh.s_tyre or DEFAULT_S_TYRE) * 0.985, 2.0)
    s_in = s_in or 1.02
    phi = math.radians(wh.phi_deg)
    # pixel scale: along the major axis (least foreshortened direction)
    unit = px_per_unit or wh.a
    height = max(min_height, int(round((s_out - s_in) * unit)))
    circumference = 2 * math.pi * unit * (s_in + s_out) / 2
    width = int(round(min(max_width, circumference)))
    up = height / ((s_out - s_in) * unit)  # >1 if we had to upsample to min_height
    width = int(min(max_width, max(width, circumference * up)))
    margin = int(width * 0.15)
    t0 = _top_angle(wh)
    t = t0 + np.arange(width + margin, dtype=np.float32) / width * 2 * np.pi
    s = np.linspace(s_out, s_in, height, dtype=np.float32)
    T, S = np.meshgrid(t, s)
    mx, my = _ellipse_points(wh.cx, wh.cy, wh.a, wh.b, phi, S, T)
    mx, my = mx.astype(np.float32), my.astype(np.float32)
    h, w = gray.shape[:2]
    strip = cv2.remap(gray, mx, my, cv2.INTER_CUBIC, borderMode=cv2.BORDER_CONSTANT, borderValue=0)
    inside = (mx >= 0) & (my >= 0) & (mx < w - 1) & (my < h - 1)
    valid_cols = inside.mean(axis=0) > 0.7
    return Strip(strip, mx, my, valid_cols, s_in, s_out)


def _top_angle(wh: Wheel) -> float:
    """Eccentric angle of the screen-top point of the ellipse (strip starts there; cosmetic)."""
    phi = math.radians(wh.phi_deg)
    # minimise y(t) = cy + sin(phi) a cos t + cos(phi) b sin t
    return math.atan2(-math.cos(phi) * wh.b, -math.sin(phi) * wh.a)


def flatten(gray: np.ndarray, sigma: float) -> np.ndarray:
    """Divide by a large Gaussian blur: removes the shading gradient across the sidewall."""
    g = gray.astype(np.float32) + 1
    bg = cv2.GaussianBlur(g, (0, 0), sigma)
    f = g / bg
    f = cv2.normalize(f, None, 0, 255, cv2.NORM_MINMAX)
    return f.astype(np.uint8)


def enhance_variants(strip: np.ndarray, valid: np.ndarray | None = None) -> dict[str, np.ndarray]:
    """Few, cheap contrast variants (option A owns the big ensemble)."""
    h = strip.shape[0]
    clahe = cv2.createCLAHE(clipLimit=3.0, tileGridSize=(max(1, strip.shape[1] // max(h, 1)), 2))
    flat = clahe.apply(flatten(strip, sigma=max(4.0, h / 3)))
    if valid is not None:
        flat[:, ~valid] = 0
    return {"flat": flat, "inv": 255 - flat}


def tiles_mosaic(strip: np.ndarray, valid: np.ndarray, tile_aspect: float = 5.0, overlap: float = 0.3,
                 gap: int = 16) -> tuple[np.ndarray, list[tuple[int, int, int]]]:
    """Cut the (very wide) strip into overlapping tiles and stack them vertically.

    Returns (mosaic, tiles) with tiles = [(x0_in_strip, y0_in_mosaic, tile_w)]. Tiles that are
    mostly outside the source image are skipped.
    """
    h, w = strip.shape[:2]
    tw = int(min(w, max(64, h * tile_aspect)))
    step = max(1, int(tw * (1 - overlap)))
    rows, tiles, y = [], [], 0
    for x0 in range(0, max(1, w - tw + step), step):
        x1 = min(w, x0 + tw)
        if valid[x0:x1].mean() < 0.5:
            continue
        tile = np.zeros((h, tw), strip.dtype)
        tile[:, : x1 - x0] = strip[:, x0:x1]
        rows.append(tile)
        rows.append(np.zeros((gap, tw), strip.dtype))
        tiles.append((x0, y, tw))
        y += h + gap
    if not rows:
        return np.zeros((h, tw), strip.dtype), []
    return np.vstack(rows), tiles


def strip_to_image(strip: Strip, xs: np.ndarray, ys: np.ndarray) -> tuple[np.ndarray, np.ndarray]:
    """Map strip pixel coords back to source image coords (for boxes / debug overlays)."""
    H, W = strip.map_x.shape
    xi = np.clip(np.round(xs).astype(int), 0, W - 1)
    yi = np.clip(np.round(ys).astype(int), 0, H - 1)
    return strip.map_x[yi, xi], strip.map_y[yi, xi]


def draw_wheel(img: np.ndarray, wh: Wheel, color=(0, 255, 0)) -> np.ndarray:
    out = img.copy() if img.ndim == 3 else cv2.cvtColor(img, cv2.COLOR_GRAY2BGR)
    th = max(2, int(max(out.shape[:2]) / 400))
    for s, col in [(1.0, color), (wh.s_tyre or DEFAULT_S_TYRE, (0, 200, 255) if wh.s_tyre else (0, 0, 255))]:
        cv2.ellipse(out, ((wh.cx, wh.cy), (2 * wh.a * s, 2 * wh.b * s), wh.phi_deg), col, th)
    cv2.circle(out, (int(wh.cx), int(wh.cy)), th * 3, color, -1)
    return out
