// Adapted from the comic reader's Shelf.

import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import type { CSSProperties, RefObject, TargetedFocusEvent, TargetedMouseEvent } from "preact";
import { signal } from "@preact/signals";
import { Check, FolderPlus, FolderSearch, Layers, Power } from "lucide-preact";
import { albumsOf, foldersOf, formatDay, wanted, type Album } from "./albums.ts";
import { LinkButton, ThemeButton } from "./Controls.tsx";
import { FolderBrowser, LibraryDialog } from "./FolderBrowser.tsx";
import { PreferencesButton } from "./Preferences.tsx";
import { PhoneButton } from "./PhoneDialog.tsx";
import { Pile } from "./Pile.tsx";
import { SubjectTagging } from "./SubjectTagging.tsx";
import { PlaceButton } from "./Places.tsx";
import { act, QueueButton } from "./Queue.tsx";
import Counter from "./components/Counter/Counter.tsx";
import GradualBlur from "./components/GradualBlur/GradualBlur.tsx";
import { useDragScroll } from "./dragScroll.ts";
import {
  addLibraryFolder,
  call,
  canQuit,
  dayPath,
  desktop,
  enqueue,
  hidePeople,
  landscape,
  lastDay,
  libraryFolders,
  libraryName,
  modalOpen,
  navigate,
  queueOpen,
  scope,
  sortBy,
  stopped,
  subject,
} from "./state.ts";
import { morph, tile } from "./transition.ts";
import { thumbUrl, type Asset } from "./types.ts";

async function quit(): Promise<void> {
  if (!confirm("Quit FujiHDR? Sharing and work in progress will stop.")) return;
  try {
    await call("/api/v1/quit", { method: "POST" });
    stopped.value = true;
  } catch {
    alert("Could not reach FujiHDR. Check whether it is still running.");
  }
}

/** Space between albums, as a share of an album's width. */
const GAP = 0.16;
const CAPTION = 34;
/** A cover's height for its width. */
const ASPECT = 2 / 3;
const PILE_CARD = 0.62;
const PILE_SPREAD = 1.3;
const PILE_BELOW = 0.5;
const LONG_PRESS_MS = 450;
const PRESS_SLOP = 10;

type Box = { x: number; y: number; w: number; h: number };

type Item = {
  w: number;
  h: number;
  cover: Box;
  pile?: { box: Box; card: { w: number; h: number } };
};

/** The day enlarged on the shelf with its photographs piled beside it. */
const featuredDay = signal<string | null>(null);

const plain = (w: number): Item => ({ w, h: w * ASPECT + CAPTION, cover: { x: 0, y: 0, w, h: w * ASPECT } });

/**
 * The featured album grows as far as the shelf allows, with the rest of its photographs piled
 * beside it. A vertical shelf keeps the cover's width and piles them below.
 */
const featureItem = (piled: boolean, cw: number, ch: number, base: number, vertical: boolean): Item => {
  if (vertical) {
    const item = plain(base);
    if (!piled) return item;
    const card = { h: item.cover.h * PILE_BELOW, w: (item.cover.h * PILE_BELOW) / ASPECT };
    const pw = card.w * PILE_SPREAD;
    return {
      ...item,
      h: item.h + card.h * 1.3,
      pile: { box: { x: (base - pw) / 2, y: item.h + card.h * 0.1, w: pw, h: card.h }, card },
    };
  }
  const beside = piled ? PILE_CARD * PILE_SPREAD + GAP : 0;
  const w = Math.max(base, Math.min((ch - CAPTION) / ASPECT, (cw * 0.9) / (1 + beside), base * 1.9));
  const item = plain(w);
  if (!piled) return item;
  const card = { w: w * PILE_CARD, h: w * PILE_CARD * ASPECT };
  const pw = card.w * PILE_SPREAD;
  return {
    ...item,
    w: w + w * GAP + pw,
    pile: { box: { x: w + w * GAP, y: (item.cover.h - card.h) / 2, w: pw, h: card.h }, card },
  };
};

const place = (box: Box): CSSProperties => ({
  left: `${box.x}px`,
  top: `${box.y}px`,
  width: `${box.w}px`,
  height: `${box.h}px`,
});

