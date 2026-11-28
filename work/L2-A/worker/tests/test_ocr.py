import cv2
import numpy as np
import pytest

from rodi_worker import preprocess


def _embossed(text: str = "205/55 R16 91V") -> np.ndarray:
    m8 = np.zeros((160, 900), np.uint8)
    cv2.putText(m8, text, (20, 110), cv2.FONT_HERSHEY_DUPLEX, 2.2, 255, 7)
    mask = m8.astype(np.float32) / 255.0
    h = cv2.GaussianBlur(mask, (0, 0), 1.5) * 4
    gy, gx = np.gradient(h)
    shade = np.clip(0.5 - 0.6 * gx - 0.3 * gy, 0, 1)
    img = (35 + 60 * shade).astype(np.uint8)
    return cv2.cvtColor(img, cv2.COLOR_GRAY2BGR)


def test_variants_and_box_roundtrip() -> None:
    img = _embossed()
    vs = preprocess.make_variants(img, ("flat", "emboss", "inv", "tophat", "gray"), (-4.0, 0.0, 4.0))
    assert len(vs) == 15 and {v.kind for v in vs} == {"flat", "emboss", "inv", "tophat", "gray"}
    for v in vs:
        assert v.img.dtype == np.uint8 and v.img.ndim == 2
        # a point mapped into variant space and back must land where it started
        p = np.array([[100.0, 50.0], [800.0, 50.0], [800.0, 120.0], [100.0, 120.0]])
        fwd = (np.hstack([p, np.ones((4, 1))]) @ v.M.T)
        back = np.array(preprocess.unmap_box(fwd, v.M))
        assert np.abs(back - p).max() < 0.2


def test_tiles_map_back() -> None:
    img = _embossed()
    vs = preprocess.make_variants(img, ("flat", "inv", "emboss"), (-4.0, 0.0))
    ts = preprocess.make_tiles(vs)
    assert len(ts) == 6 and all("#t" in t.name and t.angle == 0 for t in ts)
    t = ts[2]  # right-most flat tile
    p = np.array([[10.0, 20.0], [30.0, 20.0], [30.0, 40.0], [10.0, 40.0]])
    back = np.array(preprocess.unmap_box(p, t.M))
    x0 = img.shape[1] - img.shape[1] // 2
    assert abs(back[0, 0] - (10 + x0)) <= 1 and abs(back[0, 1] - 20) < 0.01


def test_flatten_boosts_local_contrast() -> None:
    img = _embossed()
    g = cv2.cvtColor(img, cv2.COLOR_BGR2GRAY)
    ramp = np.linspace(0.4, 1.0, g.shape[1])[None, :]
    g2 = (g * ramp).astype(np.uint8)  # simulated flash falloff
    f = preprocess.flatten(g2)
    assert f.std() > g2.std()


def test_ocr_reads_rendered_code(monkeypatch) -> None:
    pytest.importorskip("rapidocr")
    monkeypatch.setenv("RODI_OCR_VARIANTS", "flat")
    monkeypatch.setenv("RODI_OCR_ROTATIONS", "0")
    from rodi_worker import ocr

    ok, buf = cv2.imencode(".jpg", _embossed())
    out = ocr.read_sidewall([("a.jpg", buf.tobytes())])
    texts = " ".join(line["text"] for line in out["lines"]).replace(" ", "")
    assert "205/55" in texts
    assert all(line["variant"].startswith("flat@0") for line in out["lines"])
    assert "total" in out["timings_ms"]
