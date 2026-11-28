"""Convert CarDD (COCO instance segmentation) to Ultralytics YOLO-seg format.

CarDD: https://cardd-ustc.github.io  (Wang, Li, Wu, IEEE T-ITS 2023, doi:10.1109/TITS.2023.3258480)
  ~4,000 images, >9,000 instances, 6 classes: dent, scratch, crack, glass shatter,
  lamp broken, tire flat. Split 2816 / 810 / 374.
  ACCESS: fill the license form https://cardd-ustc.github.io/docs/CarDD_license.pdf and
  email it to the PIC Lab (USTC) to receive the link. Research use needs their prior
  consent; commercial use needs authorisation; NO redistribution. A company-sponsored
  hackathon may count as commercial -> ask the lab / organisers. Do not commit the data
  or the fine-tuned weights to a public repo.

The expected layout is the COCO release (names vary between mirrors, so we search):
    <root>/**/annotations/instances_{train,val,test}2017.json  (or *train*.json ...)
    <root>/**/{train,val,test}2017/*.jpg

Usage:
    python -m train.prepare_cardd --coco-root ~/data/CarDD_release/CarDD_COCO --dst ~/data/cardd-yolo
"""

from __future__ import annotations

import argparse
import json
import os
import shutil
from pathlib import Path
from typing import Any

# Class order of the YOLO model. Go maps these names to schema damage types
# (internal/intake/partsmap.go: damageTypeFor).
NAMES = ["dent", "scratch", "crack", "glass_shatter", "lamp_broken", "tire_flat"]


def norm_name(n: str) -> str:
    return n.strip().lower().replace(" ", "_").replace("-", "_")


def coco_to_yolo(coco: dict[str, Any]) -> dict[str, list[str]]:
    """Return {file_name: [label lines]} with normalised polygons.

    Each polygon of a (possibly multi-part) mask becomes its own instance line,
    which is what Ultralytics expects. RLE (iscrowd) masks are skipped.
    """
    cat = {c["id"]: NAMES.index(norm_name(c["name"])) for c in coco["categories"]}
    imgs = {im["id"]: im for im in coco["images"]}
    out: dict[str, list[str]] = {im["file_name"]: [] for im in coco["images"]}
    for ann in coco["annotations"]:
        if ann.get("iscrowd"):
            continue
        im = imgs[ann["image_id"]]
        w, h = float(im["width"]), float(im["height"])
        seg = ann.get("segmentation")
        if not isinstance(seg, list):
            continue
        for poly in seg:
            if len(poly) < 6:
                continue
            xy = []
            for i in range(0, len(poly) - 1, 2):
                xy.append(f"{min(max(poly[i] / w, 0.0), 1.0):.6f}")
                xy.append(f"{min(max(poly[i + 1] / h, 0.0), 1.0):.6f}")
            out[im["file_name"]].append(" ".join([str(cat[ann["category_id"]])] + xy))
    return out


def _find(root: Path, split: str) -> tuple[Path, Path]:
    anns = [p for p in root.rglob("*.json") if split in p.name.lower()]
    if not anns:
        raise SystemExit(f"no annotation json for split {split!r} under {root}")
    ann = sorted(anns, key=lambda p: ("instances" not in p.name, len(p.name)))[0]
    dirs = [d for d in root.rglob("*") if d.is_dir() and d.name.lower() in (f"{split}2017", split)
            and any(d.glob("*.jpg"))]
    if not dirs:
        raise SystemExit(f"no image dir for split {split!r} under {root}")
    return ann, dirs[0]


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--coco-root", required=True)
    ap.add_argument("--dst", required=True)
    ap.add_argument("--copy", action="store_true")
    a = ap.parse_args()
    root, dst = Path(a.coco_root).expanduser().resolve(), Path(a.dst).expanduser().resolve()
    for split in ("train", "val", "test"):
        ann, imgdir = _find(root, split)
        labels = coco_to_yolo(json.loads(ann.read_text()))
        (dst / "images" / split).mkdir(parents=True, exist_ok=True)
        (dst / "labels" / split).mkdir(parents=True, exist_ok=True)
        for fn, lines in labels.items():
            src = imgdir / fn
            if not src.exists():
                continue
            out = dst / "images" / split / Path(fn).name
            if not out.exists():
                shutil.copy2(src, out) if a.copy else os.symlink(src, out)
            (dst / "labels" / split / (Path(fn).stem + ".txt")).write_text("\n".join(lines) + "\n" if lines else "")
        print(split, ann.name, len(labels), "images")
    (dst / "cardd.yaml").write_text(
        f"path: {dst}\ntrain: images/train\nval: images/val\ntest: images/test\nnames:\n"
        + "".join(f"  {i}: {n}\n" for i, n in enumerate(NAMES))
    )
    print("wrote", dst / "cardd.yaml")


if __name__ == "__main__":
    main()
