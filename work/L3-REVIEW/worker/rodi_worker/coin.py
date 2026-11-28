"""L3 option B: EUR 1 coin pushed edge-first into a groove, photographed face-on.

Pixels in, raw millimetres out. No calibration, no status, no zone logic (Go owns those).

Geometry (see docs/03-levels/L3/B.md for the derivation and the error budget):

* The coin is a thick disk: diameter D = 23.25 mm, thickness t = 2.33 mm (ECB). Only these two
  numbers are used. The gold-ring width is NOT used (no official figure was found; see B.md).
* Protocol: the coin's lowest point rests on the groove bottom and its front face leans against the
  top edge of the groove wall nearest to the phone. That edge is then the occluding contour AND lies
  in the coin's front-face plane, so there is no parallax between occluder and coin, whatever the
  camera elevation.
* We fit the perspective projection of the coin (front-face circle, plus the back-face circle for the
  silhouette part where the milled edge shows) directly to sub-pixel rim edges -> 3-D pose of the
  front face (centre C, normal n) in camera coordinates, with the known radius fixing the scale.
* The occluding rubber edge pixels are back-projected onto the front-face plane. In that plane, with
  s = distance from the circle centre to the occluding contour (evaluated at the foot of the centre,
  with the tyre's circumferential curvature as a fixed prior):
      d_coin = R - s                        (= sagitta of the visible chord: R - sqrt(R^2 - c^2/4))
  d_coin is the depth measured *along the coin plane*.
* Tilt (lean) correction: the gauge measures along the tyre radius r. If the coin plane leans by phi
  from r: d = d_coin * cos(phi) = d_coin * (e_up . r_hat). r_hat comes from the phone's gravity
  vector (coin at 12 o'clock on a loose/top-accessible tyre) or, without IMU, from an assumed
  camera elevation theta0 above the tread tangent plane.
* Optional parallax term for a coin that is NOT touching the near wall: d += gap * tan(elevation).
"""

from __future__ import annotations

import base64
import io
import math
from dataclasses import dataclass, field
from typing import Any

import cv2
import numpy as np

EUR1_DIAMETER_MM = 23.25  # ECB common-side spec
EUR1_THICKNESS_MM = 2.33  # ECB common-side spec
EUR1_RADIUS_MM = EUR1_DIAMETER_MM / 2.0
DEFAULT_F35_MM = 26.0  # typical phone main camera, 35 mm-equivalent focal length
DEFAULT_TYRE_RADIUS_MM = 315.0  # 205/55 R16 -> 16*25.4/2 + 205*0.55 = 315.95


class CoinNotFound(Exception):
    pass


@dataclass
class Options:
    focal_px: float | None = None  # pinhole focal in px; None -> EXIF/f35 default
    principal_px: list[float] | None = None  # (cx, cy); None -> image centre
    gravity_cam: list[float] | None = None  # unit "down" vector in camera coords (x right, y down, z fwd)
    tread_plane: str = "top"  # where the coin sits: "top" (12 o'clock) -> r_hat = -gravity
    assumed_elevation_deg: float = 12.0  # protocol camera elevation above the tread tangent plane (no IMU)
    tyre_radius_mm: float = DEFAULT_TYRE_RADIUS_MM
    parallax_gap_mm: float = 0.0  # 0 = coin touches the near wall (protocol)
    thick_model: bool = True  # model the back face / milled edge in the silhouette
    silhouette: str = "envelope"  # "envelope" (edge band seen) | "front_or_envelope" (band may be dark)
    lean_correction: bool = True
    debug: bool = False


@dataclass
class Result:
    mm: float | None
    confidence: float
    d_coin_mm: float | None = None  # depth along the coin plane, before lean correction
    lean_deg: float | None = None  # phi, coin plane vs tyre radius
    view_deg: float | None = None  # angle between coin normal and line of sight (alpha)
    elevation_deg: float | None = None  # camera elevation above the tread tangent plane, as used
    coin_px: float | None = None  # apparent coin diameter (major axis), px
    rim_rms_px: float | None = None
    occ_rms_px: float | None = None
    n_rim: int = 0
    n_occ: int = 0
    used_imu: bool = False
    warnings: list[str] = field(default_factory=list)
    debug_png: bytes | None = None
    pose: dict[str, Any] | None = None


# ----------------------------------------------------------------------------- geometry helpers


def plane_basis(n: np.ndarray) -> tuple[np.ndarray, np.ndarray]:
    a = np.array([1.0, 0.0, 0.0]) if abs(n[0]) < 0.9 else np.array([0.0, 1.0, 0.0])
    e1 = np.cross(n, a)
    e1 /= np.linalg.norm(e1)
    e2 = np.cross(n, e1)
    return e1, e2


def circle_conic(K: np.ndarray, C: np.ndarray, n: np.ndarray, r: float) -> np.ndarray:
    """Image conic (3x3, x^T Q x = 0) of the 3-D circle (centre C, unit normal n, radius r)."""
    e1, e2 = plane_basis(n)
    H = K @ np.column_stack([e1, e2, C])
    Hi = np.linalg.inv(H)
    Q = Hi.T @ np.diag([1.0, 1.0, -r * r]) @ Hi
    return Q / np.linalg.norm(Q)


