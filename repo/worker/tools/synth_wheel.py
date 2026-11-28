"""Synthetic curved-text WHOLE WHEELS (L2 option B set) (geometry + OCR sanity, NOT a stand-in for real tyres).

Renders a frontal wheel (bright spoked rim, dark rubber annulus) with sidewall text written around
the tyre (tops outward, clockwise) as an embossed height map lit from one side (black-on-black),
then applies a tilt (affine squash + rotation), blur, noise, JPEG and an optional downscale.

    uv run python tools/synth_wheel.py --out /tmp/l2b/synth --n 18 --seed 7

Writes <out>/<id>.jpg, <out>/labels.csv (id,size,load_speed,dot_week,dot_year,full) and
<out>/geometry.json (GT rim ellipse per id, in output-image px).
"""

from __future__ import annotations

import argparse
import csv
import json
import math
import os
import random

import cv2
import numpy as np
from PIL import Image, ImageDraw, ImageFont

FONT = "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf"
SIZES = [(155, 65, 14), (165, 70, 14), (175, 65, 15), (185, 60, 15), (195, 65, 15), (205, 55, 16),
         (215, 60, 16), (225, 45, 17), (225, 40, 18), (235, 35, 19), (245, 40, 18), (255, 35, 19)]
LOADS = [82, 84, 86, 88, 91, 92, 94, 95, 96, 97, 98, 99, 100, 103]
SPEEDS = ["H", "T", "V", "W", "Y"]
BRANDS = ["RODITYRE", "SPORTCONTACT", "PRIMACY", "TURANZA"]


def _text_strip(width: int, height: int, items: list[tuple[str, float, float]]) -> np.ndarray:
    """items: (text, x_fraction, glyph_height_px). Returns float32 height map in [0,1]."""
    im = Image.new("L", (width, height), 0)
    d = ImageDraw.Draw(im)
    for txt, xf, gh in items:
        f = ImageFont.truetype(FONT, int(gh * 1.35))
        bb = d.textbbox((0, 0), txt, font=f)
        x = int(xf * width)
        y = (height - (bb[3] - bb[1])) // 2 - bb[1]
        d.text((x, y), txt, fill=255, font=f)
        if x + bb[2] > width:  # wrap around the seam
            d.text((x - width, y), txt, fill=255, font=f)
    hm = np.asarray(im, np.float32) / 255.0
    return cv2.GaussianBlur(hm, (0, 0), max(0.8, height / 120))


