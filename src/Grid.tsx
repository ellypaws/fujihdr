import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import { ArrowLeft, Captions, Check, EyeOff, Grid3X3, Play } from "lucide-preact";
import { canRender, formatDay, wanted } from "./albums.ts";
import { LinkButton, ThemeButton } from "./Controls.tsx";
import { PhoneButton } from "./PhoneDialog.tsx";
import { PlaceButton } from "./Places.tsx";
import { act, QueueButton } from "./Queue.tsx";
import GradualBlur from "./components/GradualBlur/GradualBlur.tsx";
import { denseGrid, desktop, enqueue, modalOpen, navigate, open, photoPath, picked, queueOpen, showNames } from "./state.ts";
import { cover, morph, stage } from "./transition.ts";
import { thumbUrl, type Asset } from "./types.ts";

type Props = {
  /** The day the photographs were taken, as 2026-11-28. */
  day: string;
  list: Asset[];
  /** True while a photograph is open over the grid. */
  covered: boolean;
};

function masonry(list: Asset[], width: number, names: boolean, dense: boolean) {
  const gap = width < 600 ? 4 : 8;
  const columns = Math.max(dense ? 3 : 2, Math.floor((width + gap) / ((dense ? 144 : 240) + gap)));
  const size = (width - gap * (columns - 1)) / columns;
  const bottom = Array.from({ length: columns }, () => 0);
  const positions = list.map((asset) => {
    const top = Math.min(...bottom);
    const column = bottom.indexOf(top);
    const ratio = asset.width && asset.height ? asset.height / asset.width : asset.video ? 9 / 16 : 2 / 3;
    bottom[column] = top + size * ratio + gap + (names ? 26 : 0);
    return { top: `${top}px`, left: `${column * (size + gap)}px`, width: `${size}px`, "--ratio": String(1 / ratio) };
  });
  return { positions, height: Math.max(...bottom) };
}

