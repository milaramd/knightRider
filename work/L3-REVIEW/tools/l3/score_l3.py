"""Score rodi-grade l3 outputs against gauge labels (the organisers' metric, as we understand it).

    python3 tools/l3/score_l3.py --pred out/l3 --labels calib-data/labels.csv [--truth truth.csv]

Element folders are matched to labels by the tyre id prefix (`t07_opA_card` -> t07).
Metric: mean |pred - gauge| over all non-null zones (pred is already rounded to 0.1 mm),
plus % <= 0.5 / <= 1.0 mm, nulls counted separately (a null is a miss, not a zero).
Standard library only.
"""

from __future__ import annotations

import argparse
import csv
import json
import statistics
from collections import defaultdict
from pathlib import Path


def load_labels(path: Path, col: str | None) -> dict[tuple[str, str], float]:
    out = {}
    with open(path) as f:
        for r in csv.DictReader(f):
            if col:
                v = float(r[col])
            else:
                vs = [float(r[k].replace(",", ".")) for k in ("gauge1_mm", "gauge2_mm", "gauge3_mm") if r.get(k)]
                v = statistics.median(vs)
            out[(r["tyre_id"], r["zone"].upper())] = v
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--pred", required=True)
    ap.add_argument("--labels", required=True)
    ap.add_argument("--truth", default=None, help="truth.csv (synthetic only): also score vs exact depth")
    a = ap.parse_args()
    refs = {"gauge": load_labels(Path(a.labels), None)}
    if a.truth:
        refs["truth"] = load_labels(Path(a.truth), "depth_mm")
    for name, ref in refs.items():
        errs, nulls, by = [], 0, defaultdict(list)
        for p in sorted(Path(a.pred).glob("*.json")):
            if p.name.startswith("_"):
                continue
            d = json.loads(p.read_text())
            tyre = d["element"].split("_")[0]
            meth = d["element"].split("_")[-1]
            for z, k in (("INNER", "inner_mm"), ("CENTER", "center_mm"), ("OUTER", "outer_mm")):
                if (tyre, z) not in ref:
                    continue
                if d.get(k) is None:
                    nulls += 1
                    continue
                e = d[k] - ref[(tyre, z)]
                errs.append(e)
                by[meth].append(e)
        if not errs:
            print(name, "no matches")
            continue
        ae = [abs(e) for e in errs]
        print(f"vs {name}: n={len(errs)} nulls={nulls} MAE={statistics.mean(ae):.3f} bias={statistics.mean(errs):+.3f} "
              f"<=0.5: {100*sum(x <= 0.5 + 1e-9 for x in ae)/len(ae):.0f}%  <=1.0: {100*sum(x <= 1.0 + 1e-9 for x in ae)/len(ae):.0f}%")
        for m, es in sorted(by.items()):
            print(f"   {m}: n={len(es)} MAE={statistics.mean(abs(e) for e in es):.3f} bias={statistics.mean(es):+.3f}")


if __name__ == "__main__":
    main()
