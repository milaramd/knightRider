"""L5 per-frame perception: damage candidates + vehicle-frame viewpoint.

meta: {"video": "elisenda.mp4", "frame_t_s": [0.0, 0.5, ...], "use_cloud": bool,
       "min_score": 0.25, "want_parts": true}

Response shape:
    {"detections": [{"frame": 12, "bbox": [x, y, w, h], "type": "DENT", "score": 0.61,
                     "part_hint": "BUMPER_REAR", "side_hint": "RIGHT", "model": "yolo11s-seg-cardd",
                     "rationale": "..."}],
     "views": [{"frame": 12, "view": "REAR_RIGHT", "score": 0.9}]}

side_hint/view MUST use the vehicle frame (front on screen-left while facing a side => LEFT side).
"""

from __future__ import annotations

from typing import Any

MODEL = "stub"


def detect(frames: list[tuple[str, bytes]], meta: dict[str, Any]) -> dict[str, Any]:
    raise NotImplementedError("see docs/02-unified/LEVEL-BRIEFS.md#l5")
