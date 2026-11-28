"""L3 tread measurement (pixels -> raw mm). Calibration, status and zone logic live in Go.

Merged L3 (docs/03-levels/L3/REVIEW.md): one router, three options.

meta: {"method": "auto" | "profile_card" | "aruco_stick" | "eur1_coin" | "noref",
       "zones": ["INNER"|"CENTER"|"OUTER"|"" per image], "debug": bool,
       "tyre_radius_mm": 315.9,                         # optional, from the decoded size
       "captures": [{"gravity_cam": [...], "focal_px": f, "tread_plane": "top"} per image],  # optional
       "allow_cloud": bool   # only the API sets it; rodi-grade never does (ruling #16)}

Per image the router (tread_router.detect_reference) decides the chain:
    ArUco marker  -> A (tread_aruco: A1 profile card / A2 depth stick, by marker ids)
    EUR 1 coin    -> B (tread_coin)
    nothing       -> C (tread_noref; OFF by default -> null + warning)
When an image shows both an ArUco target and a coin, RODI_L3_ORDER (the venue bake-off
order, e.g. "aruco_stick,eur1_coin,profile_card") decides which option runs first.
A forced meta.method puts that option first, BUT option B only ever runs when the
router saw a EUR 1 coin: B's own finder returns a number on ~40 % of coin-less real
frames (measured, REVIEW.md), so it must never run unguarded.
The first option that returns a non-null mm wins; every fall-through is a warning.

Response shape:
    {"method": "aruco_stick",
     "zones": [{"image": "t_inner.jpg", "zone": "INNER", "mm": 4.3, "confidence": 0.8,
                "reference": "ARUCO_GAUGE", "method": "aruco_stick", "router": {...},
                "debug_png_b64": "...", "warnings": []}],
     "images": [{"image": "t_inner.jpg", "target": "aruco_stick", ...}]}   # option A QA, optional
"""

from __future__ import annotations

import importlib
import os
from typing import Any

import cv2
import numpy as np

from . import tread_noref, tread_router

METHOD = "router(A|B|C)"

OPTION_MODULES = {"A": "rodi_worker.tread_aruco", "B": "rodi_worker.tread_coin"}
FORCED = {"aruco_gauge": "A", "aruco_card": "A", "aruco_stick": "A", "profile_card": "A",
          "eur1_coin": "B", "coin": "B", "noref": "C", "wearbar": "C", "wearbar_relative": "C"}
# Bake-off order (method names) -> option letters. Default = the reviewer's synthetic ranking.
DEFAULT_ORDER = "aruco_stick,eur1_coin,profile_card"


def option_order() -> list[str]:
    seen: list[str] = []
    for m in os.environ.get("RODI_L3_ORDER", DEFAULT_ORDER).split(","):
        o = FORCED.get(m.strip())
        if o in ("A", "B") and o not in seen:
            seen.append(o)
    for o in ("A", "B"):
        if o not in seen:
            seen.append(o)
    return seen


def _sub_meta(meta: dict[str, Any], i: int, zone: str) -> dict[str, Any]:
    """Per-image meta for an option module: its own zone and its own capture entry."""
    sub = {k: v for k, v in meta.items() if k not in ("zones", "captures")}
    sub["zones"] = [zone]
    caps = meta.get("captures") or []
    if i < len(caps) and isinstance(caps[i], dict) and caps[i]:
        sub["captures"] = [caps[i]]
    sub["method"] = "auto"
    return sub


def _run_option(opt: str, bgr: np.ndarray, name: str, data: bytes, sub: dict[str, Any]) -> tuple[list[dict[str, Any]] | None, list[dict[str, Any]], str | None]:
    """-> (entries, image infos, None) or (None, [], reason it could not run)."""
    if opt == "C":
        return [tread_noref.measure_image(bgr, name, sub["zones"][0], data, sub, bool(sub.get("debug")))], [], None
    mod = OPTION_MODULES[opt]
    try:
        m = importlib.import_module(mod)
    except ImportError:
        return None, [], f"option {opt} ({mod}) not in this build"
    resp = m.measure([(name, data)], sub)
    entries = list(resp.get("zones") or [])
    for e in entries:
        e.setdefault("method", resp.get("method", opt) if e.get("mm") is not None else "none")
        e.setdefault("warnings", [])
    return entries, list(resp.get("images") or []), None


