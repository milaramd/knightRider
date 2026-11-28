"""L3 tread measurement (pixels -> raw mm). Calibration, status and zone logic live in Go.

Option A: printed ArUco reference (see l3_targets.py, docs/03-levels/L3/A.md).

  A1 profile_card  One photo along the tangent of the tread with the folded
                   card standing on the crest. The rib/groove silhouette is
                   measured against the card plane: marker homography ->
                   rectified strip -> sub-pixel silhouette per column ->
                   side-view tangent geometry (camera pose from the markers)
                   -> per-groove depth. Returns EVERY groove it sees with its
                   lateral position x_mm (+X = outer side, printed arrow);
                   Go assigns zones.
  A2 aruco_stick   One photo per groove of the strip standing on the groove
                   floor. Depth = height of the rib's occlusion line above
                   the strip's bottom edge, parallax-corrected with the pose.

meta: {"method": "auto"|"profile_card"|"aruco_stick", "zones": [...], "debug": bool,
       "tyre_radius_mm": 315, "focal_px": null, "stick_wall_gap_mm": 1.2}

Response:
    {"method": "profile_card",
     "zones": [{"image": "t1.jpg", "zone": "", "mm": 4.31, "confidence": 0.8,
                "reference": "PROFILE_CARD", "x_mm": -21.4, "width_mm": 9.8,
                "ray_slope": 0.03, "visible_limit_mm": 41.0, "groove": 0,
                "debug_png_b64": "...", "warnings": []}],
     "images": [{"image": "t1.jpg", "target": "profile_card", "markers": 4,
                 "reproj_rms_px": 0.21, "px_per_mm": 8.1, "camera_mm": [x,y,z],
                 "elevation_deg": -2.1, "warnings": []}]}
mm is the RAW measurement (uncalibrated), null when nothing could be measured.
"""

from __future__ import annotations

import base64
import math
import os
from typing import Any

import cv2
import numpy as np

from . import aruco
from .l3_targets import DEPTH_STICK, PROFILE_CARD

METHOD = "aruco_profile_card+stick"
DEFAULT_TYRE_RADIUS_MM = 315.0  # 205/55 R16 = 203.2 + 112.75; the correction is insensitive to +-30 mm


# ---------------------------------------------------------------- helpers


def _b64png(img: np.ndarray) -> str:
    ok, buf = cv2.imencode(".png", img)
    return base64.b64encode(buf.tobytes()).decode() if ok else ""


def _edge_down(col: np.ndarray, k: float, start: int, bright: float, dark: float) -> float:
    """Sub-pixel row of the first bright->dark transition scanning down from `start`.

    Two passes: a permissive global threshold finds the candidate, then local
    plateau levels (0.5-1.5 mm each side) define the 50 % crossing, which is
    unbiased for any symmetric blur kernel. Returns NaN if none.
    """
    n = len(col)
    if bright - dark < 25:
        return math.nan
    t0 = dark + 0.45 * (bright - dark)
    below = np.nonzero(col[start:] < t0)[0]
    if len(below) == 0:
        return math.nan
    i0 = start + int(below[0])
    a, b = int(round(0.5 * k)), int(round(1.5 * k)) + 1
    up = col[max(0, i0 - b) : max(0, i0 - a)]
    dn = col[min(n, i0 + a) : min(n, i0 + b)]
    if len(up) < 2 or len(dn) < 2:
        return math.nan
    bl, dl = float(np.median(up)), float(np.median(dn))
    if bl - dl < 20:
        return math.nan
    t = 0.5 * (bl + dl)
    lo, hi = max(1, i0 - b), min(n - 1, i0 + b)
    for i in range(lo, hi + 1):
        if col[i - 1] >= t > col[i]:
            return (i - 1) + (col[i - 1] - t) / (col[i - 1] - col[i])
    return math.nan


def _line_dist(ay: float, az: float, cy: float, cz: float, py: np.ndarray) -> np.ndarray:
    """Distance (side view, Y-Z) from axis point A to the lines through camera C and (py, 0)."""
    vy, vz = py - cy, -cz + 0 * py
    nrm = np.hypot(vy, vz)
    return np.abs((ay - cy) * vz - (az - cz) * vy) / nrm


