"""Fictional sample visits for the "Reportes" screens (no RODI data, safe to commit).

Each visit = one walk-around intake (rodi.intake.v1) + one tyre report input
(rodi.report-input.v1). `make sample-reportes` runs this, then finalizes the
intakes with `rodi-l5 finalize` and builds the tyre reports with `rodi-grade l4`,
so labels, summaries and traffic lights come from the real code.

    python3 tools/sample_reportes.py --out testdata/reportes

Writes, flat so the dir works as RODI_L5_OUT for the current /l5 screens:
    <out>/<visit>.json              rodi.intake.v1 (raw, before finalize)
    <out>/<visit>_frames/kf_*.png   placeholder keyframes (drawn, not photos)
    <out>/inputs/<visit>.json       rodi.report-input.v1
    <out>/_index.json               visit list: plate, date, check-in/out link, file names
Plates, cars and damages are invented.
"""

from __future__ import annotations

import argparse
import json
import os

from PIL import Image, ImageDraw, ImageFont

# Clockwise walk starting at the front (driver-seat convention: LEFT = driver side).
WALK = ["FRONT", "FRONT_RIGHT", "RIGHT", "REAR_RIGHT", "REAR", "REAR_LEFT", "LEFT", "FRONT_LEFT"]
SECTOR_S = 6.0

FRONT = {"BUMPER_FRONT", "HEADLIGHT", "BONNET", "WINDSHIELD"}
REAR = {"BUMPER_REAR", "TAILLIGHT", "TAILGATE", "REAR_WINDOW"}

COLORS = {"Gris": (150, 154, 160), "Blanco": (230, 230, 228), "Rojo": (190, 40, 40),
          "Azul": (40, 80, 170), "Negro": (35, 35, 40)}

VISITS = [
    {
        "id": "4821KLM-entrada", "kind": "CHECKIN", "date": "2026-11-24",
        "vehicle": {"plate": "4821 KLM", "make_model": "Seat León", "color": "Gris",
                    "odometer_km": 61250, "order_no": "OT-2611-014", "centre": "Lleida"},
        "damages": [
            ("BUMPER_FRONT", "LEFT", "esquina", "SCRATCH", 0.86, "CONFIRMED", "MEDIUM"),
            ("DOOR_REAR", "RIGHT", "zona baja", "DENT", 0.72, "PENDING", "MEDIUM"),
            ("WINDSHIELD", "CENTER", None, "CHIP", 0.58, "PENDING", "LOW"),
        ],
        "tyre": "205/55 R16 91V DOT 4B2X 2221",
        "tread": {"FL": (5.0, 5.2, 5.1), "FR": (4.8, 5.0, 4.9), "RL": (2.3, 2.5, 2.6), "RR": (2.5, 2.7, 2.6)},
    },
    {
        "id": "4821KLM-salida", "kind": "CHECKOUT", "checkin": "4821KLM-entrada", "date": "2026-11-26",
        "vehicle": {"plate": "4821 KLM", "make_model": "Seat León", "color": "Gris",
                    "odometer_km": 61262, "order_no": "OT-2611-014", "centre": "Lleida"},
        "damages": [
            ("BUMPER_FRONT", "LEFT", "esquina", "SCRATCH", 0.84, "PENDING", "MEDIUM"),
            ("DOOR_REAR", "RIGHT", "zona baja", "DENT", 0.70, "PENDING", "MEDIUM"),
            ("WINDSHIELD", "CENTER", None, "CHIP", 0.55, "PENDING", "LOW"),
            ("RIM_FRONT", "RIGHT", None, "SCUFF", 0.81, "PENDING", "LOW"),  # new at check-out
        ],
        "tyre": "205/55 R16 91V DOT 4B2X 2221",
        "tyre_rear": "205/55 R16 91V DOT 7HK3 4026",  # rear axle replaced in the workshop
        "tread": {"FL": (5.0, 5.2, 5.1), "FR": (4.8, 5.0, 4.9), "RL": (8.0, 8.1, 8.0), "RR": (8.1, 8.0, 8.0)},
    },
    {
        "id": "2093HJP", "kind": "CHECKIN", "date": "2026-11-25",
        "vehicle": {"plate": "2093 HJP", "make_model": "Toyota Corolla", "color": "Blanco",
                    "odometer_km": 23900, "order_no": "OT-2611-019", "centre": "Lleida"},
        "damages": [],
        "tyre": "225/45 R17 94W DOT 9XC1 1825",
        "tread": {"FL": (6.7, 6.9, 6.8), "FR": (6.9, 7.0, 6.8), "RL": (7.1, 7.2, 7.0), "RR": (7.0, 7.1, 7.0)},
    },
    {
        "id": "7310LBC", "kind": "CHECKIN", "date": "2026-11-27",
        "vehicle": {"plate": "7310 LBC", "make_model": "Renault Clio", "color": "Rojo",
                    "odometer_km": 142300, "order_no": "OT-2611-027", "centre": "Lleida"},
        "damages": [
            ("BUMPER_REAR", "CENTER", None, "SCUFF", 0.90, "CONFIRMED", "MEDIUM"),
            ("MIRROR", "LEFT", "carcasa", "CRACK", 0.77, "CONFIRMED", "HIGH"),
            ("QUARTER_REAR", "LEFT", None, "SCRATCH", 0.45, "REJECTED", "LOW"),  # reflection, discarded
            ("HEADLIGHT", "RIGHT", None, "FADED", 0.66, "PENDING", "LOW"),
        ],
        "tyre": "185/65 R15 88H DOT AB12 0919",
        "tread": {"FL": (1.1, 1.4, 1.9), "FR": (1.3, 1.5, 2.0), "RL": (4.1, 4.3, 4.2), "RR": (4.3, 4.4, 4.5)},
    },
    {
        "id": "5567GTR", "kind": "CHECKIN", "date": "2026-11-28",
        "vehicle": {"plate": "5567 GTR", "make_model": "Volkswagen Golf", "color": "Azul",
                    "odometer_km": 98410, "order_no": "OT-2611-031", "centre": "Lleida"},
        "damages": [
            ("DOOR_FRONT", "LEFT", None, "DENT", 0.69, "PENDING", "MEDIUM"),
            ("SILL", "LEFT", "junto al paso de rueda", "SCUFF", 0.62, "PENDING", "LOW"),
        ],
        "tyre": "205/55 R16 91V DOT 3DF8 1516",
        "tread": {"FL": (3.2, 3.5, 3.4), "FR": (3.4, 3.6, 3.7), "RL": (3.1, 3.2, 3.3), "RR": (3.4, 3.5, 3.6)},
    },
    {
        "id": "1188MNZ", "kind": "CHECKIN", "date": "2026-11-29",
        "vehicle": {"plate": "1188 MNZ", "make_model": "Peugeot 3008", "color": "Negro",
                    "odometer_km": 45020, "order_no": "OT-2611-036", "centre": "Lleida"},
        "error": "Vídeo demasiado corto (6 s): no se ve la parte trasera",
        "damages": [],
        "tyre": "225/55 R18 98V DOT 5KL2 3124",
        "tread": {"FL": (6.1, 6.2, 6.0), "FR": (5.9, 6.0, 6.1), "RL": (5.8, 5.8, 5.7), "RR": (5.9, 6.0, 5.8)},
    },
]