def sampson(Q: np.ndarray, pts: np.ndarray) -> np.ndarray:
    """Signed Sampson (first-order geometric) distance in px of 2-D points to conic Q."""
    X = np.column_stack([pts, np.ones(len(pts))])
    QX = X @ Q
    alg = np.einsum("ij,ij->i", QX, X)
    grad = 2.0 * np.hypot(QX[:, 0], QX[:, 1]) + 1e-12
    return alg / grad


def normal_from(p: np.ndarray) -> np.ndarray:
    nx, ny = p
    s = nx * nx + ny * ny
    if s >= 0.999:
        k = math.sqrt(0.999 / s)
        nx, ny, s = nx * k, ny * k, 0.999
    return np.array([nx, ny, -math.sqrt(1.0 - s)])  # facing the camera (camera looks along +z)


def rot(axis: np.ndarray, ang: float) -> np.ndarray:
    axis = axis / np.linalg.norm(axis)
    return cv2.Rodrigues((axis * ang).reshape(3, 1))[0]


# ----------------------------------------------------------------------------- image measurements


def _bilinear(img: np.ndarray, xs: np.ndarray, ys: np.ndarray) -> np.ndarray:
    mx = xs.astype(np.float32)
    my = ys.astype(np.float32)
    return cv2.remap(img, mx, my, cv2.INTER_LINEAR, borderMode=cv2.BORDER_REPLICATE)


def _edge_on_profiles(g: np.ndarray, origins: np.ndarray, dirs: np.ndarray, t0: float, t1: float,
                      step: float = 0.25, pick: str = "outermost", frac: float = 0.5):
    """Bright->dark transition along each ray origin + t*dir, t in [t0,t1]. Sub-pixel.

    pick="outermost": the last drop whose strength is >= frac * the strongest drop on that ray
    (skips the coin's raised lip and relief, which sit just inside the rim);
    pick="first": the first such drop (occluder profiles start inside the coin).
    Returns (t_edge, strength) per ray; strength is the drop in grey levels per px.
    """
    ts = np.arange(t0, t1, step)
    xs = origins[:, 0:1] + dirs[:, 0:1] * ts[None, :]
    ys = origins[:, 1:2] + dirs[:, 1:2] * ts[None, :]
    prof = _bilinear(g, xs, ys)
    der = np.gradient(prof, step, axis=1)
    nrm, ns = der.shape
    # local minima of the derivative that are strong enough
    lm = np.zeros_like(der, bool)
    lm[:, 1:-1] = (der[:, 1:-1] <= der[:, :-2]) & (der[:, 1:-1] < der[:, 2:])
    strong = lm & (der <= frac * der.min(axis=1, keepdims=True)) & (der < 0)
    any_ = strong.any(axis=1)
    if pick == "outermost":
        k = ns - 1 - np.argmax(strong[:, ::-1], axis=1)
    else:
        k = np.argmax(strong, axis=1)
    k = np.where(any_, k, np.argmin(der, axis=1))
    k = np.clip(k, 1, ns - 2)
    idx = np.arange(nrm)
    y0, y1, y2 = der[idx, k - 1], der[idx, k], der[idx, k + 1]
    den = y0 - 2 * y1 + y2
    with np.errstate(divide="ignore", invalid="ignore"):
        off = np.where(np.abs(den) > 1e-9, 0.5 * (y0 - y2) / den, 0.0)
    off = np.clip(np.nan_to_num(off), -1, 1)
    return ts[k] + off * step, -y1


def _edge_window(g, origins, dirs, t_start, length, step: float = 0.25):
    """Strongest bright->dark step along each ray within [t_start, t_start + length] (per-ray start)."""
    k = np.arange(0.0, length, step)
    tt = t_start[:, None] + k[None, :]
    xs = origins[:, 0:1] + dirs[:, 0:1] * tt
    ys = origins[:, 1:2] + dirs[:, 1:2] * tt
    prof = _bilinear(g, xs, ys)
    der = np.gradient(prof, step, axis=1)
    j = np.clip(np.argmin(der, axis=1), 1, len(k) - 2)
    i = np.arange(len(j))
    y0, y1, y2 = der[i, j - 1], der[i, j], der[i, j + 1]
    den = y0 - 2 * y1 + y2
    with np.errstate(divide="ignore", invalid="ignore"):
        off = np.where(np.abs(den) > 1e-9, 0.5 * (y0 - y2) / den, 0.0)
    off = np.clip(np.nan_to_num(off), -1, 1)
    return t_start + k[j] + off * step, -y1


def _ellipse_radial(cx, cy, a, b, ang_deg, thetas):
    """Radius of the ellipse along directions thetas from its centre."""
    phi = np.deg2rad(ang_deg)
    c = np.cos(thetas - phi)
    s = np.sin(thetas - phi)
    return 1.0 / np.sqrt((c / a) ** 2 + (s / b) ** 2)