# ---------------------------------------------------------------- A1 profile card


def _profile_card(img: np.ndarray, fix: aruco.PlaneFix, name: str, meta: dict) -> tuple[list[dict], dict]:
    R = float(meta.get("tyre_radius_mm") or DEFAULT_TYRE_RADIUS_MM)
    correct = meta.get("perspective_correction", True)
    warns: list[str] = []
    k = float(np.clip(1.25 * fix.px_per_mm, 5.0, 30.0))
    x0, x1, y0, y1 = -115.0, 115.0, -18.0, 6.0
    rect = aruco.rectify(img, fix, x0, x1, y0, y1, k)
    red = rect[:, :, 2].astype(np.float32)  # card white, magenta band and backlight are all bright in R

    # columns whose plane points fall inside the image
    h_img, w_img = img.shape[:2]
    xs = x0 + np.arange(red.shape[1]) / k
    pts = np.stack([xs, np.full_like(xs, y0)], 1).reshape(-1, 1, 2)
    top = np.stack([xs, np.full_like(xs, y1)], 1).reshape(-1, 1, 2)
    pi = cv2.perspectiveTransform(pts, fix.H).reshape(-1, 2)
    pt = cv2.perspectiveTransform(top, fix.H).reshape(-1, 2)
    inside = (
        (pi[:, 0] >= 1) & (pi[:, 0] < w_img - 1) & (pi[:, 1] >= 1) & (pi[:, 1] < h_img - 1)
        & (pt[:, 0] >= 1) & (pt[:, 0] < w_img - 1) & (pt[:, 1] >= 1) & (pt[:, 1] < h_img - 1)
    )

    def row(y: float) -> int:
        return int(round((y1 - y) * k))

    bright_rows = red[row(6.0) : row(3.5) + 1]
    dark_rows = red[row(-14.0) : row(-18.0) + 1]
    ys = np.full(red.shape[1], np.nan)
    start = row(3.0)
    for j in np.nonzero(inside)[0]:
        b = float(np.median(bright_rows[:, j]))
        d = float(np.percentile(dark_rows[:, j], 20))
        e = _edge_down(red[:, j], k, start, b, d)
        if not math.isnan(e):
            ys[j] = y1 - e / k

    C = fix.cam_center
    if correct:
        h = _line_dist(-R, 0.0, C[1], C[2], ys) - R  # height above the crest radius, in the tangent plane
    else:
        h = ys.copy()
    valid = ~np.isnan(h)
    if valid.sum() < 20 * k:
        warns.append("no_silhouette: tyre edge not found below the card (white sheet behind the tyre?)")
        return [], {"warnings": warns, "rect": rect, "ys": ys, "grooves": []}

    # rib envelope by grey closing (fills dips narrower than the window)
    win = int(round(22 * k)) | 1
    hh = np.where(valid, h, -60.0).astype(np.float32).reshape(1, -1)
    kern = np.ones((1, win), np.uint8)
    env = cv2.erode(cv2.dilate(hh, kern), kern).ravel()
    delta = np.where(valid, env - h, 0.0)

    grooves = []
    cand = delta > 0.45
    j = 0
    n = len(cand)
    while j < n:
        if not cand[j]:
            j += 1
            continue
        a = j
        while j < n and cand[j]:
            j += 1
        b = j - 1
        if (b - a + 1) / k < 2.0:
            continue
        seg = delta[a : b + 1]
        dmax = float(seg.max())
        half = np.nonzero(seg >= 0.5 * dmax)[0]
        ga, gb = a + int(half[0]), a + int(half[-1])
        xa, xb = xs[ga], xs[gb]
        width = xb - xa
        if width < 2.0 or width > 25.0:
            continue
        # rib shoulders: flat (delta < 0.25) valid columns within 7 mm of the opening
        def side(lo: float, hi: float) -> tuple[float, float, int] | None:
            m = (xs >= lo) & (xs <= hi) & valid & (delta < 0.25)
            if m.sum() < max(3, 0.8 * k):
                return None
            return float(np.median(xs[m])), float(np.median(h[m])), int(m.sum())

        left = side(xa - 8.0, xa - 0.5)
        right = side(xb + 0.5, xb + 8.0)
        if left is None and right is None:
            continue
        gw = []
        xc = 0.5 * (xa + xb)
        if left and right:
            t = (xc - left[0]) / (right[0] - left[0]) if right[0] != left[0] else 0.5
            rib = left[1] + t * (right[1] - left[1])
        else:
            # a main groove has a rib on both sides; one-sided dips are the tyre shoulder
            continue
        cm = (xs >= xa + 0.25 * width) & (xs <= xb - 0.25 * width) & valid
        if cm.sum() < 3:
            continue
        hb = h[cm]
        bottom = float(np.percentile(hb, 25))
        depth = rib - bottom
        if depth < 0.4:
            continue
        slope = (xc - C[0]) / C[2]
        limit = (width**2) / (8.0 * R * slope**2) if abs(slope) > 1e-6 else math.inf
        noise = float(np.std(hb - np.median(hb)))
        conf = 0.9
        if depth > 0.7 * limit:
            gw.append(f"occlusion_limited: groove {abs(xc - C[0]):.0f} mm off the camera axis, can show <= {limit:.1f} mm")
            conf *= 0.35
        if "rib_one_side" in gw:
            conf *= 0.7
        if noise > 0.15:
            gw.append(f"noisy_bottom_{noise:.2f}mm")
            conf *= 0.7
        conf *= float(np.clip(1.2 - fix.reproj_rms_px / 2.0, 0.3, 1.0))
        grooves.append(
            {
                "x_mm": round(float(xc), 2),
                "width_mm": round(float(width), 2),
                "mm": round(float(depth), 3),
                "mm_uncorrected": None,
                "rib_mm": float(rib),
                "bottom_mm": bottom,
                "ray_slope": round(float(slope), 4),
                "visible_limit_mm": round(float(limit), 2) if math.isfinite(limit) else None,
                "confidence": round(conf, 3),
                "warnings": gw,
                "_cols": (ga, gb),
                "_ycard": (float(np.nanmedian(ys[(np.abs(xs - xc) > 0.5 * width + 1) & (np.abs(xs - xc) < 0.5 * width + 6)])),
                           float(np.nanpercentile(ys[cm], 25))),
            }
        )
    elev = math.degrees(math.atan2(C[1], C[2]))
    if C[1] > 4.0:
        warns.append(f"camera_above_tread_line ({elev:.1f} deg): lower the phone to the card's fold line")
    if not grooves:
        warns.append("no_grooves_found")
    return grooves, {"warnings": warns, "rect": rect, "ys": ys, "h": h, "k": k, "x0": x0, "y1": y1, "grooves": grooves}