def view_for(part: str, side: str) -> str:
    if part in FRONT:
        return {"LEFT": "FRONT_LEFT", "RIGHT": "FRONT_RIGHT"}.get(side, "FRONT")
    if part in REAR:
        return {"LEFT": "REAR_LEFT", "RIGHT": "REAR_RIGHT"}.get(side, "REAR")
    return "LEFT" if side == "LEFT" else "RIGHT"


def font(size: int):
    for p in ("/usr/share/fonts/TTF/DejaVuSans.ttf", "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf"):
        if os.path.exists(p):
            return ImageFont.truetype(p, size)
    return ImageFont.load_default()


def draw_frame(path: str, plate: str, view: str, body: tuple[int, int, int]) -> None:
    """Flat placeholder: a car outline seen from `view`. Clearly not a photo."""
    w, h = 640, 360
    im = Image.new("RGB", (w, h), (24, 28, 36))
    d = ImageDraw.Draw(im)
    d.rectangle([0, 270, w, h], fill=(48, 50, 56))  # floor
    dark = tuple(max(0, c - 60) for c in body)
    if view in ("LEFT", "RIGHT"):
        d.rounded_rectangle([90, 160, 550, 260], 24, fill=body)
        d.polygon([(190, 160), (250, 100), (420, 100), (480, 160)], fill=body)
        d.polygon([(205, 158), (255, 110), (330, 110), (330, 158)], fill=(90, 120, 150))
        d.polygon([(340, 158), (340, 110), (415, 110), (462, 158)], fill=(90, 120, 150))
        for cx in (180, 460):
            d.ellipse([cx - 38, 222, cx + 38, 298], fill=(20, 20, 20))
            d.ellipse([cx - 20, 240, cx + 20, 280], fill=(170, 170, 175))
    else:  # front / rear / corners: frontal box
        skew = {"FRONT_RIGHT": 30, "REAR_RIGHT": 30, "FRONT_LEFT": -30, "REAR_LEFT": -30}.get(view, 0)
        d.rounded_rectangle([170 + skew, 150, 470 + skew, 265], 20, fill=body)
        d.polygon([(215 + skew, 150), (250 + skew, 90), (390 + skew, 90), (425 + skew, 150)], fill=body)
        d.polygon([(228 + skew, 146), (258 + skew, 100), (382 + skew, 100), (412 + skew, 146)], fill=(90, 120, 150))
        lamp = (250, 240, 200) if view.startswith("FRONT") else (200, 30, 30)
        d.rectangle([185 + skew, 175, 240 + skew, 195], fill=lamp)
        d.rectangle([400 + skew, 175, 455 + skew, 195], fill=lamp)
        d.rectangle([280 + skew, 225, 360 + skew, 245], fill=(235, 235, 235))
        d.text((292 + skew, 228), plate, fill=(20, 20, 20), font=font(12))
        for x in (175, 430):
            d.rectangle([x + skew, 255, x + 35 + skew, 295], fill=(20, 20, 20))
    d.rectangle([0, 0, w, 28], fill=dark)
    d.text((10, 6), f"MUESTRA · {plate} · {view}", fill=(255, 255, 255), font=font(14))
    im.save(path, optimize=True)


