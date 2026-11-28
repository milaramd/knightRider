"""Evaluate the L3 method router (ArUco / coin / none).

    uv run python tools/eval_router.py --tread-cache /tmp/l3c-eval --frames /tmp/frames

Positives are SYNTHETIC: an ArUco card or a drawn EUR 1 / EUR 2 coin composited onto
rendered treads with random homography, partial occlusion (coin half inside a groove),
blur, noise and JPEG. Negatives: the plain rendered treads plus REAL frames from RODI's
walk-around videos (wheels, rims, badges: the realistic false-positive risk).
"""
from __future__ import annotations

import argparse
import glob
import os
import sys
import time

import cv2
import numpy as np

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))
from rodi_worker import tread_router as tr  # noqa: E402


def jpeg(img: np.ndarray, q: int = 85) -> np.ndarray:
    ok, b = cv2.imencode(".jpg", img, [cv2.IMWRITE_JPEG_QUALITY, q])
    return cv2.imdecode(b, cv2.IMREAD_COLOR)


def add_card(bg: np.ndarray, rng: np.random.Generator) -> np.ndarray:
    d = cv2.aruco.getPredefinedDictionary(cv2.aruco.DICT_4X4_50)
    card = np.full((600, 840), 255, np.uint8)  # A6-ish, 4 markers 20 mm at ~6 px/mm
    for k, (x, y) in enumerate([(30, 30), (690, 30), (30, 450), (690, 450)]):
        card[y:y + 120, x:x + 120] = cv2.aruco.generateImageMarker(d, k, 120)
    card[250:350, :] = 120  # stand-in for the magenta band / cut-out
    h, w = bg.shape[:2]
    sc = rng.uniform(0.25, 0.6) * w / 840
    cw, ch = 840 * sc, 600 * sc
    x0, y0 = rng.uniform(0, w - cw), rng.uniform(0, h - ch)
    src = np.float32([[0, 0], [840, 0], [840, 600], [0, 600]])
    dst = np.float32([[x0, y0], [x0 + cw, y0], [x0 + cw, y0 + ch], [x0, y0 + ch]]) + rng.normal(0, 0.06 * cw, (4, 2)).astype(np.float32)
    M = cv2.getPerspectiveTransform(src, dst)
    warped = cv2.warpPerspective(card, M, (w, h), borderValue=0)
    mask = cv2.warpPerspective(np.full_like(card, 255), M, (w, h)) > 0
    out = bg.copy()
    shade = rng.uniform(0.55, 1.0)
    out[mask] = (cv2.cvtColor(warped, cv2.COLOR_GRAY2BGR)[mask] * shade).astype(np.uint8)
    return out


def add_coin(bg: np.ndarray, rng: np.random.Generator, kind: str = "EUR1") -> np.ndarray:
    h, w = bg.shape[:2]
    r = rng.uniform(0.06, 0.2) * min(h, w)
    cx, cy = rng.uniform(r, w - r), rng.uniform(r, h - r)
    gold = np.array([40, 150, 185], np.float32)  # BGR nickel-brass
    silver = np.array([175, 178, 180], np.float32)  # cupronickel
    ring_c, centre_c = (gold, silver) if kind == "EUR1" else (silver, gold)
    yy, xx = np.mgrid[0:h, 0:w]
    ang = rng.uniform(0, np.pi)
    a, b = r, r * rng.uniform(0.8, 1.0)  # tilt -> ellipse
    xr = (xx - cx) * np.cos(ang) + (yy - cy) * np.sin(ang)
    yr = -(xx - cx) * np.sin(ang) + (yy - cy) * np.cos(ang)
    rho = np.hypot(xr / a, yr / b)
    out = bg.astype(np.float32).copy()
    light = rng.uniform(0.6, 1.15) * (1 + 0.25 * (xr / a))[..., None]  # shading gradient
    tex = rng.normal(1, 0.06, (h, w, 1))
    out[rho <= 0.71] = (centre_c * light * tex)[rho <= 0.71]
    ring = (rho > 0.71) & (rho <= 1.0)
    out[ring] = (ring_c * light * tex)[ring]
    # Pushed edge-first into a groove: a chord hides part of the coin under rubber.
    hide = rng.uniform(0.0, 0.45)
    t = rng.uniform(0, 2 * np.pi)
    proj = ((xx - cx) * np.cos(t) + (yy - cy) * np.sin(t)) / r
    occ = (rho <= 1.0) & (proj > 1 - 2 * hide)
    out[occ] = bg[occ]
    return np.clip(out, 0, 255).astype(np.uint8)