def _debug_card(dbg: dict) -> np.ndarray:
    rect = dbg["rect"].copy()
    k, x0, y1 = dbg.get("k", 10.0), dbg.get("x0", -115.0), dbg.get("y1", 6.0)
    ys = dbg["ys"]
    for j in range(len(ys) - 1):
        if not (np.isnan(ys[j]) or np.isnan(ys[j + 1])):
            cv2.line(rect, (j, int((y1 - ys[j]) * k)), (j + 1, int((y1 - ys[j + 1]) * k)), (0, 255, 0), 1)
    for i, g in enumerate(dbg["grooves"]):
        ga, gb = g["_cols"]
        yr, ybot = g["_ycard"]
        cv2.line(rect, (ga - int(4 * k), int((y1 - yr) * k)), (gb + int(4 * k), int((y1 - yr) * k)), (255, 128, 0), 1)
        yb = int((y1 - ybot) * k)
        cv2.line(rect, (ga, yb), (gb, yb), (0, 0, 255), 2)
        cv2.putText(rect, f"{g['mm']:.2f}", (ga, max(12, yb + 14)), cv2.FONT_HERSHEY_SIMPLEX, 0.45, (0, 0, 255), 1)
    if rect.shape[1] > 1600:
        s = 1600 / rect.shape[1]
        rect = cv2.resize(rect, None, fx=s, fy=s, interpolation=cv2.INTER_AREA)
    return rect


