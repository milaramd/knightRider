"""HTTP surface of the inference worker.

Contract mirrored by internal/infer/client.go (Go). Keep both in sync.

    GET  /health          -> {"status": "ready"|"loading", "device": "cuda"|"cpu", "models": {...}}
    POST /ocr/sidewall    multipart images[]            -> {"lines": [...], "timings_ms": {}, "warnings": []}
    POST /ocr/plate       multipart images[]            -> same shape, one fast pass (licence plate)
    POST /tread/measure   multipart images[], meta JSON -> {"method": str, "zones": [...]}
    POST /damage/detect   multipart frames[], meta JSON -> {"detections": [...], "views": [...], "parts": [...]}
    POST /embed           multipart images[]            -> {"model": str, "dim": int, "vectors": [[...]]}  (L5 YOLO proposer)
    POST /video/cues      multipart video, meta {"fps"} -> per-frame classical cues (L5 option C, frames.py)

Run:  uv run uvicorn rodi_worker.main:app --host 127.0.0.1 --port 8090
Rules:
  * Stateless. No DB, no files kept after the request (except optional debug dir).
  * Never decide business logic (status, recommendations, L/R naming): Go does that.
  * Side hints must come from vehicle-frame geometry, never from dataset L/R labels.
"""

from __future__ import annotations

import json
import os
import time
from typing import Any

from fastapi import FastAPI, File, Form, HTTPException, UploadFile

from . import ocr, tread, damage, embed, frames

app = FastAPI(title="rodi-worker", version="0.1.0")
_STARTED = time.time()


def _device() -> str:
    try:  # torch is optional (gpu extra)
        import torch  # type: ignore

        return "cuda" if torch.cuda.is_available() else "cpu"
    except Exception:
        return "cpu"


@app.get("/health")
def health() -> dict[str, Any]:
    return {
        "status": "ready",
        "device": _device(),
        "uptime_s": round(time.time() - _STARTED, 1),
        "models": {"ocr": ocr.MODEL, "tread": tread.METHOD, "damage": damage.MODEL, "cues": frames.VERSION, **{f"l5_{k}": v for k, v in damage.status().items()}},
        "use_cloud": os.environ.get("RODI_USE_CLOUD") == "1",
    }


async def _read(files: list[UploadFile]) -> list[tuple[str, bytes]]:
    return [(f.filename or f"img{i}", await f.read()) for i, f in enumerate(files)]


def _meta(meta: str | None) -> dict[str, Any]:
    if not meta:
        return {}
    try:
        return json.loads(meta)
    except json.JSONDecodeError as e:
        raise HTTPException(400, f"bad meta JSON: {e}") from e


@app.post("/ocr/sidewall")
async def ocr_sidewall(images: list[UploadFile] = File(...)) -> dict[str, Any]:
    try:
        return ocr.read_sidewall(await _read(images))
    except NotImplementedError as e:
        raise HTTPException(501, f"ocr not implemented: {e}") from e


@app.post("/ocr/plate")
async def ocr_plate(images: list[UploadFile] = File(...)) -> dict[str, Any]:
    try:
        return ocr.read_plate(await _read(images))
    except NotImplementedError as e:
        raise HTTPException(501, f"ocr not implemented: {e}") from e


@app.post("/tread/measure")
async def tread_measure(images: list[UploadFile] = File(...), meta: str | None = Form(None)) -> dict[str, Any]:
    try:
        return tread.measure(await _read(images), _meta(meta))
    except NotImplementedError as e:
        raise HTTPException(501, f"tread not implemented: {e}") from e


@app.post("/damage/detect")
async def damage_detect(frames: list[UploadFile] = File(...), meta: str | None = Form(None)) -> dict[str, Any]:
    try:
        return damage.detect(await _read(frames), _meta(meta))
    except NotImplementedError as e:
        raise HTTPException(501, f"damage not implemented: {e}") from e
    except ValueError as e:
        raise HTTPException(400, str(e)) from e


@app.post("/embed")
async def embed_crops(images: list[UploadFile] = File(...)) -> dict[str, Any]:
    """L5 YOLO proposer: crop embeddings (DINOv2, colour-histogram fallback)."""
    try:
        return embed.embed(await _read(images))
    except ValueError as e:
        raise HTTPException(400, str(e)) from e


@app.post("/video/cues")
async def video_cues(video: UploadFile = File(...), meta: str | None = Form(None)) -> dict[str, Any]:
    """L5 option C: per-frame cues; Go maps them to vehicle-frame views."""
    import tempfile

    m = _meta(meta)
    suffix = os.path.splitext(video.filename or "v.mp4")[1] or ".mp4"
    with tempfile.NamedTemporaryFile(suffix=suffix) as tmp:  # stateless: deleted on exit
        tmp.write(await video.read())
        tmp.flush()
        try:
            out = frames.analyse(tmp.name, float(m.get("fps", 4.0)))
        except ValueError as e:
            raise HTTPException(422, str(e)) from e
    out["video"] = video.filename or out["video"]
    return out
