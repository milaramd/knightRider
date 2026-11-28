"""L3 tread measurement (pixels -> raw mm). Calibration, status and zone logic live in Go.

meta: {"method": "aruco_gauge"|"eur1_coin"|"profile_card"|"wearbar"|"auto",
       "zones": ["INNER"|"CENTER"|"OUTER"|"" per image], "debug": bool}

Response shape:
    {"method": "aruco_gauge",
     "zones": [{"image": "t_inner.jpg", "zone": "INNER", "mm": 4.3, "confidence": 0.8,
                "reference": "ARUCO_GAUGE", "debug_png_b64": "...", "warnings": []}]}
"""

from __future__ import annotations

from typing import Any

METHOD = "stub"


def measure(images: list[tuple[str, bytes]], meta: dict[str, Any]) -> dict[str, Any]:
    raise NotImplementedError("see docs/02-unified/LEVEL-BRIEFS.md#l3")
