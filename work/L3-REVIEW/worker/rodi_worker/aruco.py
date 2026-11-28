"""ArUco detection, plane homography and camera pose for the L3 printed targets.

Pure geometry on top of cv2.aruco. No business logic.
"""

from __future__ import annotations

import io
from dataclasses import dataclass

import cv2
import numpy as np

from .l3_targets import ARUCO_DICT, Target, target_for_ids

_DICT = cv2.aruco.getPredefinedDictionary(getattr(cv2.aruco, ARUCO_DICT))


def _detector(win: int) -> cv2.aruco.ArucoDetector:
    p = cv2.aruco.DetectorParameters()
    p.cornerRefinementMethod = cv2.aruco.CORNER_REFINE_SUBPIX
    p.cornerRefinementWinSize = int(max(3, win))
    p.cornerRefinementMaxIterations = 60
    p.cornerRefinementMinAccuracy = 0.01
    p.adaptiveThreshWinSizeMax = 53
    p.minMarkerPerimeterRate = 0.02
    return cv2.aruco.ArucoDetector(_DICT, p)


@dataclass
class PlaneFix:
    target: Target
    ids: list[int]
    H: np.ndarray  # 3x3, target-plane mm (X, Y) -> image px
    Hinv: np.ndarray  # image px -> target-plane mm
    reproj_rms_px: float
    px_per_mm: float  # local scale at the bottom markers
    K: np.ndarray  # assumed intrinsics
    focal_source: str
    rvec: np.ndarray
    tvec: np.ndarray
    cam_center: np.ndarray  # camera centre in target frame (mm), Z>0 in front of the face
    img_pts: np.ndarray
    obj_pts: np.ndarray


def focal_from_exif(data: bytes, w: int, h: int) -> float | None:
    """f in px from EXIF FocalLengthIn35mmFormat (35 mm equivalent is defined on the 43.27 mm diagonal)."""
    try:
        from PIL import Image

        im = Image.open(io.BytesIO(data))
        exif = im.getexif()
        sub = exif.get_ifd(0x8769) if hasattr(exif, "get_ifd") else {}
        f35 = sub.get(41989) or exif.get(41989)
        if f35:
            return float(f35) / 43.27 * float(np.hypot(w, h))
    except Exception:
        return None
    return None