def _router_summary(det: dict[str, Any]) -> dict[str, Any]:
    out: dict[str, Any] = {"reference": det["reference"], "option": det["option"]}
    if det.get("aruco"):
        out["aruco_ids"] = det["aruco"]["ids"]
    if det.get("coin"):
        out["coin"] = {k: det["coin"][k] for k in ("type", "score", "cx", "cy", "r")}
    return out


def chain_for(det: dict[str, Any], forced: str | None) -> list[str]:
    seen = {"A": bool(det.get("aruco")), "B": bool(det.get("coin"))}
    chain = [o for o in option_order() if seen[o]]
    if forced in ("A", "B") and forced in chain:
        chain.remove(forced)
        chain.insert(0, forced)
    if "A" not in chain:
        # A's own full-resolution marker detector is the authority on ArUco targets (the
        # router works on a <= 1280 px copy). It had 0 false positives on 226 real frames,
        # so probing it is safe; forced A goes first.
        chain.insert(0 if forced == "A" else len(chain), "A")
    return chain + ["C"]


def measure_one(i: int, name: str, data: bytes, zone: str, meta: dict[str, Any]) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    base = {"image": name, "zone": zone, "mm": None, "confidence": 0.0, "reference": "NONE",
            "method": "none", "warnings": []}
    bgr = cv2.imdecode(np.frombuffer(data, np.uint8), cv2.IMREAD_COLOR) if data else None
    if bgr is None:
        base["warnings"].append("cannot decode image")
        return [base], []
    forced = FORCED.get(str(meta.get("method", "auto")))
    det = tread_router.detect_reference(bgr)
    chain = ["C"] if forced == "C" else chain_for(det, forced)
    summary = _router_summary(det)
    warnings: list[str] = []
    if forced == "B" and not det.get("coin"):
        warnings.append("router saw no EUR 1 coin: option B not run (a coin-less photo must not give a number)")
    sub = _sub_meta(meta, i, zone)
    last: list[dict[str, Any]] | None = None
    infos: list[dict[str, Any]] = []
    for k, opt in enumerate(chain):
        try:
            entries, inf, why = _run_option(opt, bgr, name, data, sub)
        except NotImplementedError as e:
            entries, inf, why = None, [], f"option {opt} not implemented ({e})"
        except Exception as e:  # a crashing option must not kill the tyre
            entries, inf, why = None, [], f"option {opt} failed: {type(e).__name__}: {e}"[:200]
        infos.extend(inf)
        if not entries:
            warnings.append(f"{why or f'option {opt} returned nothing'}; falling back")
            continue
        for e in entries:
            e["warnings"] = warnings + list(e.get("warnings") or [])
            if k > 0:
                e["warnings"].append(f"fallback: router saw {det['reference']}, measured with option {opt}")
            e["router"] = summary
        if any(e.get("mm") is not None for e in entries):
            return entries, infos
        last = entries
        warnings = list(dict.fromkeys(w for e in entries for w in e["warnings"]))
    if last is not None:
        for e in last:
            e["warnings"] = list(dict.fromkeys(warnings))
            e["method"] = "none"
        return last, infos
    base["warnings"] = warnings
    base["router"] = summary
    return [base], infos


def measure(images: list[tuple[str, bytes]], meta: dict[str, Any]) -> dict[str, Any]:
    zones = list(meta.get("zones") or [])
    out: list[dict[str, Any]] = []
    infos: list[dict[str, Any]] = []
    for i, (name, data) in enumerate(images):
        z = zones[i] if i < len(zones) else ""
        e, inf = measure_one(i, name, data, z or "", meta)
        out.extend(e)
        infos.extend(inf)
    methods = sorted({z["method"] for z in out if z.get("mm") is not None})
    resp: dict[str, Any] = {"method": "+".join(methods) if methods else "none", "zones": out}
    if infos:
        resp["images"] = infos
    return resp
