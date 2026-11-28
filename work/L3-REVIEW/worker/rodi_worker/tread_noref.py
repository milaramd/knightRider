"""L3 option C: tread depth WITHOUT a reference object (last resort).

Principle (the only scale-free cue on an uncontrolled photo): every main groove
carries tread-wear indicators (TWI), bars that stand 1.6 mm above the groove
floor. If a relative-depth signal is available, then

    depth_mm = 1.6 * (floor - rib_top) / (floor - twi_top)

and the unknown scale AND offset of the relative depth cancel. A monocular
relative-depth network (Depth Anything V2, affine-invariant disparity) supplies
that signal; the geometry here is pure numpy and is tested on a synthetic
renderer (synth_tread.py) through a depth-network proxy.

Error grows like d^2: sigma_d ~ d^2/1.6 * sigma_ratio. Good near the legal
limit (the decision that matters), poor on new tyres. If no TWI is in frame there
is NO scale-free cue and this voter returns None (it never invents a number).

Voters:
  * twi_depth  - TWI ratio on a relative-depth map (needs a depth provider).
  * vlm        - hosted VLM estimate; only when RODI_USE_CLOUD=1 AND meta.allow_cloud
                 (Go never sets allow_cloud from rodi-grade: ARCHITECTURE ruling #16).
Confidence is capped at 0.3 for anything this module returns.

DEFAULT: the depth voter is OFF (RODI_L3C_DEPTH=1 enables it). With it off and no
cloud, option C returns null + warnings, which Go turns into "measure by hand".
Measured numbers and the reason: docs/03-levels/L3/C.md.
"""

from __future__ import annotations

import base64
import json
import os
from dataclasses import dataclass, field
from typing import Any, Protocol

import cv2
import numpy as np

TWI_MM = 1.6
CONF_CAP = 0.3
METHOD_TWI = "noref_twi_depth"
METHOD_VLM = "noref_vlm"
METHOD_FUSED = "noref_fused"


# ----------------------------------------------------------------- geometry core


@dataclass
class GrooveReading:
    depth_mm: float
    sigma_mm: float
    floor: float
    twi: float
    rib: float
    line: tuple[float, float, float, float]  # x0,y0,x1,y1 in pixels
    twi_seg: tuple[float, float, float, float]  # TWI segment endpoints
    width_px: float


@dataclass
class TwiEstimate:
    mm: float | None
    sigma_mm: float | None
    confidence: float
    grooves: list[GrooveReading] = field(default_factory=list)
    n_lines: int = 0
    warnings: list[str] = field(default_factory=list)


def _surface_residual(D: np.ndarray, valid: np.ndarray, step: int = 3) -> tuple[np.ndarray, float]:
    """Robust quadratic fit to the rib tops (nearest ~half of pixels), return D - fit.

    Quadratic absorbs tyre curvature and perspective; residual > 0 = deeper than ribs.
    """
    h, w = D.shape
    ys, xs = np.mgrid[0:h, 0:w]
    xn, yn = (xs - w / 2) / w, (ys - h / 2) / h
    A = np.stack([np.ones_like(xn), xn, yn, xn * xn, xn * yn, yn * yn], -1)
    sub = (slice(None, None, step), slice(None, None, step))
    As, Ds, vs = A[sub].reshape(-1, 6), D[sub].ravel(), valid[sub].ravel()
    sel = vs.copy()
    for _ in range(6):
        if sel.sum() < 20:
            break
        coef, *_ = np.linalg.lstsq(As[sel], Ds[sel], rcond=None)
        res = Ds - As @ coef
        thr = np.quantile(res[vs], 0.45)
        sel = vs & (res <= thr)
    res_full = D - A.reshape(-1, 6).dot(coef).reshape(h, w)
    rib0 = float(np.median(res_full[sub].ravel()[sel])) if sel.any() else 0.0
    return res_full - rib0, rib0


