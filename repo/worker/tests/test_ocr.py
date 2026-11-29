"""L2 worker tests: option A ensemble (variants, affine round trip, tiles, flatten), option B geometry
(wheel ellipse, unwrap), option C EXIF-upright decode, and real RapidOCR reads on both paths."""

import io
import math
import os
import random
import sys

import cv2
import numpy as np
import pytest
from PIL import Image

from rodi_worker import preprocess as P

sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "tools"))
from synth_wheel import render  # noqa: E402


def _embossed(text: str = "205/55 R16 91V") -> np.ndarray:
    m8 = np.zeros((160, 900), np.uint8)
    cv2.putText(m8, text, (20, 110), cv2.FONT_HERSHEY_DUPLEX, 2.2, 255, 7)
    h = cv2.GaussianBlur(m8.astype(np.float32) / 255.0, (0, 0), 1.5) * 4
    gy, gx = np.gradient(h)
    shade = np.clip(0.5 - 0.6 * gx - 0.3 * gy, 0, 1)
    return cv2.cvtColor((35 + 60 * shade).astype(np.uint8), cv2.COLOR_GRAY2BGR)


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


# ----------------------------------------------------------------------------- option A ensemble


def test_variants_and_box_roundtrip() -> None:
    vs = P.make_variants(_embossed(), ("flat", "emboss", "inv", "tophat", "gray"), (-4.0, 0.0, 4.0))
    assert len(vs) == 15 and {v.kind for v in vs} == {"flat", "emboss", "inv", "tophat", "gray"}
    p = np.array([[100.0, 50.0], [800.0, 50.0], [800.0, 120.0], [100.0, 120.0]])
    for v in vs:
        assert v.img.dtype == np.uint8 and v.img.ndim == 2
        fwd = np.hstack([p, np.ones((4, 1))]) @ v.M.T
        assert np.abs(np.array(P.unmap_box(fwd, v.M)) - p).max() < 0.2


def test_tiles_map_back() -> None:
    img = _embossed()
    ts = P.make_tiles(P.make_variants(img, ("flat", "inv", "emboss"), (-4.0, 0.0)))
    assert len(ts) == 6 and all("#t" in t.name and t.angle == 0 for t in ts)
    t = ts[2]  # right-most flat tile
    back = np.array(P.unmap_box(np.array([[10.0, 20.0], [30.0, 20.0], [30.0, 40.0], [10.0, 40.0]]), t.M))
    x0 = img.shape[1] - img.shape[1] // 2
    assert abs(back[0, 0] - (10 + x0)) <= 1 and abs(back[0, 1] - 20) < 0.01


def test_flatten_boosts_local_contrast() -> None:
    g = cv2.cvtColor(_embossed(), cv2.COLOR_BGR2GRAY)
    g2 = (g * np.linspace(0.4, 1.0, g.shape[1])[None, :]).astype(np.uint8)  # flash falloff
    assert P.flatten(g2).std() > g2.std()


# ----------------------------------------------------------------------------- option C decode


def test_exif_upright() -> None:
    up = P.decode_upright(_jpeg(_embossed(), orientation=6))
    assert up.shape[:2] == (900, 160)  # rotated to portrait like Go's vlm.LoadImage
    with pytest.raises(ValueError):
        P.decode_upright(b"not an image")


# ----------------------------------------------------------------------------- option B geometry


def _iou(shape, e1, e2):
    m1 = np.zeros(shape, np.uint8)
    m2 = np.zeros(shape, np.uint8)
    cv2.ellipse(m1, ((e1[0], e1[1]), (2 * e1[2], 2 * e1[3]), e1[4]), 1, -1)
    cv2.ellipse(m2, ((e2[0], e2[1]), (2 * e2[2], 2 * e2[3]), e2[4]), 1, -1)
    return (m1 & m2).sum() / (m1 | m2).sum()


def test_find_wheel_tilted() -> None:
    img, _, g = render(random.Random(3), out_w=800, out_h=600, squash=0.7, rot_deg=10)
    wh = P.find_wheel(img)
    assert wh is not None and wh.score > 0.6
    iou = _iou(img.shape[:2], (g["cx"], g["cy"], g["a_x"], g["b_y"], g["angle_deg"]), (wh.cx, wh.cy, wh.a, wh.b, wh.phi_deg))
    assert iou > 0.9, iou
    assert wh.s_tyre is not None and abs(wh.s_tyre - g["s_tyre"]) < 0.08