def _ransac_ellipse(pts: np.ndarray, iters: int = 300, thr: float = 1.5, rng=None):
    rng = rng or np.random.default_rng(0)
    best = None
    best_n = -1
    n = len(pts)
    if n < 6:
        return None, np.zeros(n, bool)
    for _ in range(iters):
        sel = pts[rng.choice(n, 6, replace=False)].astype(np.float32)
        try:
            (cx, cy), (w, h), ang = cv2.fitEllipse(sel)
        except cv2.error:
            continue
        if not (np.isfinite(w) and np.isfinite(h)) or w < 4 or h < 4:
            continue
        th = np.arctan2(pts[:, 1] - cy, pts[:, 0] - cx)
        rr = np.hypot(pts[:, 0] - cx, pts[:, 1] - cy)
        res = rr - _ellipse_radial(cx, cy, w / 2, h / 2, ang, th)
        inl = np.abs(res) < thr
        if inl.sum() > best_n:
            best_n, best = inl.sum(), inl
    if best is None:
        return None, np.zeros(n, bool)
    for _ in range(3):  # refit on inliers
        if best.sum() < 6:  # cv2.fitEllipse needs >= 5 points (crashed on 3/226 real frames)
            return None, np.zeros(n, bool)
        (cx, cy), (w, h), ang = cv2.fitEllipse(pts[best].astype(np.float32))
        th = np.arctan2(pts[:, 1] - cy, pts[:, 0] - cx)
        rr = np.hypot(pts[:, 0] - cx, pts[:, 1] - cy)
        res = rr - _ellipse_radial(cx, cy, w / 2, h / 2, ang, th)
        best = np.abs(res) < thr
    return ((cx, cy), (w, h), ang, res), best


def _ransac_line(pts: np.ndarray, iters: int = 300, thr: float = 1.5, rng=None):
    rng = rng or np.random.default_rng(1)
    n = len(pts)
    best, best_n = np.zeros(n, bool), 0
    if n < 2:
        return best
    for _ in range(iters):
        i, j = rng.choice(n, 2, replace=False)
        d = pts[j] - pts[i]
        L = np.hypot(*d)
        if L < 1e-6:
            continue
        nrm = np.array([-d[1], d[0]]) / L
        dist = np.abs((pts - pts[i]) @ nrm)
        inl = dist < thr
        if inl.sum() > best_n:
            best, best_n = inl, inl.sum()
    return best


def coinness(bgr: np.ndarray) -> np.ndarray:
    """Grey image where the coin (bright, gold rim) is high and rubber (dark) and grey
    backgrounds are lower: V * (0.4 + S). Edges are taken on this channel."""
    hsv = cv2.cvtColor(bgr, cv2.COLOR_BGR2HSV).astype(np.float32)
    return hsv[..., 2] * (0.4 + hsv[..., 1] / 255.0)


def find_coin_rough(bgr: np.ndarray):
    """Rough (cx, cy, radius_px, hull_mask) of the visible EUR 1 coin.

    The gold (nickel-brass) ring is the most distinctive colour in a tyre photo. The convex hull of
    its largest blob covers the visible coin (the silver core sits inside the ring); where the
    groove hides the bottom, the hull closes along the occluding rubber edge.
    """
    hsv = cv2.cvtColor(bgr, cv2.COLOR_BGR2HSV)
    H, S, V = hsv[..., 0], hsv[..., 1], hsv[..., 2]
    gold = ((H >= 8) & (H <= 40) & (S >= 60) & (V >= 60)).astype(np.uint8)
    k = max(3, int(round(min(bgr.shape[:2]) * 0.004)) | 1)
    gold = cv2.morphologyEx(gold, cv2.MORPH_OPEN, np.ones((k, k), np.uint8))
    gold = cv2.morphologyEx(gold, cv2.MORPH_CLOSE, np.ones((3 * k, 3 * k), np.uint8))
    cnts, _ = cv2.findContours(gold, cv2.RETR_EXTERNAL, cv2.CHAIN_APPROX_NONE)
    if not cnts:
        raise CoinNotFound("no gold (nickel-brass) region found")
    c = max(cnts, key=cv2.contourArea)
    a0 = cv2.contourArea(c)
    if a0 < 150:
        raise CoinNotFound("gold region too small")
    # glare and relief can split the ring: merge nearby gold pieces before taking the hull
    (mx, my), mr = cv2.minEnclosingCircle(c)
    parts = [c]
    for o in cnts:
        if o is c or cv2.contourArea(o) < 0.02 * a0:
            continue
        (ox, oy), _ = cv2.minEnclosingCircle(o)
        if math.hypot(ox - mx, oy - my) < 1.6 * mr:
            parts.append(o)
    hull = cv2.convexHull(np.vstack(parts))
    mask = np.zeros(bgr.shape[:2], np.uint8)
    cv2.fillConvexPoly(mask, hull, 1)
    (cx, cy), r = cv2.minEnclosingCircle(hull)
    return float(cx), float(cy), float(r), mask


