"""L2 sidewall OCR. Returns raw text lines + scores + boxes; Go's L1 grammar picks the answer.

Response shape (mirrored by internal/infer/client.go OCRResponse):
    {"lines": [{"text": "205/55R16 91V", "score": 0.83, "variant": "clahe", "image": "a.jpg",
                "box": [[x,y],[x,y],[x,y],[x,y]]}],          # pixels of the UPRIGHT original image
     "timings_ms": {"total": 412.0, "a.jpg": 410.2}, "warnings": []}

Option C role: cross-check for the VLM (its boxes also drive the Go zoom crops)
and the sole reader when offline. RapidOCR = PP-OCR models on ONNX Runtime, CPU.
Variants: env RODI_OCR_VARIANTS (default "flat,clahe,inv"; add "sobel" for very flat rubber).
"""

from __future__ import annotations

import os
import time
from typing import Any

from . import preprocess

MODEL = "rapidocr-ppocr-onnx"
_ENGINE: Any = None


def _engine() -> Any:
    global _ENGINE
    if _ENGINE is None:
        try:
            from rapidocr import RapidOCR  # type: ignore
        except ImportError as e:  # worker installed without the ocr extra
            raise NotImplementedError("install the worker with `uv sync --extra ocr`") from e
        _ENGINE = RapidOCR()
    return _ENGINE


def _variants() -> tuple[str, ...]:
    v = os.environ.get("RODI_OCR_VARIANTS")
    return tuple(x.strip() for x in v.split(",") if x.strip()) if v else preprocess.DEFAULT_VARIANTS


def read_sidewall(images: list[tuple[str, bytes]]) -> dict[str, Any]:
    eng = _engine()
    t0 = time.perf_counter()
    lines: list[dict[str, Any]] = []
    warnings: list[str] = []
    timings: dict[str, float] = {}
    for name, data in images:
        ti = time.perf_counter()
        try:
            img = preprocess.decode_upright(data)
        except Exception as e:  # noqa: BLE001 - report, keep going with other images
            warnings.append(f"DECODE_FAILED:{name}:{type(e).__name__}")
            continue
        small, s = preprocess.downscale(img)
        for vname, vimg in preprocess.variants(small, _variants()).items():
            out = eng(vimg)
            txts = out.txts or ()
            scores = out.scores or ()
            boxes = out.boxes if out.boxes is not None else []
            for txt, sc, box in zip(txts, scores, boxes):
                if not txt or not txt.strip():
                    continue
                lines.append({
                    "text": str(txt),
                    "score": round(float(sc), 4),
                    "variant": vname,
                    "image": name,
                    "box": [[round(float(x) / s, 1), round(float(y) / s, 1)] for x, y in box],
                })
        timings[name] = round((time.perf_counter() - ti) * 1000, 1)
    if not lines:
        warnings.append("OCR_NO_TEXT")
    timings["total"] = round((time.perf_counter() - t0) * 1000, 1)
    return {"lines": lines, "timings_ms": timings, "warnings": warnings}
