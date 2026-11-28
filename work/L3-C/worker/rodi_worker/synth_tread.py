"""Synthetic tread renderer for L3 option C (dev/test only, never on the request path).

Builds a tread height field (mm) with circumferential main grooves, a 1.6 mm
tread-wear indicator (TWI) bar in every main groove, shoulder lateral grooves,
sipes, uneven wear and tyre curvature, then ray-casts it from a random phone
pose. Returns a shaded 8-bit image, the camera z-depth map and the ground truth.

What this is NOT: a model of real black rubber (subsurface scattering, dirt,
wet sheen, specular highlights, stones). Numbers measured on it are an upper
bound on what the same code can do on real photos.

World frame: X lateral (mm), Y circumferential (mm), Z height above groove floor.
"""

from __future__ import annotations

from dataclasses import dataclass, field

import cv2
import numpy as np

RES = 0.1  # mm per height-field cell


@dataclass
class TreadSpec:
    depth_mm: float
    twi_mm: float = 1.6
    width_mm: float = 220.0  # lateral extent of the patch (tread + shoulders)
    length_mm: float = 260.0  # circumferential extent
    radius_mm: float = 310.0  # tyre outer radius (curvature along Y)
    groove_x: list[float] = field(default_factory=list)  # main groove centres
    groove_w: list[float] = field(default_factory=list)  # main groove top widths
    twi_y: float = 130.0  # TWI centre along Y
    twi_len: float = 10.0
    wear_noise_mm: float = 0.12


def random_spec(depth_mm: float, rng: np.random.Generator, twi_mm: float | None = None) -> TreadSpec:
    n = int(rng.integers(3, 5))  # 3 or 4 main grooves
    span = rng.uniform(80, 110)
    xs = list(np.linspace(110 - span / 2, 110 + span / 2, n) + rng.normal(0, 2, n))
    ws = list(rng.uniform(7, 12, n))
    return TreadSpec(
        depth_mm=depth_mm,
        twi_mm=float(twi_mm if twi_mm is not None else rng.uniform(1.55, 1.65)),
        groove_x=xs,
        groove_w=ws,
        twi_y=float(rng.uniform(110, 150)),
        twi_len=float(rng.uniform(8, 14)),
    )


