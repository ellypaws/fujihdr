const DECODE_WAIT_MS = 300;

/**
 * How the two pictures relate. "move" joins two tiles of one shape. "grow" takes a tile to the
 * viewer's whole stage, and "shrink" brings the stage back to a tile.
 */
export type Morph = "move" | "grow" | "shrink";

const NAMES: Record<Morph, string> = { move: "photo", grow: "photo-grow", shrink: "photo-shrink" };

const wait = (ms: number): Promise<void> => new Promise((resolve) => setTimeout(resolve, ms));

const onScreen = (el: Element): boolean => {
  const r = el.getBoundingClientRect();
  return r.bottom > 0 && r.right > 0 && r.top < innerHeight && r.left < innerWidth;
};

/**
 * Changes the screen with `go` while `from` morphs into the element `target` finds on the next
 * screen and everything else crossfades.
 */
export const morph = (from: Element | null, kind: Morph, go: () => void, target: () => HTMLElement | null): void => {
  const reduced = matchMedia("(prefers-reduced-motion: reduce)").matches;
  if (!(from instanceof HTMLElement) || !("startViewTransition" in document) || reduced || !onScreen(from)) {
    go();
    return;
  }
  from.style.viewTransitionName = NAMES[kind];
  let to: HTMLElement | null = null;
  const transition = document.startViewTransition(async () => {
    from.style.viewTransitionName = "";
    go();
    // Preact commits on a microtask, so the next screen is in the DOM after one task.
    await wait(0);
    to = target();
    if (!to) return;
    to.style.viewTransitionName = NAMES[kind];
    if (to instanceof HTMLImageElement) {
      await Promise.race([to.decode().catch(() => undefined), wait(DECODE_WAIT_MS)]);
    }
  });
  void transition.finished.finally(() => to?.style.removeProperty("view-transition-name"));
};

/** The viewer's picture, which a tile grows into. */
export const stage = (): HTMLElement | null => document.querySelector(".viewer .frame");

/** A photograph's tile in the day grid, brought into view. */
export const tile = (id: string): HTMLElement | null => {
  const img = document.querySelector<HTMLElement>(`.grid a[data-id="${id}"] img`);
  img?.scrollIntoView({ block: "nearest", behavior: "instant" });
  return img;
};

/** A day's cover on the shelf. */
export const cover = (day: string): HTMLElement | null =>
  document.querySelector(`.album[data-day="${day}"] .cover`);
