import { useMemo } from "react";
import { encodeQr, qrSvgPath } from "./qr";

export function QrCode({ text, size = 240 }: { text: string; size?: number }) {
  const { path, viewBox } = useMemo(() => qrSvgPath(encodeQr(text)), [text]);
  return (
    <svg
      className="qr"
      width={size}
      height={size}
      viewBox={`0 0 ${viewBox} ${viewBox}`}
      shapeRendering="crispEdges"
      role="img"
      aria-label={`Código QR: ${text}`}
    >
      <rect width={viewBox} height={viewBox} fill="#fff" />
      <path d={path} fill="#000" />
    </svg>
  );
}
