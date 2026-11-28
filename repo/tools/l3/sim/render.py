"""Synthetic ray-traced renderer for L3 option A (profile card A1, depth stick A2).

Ground truth comes from explicit 3D geometry, not from a 2D drawing: a pinhole
camera (OpenCV convention) casts rays into a scene made of
  * a tyre: surface of revolution with crown drop, rounded shoulders,
    trapezoidal main grooves, tread-wear-indicator bars (TWI, 1.6 mm) and
    lateral grooves on the shoulder ribs,
  * the printed target (card face + flap, or stick) with the real ArUco
    texture rasterised from rodi_worker.l3_targets,
  * a white backlight sheet (card scene) or a grey room (stick scene).
Rays are ray-marched against the tyre (0.2 mm steps + bisection to 1e-4 mm);
edge pixels are adaptively supersampled 4x4. Optics are applied afterwards:
Gaussian PSF, sensor noise, JPEG.

World frame == target frame (X along the target's bottom edge, Y up, Z out
of the printed face towards the camera), so ground truth needs no transform.

Run with the worker venv + numba:  cd worker && uv run --extra sim python ../tools/l3/sim/eval.py
"""

from __future__ import annotations

import math
import sys
from dataclasses import dataclass, field
from pathlib import Path

import cv2
import numpy as np
from numba import njit, prange

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "worker"))
from rodi_worker.l3_targets import DEPTH_STICK, PROFILE_CARD, target_texture  # noqa: E402

TEX_PX_PER_MM = 20.0  # must match target_texture default


# ------------------------------------------------------------------ target texture


# ------------------------------------------------------------------ scene


@dataclass
class Tyre:
    R: float = 315.0  # rib-top radius at the crown centre
    half_tread: float = 80.0  # crown half width (mm)
    shoulder_r: float = 12.0
    crown_drop: float = 1.2  # mm drop at +-half_tread
    grooves: list[tuple[float, float, float, float]] = field(default_factory=list)  # (x, w_top, w_bot, depth)
    twi_theta: list[float] = field(default_factory=list)  # radians, TWI bar centres
    twi_len: float = 10.0
    lat_pitch: float = 28.0  # lateral grooves on shoulder ribs (arc mm)
    lat_width: float = 4.0
    lat_depth: float = 6.0
    lat_phase: float = 0.0
    shoulder_start: float = 62.0  # |u| beyond which lateral grooves cut the rib


@dataclass
class Scene:
    kind: str  # "card" | "stick"
    tyre: Tyre
    O: np.ndarray  # tyre centre in world
    Rt: np.ndarray  # world -> tyre (rows: u-axis, a-axis, b-axis); theta=atan2(b, a)
    bg_z: float = -420.0
    bg_level: float = 205.0
    env_level: float = 70.0


def card_scene(tyre: Tyre, lean_deg: float = 0.0) -> Scene:
    """Card face at z=0 touching the rib top at the origin; lean = fold-angle error."""
    dl = math.radians(lean_deg)
    O = np.array([0.0, -tyre.R * math.cos(dl), -tyre.R * math.sin(dl)])
    Rt = np.array([[1.0, 0, 0], [0, 1.0, 0], [0, 0, 1.0]])
    return Scene("card", tyre, O, Rt)


def stick_scene(tyre: Tyre, groove: int, gap: float, tilt_deg: float = 0.0) -> Scene:
    """Stick face at z=0 standing on the floor of `groove`; camera side (+z) = +u (outer).

    gap = distance from the stick plane to the occluding (near) wall's top edge.
    tilt = stick leaning towards/away from the camera (rotation about world X).
    """
    x, wt, wb, d = tyre.grooves[groove]
    r_floor = tyre.R - tyre.crown_drop * (x / tyre.half_tread) ** 2 - d
    u_stick = x + wt / 2 - gap
    # world -> tyre: u = z + u_stick, a = y + r_floor, b = x  (before tilt)
    tl = math.radians(tilt_deg)
    Rx = np.array([[1, 0, 0], [0, math.cos(tl), -math.sin(tl)], [0, math.sin(tl), math.cos(tl)]])
    base = np.array([[0, 0, 1.0], [0, 1.0, 0], [1.0, 0, 0]])
    Rt = base @ Rx
    O = -np.linalg.inv(Rt) @ np.array([u_stick, r_floor, 0.0])
    return Scene("stick", tyre, O, Rt)


