"""L2 sidewall OCR. Returns raw text lines + scores; Go's L1 grammar picks the answer.

Response shape:
    {"lines": [{"text": "205/55R16 91V", "score": 0.83, "variant": "clahe", "image": "a.jpg",
                "box": [[x,y],[x,y],[x,y],[x,y]]}],
     "timings_ms": {"total": 412.0}, "warnings": []}
"""

from __future__ import annotations

from typing import Any

MODEL = "stub"


def read_sidewall(images: list[tuple[str, bytes]]) -> dict[str, Any]:
    # L2 work package: preprocessing variants (flatten/CLAHE/Sobel/top-hat, rotations,
    # optional polar unwrap) -> RapidOCR (PP-OCR ONNX) per variant -> lines.
    raise NotImplementedError("see docs/02-unified/LEVEL-BRIEFS.md#l2")
