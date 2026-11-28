"""L2 sidewall OCR, option B (geometry-first). Returns raw text lines + scores; Go's L1 grammar
picks the answer (ARCHITECTURE ruling #4).

Per image:
  1. preprocess.find_wheel()      rim ellipse (+ tyre outer edge) — CPU arcs/edge fit, optional seg
  2. preprocess.unwrap_annulus()  curved sidewall text -> straight, upright strip
  3. enhance + tile mosaic        2 contrast variants x 2 orientations (tops-out / tops-in text)
  4. RapidOCR det+rec             PP-OCR on ONNX Runtime, CPU
  5. "direct" path                the same OCR on the unwarped image (close-ups where no wheel is
                                  visible, i.e. our own capture protocol). Always run; Go votes.

Response shape (contract: internal/infer/client.go):
    {"lines": [{"text": "205/55R16 91V", "score": 0.83, "variant": "unwrap:flat:out#3",
                "image": "a.jpg", "box": [[x,y]x4] (source-image px)}],
     "geometry": [{"image": "a.jpg", "wheel": {...} | null, "strip_px": [w, h]}],
     "timings_ms": {...}, "warnings": [...]}

Lines are emitted in reading order within each (image, variant) so Go can join neighbours
("205/55R16" + "91V") before scoring. Variant suffix "#x" = strip x of the line (order key).
Detections cut by a tile border are dropped and duplicates from overlapping tiles merged.
"""

from __future__ import annotations

import os
import time
from typing import Any

import cv2
import numpy as np

from . import preprocess as P

MODEL = "rapidocr-ppocr-onnx+unwrap"
MIN_WHEEL_SCORE = float(os.environ.get("RODI_L2_MIN_WHEEL_SCORE", "0.6"))
DEBUG_DIR = os.environ.get("RODI_L2_DEBUG_DIR")  # write overlays/strips here when set
VARIANTS = os.environ.get("RODI_L2_VARIANTS", "flat").split(",")  # flat[,inv]
# tiles must overlap by more than the longest string (size+load/speed ~ 1.7 strip heights)
TILE_ASPECT, TILE_OVERLAP = 8.0, 0.5
MODE = os.environ.get("RODI_L2_MODE", "both")  # both | unwrap | direct  (ablation / eval)
# Eval only: geometry.json from tests/synth_sidewall.py -> use ground-truth ellipses ("oracle").
ORACLE = os.environ.get("RODI_L2_ORACLE_GEOMETRY")

_ENGINE = None


def _engine():
    global _ENGINE
    if _ENGINE is None:
        try:
            from rapidocr import RapidOCR  # type: ignore
        except ImportError as e:  # ocr extra not installed
            raise NotImplementedError("install the worker 'ocr' extra: uv sync --extra ocr") from e
        _ENGINE = RapidOCR(params={"Global.text_score": 0.3, "Global.log_level": "warning"})
    return _ENGINE


def _ocr(img: np.ndarray) -> list[tuple[np.ndarray, str, float]]:
    r = _engine()(img, use_cls=False)
    if r is None or r.boxes is None or r.txts is None:
        return []
    return [(np.asarray(b, np.float32), str(t), float(s)) for b, t, s in zip(r.boxes, r.txts, r.scores)]


def _decode(name: str, data: bytes) -> np.ndarray | None:
    arr = np.frombuffer(data, np.uint8)
    img = cv2.imdecode(arr, cv2.IMREAD_COLOR)
    return img


def _reading_order(items):
    return sorted(items, key=lambda it: (round(float(it[0][:, 1].mean()) / 24), float(it[0][:, 0].min())))


