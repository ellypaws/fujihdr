import type { RefObject } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";
import { sidewaysTurns, wheelDelta } from "./wheel.ts";
import { clampZoom, zoomAt, type Zoom } from "./zoom.ts";

/** Pointer travel before a press counts as a drag rather than a tap. */
const DRAG_PX = 6;
const SWIPE_PX = 40;
/** The steepest a drag may start, as rise over run, and still turn the photograph. About 30°. */
const SWIPE_SLOPE = 0.58;
/** How long a tap waits for a second one before it counts as a single tap. */
const TAP_MS = 260;
const TAP_PX = 30;
const KEY_ZOOM = 1.4;

type Point = { x: number; y: number };

type Gesture =
  | { kind: "pinch"; d0: number; mx: number; my: number; z0: Zoom }
  | {
      kind: "drag";
      x0: number;
      y0: number;
      z0: Zoom | null;
      moved: boolean;
      /** Decided by the drag's first movement, and kept, so a drag that starts up, down or diagonal never turns. */
      sideways: boolean;
    };

const distance = (a: Point, b: Point): number => Math.hypot(a.x - b.x, a.y - b.y);

const unlessUnzoomed = (z: Zoom): Zoom | null => (z.s === 1 ? null : z);

type Options = {
  stage: RefObject<HTMLElement | null>;
  /** Where the photograph draws while unzoomed, or null before it has a size. */
  frame: () => Zoom | null;
  /** A sideways swipe or wheel turn while unzoomed. 1 is towards the next photograph. */
  onTurn: (direction: 1 | -1) => void;
  onTap: () => void;
};

/**
 * Pinch, wheel and double tap zoom, drag to pan, and sideways swipes, all on one element.
 * Returns the zoom to apply as a transform, null while the photograph fits the view.
 */