def extract_edges(bgr: np.ndarray, rough, n_rays: int = 720, down=None):
    """Sub-pixel rim edge points and occluding-edge points (px).

    Each radial ray first finds where it leaves the gold-hull mask (coarse boundary), then looks
    for the strongest step within a small window around it on the gold-ness channel (V*S), or on
    brightness V where gold-ness has no step (silver core against rubber).
    """
    cx, cy, r0, hull = rough
    hsv = cv2.cvtColor(bgr, cv2.COLOR_BGR2HSV).astype(np.float32)
    sig = max(0.7, r0 / 200.0)
    gV = cv2.GaussianBlur(hsv[..., 2], (0, 0), sig)
    gC = cv2.GaussianBlur(hsv[..., 2] * hsv[..., 1] / 255.0, (0, 0), sig)  # "gold-ness": V*S
    th = np.linspace(0, 2 * np.pi, n_rays, endpoint=False)
    dirs = np.column_stack([np.cos(th), np.sin(th)])
    orig = np.tile([cx, cy], (n_rays, 1))
    # coarse boundary: last hull pixel along each ray
    ts = np.arange(0.0, 1.3 * r0, 0.5)
    hm = _bilinear(hull.astype(np.float32), orig[:, 0:1] + dirs[:, 0:1] * ts, orig[:, 1:2] + dirs[:, 1:2] * ts)
    inside = hm > 0.5
    tb = np.where(inside.any(1), ts[inside.shape[1] - 1 - np.argmax(inside[:, ::-1], axis=1)], 0.0)
    win = max(4.0, 0.08 * r0)
    tV, sV = _edge_window(gV, orig, dirs, tb - win, 2 * win)
    tC, sC = _edge_window(gC, orig, dirs, tb - win, 2 * win)
    # Gold-ness separates the nickel-brass rim from any grey/white background and from rubber;
    # where it has no step (silver core against the occluding rubber) fall back to brightness.
    nC = sC / (np.median(sC) + 1e-6)
    nV = sV / (np.median(sV) + 1e-6)
    useC = nC >= 0.3
    t = np.where(useC, tC, tV)
    strength = np.where(useC, nC, nV)
    pts = orig + dirs * t[:, None]
    good = (tb > 0.1 * r0) & (strength > 0.3)
    pts, th = pts[good], th[good]
    # 1) Joint (occluder line + rim ellipse) hypothesis search. Line hypotheses come from greedy
    #    RANSAC; for each, the rim ellipse is fitted only to points on the coin side of the line.
    #    Constraints: coin centre on the "up" side of the line (opposite to gravity in the image;
    #    image +y if no IMU, tolerant to +-60 deg roll), the line must cut the ellipse, occluder
    #    points must lie inside it. Score = rim inliers + occluder inliers.
    cos_tol = 0.7 if down is not None else 0.4
    down = np.asarray(down if down is not None else (0.0, 1.0), float)
    down = down / (np.linalg.norm(down) + 1e-12)
    thr_l = max(1.0, r0 / 120)
    pool = np.ones(len(pts), bool)
    rng = np.random.default_rng(1)
    best = None
    for _attempt in range(6):
        idx = np.nonzero(pool)[0]
        if len(idx) < 8:
            break
        cand = np.zeros(len(pts), bool)
        cand[idx[_ransac_line(pts[idx], thr=thr_l, rng=rng)]] = True
        if cand.sum() < 8:
            break
        pool &= ~cand
        q = pts[cand]
        mu_c = q.mean(0)
        _, _, vt = np.linalg.svd(q - mu_c)
        nl = np.array([-vt[0][1], vt[0][0]])
        if (np.array([cx, cy]) - mu_c) @ nl < 0:
            nl = -nl  # nl points from the line towards the coin
        if -(nl @ down) < cos_tol:  # coin must be "above" the occluder
            continue
        side = (pts - mu_c) @ nl > thr_l
        model, _ = _ransac_ellipse(pts[side & ~cand], thr=max(1.0, r0 / 120), rng=rng)
        if model is None:
            continue
        (ecx, ecy), (w, h), ang, _ = model
        th_all = np.arctan2(pts[:, 1] - ecy, pts[:, 0] - ecx)
        res = np.hypot(pts[:, 0] - ecx, pts[:, 1] - ecy) - _ellipse_radial(ecx, ecy, w / 2, h / 2, ang, th_all)
        occ_mask = cand & (res < -max(1.0, r0 / 150))
        rim_in = side & ~cand & (np.abs(res) < max(1.5, r0 / 80))
        if occ_mask.sum() < 8 or rim_in.sum() < 20:
            continue
        # the line must cut the ellipse: centre within the semi-axis range from the line
        if (np.array([ecx, ecy]) - mu_c) @ nl > max(w, h) / 2:
            continue
        score = int(rim_in.sum() + occ_mask.sum())
        if best is None or score > best[0]:
            best = (score, occ_mask, (ecx, ecy), (w, h), ang, res, side)
    if best is None:
        raise CoinNotFound("no occluding rubber edge cutting the coin (coin not in a groove, or glare on it)")
    _, occ_mask, (ecx, ecy), (w, h), ang, res, side = best
    band = max(2.0, 0.12 * r0)
    rim_mask = (~occ_mask) & side & (np.abs(res) < band)
    occ = pts[occ_mask]
    # Dense re-sampling of the occluding edge with profiles perpendicular to it (towards rubber).
    mu = occ.mean(0)
    _, _, vt = np.linalg.svd(occ - mu)
    tdir = vt[0]
    ndir = np.array([-tdir[1], tdir[0]])
    if (np.array([ecx, ecy]) - mu) @ ndir > 0:  # ndir must point away from the coin centre (to rubber)
        ndir = -ndir
    proj = (occ - mu) @ tdir
    lo, hi = proj.min(), proj.max()
    span = hi - lo
    ss = np.arange(lo + 0.1 * span, hi - 0.1 * span, 1.0)
    o2 = mu + ss[:, None] * tdir - ndir * (0.12 * r0)
    t2, st2 = _edge_window(gV, o2, np.tile(ndir, (len(ss), 1)), np.zeros(len(ss)), 0.24 * r0)
    occ_dense = o2 + ndir * t2[:, None]
    ok2 = st2 > max(8.0, 0.25 * np.median(st2))
    occ_dense = occ_dense[ok2]
    if len(occ_dense) >= 10:
        occ = occ_dense
    rim = pts[rim_mask]
    # drop rim candidates at or beyond the occluding edge (chord ends, rubber side)
    mu_o = occ.mean(0)
    _, _, vt_o = np.linalg.svd(occ - mu_o)
    nrm_o = np.array([-vt_o[0][1], vt_o[0][0]])
    if (np.array([ecx, ecy]) - mu_o) @ nrm_o < 0:
        nrm_o = -nrm_o
    rim = rim[(rim - mu_o) @ nrm_o > max(2.0, 0.03 * r0)]
    return rim, occ, ((ecx, ecy), (w, h), ang)