def _local_envelope_residual(res: np.ndarray, valid: np.ndarray) -> np.ndarray:
    """Remove what the quadratic missed: rib-top envelope = grey closing of the height
    (-res) with a kernel ~2.5x the groove width, so grooves are filled but the slow
    perspective/curvature trend is followed. Returns depth below local rib tops (>=0)."""
    R0 = float(np.quantile(res[valid], 0.99))
    if R0 <= 0:
        return res
    m = ((res > 0.4 * R0) & valid).astype(np.uint8)
    dt = cv2.distanceTransform(m, cv2.DIST_L2, 3)
    wpx = 2.0 * float(np.percentile(dt[m > 0], 95)) if m.any() else 0.1 * min(res.shape)
    k = int(np.clip(2.5 * wpx, 15, 0.5 * min(res.shape))) | 1
    hgt = np.where(valid, -res, float(np.min(-res[valid]))).astype(np.float32)
    env = cv2.morphologyEx(hgt, cv2.MORPH_CLOSE, cv2.getStructuringElement(cv2.MORPH_ELLIPSE, (k, k)))
    env = cv2.GaussianBlur(env, (0, 0), k / 6)
    env = np.maximum(env, hgt)
    return np.where(valid, env - hgt, 0).astype(np.float32)


def _sample(img: np.ndarray, px: np.ndarray, py: np.ndarray) -> np.ndarray:
    return cv2.remap(img, px.astype(np.float32), py.astype(np.float32), cv2.INTER_LINEAR,
                     borderMode=cv2.BORDER_CONSTANT, borderValue=np.nan)


def _groove_lines(res: np.ndarray, valid: np.ndarray, R: float) -> list[dict]:
    """Main circumferential grooves as curves in the image.

    1. Elongated components of the deep-pixel mask.
    2. Direction clusters (20 deg: grooves converge in perspective); the cluster with the most length*width^2 wins:
       main grooves are the widest long features (shoulder grooves/sipes are narrower).
    3. Components of that cluster that are collinear (a flush TWI cuts a groove in
       two) are merged into one groove; a quadratic offset(s) is fitted, because
       grooves are curved in the image (tyre curvature + perspective).
    """
    mask = ((res > 0.4 * R) & valid).astype(np.uint8)
    mask = cv2.morphologyEx(mask, cv2.MORPH_OPEN, np.ones((3, 3), np.uint8))
    n, lab, stats, _ = cv2.connectedComponentsWithStats(mask, connectivity=8)
    diag = float(np.hypot(*res.shape))
    comps = []
    for k in range(1, n):
        if stats[k, cv2.CC_STAT_AREA] < 150:
            continue
        ys, xs = np.nonzero(lab == k)
        pts = np.stack([xs, ys], 1).astype(np.float64)
        c = pts.mean(0)
        _, evec = np.linalg.eigh(np.cov((pts - c).T))
        u = evec[:, 1]
        proj = (pts - c) @ u
        length = float(proj.max() - proj.min())
        width = float(stats[k, cv2.CC_STAT_AREA]) / max(length, 1.0)
        if length < 0.12 * diag or length / max(width, 1) < 3:
            continue
        comps.append({"c": c, "u": u, "len": length, "w": width, "pts": pts})
    if not comps:
        return []
    best_score, best_cluster = -1.0, []
    for ref in comps:
        cl = [d for d in comps if abs(float(d["u"] @ ref["u"])) > np.cos(np.radians(20))]
        sc = sum(d["len"] * d["w"] ** 2 for d in cl)
        if sc > best_score:
            best_score, best_cluster = sc, cl
    u = sum(d["u"] * np.sign(float(d["u"] @ best_cluster[0]["u"])) * d["len"] for d in best_cluster)
    u = u / np.linalg.norm(u)
    nrm = np.array([-u[1], u[0]])
    best_cluster.sort(key=lambda d: float(d["c"] @ nrm))
    grooves: list[list[dict]] = []
    for d in best_cluster:  # group by perpendicular offset
        if grooves and abs(float((d["c"] - grooves[-1][-1]["c"]) @ nrm)) < 0.8 * max(d["w"], grooves[-1][-1]["w"]):
            grooves[-1].append(d)
        else:
            grooves.append([d])
    out = []
    for g in grooves:
        pts = np.concatenate([d["pts"] for d in g])
        c = pts.mean(0)
        s_ = (pts - c) @ u
        t_ = (pts - c) @ nrm
        deg = 2 if (s_.max() - s_.min()) > 0.3 * diag else 1
        coef = np.polyfit(s_, t_, deg)
        for _ in range(2):  # robust refit
            r = t_ - np.polyval(coef, s_)
            keep = np.abs(r) < 2.5 * (np.std(r) + 1e-6)
            coef = np.polyfit(s_[keep], t_[keep], deg)
        w = float(np.median([d["w"] for d in g]))
        out.append({"c": c, "u": u, "n": nrm, "coef": coef, "s0": float(s_.min()), "s1": float(s_.max()), "w": w})
    return out


