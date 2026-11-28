"""Random but physically plausible L3 scenarios with ground truth.

Each scenario = (tyre geometry, capture pose, optics). Ground truth depths are
exact (they are the scene). The distributions are our best guess of a
receptionist following the on-screen guide; they are parameters, not data.
"""

from __future__ import annotations

import math
from dataclasses import asdict, dataclass

import numpy as np

from render import Camera, Tyre, card_scene, look_at, render, stick_scene


@dataclass
class Capture:
    method: str  # "card" | "stick"
    img_w: int = 1920
    img_h: int = 1440
    fmul: float = 0.75  # f = fmul * long side (true value; the worker assumes 0.75 without EXIF)
    dist: float = 300.0  # camera to aim point (mm)
    elev_deg: float = 0.0  # card: camera below the crest (+) / above (-). stick: camera above the rib (+)
    yaw_deg: float = 0.0  # card: rotation of the view direction away from the circumferential direction
    roll_deg: float = 0.0
    aim_x: float = 0.0  # card: lateral aim point (target groove x); stick: 0
    lean_deg: float = 0.0  # card: fold-angle error; stick: tilt towards/away from camera
    gap: float = 1.2  # stick: stick plane to occluding wall edge (mm)
    groove: int = 0  # stick: which groove
    blur: float = 0.9
    noise: float = 2.5
    jpeg: int = 90


def random_tyre(rng: np.random.Generator, depth_range=(1.2, 8.5)) -> tuple[Tyre, list[float]]:
    """Passenger tyre with 4 main grooves (or 3), independent-ish wear per groove."""
    width = rng.choice([185.0, 195.0, 205.0, 215.0, 225.0])
    aspect = rng.choice([0.45, 0.50, 0.55, 0.60, 0.65])
    rim = rng.choice([15, 16, 17, 18])
    R = rim * 25.4 / 2 + width * aspect
    half = width * 0.36
    n = int(rng.choice([3, 4], p=[0.3, 0.7]))
    if n == 4:
        xs = np.array([-0.62, -0.2, 0.2, 0.62]) * half
    else:
        xs = np.array([-0.55, 0.0, 0.55]) * half
    xs = xs + rng.normal(0, 2.0, n)
    base = rng.uniform(*depth_range)
    # uneven wear: inner/outer shoulder wear and centre wear patterns
    pattern = rng.normal(0, 0.5, n) + np.linspace(-1, 1, n) * rng.normal(0, 0.6)
    depths = np.clip(base + pattern, 0.8, 9.0)
    grooves = []
    for x, d in zip(xs, depths):
        wt = rng.uniform(7.0, 11.0)
        wb = wt - rng.uniform(1.0, 2.0)
        grooves.append((float(x), float(wt), float(wb), float(d)))
    twi = (rng.uniform(0, 2 * math.pi) + np.arange(6) * 2 * math.pi / 6).tolist()
    t = Tyre(R=float(R), half_tread=float(half), crown_drop=float(rng.uniform(0.6, 2.0)), grooves=grooves,
             twi_theta=twi, lat_depth=float(min(depths.min(), 6.0)), lat_phase=float(rng.uniform(0, 28)),
             shoulder_start=float(abs(xs).max() + 7.0))
    return t, depths.tolist()


def make_capture_card(cap: Capture, tyre: Tyre, rng_seed: int = 0):
    """Camera looks along the tangent (towards -Z) at the crest, aimed at aim_x."""
    sc = card_scene(tyre, cap.lean_deg)
    P = np.array([cap.aim_x, -3.0, 0.0])
    e, y = math.radians(cap.elev_deg), math.radians(cap.yaw_deg)
    d = np.array([math.sin(y) * math.cos(e), -math.sin(e), math.cos(y) * math.cos(e)])
    C = P + cap.dist * d
    # frame so that the aim point sits ~70 % down the image (card above, tyre below)
    R = look_at(C, P + np.array([0, 18.0, 0]), roll_deg=cap.roll_deg)
    cam = Camera(cap.img_w, cap.img_h, cap.fmul * max(cap.img_w, cap.img_h), C, R)
    return sc, cam


def make_capture_stick(cap: Capture, tyre: Tyre):
    """Camera on the outer side (+Z) looking at the strip face; elev = above the rib plane."""
    x, wt, wb, d = tyre.grooves[cap.groove]
    sc = stick_scene(tyre, cap.groove, cap.gap, cap.lean_deg)
    P = np.array([0.0, d + 1.0, 0.0])
    e, y = math.radians(cap.elev_deg), math.radians(cap.yaw_deg)
    dvec = np.array([math.sin(y) * math.cos(e), math.sin(e), math.cos(y) * math.cos(e)])
    C = P + cap.dist * dvec
    R = look_at(C, P + np.array([0, 20.0, 0]), roll_deg=cap.roll_deg)
    cam = Camera(cap.img_w, cap.img_h, cap.fmul * max(cap.img_w, cap.img_h), C, R)
    return sc, cam


def shoot(cap: Capture, tyre: Tyre, seed: int = 0) -> np.ndarray:
    if cap.method == "card":
        sc, cam = make_capture_card(cap, tyre)
    else:
        sc, cam = make_capture_stick(cap, tyre)
    return render(sc, cam, blur_px=cap.blur, noise=cap.noise, jpeg_q=cap.jpeg, seed=seed)


def cap_dict(cap: Capture) -> dict:
    return asdict(cap)