def render(rng: random.Random, out_w=1600, out_h=1200, squash=1.0, rot_deg=0.0, emboss=1.0,
           albedo=6.0, scale=1.0, noise=4.0, blur=0.8):
    w, h = out_w, out_h
    R = rng.uniform(0.24, 0.30) * min(w, h)  # rim radius (frontal)
    s_tyre = rng.uniform(1.35, 1.55)
    cx, cy = w / 2 + rng.uniform(-0.05, 0.05) * w, h / 2 + rng.uniform(-0.05, 0.05) * h
    width, aspect, rim = rng.choice(SIZES)
    li, sp = rng.choice(LOADS), rng.choice(SPEEDS)
    week, year = rng.randint(1, 52), rng.randint(2015, 2025)
    size = f"{width}/{aspect}R{rim}"
    dot = f"DOT {rng.choice('ABCDEFHJK')}{rng.randint(1,9)}{rng.choice('XYZ')}{rng.randint(1,9)} {week:02d}{year % 100:02d}"
    # --- sidewall strip (circle frame): text tops outward, read clockwise
    s_in, s_out = 1.02, s_tyre * 0.98
    sh = int((s_out - s_in) * R)
    sw = int(2 * math.pi * R * (s_in + s_out) / 2)
    gh = 0.085 * R  # glyph height ~ 17 mm on a 16" rim
    x0 = rng.random()
    items = [(f"{size} {li}{sp}", x0, gh), (dot, (x0 + 0.42) % 1, gh * 0.9), (rng.choice(BRANDS), (x0 + 0.72) % 1, gh * 1.3)]
    hm = _text_strip(sw, sh, items)
    # --- render frontal image via inverse polar lookup
    yy, xx = np.mgrid[0:h, 0:w].astype(np.float32)
    dx, dy = xx - cx, yy - cy
    r = np.hypot(dx, dy) / R
    th = np.arctan2(dy, dx)  # clockwise on screen with y down
    t_top = -math.pi / 2
    col = ((th - t_top) % (2 * math.pi)) / (2 * math.pi) * sw
    row = (s_out - r) / (s_out - s_in) * sh
    H = cv2.remap(hm, col.astype(np.float32), row.astype(np.float32), cv2.INTER_LINEAR, borderValue=0)
    H[(r < s_in) | (r > s_out)] = 0
    gy_, gx_ = np.gradient(H * 40)
    light = np.array([-0.7, -0.7])
    shade = emboss * (gx_ * light[0] + gy_ * light[1]) * 6
    rubber = 38 + 6 * np.sin(th * 3 + 1) + albedo * H + shade
    bg = 120 + 40 * (yy / h) + np.asarray(rng.random()) * 20
    img = np.where(r > s_tyre, bg, rubber)
    # rim: bright metal, spokes with dark gaps, rounded lip
    rim_v = 170 + 30 * np.cos(th - 0.6)
    spokes = (np.cos(th * 5) > 0.35) & (r > 0.35) & (r < 0.93)
    rim_v = np.where(spokes, 45, rim_v)
    rim_v = np.where(r < 0.2, 150, rim_v)
    img = np.where(r <= 1.0, rim_v, img)
    img = np.clip(img, 0, 255).astype(np.float32)
    # --- tilt: squash x then rotate, about the wheel centre
    A = cv2.getRotationMatrix2D((cx, cy), rot_deg, 1.0)
    S = np.array([[squash, 0, cx * (1 - squash)], [0, 1, 0], [0, 0, 1]], np.float32)
    M = (np.vstack([A, [0, 0, 1]]) @ S)[:2]
    img = cv2.warpAffine(img, M, (w, h), flags=cv2.INTER_LINEAR, borderMode=cv2.BORDER_REPLICATE)
    if blur > 0:
        img = cv2.GaussianBlur(img, (0, 0), blur)
    img += np.random.default_rng(rng.randint(0, 1 << 30)).normal(0, noise, img.shape)
    img = np.clip(img, 0, 255).astype(np.uint8)
    if scale != 1.0:
        img = cv2.resize(img, (int(w * scale), int(h * scale)), interpolation=cv2.INTER_AREA)
    # GT ellipse: circle R -> axes (R*squash, R) rotated by -rot_deg (cv rotation is CCW on screen)
    gt = {"cx": cx * scale, "cy": cy * scale, "a_x": R * squash * scale, "b_y": R * scale, "angle_deg": -rot_deg,
          "s_tyre": s_tyre, "glyph_px": gh * scale}
    label = {"size": size, "load_speed": f"{li}{sp}", "dot_week": week, "dot_year": year,
             "full": f"{width}/{aspect} R{rim} {li}{sp} {dot}"}
    return cv2.cvtColor(img, cv2.COLOR_GRAY2BGR), label, gt


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", required=True)
    ap.add_argument("--n", type=int, default=48)
    ap.add_argument("--seed", type=int, default=7)
    a = ap.parse_args()
    rng = random.Random(a.seed)
    os.makedirs(a.out, exist_ok=True)
    rows, geo = [], {}
    squashes, embosses, scales = [1.0, 0.8, 0.6], [(1.0, 8.0), (0.5, 3.0)], [1.0, 0.6, 0.35]
    for i in range(a.n):
        sq = squashes[i % 3]
        em, al = embosses[(i // 3) % 2]
        sc = scales[(i // 6) % 3]
        rot = rng.uniform(-15, 15)
        img, lab, gt = render(rng, squash=sq, rot_deg=rot, emboss=em, albedo=al, scale=sc)
        eid = f"syn{i:03d}_sq{int(sq*100)}_em{int(em*10)}_s{int(sc*100)}"
        cv2.imwrite(os.path.join(a.out, eid + ".jpg"), img, [cv2.IMWRITE_JPEG_QUALITY, 88])
        rows.append({"id": eid, **lab})
        geo[eid] = gt
    with open(os.path.join(a.out, "labels.csv"), "w", newline="") as f:
        wr = csv.DictWriter(f, fieldnames=["id", "size", "load_speed", "dot_week", "dot_year", "full"])
        wr.writeheader()
        wr.writerows(rows)
    with open(os.path.join(a.out, "geometry.json"), "w") as f:
        json.dump(geo, f, indent=1)
    print(f"wrote {len(rows)} images to {a.out}")


if __name__ == "__main__":
    main()
