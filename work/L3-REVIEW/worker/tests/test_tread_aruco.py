"""L3 option A worker tests on drawn (fronto-parallel) images with known geometry.

The ray-traced, perspective-correct evaluation lives in tools/l3/sim (needs numba);
these tests only pin the pixel pipeline: markers -> homography -> sub-pixel
silhouette -> grooves, and the stick occlusion edge.
"""

import cv2
import numpy as np

from rodi_worker import tread_aruco as tread
from rodi_worker.l3_targets import DEPTH_STICK, PROFILE_CARD, target_texture

S = 8.0  # px per mm
W, H = 1800, 1400


def _paste(img, t, ox, oy):
    tex = target_texture(t, S)  # 1 texel = 1 px at this scale
    h, w = tex.shape[:2]
    x0, y0 = int(round(ox - t.width / 2 * S)), int(round(oy - t.face_height * S))
    img[y0 : y0 + h, x0 : x0 + w] = tex


def _jpg(img):
    img = cv2.GaussianBlur(img, (0, 0), 0.8)
    return cv2.imencode(".jpg", img, [cv2.IMWRITE_JPEG_QUALITY, 95])[1].tobytes()


def test_profile_card_grooves():
    ox, oy = W / 2, H / 2  # fold line through the image centre => camera at crest height
    img = np.full((H, W, 3), 215, np.uint8)  # white sheet behind
    _paste(img, PROFILE_CARD, ox, oy)
    grooves = [(-40.0, 9.0, 3.0), (0.0, 9.0, 6.5), (40.0, 9.0, 1.8)]
    ys = np.arange(H)
    for c in range(W):
        x = (c + 0.5 - ox) / S
        if abs(x) > 100:
            continue
        top = 0.0
        for gx, gw, gd in grooves:
            if abs(x - gx) <= gw / 2:
                top = -gd
        img[ys >= oy - top * S, c] = 35  # tyre below its silhouette
    # the drawing is 2-D (depths drawn in the card plane), so test the pixel pipeline
    # without the 3-D tangent correction; that one is tested analytically below
    zs, info = tread.measure_one("card.jpg", _jpg(img), {"debug": True, "perspective_correction": False})
    assert info["target"] == "profile_card" and info["markers"] == 4
    got = sorted((z["x_mm"], z["mm"], z["warnings"]) for z in zs)
    assert len(got) == 3, got
    for (gx, _, gd), (x, mm, w) in zip(grooves, got):
        assert abs(x - gx) < 0.5
        assert abs(mm - gd) < 0.1, (gx, mm, gd)
        # the geometry model says a groove 40 mm off-axis at ~150 mm cannot show its depth
        assert (abs(gx) > 20) == any(s.startswith("occlusion_limited") for s in w)
    assert "debug_png_b64" in zs[0]


def test_stick_occlusion_edge():
    ox, oy = W / 2, H / 2 + 30 * S  # stick zero 30 mm below the image centre
    img = np.full((H, W, 3), 120, np.uint8)
    _paste(img, DEPTH_STICK, ox, oy)
    d = 4.2
    for c in range(W):
        x = (c + 0.5 - ox) / S
        rib = d - x * x / (2 * 310.0)  # rib top arc, concentric with the floor
        img[np.arange(H) >= oy - rib * S, c] = 30
    zs, info = tread.measure_one("stick.jpg", _jpg(img), {"stick_wall_gap_mm": 1.2})
    assert info["target"] == "aruco_stick"
    C = info["camera_mm"]
    expect = d + (C[1] - d) * 1.2 / (C[2] - 1.2)  # parallax of an edge 1.2 mm in front of the strip
    assert len(zs) == 1 and abs(zs[0]["mm"] - expect) < 0.08, (zs, expect)


def test_no_target_returns_null():
    img = np.full((600, 800, 3), 128, np.uint8)
    out = tread.measure([("x.jpg", _jpg(img))], {})
    assert out["method"] == "none"
    assert out["zones"][0]["mm"] is None and out["zones"][0]["warnings"]


def test_tangent_correction_exact():
    """Rays from the camera tangent to the rib and groove-bottom circles, intersected with
    the card plane (what the image shows), must give back the true depth."""
    import math

    R, d = 300.0, 6.0
    for cy, cz in [(0.0, 150.0), (-25.0, 300.0), (-60.0, 450.0), (10.0, 250.0)]:
        ys = []
        for r in (R, R - d):
            # tangent from C=(cy, cz) to the circle centred (-R, 0) radius r: upper tangent
            dy, dz = cy + R, cz
            L = math.hypot(dy, dz)
            a = math.atan2(dz, dy)
            b = math.acos(r / L)
            ty, tz = -R + r * math.cos(a - b), r * math.sin(a - b)  # tangent point
            # line C->T meets the card plane z=0 at
            ys.append(cy + (ty - cy) * (0 - cz) / (tz - cz))
        h = tread._line_dist(-R, 0.0, cy, cz, np.array(ys)) - R
        assert abs((h[0] - h[1]) - d) < 1e-6, (cy, cz, h)
        # and the naive card-plane reading is wrong by percent-level amounts
        assert abs((ys[0] - ys[1]) - d) > 0.05
