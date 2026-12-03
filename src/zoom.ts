export type Rect = { l: number; t: number; r: number; b: number };

/** Scale and offset applied to the photograph, plus the frame they were clamped against. */
export type Zoom = {
  s: number;
  x: number;
  y: number;
  bounds: Rect;
  vw: number;
  vh: number;
  /** The scale that shows one image pixel per screen pixel. */
  full: number;
  max: number;
};

export const unzoomed = (z: Zoom): Zoom => ({ ...z, s: 1, x: 0, y: 0 });

const clampAxis = (offset: number, s: number, lo: number, hi: number, size: number): number => {
  if ((hi - lo) * s <= size) return (size - (lo + hi) * s) / 2;
  return Math.min(Math.max(offset, size - hi * s), -lo * s);
};

/** Keeps the photograph covering the view when larger than it, and centred when smaller. */
export const clampZoom = (z: Zoom): Zoom => {
  const s = Math.min(Math.max(z.s, 1), z.max);
  if (s === 1) return unzoomed(z);
  return {
    ...z,
    s,
    x: clampAxis(z.x, s, z.bounds.l, z.bounds.r, z.vw),
    y: clampAxis(z.y, s, z.bounds.t, z.bounds.b, z.vh),
  };
};

/** Scales by factor while keeping the screen point (px, py) fixed. */
export const zoomAt = (z: Zoom, px: number, py: number, factor: number): Zoom => {
  const s = Math.min(Math.max(z.s * factor, 1), z.max);
  const k = s / z.s;
  return clampZoom({ ...z, s, x: px - (px - z.x) * k, y: py - (py - z.y) * k });
};

/** Where the image actually draws inside an object-fit: contain box. */
export const imageRect = (img: HTMLImageElement): Rect => {
  const boxW = img.offsetWidth;
  const boxH = img.offsetHeight;
  const natW = img.naturalWidth || boxW;
  const natH = img.naturalHeight || boxH;
  const k = Math.min(boxW / natW, boxH / natH);
  const w = natW * k;
  const h = natH * k;
  const l = img.offsetLeft + (boxW - w) / 2;
  const t = img.offsetTop + (boxH - h) / 2;
  return { l, t, r: l + w, b: t + h };
};