def _runs(b: np.ndarray) -> list[tuple[int, int]]:
    out, start = [], None
    for i, v in enumerate(b):
        if v and start is None:
            start = i
        elif not v and start is not None:
            out.append((start, i))
            start = None
    if start is not None:
        out.append((start, len(b)))
    return out


def _profile_twi(res: np.ndarray, g: dict, twi_mm: float) -> tuple[GrooveReading | None, str | None]:
    h, w = res.shape
    c, u, nrm, wpx = g["c"], g["u"], g["n"], max(g["w"], 4.0)
    ext = 0.1 * (g["s1"] - g["s0"])
    s = np.arange(g["s0"] - ext, g["s1"] + ext, 1.0)
    off = np.polyval(g["coef"], s)
    cx, cy = c[0] + s * u[0] + off * nrm[0], c[1] + s * u[1] + off * nrm[1]
    inside = (cx >= 1) & (cx < w - 1) & (cy >= 1) & (cy < h - 1)
    s, cx, cy = s[inside], cx[inside], cy[inside]
    if len(s) < 40:
        return None, "groove too short"
    # local tangent/normal of the curve
    tx, ty = np.gradient(cx), np.gradient(cy)
    tn = np.hypot(tx, ty) + 1e-9
    nx_, ny_ = -ty / tn, tx / tn
    hw = 0.5 * wpx
    t_in = np.linspace(-hw, hw, 9)
    t_out = np.concatenate([np.linspace(-hw - 2 - wpx * 0.5, -hw - 2, 5), np.linspace(hw + 2, hw + 2 + wpx * 0.5, 5)])
    cross = _sample(res, cx[:, None] + t_in[None, :] * nx_[:, None], cy[:, None] + t_in[None, :] * ny_[:, None])
    outer = _sample(res, cx[:, None] + t_out[None, :] * nx_[:, None], cy[:, None] + t_out[None, :] * ny_[:, None])
    with np.errstate(all="ignore"):
        p = np.nanpercentile(cross, 95, axis=1)
        ribs = np.nanmedian(outer, axis=1)
    ok = np.isfinite(p)
    if ok.sum() < 40:
        return None, "groove profile mostly invalid"
    p, ribs, cx, cy = p[ok], ribs[ok], cx[ok], cy[ok]
    p = cv2.medianBlur(p.astype(np.float32).reshape(1, -1), 5).ravel()
    rib_g = float(np.nanmedian(ribs))
    F0 = float(np.percentile(p, 80))
    if F0 - rib_g <= 0:
        return None, "no groove relief"
    # Local floor baseline (max filter over ~4 groove widths): the floor level drifts
    # along the groove (perspective, imperfect surface removal), the TWI does not span 4w.
    k = int(max(15, 4 * wpx)) | 1
    base = cv2.dilate(p.reshape(1, -1), np.ones((1, k), np.uint8)).ravel()
    base = cv2.blur(base.reshape(1, -1), (k // 2 | 1, 1)).ravel()
    dip = p < base - 0.12 * (base - rib_g)
    margin = int(max(8, 0.5 * wpx))
    cands = []
    for a, b in _runs(dip):
        n = b - a
        if a < margin or b > len(p) - margin or not (0.3 * wpx <= n <= 5 * wpx):
            continue
        win = max(n, int(wpx), 12)
        left, right = p[max(0, a - win): a], p[b: b + win]
        core = p[a + n // 4: b - n // 4] if n >= 4 else p[a:b]
        T = float(np.median(core))
        thr = T + 0.5 * (float(np.median(base[a:b])) - T)
        lf, rf = left[left > thr], right[right > thr]
        if len(lf) < 3 or len(rf) < 3:
            continue  # a real TWI has groove floor on BOTH sides
        cands.append((min(len(lf), len(rf)) * n, a, b, T, np.r_[lf, rf], core))
    if not cands:
        return None, "no TWI plateau in groove"
    _, a, b, T, side, core = max(cands, key=lambda x: x[0])
    F = float(np.median(side))
    win = max(b - a, int(wpx), 12)
    rib_loc = ribs[max(0, a - win): b + win]
    rib = float(np.nanmedian(rib_loc)) if np.isfinite(rib_loc).any() else rib_g
    if F - T <= 1e-9 or F - rib <= 1e-9:
        return None, "degenerate TWI ratio"
    ratio = (F - rib) / (F - T)
    d = twi_mm * ratio
    nT = max(len(core), 1)
    sig_T = max(1.4826 * float(np.median(np.abs(side - F))), 1.4826 * float(np.median(np.abs(core - T)))) / np.sqrt(nT)
    sig_d = float(np.hypot(twi_mm * (F - rib) / (F - T) ** 2 * sig_T, d * 0.05 / twi_mm))
    gr = GrooveReading(
        depth_mm=float(d), sigma_mm=sig_d, floor=F, twi=T, rib=rib,
        line=(float(cx[0]), float(cy[0]), float(cx[-1]), float(cy[-1])),
        twi_seg=(float(cx[a]), float(cy[a]), float(cx[b - 1]), float(cy[b - 1])), width_px=wpx,
    )
    return gr, None


def twi_ratio_from_disparity(disp: np.ndarray, valid: np.ndarray | None = None, twi_mm: float = TWI_MM) -> TwiEstimate:
    """Core of option C. `disp` = relative disparity (larger = nearer), any affine scale."""
    disp = np.asarray(disp, np.float32)
    valid = np.isfinite(disp) if valid is None else (valid & np.isfinite(disp))
    if valid.mean() < 0.2:
        return TwiEstimate(None, None, 0.0, warnings=["depth map mostly invalid"])
    D = -np.where(valid, disp, np.nanmedian(disp[valid]))
    res, _ = _surface_residual(D, valid)
    res = _local_envelope_residual(res, valid)
    R = float(np.quantile(res[valid], 0.99))
    if R <= 0:
        return TwiEstimate(None, None, 0.0, warnings=["no relief in depth map"])
    lines = _groove_lines(res, valid, R)
    est = TwiEstimate(None, None, 0.0, n_lines=len(lines))
    if not lines:
        est.warnings.append("no main groove found")
        return est
    for ln in lines:
        gr, why = _profile_twi(res, ln, twi_mm)
        if gr is not None and 0.3 <= gr.depth_mm <= 14:
            est.grooves.append(gr)
        elif why:
            est.warnings.append(why)
    if not est.grooves:
        est.warnings.append("no TWI visible: no scale-free cue, returning null")
        return est
    ds = np.array([g.depth_mm for g in est.grooves])
    ss = np.array([g.sigma_mm for g in est.grooves])
    mm = float(np.median(ds))
    spread = float(ds.max() - ds.min()) if len(ds) > 1 else 0.0
    sigma = float(np.hypot(np.median(ss), spread / 2))
    est.mm, est.sigma_mm = mm, sigma
    est.confidence = float(min(CONF_CAP, CONF_CAP * np.exp(-sigma / 1.0)))
    if len(ds) > 1 and spread > 1.0:
        est.warnings.append(f"grooves disagree by {spread:.1f} mm")
    return est


def draw_debug(gray_or_bgr: np.ndarray, est: TwiEstimate) -> np.ndarray:
    img = gray_or_bgr if gray_or_bgr.ndim == 3 else cv2.cvtColor(gray_or_bgr, cv2.COLOR_GRAY2BGR)
    img = img.copy()
    for g in est.grooves:
        x0, y0, x1, y1 = map(int, g.line)
        cv2.line(img, (x0, y0), (x1, y1), (255, 200, 0), 1)
        a0, b0, a1, b1 = map(int, g.twi_seg)
        cv2.line(img, (a0, b0), (a1, b1), (0, 0, 255), 3)
        cv2.putText(img, f"{g.depth_mm:.1f}mm", (a1 + 4, b1), cv2.FONT_HERSHEY_SIMPLEX, 0.5, (0, 0, 255), 1)
    txt = "C/no-ref: " + (f"{est.mm:.1f} mm +/-{est.sigma_mm:.1f} (TWI ratio)" if est.mm is not None else "no TWI -> null")
    cv2.putText(img, txt, (8, 22), cv2.FONT_HERSHEY_SIMPLEX, 0.6, (0, 255, 255), 2)
    return img


# ----------------------------------------------------------------- depth providers


class DepthProvider(Protocol):
    name: str

    def predict(self, bgr: np.ndarray) -> np.ndarray: ...


_PROVIDER: DepthProvider | None = None
_PROVIDER_ERR: str | None = None


class DepthAnythingV2:
    """Relative-disparity provider. Needs the `gpu` extra (torch + transformers) and
    the HF weights cached locally (RODI_DEPTH_MODEL, default Small).
    UNTESTED on this build box (no GPU, no HF access): verify on the laptop."""

    def __init__(self) -> None:
        import torch  # type: ignore
        from transformers import pipeline  # type: ignore

        self.name = os.environ.get("RODI_DEPTH_MODEL", "depth-anything/Depth-Anything-V2-Small-hf")
        dev = 0 if torch.cuda.is_available() else -1
        self._pipe = pipeline("depth-estimation", model=self.name, device=dev)

    def predict(self, bgr: np.ndarray) -> np.ndarray:
        from PIL import Image

        rgb = Image.fromarray(cv2.cvtColor(bgr, cv2.COLOR_BGR2RGB))
        out = self._pipe(rgb)
        pd = out["predicted_depth"]  # DA-V2 relative models: disparity-like (larger = nearer)
        arr = pd.squeeze().detach().float().cpu().numpy()
        return cv2.resize(arr, (bgr.shape[1], bgr.shape[0]), interpolation=cv2.INTER_LINEAR)


def get_depth_provider() -> DepthProvider | None:
    """Lazily load the depth network once. Returns None (with reason cached) if unavailable."""
    global _PROVIDER, _PROVIDER_ERR
    if _PROVIDER is not None or _PROVIDER_ERR is not None:
        return _PROVIDER
    if os.environ.get("RODI_L3C_DEPTH") != "1":
        # Default OFF. Measured on our synthetic renders, DA-V2 Small + TWI ratio gave
        # MAE 2.4 mm, worse than a constant guess (1.8 mm): a number would mislead.
        # Enable only after the Saturday bench shows it beats the prior on real photos.
        _PROVIDER_ERR = "no-reference depth voter off (set RODI_L3C_DEPTH=1 after bench validation)"
        return None
    try:
        _PROVIDER = DepthAnythingV2()
    except Exception as e:  # missing torch/transformers/weights
        _PROVIDER_ERR = f"depth provider unavailable: {type(e).__name__}: {e}"[:200]
    return _PROVIDER


def set_depth_provider(p: DepthProvider | None) -> None:
    """Test hook / alternative provider (e.g. Depth Anything V3, Metric3D)."""
    global _PROVIDER, _PROVIDER_ERR
    _PROVIDER, _PROVIDER_ERR = p, None


# ----------------------------------------------------------------- VLM voter

VLM_PROMPT = (
    "You see a photo of a car tyre tread. Estimate the remaining tread depth in millimetres "
    "of the main circumferential grooves (new tyre ~8 mm, legal minimum 1.6 mm). Look for the "
    "tread-wear indicator bars (1.6 mm high) in the grooves and compare them to the groove depth. "
    'Answer ONLY JSON: {"mm": number|null, "twi_visible": bool, "twi_flush": bool, '
    '"confidence": number between 0 and 1, "reason": short string}. If you cannot tell, mm=null.'
)


def vlm_estimate(jpeg: bytes, meta: dict[str, Any]) -> dict[str, Any] | None:
    """Hosted VLM voter. Off unless RODI_USE_CLOUD=1 AND meta['allow_cloud'] is true AND
    RODI_VLM_MODEL is set. Never used by rodi-grade (graded output must be reproducible).
    UNTESTED here (no API key)."""
    if os.environ.get("RODI_USE_CLOUD") != "1" or not meta.get("allow_cloud"):
        return None
    model = os.environ.get("RODI_VLM_MODEL")
    if not model:
        return {"mm": None, "warning": "RODI_VLM_MODEL not set"}
    try:
        import anthropic  # type: ignore

        client = anthropic.Anthropic()
        msg = client.messages.create(
            model=model, max_tokens=300,
            messages=[{"role": "user", "content": [
                {"type": "image", "source": {"type": "base64", "media_type": "image/jpeg",
                                             "data": base64.b64encode(jpeg).decode()}},
                {"type": "text", "text": VLM_PROMPT}]}],
        )
        text = "".join(getattr(b, "text", "") for b in msg.content)
        data = json.loads(text[text.find("{"): text.rfind("}") + 1])
        mm = data.get("mm")
        if mm is not None and not (0 <= float(mm) <= 12):
            mm = None
        return {"mm": None if mm is None else float(mm), "raw": data}
    except Exception as e:
        return {"mm": None, "warning": f"vlm failed: {type(e).__name__}"}


# ----------------------------------------------------------------- per-image entry


def measure_image(bgr: np.ndarray, name: str, zone: str, jpeg: bytes, meta: dict[str, Any],
                  debug: bool = False) -> dict[str, Any]:
    """Option C for one image -> worker zone dict (raw mm, confidence <= 0.3)."""
    warnings: list[str] = []
    voters: list[tuple[str, float, float]] = []  # (method, mm, sigma)
    est: TwiEstimate | None = None
    prov = get_depth_provider()
    if prov is None:
        warnings.append(_PROVIDER_ERR or "depth provider unavailable")
    else:
        try:
            disp = prov.predict(bgr)
            est = twi_ratio_from_disparity(disp)
            warnings += est.warnings
            if est.mm is not None:
                voters.append((METHOD_TWI, est.mm, est.sigma_mm or 2.0))
        except Exception as e:
            warnings.append(f"depth inference failed: {type(e).__name__}")
    v = vlm_estimate(jpeg, meta)
    if v is not None:
        if v.get("mm") is not None:
            voters.append((METHOD_VLM, float(v["mm"]), 1.5))  # assumed sigma, unmeasured
        elif v.get("warning"):
            warnings.append(v["warning"])
    out: dict[str, Any] = {"image": name, "zone": zone, "mm": None, "confidence": 0.0,
                           "reference": "NONE", "method": METHOD_TWI, "warnings": warnings}
    if voters:
        w = np.array([1 / s ** 2 for _, _, s in voters])
        mm = float(np.sum(w * np.array([m for _, m, _ in voters])) / w.sum())
        sigma = float(1 / np.sqrt(w.sum()))
        meths = {m for m, _, _ in voters}
        out["mm"] = round(mm, 2)
        out["sigma_mm"] = round(sigma, 2)
        out["method"] = METHOD_FUSED if len(meths) > 1 else next(iter(meths))
        out["reference"] = "WEAR_BAR" if METHOD_TWI in meths else "NONE"
        out["confidence"] = round(min(CONF_CAP, CONF_CAP * float(np.exp(-sigma / 1.0))), 3)
        out["voters"] = [{"method": m, "mm": round(x, 2), "sigma_mm": round(s, 2)} for m, x, s in voters]
    else:
        out["warnings"].append("option C produced no estimate: null (enter by hand / gauge)")
    if debug:
        base = bgr if est is None else draw_debug(bgr, est)
        ok, png = cv2.imencode(".png", base)
        if ok:
            out["debug_png_b64"] = base64.b64encode(png.tobytes()).decode()
    return out
