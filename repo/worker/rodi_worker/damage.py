"""L5 option B per-frame perception: car-part masks + damage candidates (local YOLO).

meta: {"video": "elisenda.mp4", "frame_t_s": [0.0, 0.25, ...], "min_score": 0.25,
       "want_parts": true, "track": true, "use_cloud": false}

Frames must be ONE ordered sequence at a fixed rate (Go samples at 4 fps) so
ByteTrack ids are meaningful. Response (see internal/infer/client.go):

    {"detections": [{"frame": 12, "bbox": [x, y, w, h], "class": "dent", "type": "DENT",
                     "score": 0.61, "track_id": 3, "model": "damage.pt"}],
     "parts": [{"frame": 12, "class": "front_door", "score": 0.9, "bbox": [...],
                "poly": [[x, y], ...]}],
     "views": [], "models": {...}, "timings_ms": {...}, "warnings": [...]}

All coordinates are normalised 0..1. The worker decides NOTHING: part classes
are side-agnostic types; viewpoint, left/right, part assignment, persistence and
dedup are done in Go (internal/intake). "views" stays empty on purpose.

Weights (git-ignored, see worker/train/):
    RODI_PARTS_WEIGHTS   default worker/models/parts.pt   (YOLO11n-seg on Carparts-seg types)
    RODI_DAMAGE_WEIGHTS  default worker/models/damage.pt  (YOLO11s-seg on CarDD)
    RODI_L5_IMGSZ        default 640
    RODI_L5_DEVICE       default: cuda:0 if available else cpu
"""

from __future__ import annotations

import os
import threading
import time
from pathlib import Path
from typing import Any

import numpy as np

MODEL = "yolo11-seg parts + cardd (L5-B)"

_MODELS_DIR = Path(__file__).resolve().parents[1] / "models"
_lock = threading.Lock()  # one GPU job at a time; trackers are stateful
_cache: dict[str, Any] = {}


def _weights(kind: str) -> Path:
    env = {"parts": "RODI_PARTS_WEIGHTS", "damage": "RODI_DAMAGE_WEIGHTS"}[kind]
    return Path(os.environ.get(env, str(_MODELS_DIR / f"{kind}.pt")))


def _device() -> str:
    d = os.environ.get("RODI_L5_DEVICE")
    if d:
        return d
    try:
        import torch

        return "cuda:0" if torch.cuda.is_available() else "cpu"
    except Exception:
        return "cpu"


def _load(kind: str):
    """Return a YOLO model or None if weights are missing (never raises)."""
    if kind in _cache:
        return _cache[kind]
    p = _weights(kind)
    m = None
    if p.exists():
        from ultralytics import YOLO  # lazy: heavy import, optional extra

        m = YOLO(str(p))
    _cache[kind] = m
    return m


def status() -> dict[str, str]:
    return {k: (_weights(k).name if _weights(k).exists() else "missing") for k in ("parts", "damage")}


def decode(frames: list[tuple[str, bytes]]) -> list[np.ndarray]:
    import cv2

    out = []
    for name, b in frames:
        img = cv2.imdecode(np.frombuffer(b, np.uint8), cv2.IMREAD_COLOR)
        if img is None:
            raise ValueError(f"cannot decode frame {name}")
        out.append(img)
    return out


def simplify_poly(xy: np.ndarray, w: int, h: int, max_pts: int = 32) -> list[list[float]]:
    """Simplify a pixel contour to <= max_pts points, normalised to 0..1."""
    import cv2

    if xy is None or len(xy) < 3:
        return []
    c = xy.astype(np.float32).reshape(-1, 1, 2)
    peri = cv2.arcLength(c, True)
    eps = 0.005 * peri
    approx = cv2.approxPolyDP(c, eps, True)
    while len(approx) > max_pts:
        eps *= 1.5
        approx = cv2.approxPolyDP(c, eps, True)
    return [[round(float(x) / w, 4), round(float(y) / h, 4)] for x, y in approx.reshape(-1, 2)]


