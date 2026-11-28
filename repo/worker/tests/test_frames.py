"""L5 option C cue extractor (rodi_worker.frames) on synthetic inputs."""

from __future__ import annotations

import cv2
import numpy as np

from rodi_worker import frames


def _plate_image() -> np.ndarray:
    img = np.full((480, 480, 3), 90, np.uint8)
    cv2.randn(img, (90, 90, 90), (25, 25, 25))
    img = cv2.GaussianBlur(img, (9, 9), 0)  # smooth "car body" texture, not sensor noise
    x0, y0, w, h = 140, 300, 200, 44
    cv2.rectangle(img, (x0, y0), (x0 + w, y0 + h), (235, 235, 235), -1)
    cv2.rectangle(img, (x0, y0), (x0 + 16, y0 + h), (160, 60, 20), -1)  # EU blue band (BGR)
    cv2.putText(img, "1234 ABC", (x0 + 22, y0 + 34), cv2.FONT_HERSHEY_SIMPLEX, 1.0, (20, 20, 20), 3)
    return img


def test_detect_plate_finds_synthetic_plate():
    p = frames.detect_plate(_plate_image())
    assert p is not None and p["score"] > 0.4
    cx, cy = p["x"] + p["w"] / 2, p["y"] + p["h"] / 2
    assert 0.35 < cx < 0.65 and 0.6 < cy < 0.75


def test_detect_plate_ignores_plain_texture():
    img = np.zeros((480, 480, 3), np.uint8)
    cv2.randn(img, (120, 120, 120), (40, 40, 40))
    assert frames.detect_plate(img) is None


def test_plate_red_band():
    img = _plate_image()
    hsv = cv2.cvtColor(img, cv2.COLOR_BGR2HSV)
    plate = frames.detect_plate(img)
    assert plate is not None
    assert frames.plate_red(hsv, plate) == 0.0  # "front": no tail lights
    cv2.rectangle(img, (40, 280), (120, 310), (0, 0, 230), -1)  # tail light beside the plate
    hsv = cv2.cvtColor(img, cv2.COLOR_BGR2HSV)
    assert frames.plate_red(hsv, plate) > 3e-4


def test_analyse_flow_sign(tmp_path):
    """Content moving right ⇒ positive flow_dx (clockwise walk convention)."""
    rng = np.random.default_rng(0)
    tex = (rng.random((300, 900)) * 255).astype(np.uint8)
    tex = cv2.GaussianBlur(tex, (5, 5), 0)
    path = str(tmp_path / "pan.avi")
    vw = cv2.VideoWriter(path, cv2.VideoWriter_fourcc(*"MJPG"), 10, (320, 240))
    for i in range(30):
        x = 400 - 6 * i  # window moves left over the texture ⇒ content moves right
        frame = cv2.cvtColor(tex[30:270, x : x + 320], cv2.COLOR_GRAY2BGR)
        vw.write(frame)
    vw.release()
    out = frames.analyse(path, fps=5)
    assert out["width"] == 320 and len(out["samples"]) >= 5
    dx = [s["flow_dx"] for s in out["samples"] if s["flow_dx"] is not None]
    assert dx and np.median(dx) > 0
