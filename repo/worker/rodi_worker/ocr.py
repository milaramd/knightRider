"""L2 sidewall OCR (review merge of options A + B; C's EXIF-upright decode). Returns raw text lines,
scores and boxes; Go's L1 grammar votes (ARCHITECTURE ruling #4). No decisions here.

Per image:
  1. preprocess.decode_upright()      EXIF orientation applied (same pixels Go crops for the VLM)
  2. preprocess.find_wheel()          rim ellipse (+ tyre outer edge), CPU; skipped in mode "direct"
  3. if a wheel is found (score >= RODI_L2_MIN_WHEEL_SCORE): option B's unwrap path
       unwrap_annulus -> {flat, inv} x {out, in} -> tile mosaic -> one RapidOCR call per strip variant
       lines: variant "unwrap:<flat|inv>:<out|in>", in reading order along the strip
  4. option A's close-up ensemble on the photo itself ("direct"), always run:
       {gray, flat, emboss, inv, tophat} at 0 deg (RODI_OCR_ROTATIONS=-4,0,4 adds the +-4 deg passes)
       + tiles of flat@0 / inv@0 on wide images
       lines: variant "<kind>@<deg>[#t<i>]", plus "<...>+row" = boxes on one text row joined left->right
     It also runs on whole-wheel photos (RODI_L2_WHEEL_DIRECT=all, default): a DOT oval in a close-up
     can look like a rim ellipse (3 of 12 synthetic DOT close-ups), and cutting the ensemble there
     lost a DOT. Set e.g. RODI_L2_WHEEL_DIRECT=flat@0 to save ~15 s per whole-wheel photo.

Response (contract: internal/infer/client.go OCRResponse):
    {"lines": [{"text", "score", "variant", "image", "box": [[x,y]x4] (upright source px)}],
     "geometry": [{"image", "wheel": {...}|null, "used": bool, "strip_px": [w,h]}],
     "timings_ms": {"load","decode","geometry","unwrap_ocr","direct_ocr","total"},
     "warnings": ["UNDECODABLE_IMAGE:<name>", "LOW_RESOLUTION:<name>", "NO_TEXT_DETECTED"]}

Env:
    RODI_L2_MODE            auto (default) | direct | unwrap      (ablation / eval)
    RODI_L2_MIN_WHEEL_SCORE wheel score needed to unwrap (default 0.6)
    RODI_L2_UNWRAP_VARIANTS strip variants (default flat,inv)
    RODI_L2_WHEEL_DIRECT    direct variants when a wheel was found: "all" (default) or names like flat@0
    RODI_OCR_VARIANTS       direct kinds (default gray,flat,emboss,inv,tophat)
    RODI_OCR_ROTATIONS      direct rotations (default 0; -4,0,4 = the old 3-angle ensemble)
    RODI_OCR_TILES=0        disable the half-width tiles
    RODI_OCR_MIN_SCORE      rec score floor (default 0.3)
    RODI_OCR_CUDA=1         onnxruntime CUDA EP (needs onnxruntime-gpu; optional, untested)
    RODI_L2_DEBUG_DIR       write <stem>_wheel.png / <stem>_strip.png here
    RODI_L2_ORACLE_GEOMETRY eval only: geometry.json from the synthetic wheel generator
"""

from __future__ import annotations

import json
import os
import threading
import time
from typing import Any

import cv2
import numpy as np

from . import preprocess as P

MODEL = "rapidocr (PP-OCR onnx, not loaded)"
_engine = None
_lock = threading.Lock()

# tiles must overlap by more than the longest string (size+load/speed ~ 1.7 strip heights)
TILE_ASPECT, TILE_OVERLAP = 8.0, 0.5


def _env_list(name: str, default: str) -> list[str]:
    return [x.strip() for x in os.environ.get(name, default).split(",") if x.strip()]


