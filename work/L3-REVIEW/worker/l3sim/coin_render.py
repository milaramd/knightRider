"""Physically-based-enough synthetic renderer for L3 option B (EUR 1 coin in a tread groove).

Exact ray casting (no meshes): the tyre is a cylinder (axle = world X) with circumferential grooves cut
as annular slots; the coin is a thick disk. Per pixel we intersect the camera ray with every analytic
surface, keep the first entry into rubber or coin, and shade it. Then 2x2 supersampling, optical blur,
sensor noise, gamma and JPEG. Ground truth = the gauge depth of the groove holding the coin.

World frame: X = tyre axle (camera side is +X), Z = radial "up" at the coin (12 o'clock), Y = tangent.
Units: mm. Camera: pinhole, x right, y down, z forward.
"""

from __future__ import annotations

import math
from dataclasses import asdict, dataclass, field

import cv2
import numpy as np

D = 23.25
R = D / 2
T = 2.33


@dataclass
class Scene:
    depth_mm: float = 5.0  # gauge depth of the coin's groove (ground truth)
    groove_w_mm: float = 9.0
    tyre_radius_mm: float = 315.0
    tread_w_mm: float = 170.0
    mode: str = "lean"  # "lean": front face leans on the near wall edge; "vertical": coin upright at gap
    lean_gap_mm: float = 3.0  # lean mode: horizontal distance bottom-contact -> wall edge (sets phi)
    vertical_gap_mm: float = 2.0  # vertical mode: distance front face -> near wall
    bottom_lift_mm: float = 0.0  # coin not bottomed (rounded groove bottom); NOT seen by the image
    ring_w_mm: float = 3.3  # gold ring width (unknown officially; randomised)
    # camera
    elev_deg: float = 20.0  # camera elevation above the tread tangent plane
    yaw_deg: float = 0.0  # around the radial axis
    roll_deg: float = 0.0
    coin_px: float = 250.0  # apparent coin diameter in px (with dist_mm this sets the focal length)
    dist_mm: float = 150.0  # camera -> coin distance (phones focus from ~80-100 mm)
    f35_mm: float = 26.0  # 35 mm-equivalent focal: sets the full-frame width (FOV) for off-axis effects
    aspect: float = 4 / 3
    off_x: float = 0.0  # coin offset from the full-frame centre, fraction of frame width
    off_y: float = 0.0
    crop: float = 2.0  # rendered window = crop * coin_px (square); the rest of the frame is not rendered
    # appearance
    light_dir: tuple = (0.6, 0.3, 0.75)
    glare: float = 0.5  # specular strength on the coin 0..1.5
    glare_blobs: int = 0
    wet: float = 0.0  # specular on rubber
    bg_level: float = 0.5
    blur_px: float = 0.8
    noise_dn: float = 3.0
    jpeg_q: int = 88
    seed: int = 0
    other_depths: list = field(default_factory=lambda: [6.0, 6.0, 6.0])


def _norm(v):
    return v / np.linalg.norm(v)


def coin_geometry(s: Scene):
    """Front-face centre Cf, front normal n (towards camera side), in-plane up u, phi (deg)."""
    xg = 0.0  # coin groove centred at x=0
    xe = xg + s.groove_w_mm / 2  # near-wall top edge (camera side)
    zb = s.tyre_radius_mm - s.depth_mm + s.bottom_lift_mm
    if s.mode == "lean":
        phi = math.atan2(s.lean_gap_mm, s.depth_mm - s.bottom_lift_mm)
        u = np.array([math.sin(phi), 0.0, math.cos(phi)])
        n = np.array([math.cos(phi), 0.0, -math.sin(phi)])
        E = np.array([xe, 0.0, s.tyre_radius_mm])
        B = E - ((s.depth_mm - s.bottom_lift_mm) / math.cos(phi)) * u
    else:
        phi = 0.0
        u = np.array([0.0, 0.0, 1.0])
        n = np.array([1.0, 0.0, 0.0])
        B = np.array([xe - s.vertical_gap_mm, 0.0, zb])
    Cf = B + R * u
    return Cf, n, u, math.degrees(phi)