# ----------------------------------------------------------------------------- pose fit


def _oriented(Q, K, C):
    """Sign-normalise a conic so it is negative inside (at the projected centre)."""
    c = K @ C
    c = c / c[2]
    return -Q if c @ Q @ c > 0 else Q


def _pose_residuals(p, K, rim, R, t, thick, mode="envelope"):
    """Signed distance (px, + outside) of rim points to the coin silhouette.

    Thin model: the front-face circle. Thick model: the silhouette of the disk = boundary of the
    union of the front- and back-face ellipses -> min of the two signed distances.
    """
    C = p[:3]
    n = normal_from(p[3:5])
    r_f = sampson(_oriented(circle_conic(K, C, n, R), K, C), rim)
    if not thick:
        return r_f
    Cb = C - t * n
    r_b = sampson(_oriented(circle_conic(K, Cb, n, R), K, Cb), rim)
    env = np.minimum(r_f, r_b)  # silhouette of the disk (union of the two face ellipses)
    if mode == "envelope":
        return env
    # A rim edge is either the silhouette (milled edge lit) or the front-face rim (edge dark).
    return np.where(np.abs(r_f) < np.abs(env), r_f, env)


def _gn(p0, K, rim, R, t, thick, iters=40, mode="envelope"):
    p = p0.astype(float).copy()
    steps = np.array([1e-3, 1e-3, 1e-2, 1e-5, 1e-5])
    lam = 1e-3
    hub = 1.0
    r = _pose_residuals(p, K, rim, R, t, thick, mode)
    for _ in range(iters):
        w = np.where(np.abs(r) <= hub, 1.0, hub / np.abs(r))
        J = np.empty((len(r), 5))
        for k in range(5):
            dp = np.zeros(5)
            dp[k] = steps[k]
            J[:, k] = (_pose_residuals(p + dp, K, rim, R, t, thick, mode) - _pose_residuals(p - dp, K, rim, R, t, thick, mode)) / (2 * steps[k])
        JW = J * w[:, None]
        A = JW.T @ J
        b = JW.T @ r
        cost = float(np.sum(w * r * r))
        improved = False
        for _ in range(8):
            try:
                dx = -np.linalg.solve(A + lam * np.diag(np.diag(A) + 1e-12), b)
            except np.linalg.LinAlgError:
                lam *= 10
                continue
            pn = p + dx
            rn = _pose_residuals(pn, K, rim, R, t, thick, mode)
            wn = np.where(np.abs(rn) <= hub, 1.0, hub / np.abs(rn))
            if float(np.sum(wn * rn * rn)) < cost:
                p, r, lam, improved = pn, rn, lam * 0.3, True
                break
            lam *= 10
        if not improved or np.max(np.abs(dx / steps)) < 1e-2:
            break
    return p, r


def prior_normals(K, ell, occ, opt: "Options", leans=(0.0, 15.0, 30.0, 45.0)):
    """Extra pose initialisations from the protocol: the coin plane contains the occluder
    direction and leans 0..45 deg from the tyre radius towards the camera. The radius comes
    from gravity (IMU) or from the assumed camera elevation."""
    (ecx, ecy), _, _ = ell
    Ki = np.linalg.inv(K)
    ray = Ki @ np.array([ecx, ecy, 1.0])
    ray /= np.linalg.norm(ray)
    mu = occ.mean(0)
    _, _, vt = np.linalg.svd(occ - mu)
    d2 = vt[0]
    p1 = Ki @ np.array([mu[0], mu[1], 1.0])
    p2 = Ki @ np.array([mu[0] + 10 * d2[0], mu[1] + 10 * d2[1], 1.0])
    tt = p2 - p1
    tt /= np.linalg.norm(tt)
    b1 = -ray - (-ray @ tt) * tt
    b1 /= np.linalg.norm(b1)
    up_img = np.array([ecx, ecy]) - mu
    up3 = Ki @ np.array([mu[0] + up_img[0], mu[1] + up_img[1], 1.0]) - p1
    if opt.gravity_cam is not None:
        r = -np.asarray(opt.gravity_cam, float)
    else:
        b2 = np.cross(tt, b1)
        if b2 @ up3 < 0:
            b2 = -b2
        th = math.radians(opt.assumed_elevation_deg)
        r = math.cos(th) * b2 + math.sin(th) * b1
    r = r - (r @ tt) * tt
    if np.linalg.norm(r) < 1e-6:
        return []
    r /= np.linalg.norm(r)
    if r @ up3 < 0:
        r = -r
    tow = b1 - (b1 @ r) * r
    if np.linalg.norm(tow) < 1e-6:
        return []
    tow /= np.linalg.norm(tow)
    out = []
    for lean in leans:
        u = math.cos(math.radians(lean)) * r + math.sin(math.radians(lean)) * tow
        n = np.cross(tt, u)
        n /= np.linalg.norm(n)
        if n @ ray > 0:
            n = -n
        out.append(n)
    return out


