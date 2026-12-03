// Adapted from the comic reader's Pile.

import { useEffect, useRef, useState } from "preact/hooks";
import type { CSSProperties, TargetedMouseEvent } from "preact";
import { open, photoPath } from "./state.ts";
import { morph, stage } from "./transition.ts";
import { thumbUrl, type Asset } from "./types.ts";

const PILE_MAX = 12;
const FAN_DEG = 36;
const SETTLE_MS = 450;

/** Repeatable jitter in [-1, 1] so a pile looks hand-stacked but never reshuffles. */
const jitter = (n: number): number => {
  const x = Math.sin(n * 12.9898) * 43758.5453;
  return (x - Math.floor(x)) * 2 - 1;
};

type Props = {
  /** The photographs after the cover. */
  photos: Asset[];
  /** Fans both ways instead of away from the cover, for a pile with nothing beside it. */
  centered: boolean;
  card: { w: number; h: number };
  style: CSSProperties;
};

/**
 * A day's photographs after its cover, stacked beside it. Hover fans them out away from the
 * cover. A card only lifts once the fan has settled and the pointer moves onto it, so the card
 * that happens to sit under the pointer on entry never jumps over the next one. On touch the
 * first tap fans the pile and the next tap opens a photograph.
 */
export function Pile({ photos, centered, card, style }: Props) {
  const rest = photos.slice(0, PILE_MAX);
  const n = rest.length;
  const step = n > 1 ? Math.min(4.5, FAN_DEG / (n - 1)) : 0;
  const [active, setActive] = useState<number | null>(null);
  const [fanned, setFanned] = useState(false);
  const settled = useRef(false);
  const settleTimer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const touched = useRef(false);
  const ref = useRef<HTMLDivElement>(null);

  useEffect(() => () => clearTimeout(settleTimer.current), []);

  useEffect(() => {
    if (!fanned) return;
    const onDown = (e: PointerEvent): void => {
      if (!ref.current?.contains(e.target as Node)) setFanned(false);
    };
    addEventListener("pointerdown", onDown);
    return () => removeEventListener("pointerdown", onDown);
  }, [fanned]);

  const show = (e: TargetedMouseEvent<HTMLAnchorElement>, id: string): void => {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    if (touched.current && !fanned) {
      setFanned(true);
      return;
    }
    morph(e.currentTarget.querySelector("img"), "grow", () => open(id), stage);
  };

  return (
    <div
      class="pile"
      ref={ref}
      style={style}
      data-fanned={fanned || undefined}
      onPointerDown={(e) => (touched.current = e.pointerType !== "mouse")}
      onPointerEnter={(e) => {
        if (e.pointerType !== "mouse") return;
        clearTimeout(settleTimer.current);
        settleTimer.current = setTimeout(() => (settled.current = true), SETTLE_MS);
      }}
      onPointerLeave={() => {
        clearTimeout(settleTimer.current);
        settled.current = false;
        setActive(null);
      }}
    >
      {rest.map((photo, k) => {
        const fan = centered ? (k - (n - 1) / 2) * step : k * step;
        return (
          <a
            key={photo.id}
            class="card"
            href={photoPath(photo.id)}
            data-active={active === k || undefined}
            aria-label={photo.name}
            draggable={false}
            style={{
              width: `${card.w}px`,
              height: `${card.h}px`,
              "--z": n - k,
              "--k": k,
              "--dx": `${k * card.w * 0.011 + jitter(k + 1) * card.w * 0.012}px`,
              "--dy": `${k * card.h * 0.006 + jitter(k + 7) * card.h * 0.008}px`,
              "--rest": `${jitter(k + 3) * 2.4}deg`,
              "--fan": `${fan}deg`,
              "--from": `${-card.w * 0.4}px`,
            }}
            onPointerMove={(e) => e.pointerType === "mouse" && settled.current && active !== k && setActive(k)}
            onFocus={(e) => e.currentTarget.matches(":focus-visible") && setActive(k)}
            onBlur={() => setActive(null)}
            onClick={(e) => show(e, photo.id)}
          >
            <img src={thumbUrl(photo)} alt="" draggable={false} />
          </a>
        );
      })}
    </div>
  );
}
