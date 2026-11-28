"""Crop embeddings for L5 dedup and check-in/check-out matching (option B).

Primary: DINOv2 ViT-S/14 (Apache-2.0, facebookresearch/dinov2), CLS token,
L2-normalised, 384-d. Preferred: a local clone in RODI_DINOV2_REPO (weights are
fetched once from dl.fbaipublicfiles.com and cached). Otherwise torch.hub over
GitHub, which returned HTTP 403 behind the build-box proxy. Fallback when torch/DINOv2 is unavailable: an HSV colour
histogram + 16x16 grey thumbnail (768-d). The response names the model so Go
never compares vectors from different models.

    RODI_DINOV2=off     force the fallback
    RODI_DINOV2_REPO    local clone of facebookresearch/dinov2 (torch.hub source="local")
"""

from __future__ import annotations

import os
import threading
from typing import Any

import numpy as np

_lock = threading.Lock()
_state: dict[str, Any] = {}


def _dinov2():
    if "model" in _state:
        return _state["model"]
    m = None
    if os.environ.get("RODI_DINOV2", "on") != "off":
        try:
            import torch

            repo = os.environ.get("RODI_DINOV2_REPO")
            if repo:
                m = torch.hub.load(repo, "dinov2_vits14", source="local")
            else:
                # ":main" skips torch.hub's branch probe (github.com/.../tree/main), which
                # some proxies reject; weights come from dl.fbaipublicfiles.com.
                m = torch.hub.load("facebookresearch/dinov2:main", "dinov2_vits14", trust_repo=True, skip_validation=True)
            dev = "cuda" if torch.cuda.is_available() else "cpu"
            m = m.to(dev).eval()
            _state["device"] = dev
        except Exception as e:  # offline, no torch, ...
            _state["error"] = f"{type(e).__name__}: {e}"[:200]
            m = None
    _state["model"] = m
    return m


def colorhist(img: np.ndarray) -> np.ndarray:
    import cv2

    hsv = cv2.cvtColor(img, cv2.COLOR_BGR2HSV)
    h = cv2.calcHist([hsv], [0, 1, 2], None, [8, 8, 8], [0, 180, 0, 256, 0, 256]).flatten()
    h = h / max(h.sum(), 1.0)
    g = cv2.resize(cv2.cvtColor(img, cv2.COLOR_BGR2GRAY), (16, 16), interpolation=cv2.INTER_AREA).astype(np.float32).flatten()
    g = (g - g.mean()) / (g.std() + 1e-6) / 16.0
    v = np.concatenate([np.sqrt(h), g]).astype(np.float32)
    return v / (np.linalg.norm(v) + 1e-9)


def embed(images: list[tuple[str, bytes]]) -> dict[str, Any]:
    import cv2

    imgs = []
    for name, b in images:
        im = cv2.imdecode(np.frombuffer(b, np.uint8), cv2.IMREAD_COLOR)
        if im is None:
            raise ValueError(f"cannot decode {name}")
        imgs.append(im)
    with _lock:
        m = _dinov2()
        if m is None:
            vecs = [colorhist(im) for im in imgs]
            return {"model": "colorhist-fallback", "dim": int(vecs[0].shape[0]) if vecs else 0,
                    "vectors": [v.round(5).tolist() for v in vecs], "warning": _state.get("error", "disabled")}
        import torch

        mean = np.array([0.485, 0.456, 0.406], np.float32)
        std = np.array([0.229, 0.224, 0.225], np.float32)
        batch = []
        for im in imgs:
            rgb = cv2.cvtColor(cv2.resize(im, (224, 224), interpolation=cv2.INTER_AREA), cv2.COLOR_BGR2RGB)
            batch.append(((rgb.astype(np.float32) / 255.0 - mean) / std).transpose(2, 0, 1))
        with torch.inference_mode():
            x = torch.from_numpy(np.stack(batch)).to(_state["device"])
            f = torch.nn.functional.normalize(m(x), dim=-1).cpu().numpy()
    return {"model": "dinov2_vits14", "dim": int(f.shape[1]), "vectors": [v.round(5).tolist() for v in f]}
