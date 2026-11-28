"""L3 option A printed targets: single source of truth for the geometry.

Used by: the measurement (tread.py), the printable asset generator
(tools/l3/make_assets.py) and the synthetic renderer (tools/l3/sim/).
Change a number here => regenerate the assets and re-run the simulation.

All units are millimetres. Target frame: X to the right along the bottom
edge, Y up, origin at the middle of the bottom (measurement) edge, Z out of
the printed face (towards the camera).

A1 "profile card" (tangent-profile card)
    A6 landscape (148 x 105 mm) printed face, folded along y=0: the lower
    30 mm (y in [-30, 0]) is the flap that rests on the tread behind the
    crest; the face (y in [0, 75]) stands vertically, its fold line touching
    the rib tops at the crest. +X points to the tyre's OUTER side (DOT/size
    text); an arrow on the card says so.

A2 "depth stick"
    A 30 x 90 mm laminated strip. Its bottom edge (y=0) rests on the groove
    floor, its face along the groove, leaning on the groove wall nearest the
    camera. The rib top occludes the lower part of the strip; depth = height
    of the occlusion line above y=0.
"""

from __future__ import annotations

from dataclasses import dataclass, field

ARUCO_DICT = "DICT_4X4_50"  # cv2.aruco.DICT_4X4_50; 4x4 data bits + 1-cell black border = 6x6 cells
MARKER_MM = 20.0

MAGENTA_RGB = (230, 0, 140)  # printed band on the fold line; bright in R/B, dark in G


@dataclass(frozen=True)
class Marker:
    id: int
    cx: float  # centre, target frame (mm)
    cy: float
    size: float = MARKER_MM

    def corners(self) -> list[tuple[float, float]]:
        """ArUco corner order (TL, TR, BR, BL) as seen on the printed face, Y up."""
        h = self.size / 2
        return [
            (self.cx - h, self.cy + h),
            (self.cx + h, self.cy + h),
            (self.cx + h, self.cy - h),
            (self.cx - h, self.cy - h),
        ]


@dataclass(frozen=True)
class Target:
    name: str
    width: float
    face_height: float
    flap: float  # part below y=0 (folded back / not used for measuring)
    markers: tuple[Marker, ...]
    band_height: float = 0.0  # magenta band on y in [0, band_height]
    meta: dict = field(default_factory=dict)

    @property
    def ids(self) -> set[int]:
        return {m.id for m in self.markers}


PROFILE_CARD = Target(
    name="profile_card",
    width=148.0,
    face_height=75.0,
    flap=30.0,
    band_height=2.5,
    markers=(
        Marker(0, -52.0, 18.0),
        Marker(1, 52.0, 18.0),
        Marker(2, -52.0, 54.0),
        Marker(3, 52.0, 54.0),
    ),
    meta={"outer_is": "+X"},
)

DEPTH_STICK = Target(
    name="aruco_stick",
    width=30.0,
    face_height=90.0,
    flap=0.0,
    band_height=0.0,
    markers=(Marker(10, 0.0, 33.0), Marker(11, 0.0, 66.0)),
    meta={"measure_zone_y": (0.0, 20.0), "measure_zone_x": (-10.0, 10.0)},
)

TARGETS = (PROFILE_CARD, DEPTH_STICK)


def target_for_ids(ids: set[int]) -> Target | None:
    """Pick the target with most detected markers (>=2 needed for a homography with 8 points)."""
    best, n_best = None, 0
    for t in TARGETS:
        n = len(t.ids & ids)
        if n > n_best:
            best, n_best = t, n
    return best if n_best >= 2 else None


def target_texture(t: Target, px_per_mm: float = 20.0):
    """BGR raster (numpy uint8) of the printed face, y in [0, face_height], row 0 = top.

    Markers and magenta band only (the printed text/ruler sit outside the
    measuring rows). Used by the synthetic renderer and the worker tests.
    """
    import cv2
    import numpy as np

    W = int(round(t.width * px_per_mm))
    H = int(round(t.face_height * px_per_mm))
    tex = np.full((H, W, 3), 238, np.uint8)
    d = cv2.aruco.getPredefinedDictionary(getattr(cv2.aruco, ARUCO_DICT))

    def box(x0, y0, x1, y1, bgr):  # plane mm, y up
        c0 = int(round((x0 + t.width / 2) * px_per_mm))
        c1 = int(round((x1 + t.width / 2) * px_per_mm))
        r0 = int(round((t.face_height - y1) * px_per_mm))
        r1 = int(round((t.face_height - y0) * px_per_mm))
        tex[max(0, r0) : max(0, r1), max(0, c0) : max(0, c1)] = bgr

    if t.band_height > 0:
        r, g, b = MAGENTA_RGB
        box(-t.width / 2, 0, t.width / 2, t.band_height, (b, g, r))
    for m in t.markers:
        bits = d.generateImageMarker(m.id, 6)  # 6x6 incl. border, 255 = white
        cell = m.size / 6
        x0, y1 = m.cx - m.size / 2, m.cy + m.size / 2
        for i in range(6):
            for j in range(6):
                if bits[i, j] < 128:
                    box(x0 + j * cell, y1 - (i + 1) * cell, x0 + (j + 1) * cell, y1 - i * cell, (18, 18, 18))
    return tex