# ---------------------------------------------------------------- A2 depth stick


def _stick(img: np.ndarray, fix: aruco.PlaneFix, name: str, meta: dict) -> tuple[list[dict], dict]:
    warns: list[str] = []
    gap = float(meta.get("stick_wall_gap_mm", 1.2))
    k = float(np.clip(1.5 * fix.px_per_mm, 6.0, 40.0))
    zx0, zx1 = DEPTH_STICK.meta["measure_zone_x"]
    x0, x1, y0, y1 = zx0, zx1, -2.0, 21.0
    rect = aruco.rectify(img, fix, x0, x1, y0, y1, k)
    red = rect[:, :, 2].astype(np.float32)
    xs = x0 + np.arange(red.shape[1]) / k
    bright = float(np.median(red[: int(2 * k)]))  # y in [19, 21]: always visible white stick
    occ = np.full(red.shape[1], np.nan)
    for j in range(red.shape[1]):
        col = red[:, j]
        d = float(np.percentile(col, 5))
        e = _edge_down(col, k, int(1.0 * k), bright, d)
        if not math.isnan(e):
            occ[j] = y1 - e / k
    m = ~np.isnan(occ)
    if m.sum() < 0.3 * len(occ):
        warns.append("no_occlusion_edge: rib edge not seen across the strip")
        return [], {"warnings": warns, "rect": rect, "occ": occ, "k": k, "y1": y1}
    # apex of the occlusion arc (rib top is concentric with the floor the strip touches)
    xm, ym = xs[m], occ[m]
    c2, c1, c0 = np.polyfit(xm, ym, 2)
    apex = float(np.percentile(ym, 90))
    if c2 < 0:
        xa = -c1 / (2 * c2)
        if xm.min() <= xa <= xm.max():
            apex = float(c0 - c1 * c1 / (4 * c2))
    # parallax: the occluding rib edge sits `gap` mm in front of the strip plane
    C = fix.cam_center
    depth = apex
    if C[2] > gap:
        depth = apex + (C[1] - apex) * gap / (C[2] - gap)
    elev = math.degrees(math.atan2(C[1] - apex, C[2]))
    gw = []
    conf = 0.85
    if elev < 5:
        # a low view lets a higher rib further away (crown, shoulder blocks) occlude the strip
        gw.append(f"low_view_{elev:.0f}deg: raise the phone to 8-15 deg above the tread")
        conf *= 0.5
    elif elev > 20:
        gw.append(f"steep_view_{elev:.0f}deg: parallax {abs(C[1]-apex)*gap/C[2]:.2f} mm per mm of wall gap")
        conf *= 0.6
    resid = float(np.std(ym - np.polyval([c2, c1, c0], xm)))
    if resid > 0.15:
        gw.append(f"ragged_edge_{resid:.2f}mm")
        conf *= 0.7
    g = {
        "x_mm": None,
        "width_mm": None,
        "mm": round(float(depth), 3),
        "ray_slope": None,
        "visible_limit_mm": None,
        "confidence": round(conf, 3),
        "warnings": gw,
        "elevation_deg": round(elev, 1),
    }
    return [g], {"warnings": warns, "rect": rect, "occ": occ, "k": k, "y1": y1, "depth": depth}


def _debug_stick(dbg: dict) -> np.ndarray:
    rect = dbg["rect"].copy()
    k, y1 = dbg["k"], dbg["y1"]
    for j, v in enumerate(dbg["occ"]):
        if not np.isnan(v):
            cv2.circle(rect, (j, int((y1 - v) * k)), 0, (0, 255, 0), -1)
    if "depth" in dbg:
        yy = int((y1 - dbg["depth"]) * k)
        cv2.line(rect, (0, yy), (rect.shape[1] - 1, yy), (0, 0, 255), 1)
        cv2.putText(rect, f"{dbg['depth']:.2f}", (2, max(12, yy - 4)), cv2.FONT_HERSHEY_SIMPLEX, 0.45, (0, 0, 255), 1)
    return cv2.resize(rect, None, fx=2, fy=2, interpolation=cv2.INTER_NEAREST) if rect.shape[1] < 400 else rect