# ------------------------------------------------------------------ numba core


@njit(cache=True, fastmath=False)
def _surf(u, th, R, half, shr, drop, G, twi, twl, latp, latw, latd, latph, shs):
    au = abs(u)
    if au > half + shr:
        return -1.0
    c2 = drop / (half * half)
    if au <= half:
        r = R - c2 * au * au
    else:
        e = au - half
        r = R - drop - (shr - math.sqrt(max(0.0, shr * shr - e * e)))
    g = 0.0
    for k in range(G.shape[0]):
        dx = abs(u - G[k, 0])
        wt, wb, d = G[k, 1], G[k, 2], G[k, 3]
        if dx <= wb * 0.5:
            gk = d
        elif dx <= wt * 0.5:
            gk = d * (wt * 0.5 - dx) / ((wt - wb) * 0.5)
        else:
            continue
        if d > 1.6:
            for i in range(twi.shape[0]):
                a = th - twi[i]
                a = (a + math.pi) % (2 * math.pi) - math.pi
                if abs(a) * R < twl * 0.5:
                    gk = min(gk, d - 1.6)
        if gk > g:
            g = gk
    if au > shs and au <= half + shr:
        s = (th * R + latph) % latp
        if s < latw:
            g = max(g, latd)
    return r - g


@njit(cache=True)
def _tex(tex, x, y, width, fh, ppm):
    # bilinear sample of the printed face; (x, y) in target mm
    cx = (x + width / 2) * ppm - 0.5
    cy = (fh - y) * ppm - 0.5
    H, W = tex.shape[0], tex.shape[1]
    x0 = int(math.floor(cx))
    y0 = int(math.floor(cy))
    fx = cx - x0
    fy = cy - y0
    o0 = 0.0
    o1 = 0.0
    o2 = 0.0
    for dy in range(2):
        for dx in range(2):
            xx = min(max(x0 + dx, 0), W - 1)
            yy = min(max(y0 + dy, 0), H - 1)
            w = (fx if dx else 1 - fx) * (fy if dy else 1 - fy)
            o0 += w * tex[yy, xx, 0]
            o1 += w * tex[yy, xx, 1]
            o2 += w * tex[yy, xx, 2]
    return o0, o1, o2


@njit(cache=True)
def _hash(a, b):
    v = math.sin(a * 12.9898 + b * 78.233) * 43758.5453
    return v - math.floor(v)


