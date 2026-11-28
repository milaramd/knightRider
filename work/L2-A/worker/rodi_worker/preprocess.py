"""L2 option A: classical preprocessing ensemble for embossed black-on-black sidewall text.

Pipeline (per input photo):
    gray -> downscale (long side <= MAX_SIDE) -> flatten (divide by Gaussian blur, sigma ~25)
         -> CLAHE -> {flat, emboss, inv, tophat} x {-4deg, 0deg, +4deg}

Why each variant exists:
    flat    illumination-flattened + CLAHE. Raking light makes raised letters show as a
            bright edge on one side and a shadow on the other; flattening removes the
            large-scale light falloff so CLAHE can stretch the local contrast.
    emboss  Sobel gradient magnitude, inverted (dark strokes on light). Turns "edge pairs"
            of embossed glyphs into stroke-like outlines; survives when the letter face and
            the background have the same albedo (true black-on-black).
    inv     inverted flat. PP-OCR det/rec were trained mostly on dark-on-light text; a
            bright letter face on dark rubber reads better inverted.
    tophat  white top-hat + black-hat difference: keeps thin structures of glyph size,
            removes rubber texture and slow shading.
    gray    the raw grayscale (no preprocessing). Kept in the default set: on the synthetic
            bench it was the best single variant for the size string; drop it via env if
            the venue bench says otherwise.

Rotations cover the receptionist's hand tilt and the local slope of curved sidewall text.
Every variant returns the 2x3 affine that maps original-image pixels to variant pixels, so
OCR boxes can be mapped back to the uploaded photo.
"""

from __future__ import annotations

import os
from dataclasses import dataclass

import cv2
import numpy as np

MAX_SIDE = int(os.environ.get("RODI_OCR_MAX_SIDE", "1600"))
DEFAULT_KINDS = ("gray", "flat", "emboss", "inv", "tophat")  # gray kept: best single variant for size on the synthetic bench
DEFAULT_ROTATIONS = (-4.0, 0.0, 4.0)
ALL_KINDS = ("gray", "flat", "emboss", "inv", "tophat")


@dataclass
class Variant:
    name: str  # e.g. "flat@-4"
    kind: str
    angle: float
    img: np.ndarray  # uint8 gray
    M: np.ndarray  # 2x3 affine: original px -> variant px


def kinds_from_env() -> tuple[str, ...]:
    raw = os.environ.get("RODI_OCR_VARIANTS", "")
    if not raw:
        return DEFAULT_KINDS
    ks = tuple(k.strip() for k in raw.split(",") if k.strip())
    bad = [k for k in ks if k not in ALL_KINDS]
    if bad:
        raise ValueError(f"unknown RODI_OCR_VARIANTS {bad}; allowed {ALL_KINDS}")
    return ks


def rotations_from_env() -> tuple[float, ...]:
    raw = os.environ.get("RODI_OCR_ROTATIONS", "")
    if not raw:
        return DEFAULT_ROTATIONS
    return tuple(float(a) for a in raw.split(",") if a.strip())


def decode(data: bytes) -> np.ndarray:
    arr = np.frombuffer(data, np.uint8)
    img = cv2.imdecode(arr, cv2.IMREAD_COLOR)
    if img is None:
        raise ValueError("not a decodable image")
    return img


def to_gray_scaled(img: np.ndarray) -> tuple[np.ndarray, float]:
    g = cv2.cvtColor(img, cv2.COLOR_BGR2GRAY) if img.ndim == 3 else img
    h, w = g.shape[:2]
    s = min(1.0, MAX_SIDE / max(h, w))
    if s < 1.0:
        g = cv2.resize(g, (round(w * s), round(h * s)), interpolation=cv2.INTER_AREA)
    return g, s


def flatten(gray: np.ndarray, sigma: float | None = None) -> np.ndarray:
    """Divide by a heavy Gaussian blur (illumination estimate) and CLAHE the result."""
    h, w = gray.shape[:2]
    if sigma is None:  # ~25 px at 1000 px long side; scale with image size
        sigma = max(8.0, 25.0 * max(h, w) / 1000.0)
    f = gray.astype(np.float32) + 1.0
    bg = cv2.GaussianBlur(f, (0, 0), sigma)
    ratio = f / bg
    lo, hi = np.percentile(ratio, (0.5, 99.5))
    norm = np.clip((ratio - lo) / max(hi - lo, 1e-6) * 255.0, 0, 255).astype(np.uint8)
    tiles = max(4, round(max(h, w) / 200))
    clahe = cv2.createCLAHE(clipLimit=3.0, tileGridSize=(tiles, tiles))
    return clahe.apply(norm)


