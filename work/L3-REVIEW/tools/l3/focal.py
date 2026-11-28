"""Estimate the phone camera focal length (px) from 6-12 photos of the printed profile card.

    cd worker && uv run python ../tools/l3/focal.py photos/*.jpg      # same resolution as the app uses
    export RODI_L3_FOCAL_PX=<value>   # worker uses it when an image has no EXIF focal length

Why: browser (getUserMedia) frames carry no EXIF, and the worker then assumes
f = 0.75 x long side. The tangent correction uses the camera pose; with a 17 %
wrong f the synthetic MAE rises from ~0.08 to ~0.15 mm (A.md, sweep card_fmul).
Take the photos from 25-40 cm with the card TILTED by 20-45 deg in different
directions (fronto-parallel views carry no focal information). Principal point
fixed at the image centre, no distortion (phones undistort in the ISP).
"""

import sys
from pathlib import Path

import cv2
import numpy as np

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "worker"))
from rodi_worker import aruco  # noqa: E402
from rodi_worker.l3_targets import PROFILE_CARD  # noqa: E402


def main(paths: list[str]) -> None:
    obj_all, img_all, size = [], [], None
    by_id = {m.id: m for m in PROFILE_CARD.markers}
    for p in paths:
        im = cv2.imread(p, cv2.IMREAD_GRAYSCALE)
        if im is None:
            continue
        if size is None:
            size = im.shape[::-1]
        elif im.shape[::-1] != size:
            print(f"skip {p}: different resolution")
            continue
        cs, ids = aruco.detect(im)
        obj, img = [], []
        for c, i in zip(cs, ids):
            if i in by_id:
                obj += [(x, y, 0.0) for x, y in by_id[i].corners()]
                img += c.tolist()
        if len(obj) >= 12:
            obj_all.append(np.array(obj, np.float32))
            img_all.append(np.array(img, np.float32))
    if len(obj_all) < 4:
        sys.exit("need >= 4 usable photos with >= 3 card markers each")
    w, h = size
    K0 = np.array([[0.75 * max(w, h), 0, (w - 1) / 2], [0, 0.75 * max(w, h), (h - 1) / 2], [0, 0, 1]])
    flags = (cv2.CALIB_USE_INTRINSIC_GUESS | cv2.CALIB_FIX_PRINCIPAL_POINT | cv2.CALIB_FIX_ASPECT_RATIO
             | cv2.CALIB_ZERO_TANGENT_DIST | cv2.CALIB_FIX_K1 | cv2.CALIB_FIX_K2 | cv2.CALIB_FIX_K3)
    rms, K, *_ = cv2.calibrateCamera(obj_all, img_all, size, K0, None, flags=flags)
    f = K[0, 0]
    print(f"{len(obj_all)} views, reprojection RMS {rms:.3f} px")
    print(f"focal_px = {f:.1f}  (= {f / max(w, h):.3f} x long side, ~{f / np.hypot(w, h) * 43.27:.1f} mm equiv.)")
    print(f"export RODI_L3_FOCAL_PX={f:.1f}")


if __name__ == "__main__":
    main(sys.argv[1:])
