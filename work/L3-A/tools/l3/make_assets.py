"""Generate the printable L3 option-A targets (exact millimetres) as SVG and PDF.

    cd worker && uv run python ../tools/l3/make_assets.py --out ../assets/l3

Outputs:
    profile_card_a4.svg/.pdf   2 tangent-profile cards (A1) per A4 page
    depth_stick_a4.svg/.pdf    5 depth sticks (A2) per A4 page
Geometry comes from worker/rodi_worker/l3_targets.py (single source of truth).

PRINT AT 100 % ("Actual size", never "Fit to page"), then measure the check
bars with a ruler: 80.0 mm (card) / 100.0 mm (stick page). A 2 % print-scale
error is a 2 % depth error that only the bench calibration would catch.
The PDF is written by hand (no cairo dependency): vector rectangles and lines,
Helvetica base-14 text (ASCII only).
"""

from __future__ import annotations

import argparse
import sys
from pathlib import Path

import cv2

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "worker"))
from rodi_worker.l3_targets import ARUCO_DICT, DEPTH_STICK, MAGENTA_RGB, PROFILE_CARD, Target  # noqa: E402

A4 = (210.0, 297.0)
BLACK = (0, 0, 0)
GREY = (150, 150, 150)


class Page:
    """Drawing list in page mm, y downwards (SVG convention)."""

    def __init__(self, w: float, h: float):
        self.w, self.h = w, h
        self.items: list[tuple] = []

    def rect(self, x, y, w, h, fill=BLACK):
        self.items.append(("rect", x, y, w, h, fill))

    def line(self, x1, y1, x2, y2, width=0.2, color=BLACK, dash=False):
        self.items.append(("line", x1, y1, x2, y2, width, color, dash))

    def text(self, x, y, size_mm, s, anchor="start", color=BLACK):
        self.items.append(("text", x, y, size_mm, s, anchor, color))

    # ---- output
    def svg(self) -> str:
        out = [f'<svg xmlns="http://www.w3.org/2000/svg" width="{self.w}mm" height="{self.h}mm" '
               f'viewBox="0 0 {self.w} {self.h}">', f'<rect width="{self.w}" height="{self.h}" fill="#fff"/>']
        for it in self.items:
            if it[0] == "rect":
                _, x, y, w, h, c = it
                out.append(f'<rect x="{x:.4f}" y="{y:.4f}" width="{w:.4f}" height="{h:.4f}" fill="rgb{c}" shape-rendering="crispEdges"/>')
            elif it[0] == "line":
                _, x1, y1, x2, y2, w, c, dash = it
                da = ' stroke-dasharray="1.5 1"' if dash else ""
                out.append(f'<line x1="{x1:.4f}" y1="{y1:.4f}" x2="{x2:.4f}" y2="{y2:.4f}" stroke="rgb{c}" stroke-width="{w}"{da}/>')
            else:
                _, x, y, s, t, a, c = it
                anc = {"start": "start", "middle": "middle", "end": "end"}[a]
                t = t.replace("&", "&amp;").replace("<", "&lt;")
                out.append(f'<text x="{x:.3f}" y="{y:.3f}" font-family="Helvetica,Arial,sans-serif" font-size="{s}" '
                           f'text-anchor="{anc}" fill="rgb{c}">{t}</text>')
        out.append("</svg>")
        return "\n".join(out)

    def pdf_stream(self) -> bytes:
        k = 72 / 25.4
        ops = []
        for it in self.items:
            if it[0] == "rect":
                _, x, y, w, h, c = it
                ops.append(f"{c[0]/255:.4f} {c[1]/255:.4f} {c[2]/255:.4f} rg {x*k:.4f} {(self.h-y-h)*k:.4f} {w*k:.4f} {h*k:.4f} re f")
            elif it[0] == "line":
                _, x1, y1, x2, y2, w, c, dash = it
                d = "[4.25 2.83] 0 d" if dash else "[] 0 d"
                ops.append(f"{c[0]/255:.4f} {c[1]/255:.4f} {c[2]/255:.4f} RG {w*k:.4f} w {d} "
                           f"{x1*k:.4f} {(self.h-y1)*k:.4f} m {x2*k:.4f} {(self.h-y2)*k:.4f} l S")
            else:
                _, x, y, s, t, a, c = it
                size = s * k
                width = 0.5 * size * len(t)  # rough Helvetica advance for centring
                xx = x * k - (width / 2 if a == "middle" else width if a == "end" else 0)
                t = t.encode("ascii", "replace").decode().replace("\\", "\\\\").replace("(", "\\(").replace(")", "\\)")
                ops.append(f"{c[0]/255:.4f} {c[1]/255:.4f} {c[2]/255:.4f} rg BT /F1 {size:.3f} Tf {xx:.4f} {(self.h-y)*k:.4f} Td ({t}) Tj ET")
        return "\n".join(ops).encode()


