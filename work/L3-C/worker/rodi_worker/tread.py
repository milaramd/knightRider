"""L3 tread measurement (pixels -> raw mm). Calibration, status and zone logic live in Go.

meta: {"method": "auto" | "aruco_*" | "profile_card" | "eur1_coin" | "noref",
       "zones": ["INNER"|"CENTER"|"OUTER"|"" per image], "debug": bool,
       "allow_cloud": bool   # only the API sets it; rodi-grade never does (ruling #16)}

Per image, the router (tread_router.detect_reference) picks the chain:
    ARUCO found -> A, then C      COIN found -> B, then C      nothing -> C
A forced method (meta.method != auto) skips detection. The first option that
returns a non-null mm wins; every fall-through is written to warnings.

Option modules (owned by the A/B work packages) are plugged in UNCHANGED through the
worker contract they already implement:
    module.measure([(name, data)], {**meta, "zones": [zone]}) -> {"method", "zones": [...]}
Integration = copy L3-A's rodi_worker/tread.py to rodi_worker/tread_aruco.py and L3-B's
to rodi_worker/tread_coin.py (plus their helpers aruco.py/l3_targets.py, coin.py).
A missing module is skipped with a warning. Option C (tread_noref) is built in.
One image may yield several entries (option A returns one per groove).

Response shape:
    {"method": "noref_twi_depth",
     "zones": [{"image": "t_inner.jpg", "zone": "INNER", "mm": 4.3, "confidence": 0.2,
                "reference": "WEAR_BAR", "method": "noref_twi_depth", "router": {...},
                "debug_png_b64": "...", "warnings": []}]}
"""

from __future__ import annotations

import importlib
from typing import Any

import cv2
import numpy as np

from . import tread_noref, tread_router

METHOD = "router(A|B|C)"

OPTION_MODULES = {"A": "rodi_worker.tread_aruco", "B": "rodi_worker.tread_coin"}
FORCED = {"aruco_gauge": "A", "aruco_card": "A", "aruco_stick": "A", "profile_card": "A",
          "eur1_coin": "B", "coin": "B", "noref": "C", "wearbar": "C", "wearbar_relative": "C"}


def _run_option(opt: str, bgr: np.ndarray, name: str, data: bytes, zone: str, meta: dict[str, Any]) -> tuple[list[dict[str, Any]] | None, str | None]:
    """-> (entries, None) or (None, reason it could not run)."""
    if opt == "C":
        return [tread_noref.measure_image(bgr, name, zone, data, meta, bool(meta.get("debug")))], None
    mod = OPTION_MODULES[opt]
    try:
        m = importlib.import_module(mod)
    except ImportError:
        return None, f"option {opt} ({mod}) not in this build"
    sub = {**meta, "zones": [zone], "method": "auto"}
    resp = m.measure([(name, data)], sub)
    entries = list(resp.get("zones") or [])
    for e in entries:
        e.setdefault("method", resp.get("method", opt))
        e.setdefault("warnings", [])
    return entries, None


def _router_summary(det: dict[str, Any]) -> dict[str, Any]:
    out: dict[str, Any] = {"reference": det["reference"], "option": det["option"]}
    if det.get("aruco"):
        out["aruco_ids"] = det["aruco"]["ids"]
    if det.get("coin"):
        out["coin"] = {k: det["coin"][k] for k in ("type", "score", "cx", "cy", "r")}
    return out


def measure_one(name: str, data: bytes, zone: str, meta: dict[str, Any]) -> list[dict[str, Any]]:
    base = {"image": name, "zone": zone, "mm": None, "confidence": 0.0, "reference": "NONE",
            "method": "none", "warnings": []}
    bgr = cv2.imdecode(np.frombuffer(data, np.uint8), cv2.IMREAD_COLOR) if data else None
    if bgr is None:
        base["warnings"].append("cannot decode image")
        return [base]
    forced = FORCED.get(str(meta.get("method", "auto")))
    if forced:
        det = {"reference": "FORCED", "option": forced, "aruco": None, "coin": None}
        chain = [forced] + (["C"] if forced != "C" else [])
    else:
        det = tread_router.detect_reference(bgr)
        chain = (["A"] if det["aruco"] else []) + (["B"] if det["coin"] else []) + ["C"]
    summary = _router_summary(det)
    warnings: list[str] = []
    last: list[dict[str, Any]] | None = None
    for i, opt in enumerate(chain):
        try:
            entries, why = _run_option(opt, bgr, name, data, zone, meta)
        except NotImplementedError as e:
            entries, why = None, f"option {opt} not implemented ({e})"
        except Exception as e:  # a crashing option must not kill the tyre
            entries, why = None, f"option {opt} failed: {type(e).__name__}: {e}"[:200]
        if not entries:
            warnings.append(f"{why or f'option {opt} returned nothing'}; falling back")
            continue
        for e in entries:
            e["warnings"] = warnings + list(e.get("warnings") or [])
            if i > 0:
                e["warnings"].append(f"fallback: router saw {det['reference']}, measured with option {opt}")
            e["router"] = summary
        if any(e.get("mm") is not None for e in entries):
            return entries
        last = entries
        warnings = [w for e in entries for w in e["warnings"]]
    if last is not None:
        return last
    base["warnings"] = warnings
    base["router"] = summary
    return [base]


def measure(images: list[tuple[str, bytes]], meta: dict[str, Any]) -> dict[str, Any]:
    zones = list(meta.get("zones") or [])
    out = []
    for i, (name, data) in enumerate(images):
        z = zones[i] if i < len(zones) else ""
        out.extend(measure_one(name, data, z or "", meta))
    methods = sorted({z["method"] for z in out if z.get("mm") is not None})
    return {"method": "+".join(methods) if methods else "none", "zones": out}
