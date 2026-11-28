"""Synthetic embossed-sidewall images for PLUMBING tests of the L2 pipeline.

These are NOT tyre photos. They exercise decode -> preprocess -> RapidOCR ->
Go grammar vote -> rodi.tyre.v1 -> rodi-l2bench with known labels, at three
emboss-contrast levels. Accuracy on them says nothing about real rubber.

    uv run python tools/synth_embossed.py --out /tmp/l2-synth-c --n 36 --seed 7

Writes <out>/<id>.jpg and <out>/labels.csv (rodi-l2bench format).
"""

from __future__ import annotations

import argparse
import csv
import random
from pathlib import Path

import cv2
import numpy as np
from PIL import Image, ImageDraw, ImageFont

SIZES = [  # (size, load/speed) – common passenger fitments
    ("205/55 R16", "91V"), ("195/65 R15", "91H"), ("225/45 R17", "94W"), ("175/65 R14", "82T"),
    ("185/60 R15", "88H"), ("215/60 R16", "99V"), ("235/35 R19", "91Y"), ("155/80 R13", "79T"),
    ("195/55 R16", "87H"), ("215/65 R16C", "109/107R"), ("265/70 R17", "115T"), ("245/45 R17", "99Y"),
]
FONTS = ["/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf", "/usr/share/fonts/truetype/dejavu/DejaVuSansCondensed-Bold.ttf"]
LEVELS = {"easy": 46.0, "medium": 22.0, "hard": 10.0}  # emboss shading amplitude (grey levels)


def font(size: int) -> ImageFont.ImageFont:
    for f in FONTS:
        if Path(f).exists():
            return ImageFont.truetype(f, size)
    return ImageFont.load_default()


def emboss(lines: list[tuple[str, int, int, int]], w: int, h: int, amp: float, rng: random.Random) -> np.ndarray:
    mask = Image.new("L", (w, h), 0)
    d = ImageDraw.Draw(mask)
    for text, x, y, fs in lines:
        d.text((x, y), text, fill=255, font=font(fs))
    m = np.asarray(mask, np.float32) / 255.0
    height = cv2.GaussianBlur(m, (0, 0), 2.2)
    gy, gx = np.gradient(height)
    ang = rng.uniform(-0.6, 0.6) - np.pi / 2  # light from above (raking)
    shade = -(gx * np.cos(ang) + gy * np.sin(ang)) * 9.0
    base = 34.0 + rng.uniform(-6, 6)
    yy, xx = np.mgrid[0:h, 0:w].astype(np.float32)
    grad = (xx / w - 0.5) * rng.uniform(-30, 30) + (yy / h - 0.5) * rng.uniform(-20, 20)  # flash falloff
    tex = cv2.GaussianBlur(np.asarray(np.random.default_rng(rng.randrange(1 << 30)).normal(0, 1, (h, w)), np.float32), (0, 0), 1.2) * 7
    img = base + grad + tex + shade * amp + m * amp * 0.15
    img = cv2.GaussianBlur(img, (0, 0), rng.uniform(0.4, 1.1))
    img = np.clip(img, 0, 255).astype(np.uint8)
    M = cv2.getRotationMatrix2D((w / 2, h / 2), rng.uniform(-3, 3), 1.0)
    img = cv2.warpAffine(img, M, (w, h), borderMode=cv2.BORDER_REFLECT)
    return cv2.cvtColor(img, cv2.COLOR_GRAY2BGR)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", required=True)
    ap.add_argument("--n", type=int, default=36)
    ap.add_argument("--seed", type=int, default=7)
    a = ap.parse_args()
    rng = random.Random(a.seed)
    out = Path(a.out)
    out.mkdir(parents=True, exist_ok=True)
    rows = []
    layouts = ["full", "size_only", "dot_only"]
    for i in range(a.n):
        level = list(LEVELS)[i % 3]
        layout = layouts[(i // 3) % 3]
        size, ls = rng.choice(SIZES)
        week, year = rng.randint(1, 52), rng.randint(2015, 2025)
        dot = f"{week:02d}{year % 100:02d}"
        w, h = 960, 420
        fs = rng.randint(54, 66)
        lines = []
        if layout in ("full", "size_only"):
            first = f"{size} {ls}" if layout == "full" else size
            lines.append((first, rng.randint(30, 80), rng.randint(70, 110), fs))
        if layout in ("full", "dot_only"):
            serial = "".join(rng.choice("ABCDEFHJKLMNPRTUVWXY0123456789") for _ in range(4))
            lines.append((f"DOT {serial} {dot}", rng.randint(30, 120), rng.randint(230, 270), int(fs * 0.8)))
        img = emboss(lines, w, h, LEVELS[level], rng)
        eid = f"syn{i:03d}_{level}_{layout}"
        cv2.imwrite(str(out / f"{eid}.jpg"), img, [cv2.IMWRITE_JPEG_QUALITY, 90])
        rows.append([eid,
                     size if layout != "dot_only" else "-",
                     ls if layout == "full" else "-",
                     dot if layout != "size_only" else "-",
                     f"synthetic {level} {layout}"])
    with open(out / "labels.csv", "w", newline="") as f:
        wr = csv.writer(f)
        wr.writerow(["element", "size", "load_speed", "dot", "notes"])
        wr.writerows(rows)
    print(f"wrote {len(rows)} images to {out}")


if __name__ == "__main__":
    main()
