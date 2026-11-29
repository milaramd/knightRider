"""Synthetic stills for the demo backup recording (no RODI data in here).

  plate.jpg   a Spanish plate (EU band + "4821 KLM") on a grey bumper, as a phone photo
  damage.jpg  a scratched blue panel, the hand-added damage's evidence photo

Usage: python make_media.py --out DIR [--plate "4821 KLM"]
Needs Pillow only. The sidewall photos come from worker/tools/synth_sidewall.py.
"""

from __future__ import annotations

import argparse
import random
from pathlib import Path

from PIL import Image, ImageDraw, ImageFilter, ImageFont

FONTS = [
    "/usr/share/fonts/TTF/DejaVuSans-Bold.ttf",
    "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf",
    "/usr/share/fonts/TTF/DejaVuSansCondensed-Bold.ttf",
    "/usr/share/fonts/liberation/LiberationSans-Bold.ttf",
]


def font(size: int) -> ImageFont.ImageFont:
    for f in FONTS:
        if Path(f).exists():
            return ImageFont.truetype(f, size)
    return ImageFont.load_default(size)


def plate(text: str, out: Path) -> None:
    W, H = 1600, 1200
    img = Image.new("RGB", (W, H), (70, 74, 80))
    d = ImageDraw.Draw(img)
    # bumper shading
    for y in range(H):
        g = int(60 + 40 * (y / H))
        d.line([(0, y), (W, y)], fill=(g, g + 3, g + 8))
    pw, ph = 1040, 230
    x0, y0 = (W - pw) // 2, (H - ph) // 2
    d.rounded_rectangle([x0 - 8, y0 - 8, x0 + pw + 8, y0 + ph + 8], 18, fill=(20, 20, 20))
    d.rounded_rectangle([x0, y0, x0 + pw, y0 + ph], 12, fill=(245, 245, 240))
    d.rectangle([x0, y0, x0 + 110, y0 + ph], fill=(0, 51, 153))
    d.text((x0 + 55, y0 + ph - 55), "E", font=font(64), fill=(255, 255, 255), anchor="mm")
    for i in range(12):  # EU stars ring
        import math

        a = 2 * math.pi * i / 12
        cx, cy = x0 + 55 + 30 * math.cos(a), y0 + 70 + 30 * math.sin(a)
        d.ellipse([cx - 4, cy - 4, cx + 4, cy + 4], fill=(255, 204, 0))
    d.text((x0 + 110 + (pw - 110) / 2, y0 + ph / 2 + 4), text, font=font(170), fill=(15, 15, 15), anchor="mm")
    img = img.rotate(-3, resample=Image.BICUBIC, fillcolor=(60, 63, 68)).filter(ImageFilter.GaussianBlur(1.1))
    img.save(out, quality=90)


def damage(out: Path) -> None:
    W, H = 1600, 1200
    rnd = random.Random(5)
    img = Image.new("RGB", (W, H))
    d = ImageDraw.Draw(img)
    for y in range(H):  # glossy blue panel with a highlight band
        t = abs(y - H * 0.35) / H
        v = max(0.0, 1 - 2.2 * t)
        d.line([(0, y), (W, y)], fill=(int(20 + 90 * v), int(60 + 110 * v), int(140 + 100 * v)))
    for _ in range(9):  # a bunch of scratches across the middle
        x = rnd.randint(420, 760)
        y = rnd.randint(480, 640)
        d.line([(x, y), (x + rnd.randint(380, 560), y + rnd.randint(-70, 40))], fill=(225, 228, 232), width=rnd.randint(2, 5))
    d.ellipse([980, 560, 1120, 660], outline=(30, 35, 45), width=6)  # small dent shadow
    img.filter(ImageFilter.GaussianBlur(0.8)).save(out, quality=90)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", required=True)
    ap.add_argument("--plate", default="4821 KLM")
    a = ap.parse_args()
    out = Path(a.out)
    out.mkdir(parents=True, exist_ok=True)
    plate(a.plate, out / "plate.jpg")
    damage(out / "damage.jpg")
    print(f"wrote {out}/plate.jpg, {out}/damage.jpg")


if __name__ == "__main__":
    main()