def build_intake(v: dict, out: str) -> dict:
    el = v["id"]
    frames_dir = f"{el}_frames"
    failed = "error" in v
    walk: dict = {"direction": "UNKNOWN"}
    if not failed:
        os.makedirs(os.path.join(out, frames_dir), exist_ok=True)
        sectors, keyframes, kf_path = [], [], {}
        for i, view in enumerate(WALK):
            t0, t1 = i * SECTOR_S, (i + 1) * SECTOR_S
            t = round(t0 + SECTOR_S / 2, 2)
            name = f"kf_{i:04d}_t{t:06.2f}.png"
            draw_frame(os.path.join(out, frames_dir, name), v["vehicle"]["plate"], view,
                       COLORS[v["vehicle"]["color"]])
            sectors.append({"view": view, "t_start_s": t0, "t_end_s": t1})
            keyframes.append({"t_s": t, "view": view, "path": f"{frames_dir}/{name}", "sharpness": 0.8})
            kf_path[view] = (t, f"{frames_dir}/{name}")
        walk = {"direction": "CW", "method": "sample", "sectors": sectors, "keyframes": keyframes}
    damages = []
    for n, (part, side, pos, typ, conf, status, sev) in enumerate(v["damages"], 1):
        view = view_for(part, side)
        t, path = kf_path[view]
        damages.append({
            "n": n, "part": part, "side": side, "position": pos, "zone_label_es": "",
            "type": typ, "severity": sev, "confidence": conf, "status": status, "source": "AI",
            "t_start_s": round(t - 1.0, 2), "t_end_s": round(t + 1.0, 2),
            "evidence": {"frame_t_s": t, "overview_path": path,
                         "bbox": [round(0.25 + 0.08 * (n % 4), 2), 0.45, 0.14, 0.12]},
            "group_id": None,
        })
    intake = {
        "schema": "rodi.intake.v1", "level": 5, "element": el, "ok": not failed,
        "elapsed_ms": 0, "side_convention": "VEHICLE_DRIVER_SEAT",
        "vehicle": {k: v["vehicle"][k] for k in ("plate", "make_model", "color")},
        "video": {"file": f"{el}.mp4", "duration_s": 6.0 if failed else SECTOR_S * len(WALK),
                  "fps": 30, "width": 1920, "height": 1080},
        "walk": walk, "damages": damages, "no_damage_parts": [],
        "notes": ["Datos de muestra inventados (tools/sample_reportes.py)."],
    }
    if failed:
        intake["error"] = v["error"]
    return intake


def build_report_input(v: dict) -> dict:
    wheels = {}
    for pos, (inner, center, outer) in v["tread"].items():
        code = v.get("tyre_rear", v["tyre"]) if pos in ("RL", "RR") else v["tyre"]
        wheels[pos] = {"inner_mm": inner, "center_mm": center, "outer_mm": outer, "source": "AUTO", "tyre": code}
    return {"schema": "rodi.report-input.v1", "vehicle": v["vehicle"], "wheels": wheels}


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--out", default="testdata/reportes")
    a = ap.parse_args()
    os.makedirs(os.path.join(a.out, "inputs"), exist_ok=True)
    index = []
    for v in VISITS:
        for name, doc in ((f"{v['id']}.json", build_intake(v, a.out)),
                          (f"inputs/{v['id']}.json", build_report_input(v))):
            with open(os.path.join(a.out, name), "w", encoding="utf-8") as f:
                json.dump(doc, f, ensure_ascii=False, indent=2)
                f.write("\n")
        index.append({
            "id": v["id"], "plate": v["vehicle"]["plate"], "make_model": v["vehicle"]["make_model"],
            "date": v["date"], "kind": v["kind"], "checkin": v.get("checkin"),
            "intake": f"{v['id']}.json", "report": f"{v['id']}.report.json",
        })
    with open(os.path.join(a.out, "_index.json"), "w", encoding="utf-8") as f:
        json.dump({"schema": "rodi.reportes-sample.v0", "note": "Invented sample data, not RODI's.",
                   "visits": index}, f, ensure_ascii=False, indent=2)
        f.write("\n")
    print(f"{len(VISITS)} visits -> {a.out}")


if __name__ == "__main__":
    main()