export function usePanZoom({ stage, frame, onTurn, onTap }: Options) {
  const [zoom, setZoom] = useState<Zoom | null>(null);
  const [moving, setMoving] = useState(false);
  const pointers = useRef(new Map<number, Point>());
  const gesture = useRef<Gesture | null>(null);
  const lastGesture = useRef(0);
  const lastTap = useRef<(Point & { t: number }) | null>(null);
  const tapTimer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const sideways = useRef(sidewaysTurns());

  const zoomBy = (factor: number, px = innerWidth / 2, py = innerHeight / 2): void =>
    setZoom((prev) => {
      const base = prev ?? frame();
      return base && unlessUnzoomed(zoomAt(base, px, py, factor));
    });
  const reset = (): void => setZoom(null);
  /** Switches between fitting the view and one image pixel per screen pixel. */
  const toggleAt = (px: number, py: number): void =>
    setZoom((prev) => {
      if (prev) return null;
      const base = frame();
      return base && unlessUnzoomed(zoomAt(base, px, py, base.full));
    });

  useEffect(() => {
    addEventListener("resize", reset);
    return () => {
      removeEventListener("resize", reset);
      clearTimeout(tapTimer.current);
    };
  }, []);

  // Subscribed again on every render, so the handlers always see the current zoom.
  useEffect(() => {
    const el = stage.current;
    if (!el) return;

    const onDown = (e: PointerEvent): void => {
      if (e.pointerType === "mouse" && e.button !== 0) return;
      // A mouse is one pointer, so anything left over is a release this element never saw.
      if (e.pointerType === "mouse") pointers.current.clear();
      pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
      const [a, b] = [...pointers.current.values()];
      const base = zoom ?? frame();
      gesture.current =
        a && b && base
          ? { kind: "pinch", d0: distance(a, b), mx: (a.x + b.x) / 2, my: (a.y + b.y) / 2, z0: base }
          : { kind: "drag", x0: e.clientX, y0: e.clientY, z0: zoom, moved: false, sideways: false };
    };

    const onMove = (e: PointerEvent): void => {
      if (!pointers.current.has(e.pointerId)) return;
      pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY });
      const g = gesture.current;
      if (g?.kind === "pinch") {
        const [a, b] = [...pointers.current.values()];
        if (!a || !b) return;
        const s = Math.min(Math.max((g.z0.s * distance(a, b)) / g.d0, 1), g.z0.max);
        const k = s / g.z0.s;
        const mx = (a.x + b.x) / 2;
        const my = (a.y + b.y) / 2;
        setMoving(true);
        setZoom(
          unlessUnzoomed(clampZoom({ ...g.z0, s, x: mx - (g.mx - g.z0.x) * k, y: my - (g.my - g.z0.y) * k })),
        );
        return;
      }
      if (g?.kind !== "drag") return;
      const dx = e.clientX - g.x0;
      const dy = e.clientY - g.y0;
      if (!g.moved && Math.hypot(dx, dy) > DRAG_PX) {
        g.moved = true;
        g.sideways = Math.abs(dy) <= Math.abs(dx) * SWIPE_SLOPE;
        el.setPointerCapture(e.pointerId);
      }
      if (g.moved && g.z0) {
        setMoving(true);
        setZoom(clampZoom({ ...g.z0, x: g.z0.x + dx, y: g.z0.y + dy }));
      }
    };

    const onUp = (e: PointerEvent): void => {
      if (!pointers.current.delete(e.pointerId)) return;
      const g = gesture.current;
      if (g?.kind === "pinch") {
        lastGesture.current = performance.now();
        const rest = [...pointers.current.values()][0];
        gesture.current = rest
          ? { kind: "drag", x0: rest.x, y0: rest.y, z0: zoom, moved: true, sideways: false }
          : null;
      } else if (g?.kind === "drag") {
        gesture.current = null;
        if (g.moved) lastGesture.current = performance.now();
        const dx = e.clientX - g.x0;
        if (!g.z0 && g.sideways && Math.abs(dx) >= SWIPE_PX) onTurn(dx < 0 ? 1 : -1);
      }
      if (pointers.current.size === 0) setMoving(false);
    };

    const onClick = (e: MouseEvent): void => {
      if (performance.now() - lastGesture.current < 350) return;
      clearTimeout(tapTimer.current);
      const prev = lastTap.current;
      if (prev && e.timeStamp - prev.t < TAP_MS && distance(prev, { x: e.clientX, y: e.clientY }) < TAP_PX) {
        lastTap.current = null;
        toggleAt(e.clientX, e.clientY);
        return;
      }
      lastTap.current = { t: e.timeStamp, x: e.clientX, y: e.clientY };
      tapTimer.current = setTimeout(onTap, TAP_MS);
    };

    const onWheel = (e: WheelEvent): void => {
      e.preventDefault();
      const { dx, dy } = wheelDelta(e);
      if (Math.abs(dx) <= Math.abs(dy)) {
        zoomBy(Math.exp(-dy * (e.ctrlKey ? 0.01 : 0.0015)), e.clientX, e.clientY);
        return;
      }
      if (zoom) {
        setZoom((z) => z && clampZoom({ ...z, x: z.x - dx }));
        return;
      }
      const turn = sideways.current(dx);
      if (turn !== 0) onTurn(turn > 0 ? 1 : -1);
    };

    el.addEventListener("pointerdown", onDown);
    el.addEventListener("pointermove", onMove);
    el.addEventListener("pointerup", onUp);
    el.addEventListener("pointercancel", onUp);
    el.addEventListener("click", onClick);
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => {
      el.removeEventListener("pointerdown", onDown);
      el.removeEventListener("pointermove", onMove);
      el.removeEventListener("pointerup", onUp);
      el.removeEventListener("pointercancel", onUp);
      el.removeEventListener("click", onClick);
      el.removeEventListener("wheel", onWheel);
    };
  });

  return {
    zoom,
    moving,
    reset,
    zoomIn: (): void => zoomBy(KEY_ZOOM),
    zoomOut: (): void => zoomBy(1 / KEY_ZOOM),
  };
}