def _get_engine():
    global _engine, MODEL
    with _lock:
        if _engine is None:
            try:
                from rapidocr import RapidOCR  # ocr extra
            except ImportError as e:  # worker installed without the ocr extra
                raise NotImplementedError("install the worker 'ocr' extra: uv sync --extra ocr") from e
            params: dict[str, Any] = {
                "Global.log_level": "error",
                "Global.text_score": float(os.environ.get("RODI_OCR_MIN_SCORE", "0.3")),
            }
            if os.environ.get("RODI_OCR_CUDA") == "1":
                params["EngineConfig.onnxruntime.use_cuda"] = True
            _engine = RapidOCR(params=params)
            try:
                from rapidocr import __version__ as v  # type: ignore
            except Exception:  # pragma: no cover
                v = "?"
            dev = "cuda" if os.environ.get("RODI_OCR_CUDA") == "1" else "cpu"
            MODEL = f"rapidocr-{v} PP-OCR onnx {dev}; direct={','.join(P.kinds_from_env())}; unwrap=auto"
        return _engine


# ----------------------------------------------------------------------------- direct ensemble (A)


def _rows(boxes, txts, scores) -> list[tuple[str, float, np.ndarray]]:
    """Group detected boxes into text rows (vertical-overlap clustering), join left-to-right."""
    items = []
    for b, t, s in zip(boxes, txts, scores):
        b = np.asarray(b, np.float64).reshape(4, 2)
        items.append((b[:, 0].min(), b[:, 1].min(), b[:, 1].max(), t, float(s), b))
    items.sort(key=lambda it: (it[1] + it[2]) / 2)
    rows: list[list[tuple]] = []
    for it in items:
        for row in rows:
            ry0 = np.mean([r[1] for r in row])
            ry1 = np.mean([r[2] for r in row])
            ov = min(ry1, it[2]) - max(ry0, it[1])
            if ov > 0.5 * min(ry1 - ry0, it[2] - it[1]):
                row.append(it)
                break
        else:
            rows.append([it])
    out = []
    for row in rows:
        if len(row) < 2:
            continue
        row.sort(key=lambda r: r[0])
        text = " ".join(r[3] for r in row)
        w = np.array([max(len(r[3]), 1) for r in row], np.float64)
        score = float(np.dot(w, [r[4] for r in row]) / w.sum())
        pts = np.vstack([r[5] for r in row])
        x0, y0 = pts.min(axis=0)
        x1, y1 = pts.max(axis=0)
        out.append((text, score, np.array([[x0, y0], [x1, y0], [x1, y1], [x0, y1]])))
    return out


def ocr_variant(engine, v: P.Variant, image_name: str) -> list[dict[str, Any]]:
    res = engine(v.img)
    if res is None or res.txts is None or len(res.txts) == 0:
        return []
    lines = []
    for b, t, s in zip(res.boxes, res.txts, res.scores):
        if not str(t).strip():
            continue
        lines.append({"text": str(t), "score": round(float(s), 4), "variant": v.name, "image": image_name,
                      "box": P.unmap_box(b, v.M)})
    for t, s, b in _rows(res.boxes, res.txts, res.scores):
        lines.append({"text": t, "score": round(s, 4), "variant": v.name + "+row", "image": image_name,
                      "box": P.unmap_box(b, v.M)})
    return lines


def direct_variants(img: np.ndarray, wheel_used: bool) -> list[P.Variant]:
    vs = P.make_variants(img)
    if os.environ.get("RODI_OCR_TILES", "1") == "1":
        vs += P.make_tiles(vs)
    if wheel_used:
        keep = _env_list("RODI_L2_WHEEL_DIRECT", "all")
        if keep != ["all"]:
            vs = [v for v in vs if v.name in keep]
    return vs


# ----------------------------------------------------------------------------- unwrap path (B)


