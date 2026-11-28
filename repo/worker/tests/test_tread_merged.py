"""Reviewer tests for the merged L3 worker: router guard on option B, per-image capture
slicing, bake-off order, and option B hardening (no crash, nulls for impossible fits)."""

import os
import sys

import cv2
import numpy as np

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from l3sim.coin_render import Scene, render  # noqa: E402
from rodi_worker import coin, tread  # noqa: E402


def _jpg(img):
    ok, buf = cv2.imencode(".jpg", img, [cv2.IMWRITE_JPEG_QUALITY, 92])
    return buf.tobytes()


def _gold_blob():
    # a gold disc on grey paint: B's own finder would fit it, the router's bimetal test rejects it
    img = np.full((480, 640, 3), 120, np.uint8)
    cv2.circle(img, (320, 240), 90, (40, 170, 210), -1)
    return img


def test_forced_coin_without_router_coin_is_null():
    out = tread.measure([("x_inner.jpg", _jpg(_gold_blob()))], {"method": "eur1_coin", "zones": ["INNER"]})
    z = out["zones"][0]
    assert z["mm"] is None and out["method"] == "none"
    assert any("option B not run" in w for w in z["warnings"]), z["warnings"]


def test_sub_meta_slices_captures_per_image():
    meta = {"method": "auto", "zones": ["INNER", "CENTER"], "captures": [{"gravity_cam": [0, 1, 0]}, {"gravity_cam": [0, 0.9, 0.4]}], "debug": True}
    s = tread._sub_meta(meta, 1, "CENTER")
    assert s["zones"] == ["CENTER"] and s["captures"] == [{"gravity_cam": [0, 0.9, 0.4]}] and s["method"] == "auto"
    assert "captures" not in tread._sub_meta({"zones": []}, 0, "")


def test_order_env(monkeypatch):
    monkeypatch.setenv("RODI_L3_ORDER", "eur1_coin,profile_card")
    assert tread.option_order() == ["B", "A"]
    both = {"aruco": {"ids": [10]}, "coin": {"type": "EUR1"}}
    assert tread.chain_for(both, None) == ["B", "A", "C"]
    assert tread.chain_for(both, "A") == ["A", "B", "C"]
    monkeypatch.delenv("RODI_L3_ORDER")
    assert tread.option_order()[0] == "A"
    # nothing detected: A still probes (its own detector, no false positives), never B
    assert tread.chain_for({"aruco": None, "coin": None}, None) == ["A", "C"]
    assert tread.chain_for({"aruco": None, "coin": None}, "B") == ["A", "C"]


def test_coin_ransac_few_inliers_does_not_crash():
    rng = np.random.default_rng(0)
    pts = rng.uniform(0, 100, (8, 2))  # scattered: < 5 inliers after the RANSAC
    ell, inl = coin._ransac_ellipse(pts, iters=20, thr=0.01)
    assert ell is None and not inl.any()


def test_coin_measure_never_raises_on_noise():
    rng = np.random.default_rng(1)
    for _ in range(5):
        img = rng.integers(0, 255, (240, 320, 3), dtype=np.uint8)
        img[60:180, 100:220] = (30, 160, 200)
        r = coin.measure_image(img, coin.Options())
        assert r.mm is None or 0 <= r.mm <= coin.EUR1_RADIUS_MM


def test_coin_render_through_router():
    s = Scene(depth_mm=3.0, elev_deg=12, lean_gap_mm=0.0, coin_px=260, bg_level=0.3, seed=11)
    img, tr = render(s)
    meta = {"rodi": 1, "gravity_cam": tr["gravity_cam"], "focal_px": tr["focal_px"], "principal_px": tr["principal_px"]}
    out = tread.measure([("c_outer.jpg", _jpg(img))], {"method": "auto", "zones": ["OUTER"], "captures": [meta]})
    z = out["zones"][0]
    if z["router"]["reference"] == "COIN":  # router recall on renders is < 100 % (REVIEW.md)
        assert z["mm"] is not None and abs(z["mm"] - 3.0) < 0.5 and z["method"] == "eur1_coin"
    else:
        assert z["mm"] is None