def camera(s: Scene, target):
    th, ps = math.radians(s.elev_deg), math.radians(s.yaw_deg)
    L = s.dist_mm
    fpx = s.coin_px * L / D
    full_w = fpx * 36.0 / s.f35_mm
    full_h = full_w / s.aspect
    dirv = np.array([math.cos(th) * math.cos(ps), math.cos(th) * math.sin(ps), math.sin(th)])
    pos = target + L * dirv
    z = -dirv
    x = _norm(np.cross(z, np.array([0.0, 0.0, 1.0])))
    y = np.cross(z, x)
    rr = math.radians(s.roll_deg)
    x, y = math.cos(rr) * x + math.sin(rr) * y, -math.sin(rr) * x + math.cos(rr) * y
    Rwc = np.stack([x, y, z])  # rows: camera axes in world
    # Full-frame principal point; the coin is placed off-centre by (off_x, off_y) of the frame.
    # Rotate the camera so the coin projects there (small rotation about the camera axes).
    ax, ay = math.atan2(s.off_x * full_w, fpx), math.atan2(s.off_y * full_h, fpx)
    Ry = np.array([[math.cos(ax), 0, -math.sin(ax)], [0, 1, 0], [math.sin(ax), 0, math.cos(ax)]])
    Rx = np.array([[1, 0, 0], [0, math.cos(ay), math.sin(ay)], [0, -math.sin(ay), math.cos(ay)]])
    Rwc = Rx @ Ry @ Rwc
    pc = Rwc @ (target - pos)
    u0 = fpx * pc[0] / pc[2] + full_w / 2
    v0 = fpx * pc[1] / pc[2] + full_h / 2
    cw = int(round(max(160, s.crop * s.coin_px)))
    x0 = int(round(u0 - cw / 2))
    y0 = int(round(v0 - cw / 2))
    K = np.array([[fpx, 0, full_w / 2 - x0], [0, fpx, full_h / 2 - y0], [0, 0, 1.0]])
    return pos, Rwc, K, fpx, cw


def _grooves(s: Scene):
    w = s.groove_w_mm
    xs = [-2 * 36.0, -36.0, 0.0, 36.0, 2 * 36.0]  # outer two dropped below if outside the tread
    od = list(s.other_depths) + [6.0] * 4
    deps = [od[0], od[1], s.depth_mm, od[2], od[3]]
    return [(x, w, d) for x, d in zip(xs, deps) if abs(x) + w / 2 < s.tread_w_mm / 2 - 5]


def _inside_rubber(P, s: Scene, grooves):
    x = P[..., 0]
    r = np.hypot(P[..., 1], P[..., 2])
    Rt = s.tyre_radius_mm
    hw = s.tread_w_mm / 2
    body = (np.abs(x) <= hw) & (r <= Rt)
    for xg, w, d in grooves:
        body &= ~((np.abs(x - xg) < w / 2) & (r > Rt - d))
    # shoulder + sidewall (rounded off 12 mm below the tread surface)
    return body


def _cyl_t(o, d, rad):
    # |(o + t d)_yz| = rad
    a = d[..., 1] ** 2 + d[..., 2] ** 2
    b = 2 * (o[1] * d[..., 1] + o[2] * d[..., 2])
    c = o[1] ** 2 + o[2] ** 2 - rad * rad
    disc = b * b - 4 * a * c
    sq = np.sqrt(np.maximum(disc, 0))
    t1 = (-b - sq) / (2 * a + 1e-12)
    t2 = (-b + sq) / (2 * a + 1e-12)
    bad = disc < 0
    t1[bad] = np.inf
    t2[bad] = np.inf
    return [t1, t2]