def test_unwrap_straightens_circle() -> None:
    img = np.full((600, 800), 40, np.uint8)
    wh = P.Wheel(400, 300, 200, 140, 30.0, 1.6, 1, 1, 0, 1, "test")
    t = np.linspace(0, 2 * math.pi, 2000)
    x, y = P._ellipse_points(wh.cx, wh.cy, wh.a, wh.b, math.radians(wh.phi_deg), 1.3, t)
    for xi, yi in zip(x, y):
        cv2.circle(img, (int(round(xi)), int(round(yi))), 1, 255, -1)
    st = P.unwrap_annulus(img, wh, s_in=1.0, s_out=1.6)
    rows = np.argmax(st.img, axis=0)
    expected = (1.6 - 1.3) / (1.6 - 1.0) * (st.img.shape[0] - 1)
    assert np.median(np.abs(rows - expected)) <= 2.0 and st.valid_cols.all()


def test_no_wheel_on_flat_image_or_closeup() -> None:
    assert P.find_wheel(np.full((480, 640, 3), 128, np.uint8)) is None
    wh = P.find_wheel(_embossed())  # a straight close-up must not trigger the unwrap path
    assert wh is None or wh.score < 0.6


# ----------------------------------------------------------------------------- real OCR, both paths


def test_ocr_closeup_reads_and_maps_boxes(monkeypatch) -> None:
    pytest.importorskip("rapidocr")
    monkeypatch.setenv("RODI_OCR_VARIANTS", "flat")
    monkeypatch.setenv("RODI_OCR_ROTATIONS", "0")
    monkeypatch.setattr(P, "MAX_SIDE", 500)  # force a downscale; boxes must map back
    from rodi_worker import ocr

    big = cv2.resize(_embossed(), None, fx=2, fy=2)
    out = ocr.read_sidewall([("a.jpg", _jpeg(big))])
    texts = " ".join(line["text"] for line in out["lines"]).replace(" ", "")
    assert "205/55" in texts
    assert all(line["variant"].startswith("flat@0") for line in out["lines"])
    assert max(p[0] for ln in out["lines"] for p in ln["box"]) > 1000, "boxes in original (1800 px) coordinates"
    assert out["geometry"][0]["used"] is False and out["timings_ms"]["total"] > 0


def test_ocr_whole_wheel_unwraps(monkeypatch) -> None:
    pytest.importorskip("rapidocr")
    monkeypatch.setenv("RODI_L2_UNWRAP_VARIANTS", "flat")
    monkeypatch.setenv("RODI_L2_WHEEL_DIRECT", "flat@0")  # keep the test fast
    from rodi_worker import ocr

    img, labels, _ = render(random.Random(7), out_w=1600, out_h=1200, squash=1.0, rot_deg=0)
    out = ocr.read_sidewall([("w.jpg", _jpeg(img))])
    assert out["geometry"][0]["used"] is True
    unwrap = [ln for ln in out["lines"] if ln["variant"].startswith("unwrap:")]
    direct = {ln["variant"] for ln in out["lines"] if not ln["variant"].startswith("unwrap:")}
    assert unwrap, "the strip must produce lines"
    assert direct <= {"flat@0", "flat@0+row"}, direct  # RODI_L2_WHEEL_DIRECT honoured on wheel photos
    strip_text = "".join(ln["text"] for ln in unwrap).replace(" ", "")
    assert labels["size"].replace(" ", "")[:6] in strip_text, (labels, strip_text)


def test_ocr_plate_one_fast_pass() -> None:
    pytest.importorskip("rapidocr")
    from rodi_worker import ocr

    img = np.full((600, 1200, 3), 110, np.uint8)
    cv2.rectangle(img, (150, 220), (1050, 380), (255, 255, 255), -1)
    cv2.putText(img, "6494 MGP", (220, 345), cv2.FONT_HERSHEY_DUPLEX, 3.6, (0, 0, 0), 9)
    out = ocr.read_plate([("p.jpg", _jpeg(img))])
    texts = " ".join(line["text"] for line in out["lines"]).replace(" ", "")
    assert "6494MGP" in texts, out["lines"]
    assert {line["variant"].split("+")[0] for line in out["lines"]} == {"gray@0"}
    assert "geometry" not in out and out["timings_ms"]["total"] > 0