def fit_pose(K, rim, ell, R=EUR1_RADIUS_MM, t=EUR1_THICKNESS_MM, thick=True, mode="envelope", extra_normals=()):
    """Pose candidates (the circle-pose two-fold ambiguity, plus protocol-prior initialisations).
    Each: (C, n, residuals)."""
    (ecx, ecy), (w, h), ang = ell
    a, b = max(w, h) / 2, min(w, h) / 2
    f = K[0, 0]
    ray = np.linalg.inv(K) @ np.array([ecx, ecy, 1.0])
    ray /= np.linalg.norm(ray)
    Z = f * R / a
    C0 = ray * Z
    alpha0 = math.acos(min(1.0, b / a))
    major = ang if w >= h else ang + 90.0
    axis = np.array([math.cos(math.radians(major)), math.sin(math.radians(major)), 0.0])
    out = []
    inits = []
    for sgn in (+1, -1):
        n0 = rot(axis, sgn * alpha0) @ (-ray)
        if n0[2] > 0:
            n0 = -n0
        inits.append(n0)
    inits += list(extra_normals)
    for n0 in inits:
        p0 = np.concatenate([C0, n0[:2]])
        p, r = _gn(p0, K, rim, R, t, thick, mode=mode)
        out.append((p[:3].copy(), normal_from(p[3:5]), r))
    return out


# ----------------------------------------------------------------------------- depth from pose


def depth_from_pose(K, C, n, occ_px, opt: Options, R=EUR1_RADIUS_MM):
    """Back-project occluder pixels onto the front-face plane and compute d_coin, e_up, tangent."""
    Ki = np.linalg.inv(K)
    rays = (Ki @ np.column_stack([occ_px, np.ones(len(occ_px))]).T).T
    s = (n @ C) / (rays @ n)
    X = rays * s[:, None] - C  # in-plane offsets from the circle centre (mm)
    e1, e2 = plane_basis(n)
    q = np.column_stack([X @ e1, X @ e2])
    mu = q.mean(0)
    _, _, vt = np.linalg.svd(q - mu)
    tq = vt[0]
    mq = np.array([-tq[1], tq[0]])
    if mu @ mq > 0:  # mq points from the occluder towards the centre
        mq = -mq
    along = q @ tq
    h = q @ mq  # negative: occluder lies on the -mq side of the centre
    # h = h0 + b*a - a^2/(2*Rt): the tyre edge curves away from the coin centre.
    k = 1.0 / (2.0 * opt.tyre_radius_mm)
    yy = h + k * along**2
    A = np.column_stack([np.ones_like(along), along])
    wts = np.ones_like(along)
    for _ in range(5):  # Huber IRLS on the line part
        coef, *_ = np.linalg.lstsq(A * wts[:, None], yy * wts, rcond=None)
        res = yy - A @ coef
        sc = 1.4826 * np.median(np.abs(res)) + 1e-6
        wts = np.where(np.abs(res) <= 1.5 * sc, 1.0, 1.5 * sc / np.abs(res))
    h0, slope = coef
    # Foot of the centre on the curve: minimise distance; curve is nearly straight -> use closed form.
    a_foot = -h0 * slope / (1 + slope * slope)
    h_foot = h0 + slope * a_foot - k * a_foot**2
    dist = abs(math.hypot(a_foot, h_foot))
    d_coin = R - dist
    up = -(h_foot * mq + a_foot * tq)
    up /= np.linalg.norm(up)
    e_up = up[0] * e1 + up[1] * e2
    tang = np.array([-up[1], up[0]])
    t3 = tang[0] * e1 + tang[1] * e2
    occ_rms_mm = float(np.sqrt(np.mean(res**2)))
    return d_coin, e_up, t3, occ_rms_mm


def radial_dir(C, e_up, t3, opt: Options) -> tuple[np.ndarray, bool]:
    """Unit tyre-radial ("up out of the tread") vector in camera coords, and whether IMU was used."""
    if opt.gravity_cam is not None and opt.tread_plane == "top":
        g = np.asarray(opt.gravity_cam, float)
        r = -g / np.linalg.norm(g)
        r = r - (r @ t3) * t3
        nr = np.linalg.norm(r)
        if nr > 0.5:
            r /= nr
            if r @ e_up < 0:
                r = -r
            return r, True
    w = C / np.linalg.norm(C)
    b1 = -w - (-w @ t3) * t3
    b1 /= np.linalg.norm(b1)
    b2 = np.cross(t3, b1)
    if b2 @ e_up < 0:
        b2 = -b2
    th = math.radians(opt.assumed_elevation_deg)
    return math.cos(th) * b2 + math.sin(th) * b1, False