def write_pdf(pages: list[Page], path: Path):
    k = 72 / 25.4
    objs: list[bytes] = []
    n_pages = len(pages)
    # 1 catalog, 2 pages, 3 font, then (page, content) pairs
    kids = " ".join(f"{4 + 2*i} 0 R" for i in range(n_pages))
    objs.append(b"<< /Type /Catalog /Pages 2 0 R >>")
    objs.append(f"<< /Type /Pages /Kids [{kids}] /Count {n_pages} >>".encode())
    objs.append(b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
    for i, p in enumerate(pages):
        st = p.pdf_stream()
        objs.append(f"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 {p.w*k:.4f} {p.h*k:.4f}] "
                    f"/Resources << /Font << /F1 3 0 R >> >> /Contents {5 + 2*i} 0 R >>".encode())
        objs.append(f"<< /Length {len(st)} >>\nstream\n".encode() + st + b"\nendstream")
    out = bytearray(b"%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
    offs = []
    for i, o in enumerate(objs):
        offs.append(len(out))
        out += f"{i+1} 0 obj\n".encode() + o + b"\nendobj\n"
    xref = len(out)
    out += f"xref\n0 {len(objs)+1}\n0000000000 65535 f \n".encode()
    for o in offs:
        out += f"{o:010d} 00000 n \n".encode()
    out += f"trailer\n<< /Size {len(objs)+1} /Root 1 0 R >>\nstartxref\n{xref}\n%%EOF\n".encode()
    path.write_bytes(bytes(out))


def draw_marker(pg: Page, ox: float, oy: float, t: Target, m):
    """ox, oy = page position of the target origin (bottom-centre); target y up."""
    d = cv2.aruco.getPredefinedDictionary(getattr(cv2.aruco, ARUCO_DICT))
    bits = d.generateImageMarker(m.id, 6)
    cell = m.size / 6
    x0, ytop = m.cx - m.size / 2, m.cy + m.size / 2
    for i in range(6):
        for j in range(6):
            if bits[i, j] < 128:
                # tiny overlap (0.01 mm) avoids hairline gaps between cells in some viewers
                pg.rect(ox + x0 + j * cell - 0.005, oy - (ytop - i * cell) - 0.005, cell + 0.01, cell + 0.01)
    # ID label beside the marker's top edge (never below it: rows just above the
    # fold / stick zero are the worker's white reference)
    pg.text(ox + m.cx, oy - (m.cy + m.size / 2) - 1.0, 1.8, f"ID {m.id}", "middle", GREY)


def ruler(pg: Page, x0: float, y: float, length: float, label: str):
    pg.rect(x0, y, length, 0.5)
    for i in range(int(length) + 1):
        h = 3.0 if i % 10 == 0 else 2.0 if i % 5 == 0 else 1.2
        pg.line(x0 + i, y + 0.5, x0 + i, y + 0.5 + h, 0.12)
    pg.text(x0 + length / 2, y + 6.2, 2.3, label, "middle")


def card(pg: Page, ox: float, oy: float):
    t = PROFILE_CARD
    W = t.width
    # cut outline (grey) incl. flap
    for (x1, y1, x2, y2) in [(-W / 2, -t.face_height, W / 2, -t.face_height), (-W / 2, t.flap, W / 2, t.flap),
                             (-W / 2, -t.face_height, -W / 2, t.flap), (W / 2, -t.face_height, W / 2, t.flap)]:
        pg.line(ox + x1, oy + y1, ox + x2, oy + y2, 0.15, GREY)
    # fold marks outside the card + dashed fold line (under the band's lower edge)
    pg.line(ox - W / 2 - 6, oy, ox - W / 2 - 1, oy, 0.3)
    pg.line(ox + W / 2 + 1, oy, ox + W / 2 + 6, oy, 0.3)
    pg.line(ox - W / 2, oy, ox + W / 2, oy, 0.1, GREY, dash=True)
    r, g, b = MAGENTA_RGB
    pg.rect(ox - W / 2, oy - t.band_height, W, t.band_height, (r, g, b))
    for m in t.markers:
        draw_marker(pg, ox, oy, t, m)
    pg.text(ox, oy - 66, 3.2, "RODI Vision  L3  perfil", "middle")
    pg.text(ox, oy - 61.5, 2.3, "EXTERIOR (DOT / mida)  ----->", "middle")
    ruler(pg, ox - 40, oy - 38.5, 80, "comprova: 80,0 mm (imprimir al 100 %)")
    pg.text(ox, oy - 15.0, 2.1, "doblegar 90 graus a la linia magenta", "middle", GREY)
    pg.text(ox, oy - 11.5, 2.1, "la linia magenta toca els tacs, al cim", "middle", GREY)
    # flap: instructions (hidden behind the face when in use)
    for i, s in enumerate([
        "SOLAPA: queda sobre la banda de rodament, darrere del cim.",
        "1. Pneumatic dret. Full blanc darrere (fons clar).",
        "2. Targeta dreta sobre el cim, fletxa cap al costat EXTERIOR.",
        "3. Mobil a l'alcada de la linia magenta (o 1 cm per sota), a 30 cm.",
        "4. Creu de la pantalla sobre cada solc: 1 foto per solc (int, centre, ext).",
        "5. Gira el pneumatic ~1/8 de volta i repeteix (evita el testimoni TWI).",
    ]):
        pg.text(ox - W / 2 + 5, oy + 6 + 4.0 * i, 2.2, s, "start", (90, 90, 90))


def stick(pg: Page, ox: float, oy: float, idx: int):
    t = DEPTH_STICK
    W = t.width
    for (x1, y1, x2, y2) in [(-W / 2, -t.face_height, W / 2, -t.face_height),
                             (-W / 2, -t.face_height, -W / 2, 0), (W / 2, -t.face_height, W / 2, 0)]:
        pg.line(ox + x1, oy + y1, ox + x2, oy + y2, 0.15, GREY)
    # bottom edge = zero of the scale: printed hairline, cut ON it after laminating
    pg.line(ox - W / 2 - 4, oy, ox + W / 2 + 4, oy, 0.1)
    pg.text(ox, oy + 3, 1.6, "tallar aqui (0)", "middle", GREY)
    for m in t.markers:
        draw_marker(pg, ox, oy, t, m)
    # side scales outside the measuring zone (|x| <= 10 mm stays white)
    for side in (-1, 1):
        for i in range(0, 21):
            L = 2.5 if i % 5 == 0 else 1.5
            x_edge = ox + side * W / 2
            pg.line(x_edge, oy - i, x_edge - side * L, oy - i, 0.1)
        pg.text(ox + side * (W / 2 - 3.2), oy - 9.4, 1.6, "10", "middle")
        pg.text(ox + side * (W / 2 - 3.2), oy - 19.4, 1.6, "20", "middle")
    pg.text(ox, oy - t.face_height + 4, 2.0, f"RODI L3 pal #{idx}", "middle")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", default="assets/l3")
    a = ap.parse_args()
    out = Path(a.out)
    out.mkdir(parents=True, exist_ok=True)

    pc = Page(*A4)
    card(pc, A4[0] / 2, 100.0)
    card(pc, A4[0] / 2, 225.0)
    pc.text(A4[0] / 2, 12, 3.0, "RODI Vision - L3 targeta de perfil (A1). Imprimir al 100 %, paper 250-300 g/m2.", "middle")
    pc.text(A4[0] / 2, 289, 2.4, f"ArUco {ARUCO_DICT}, IDs 0-3, costat {PROFILE_CARD.markers[0].size:.0f} mm. "
            "Distancia entre vores exteriors ID0-ID1: "
            f"{PROFILE_CARD.markers[1].cx - PROFILE_CARD.markers[0].cx + PROFILE_CARD.markers[0].size:.1f} mm", "middle")

    ps = Page(*A4)
    for i in range(5):
        stick(ps, 25 + i * 40, 130.0, i + 1)
    ps.text(A4[0] / 2, 12, 3.0, "RODI Vision - L3 pal de profunditat (A2). Plastificar, despres tallar.", "middle")
    for i, s in enumerate([
        "1. Plastifica el full SENCER; despres talla cada pal exactament per la linia '0' (la vora inferior es el zero).",
        "2. Introdueix el pal al solc fins al fons, cara impresa cap a fora, recolzat a la paret del solc del costat del mobil.",
        "3. Foto de costat, mobil gairebe arran de la banda (< 10 graus), a 20-30 cm. 1 foto per solc: int, centre, ext.",
        "4. Evita el testimoni TWI (triangle al flanc). Usa SEMPRE el mateix pal a la calibracio i a la prova.",
    ]):
        ps.text(15, 150 + 5 * i, 2.4, s)
    ruler(ps, 55, 180, 100, "comprova: 100,0 mm (imprimir al 100 %)")
    ps.text(A4[0] / 2, 289, 2.4, f"ArUco {ARUCO_DICT}, IDs 10-11, costat {DEPTH_STICK.markers[0].size:.0f} mm; "
            "zona de mesura |x| <= 10 mm, y 0-20 mm (blanca).", "middle")

    (out / "profile_card_a4.svg").write_text(pc.svg())
    (out / "depth_stick_a4.svg").write_text(ps.svg())
    write_pdf([pc], out / "profile_card_a4.pdf")
    write_pdf([ps], out / "depth_stick_a4.pdf")
    print("wrote", *sorted(p.name for p in out.iterdir()))


if __name__ == "__main__":
    main()
