"""Time YOLO-seg inference on extracted walk-around frames (L5 option B).

    python tools/bench_l5b.py --weights models/parts.pt --frames out/l5/elisenda_frames/frames --n 40 --imgsz 640
    python tools/bench_l5b.py --weights yolo11n-seg.pt  --frames ... --track      # ByteTrack path

Prints JSON: per-frame latency (warm, excluding the first frame), detections/frame
and the class histogram. Use it on the laptop to size FPS/imgsz for the demo.
"""

from __future__ import annotations

import argparse
import collections
import json
import statistics
import time
from pathlib import Path


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--weights", required=True)
    ap.add_argument("--frames", required=True)
    ap.add_argument("--n", type=int, default=40)
    ap.add_argument("--imgsz", type=int, default=640)
    ap.add_argument("--device", default=None)
    ap.add_argument("--conf", type=float, default=0.25)
    ap.add_argument("--track", action="store_true")
    a = ap.parse_args()

    import torch
    from ultralytics import YOLO

    dev = a.device or ("cuda:0" if torch.cuda.is_available() else "cpu")
    files = sorted(Path(a.frames).glob("*.jpg"))
    step = max(1, len(files) // a.n) if not a.track else 1
    files = files[::step][: a.n]
    t0 = time.perf_counter()
    m = YOLO(a.weights)
    load_s = time.perf_counter() - t0
    lat, ndet, hist = [], [], collections.Counter()
    for f in files:
        t = time.perf_counter()
        if a.track:
            r = m.track(str(f), persist=True, tracker="bytetrack.yaml", imgsz=a.imgsz, conf=a.conf, device=dev, verbose=False)[0]
        else:
            r = m.predict(str(f), imgsz=a.imgsz, conf=a.conf, device=dev, verbose=False)[0]
        lat.append((time.perf_counter() - t) * 1000)
        ndet.append(0 if r.boxes is None else len(r.boxes))
        if r.boxes is not None:
            hist.update(r.names[int(c)] for c in r.boxes.cls)
    warm = lat[1:] or lat
    print(json.dumps({
        "weights": Path(a.weights).name, "device": dev, "imgsz": a.imgsz, "track": a.track, "frames": len(files),
        "torch_threads": torch.get_num_threads(), "load_s": round(load_s, 2),
        "first_ms": round(lat[0], 1), "warm_mean_ms": round(statistics.mean(warm), 1),
        "warm_p90_ms": round(sorted(warm)[int(0.9 * (len(warm) - 1))], 1),
        "dets_per_frame": round(statistics.mean(ndet), 2), "classes": dict(hist.most_common(10)),
    }, indent=1))


if __name__ == "__main__":
    main()