const useSize = (ref: RefObject<HTMLElement | null>): { w: number; h: number } => {
  const [size, setSize] = useState({ w: 0, h: 0 });
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = (): void =>
      setSize((was) =>
        was.w === el.clientWidth && was.h === el.clientHeight ? was : { w: el.clientWidth, h: el.clientHeight },
      );
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  return size;
};

type Props = {
  /** Every photograph in the library. */
  all: Asset[];
  visible: Asset[];
};

/** The library as a shelf of days, each a cover with the day's other photographs behind it. */
export function Shelf({ all, visible }: Props) {
  const roots = libraryFolders.value;
  const folders = foldersOf(all, roots);
  const folder = roots.some((root) => scope.value.startsWith(`${root.id}/`)) ? scope.value : "";
  const indexed = all.some((a) => a.subjects) || hidePeople.value || ["animals", "people"].includes(subject.value);
  const hasFolders = folders.length > 1 || !!folder || folders.some((group) => group.options.length > 0);
  const [libraryDialog, setLibraryDialog] = useState<"add" | "manage" | null>(null);
  const unavailable = roots.filter((root) => root.unavailable).length;
  // Skipped photographs stay off the shelf. A day of nothing else keeps them, so it can still be opened.
  const albums = albumsOf(visible).map((album) => {
    const kept = album.photos.filter((a) => !a.skip);
    return kept.length > 0 ? { ...album, photos: kept } : album;
  });
  const list = albums.flatMap((album) => album.photos);
  const shelfRef = useRef<HTMLElement>(null);
  const press = useRef<{ timer: ReturnType<typeof setTimeout>; x: number; y: number } | null>(null);
  const pressed = useRef(false);
  const placed = useRef(false);
  const vertical = !landscape.value;
  useDragScroll(shelfRef, vertical ? "y" : "x");
  const size = useSize(shelfRef);

  /** The days picked for the queue, or null when the shelf is not in its picking mode. */
  const [chosen, setChosen] = useState<ReadonlySet<string> | null>(null);
  /** Where a shift-click's range starts. */
  const anchor = useRef<number | null>(null);

  // No album is featured while days are picked.
  const featureAt = chosen ? -1 : albums.findIndex((a) => a.day === featuredDay.value);
  const feature = (album: Album | null): void => {
    featuredDay.value = album?.day ?? null;
  };
  const toggle = (album: Album): void => feature(album.day === featuredDay.value ? null : album);
  const show = (album: Album, from: Element | null): void =>
    morph(from, "move", () => navigate(dayPath(album.day)), () => tile(album.photos[0]!.id));

  const pick = (at: number, range: boolean): void => {
    if (!chosen || !albums[at]!.photos.some(wanted)) return;
    const next = new Set(chosen);
    const from = range && anchor.current !== null ? anchor.current : at;
    const adding = from !== at || !next.has(albums[at]!.day);
    for (let i = Math.min(from, at); i <= Math.max(from, at); i++) {
      const album = albums[i]!;
      if (!album.photos.some(wanted)) continue;
      if (adding) next.add(album.day);
      else next.delete(album.day);
    }
    anchor.current = at;
    setChosen(next);
  };

  const startPicking = (): void => {
    anchor.current = null;
    setChosen(new Set());
  };

  const send = (exporting: boolean): void => {
    if (!chosen) return;
    const ids = albums.filter((a) => chosen.has(a.day)).flatMap((a) => a.photos.filter(wanted).map((p) => p.id));
    act(enqueue(ids, exporting));
    setChosen(null);
    queueOpen.value = true;
  };

  const cancelPress = (): void => {
    if (press.current) clearTimeout(press.current.timer);
    press.current = null;
  };

  useEffect(() => {
    const onKey = (e: KeyboardEvent): void => {
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLSelectElement || modalOpen()) return;
      if (chosen) {
        if (e.key === "Escape") setChosen(null);
        return;
      }
      const step = (d: number): void => {
        const i = featureAt < 0 ? (d > 0 ? 0 : albums.length - 1) : featureAt + d;
        feature(albums[Math.min(Math.max(i, 0), albums.length - 1)] ?? null);
      };
      const actions: Record<string, () => void> = {
        ArrowRight: () => step(1),
        ArrowLeft: () => step(-1),
        ArrowDown: () => step(1),
        ArrowUp: () => step(-1),
        Escape: () => feature(null),
      };
      const focused = document.activeElement;
      const featured = albums[featureAt];
      if (featured && e.key === "Enter" && !(focused instanceof HTMLAnchorElement || focused instanceof HTMLButtonElement)) {
        actions.Enter = () => show(featured, document.querySelector(`.album[data-day="${featured.day}"] .cover`));
      }
      const action = actions[e.key];
      if (!action) return;
      e.preventDefault();
      action();
    };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  });

  const pad = Math.min(Math.max(12, Math.min(size.w, size.h) * 0.04), 28);
  const cw = Math.max(size.w - pad * 2, 0);
  const ch = Math.max(size.h - pad * 2, 0);
  const base = vertical
    ? Math.min(cw, 560)
    : Math.max(Math.min(cw * 0.3, 420, (ch - CAPTION) / ASPECT), Math.min(180, cw));
  const items = albums.map((a, i) =>
    i === featureAt ? featureItem(a.photos.length > 1, cw, ch, base, vertical) : null,
  );
  const featuredItem = items[featureAt];
  // Other albums step back while one is featured, so it stands out even when it cannot grow.
  const width = featuredItem && !vertical ? Math.min(base, featuredItem.cover.w * 0.62) : base;
  const layout = items.map((it) => it ?? plain(width));
  const gap = width * (vertical ? GAP / 3 : GAP);

  const focusOn = (at: number, behavior: ScrollBehavior): void => {
    const el = shelfRef.current;
    const item = layout[at];
    if (!el || !item) return;
    const before = layout.slice(0, at).reduce((sum, it) => sum + (vertical ? it.h : it.w) + gap, pad);
    if (vertical) {
      // Too tall to centre means the cover would be cut, so its top edge leads instead.
      const y = item.h + pad * 2 > el.clientHeight ? before - pad : before + item.h / 2 - el.clientHeight / 2;
      el.scrollTo({ top: Math.max(0, y), behavior });
      return;
    }
    el.scrollTo({ left: Math.max(0, before + item.w / 2 - el.clientWidth / 2), behavior });
  };

  // A shelf returned to from a day starts on that day. A featured album is scrolled to.
  useLayoutEffect(() => {
    if (size.w === 0) return;
    const el = shelfRef.current;
    if (!placed.current) {
      placed.current = true;
      const at = featureAt >= 0 ? featureAt : albums.findIndex((a) => a.day === lastDay.peek());
      if (at >= 0) focusOn(at, "instant");
      return;
    }
    if (featureAt < 0) return;
    focusOn(featureAt, "smooth");
    const item = el?.querySelector(".item[data-featured]");
    if (!item) return;
    const onEnd = (e: Event): void => {
      if (e.target === item && e instanceof TransitionEvent && e.propertyName === "width") {
        focusOn(featureAt, "smooth");
      }
    };
    item.addEventListener("transitionend", onEnd);
    return () => item.removeEventListener("transitionend", onEnd);
  }, [featuredDay.value, size.w, size.h, vertical]);

  return (
    <div class="library home">
      <header class="top">
        {chosen ? (
          <>
            <span class="count" role="status">
              {chosen.size} selected
            </span>
            <span class="spacer" />
            <button
              type="button"
              class="text"
              onClick={() => setChosen(new Set(albums.filter((a) => a.photos.some(wanted)).map((a) => a.day)))}
            >
              All
            </button>
            <button type="button" class="text" disabled={chosen.size === 0} onClick={() => send(false)}>
              Render
            </button>
            <button type="button" class="text" disabled={chosen.size === 0} onClick={() => send(true)}>
              Export
            </button>
            <button type="button" class="text" onClick={() => setChosen(null)}>
              Done
            </button>
          </>
        ) : (
          <>
            <h1 title={libraryName.value}>{libraryName.value && libraryName.value !== "My photos" ? libraryName.value : "FujiHDR"}</h1>
            <span class="count total">{list.length === 1 ? "1 item" : `${list.length} items`}</span>
            <span class="spacer" />
            {list.some(wanted) && (
              <button type="button" class="text" onClick={startPicking}>
                Pick days
              </button>
            )}
            <QueueButton />
            <PlaceButton scope={{ kind: "default" }} />
            {desktop.value && (
              <button
                type="button"
                class="icon"
                aria-label="Library folders"
                title="Library folders"
                onClick={() => setLibraryDialog(roots.length ? "manage" : "add")}
              >
                <FolderSearch />
              </button>
            )}
            {desktop.value && <PhoneButton />}
            <LinkButton />
            <ThemeButton />
            {canQuit.value && <PreferencesButton />}
            {canQuit.value && (
              <button type="button" class="icon" aria-label="Quit FujiHDR" title="Quit FujiHDR" onClick={quit}>
                <Power />
              </button>
            )}
          </>
        )}
      </header>
      {!chosen && (all.length > 0 || hasFolders || unavailable > 0) && (
        <div class="shelf-folders">
          {hasFolders && <select
            class="select"
            aria-label="Filter by folder"
            value={folder}
            onChange={(e) => {
              scope.value = e.currentTarget.value;
              feature(null);
            }}
          >
            <option value="">All folders</option>
            {folders.map(({ root, value, options }, index) => {
              const repeatedName = roots.some((other) => other.id !== root.id && other.name === root.name);
              const label = repeatedName ? `${root.name} ${index + 1}` : root.name;
              return (
                <optgroup key={root.id} label={label}>
                  <option value={value}>{label}</option>
                  {options.map((option) => (
                    <option key={option.value} value={option.value}>{option.folder}</option>
                  ))}
                </optgroup>
              );
            })}
          </select>}
          <select class="select" aria-label="Show" value={subject.value} onChange={(e) => {
            subject.value = e.currentTarget.value;
            if (subject.value === "people") hidePeople.value = false;
            feature(null);
          }}>
            <option value="all">All media</option>
            <option value="pairs">RAW photos</option>
            {indexed && <option value="animals">Animals</option>}
            {indexed && <option value="people">People</option>}
          </select>
          <select class="select" aria-label="Sort within each day" value={sortBy.value} onChange={(e) => {
            sortBy.value = e.currentTarget.value;
            feature(null);
          }}>
            <option value="capture">Capture order</option>
            <option value="new">Newest first</option>
            <option value="name">File name</option>
            {indexed && <option value="animals">Animals first</option>}
            {indexed && <option value="clipped">Most clipping</option>}
          </select>
          {indexed && <label><input type="checkbox" checked={hidePeople.value} onChange={(e) => {
            hidePeople.value = e.currentTarget.checked;
            if (hidePeople.value && subject.value === "people") subject.value = "all";
            feature(null);
          }} /> Hide people</label>}
          <SubjectTagging hasUntagged={all.some((a) => !a.video && !a.subjects)} />
          {unavailable > 0 && (
            <span role="status">{unavailable === 1 ? "1 folder unavailable" : `${unavailable} folders unavailable`}</span>
          )}
        </div>
      )}
      <div class="shelf-frame">
        <main
          class="shelf"
          ref={shelfRef}
          data-vertical={vertical || undefined}
          onClick={(e) => {
            const target = e.target as Element;
            if (target === e.currentTarget || target.classList.contains("track")) feature(null);
          }}
        >
          {albums.length === 0 ? (
            <div class="empty library-empty">
              <p>
                {roots.length === 0
                  ? desktop.value
                    ? "Add a folder to view photos and videos."
                    : "Add a library folder on the computer."
                  : unavailable > 0
                    ? "Some library folders are unavailable."
                    : all.length ? "No matches. Change the filters above." : "No photos or videos in these folders."}
              </p>
              {desktop.value && (!all.length || unavailable > 0) && (
                <button type="button" class="text" onClick={() => setLibraryDialog(unavailable > 0 ? "manage" : "add")}>
                  {unavailable > 0 ? <FolderSearch /> : <FolderPlus />}
                  {unavailable > 0 ? "Library folders" : "Add folder"}
                </button>
              )}
            </div>
          ) : (
            size.w > 0 && (
              <div class="track" style={{ gap: `${gap}px`, padding: `${pad}px` }}>
                {albums.map((album, i) => {
                  const item = layout[i]!;
                  const isFeatured = i === featureAt;
                  const [first, ...rest] = album.photos;
                  const count = album.photos.length;
                  const pickable = album.photos.some(wanted);
                  return (
                    <div
                      key={album.day}
                      class="item"
                      data-featured={isFeatured || undefined}
                      style={{ width: `${item.w}px`, height: `${item.h}px`, "--i": Math.min(i, 12) }}
                    >
                      <a
                        class="album"
                        href={dayPath(album.day)}
                        data-day={album.day}
                        draggable={false}
                        role={chosen ? "checkbox" : undefined}
                        aria-checked={chosen ? chosen.has(album.day) : undefined}
                        aria-disabled={chosen && !pickable ? true : undefined}
                        style={place({ ...item.cover, h: item.cover.h + CAPTION })}
                        onClick={(e: TargetedMouseEvent<HTMLAnchorElement>) => {
                          if (chosen) {
                            e.preventDefault();
                            pick(i, e.shiftKey);
                            return;
                          }
                          if (pressed.current) {
                            pressed.current = false;
                            e.preventDefault();
                            return;
                          }
                          if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
                          e.preventDefault();
                          show(album, e.currentTarget.querySelector(".cover"));
                        }}
                        onKeyDown={(e) => {
                          if (!chosen || e.key !== " ") return;
                          e.preventDefault();
                          pick(i, e.shiftKey);
                        }}
                        onContextMenu={(e) => {
                          e.preventDefault();
                          if (pressed.current || chosen) return;
                          toggle(album);
                        }}
                        onPointerDown={(e) => {
                          pressed.current = false;
                          if (e.pointerType !== "touch" || chosen) return;
                          cancelPress();
                          press.current = {
                            x: e.clientX,
                            y: e.clientY,
                            timer: setTimeout(() => {
                              press.current = null;
                              pressed.current = true;
                              navigator.vibrate?.(8);
                              toggle(album);
                            }, LONG_PRESS_MS),
                          };
                        }}
                        onPointerMove={(e) => {
                          const p = press.current;
                          if (p && Math.hypot(e.clientX - p.x, e.clientY - p.y) > PRESS_SLOP) cancelPress();
                        }}
                        onPointerUp={cancelPress}
                        onPointerCancel={cancelPress}
                        onFocus={(e: TargetedFocusEvent<HTMLAnchorElement>) => {
                          if (!chosen && e.currentTarget.matches(":focus-visible")) feature(album);
                        }}
                      >
                        <span class="stack" style={{ height: `${item.cover.h}px` }}>
                          {!isFeatured &&
                            rest
                              .slice(0, 2)
                              .reverse()
                              .map((photo) => (
                                <img
                                  key={photo.id}
                                  class="under"
                                  src={thumbUrl(photo)}
                                  loading="lazy"
                                  decoding="async"
                                  alt=""
                                  draggable={false}
                                />
                              ))}
                          <img
                            class="cover"
                            src={thumbUrl(first!)}
                            loading="lazy"
                            decoding="async"
                            alt=""
                            draggable={false}
                          />
                          {chosen && pickable && (
                            <span class="pick">
                              <Check />
                            </span>
                          )}
                        </span>
                        <span class="caption">
                          <span>{formatDay(album.day)}</span>
                          <span class="album-count" aria-label={count === 1 ? "1 item" : `${count} items`}>
                            <Layers aria-hidden="true" />
                            {isFeatured ? <Counter value={count} fontSize="inherit" fade={0.25} /> : count}
                          </span>
                        </span>
                      </a>
                      {isFeatured && item.pile && (
                        <Pile photos={rest} centered={vertical} card={item.pile.card} style={place(item.pile.box)} />
                      )}
                    </div>
                  );
                })}
              </div>
            )
          )}
        </main>
        {(vertical ? (["top", "bottom"] as const) : (["left", "right"] as const)).map((edge) => (
          <GradualBlur key={edge} position={edge} height={pad + 32} strength={1} layers={6} autoHide zIndex={3} />
        ))}
      </div>
      {libraryDialog === "manage" && <LibraryDialog onClose={() => setLibraryDialog(null)} />}
      {libraryDialog === "add" && (
        <FolderBrowser
          title="Add library folder"
          folder={roots.findLast((root) => !root.unavailable)?.path ?? ""}
          chooseLabel="Add folder"
          onChoose={addLibraryFolder}
          onClose={() => setLibraryDialog(null)}
        />
      )}
    </div>
  );
}
