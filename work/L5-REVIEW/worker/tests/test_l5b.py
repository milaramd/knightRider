"""L5 option B worker tests. Run without weights (CI / build box): the endpoint
must answer 200 with warnings instead of failing, so Go can still run."""

import json
import os

import cv2
import numpy as np
from fastapi.testclient import TestClient

from rodi_worker import damage, embed
from rodi_worker.main import app


def _jpg(color=(40, 80, 200), size=(64, 96)) -> bytes:
    img = np.zeros((size[0], size[1], 3), np.uint8)
    img[:] = color
    cv2.rectangle(img, (10, 10), (40, 40), (255, 255, 255), -1)
    return cv2.imencode(".jpg", img)[1].tobytes()


def test_detect_without_weights(monkeypatch, tmp_path):
    monkeypatch.setenv("RODI_PARTS_WEIGHTS", str(tmp_path / "nope.pt"))
    monkeypatch.setenv("RODI_DAMAGE_WEIGHTS", str(tmp_path / "nope2.pt"))
    damage._cache.clear()
    c = TestClient(app)
    r = c.post("/damage/detect", files=[("frames", ("f1.jpg", _jpg(), "image/jpeg")), ("frames", ("f2.jpg", _jpg(), "image/jpeg"))],
               data={"meta": json.dumps({"frame_t_s": [0, 0.25], "want_parts": True, "track": True})})
    assert r.status_code == 200, r.text
    j = r.json()
    assert j["detections"] == [] and j["parts"] == [] and len(j["warnings"]) == 2
    assert j["models"]["parts"] == "missing"
    damage._cache.clear()


def test_bad_frame_is_400():
    c = TestClient(app)
    r = c.post("/damage/detect", files=[("frames", ("x.jpg", b"not a jpeg", "image/jpeg"))], data={"meta": "{}"})
    assert r.status_code == 400


def test_simplify_poly():
    t = np.linspace(0, 2 * np.pi, 400, endpoint=False)
    circle = np.stack([50 + 40 * np.cos(t), 50 + 40 * np.sin(t)], 1)
    p = damage.simplify_poly(circle, 100, 100, max_pts=32)
    assert 6 <= len(p) <= 32
    assert all(0 <= x <= 1 and 0 <= y <= 1 for x, y in p)
    assert damage.simplify_poly(np.zeros((2, 2)), 10, 10) == []


def test_embed_fallback(monkeypatch):
    monkeypatch.setenv("RODI_DINOV2", "off")
    embed._state.clear()
    c = TestClient(app)
    files = [("images", ("a.jpg", _jpg((40, 80, 200)), "image/jpeg")), ("images", ("b.jpg", _jpg((40, 80, 200)), "image/jpeg")),
             ("images", ("c.jpg", _jpg((200, 30, 30)), "image/jpeg"))]
    r = c.post("/embed", files=files)
    assert r.status_code == 200, r.text
    j = r.json()
    assert j["model"] == "colorhist-fallback" and j["dim"] == 768
    a, b, cc = (np.array(v) for v in j["vectors"])
    assert abs(np.linalg.norm(a) - 1) < 1e-3
    assert a @ b > 0.99 > a @ cc
    embed._state.clear()
