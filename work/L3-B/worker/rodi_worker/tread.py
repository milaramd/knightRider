"""L3 tread measurement (pixels -> raw mm). Calibration, status and zone logic live in Go.

meta: {"method": "eur1_coin"|"auto"|...,
       "zones": ["INNER"|"CENTER"|"OUTER"|"" per image], "debug": bool,
       "captures": [{"gravity_cam": [gx,gy,gz], "focal_px": f, "tread_plane": "top"} per image],  # optional
       "tyre_radius_mm": 315.9}                                                                 # optional

Response shape:
    {"method": "eur1_coin",
     "zones": [{"image": "t_inner.jpg", "zone": "INNER", "mm": 4.3, "confidence": 0.8,
                "reference": "EUR1_COIN", "debug_png_b64": "...", "warnings": [], "diag": {...}}]}

This copy implements option B (EUR 1 coin, rodi_worker/coin.py). Other methods are other options'
work packages and raise NotImplementedError (-> HTTP 501) here.
"""

from __future__ import annotations

import os
from typing import Any

from . import coin

METHOD = "eur1_coin"


def _options(meta: dict[str, Any], i: int, data: bytes, width: int) -> coin.Options:
    caps = meta.get("captures") or []
    cap = caps[i] if i < len(caps) and isinstance(caps[i], dict) else {}
    if not cap:
        cap = coin.capture_meta_from_jpeg(data)  # IMU data embedded by our capture app
    opt = coin.Options(debug=bool(meta.get("debug")))
    if meta.get("tyre_radius_mm"):
        opt.tyre_radius_mm = float(meta["tyre_radius_mm"])
    if os.environ.get("RODI_L3_ASSUMED_ELEV_DEG"):
        opt.assumed_elevation_deg = float(os.environ["RODI_L3_ASSUMED_ELEV_DEG"])
    opt.focal_px = float(cap["focal_px"]) if cap.get("focal_px") else coin.focal_from_exif(data, width)
    if isinstance(cap.get("principal_px"), list) and len(cap["principal_px"]) == 2:
        opt.principal_px = [float(x) for x in cap["principal_px"]]
    g = cap.get("gravity_cam")
    if isinstance(g, list) and len(g) == 3:
        opt.gravity_cam = [float(x) for x in g]
    if cap.get("tread_plane"):
        opt.tread_plane = str(cap["tread_plane"])
    return opt


def measure(images: list[tuple[str, bytes]], meta: dict[str, Any]) -> dict[str, Any]:
    method = meta.get("method") or "auto"
    if method not in ("eur1_coin", "auto"):
        raise NotImplementedError(f"method {method!r} is not part of option B")
    zones_in = meta.get("zones") or []
    out = []
    for i, (name, data) in enumerate(images):
        zone = zones_in[i] if i < len(zones_in) else ""
        try:
            img = coin.decode(data)
        except ValueError as e:
            out.append({"image": name, "zone": zone, "mm": None, "confidence": 0.0, "reference": "NONE",
                        "warnings": [f"decode_failed: {e}"]})
            continue
        opt = _options(meta, i, data, max(img.shape[:2]))
        r = coin.measure_image(img, opt)
        warnings = list(r.warnings)
        if opt.focal_px is None:
            warnings.append("focal_unknown_assumed_26mm_equiv")
        out.append({
            "image": name, "zone": zone,
            "mm": None if r.mm is None else round(r.mm, 3),
            "confidence": r.confidence,
            "reference": "EUR1_COIN" if r.mm is not None else "NONE",
            "debug_png_b64": coin.b64(r.debug_png),
            "warnings": warnings,
            "diag": {
                "d_coin_mm": r.d_coin_mm, "lean_deg": r.lean_deg, "view_deg": r.view_deg,
                "elevation_deg": r.elevation_deg, "coin_px": r.coin_px, "rim_rms_px": r.rim_rms_px,
                "n_rim": r.n_rim, "n_occ": r.n_occ, "used_imu": r.used_imu,
            },
        })
    return {"method": METHOD, "zones": out}