def signed_lean(C, e_up, rhat) -> float:
    """Lean of the coin plane from the tyre radius, deg; + = top of the coin towards the camera."""
    w = C / np.linalg.norm(C)
    ang = math.degrees(math.acos(float(np.clip(e_up @ rhat, -1, 1))))
    side = float((e_up - (e_up @ rhat) * rhat) @ (-w))
    return ang if side >= 0 else -ang


def capture_meta_from_jpeg(data: bytes) -> dict[str, Any]:
    """Capture metadata our phone app embeds in the JPEG comment (COM, 0xFFFE) segment as JSON:
    {"rodi": 1, "gravity_cam": [gx, gy, gz], "focal_px": f, "tread_plane": "top"}.
    This keeps the IMU data attached to the photo, so the grading CLI (files only) gets it too.
    """
    import json

    i = 2
    n = len(data)
    if n < 4 or data[0] != 0xFF or data[1] != 0xD8:
        return {}
    while i + 4 <= n and data[i] == 0xFF:
        marker = data[i + 1]
        if marker in (0xD9, 0xDA):  # EOI / start of scan: no more headers
            break
        ln = int.from_bytes(data[i + 2:i + 4], "big")
        if marker == 0xFE:
            try:
                d = json.loads(data[i + 4:i + 2 + ln].decode("utf-8"))
                if isinstance(d, dict) and d.get("rodi"):
                    return d
            except (ValueError, UnicodeDecodeError):
                pass
        i += 2 + ln
    return {}


def focal_from_exif(data: bytes, width: int) -> float | None:
    try:
        from PIL import Image

        im = Image.open(io.BytesIO(data))
        ex = im.getexif()
        sub = ex.get_ifd(0x8769) if hasattr(ex, "get_ifd") else {}
        f35 = sub.get(41989) or ex.get(41989)  # FocalLengthIn35mmFilm
        if f35:
            return float(f35) / 36.0 * width
    except Exception:
        return None
    return None


def measure_image(bgr: np.ndarray, opt: Options | None = None) -> Result:
    """Hardened entry point (reviewer): any numeric failure is a null reading, and the
    physically impossible / badly supported fits are nulls, not low-confidence numbers."""
    try:
        r = _measure_image(bgr, opt)
    except (cv2.error, np.linalg.LinAlgError, ValueError, FloatingPointError, IndexError) as e:
        return Result(mm=None, confidence=0.0, warnings=[f"coin_fit_failed: {type(e).__name__}"])
    if r.mm is None:
        return r
    hard = [w for w in r.warnings if w == "depth_out_of_range"]
    if not np.isfinite(r.rim_rms_px or float("nan")) or (r.n_rim or 0) < MIN_RIM_POINTS:
        hard.append("rim_unsupported")
    if hard:
        r.warnings = list(r.warnings) + [f"null_gate: {','.join(hard)}"]
        r.mm, r.confidence = None, 0.0
    return r


MIN_RIM_POINTS = 60  # of 720 rays; below this the 5-parameter pose is not constrained