def read_strip_lines(gray: np.ndarray, wh: P.Wheel, image: str) -> tuple[list[dict], dict]:
    """Unwrap + OCR one wheel. Returns (lines, geometry_info)."""
    strip = P.unwrap_annulus(gray, wh)
    lines: list[dict] = []
    variants = P.enhance_variants(strip.img, strip.valid_cols)
    for vname, vimg in variants.items():
        if vname not in VARIANTS:
            continue
        for orient in ("out", "in"):
            # "in": text written with tops toward the hub reads right->left upside-down in the strip
            simg = vimg if orient == "out" else cv2.rotate(vimg, cv2.ROTATE_180)
            valid = strip.valid_cols if orient == "out" else strip.valid_cols[::-1]
            mosaic, tiles = P.tiles_mosaic(simg, valid, tile_aspect=TILE_ASPECT, overlap=TILE_OVERLAP)
            if not tiles:
                continue
            res = _ocr(cv2.cvtColor(mosaic, cv2.COLOR_GRAY2BGR))
            sh, sw = strip.img.shape
            dets = []
            for box, txt, sc in res:
                yc = float(box[:, 1].mean())
                ti = max(0, min(len(tiles) - 1, int(yc // (sh + 16))))
                x0, y0, tw = tiles[ti]
                lx0, lx1 = float(box[:, 0].min()), float(box[:, 0].max())
                # cut by a tile border: the overlapping neighbour tile holds the whole text
                if (lx0 < 3 and x0 > 0) or (lx1 > tw - 3 and x0 + tw < simg.shape[1]):
                    continue
                dets.append((x0 + lx0, x0 + lx1, box[:, 0] + x0, box[:, 1] - y0, txt, sc))
            # the same text seen in two overlapping tiles: keep the better read
            dets.sort(key=lambda d: -(d[5] * len(d[4])))
            kept = []
            for d in dets:
                if all(min(d[1], k[1]) - max(d[0], k[0]) < 0.5 * min(d[1] - d[0], k[1] - k[0]) for k in kept):
                    kept.append(d)
            kept.sort(key=lambda d: d[0])  # reading order along the strip
            for gx0, gx1, bx, by, txt, sc in kept:
                if orient == "in":
                    bx, by = sw - 1 - bx, sh - 1 - by
                ix, iy = P.strip_to_image(strip, bx, by)
                lines.append({"text": txt, "score": round(sc, 4), "variant": f"unwrap:{vname}:{orient}#{int(gx0)}",
                              "image": image, "box": np.round(np.stack([ix, iy], 1), 1).tolist()})
    info = {"strip_px": [int(strip.img.shape[1]), int(strip.img.shape[0])], "s_in": strip.s_in, "s_out": round(strip.s_out, 3)}
    if DEBUG_DIR:
        os.makedirs(DEBUG_DIR, exist_ok=True)
        stem = os.path.splitext(os.path.basename(image))[0]
        cv2.imwrite(os.path.join(DEBUG_DIR, f"{stem}_strip.png"), variants["flat"])
    return lines, info


def read_direct_lines(img: np.ndarray, image: str) -> list[dict]:
    """OCR on the unwarped image: the path for close-ups where no wheel ellipse is visible."""
    gray = cv2.cvtColor(img, cv2.COLOR_BGR2GRAY)
    h, w = gray.shape
    k = min(1.0, 1600 / max(h, w))
    if k < 1:
        gray = cv2.resize(gray, (int(w * k), int(h * k)), interpolation=cv2.INTER_AREA)
    flat = cv2.createCLAHE(clipLimit=3.0, tileGridSize=(8, 8)).apply(P.flatten(gray, sigma=max(8.0, min(gray.shape) / 12)))
    out = []
    for box, txt, sc in _reading_order(_ocr(cv2.cvtColor(flat, cv2.COLOR_GRAY2BGR))):
        out.append({"text": txt, "score": round(sc, 4), "variant": "direct:flat", "image": image,
                    "box": np.round(box / k, 1).tolist()})
    return out


def read_sidewall(images: list[tuple[str, bytes]]) -> dict[str, Any]:
    t_all = time.perf_counter()
    lines: list[dict] = []
    geometry: list[dict] = []
    warnings: list[str] = []
    timings = {"geometry": 0.0, "unwrap_ocr": 0.0, "direct_ocr": 0.0}
    for name, data in images:
        img = _decode(name, data)
        if img is None:
            warnings.append(f"{name}: not a decodable image")
            continue
        t0 = time.perf_counter()
        wh = _oracle(name) if ORACLE else (P.find_wheel(img) if MODE != "direct" else None)
        timings["geometry"] += (time.perf_counter() - t0) * 1000
        g: dict[str, Any] = {"image": name, "wheel": wh.to_json() if wh else None, "used": False}
        if wh is not None and wh.score >= MIN_WHEEL_SCORE:
            t0 = time.perf_counter()
            gray = cv2.cvtColor(img, cv2.COLOR_BGR2GRAY)
            ls, info = read_strip_lines(gray, wh, name)
            timings["unwrap_ocr"] += (time.perf_counter() - t0) * 1000
            lines += ls
            g.update(info, used=True)
            if DEBUG_DIR:
                stem = os.path.splitext(os.path.basename(name))[0]
                cv2.imwrite(os.path.join(DEBUG_DIR, f"{stem}_wheel.png"), P.draw_wheel(img, wh))
        else:
            warnings.append(f"{name}: NO_WHEEL_GEOMETRY (score {wh.score if wh else 0:.2f}); direct OCR only")
        geometry.append(g)
        if MODE != "unwrap":
            t0 = time.perf_counter()
            lines += read_direct_lines(img, name)
            timings["direct_ocr"] += (time.perf_counter() - t0) * 1000
        short = min(img.shape[:2])
        if short < 1000:
            warnings.append(f"{name}: LOW_RESOLUTION ({img.shape[1]}x{img.shape[0]}); sidewall text needs >= ~25 px glyphs")
    timings["total"] = (time.perf_counter() - t_all) * 1000
    return {"lines": lines, "geometry": geometry, "timings_ms": {k: round(v, 1) for k, v in timings.items()},
            "warnings": warnings}


def _oracle(name: str) -> P.Wheel | None:
    import json

    stem = os.path.splitext(os.path.basename(name))[0]
    g = json.load(open(ORACLE)).get(stem)
    if g is None:
        return None
    a, b, ang = g["b_y"], g["a_x"], g["angle_deg"] + 90.0  # canonical a = major (vertical before rotation)
    if g["a_x"] > g["b_y"]:
        a, b, ang = g["a_x"], g["b_y"], g["angle_deg"]
    return P.Wheel(g["cx"], g["cy"], a, b, ang % 180, g["s_tyre"], 1, 1, 0, 1, "oracle")
