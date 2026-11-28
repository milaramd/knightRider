"""L2-B geometry unit tests on a synthetic tilted wheel (no OCR models needed)."""

import math
import os
import random
import sys

import cv2
import numpy as np

sys.path.insert(0, os.path.dirname(__file__))
from synth_sidewall import render  # noqa: E402

from rodi_worker import preprocess as P  # noqa: E402


def _iou(shape, e1, e2):
    m1 = np.zeros(shape, np.uint8)
    m2 = np.zeros(shape, np.uint8)
    cv2.ellipse(m1, ((e1[0], e1[1]), (2 * e1[2], 2 * e1[3]), e1[4]), 1, -1)
    cv2.ellipse(m2, ((e2[0], e2[1]), (2 * e2[2], 2 * e2[3]), e2[4]), 1, -1)
    return (m1 & m2).sum() / (m1 | m2).sum()


def test_find_wheel_tilted():
    img, _, g = render(random.Random(3), out_w=800, out_h=600, squash=0.7, rot_deg=10)
    wh = P.find_wheel(img)
    assert wh is not None and wh.score > 0.6
    iou = _iou(img.shape[:2], (g["cx"], g["cy"], g["a_x"], g["b_y"], g["angle_deg"]),
               (wh.cx, wh.cy, wh.a, wh.b, wh.phi_deg))
    assert iou > 0.9, iou
    assert wh.s_tyre is not None and abs(wh.s_tyre - g["s_tyre"]) < 0.08


def test_unwrap_straightens_circle():
    # a circle at s=1.3 must become a horizontal line in the strip
    img = np.full((600, 800), 40, np.uint8)
    wh = P.Wheel(400, 300, 200, 140, 30.0, 1.6, 1, 1, 0, 1, "test")
    t = np.linspace(0, 2 * math.pi, 2000)
    x, y = P._ellipse_points(wh.cx, wh.cy, wh.a, wh.b, math.radians(wh.phi_deg), 1.3, t)
    for xi, yi in zip(x, y):
        cv2.circle(img, (int(round(xi)), int(round(yi))), 1, 255, -1)
    st = P.unwrap_annulus(img, wh, s_in=1.0, s_out=1.6)
    rows = np.argmax(st.img, axis=0)
    expected = (1.6 - 1.3) / (1.6 - 1.0) * (st.img.shape[0] - 1)
    assert np.median(np.abs(rows - expected)) <= 2.0
    assert st.valid_cols.all()


def test_no_wheel_on_flat_image():
    img = np.full((480, 640, 3), 128, np.uint8)
    assert P.find_wheel(img) is None