def _plane_x_t(o, d, x0):
    with np.errstate(divide="ignore", invalid="ignore"):
        t = (x0 - o[0]) / d[..., 0]
    return [np.where(np.isfinite(t), t, np.inf)]


def _value_noise(shape, scale, rng):
    h, w = shape
    sm = rng.random((max(2, int(h / scale) + 2), max(2, int(w / scale) + 2))).astype(np.float32)
    return cv2.resize(sm, (w, h), interpolation=cv2.INTER_CUBIC)


def render(s: Scene):
    rng = np.random.default_rng(s.seed)
    Cf, n, u, phi = coin_geometry(s)
    pos, Rwc, K, fpx, cw = camera(s, Cf)
    W = H = cw
    Ki = np.linalg.inv(K)
    grooves = _grooves(s)
    Rt = s.tyre_radius_mm
    hw = s.tread_w_mm / 2
    bgn_full = _value_noise((H, W), 60, rng).reshape(-1)
    tex_full = _value_noise((H, W), 3, rng).reshape(-1)
    pat_full = _value_noise((H, W), 10, rng).reshape(-1)
    args = (Ki, Rwc, pos, Cf, n, grooves, Rt, hw)
    # pass 1: one ray per pixel centre
    yy, xx = np.mgrid[0:H, 0:W]
    xx, yy = xx.reshape(-1).astype(np.float64), yy.reshape(-1).astype(np.float64)
    col = np.zeros((H * W, 3), np.float32)
    mat = np.zeros(H * W, np.int8)
    CH = 60000
    for a in range(0, H * W, CH):
        sl = slice(a, a + CH)
        col[sl], mat[sl] = _render_pts(s, xx[sl], yy[sl], *args, bgn_full[sl], tex_full[sl], pat_full[sl])
    # pass 2: 4x4 supersampling where the material changes (anti-aliased, sub-pixel-exact edges)
    m2 = mat.reshape(H, W)
    edge = np.zeros((H, W), bool)
    edge[:, 1:] |= m2[:, 1:] != m2[:, :-1]
    edge[:, :-1] |= m2[:, 1:] != m2[:, :-1]
    edge[1:, :] |= m2[1:, :] != m2[:-1, :]
    edge[:-1, :] |= m2[1:, :] != m2[:-1, :]
    edge = cv2.dilate(edge.astype(np.uint8), np.ones((3, 3), np.uint8)).astype(bool).reshape(-1)
    ei = np.nonzero(edge)[0]
    SSN = 4
    off = (np.arange(SSN) + 0.5) / SSN - 0.5
    ox, oy = np.meshgrid(off, off)
    ox, oy = ox.reshape(-1), oy.reshape(-1)
    CHE = max(1, CH // (SSN * SSN))
    for a in range(0, len(ei), CHE):
        e = ei[a:a + CHE]
        sx = (xx[e][:, None] + ox[None, :]).reshape(-1)
        sy = (yy[e][:, None] + oy[None, :]).reshape(-1)
        rep = np.repeat(e, SSN * SSN)
        c, _ = _render_pts(s, sx, sy, *args, bgn_full[rep], tex_full[rep], pat_full[rep])
        col[e] = c.reshape(len(e), SSN * SSN, 3).mean(1)
    img = col.reshape(H, W, 3).astype(np.float64)
    xs, ys = np.meshgrid(np.arange(W, dtype=np.float64), np.arange(H, dtype=np.float64))

    # glare blobs (specular hot spots, can sit on the rim)
    for _ in range(s.glare_blobs):
        cpx = K @ (Rwc @ (Cf + (rng.uniform(-1, 1, 3) * np.array([0, R, R]) * 0.9) - pos))
        gx, gy = cpx[0] / cpx[2], cpx[1] / cpx[2]
        sx = rng.uniform(0.04, 0.15) * s.coin_px
        sy = sx * rng.uniform(0.3, 1.0)
        blob = np.exp(-(((xs - gx) / sx) ** 2 + ((ys - gy) / sy) ** 2))
        img += rng.uniform(0.4, 1.2) * blob[..., None]

    img = np.clip(img, 0, 1).astype(np.float32)
    if s.blur_px > 0:
        img = cv2.GaussianBlur(img, (0, 0), s.blur_px)
    img = np.clip(img, 0, 1) ** (1 / 2.2) * 255
    img += rng.normal(0, s.noise_dn, img.shape)
    img = np.clip(img, 0, 255).astype(np.uint8)
    ok, buf = cv2.imencode(".jpg", img, [cv2.IMWRITE_JPEG_QUALITY, s.jpeg_q])
    img = cv2.imdecode(buf, cv2.IMREAD_COLOR)

    g_world = np.array([0.0, 0.0, -1.0])
    truth = {
        "depth_mm": s.depth_mm,
        "phi_deg": phi,
        "d_coin_mm": (s.depth_mm - s.bottom_lift_mm) / math.cos(math.radians(phi)),
        "gravity_cam": (Rwc @ g_world).tolist(),
        "focal_px": fpx,
        "principal_px": [float(K[0, 2]), float(K[1, 2])],
        "C_cam": (Rwc @ (Cf - pos)).tolist(),
        "n_cam": (Rwc @ n).tolist(),
        "edge_cam": (Rwc @ (np.array([s.groove_w_mm / 2, 0.0, s.tyre_radius_mm]) - pos)).tolist(),
        "scene": asdict(s),
    }
    return img, truth


def _render_pts(s, xs, ys, Ki, Rwc, pos, Cf, n, grooves, Rt, hw, bgn, tex, pat):
    """Shade arbitrary (sub-)pixel positions. Returns (colour BGR float (N,3), material id (N,))."""
    o = pos
    pix = np.stack([xs, ys, np.ones_like(xs)], -1)
    dcam = pix @ Ki.T
    dw = np.ascontiguousarray(dcam @ Rwc)  # camera -> world (Rwc rows are camera axes)
    dw /= np.linalg.norm(dw, axis=-1, keepdims=True)

    # ---- rubber: first entry among analytic surface candidates
    cands = []
    for rad in [Rt] + [Rt - g[2] for g in grooves]:
        cands += _cyl_t(o, dw, rad)
    planes = [hw, -hw]
    for xg, w, _ in grooves:
        planes += [xg - w / 2, xg + w / 2]
    for x0 in planes:
        cands += _plane_x_t(o, dw, x0)
    t_rub = np.full(xs.shape, np.inf)
    eps = 1e-3
    dflat = dw.reshape(-1, 3)
    tflat = t_rub.reshape(-1)
    for t in cands:
        t = t.reshape(-1)
        idx = np.nonzero((t > 0) & (t < tflat))[0]
        if idx.size == 0:
            continue
        tt = t[idx]
        dd = dflat[idx]
        P1 = o + dd * (tt + eps)[:, None]
        ins = _inside_rubber(P1, s, grooves)
        idx, tt, dd = idx[ins], tt[ins], dd[ins]
        P0 = o + dd * (tt - eps)[:, None]
        ent = ~_inside_rubber(P0, s, grooves)
        tflat[idx[ent]] = tt[ent]
    t_rub = tflat
    # rubber hits approximated for the sidewall slope: also march coarse for rays that missed
    # (only matters at the shoulders, far from the coin).

    # ---- coin: front face, back face, edge cylinder
    e1 = np.array([0.0, 1.0, 0.0])
    e2 = np.cross(n, e1)
    Cb = Cf - T * n

    def disk_t(c):
        den = dw @ n
        with np.errstate(divide="ignore", invalid="ignore"):
            t = ((c - o) @ n) / den
        P = o + dw * np.where(np.isfinite(t), t, 0)[..., None]
        q = P - c
        rho = np.linalg.norm(q - (q @ n)[..., None] * n, axis=-1)
        ok = np.isfinite(t) & (t > 0) & (rho <= R)
        return np.where(ok, t, np.inf), P

    tf, Pf = disk_t(Cf)
    tb, _ = disk_t(Cb)
    # edge cylinder around axis n through Cf, between the faces
    oc = o - Cf
    dpar = dw @ n
    dperp = dw - dpar[..., None] * n
    opar = oc @ n
    operp = oc - opar * n
    a = np.einsum("...i,...i", dperp, dperp)
    b = 2 * (dperp @ operp)
    c = operp @ operp - R * R
    disc = b * b - 4 * a * c
    sq = np.sqrt(np.maximum(disc, 0))
    te = (-b - sq) / (2 * a + 1e-12)
    ze = opar + te * dpar
    te = np.where((disc >= 0) & (te > 0) & (ze <= 0) & (ze >= -T), te, np.inf)
    t_coin = np.minimum(np.minimum(tf, tb), te)
    hit_face = (tf <= t_coin) & np.isfinite(tf)
    hit_edge = (te <= t_coin) & np.isfinite(te) & ~hit_face
    coin_vis = np.isfinite(t_coin) & (t_coin < t_rub)
    rub_vis = np.isfinite(t_rub) & ~coin_vis

    # ---- shading
    L = _norm(np.array(s.light_dir, float))
    V = -dw
    img = np.zeros((xs.size, 3), np.float64)
    # background: smooth gradient + texture
    bg = s.bg_level * (0.75 + 0.5 * bgn)
    img[:] = (bg * np.array([0.95, 1.0, 1.05]))[..., None] if False else bg[..., None] * np.array([0.95, 1.0, 1.05])

    # rubber
    Prub = o + dw * np.where(np.isfinite(t_rub), t_rub, 0)[..., None]
    r_ = np.hypot(Prub[..., 1], Prub[..., 2])
    nr = np.zeros_like(Prub)
    on_cyl = np.zeros(xs.shape, bool)
    for rad in [Rt] + [Rt - g[2] for g in grooves]:
        on_cyl |= np.abs(r_ - rad) < 0.01
    nr[..., 1] = np.where(on_cyl, Prub[..., 1] / np.maximum(r_, 1e-9), 0)
    nr[..., 2] = np.where(on_cyl, Prub[..., 2] / np.maximum(r_, 1e-9), 0)
    nr[..., 0] = np.where(on_cyl, 0, -np.sign(dw[..., 0]))
    alb = 0.055 + 0.03 * tex
    diff = np.clip(nr @ L, 0, 1)
    Hh = _norm(L + np.array([1.0, 0, 0.2]))
    spec = s.wet * np.clip(np.einsum("...i,...i", nr, _norm_rows(V + L)), 0, 1) ** 40
    rub = alb * (0.45 + 0.8 * diff) + spec
    img = np.where(rub_vis[..., None], rub[..., None] * np.array([1.0, 1.0, 1.0]), img)

    # coin face
    q = Pf - Cf
    rho = np.linalg.norm(q - (q @ n)[..., None] * n, axis=-1)
    ang = np.arctan2(q @ e2, q @ e1)
    gold = np.array([0.36, 0.62, 0.80])  # BGR
    silver = np.array([0.72, 0.74, 0.74])
    rin = R - s.ring_w_mm
    is_gold = rho > rin
    face_alb = np.where(is_gold[..., None], gold, silver)
    # relief: raised lip near the rim, the "1" / map / stars as random strokes
    relief = 1.0 - 0.25 * ((rho > R - 0.55) & (rho < R - 0.25))
    relief = relief * (0.88 + 0.24 * (pat > 0.62))
    relief = relief * (1.0 - 0.18 * (np.abs(rho - rin) < 0.15))
    nf = n
    fd = max(0.0, float(nf @ L))
    hv = _norm_rows(V + L)
    fspec = s.glare * np.clip(hv @ nf, 0, 1) ** 60
    face = face_alb * (relief * (0.35 + 0.6 * fd))[..., None] + fspec[..., None]
    # coin edge (milled, nickel-brass)
    Pe = o + dw * np.where(np.isfinite(te), te, 0)[..., None]
    qe = Pe - Cf
    ne = qe - (qe @ n)[..., None] * n
    ne /= np.maximum(np.linalg.norm(ne, axis=-1, keepdims=True), 1e-9)
    edang = np.arctan2(qe @ e2, qe @ e1)
    mill = 0.8 + 0.2 * (np.sin(edang * 120) > 0)
    ed = np.clip(ne @ L, 0, 1)
    edge = gold * (mill * (0.3 + 0.6 * ed))[..., None] + (s.glare * np.clip(np.einsum("...i,...i", ne, hv), 0, 1) ** 30)[..., None]
    img = np.where((coin_vis & hit_face)[..., None], face, img)
    img = np.where((coin_vis & hit_edge)[..., None], edge, img)
    img = np.where((coin_vis & ~hit_face & ~hit_edge)[..., None], gold * 0.3, img)  # back face (rare)
    mat = np.zeros(xs.shape, np.int8)
    mat[rub_vis] = 1
    mat[coin_vis & hit_face & is_gold] = 2
    mat[coin_vis & hit_face & ~is_gold] = 3
    mat[coin_vis & hit_edge] = 4
    mat[coin_vis & ~hit_face & ~hit_edge] = 5
    return img.astype(np.float32), mat


def _norm_rows(v):
    return v / np.maximum(np.linalg.norm(v, axis=-1, keepdims=True), 1e-12)


def _lean_gap(rng, d, w):
    """Half the time the coin rests flat on a drafted near wall (phi 3-15 deg); otherwise its
    bottom sits anywhere across the groove floor (phi up to 50 deg)."""
    if rng.random() < 0.5:
        return d * math.tan(math.radians(rng.uniform(3, 15)))
    g = rng.uniform(0.3, max(0.4, w - T - 0.3))
    return min(g, d * math.tan(math.radians(50)))


def random_scene(rng: np.random.Generator, **over) -> Scene:
    """Protocol-compliant but messy capture (the distribution used for the headline MAE)."""
    d = float(rng.uniform(1.0, 8.5))
    w = float(rng.uniform(6.0, 11.0))
    s = Scene(
        depth_mm=d,
        groove_w_mm=w,
        tyre_radius_mm=float(rng.uniform(290, 345)),
        mode="lean",
        lean_gap_mm=_lean_gap(rng, d, w),
        ring_w_mm=float(rng.uniform(3.0, 3.7)),
        elev_deg=float(rng.uniform(2, 20)),
        yaw_deg=float(rng.uniform(-15, 15)),
        roll_deg=float(rng.uniform(-20, 20)),
        coin_px=float(rng.uniform(160, 420)),
        dist_mm=float(rng.uniform(100, 220)),
        off_x=float(rng.uniform(-0.12, 0.12)),
        off_y=float(rng.uniform(-0.12, 0.12)),
        light_dir=tuple(rng.uniform([-0.8, -0.8, 0.3], [0.8, 0.8, 1.0])),
        glare=float(rng.uniform(0.1, 1.2)),
        glare_blobs=int(rng.integers(0, 3)),
        wet=float(rng.choice([0.0, 0.0, 0.3])),
        bg_level=float(rng.uniform(0.05, 0.8)),
        blur_px=float(rng.uniform(0.5, 1.4)),
        noise_dn=float(rng.uniform(1.5, 5.0)),
        jpeg_q=int(rng.integers(75, 95)),
        seed=int(rng.integers(0, 2**31)),
        other_depths=[float(rng.uniform(1, 8.5)) for _ in range(3)],
    )
    for k, v in over.items():
        setattr(s, k, v)
    return s
