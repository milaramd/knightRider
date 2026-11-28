"""Generate SYNTHETIC embossed black-on-black tyre-sidewall test images for L2.

These are NOT real tyres. They exist only to exercise the L2 pipeline end to end on a box
with no sidewall photos. Accuracy measured on them says nothing reliable about real
photos: rubber texture, mould marks, dirt, wear and phone ISP processing are only crudely
imitated. Use worker/tools (bench) on real labelled photos at the venue.

Rendering model (per image):
  text mask (TTF, bold/condensed) -> optional arc warp (curved sidewall text)
  -> height map = blurred mask * emboss + rubber micro-texture + radial ribs (+ DOT oval)
  -> Lambert shading under a raking point-ish light (elevation/azimuth) + small specular
  -> black rubber albedo (letter faces optionally slightly lighter = worn/shiny)
  -> large-scale illumination falloff (flash) -> gamma -> noise -> blur
  -> rotation + mild perspective -> JPEG.

Layout follows our capture protocol: one element (tyre) = a directory with
  size.jpg  close-up of the size string ("205/55 R16 91V"), optionally with distractor text
  dot.jpg   close-up of the DOT line ("DOT EX2N 4C3T 3423")
plus labels.csv (element,size,load_speed,dot_date,difficulty,size_text,dot_text).

Usage:
  uv run python tools/synth_sidewall.py --out /tmp/l2-synth --n 30 --seed 7
"""

from __future__ import annotations

import argparse
import csv
import os
import random
from pathlib import Path

import cv2
import numpy as np
from PIL import Image, ImageDraw, ImageFont

FONT_CANDIDATES = [
    "/usr/share/fonts/truetype/dejavu/DejaVuSansCondensed-Bold.ttf",
    "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf",
    "/usr/share/fonts/TTF/DejaVuSansCondensed-Bold.ttf",  # Arch
    "/usr/share/fonts/TTF/DejaVuSans-Bold.ttf",
    "/usr/share/fonts/liberation/LiberationSans-Bold.ttf",
    "/usr/share/fonts/truetype/liberation/LiberationSans-Bold.ttf",
]

PRESETS = {
    #            emboss  light_elev(deg) noise blur  rot   curve_R(px, 0=straight) face_albedo distract
    "easy":   dict(emb=(5.0, 7.0), elev=(15, 25), noise=(2, 4), blur=(0.0, 0.6), rot=(-3, 3),
                   curve=(0, 0), face=(0.05, 0.25), distract=0.0, persp=0.00),
    "medium": dict(emb=(2.5, 4.5), elev=(20, 40), noise=(4, 7), blur=(0.4, 1.2), rot=(-7, 7),
                   curve=(1800, 4000), face=(0.0, 0.12), distract=0.5, persp=0.03),
    "hard":   dict(emb=(1.2, 2.5), elev=(35, 65), noise=(6, 11), blur=(0.8, 1.8), rot=(-12, 12),
                   curve=(900, 2000), face=(0.0, 0.05), distract=0.9, persp=0.06),
}

DISTRACTORS = ["TUBELESS", "RADIAL", "M+S", "MADE IN SPAIN", "STEEL BELTED", "OUTSIDE", "REINFORCED"]


def find_font(path: str | None) -> str | None:
    if path:
        return path
    for p in FONT_CANDIDATES:
        if os.path.exists(p):
            return p
    return None


def load_font(path: str | None, size: int):
    if path:
        return ImageFont.truetype(path, size)
    return ImageFont.load_default(size=size)  # Pillow >= 10.1


def random_code(rng: random.Random) -> dict[str, str]:
    width = rng.choice([155, 165, 175, 185, 195, 205, 215, 225, 235, 245, 255, 265, 275])
    aspect = rng.choice([35, 40, 45, 50, 55, 60, 65, 70])
    rim = rng.choice([14, 15, 16, 17, 18, 19, 20])
    li = rng.randint(75, 105)
    sp = rng.choice(["H", "V", "W", "T", "Y"])
    week = rng.randint(1, 52)
    year = rng.randint(2015, 2025)
    plant = "".join(rng.choice("ABCDEFHJKLMNPTUVWXY0123456789") for _ in range(4))
    batch = "".join(rng.choice("ABCDEFHJKLMNPTUVWXY0123456789") for _ in range(4))
    date = f"{week:02d}{year % 100:02d}"
    sep = rng.choice([" ", ""])
    return {
        "size": f"{width}/{aspect}R{rim}",
        "load_speed": f"{li}{sp}",
        "dot_date": date,
        "size_text": f"{width}/{aspect}{sep}R{rim} {li}{sp}",
        "dot_text": f"DOT {plant} {batch} {date}",
    }