export function Grid({ day, list, covered }: Props) {
  const grid = useRef<HTMLUListElement>(null);
  const [width, setWidth] = useState(0);
  useLayoutEffect(() => {
    const el = grid.current;
    if (!el) return;
    setWidth(el.clientWidth);
    const observer = new ResizeObserver(() => setWidth(el.clientWidth));
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  const names = showNames.value;
  const layout = masonry(list, Math.max(width, 10), names, denseGrid.value);
  const chosen = picked.value;
  const picking = chosen !== null;
  /** Where a shift-click's range starts. */
  const anchor = useRef<number | null>(null);

  /** Returns to the shelf, with the day's first photograph settling onto its cover. */
  const leave = (): void =>
    morph(document.querySelector(".grid a img"), "move", () => navigate("/"), () => cover(day));

  useEffect(() => {
    if (covered) return;
    const onKey = (e: KeyboardEvent): void => {
      if (e.key !== "Escape" || e.target instanceof HTMLInputElement || modalOpen()) return;
      if (picking) picked.value = null;
      else leave();
    };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  }, [picking, covered]);

  useEffect(() => {
    if (picking) anchor.current = null;
  }, [picking]);

  // Photographs picked on one day do not carry over to the next.
  useEffect(() => () => void (picked.value = null), []);

  const pick = (at: number, range: boolean): void => {
    if (!chosen || !canRender(list[at]!)) return;
    const next = new Set(chosen);
    const from = range && anchor.current !== null ? anchor.current : at;
    const adding = from !== at || !next.has(list[at]!.id);
    for (let i = Math.min(from, at); i <= Math.max(from, at); i++) {
      const a = list[i]!;
      // A skipped photograph joins only when it is the one clicked.
      if (!canRender(a) || (a.skip && i !== at)) continue;
      if (adding) next.add(a.id);
      else next.delete(a.id);
    }
    anchor.current = at;
    picked.value = next;
  };

  const send = (exporting: boolean): void => {
    if (!chosen) return;
    act(enqueue([...chosen], exporting));
    picked.value = null;
    queueOpen.value = true;
  };

  return (
    <div class="library" inert={covered} data-picking={picking || undefined}>
      <header class="top">
        <div class="top-blur">
          <GradualBlur position="top" height="100%" strength={1.2} layers={6} tint="var(--tint)" zIndex={0} />
        </div>
        {chosen ? (
          <>
            <span class="count" role="status">
              {chosen.size} selected
            </span>
            <span class="spacer" />
            <button
              type="button"
              class="text"
              onClick={() => (picked.value = new Set(list.filter(wanted).map((a) => a.id)))}
            >
              All
            </button>
            <button type="button" class="text" disabled={chosen.size === 0} onClick={() => send(false)}>
              Render
            </button>
            <button type="button" class="text" disabled={chosen.size === 0} onClick={() => send(true)}>
              Export
            </button>
            <button type="button" class="text" onClick={() => (picked.value = null)}>
              Done
            </button>
          </>
        ) : (
          <>
            <button type="button" class="icon" aria-label="All days" onClick={leave}>
              <ArrowLeft />
            </button>
            <h1>{formatDay(day)}</h1>
            <span class="count total">{list.length === 1 ? "1 item" : `${list.length} items`}</span>
            <span class="spacer" />
            <button
              type="button"
              class="icon latch"
              title="Compact grid"
              aria-label="Compact grid"
              aria-pressed={denseGrid.value}
              onClick={() => (denseGrid.value = !denseGrid.value)}
            >
              <Grid3X3 />
            </button>
            <button
              type="button"
              class="icon latch"
              title="Show file names"
              aria-label="Show file names"
              aria-pressed={names}
              onClick={() => (showNames.value = !names)}
            >
              <Captions />
            </button>
            <PlaceButton scope={{ kind: "day", day }} named />
            {list.some(canRender) && (
              <button type="button" class="text" onClick={() => (picked.value = new Set())}>
                Pick photos
              </button>
            )}
            <QueueButton />
            {desktop.value && <PhoneButton />}
            <LinkButton />
            <ThemeButton />
          </>
        )}
      </header>
      {list.length === 0 ? (
        <p class="empty">No photos or videos from this day.</p>
      ) : (
        <ul ref={grid} class="grid" style={{ height: `${layout.height}px` }}>
          {list.map((a, at) => (
            <li key={a.id} style={layout.positions[at]}>
              <a
                href={photoPath(a.id)}
                aria-label={a.video ? `Play ${a.name}` : a.name}
                data-id={a.id}
                data-skip={a.skip || undefined}
                role={chosen ? "checkbox" : undefined}
                aria-checked={chosen ? chosen.has(a.id) : undefined}
                aria-disabled={chosen && !canRender(a) ? true : undefined}
                onClick={(e) => {
                  if (chosen) {
                    e.preventDefault();
                    pick(at, e.shiftKey);
                    return;
                  }
                  if (e.ctrlKey || e.metaKey || e.shiftKey || e.button !== 0) return;
                  e.preventDefault();
                  morph(e.currentTarget.querySelector("img"), "grow", () => open(a.id), stage);
                }}
                onKeyDown={(e) => {
                  if (!chosen || e.key !== " ") return;
                  e.preventDefault();
                  pick(at, e.shiftKey);
                }}
              >
                <span class="tile" data-subject={a.subjects?.animal ? "animal" : a.subjects?.person ? "person" : undefined}>
                  <img src={thumbUrl(a)} loading="lazy" decoding="async" alt="" draggable={false} />
                  {(a.subjects?.animal || a.subjects?.person) && (
                    <span class="subject-label">{a.subjects.animal ? a.subjects.person ? "Animal and person" : "Animal" : "Person"}</span>
                  )}
                  {a.video && (
                    <span class="movie-mark" aria-hidden="true">
                      <Play />
                      {a.transfer === "arib-std-b67" && "HLG"}
                    </span>
                  )}
                  {chosen && canRender(a) && (
                    <span class="pick">
                      <Check />
                    </span>
                  )}
                  {a.skip && (
                    <span class="skipped" role="img" aria-label="Skipped">
                      <EyeOff />
                    </span>
                  )}
                </span>
                {names && (
                  <span class="caption">
                    <span>{a.name}</span>
                    {a.hdr && <span class="peak">+{a.hdr.peakStops.toFixed(1)} stops</span>}
                  </span>
                )}
              </a>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