def height_field(spec: TreadSpec, rng: np.random.Generator) -> np.ndarray:
    """H[j, i] = height (mm) at x = i*RES, y = j*RES. Floor of main grooves = 0."""
    nx, ny = int(spec.width_mm / RES), int(spec.length_mm / RES)
    x = np.arange(nx) * RES
    y = np.arange(ny) * RES
    d = spec.depth_mm
    # Rib top with smooth uneven wear.
    wear = cv2.GaussianBlur(rng.normal(0, 1, (ny // 20 + 1, nx // 20 + 1)).astype(np.float32), (0, 0), 2)
    wear = cv2.resize(wear, (nx, ny), interpolation=cv2.INTER_CUBIC)
    wear = wear / (np.abs(wear).max() + 1e-6) * spec.wear_noise_mm
    H = np.full((ny, nx), d, np.float32) + wear
    X = np.broadcast_to(x[None, :], (ny, nx))
    Y = np.broadcast_to(y[:, None], (ny, nx))
    # Shoulder lateral grooves (outside the outermost main grooves), depth ~0.8 d.
    gx0, gx1 = min(spec.groove_x), max(spec.groove_x)
    pitch = rng.uniform(25, 35)
    lat = (np.mod(Y + 0.15 * X, pitch) < 4.0) & ((X < gx0 - 8) | (X > gx1 + 8))
    H = np.where(lat, np.minimum(H, 0.2 * d), H)
    # Sipes on ribs: 0.6 mm slots, shallower than the main grooves.
    sp = rng.uniform(8, 12)
    sipe = np.abs(np.mod(Y - 0.3 * X, sp) - sp / 2) < 0.3
    H = np.where(sipe, np.minimum(H, 0.35 * d), H)
    # Main grooves with drafted walls (top width w, 8-15 deg draft).
    for gx, w in zip(spec.groove_x, spec.groove_w):
        draft = np.tan(np.radians(rng.uniform(8, 15)))
        half_floor = max(w / 2 - d * draft, 1.0)
        dist = np.abs(X - gx)
        wall_h = np.clip((dist - half_floor) / max(draft, 1e-3), 0, None).astype(np.float32)
        rib = H.copy()
        H = np.minimum(H, wall_h)
        # TWI: bar across the groove floor (sloped ends); it can never stand above the worn rib.
        dy = np.abs(Y - spec.twi_y)
        twi = np.clip(spec.twi_mm - np.clip(dy - spec.twi_len / 2, 0, None) * 1.5, 0, spec.twi_mm).astype(np.float32)
        in_groove = dist < w / 2 + 0.5
        H = np.where(in_groove, np.minimum(np.maximum(H, twi), rib), H)
    H += rng.normal(0, 0.02, H.shape).astype(np.float32)  # micro texture
    # Curvature along Y (tread lies on a cylinder).
    H -= ((Y - spec.length_mm / 2) ** 2 / (2 * spec.radius_mm)).astype(np.float32)
    return H


@dataclass
class Camera:
    C: np.ndarray  # centre (mm)
    R: np.ndarray  # rows: right, down, forward
    f: float
    w: int
    h: int


def random_camera(spec: TreadSpec, rng: np.random.Generator, w: int = 640, h: int = 480,
                  tilt_deg: tuple[float, float] = (10, 45), dist_mm: tuple[float, float] = (110, 150)) -> Camera:
    T = np.array([spec.width_mm / 2 + rng.normal(0, 8), spec.twi_y + rng.normal(0, 10), spec.depth_mm])
    th = np.radians(rng.uniform(*tilt_deg))
    ph = rng.uniform(0, 2 * np.pi)
    D = rng.uniform(*dist_mm)
    back = np.array([np.sin(th) * np.cos(ph), np.sin(th) * np.sin(ph), np.cos(th)])
    C = T + D * back
    fwd = -back
    up_hint = np.array([0.0, 1.0, 0.0]) if abs(fwd[1]) < 0.9 else np.array([1.0, 0.0, 0.0])
    right = np.cross(fwd, up_hint)
    right /= np.linalg.norm(right)
    down = np.cross(fwd, right)
    roll = rng.uniform(-np.pi, np.pi)
    c, s = np.cos(roll), np.sin(roll)
    right, down = c * right + s * down, -s * right + c * down
    return Camera(C=C, R=np.stack([right, down, fwd]), f=w * 0.86, w=w, h=h)


def render(spec: TreadSpec, H: np.ndarray, cam: Camera, rng: np.random.Generator,
           step: float = 0.25) -> dict[str, np.ndarray]:
    """Ray-cast the height field. Returns gray uint8 image, z-depth (mm, inf=miss), hit xy."""
    u, v = np.meshgrid(np.arange(cam.w) + 0.5, np.arange(cam.h) + 0.5)
    dirs = (np.stack([(u - cam.w / 2) / cam.f, (v - cam.h / 2) / cam.f, np.ones_like(u)], -1) @ cam.R)
    dirs /= np.linalg.norm(dirs, axis=-1, keepdims=True)
    dirs = dirs.reshape(-1, 3)
    n = dirs.shape[0]
    ny, nx = H.shape
    zmax = float(H.max()) + 0.1
    zmin = float(H.min()) - 0.1

    def hlook(p: np.ndarray) -> np.ndarray:
        i = np.round(p[:, 0] / RES).astype(np.int64)
        j = np.round(p[:, 1] / RES).astype(np.int64)
        ok = (i >= 0) & (i < nx) & (j >= 0) & (j < ny)
        out = np.full(p.shape[0], -1e9, np.float32)
        out[ok] = H[j[ok], i[ok]]
        return out

    dz = dirs[:, 2]
    t = (zmax - cam.C[2]) / dz
    tend = (zmin - cam.C[2]) / dz
    lo = np.full(n, np.nan)
    hi = np.full(n, np.nan)
    active = np.ones(n, bool)
    prev = t.copy()
    while active.any():
        idx = np.nonzero(active)[0]
        p = cam.C + t[idx, None] * dirs[idx]
        hit = hlook(p) >= p[:, 2]
        hi[idx[hit]] = t[idx[hit]]
        lo[idx[hit]] = prev[idx[hit]]
        done = hit | (t[idx] > tend[idx])
        active[idx[done]] = False
        prev[idx] = t[idx]
        t[idx] += step
    hitm = ~np.isnan(hi)
    a, b = lo[hitm], hi[hitm]
    dh = dirs[hitm]
    for _ in range(10):  # bisection refine
        m = (a + b) / 2
        p = cam.C + m[:, None] * dh
        inside = hlook(p) >= p[:, 2]
        b = np.where(inside, m, b)
        a = np.where(inside, a, m)
    tt = np.full(n, np.inf)
    tt[hitm] = b
    P = cam.C + np.where(np.isfinite(tt), tt, 0)[:, None] * dirs
    zdepth = (tt * (dirs @ cam.R[2])).reshape(cam.h, cam.w)
    # Shading: phone flash at the camera + cavity-darkened ambient + albedo texture.
    gy, gx = np.gradient(H, RES)
    i = np.clip(np.round(P[:, 0] / RES).astype(int), 0, nx - 1)
    j = np.clip(np.round(P[:, 1] / RES).astype(int), 0, ny - 1)
    nrm = np.stack([-gx[j, i], -gy[j, i], np.ones(n)], -1)
    nrm /= np.linalg.norm(nrm, axis=-1, keepdims=True)
    lam = np.clip(-(nrm * dirs).sum(-1), 0, 1)
    rel = np.clip((H[j, i] + ((j * RES - spec.length_mm / 2) ** 2) / (2 * spec.radius_mm)) / max(spec.depth_mm, 0.5), 0, 1)
    alb = 0.10 + 0.03 * rng.standard_normal(n)
    img = alb * (0.75 * lam + 0.35 * (0.4 + 0.6 * rel)) * (130 / np.maximum(tt, 1)) ** 2
    img = np.where(hitm, img, 0.02).reshape(cam.h, cam.w)
    img = img / max(np.percentile(img, 99.5), 1e-6) * 200
    img = cv2.GaussianBlur(img.astype(np.float32), (0, 0), 0.7) + rng.normal(0, 2.0, img.shape)
    gray = np.clip(img, 0, 255).astype(np.uint8)
    return {"gray": gray, "zdepth": zdepth.astype(np.float32), "valid": hitm.reshape(cam.h, cam.w)}


def depth_net_proxy(zdepth: np.ndarray, valid: np.ndarray, rng: np.random.Generator,
                    net_res: int = 518, blur_px: float = 1.0, lowfreq: float = 0.0,
                    white: float = 0.0) -> np.ndarray:
    """Stand-in for a monocular relative-depth network (e.g. Depth Anything V2).

    Converts to disparity, applies an unknown affine map, resamples to the network
    resolution, blurs (networks smooth mm-scale steps), adds low-frequency warp and
    white noise expressed as a fraction of the in-image relief, and returns a
    full-resolution relative disparity map. It is a proxy, not a network.
    """
    h, w = zdepth.shape
    zd = np.where(valid, zdepth, np.nanmax(np.where(valid, zdepth, np.nan)) * 1.3)
    disp = 1.0 / zd
    relief = np.percentile(disp[valid], 99) - np.percentile(disp[valid], 1)
    s = net_res / max(h, w)
    small = cv2.resize(disp.astype(np.float32), (max(8, int(w * s)), max(8, int(h * s))), interpolation=cv2.INTER_AREA)
    if blur_px > 0:
        small = cv2.GaussianBlur(small, (0, 0), blur_px)
    if lowfreq > 0:
        lf = cv2.resize(rng.normal(0, 1, (6, 8)).astype(np.float32), small.shape[::-1], interpolation=cv2.INTER_CUBIC)
        small = small + lf * lowfreq * relief
    if white > 0:
        small = small + rng.normal(0, white * relief, small.shape).astype(np.float32)
    out = cv2.resize(small, (w, h), interpolation=cv2.INTER_LINEAR)
    a, b = rng.uniform(0.5, 3.0), rng.uniform(-1, 1)
    return (a * out + b).astype(np.float32)


def scene(depth_mm: float, seed: int, **cam_kw) -> dict:
    rng = np.random.default_rng(seed)
    spec = random_spec(depth_mm, rng)
    H = height_field(spec, rng)
    cam = random_camera(spec, rng, **cam_kw)
    r = render(spec, H, cam, rng)
    r["spec"] = spec
    r["cam"] = cam
    r["rng"] = rng
    return r