@njit(cache=True)
def _shade(C, D, kind, O, Rt, R, half, shr, drop, G, twi, twl, latp, latw, latd, latph, shs,
           tex, tw, tfh, tflap, ppm, bgz, bgl, envl):
    best = 1e18
    which = 0  # 0 env, 1 target face, 2 flap, 3 bg sheet, 4 tyre
    # target face z = 0
    if D[2] < -1e-12:
        t = -C[2] / D[2]
        x = C[0] + t * D[0]
        y = C[1] + t * D[1]
        if t > 0 and abs(x) <= tw / 2 and y >= 0 and y <= tfh:
            best = t
            which = 1
    # flap: plane y = 0, z in [-tflap, 0]
    if tflap > 0 and abs(D[1]) > 1e-12:
        t = -C[1] / D[1]
        x = C[0] + t * D[0]
        z = C[2] + t * D[2]
        if t > 0 and t < best and abs(x) <= tw / 2 and z <= 0 and z >= -tflap:
            best = t
            which = 2
    # background sheet (card scene) z = bgz
    if kind == 0 and D[2] < -1e-12:
        t = (bgz - C[2]) / D[2]
        x = C[0] + t * D[0]
        y = C[1] + t * D[1]
        if t > 0 and t < best and abs(x) < 320 and y > -600 and y < 300:
            best = t
            which = 3
    # tyre: transform ray to tyre frame
    e0 = C[0] - O[0]
    e1 = C[1] - O[1]
    e2 = C[2] - O[2]
    q00 = Rt[0, 0] * e0 + Rt[0, 1] * e1 + Rt[0, 2] * e2
    q01 = Rt[1, 0] * e0 + Rt[1, 1] * e1 + Rt[1, 2] * e2
    q02 = Rt[2, 0] * e0 + Rt[2, 1] * e1 + Rt[2, 2] * e2
    qd0 = Rt[0, 0] * D[0] + Rt[0, 1] * D[1] + Rt[0, 2] * D[2]
    qd1 = Rt[1, 0] * D[0] + Rt[1, 1] * D[1] + Rt[1, 2] * D[2]
    qd2 = Rt[2, 0] * D[0] + Rt[2, 1] * D[1] + Rt[2, 2] * D[2]
    Rmax = R + 0.05
    A = qd1 * qd1 + qd2 * qd2
    B = 2 * (q01 * qd1 + q02 * qd2)
    Cc = q01 * q01 + q02 * q02 - Rmax * Rmax
    disc = B * B - 4 * A * Cc
    if A > 1e-15 and disc > 0:
        sq = math.sqrt(disc)
        t0 = (-B - sq) / (2 * A)
        t1 = (-B + sq) / (2 * A)
        um = half + shr
        if abs(qd0) > 1e-12:
            ta = (-um - q00) / qd0
            tb = (um - q00) / qd0
            if ta > tb:
                ta, tb = tb, ta
            t0 = max(t0, ta)
            t1 = min(t1, tb)
        elif abs(q00) > um:
            t1 = -1.0
        t0 = max(t0, 1e-6)
        t1 = min(t1, best)
        # far below the measured band (entry > 30 mm under the crest): shade as tyre without marching.
        # The measurement never looks there; it only keeps the debug picture plausible.
        if t1 > t0 and (q01 + t0 * qd1) < R - 30.0:
            return 30.0, 30.0, 32.0
        h = 0.25
        t = t0
        prev = t0
        hit = -1.0
        while t <= t1:
            u = q00 + t * qd0
            a = q01 + t * qd1
            b = q02 + t * qd2
            rho = math.sqrt(a * a + b * b)
            sr = _surf(u, math.atan2(b, a), R, half, shr, drop, G, twi, twl, latp, latw, latd, latph, shs)
            if sr > 0 and rho <= sr:
                lo = prev
                hi = t
                for _ in range(22):
                    m = 0.5 * (lo + hi)
                    u = q00 + m * qd0
                    a = q01 + m * qd1
                    b = q02 + m * qd2
                    rho = math.sqrt(a * a + b * b)
                    sr = _surf(u, math.atan2(b, a), R, half, shr, drop, G, twi, twl, latp, latw, latd, latph, shs)
                    if sr > 0 and rho <= sr:
                        hi = m
                    else:
                        lo = m
                hit = hi
                break
            prev = t
            t += h
        if hit > 0 and hit < best:
            best = hit
            which = 4
            u = q00 + hit * qd0
            a = q01 + hit * qd1
            b = q02 + hit * qd2
            rho = math.sqrt(a * a + b * b)
            lv = 26.0 + 22.0 * min(1.0, max(0.0, (rho - (R - 12.0)) / 12.0))
            lv += 10.0 * (_hash(math.floor(u * 3.0), math.floor(math.atan2(b, a) * R * 3.0)) - 0.5)
            return lv, lv, lv + 2
    if which == 1:
        x = C[0] + best * D[0]
        y = C[1] + best * D[1]
        return _tex(tex, x, y, tw, tfh, ppm)
    if which == 2:
        return 214.0, 214.0, 214.0
    if which == 3:
        x = C[0] + best * D[0]
        v = bgl - 0.08 * abs(x)
        return v, v, v
    return envl, envl + 4, envl + 8


@njit(parallel=True, cache=True)
def _render_samples(px, py, ns, C, Rcw, f, cx, cy, kind, O, Rt, R, half, shr, drop, G, twi, twl,
                    latp, latw, latd, latph, shs, tex, tw, tfh, tflap, ppm, bgz, bgl, envl):
    n = px.shape[0]
    out = np.zeros((n, 3))
    for i in prange(n):
        a0 = 0.0
        a1 = 0.0
        a2 = 0.0
        D = np.empty(3)
        for sy in range(ns):
            for sx in range(ns):
                ox = (sx + 0.5) / ns - 0.5
                oy = (sy + 0.5) / ns - 0.5
                dc0 = (px[i] + ox - cx) / f
                dc1 = (py[i] + oy - cy) / f
                for j in range(3):
                    D[j] = Rcw[j, 0] * dc0 + Rcw[j, 1] * dc1 + Rcw[j, 2]
                nrm = math.sqrt(D[0] * D[0] + D[1] * D[1] + D[2] * D[2])
                for j in range(3):
                    D[j] /= nrm
                c0, c1, c2 = _shade(C, D, kind, O, Rt, R, half, shr, drop, G, twi, twl, latp, latw, latd, latph,
                                    shs, tex, tw, tfh, tflap, ppm, bgz, bgl, envl)
                a0 += c0
                a1 += c1
                a2 += c2
        out[i, 0] = a0 / (ns * ns)
        out[i, 1] = a1 / (ns * ns)
        out[i, 2] = a2 / (ns * ns)
    return out


