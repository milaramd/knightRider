"""L2 sidewall OCR (option A). Returns raw text lines + scores; Go's L1 grammar picks the answer.

Response shape:
    {"lines": [{"text": "205/55R16 91V", "score": 0.83, "variant": "flat@-4", "image": "a.jpg",
                "box": [[x,y],[x,y],[x,y],[x,y]]}],
     "timings_ms": {"total": 412.0, ...}, "warnings": []}

For every image: preprocess.make_variants() -> RapidOCR (PP-OCR det+cls+rec on ONNX Runtime)
on every variant. Besides each detected box we also emit one "row" line per variant that
joins boxes on the same text row left-to-right (`variant` gets a "+row" suffix), because
PP-OCR det often splits "205/55 R16 91V" into three boxes. Boxes are mapped back to the
original image's pixel space. No voting, no grammar, no business logic here.

Env:
    RODI_OCR_VARIANTS   comma list of gray,flat,emboss,inv,tophat (default: all five)
    RODI_OCR_ROTATIONS  comma list of degrees (default -4,0,4)
    RODI_OCR_MIN_SCORE  rec score floor passed to RapidOCR (default 0.3)
    RODI_OCR_TILES=0    disable the 3 overlapping half-width tiles (default on, flat/inv @0 only)
    RODI_OCR_TILE_KINDS comma list of kinds to tile (default flat,inv)
    RODI_OCR_CUDA=1     use onnxruntime CUDA EP (needs onnxruntime-gpu; optional)
"""

from __future__ import annotations

import os
import threading
import time
from typing import Any

import numpy as np

from . import preprocess

MODEL = "rapidocr (PP-OCR onnx, not loaded)"
_engine = None
_lock = threading.Lock()


def _get_engine():
    global _engine, MODEL
    with _lock:
        if _engine is None:
            from rapidocr import RapidOCR  # ocr extra

            params: dict[str, Any] = {
                "Global.log_level": "error",
                "Global.text_score": float(os.environ.get("RODI_OCR_MIN_SCORE", "0.3")),
            }
            if os.environ.get("RODI_OCR_CUDA") == "1":
                params["EngineConfig.onnxruntime.use_cuda"] = True
            _engine = RapidOCR(params=params)
            try:
                from rapidocr import __version__ as v  # type: ignore
            except Exception:  # pragma: no cover
                v = "?"
            dev = "cuda" if os.environ.get("RODI_OCR_CUDA") == "1" else "cpu"
            MODEL = f"rapidocr-{v} PP-OCR onnx {dev}; variants={','.join(preprocess.kinds_from_env())}"
        return _engine


def _rows(boxes: np.ndarray, txts, scores) -> list[tuple[str, float, np.ndarray]]:
    """Group detected boxes into text rows (vertical-overlap clustering), join left-to-right."""
    items = []
    for b, t, s in zip(boxes, txts, scores):
        b = np.asarray(b, np.float64).reshape(4, 2)
        y0, y1 = b[:, 1].min(), b[:, 1].max()
        items.append((b[:, 0].min(), y0, y1, t, float(s), b))
    items.sort(key=lambda it: (it[1] + it[2]) / 2)
    rows: list[list[tuple]] = []
    for it in items:
        for row in rows:
            ry0 = np.mean([r[1] for r in row])
            ry1 = np.mean([r[2] for r in row])
            ov = min(ry1, it[2]) - max(ry0, it[1])
            if ov > 0.5 * min(ry1 - ry0, it[2] - it[1]):
                row.append(it)
                break
        else:
            rows.append([it])
    out = []
    for row in rows:
        if len(row) < 2:
            continue
        row.sort(key=lambda r: r[0])
        text = " ".join(r[3] for r in row)
        w = np.array([max(len(r[3]), 1) for r in row], np.float64)
        score = float(np.dot(w, [r[4] for r in row]) / w.sum())
        pts = np.vstack([r[5] for r in row])
        x0, y0 = pts.min(axis=0)
        x1, y1 = pts.max(axis=0)
        out.append((text, score, np.array([[x0, y0], [x1, y0], [x1, y1], [x0, y1]])))
    return out


def ocr_variant(engine, v: preprocess.Variant, image_name: str) -> list[dict[str, Any]]:
    res = engine(v.img)
    if res is None or res.txts is None or len(res.txts) == 0:
        return []
    lines = []
    for b, t, s in zip(res.boxes, res.txts, res.scores):
        lines.append(
            {"text": t, "score": round(float(s), 4), "variant": v.name, "image": image_name,
             "box": preprocess.unmap_box(b, v.M)}
        )
    for t, s, b in _rows(res.boxes, res.txts, res.scores):
        lines.append(
            {"text": t, "score": round(s, 4), "variant": v.name + "+row", "image": image_name,
             "box": preprocess.unmap_box(b, v.M)}
        )
    return lines


def read_sidewall(images: list[tuple[str, bytes]]) -> dict[str, Any]:
    t0 = time.perf_counter()
    engine = _get_engine()
    timings: dict[str, float] = {"load": round((time.perf_counter() - t0) * 1000, 1)}
    lines: list[dict[str, Any]] = []
    warnings: list[str] = []
    t_pre = t_ocr = 0.0
    for name, data in images:
        try:
            img = preprocess.decode(data)
        except ValueError:
            warnings.append(f"UNDECODABLE_IMAGE:{name}")
            continue
        h, w = img.shape[:2]
        if max(h, w) < 300:
            warnings.append(f"LOW_RESOLUTION:{name}")
        a = time.perf_counter()
        variants = preprocess.make_variants(img)
        if os.environ.get("RODI_OCR_TILES", "1") == "1":
            variants += preprocess.make_tiles(variants)
        b = time.perf_counter()
        for v in variants:
            lines.extend(ocr_variant(engine, v, name))
        c = time.perf_counter()
        t_pre += b - a
        t_ocr += c - b
    if not lines:
        warnings.append("NO_TEXT_DETECTED")
    timings.update(
        preprocess=round(t_pre * 1000, 1),
        ocr=round(t_ocr * 1000, 1),
        total=round((time.perf_counter() - t0) * 1000, 1),
    )
    return {"lines": lines, "timings_ms": timings, "warnings": warnings}