def _xywhn(b: np.ndarray, w: int, h: int) -> list[float]:
    x0, y0, x1, y1 = (float(v) for v in b)
    return [round(x0 / w, 4), round(y0 / h, 4), round((x1 - x0) / w, 4), round((y1 - y0) / h, 4)]


def _parts(model, imgs: list[np.ndarray], imgsz: int, conf: float) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    bs = 16
    for s in range(0, len(imgs), bs):
        res = model.predict(imgs[s : s + bs], imgsz=imgsz, conf=conf, device=_device(), verbose=False, retina_masks=False)
        for k, r in enumerate(res):
            h, w = r.orig_shape
            if r.boxes is None or len(r.boxes) == 0:
                continue
            polys = r.masks.xy if r.masks is not None else [None] * len(r.boxes)
            for i in range(len(r.boxes)):
                out.append({
                    "frame": s + k,
                    "class": r.names[int(r.boxes.cls[i])],
                    "score": round(float(r.boxes.conf[i]), 3),
                    "bbox": _xywhn(r.boxes.xyxy[i].cpu().numpy(), w, h),
                    "poly": simplify_poly(polys[i], w, h),
                })
    return out


def _reset_trackers(model) -> None:
    pred = getattr(model, "predictor", None)
    for t in getattr(pred, "trackers", None) or []:
        t.reset()


def _damage(model, imgs: list[np.ndarray], imgsz: int, conf: float, track: bool, name: str) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    if track:
        _reset_trackers(model)
    for f, img in enumerate(imgs):
        if track:
            r = model.track(img, persist=True, tracker="bytetrack.yaml", imgsz=imgsz, conf=conf,
                            device=_device(), verbose=False)[0]
        else:
            r = model.predict(img, imgsz=imgsz, conf=conf, device=_device(), verbose=False)[0]
        h, w = r.orig_shape
        if r.boxes is None:
            continue
        ids = r.boxes.id
        for i in range(len(r.boxes)):
            cls = r.names[int(r.boxes.cls[i])]
            out.append({
                "frame": f,
                "bbox": _xywhn(r.boxes.xyxy[i].cpu().numpy(), w, h),
                "class": cls,
                "type": cls.upper(),  # raw; Go maps classes to schema types
                "score": round(float(r.boxes.conf[i]), 3),
                "track_id": int(ids[i]) if ids is not None else 0,
                "model": name,
            })
    if track:
        _reset_trackers(model)
    return out


def detect(frames: list[tuple[str, bytes]], meta: dict[str, Any]) -> dict[str, Any]:
    t0 = time.perf_counter()
    imgs = decode(frames)
    imgsz = int(os.environ.get("RODI_L5_IMGSZ", "640"))
    conf = float(meta.get("min_score", 0.25))
    resp: dict[str, Any] = {"detections": [], "views": [], "parts": [], "models": status(),
                            "timings_ms": {"decode": round((time.perf_counter() - t0) * 1000, 1)}, "warnings": []}
    resp["models"]["device"] = _device()
    with _lock:
        if meta.get("want_parts", True):
            pm = _load("parts")
            if pm is None:
                resp["warnings"].append(f"parts weights missing ({_weights('parts')}): no viewpoint/part masks")
            else:
                t = time.perf_counter()
                resp["parts"] = _parts(pm, imgs, imgsz, 0.35)
                resp["timings_ms"]["parts"] = round((time.perf_counter() - t) * 1000, 1)
        dm = _load("damage")
        if dm is None:
            resp["warnings"].append(f"damage weights missing ({_weights('damage')}): no damage proposals")
        else:
            t = time.perf_counter()
            resp["detections"] = _damage(dm, imgs, imgsz, conf, bool(meta.get("track", True)), _weights("damage").name)
            resp["timings_ms"]["damage"] = round((time.perf_counter() - t) * 1000, 1)
    resp["timings_ms"]["total"] = round((time.perf_counter() - t0) * 1000, 1)
    resp["timings_ms"]["n_frames"] = len(imgs)
    return resp