# ------------------------------------------------------------------ camera


@dataclass
class Camera:
    w: int
    h: int
    f: float
    C: np.ndarray
    Rcw: np.ndarray  # columns: camera x (right), y (down), z (forward) in world


def look_at(C: np.ndarray, P: np.ndarray, up=(0.0, 1.0, 0.0), roll_deg: float = 0.0) -> np.ndarray:
    fwd = P - C
    fwd = fwd / np.linalg.norm(fwd)
    x = np.cross(fwd, np.asarray(up, float))
    x /= np.linalg.norm(x)
    y = np.cross(fwd, x)
    r = math.radians(roll_deg)
    x2 = math.cos(r) * x + math.sin(r) * y
    y2 = -math.sin(r) * x + math.cos(r) * y
    return np.stack([x2, y2, fwd], 1)


# ------------------------------------------------------------------ render


_TEX_CACHE: dict[str, np.ndarray] = {}


def render(scene: Scene, cam: Camera, blur_px: float = 0.9, noise: float = 2.5, jpeg_q: int = 90,
           seed: int = 0) -> np.ndarray:
    tgt = PROFILE_CARD if scene.kind == "card" else DEPTH_STICK
    if tgt.name not in _TEX_CACHE:
        _TEX_CACHE[tgt.name] = target_texture(tgt).astype(np.float64)
    tex = _TEX_CACHE[tgt.name]
    ty = scene.tyre
    G = np.array(ty.grooves, np.float64).reshape(-1, 4)
    twi = np.array(ty.twi_theta, np.float64)
    kind = 0 if scene.kind == "card" else 1
    tflap = tgt.flap if scene.kind == "card" else 0.0
    bgl = scene.bg_level if scene.kind == "card" else 0.0
    args = (cam.C.astype(np.float64), cam.Rcw.astype(np.float64), float(cam.f), (cam.w - 1) / 2, (cam.h - 1) / 2,
            kind, scene.O.astype(np.float64), scene.Rt.astype(np.float64), ty.R, ty.half_tread, ty.shoulder_r,
            ty.crown_drop, G, twi, ty.twi_len, ty.lat_pitch, ty.lat_width, ty.lat_depth, ty.lat_phase,
            ty.shoulder_start, tex, tgt.width, tgt.face_height, tflap, TEX_PX_PER_MM, scene.bg_z, bgl,
            scene.env_level if scene.kind == "card" else 125.0)
    yy, xx = np.mgrid[0 : cam.h, 0 : cam.w]
    px = xx.ravel().astype(np.float64)
    py = yy.ravel().astype(np.float64)
    img = _render_samples(px, py, 1, *args).reshape(cam.h, cam.w, 3)
    # adaptive supersampling on edges
    g = img.max(2)
    edge = np.zeros_like(g, bool)
    dx = np.abs(np.diff(g, axis=1)) > 24
    dy = np.abs(np.diff(g, axis=0)) > 24
    edge[:, :-1] |= dx
    edge[:, 1:] |= dx
    edge[:-1, :] |= dy
    edge[1:, :] |= dy
    edge = cv2.dilate(edge.astype(np.uint8), np.ones((3, 3), np.uint8)).astype(bool)
    ey, ex = np.nonzero(edge)
    if len(ey):
        ss = _render_samples(ex.astype(np.float64), ey.astype(np.float64), 4, *args)
        img[ey, ex] = ss
    rng = np.random.default_rng(seed)
    if blur_px > 0:
        img = cv2.GaussianBlur(img, (0, 0), blur_px)
    if noise > 0:
        img = img + rng.normal(0, noise, img.shape) + rng.normal(0, 1, img.shape) * np.sqrt(np.clip(img, 0, None)) * 0.15
    img8 = np.clip(np.round(img), 0, 255).astype(np.uint8)
    if jpeg_q:
        ok, buf = cv2.imencode(".jpg", img8, [cv2.IMWRITE_JPEG_QUALITY, int(jpeg_q)])
        img8 = cv2.imdecode(buf, cv2.IMREAD_COLOR)
    return img8
