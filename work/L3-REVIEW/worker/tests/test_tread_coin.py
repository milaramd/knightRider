"""L3 option B: geometry unit tests + an end-to-end check on two synthetic renders."""

import math
import os
import sys

import cv2
import numpy as np
import pytest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from l3sim.coin_render import Scene, render  # noqa: E402
from rodi_worker import coin, tread_coin as tread  # noqa: E402


def test_circle_conic_contains_projected_points():
    K = np.array([[1000.0, 0, 320], [0, 1000.0, 240], [0, 0, 1]])
    C = np.array([5.0, -3.0, 150.0])
    n = np.array([0.2, -0.3, -0.93])
    n /= np.linalg.norm(n)
    Q = coin.circle_conic(K, C, n, coin.EUR1_RADIUS_MM)
    e1, e2 = coin.plane_basis(n)
    a = np.linspace(0, 2 * np.pi, 50)
    P = C + coin.EUR1_RADIUS_MM * (np.cos(a)[:, None] * e1 + np.sin(a)[:, None] * e2)
    p = (K @ P.T).T
    p = p[:, :2] / p[:, 2:]
    assert np.max(np.abs(coin.sampson(Q, p))) < 1e-6


def test_sagitta_identity():
    # d_coin = R - s  equals the sagitta of the visible chord c = 2*sqrt(R^2 - s^2)
    R = coin.EUR1_RADIUS_MM
    for d in [0.5, 1.6, 3.0, 8.0]:
        s = R - d
        c = 2 * math.sqrt(R * R - s * s)
        assert abs((R - math.sqrt(R * R - c * c / 4)) - d) < 1e-9


@pytest.mark.parametrize("depth,elev,gap", [(2.0, 8.0, 0.5), (6.0, 15.0, 1.5)])
def test_end_to_end_synthetic(depth, elev, gap):
    s = Scene(depth_mm=depth, elev_deg=elev, lean_gap_mm=gap, coin_px=180, bg_level=0.3, seed=7)
    img, tr = render(s)
    r = coin.measure_image(img, coin.Options(focal_px=tr["focal_px"], principal_px=tr["principal_px"], gravity_cam=tr["gravity_cam"]))
    assert r.mm is not None, r.warnings
    assert abs(r.mm - depth) < 0.35, (r.mm, depth, r.warnings)


def test_tread_contract_and_no_coin():
    blank = np.full((200, 200, 3), 40, np.uint8)
    ok, buf = cv2.imencode(".jpg", blank)
    out = tread.measure([("x_inner.jpg", buf.tobytes())], {"method": "eur1_coin", "zones": ["INNER"]})
    assert out["method"] == "eur1_coin"
    z = out["zones"][0]
    assert z["image"] == "x_inner.jpg" and z["zone"] == "INNER" and z["mm"] is None and z["reference"] == "NONE"
    assert any(w.startswith("coin_not_found") for w in z["warnings"])
    with pytest.raises(NotImplementedError):
        tread.measure([("a.jpg", buf.tobytes())], {"method": "aruco_gauge"})