def degrade(img: np.ndarray, rng: np.random.Generator) -> np.ndarray:
    img = cv2.GaussianBlur(img, (0, 0), rng.uniform(0.3, 1.5))
    img = np.clip(img + rng.normal(0, 3, img.shape), 0, 255).astype(np.uint8)
    return jpeg(img, int(rng.integers(60, 95)))


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--tread-cache", default="/tmp/l3c-eval")
    ap.add_argument("--frames", default="/tmp/frames")
    ap.add_argument("--set", action="append", default=[],
                    help="extra set LABEL:EXPECTED:GLOB (e.g. 'A card renders:ARUCO:/x/t*/card/*/*.jpg'), reviewer addition")
    a = ap.parse_args()
    rng = np.random.default_rng(3)
    treads = []
    for p in sorted(glob.glob(os.path.join(a.tread_cache, "c*.npz"))):
        g = np.load(p)["gray"]
        # Under the same flash, black rubber (albedo ~0.05-0.1) is 3-6x darker than coin
        # metal; the renderer normalises brightness, so scale it back down.
        tint = np.array([1.0, 1.0, 1.05]) * rng.uniform(0.25, 0.6)
        treads.append(np.clip(cv2.cvtColor(g, cv2.COLOR_GRAY2BGR) * tint, 0, 255).astype(np.uint8))
    frames = [cv2.imread(p) for p in sorted(glob.glob(os.path.join(a.frames, "*.jpg")))]
    sets = {
        "aruco card (synthetic)": ("ARUCO", [degrade(add_card(t, rng), rng) for t in treads]),
        "EUR1 coin (synthetic)": ("COIN", [degrade(add_coin(t, rng, "EUR1"), rng) for t in treads]),
        # EUR 2 is deliberately NOT routed (option B is EUR 1 only; RODI_COIN_EUR2=1 enables it)
        "EUR2 coin (synthetic)": ("COIN" if tr.COIN_EUR2 else "NONE", [degrade(add_coin(t, rng, "EUR2"), rng) for t in treads]),
        "plain tread (synthetic)": ("NONE", [degrade(t, rng) for t in treads]),
        "RODI video frames (real)": ("NONE", frames),
    }
    for spec in a.set:
        label, want, pat = spec.split(":", 2)
        sets[label] = (want, [cv2.imread(p) for p in sorted(glob.glob(pat))])
    print("| set | n | expected | correct | confusions | coin type ok | ms/img |")
    print("|---|---|---|---|---|---|---|")
    for name, (want, imgs) in sets.items():
        conf: dict[str, int] = {}
        ok = typ = 0
        t0 = time.time()
        for im in imgs:
            d = tr.detect_reference(im)
            got = d["reference"]
            if got == want:
                ok += 1
                if want == "COIN" and d["coin"]["type"] == ("EUR1" if "EUR1" in name else "EUR2"):
                    typ += 1
            else:
                conf[got] = conf.get(got, 0) + 1
        ms = (time.time() - t0) / max(1, len(imgs)) * 1000
        print(f"| {name} | {len(imgs)} | {want} | {ok}/{len(imgs)} | {conf or '-'} | {typ if want == 'COIN' else '-'} | {ms:.0f} |")


if __name__ == "__main__":
    main()