def refine_corners_edges(gray: np.ndarray, c: np.ndarray) -> np.ndarray:
    """Re-locate the 4 corners as intersections of sub-pixel line fits to the marker's outer edges.

    cornerSubPix on a blurred convex black corner is biased (~0.3 px here, which
    moves the camera-height estimate by several mm). Along each side we take the
    50 % crossing of the black-border / white-quiet-zone profile at ~1 px steps
    (central 70 % of the side), fit a line by total least squares and intersect
    neighbouring lines. Falls back to the input if anything is degenerate.
    """
    g = gray.astype(np.float32)
    ctr = c.mean(0)
    side_px = float(np.mean([np.linalg.norm(c[i] - c[(i + 1) % 4]) for i in range(4)]))
    hw = float(np.clip(0.07 * side_px, 2.5, 14.0))  # half profile length (< 1/2 border cell)
    lines = []
    for i in range(4):
        a, b = c[i], c[(i + 1) % 4]
        d = b - a
        L = float(np.linalg.norm(d))
        if L < 8:
            return c
        d /= L
        nrm = np.array([-d[1], d[0]])
        if np.dot(nrm, (a + b) / 2 - ctr) < 0:
            nrm = -nrm  # outward
        ts = np.linspace(0.15, 0.85, max(8, int(0.7 * L)))
        ss = np.linspace(-hw, hw, int(round(4 * hw)) + 1)
        P = a[None, None, :] + (ts[:, None, None] * L) * d[None, None, :] + ss[None, :, None] * nrm[None, None, :]
        mx = P[..., 0].astype(np.float32)
        my = P[..., 1].astype(np.float32)
        prof = cv2.remap(g, mx, my, cv2.INTER_LINEAR, borderMode=cv2.BORDER_REPLICATE)
        q = max(2, len(ss) // 4)
        lo = np.median(prof[:, :q], axis=1)
        hi = np.median(prof[:, -q:], axis=1)
        pts = []
        for k in range(len(ts)):
            if hi[k] - lo[k] < 20:
                continue
            t = 0.5 * (lo[k] + hi[k])
            row = prof[k]
            idx = np.nonzero((row[:-1] < t) & (row[1:] >= t))[0]
            if len(idx) != 1:
                continue
            j = idx[0]
            f = (t - row[j]) / (row[j + 1] - row[j])
            s_star = ss[j] + f * (ss[j + 1] - ss[j])
            pts.append(a + ts[k] * L * d + s_star * nrm)
        if len(pts) < 6:
            return c
        pts = np.asarray(pts)
        m = pts.mean(0)
        _, _, vt = np.linalg.svd(pts - m)
        dirv = vt[0]
        # one robust pass: drop points > 3 MAD from the line
        res = (pts - m) @ np.array([-dirv[1], dirv[0]])
        mad = np.median(np.abs(res)) + 1e-6
        keep = np.abs(res) < 3 * 1.4826 * mad + 0.05
        if keep.sum() >= 6:
            m = pts[keep].mean(0)
            _, _, vt = np.linalg.svd(pts[keep] - m)
            dirv = vt[0]
        lines.append((m, dirv))
    out = np.zeros_like(c)
    for i in range(4):
        (p1, d1), (p0, d0) = lines[i], lines[(i - 1) % 4]  # corner i = side(i-1) x side(i)
        A = np.array([d0, -d1]).T
        if abs(np.linalg.det(A)) < 1e-6:
            return c
        t = np.linalg.solve(A, p1 - p0)
        out[i] = p0 + t[0] * d0
    if np.max(np.linalg.norm(out - c, axis=1)) > 3.0:
        return c
    return out


def detect(img_gray: np.ndarray, edge_refine: bool = True) -> tuple[list[np.ndarray], list[int]]:
    h, w = img_gray.shape[:2]
    corners, ids, _ = _detector(max(3, round(min(h, w) / 400))).detectMarkers(img_gray)
    if ids is None:
        return [], []
    cs = [c.reshape(4, 2).astype(np.float64) for c in corners]
    if edge_refine:
        cs = [refine_corners_edges(img_gray, c) for c in cs]
    return cs, [int(i) for i in ids.ravel()]


def fit_plane(
    img_gray: np.ndarray, focal_px: float | None = None, focal_source: str = "default"
) -> PlaneFix | None:
    corners, ids = detect(img_gray)
    t = target_for_ids(set(ids))
    if t is None:
        return None
    by_id = {m.id: m for m in t.markers}
    obj, img, used = [], [], []
    for c, i in zip(corners, ids):
        if i in by_id and i not in used:
            obj.extend(by_id[i].corners())
            img.extend(c.tolist())
            used.append(i)
    obj_pts = np.asarray(obj, np.float64)
    img_pts = np.asarray(img, np.float64)
    H, _ = cv2.findHomography(obj_pts, img_pts, 0)
    if H is None:
        return None
    proj = cv2.perspectiveTransform(obj_pts.reshape(-1, 1, 2), H).reshape(-1, 2)
    rms = float(np.sqrt(np.mean(np.sum((proj - img_pts) ** 2, axis=1))))
    # local scale: image distance of 1 mm along X at the lowest marker row
    y0 = min(m.cy for m in t.markers if m.id in used)
    p = cv2.perspectiveTransform(np.array([[[0.0, y0]], [[10.0, y0]], [[0.0, y0 + 10.0]]]), H).reshape(-1, 2)
    px_per_mm = float(0.5 * (np.linalg.norm(p[1] - p[0]) + np.linalg.norm(p[2] - p[0])) / 10.0)

    h, w = img_gray.shape[:2]
    if focal_px is None:
        # Phone main cameras are ~24-28 mm equivalent => f ~ 0.75 * long side.
        # Only the second-order perspective correction depends on it (see A.md).
        focal_px, focal_source = 0.75 * max(w, h), "default_0.75_long_side"
    K = np.array([[focal_px, 0, (w - 1) / 2], [0, focal_px, (h - 1) / 2], [0, 0, 1]], np.float64)
    obj3 = np.hstack([obj_pts, np.zeros((len(obj_pts), 1))])
    ok, rvec, tvec = cv2.solvePnP(obj3, img_pts, K, None, flags=cv2.SOLVEPNP_IPPE)
    if not ok:
        ok, rvec, tvec = cv2.solvePnP(obj3, img_pts, K, None, flags=cv2.SOLVEPNP_ITERATIVE)
    if not ok:
        return None
    rvec, tvec = cv2.solvePnPRefineLM(obj3, img_pts, K, None, rvec, tvec)
    Rm, _ = cv2.Rodrigues(rvec)
    C = (-Rm.T @ tvec).ravel()
    if C[2] < 0:  # pose ambiguity: camera must be in front of the printed face
        ok, rvecs, tvecs, _ = cv2.solvePnPGeneric(obj3, img_pts, K, None, flags=cv2.SOLVEPNP_IPPE)
        for rv, tv in zip(rvecs, tvecs):
            Rm, _ = cv2.Rodrigues(rv)
            C2 = (-Rm.T @ tv).ravel()
            if C2[2] > 0:
                rvec, tvec, C = rv, tv, C2
                break
    return PlaneFix(
        target=t,
        ids=used,
        H=H,
        Hinv=np.linalg.inv(H),
        reproj_rms_px=rms,
        px_per_mm=px_per_mm,
        K=K,
        focal_source=focal_source,
        rvec=rvec,
        tvec=tvec,
        cam_center=C,
        img_pts=img_pts,
        obj_pts=obj_pts,
    )


def rectify(img: np.ndarray, fix: PlaneFix, x0: float, x1: float, y0: float, y1: float, k: float) -> np.ndarray:
    """Warp the target plane region [x0,x1] x [y0,y1] (mm) to a k px/mm image.

    Row 0 is y1 (top), so image rows go down as Y goes down. Column j is X = x0 + j/k.
    """
    W = int(round((x1 - x0) * k)) + 1
    Hh = int(round((y1 - y0) * k)) + 1
    # rect pixel (j, i) -> plane (x0 + j/k, y1 - i/k)
    S = np.array([[1 / k, 0, x0], [0, -1 / k, y1], [0, 0, 1]], np.float64)
    M = fix.H @ S  # rect -> image
    return cv2.warpPerspective(
        img, M, (W, Hh), flags=cv2.INTER_LINEAR | cv2.WARP_INVERSE_MAP, borderMode=cv2.BORDER_REPLICATE
    )
