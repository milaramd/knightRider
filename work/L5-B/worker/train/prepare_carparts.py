"""Prepare Ultralytics Carparts-seg for the L5 part/viewpoint model.

Why a remap: Carparts-seg has left/right-specific classes (front_left_door,
left_mirror, ...). Ultralytics' horizontal-flip augmentation (fliplr=0.5) flips
the pixels but NOT those class ids, so half of the augmented samples teach the
wrong side. The architecture also forbids trusting dataset L/R labels (side
comes from vehicle-frame geometry in Go). So we collapse to side-agnostic
part TYPES and drop the catch-all "object" class.

Source: https://github.com/ultralytics/assets/releases/download/v0.0.0/carparts-seg.zip
        (Ultralytics docs: https://docs.ultralytics.com/datasets/segment/carparts-seg/;
         origin: Roboflow Universe "car-seg" by Gianmarco Russo, CC BY 4.0)

Usage:
    python -m train.prepare_carparts --src /data/carparts-seg --dst /data/carparts-types
"""

from __future__ import annotations

import argparse
import os
import shutil
from pathlib import Path

SRC_NAMES = [
    "back_bumper", "back_door", "back_glass", "back_left_door", "back_left_light",
    "back_light", "back_right_door", "back_right_light", "front_bumper", "front_door",
    "front_glass", "front_left_door", "front_left_light", "front_light",
    "front_right_door", "front_right_light", "hood", "left_mirror", "object",
    "right_mirror", "tailgate", "trunk", "wheel",
]

# Side-agnostic types. Order = class id of the trained model. Go maps these
# names to schemas/zones.json parts (internal/intake/partsmap.go).
DST_NAMES = [
    "back_bumper", "back_door", "back_glass", "back_light", "front_bumper",
    "front_door", "front_glass", "front_light", "hood", "mirror", "tailgate", "wheel",
]

REMAP = {
    "back_left_door": "back_door", "back_right_door": "back_door",
    "back_left_light": "back_light", "back_right_light": "back_light",
    "front_left_door": "front_door", "front_right_door": "front_door",
    "front_left_light": "front_light", "front_right_light": "front_light",
    "left_mirror": "mirror", "right_mirror": "mirror",
    "trunk": "tailgate",
    "object": None,
}


def map_id(src_id: int) -> int | None:
    name = SRC_NAMES[src_id]
    dst = REMAP.get(name, name)
    return None if dst is None else DST_NAMES.index(dst)


def remap_label_text(text: str) -> str:
    out = []
    for line in text.splitlines():
        parts = line.split()
        if not parts:
            continue
        nid = map_id(int(parts[0]))
        if nid is None:
            continue
        out.append(" ".join([str(nid)] + parts[1:]))
    return "\n".join(out) + ("\n" if out else "")


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--src", required=True, help="unzipped carparts-seg dir (has images/ labels/)")
    ap.add_argument("--dst", required=True)
    ap.add_argument("--copy", action="store_true", help="copy images instead of symlinking")
    a = ap.parse_args()
    src, dst = Path(a.src).resolve(), Path(a.dst).resolve()
    n = 0
    for split in ("train", "val", "test"):
        (dst / "images" / split).mkdir(parents=True, exist_ok=True)
        (dst / "labels" / split).mkdir(parents=True, exist_ok=True)
        for img in sorted((src / "images" / split).iterdir()):
            out_img = dst / "images" / split / img.name
            if not out_img.exists():
                shutil.copy2(img, out_img) if a.copy else os.symlink(img, out_img)
            lab = src / "labels" / split / (img.stem + ".txt")
            text = lab.read_text() if lab.exists() else ""
            (dst / "labels" / split / (img.stem + ".txt")).write_text(remap_label_text(text))
            n += 1
    yaml = dst / "carparts-types.yaml"
    yaml.write_text(
        f"path: {dst}\ntrain: images/train\nval: images/val\ntest: images/test\nnames:\n"
        + "".join(f"  {i}: {nm}\n" for i, nm in enumerate(DST_NAMES))
    )
    print(f"{n} images -> {yaml}")


if __name__ == "__main__":
    main()
