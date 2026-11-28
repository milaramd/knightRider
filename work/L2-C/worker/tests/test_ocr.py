import io

import cv2
import numpy as np
import pytest
from PIL import Image

from rodi_worker import preprocess

rapidocr = pytest.importorskip("rapidocr")


def _jpeg(img: np.ndarray, orientation: int | None = None) -> bytes:
    pil = Image.fromarray(cv2.cvtColor(img, cv2.COLOR_BGR2RGB))
    buf = io.BytesIO()
    if orientation:
        exif = Image.Exif()
        exif[0x0112] = orientation
        pil.save(buf, "JPEG", quality=92, exif=exif)
    else:
        pil.save(buf, "JPEG", quality=92)
    return buf.getvalue()


def _sidewall() -> np.ndarray:
    img = np.full((160, 700, 3), 38, np.uint8)
    cv2.putText(img, "205/55 R16 91V", (20, 100), cv2.FONT_HERSHEY_SIMPLEX, 2.0, (95, 95, 95), 5)
    return img


def test_exif_upright_and_variants() -> None:
    up = preprocess.decode_upright(_jpeg(_sidewall(), orientation=6))
    assert up.shape[:2] == (700, 160)  # rotated to portrait like Go's vlm.LoadImage
    v = preprocess.variants(_sidewall(), ("flat", "clahe", "inv", "sobel"))
    assert set(v) == {"flat", "clahe", "inv", "sobel"} and all(x.ndim == 2 for x in v.values())


def test_read_sidewall_lines_and_boxes_in_original_pixels(monkeypatch: pytest.MonkeyPatch) -> None:
    from rodi_worker import ocr

    monkeypatch.setattr(preprocess, "OCR_MAX_EDGE", 350)  # force a downscale; boxes must map back
    big = cv2.resize(_sidewall(), None, fx=2, fy=2)
    out = ocr.read_sidewall([("a.jpg", _jpeg(big))])
    texts = [ln["text"].replace(" ", "") for ln in out["lines"]]
    assert any("205/55R16" in t for t in texts), texts
    xs = [p[0] for ln in out["lines"] for p in ln["box"]]
    assert max(xs) > 700, "boxes must be in original (1400 px wide) coordinates"
    assert {ln["variant"] for ln in out["lines"]} <= {"flat", "clahe", "inv"}
    assert out["timings_ms"]["total"] > 0