def render_mask(lines: list[str], font_path: str | None, px: int, rng: random.Random,
                oval_last_token: bool = False) -> tuple[np.ndarray, list[tuple[int, int, int, int]]]:
    font = load_font(font_path, px)
    pad = px
    spacing = int(px * 0.25)
    def advance(t: str) -> int:
        return sum(font.getbbox(ch)[2] + (spacing if ch != " " else spacing // 2) for ch in t)

    W = max(advance(t) for t in lines) + 2 * pad
    H = int(len(lines) * px * 1.6) + 2 * pad
    im = Image.new("L", (W, H), 0)
    d = ImageDraw.Draw(im)
    ovals = []
    y = pad
    for t in lines:
        x = pad
        for ch in t:  # manual letter spacing: moulded tyre text is widely tracked
            d.text((x, y), ch, font=font, fill=255)
            x += font.getbbox(ch)[2] + (spacing if ch != " " else spacing // 2)
        if oval_last_token:
            last = t.split()[-1]
            lw = sum(font.getbbox(c)[2] + spacing for c in last)
            ovals.append((x - lw - spacing // 2, y - px // 6, x + spacing // 4, y + int(px * 1.15)))
        y += int(px * 1.6)
    m = np.array(im, np.float32) / 255.0
    return m, ovals


def arc_warp(img: np.ndarray, R: float) -> np.ndarray:
    """Bend a horizontal strip onto an arc of radius R (text along a sidewall circle).

    The circle centre is below the strip, so the text bows upwards like the upper half of a
    sidewall; the canvas grows downwards by the sagitta w^2/(8R).
    """
    if R <= 0:
        return img
    h, w = img.shape[:2]
    sag = w * w / (8.0 * R)
    out_h = int(h + sag) + 4
    ys, xs = np.mgrid[0:out_h, 0:w].astype(np.float32)
    cx, cy = w / 2.0, R + h / 2.0
    dx, dy = xs - cx, cy - ys
    r = np.sqrt(dx * dx + dy * dy)
    th = np.arctan2(dx, dy)
    src_x = (cx + th * R).astype(np.float32)
    src_y = (h / 2.0 - (r - R)).astype(np.float32)
    return cv2.remap(img, src_x, src_y, cv2.INTER_LINEAR, borderMode=cv2.BORDER_CONSTANT, borderValue=0)


def shade(height: np.ndarray, elev_deg: float, azim_deg: float) -> np.ndarray:
    gy, gx = np.gradient(height)
    nz = np.ones_like(height)
    n = np.stack([-gx, -gy, nz], -1)
    n /= np.linalg.norm(n, axis=-1, keepdims=True)
    e, a = np.deg2rad(elev_deg), np.deg2rad(azim_deg)
    L = np.array([np.cos(e) * np.cos(a), np.cos(e) * np.sin(a), np.sin(e)])
    lam = np.clip(n @ L, 0, 1)
    Hv = L + np.array([0, 0, 1.0])
    Hv /= np.linalg.norm(Hv)
    spec = np.clip(n @ Hv, 0, 1) ** 40
    return lam, spec


def synth_image(text_lines: list[str], preset: dict, rng: random.Random, font_path: str | None,
                dot: bool) -> np.ndarray:
    px = rng.randint(56, 84)
    mask, ovals = render_mask(text_lines, font_path, px, rng, oval_last_token=dot and rng.random() < 0.7)
    R = rng.uniform(*preset["curve"]) if preset["curve"][1] > 0 else 0
    if R:
        mask = arc_warp(mask, R)
    h, w = mask.shape
    # raised letters: rounded profile
    stroke_blur = rng.uniform(1.0, 2.2)
    height = cv2.GaussianBlur(mask, (0, 0), stroke_blur) * rng.uniform(*preset["emb"])
    if ovals and not R:
        ov = np.zeros_like(mask)
        for (x0, y0, x1, y1) in ovals:
            cv2.ellipse(ov, (int((x0 + x1) / 2), int((y0 + y1) / 2)), (int((x1 - x0) / 2 + 6), int((y1 - y0) / 2 + 6)), 0, 0, 360, 1.0, 3)
        height += cv2.GaussianBlur(ov, (0, 0), 1.2) * rng.uniform(*preset["emb"]) * 0.7
    # rubber micro texture + moulded radial ribs (fine lines across the sidewall)
    tex = cv2.GaussianBlur(np.random.default_rng(rng.randint(0, 2**31)).normal(0, 1, (h, w)).astype(np.float32), (0, 0), 1.5)
    height += tex * 0.35
    if rng.random() < 0.5:
        period = rng.uniform(6, 14)
        xs = np.arange(w, dtype=np.float32)
        height += (0.25 * np.sin(2 * np.pi * xs / period))[None, :]
    elev = rng.uniform(*preset["elev"])
    azim = rng.uniform(0, 360)
    lam, spec = shade(height, elev, azim)
    face = rng.uniform(*preset["face"])
    albedo = 0.10 * (1.0 + face * mask)
    yy, xx = np.mgrid[0:h, 0:w].astype(np.float32)
    fx, fy = rng.uniform(0, w), rng.uniform(0, h)
    falloff = 1.0 / (1.0 + ((xx - fx) ** 2 + (yy - fy) ** 2) / (rng.uniform(0.6, 1.5) * max(h, w)) ** 2)
    I = albedo * (0.15 + 1.6 * lam) * (0.45 + 0.8 * falloff) + 0.03 * spec * falloff
    I = np.clip(I, 0, 1) ** (1 / 1.8)  # dark grey rubber: mean ~40-70 of 255
    img = (I * 255).astype(np.float32)
    img += np.random.default_rng(rng.randint(0, 2**31)).normal(0, rng.uniform(*preset["noise"]), img.shape)
    b = rng.uniform(*preset["blur"])
    if b > 0.05:
        img = cv2.GaussianBlur(img, (0, 0), b)
    img = np.clip(img, 0, 255).astype(np.uint8)
    # rotation + perspective
    pad = int(0.08 * max(h, w))
    img = cv2.copyMakeBorder(img, pad, pad, pad, pad, cv2.BORDER_REPLICATE)
    h2, w2 = img.shape
    M = cv2.getRotationMatrix2D((w2 / 2, h2 / 2), rng.uniform(*preset["rot"]), 1.0)
    img = cv2.warpAffine(img, M, (w2, h2), borderMode=cv2.BORDER_REPLICATE)
    p = preset["persp"]
    if p > 0:
        src = np.float32([[0, 0], [w2, 0], [w2, h2], [0, h2]])
        j = lambda: rng.uniform(-p, p)  # noqa: E731
        dst = np.float32([[w2 * j(), h2 * j()], [w2 * (1 + j()), h2 * j()], [w2 * (1 + j()), h2 * (1 + j())], [w2 * j(), h2 * (1 + j())]])
        img = cv2.warpPerspective(img, cv2.getPerspectiveTransform(src, dst), (w2, h2), borderMode=cv2.BORDER_REPLICATE)
    tint = np.array([rng.uniform(0.95, 1.05), 1.0, rng.uniform(0.95, 1.05)], np.float32)
    col = np.clip(img[..., None].astype(np.float32) * tint, 0, 255).astype(np.uint8)
    return col


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--out", required=True)
    ap.add_argument("--n", type=int, default=30, help="tyres (elements); split evenly over difficulties")
    ap.add_argument("--seed", type=int, default=7)
    ap.add_argument("--font", default=None, help="TTF path (default: DejaVu/Liberation bold)")
    ap.add_argument("--difficulties", default="easy,medium,hard")
    ap.add_argument("--quality", type=int, default=0, help="JPEG quality; 0 = random 60..90")
    a = ap.parse_args()
    rng = random.Random(a.seed)
    font = find_font(a.font)
    out = Path(a.out)
    out.mkdir(parents=True, exist_ok=True)
    diffs = a.difficulties.split(",")
    rows = []
    for i in range(a.n):
        diff = diffs[i % len(diffs)]
        pr = PRESETS[diff]
        code = random_code(rng)
        el = f"syn-{i + 1:04d}-{diff}"
        d = out / el
        d.mkdir(exist_ok=True)
        size_lines = [code["size_text"]]
        if rng.random() < pr["distract"]:
            size_lines.insert(rng.randint(0, 1), rng.choice(DISTRACTORS))
        for name, lines, is_dot in (("size.jpg", size_lines, False), ("dot.jpg", [code["dot_text"]], True)):
            img = synth_image(lines, pr, rng, font, is_dot)
            q = a.quality or rng.randint(60, 90)
            cv2.imwrite(str(d / name), img, [cv2.IMWRITE_JPEG_QUALITY, q])
        rows.append({"element": el, "difficulty": diff, **code})
    with open(out / "labels.csv", "w", newline="") as f:
        wr = csv.DictWriter(f, fieldnames=["element", "size", "load_speed", "dot_date", "difficulty", "size_text", "dot_text"])
        wr.writeheader()
        wr.writerows(rows)
    with open(out / "README.txt", "w") as f:
        f.write("SYNTHETIC sidewall images generated by worker/tools/synth_sidewall.py "
                f"(seed={a.seed}, font={font}). Not real tyres; numbers measured on them are synthetic.\n")
    print(f"wrote {len(rows)} elements to {out} (font={font})")


if __name__ == "__main__":
    main()