def _measure_image(bgr: np.ndarray, opt: Options | None = None) -> Result:
    opt = opt or Options()
    H, W = bgr.shape[:2]
    f = opt.focal_px or DEFAULT_F35_MM / 36.0 * max(W, H)
    cx, cy = opt.principal_px if opt.principal_px else (W / 2.0, H / 2.0)
    K = np.array([[f, 0, cx], [0, f, cy], [0, 0, 1.0]])
    warnings: list[str] = []
    try:
        rough = find_coin_rough(bgr)
        down = None
        if opt.gravity_cam is not None:
            gx, gy, _ = opt.gravity_cam
            if math.hypot(gx, gy) > 0.3:
                down = (gx, gy)
        rim, occ, ell = extract_edges(bgr, rough, down=down)
    except CoinNotFound as e:
        return Result(mm=None, confidence=0.0, warnings=[f"coin_not_found: {e}"])
    cands = fit_pose(K, rim, ell, thick=opt.thick_model, mode=opt.silhouette, extra_normals=prior_normals(K, ell, occ, opt))
    sols = []
    for C, n, r in cands:
        try:
            d_coin, e_up, t3, occ_rms = depth_from_pose(K, C, n, occ, opt)
        except np.linalg.LinAlgError:
            continue
        w = C / np.linalg.norm(C)
        tilt_toward_cam = float(e_up @ (-w))  # >0: top of coin nearer the camera (protocol)
        cost = float(np.sqrt(np.mean(np.minimum(r * r, 9.0))))
        sols.append(dict(C=C, n=n, r=r, d_coin=d_coin, e_up=e_up, t3=t3, occ_rms=occ_rms, toward=tilt_toward_cam, cost=cost))
    if not sols:
        return Result(mm=None, confidence=0.0, warnings=["pose_fit_failed"])
    # Disambiguate: prefer the solution whose top leans towards the camera (protocol); with IMU,
    # prefer the one with the more plausible lean.
    sols.sort(key=lambda s: (s["toward"] < 0, s["cost"]))
    s = sols[0]
    C, n, e_up, t3 = s["C"], s["n"], s["e_up"], s["t3"]
    rhat, used_imu = radial_dir(C, e_up, t3, opt)
    if len(sols) > 1:
        # Choose the candidate whose implied lean is physically plausible for the protocol
        # (top of the coin resting towards the phone: signed lean in [-5, 60] deg), then cost.
        def lean_of(sol):
            r_, _ = radial_dir(sol["C"], sol["e_up"], sol["t3"], opt)
            return signed_lean(sol["C"], sol["e_up"], r_)

        best_cost = min(sol["cost"] for sol in sols)
        # plausible lean first; among those, any candidate within 5 % of the best cost is
        # data-equivalent (the circle-pose ambiguity) -> prefer the smallest |lean|.
        def key(sol):
            lean = lean_of(sol)
            equiv = sol["cost"] <= 1.05 * best_cost + 0.02
            return (not (-5.0 <= lean <= 60.0), not equiv, abs(lean) if equiv else sol["cost"])

        sols.sort(key=key)
        s = sols[0]
        C, n, e_up, t3 = s["C"], s["n"], s["e_up"], s["t3"]
        rhat, used_imu = radial_dir(C, e_up, t3, opt)
    cosphi = float(np.clip(e_up @ rhat, -1, 1))
    phi = signed_lean(C, e_up, rhat)
    w = C / np.linalg.norm(C)
    alpha = math.degrees(math.acos(np.clip(-(n @ w), -1, 1)))
    elev = math.degrees(math.asin(np.clip(-(w @ rhat), -1, 1)))
    d_coin = s["d_coin"]
    d = d_coin * cosphi if opt.lean_correction else d_coin
    if opt.parallax_gap_mm:
        d += opt.parallax_gap_mm * math.tan(math.radians(max(elev, 0.0)))
    rim_rms = float(np.sqrt(np.mean(np.minimum(s["r"] ** 2, 9.0))))
    occ_rms_px = s["occ_rms"] * f / float(np.linalg.norm(C))
    (_, _), (ew, eh), _ = ell
    coin_px = float(max(ew, eh))
    # Confidence: heuristic, documented in B.md. Not a probability.
    conf = 1.0
    if coin_px < 120:
        conf *= 0.6
        warnings.append("coin_small_in_frame")
    if rim_rms > 1.0:
        conf *= 0.6
        warnings.append("rim_fit_poor")
    if len(rim) < 200:
        conf *= 0.7
        warnings.append("few_rim_points")
    if not used_imu:
        conf *= 0.85
        warnings.append("no_imu_lean_from_assumed_elevation")
    if abs(phi) > 35:
        conf *= 0.7
        warnings.append("coin_leans_a_lot")
    if d_coin < -0.3 or d_coin > EUR1_RADIUS_MM:
        conf *= 0.2
        warnings.append("depth_out_of_range")
    d = max(0.0, d)
    res = Result(
        mm=float(d), confidence=round(conf, 3), d_coin_mm=float(d_coin), lean_deg=phi, view_deg=alpha,
        elevation_deg=elev, coin_px=coin_px, rim_rms_px=rim_rms, occ_rms_px=float(occ_rms_px),
        n_rim=int(len(rim)), n_occ=int(len(occ)), used_imu=used_imu, warnings=warnings,
        pose={"C_mm": C.tolist(), "n": n.tolist(), "f_px": f},
    )
    if opt.debug:
        res.debug_png = draw_debug(bgr, K, C, n, rim, occ, res)
    return res


def draw_debug(bgr, K, C, n, rim, occ, res: Result) -> bytes:
    img = bgr.copy()
    e1, e2 = plane_basis(n)
    ang = np.linspace(0, 2 * np.pi, 180)
    P = C[None, :] + EUR1_RADIUS_MM * (np.cos(ang)[:, None] * e1 + np.sin(ang)[:, None] * e2)
    p = (K @ P.T).T
    p = p[:, :2] / p[:, 2:3]
    cv2.polylines(img, [np.round(p).astype(np.int32)], True, (0, 255, 0), 1, cv2.LINE_AA)
    for x, y in rim[::4]:
        cv2.circle(img, (int(round(x)), int(round(y))), 1, (255, 200, 0), -1)
    for x, y in occ[::2]:
        cv2.circle(img, (int(round(x)), int(round(y))), 1, (0, 0, 255), -1)
    c = K @ C
    cv2.drawMarker(img, (int(c[0] / c[2]), int(c[1] / c[2])), (0, 255, 0), cv2.MARKER_CROSS, 12, 1)
    txt = f"d={res.mm:.2f}mm coin={res.d_coin_mm:.2f} lean={res.lean_deg:.0f}deg"
    cv2.putText(img, txt, (10, 30), cv2.FONT_HERSHEY_SIMPLEX, 0.8, (0, 255, 255), 2, cv2.LINE_AA)
    ok, buf = cv2.imencode(".png", img)
    return buf.tobytes() if ok else b""


def decode(data: bytes) -> np.ndarray:
    arr = np.frombuffer(data, np.uint8)
    img = cv2.imdecode(arr, cv2.IMREAD_COLOR)
    if img is None:
        raise ValueError("cannot decode image")
    return img


def b64(data: bytes | None) -> str | None:
    return base64.b64encode(data).decode() if data else None
