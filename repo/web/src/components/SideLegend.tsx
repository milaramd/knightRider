/** Shown on every screen: removes the left/right ambiguity found in RODI's own sheets. */
export function SideLegend() {
  return (
    <span className="side-legend" title="Izquierda/derecha del propio vehículo, vistas desde el asiento del conductor">
      {/* steering wheel on the driver's (left) side of a top-view car */}
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" aria-hidden="true">
        <rect x="5" y="2.5" width="14" height="19" rx="5" />
        <circle className="side-legend-wheel" cx="9.5" cy="10" r="2.6" />
        <path d="M12 6.5V4" />
      </svg>
      <span className="side-legend-text"><b>IZQ</b> = lado conductor</span>
    </span>
  );
}