def emboss_map(flat: np.ndarray) -> np.ndarray:
    sm = cv2.GaussianBlur(flat, (0, 0), 1.2)
    gx = cv2.Sobel(sm, cv2.CV_32F, 1, 0, ksize=3)
    gy = cv2.Sobel(sm, cv2.CV_32F, 0, 1, ksize=3)
    mag = cv2.magnitude(gx, gy)
    hi = float(np.percentile(mag, 99.0)) or 1.0
    m = np.clip(mag / hi * 255.0, 0, 255).astype(np.uint8)
    return 255 - m  # dark outline strokes on a light page


def tophat_map(flat: np.ndarray) -> np.ndarray:
    h, w = flat.shape[:2]
    k = max(9, (max(h, w) // 60) | 1)  # ~stroke-to-glyph scale
    se = cv2.getStructuringElement(cv2.MORPH_ELLIPSE, (k, k))
    th = cv2.morphologyEx(flat, cv2.MORPH_TOPHAT, se).astype(np.int16)
    bh = cv2.morphologyEx(flat, cv2.MORPH_BLACKHAT, se).astype(np.int16)
    d = th - bh
    lo, hi = np.percentile(d, (1, 99))
    out = np.clip((d - lo) / max(hi - lo, 1) * 255.0, 0, 255).astype(np.uint8)
    return 255 - out


def rotate(img: np.ndarray, angle: float) -> tuple[np.ndarray, np.ndarray]:
    """Rotate about the centre, expanding the canvas so nothing is cropped."""
    h, w = img.shape[:2]
    M = cv2.getRotationMatrix2D((w / 2.0, h / 2.0), angle, 1.0)
    if angle == 0:
        return img, M
    c, s = abs(M[0, 0]), abs(M[0, 1])
    nw, nh = int(h * s + w * c), int(h * c + w * s)
    M[0, 2] += nw / 2.0 - w / 2.0
    M[1, 2] += nh / 2.0 - h / 2.0
    border = int(np.median(img))
    out = cv2.warpAffine(img, M, (nw, nh), flags=cv2.INTER_LINEAR, borderValue=border)
    return out, M


def make_variants(
    img: np.ndarray,
    kinds: tuple[str, ...] | None = None,
    rotations: tuple[float, ...] | None = None,
) -> list[Variant]:
    kinds = kinds or kinds_from_env()
    rotations = rotations if rotations is not None else rotations_from_env()
    gray, s = to_gray_scaled(img)
    flat = flatten(gray)
    base: dict[str, np.ndarray] = {}
    for k in kinds:
        if k == "gray":
            base[k] = gray
        elif k == "flat":
            base[k] = flat
        elif k == "inv":
            base[k] = 255 - flat
        elif k == "emboss":
            base[k] = emboss_map(flat)
        elif k == "tophat":
            base[k] = tophat_map(flat)
    S = np.array([[s, 0, 0], [0, s, 0], [0, 0, 1]], np.float64)
    out: list[Variant] = []
    for k, b in base.items():
        for a in rotations:
            r, M = rotate(b, a)
            full = np.vstack([M, [0, 0, 1]]) @ S
            out.append(Variant(name=f"{k}@{a:g}", kind=k, angle=a, img=r, M=full[:2]))
    return out


TILE_KINDS = tuple(k for k in os.environ.get("RODI_OCR_TILE_KINDS", "flat,inv").split(",") if k)


def make_tiles(variants: list[Variant], n: int = 3) -> list[Variant]:
    """Overlapping half-width tiles of the 0-deg variants of TILE_KINDS.

    Sidewall text is curved; on a long line (the DOT line) PP-OCR det either misses the
    arc or returns garbage. Each half-width tile is locally almost straight, and the DOT
    date code (always the last group) lands whole in the right-most tile. Measured on the
    synthetic set this is what recovers the DOT on curved lines (see docs/03-levels/L2/A.md).
    Only applied to wide images (w > 2h); a tight crop of the date oval needs no tiling.
    """
    out: list[Variant] = []
    for v in variants:
        if v.angle != 0 or v.kind not in TILE_KINDS:
            continue
        h, w = v.img.shape[:2]
        if w <= 2 * h:
            continue
        tw = w // 2
        for i in range(n):
            x0 = int(i * (w - tw) / max(n - 1, 1))
            T = np.array([[1, 0, -x0], [0, 1, 0], [0, 0, 1]], np.float64)
            M = (T @ np.vstack([v.M, [0, 0, 1]]))[:2]
            out.append(Variant(name=f"{v.name}#t{i}", kind=v.kind, angle=v.angle,
                               img=np.ascontiguousarray(v.img[:, x0:x0 + tw]), M=M))
    return out


def unmap_box(box: np.ndarray | list, M: np.ndarray) -> list[list[float]]:
    """Map 4 variant-space points back to original-image pixels."""
    Mi = cv2.invertAffineTransform(M.astype(np.float64))
    pts = np.asarray(box, np.float64).reshape(-1, 2)
    pts = np.hstack([pts, np.ones((len(pts), 1))]) @ Mi.T
    return [[round(float(x), 1), round(float(y), 1)] for x, y in pts]
