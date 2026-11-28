"""L3 option C + router tests (synthetic, CPU, ~20 s)."""
from __future__ import annotations

import json

import cv2
import numpy as np
import pytest
from fastapi.testclient import TestClient

from rodi_worker import synth_tread as st
from rodi_worker import tread_noref as nr
from rodi_worker import tread_router as tr
from rodi_worker.main import app


@pytest.fixture(scope="module")
def scene():
    return st.scene(3.0, 2000, w=480, h=360)  # fixed seed; 9/10 seeds 2000-2009 land within 0.2 mm


def _png(img: np.ndarray) -> bytes:
    return cv2.imencode(".png", img)[1].tobytes()


def test_twi_ratio_on_ideal_depth(scene):
    disp = st.depth_net_proxy(scene["zdepth"], scene["valid"], np.random.default_rng(0), blur_px=0)
    e = nr.twi_ratio_from_disparity(disp, scene["valid"])
    assert e.mm is not None, e.warnings
    assert abs(e.mm - 3.0) < 1.0
    assert e.confidence <= nr.CONF_CAP


def test_affine_invariance(scene):
    d1 = st.depth_net_proxy(scene["zdepth"], scene["valid"], np.random.default_rng(0), blur_px=0)
    e1 = nr.twi_ratio_from_disparity(d1, scene["valid"])
    e2 = nr.twi_ratio_from_disparity(7.3 * d1 - 2.0, scene["valid"])
    assert e1.mm is not None and e2.mm is not None and abs(e1.mm - e2.mm) < 0.05


def test_no_twi_returns_null():
    flat = np.random.default_rng(1).normal(0, 1e-4, (240, 320)).astype(np.float32) + 1.0
    e = nr.twi_ratio_from_disparity(flat)
    assert e.mm is None and e.warnings


def test_router_classes(scene):
    rng = np.random.default_rng(2)
    base = (cv2.cvtColor(scene["gray"], cv2.COLOR_GRAY2BGR) * 0.4).astype(np.uint8)
    assert tr.detect_reference(base)["reference"] == "NONE"
    d = cv2.aruco.getPredefinedDictionary(cv2.aruco.DICT_4X4_50)
    card = base.copy()
    card[20:220, 20:220] = 255  # printed card: white margin around the marker
    card[60:180, 60:180] = cv2.cvtColor(cv2.aruco.generateImageMarker(d, 3, 120), cv2.COLOR_GRAY2BGR)
    det = tr.detect_reference(card)
    assert det["reference"] == "ARUCO" and det["aruco"]["ids"] == [3]
    coin = base.copy()
    cv2.circle(coin, (240, 180), 50, (40, 150, 185), -1)  # gold ring (BGR)
    cv2.circle(coin, (240, 180), 36, (175, 178, 180), -1)  # silver centre
    cv2.rectangle(coin, (180, 205), (300, 260), (20, 20, 20), -1)  # half pushed into the groove
    det = tr.detect_reference(coin)
    assert det["reference"] == "COIN" and det["coin"]["type"] == "EUR1"


def test_endpoint_without_depth_provider_is_null(scene, monkeypatch):
    nr.set_depth_provider(None)
    monkeypatch.setattr(nr, "_PROVIDER_ERR", "depth provider disabled (test)")
    c = TestClient(app)
    r = c.post("/tread/measure", files=[("images", ("t.png", _png(scene["gray"]), "image/png"))],
               data={"meta": json.dumps({"method": "auto", "zones": [""]})})
    assert r.status_code == 200
    z = r.json()["zones"][0]
    assert z["mm"] is None and z["router"]["reference"] == "NONE"
    assert any("disabled" in w for w in z["warnings"])


def test_endpoint_with_depth_provider_and_aruco_fallback(scene):
    class Fake:
        name = "fake"

        def predict(self, bgr):
            return st.depth_net_proxy(scene["zdepth"], scene["valid"], np.random.default_rng(0), blur_px=0)

    nr.set_depth_provider(Fake())
    try:
        c = TestClient(app)
        img = cv2.cvtColor(scene["gray"], cv2.COLOR_GRAY2BGR)
        r = c.post("/tread/measure", files=[("images", ("t.png", _png(img), "image/png"))],
                   data={"meta": json.dumps({"method": "auto", "debug": True})})
        z = r.json()["zones"][0]
        assert z["mm"] is not None and z["method"] == "noref_twi_depth" and z["confidence"] <= 0.3
        assert z["reference"] == "WEAR_BAR" and z["debug_png_b64"]
        # Marker in frame but no full target (one marker on a blank) -> A returns null -> C, says so.
        d = cv2.aruco.getPredefinedDictionary(cv2.aruco.DICT_4X4_50)
        img2 = img.copy()
        img2[10:110, 10:110] = 255
        img2[20:100, 20:100] = cv2.cvtColor(cv2.aruco.generateImageMarker(d, 0, 80), cv2.COLOR_GRAY2BGR)
        r = c.post("/tread/measure", files=[("images", ("t2.png", _png(img2), "image/png"))], data={"meta": "{}"})
        z = r.json()["zones"][0]
        assert z["router"]["reference"] == "ARUCO"
        assert any("measured with option C" in w for w in z["warnings"]), z["warnings"]
        assert z["method"] == "noref_twi_depth" and z["confidence"] <= 0.3
    finally:
        nr.set_depth_provider(None)