# ---------------------------------------------------------------- entry point


def measure_one(name: str, data: bytes, meta: dict, zone_hint: str = "") -> tuple[list[dict], dict]:
    """Measure one image. Returns (zone entries, image info)."""
    arr = np.frombuffer(data, np.uint8)
    img = cv2.imdecode(arr, cv2.IMREAD_COLOR)
    info: dict[str, Any] = {"image": name, "target": None, "warnings": []}
    if img is None:
        info["warnings"].append("undecodable_image")
        return [], info
    gray = cv2.cvtColor(img, cv2.COLOR_BGR2GRAY)
    focal = meta.get("focal_px")
    src = "meta"
    if not focal:
        focal = aruco.focal_from_exif(data, img.shape[1], img.shape[0])
        src = "exif"
    if not focal and os.environ.get("RODI_L3_FOCAL_PX"):
        # per-phone value from tools/l3/focal.py, valid for the resolution it was measured at
        ref_w = float(os.environ.get("RODI_L3_FOCAL_REF_W", "0") or 0)
        focal = float(os.environ["RODI_L3_FOCAL_PX"])
        if ref_w > 0:
            focal *= max(img.shape[:2]) / ref_w
        src = "env"
    fix = aruco.fit_plane(gray, focal, src) if focal else aruco.fit_plane(gray)
    if fix is None:
        info["warnings"].append("no_aruco_target: fall back to coin/no-reference method")
        return [], info
    want = meta.get("method", "auto")
    tname = fix.target.name
    if want not in ("auto", "", None, tname):
        info["warnings"].append(f"requested {want} but found {tname}")
    C = fix.cam_center
    info.update(
        target=tname,
        markers=len(fix.ids),
        reproj_rms_px=round(fix.reproj_rms_px, 3),
        px_per_mm=round(fix.px_per_mm, 2),
        camera_mm=[round(float(v), 1) for v in C],
        focal_source=fix.focal_source,
    )
    if fix.reproj_rms_px > 2.0:
        info["warnings"].append(f"marker_fit_rms_{fix.reproj_rms_px:.1f}px (card bent?)")
    if tname == PROFILE_CARD.name:
        grooves, dbg = _profile_card(img, fix, name, meta)
        ref = "PROFILE_CARD"
        dimg = _debug_card(dbg) if meta.get("debug", True) else None
    else:
        grooves, dbg = _stick(img, fix, name, meta)
        ref = "ARUCO_GAUGE"
        dimg = _debug_stick(dbg) if meta.get("debug", True) else None
    info["warnings"].extend(dbg["warnings"])
    info["elevation_deg"] = round(math.degrees(math.atan2(C[1], C[2])), 1)
    out = []
    for i, g in enumerate(grooves):
        g.pop("_cols", None)
        g.pop("_ycard", None)
        g.pop("rib_mm", None)
        g.pop("bottom_mm", None)
        g.pop("mm_uncorrected", None)
        out.append({"image": name, "zone": zone_hint if tname == DEPTH_STICK.name else "", "reference": ref, "groove": i, **g})
    if dimg is not None:
        b64 = _b64png(dimg)
        if out:
            out[0]["debug_png_b64"] = b64
        else:
            info["debug_png_b64"] = b64
    return out, info


def measure(images: list[tuple[str, bytes]], meta: dict[str, Any]) -> dict[str, Any]:
    zones_hint = meta.get("zones") or []
    zones: list[dict] = []
    infos: list[dict] = []
    methods = set()
    for i, (name, data) in enumerate(images):
        hint = zones_hint[i] if i < len(zones_hint) else ""
        z, info = measure_one(name, data, meta, hint or "")
        if not z:
            z = [{"image": name, "zone": hint or "", "mm": None, "confidence": 0.0, "reference": "NONE",
                  "warnings": info["warnings"], **({"debug_png_b64": info.pop("debug_png_b64")} if "debug_png_b64" in info else {})}]
        if info.get("target"):
            methods.add(info["target"])
        zones.extend(z)
        infos.append(info)
    method = "+".join(sorted(methods)) if methods else "none"
    return {"method": method, "zones": zones, "images": infos}
