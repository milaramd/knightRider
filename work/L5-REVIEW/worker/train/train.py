"""Train the two L5 option-B models with Ultralytics.

    parts : YOLO11n-seg on Carparts-seg (side-agnostic types, see prepare_carparts.py)
    damage: YOLO11s-seg on CarDD (see prepare_cardd.py)

RTX 5070 Laptop (8 GB): the presets below fit in 8 GB at imgsz 640 with AMP.
Weights land in worker/models/{parts,damage}.pt (git-ignored).

    uv run --extra gpu python -m train.train parts  --data ~/data/carparts-types/carparts-types.yaml
    uv run --extra gpu python -m train.train damage --data ~/data/cardd-yolo/cardd.yaml

CPU smoke test (this build box): --device cpu --imgsz 320 --epochs 1 --fraction 0.1
"""

from __future__ import annotations

import argparse
import shutil
import time
from pathlib import Path

PRESETS = {
    # fliplr stays on: labels are side-agnostic after prepare_carparts.
    "parts": dict(model="yolo11n-seg.pt", epochs=60, imgsz=640, batch=16, patience=15),
    # CarDD images are ~0.7 MP; our video frames are 464-1280 px wide and soft.
    # Blur/HSV/scale aug pushes the model toward our domain.
    "damage": dict(model="yolo11s-seg.pt", epochs=80, imgsz=640, batch=12, patience=20,
                   hsv_v=0.5, scale=0.6, degrees=5.0, mixup=0.1, copy_paste=0.2),
}


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("task", choices=PRESETS)
    ap.add_argument("--data", required=True)
    ap.add_argument("--model")
    ap.add_argument("--epochs", type=int)
    ap.add_argument("--imgsz", type=int)
    ap.add_argument("--batch", type=int)
    ap.add_argument("--device", default="0")
    ap.add_argument("--workers", type=int, default=6)
    ap.add_argument("--fraction", type=float, default=1.0)
    ap.add_argument("--project", default="runs/l5b")
    ap.add_argument("--out", default=str(Path(__file__).resolve().parents[1] / "models"))
    a = ap.parse_args()

    from ultralytics import YOLO  # heavy import, keep lazy

    cfg = dict(PRESETS[a.task])
    for k in ("model", "epochs", "imgsz", "batch"):
        if getattr(a, k) is not None:
            cfg[k] = getattr(a, k)
    model = YOLO(cfg.pop("model"))
    t0 = time.time()
    res = model.train(data=a.data, device=a.device, workers=a.workers, fraction=a.fraction,
                      project=a.project, name=a.task, exist_ok=True, amp=a.device != "cpu",
                      plots=False, **cfg)
    best = Path(res.save_dir) / "weights" / "best.pt"
    Path(a.out).mkdir(parents=True, exist_ok=True)
    shutil.copy2(best, Path(a.out) / f"{a.task}.pt")
    print(f"done in {time.time() - t0:.0f}s -> {Path(a.out) / (a.task + '.pt')}")


if __name__ == "__main__":
    main()
