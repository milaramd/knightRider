"""Image decoding + contrast variants for embossed black-on-black sidewall text.

Option C keeps this deliberately small (3 variants, no rotations): local OCR
is the cross-check and offline path, the VLM is the primary reader.
"""

from __future__ import annotations

import io
import os

import cv2
import numpy as np
from PIL import Image, ImageOps

# Long edge used for OCR. Boxes are mapped back to the original (upright) pixels.
OCR_MAX_EDGE = int(os.environ.get("RODI_OCR_MAX_EDGE", "1600"))
DEFAULT_VARIANTS = ("flat", "clahe", "inv")


def decode_upright(data: bytes) -> np.ndarray:
    """Bytes -> BGR uint8, EXIF orientation applied (same as Go's vlm.LoadImage),
    so box coordinates agree between worker and Go crops."""
    with Image.open(io.BytesIO(data)) as im:
        im = ImageOps.exif_transpose(im).convert("RGB")
        return cv2.cvtColor(np.asarray(im), cv2.COLOR_RGB2BGR)


def downscale(img: np.ndarray, max_edge: int | None = None) -> tuple[np.ndarray, float]:
    max_edge = max_edge or OCR_MAX_EDGE
    h, w = img.shape[:2]
    s = min(1.0, max_edge / max(h, w))
    if s < 1.0:
        img = cv2.resize(img, (round(w * s), round(h * s)), interpolation=cv2.INTER_AREA)
    return img, s


def flat_field(gray: np.ndarray) -> np.ndarray:
    """Divide by a heavy Gaussian blur: removes the flash/raking-light gradient."""
    sigma = max(gray.shape) / 60.0  # ~25 px at 1600 px
    bg = cv2.GaussianBlur(gray.astype(np.float32), (0, 0), sigma) + 1.0
    out = gray.astype(np.float32) / bg
    return cv2.normalize(out, None, 0, 255, cv2.NORM_MINMAX).astype(np.uint8)


def variants(img: np.ndarray, names: tuple[str, ...] = DEFAULT_VARIANTS) -> dict[str, np.ndarray]:
    gray = cv2.cvtColor(img, cv2.COLOR_BGR2GRAY)
    out: dict[str, np.ndarray] = {}
    clahe = None
    for n in names:
        if n == "flat":
            out[n] = gray
        elif n in ("clahe", "inv"):
            if clahe is None:
                clahe = cv2.createCLAHE(clipLimit=3.0, tileGridSize=(8, 8)).apply(flat_field(gray))
            out[n] = clahe if n == "clahe" else 255 - clahe
        elif n == "sobel":  # emboss edges: helps when the letters have no tone difference at all
            gx = cv2.Sobel(gray, cv2.CV_32F, 1, 0, ksize=3)
            gy = cv2.Sobel(gray, cv2.CV_32F, 0, 1, ksize=3)
            mag = cv2.magnitude(gx, gy)
            out[n] = cv2.normalize(mag, None, 0, 255, cv2.NORM_MINMAX).astype(np.uint8)
    return out