def read_strip_lines(engine, gray: np.ndarray, wh: P.Wheel, image: str, debug_dir: str | None) -> tuple[list[dict], dict]:
    """Unwrap + OCR one wheel. Returns (lines in strip reading order, geometry info)."""
    strip = P.unwrap_annulus(gray, wh)
    lines: list[dict] = []
    variants = P.enhance_variants(strip.img, strip.valid_cols)
    want = _env_list("RODI_L2_UNWRAP_VARIANTS", "flat,inv")
    sh, sw = strip.img.shape
    for vname, vimg in variants.items():
        if vname not in want:
            continue
        for orient in ("out", "in"):
            # "in": text written with tops toward the hub reads right->left upside-down in the strip
            simg = vimg if orient == "out" else cv2.rotate(vimg, cv2.ROTATE_180)
            valid = strip.valid_cols if orient == "out" else strip.valid_cols[::-1]
            mosaic, tiles = P.tiles_mosaic(simg, valid, tile_aspect=TILE_ASPECT, overlap=TILE_OVERLAP)
            if not tiles:
                continue
            res = engine(cv2.cvtColor(mosaic, cv2.COLOR_GRAY2BGR), use_cls=False)
            if res is None or res.boxes is None or res.txts is None:
                continue
            dets = []
            for box, txt, sc in zip(res.boxes, res.txts, res.scores):
                box = np.asarray(box, np.float32)
                yc = float(box[:, 1].mean())
                ti = max(0, min(len(tiles) - 1, int(yc // (sh + 16))))
                x0, y0, tw = tiles[ti]
                lx0, lx1 = float(box[:, 0].min()), float(box[:, 0].max())
                # cut by a tile border: the overlapping neighbour tile holds the whole text
                if (lx0 < 3 and x0 > 0) or (lx1 > tw - 3 and x0 + tw < simg.shape[1]):
                    continue
                dets.append((x0 + lx0, x0 + lx1, box[:, 0] + x0, box[:, 1] - y0, str(txt), float(sc)))
            # the same text seen in two overlapping tiles: keep the better read
            dets.sort(key=lambda d: -(d[5] * len(d[4])))
            kept = []
            for d in dets:
                if all(min(d[1], k[1]) - max(d[0], k[0]) < 0.5 * min(d[1] - d[0], k[1] - k[0]) for k in kept):
                    kept.append(d)
            kept.sort(key=lambda d: d[0])  # reading order along the strip
            for _gx0, _gx1, bx, by, txt, sc in kept:
                if not txt.strip():
                    continue
                if orient == "in":
                    bx, by = sw - 1 - bx, sh - 1 - by
                ix, iy = P.strip_to_image(strip, bx, by)
                lines.append({"text": txt, "score": round(sc, 4), "variant": f"unwrap:{vname}:{orient}",
                              "image": image, "box": np.round(np.stack([ix, iy], 1), 1).tolist()})
    info = {"strip_px": [int(sw), int(sh)]}
    if debug_dir:
        stem = os.path.splitext(os.path.basename(image))[0]
        cv2.imwrite(os.path.join(debug_dir, f"{stem}_strip.png"), variants["flat"])
    return lines, info


def _oracle(name: str) -> P.Wheel | None:
    stem = os.path.splitext(os.path.basename(name))[0]
    with open(os.environ["RODI_L2_ORACLE_GEOMETRY"]) as f:
        g = json.load(f).get(stem)
    if g is None:
        return None
    a, b, ang = g["b_y"], g["a_x"], g["angle_deg"] + 90.0  # canonical a = major
    if g["a_x"] > g["b_y"]:
        a, b, ang = g["a_x"], g["b_y"], g["angle_deg"]
    return P.Wheel(g["cx"], g["cy"], a, b, ang % 180, g["s_tyre"], 1, 1, 0, 1, "oracle")


# ----------------------------------------------------------------------------- entry point


def read_sidewall(images: list[tuple[str, bytes]]) -> dict[str, Any]:
    t_all = time.perf_counter()
    engine = _get_engine()
    tm = {"load": (time.perf_counter() - t_all) * 1000, "decode": 0.0, "geometry": 0.0, "unwrap_ocr": 0.0, "direct_ocr": 0.0}
    mode = os.environ.get("RODI_L2_MODE", "auto")
    min_wheel = float(os.environ.get("RODI_L2_MIN_WHEEL_SCORE", "0.6"))
    debug_dir = os.environ.get("RODI_L2_DEBUG_DIR")
    if debug_dir:
        os.makedirs(debug_dir, exist_ok=True)
    lines: list[dict[str, Any]] = []
    geometry: list[dict[str, Any]] = []
    warnings: list[str] = []
    for name, data in images:
        t0 = time.perf_counter()
        try:
            img = P.decode_upright(data)
        except ValueError:
            warnings.append(f"UNDECODABLE_IMAGE:{name}")
            continue
        tm["decode"] += (time.perf_counter() - t0) * 1000
        h, w = img.shape[:2]
        if max(h, w) < 300:
            warnings.append(f"LOW_RESOLUTION:{name}")

        t0 = time.perf_counter()
        wh = None
        if mode != "direct":
            wh = _oracle(name) if os.environ.get("RODI_L2_ORACLE_GEOMETRY") else P.find_wheel(img)
        tm["geometry"] += (time.perf_counter() - t0) * 1000
        used = wh is not None and wh.score >= min_wheel
        g: dict[str, Any] = {"image": name, "wheel": wh.to_json() if wh else None, "used": used}
        if used:
            t0 = time.perf_counter()
            ls, info = read_strip_lines(engine, cv2.cvtColor(img, cv2.COLOR_BGR2GRAY), wh, name, debug_dir)
            tm["unwrap_ocr"] += (time.perf_counter() - t0) * 1000
            lines += ls
            g.update(info)
            # glyphs are ~0.085 x rim radius on passenger tyres; PP-OCR needs >= ~15 px
            if 0.085 * wh.a < 15:
                warnings.append(f"LOW_RESOLUTION:{name}")
            if debug_dir:
                stem = os.path.splitext(os.path.basename(name))[0]
                cv2.imwrite(os.path.join(debug_dir, f"{stem}_wheel.png"), P.draw_wheel(img, wh))
        geometry.append(g)

        if mode != "unwrap":
            t0 = time.perf_counter()
            for v in direct_variants(img, used):
                lines.extend(ocr_variant(engine, v, name))
            tm["direct_ocr"] += (time.perf_counter() - t0) * 1000
    if not lines:
        warnings.append("NO_TEXT_DETECTED")
    tm["total"] = (time.perf_counter() - t_all) * 1000
    return {"lines": lines, "geometry": geometry, "timings_ms": {k: round(v, 1) for k, v in tm.items()},
            "warnings": sorted(set(warnings), key=warnings.index)}


# ----------------------------------------------------------------------------- licence plate


def read_plate(images: list[tuple[str, bytes]]) -> dict[str, Any]:
    """Licence plate (new-inspection screen): flat, high-contrast, straight text, so one plain
    gray pass at 0 deg, plus a flattened pass only when that finds nothing (shadow, glare).
    The sidewall ensemble (5 kinds + tiles, x3 with RODI_OCR_ROTATIONS=-4,0,4) is ~10x the work for no gain here.
    Same response shape as read_sidewall; Go applies the plate grammar (internal/plate)."""
    t_all = time.perf_counter()
    engine = _get_engine()
    tm = {"load": (time.perf_counter() - t_all) * 1000, "decode": 0.0, "ocr": 0.0}
    lines: list[dict[str, Any]] = []
    warnings: list[str] = []
    for name, data in images:
        t0 = time.perf_counter()
        try:
            img = P.decode_upright(data)
        except ValueError:
            warnings.append(f"UNDECODABLE_IMAGE:{name}")
            continue
        tm["decode"] += (time.perf_counter() - t0) * 1000
        t0 = time.perf_counter()
        for kind in ("gray", "flat"):
            found = [ln for v in P.make_variants(img, (kind,), (0.0,)) for ln in ocr_variant(engine, v, name)]
            lines += found
            if found:
                break
        tm["ocr"] += (time.perf_counter() - t0) * 1000
    if not lines:
        warnings.append("NO_TEXT_DETECTED")
    tm["total"] = (time.perf_counter() - t_all) * 1000
    return {"lines": lines, "timings_ms": {k: round(v, 1) for k, v in tm.items()},
            "warnings": sorted(set(warnings), key=warnings.index)}
