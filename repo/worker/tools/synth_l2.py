"""Build the L2 synthetic bench set: the union of the three option sets, one sub-directory per tyre.

    uv run python tools/synth_l2.py --out /tmp/l2-synth      (then: make l2-bench IN=/tmp/l2-synth)

    a-*  flat close-ups, size.jpg + dot.jpg per tyre       (tools/synth_sidewall.py, option A, n=12)
    b-*  curved whole wheels, one photo                    (tools/synth_wheel.py,    option B, n=18)
    c-*  embossed close-ups: full / size-only / DOT-only   (tools/synth_embossed.py, option C, n=36)

labels.csv: element,set,size,load_speed,dot,difficulty  ('-' = not in the photo: null is correct).
SYNTHETIC renders (clean fonts, no wear/dirt): they prove the pipeline, not real-rubber accuracy.
"""

from __future__ import annotations

import argparse
import csv
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))


def norm(s: str) -> str:
    return s.replace(" ", "").upper()


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", required=True)
    ap.add_argument("--seed", type=int, default=7)
    a = ap.parse_args()
    tmp = tempfile.mkdtemp(prefix="l2synth-")
    run = lambda tool, sub, n: subprocess.run(  # noqa: E731
        [sys.executable, os.path.join(HERE, tool), "--out", os.path.join(tmp, sub), "--n", str(n), "--seed", str(a.seed)], check=True)
    run("synth_sidewall.py", "a", 12)
    run("synth_wheel.py", "b", 18)
    run("synth_embossed.py", "c", 36)
    os.makedirs(a.out, exist_ok=True)
    rows = []

    def put(e: str, files: list[tuple[str, str]]) -> None:
        d = os.path.join(a.out, e)
        os.makedirs(d, exist_ok=True)
        for src, name in files:
            shutil.copy(src, os.path.join(d, f"{e}{name}"))

    for r in csv.DictReader(open(os.path.join(tmp, "a", "labels.csv"))):
        e = "a-" + r["element"]
        put(e, [(os.path.join(tmp, "a", r["element"], f), "__" + f) for f in ("size.jpg", "dot.jpg")])
        rows.append(dict(element=e, set="A", size=norm(r["size"]), load_speed=norm(r["load_speed"]), dot=r["dot_date"], difficulty=r["difficulty"]))
    for r in csv.DictReader(open(os.path.join(tmp, "b", "labels.csv"))):
        e = "b-" + r["id"]
        put(e, [(os.path.join(tmp, "b", r["id"] + ".jpg"), ".jpg")])
        diff = {"s100": "easy", "s60": "medium", "s35": "hard"}[r["id"].split("_")[-1]]
        rows.append(dict(element=e, set="B", size=norm(r["size"]), load_speed=norm(r["load_speed"]),
                         dot=f"{int(r['dot_week']):02d}{int(r['dot_year']) % 100:02d}", difficulty=diff))
    for r in csv.DictReader(open(os.path.join(tmp, "c", "labels.csv"))):
        e = "c-" + r["element"]
        put(e, [(os.path.join(tmp, "c", r["element"] + ".jpg"), ".jpg")])
        rows.append(dict(element=e, set="C", size=norm(r["size"]), load_speed=norm(r["load_speed"]), dot=r["dot"],
                         difficulty=r["element"].split("_")[1]))
    with open(os.path.join(a.out, "labels.csv"), "w", newline="") as f:
        w = csv.DictWriter(f, fieldnames=list(rows[0]))
        w.writeheader()
        w.writerows(rows)
    shutil.rmtree(tmp, ignore_errors=True)
    print(f"wrote {len(rows)} tyres to {a.out}")


if __name__ == "__main__":
    main()
