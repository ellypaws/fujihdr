import { useEffect, useRef, useState } from "preact/hooks";
import { ArrowLeft, ChevronLeft, ChevronRight, Download, EyeOff, Focus, LoaderCircle, TriangleAlert } from "lucide-preact";
import { ShotBadges, ShotReadout } from "./Badges.tsx";
import { LinkButton } from "./Controls.tsx";
import { DownloadLink } from "./DownloadLink.tsx";
import { PhoneButton } from "./PhoneDialog.tsx";
import { PlaceButton } from "./Places.tsx";
import GradualBlur from "./components/GradualBlur/GradualBlur.tsx";
import { usePanZoom } from "./panzoom.ts";
import {
  ApiError,
  controlsShown,
  desktop,
  hdrScreen,
  modalOpen,
  mode,
  open,
  pinched,
  placeOf,
  renderAsset,
  setSkip,
  settings,
} from "./state.ts";
import { exportUrl, hdrUrl, originalUrl, thumbUrl, videoUrl, type Asset, type Recipe } from "./types.ts";
import { morph, tile } from "./transition.ts";
import { imageRect, type Zoom } from "./zoom.ts";

/** How long a slider rests before its value is rendered. */
const SETTLE_MS = 150;
const MAX_SCALE = 6;

/** With this the browser shows a gain-map image's SDR rendition without loading another file. */
const CAN_LIMIT_RANGE = CSS.supports("dynamic-range-limit", "standard");

const percent = new Intl.NumberFormat(undefined, { style: "percent", maximumFractionDigits: 0 });

type Props = { asset: Asset; list: Asset[] };

export function Viewer({ asset, list }: Props) {
  return asset.video ? <Movie asset={asset} list={list} /> : <Photo asset={asset} list={list} />;
}

function Movie({ asset, list }: Props) {
  const at = list.indexOf(asset);
  const previous = list[at - 1];
  const next = list[at + 1];
  const [webm, setWebm] = useState(false);
  const [waiting, setWaiting] = useState(true);
  const [failed, setFailed] = useState(false);
  /** True while the camera's original plays in place of the export. */
  const [original, setOriginal] = useState(false);
  const [problem, setProblem] = useState<string | null>(null);
  const exported = asset.export && !original ? asset.export : null;
  const src = exported ? exportUrl(asset, exported) : videoUrl(asset);
  const choose = (wantOriginal: boolean): void => {
    if (wantOriginal === original) return;
    setOriginal(wantOriginal);
    setWebm(false);
    setWaiting(true);
    setFailed(false);
  };
  const close = (): void => morph(document.querySelector(".movie .frame"), "shrink", () => open(""), () => tile(asset.id));
  useEffect(() => {
    document.title = asset.name;
    const onKey = (e: KeyboardEvent): void => {
      if (modalOpen() || e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.key === "Escape" && !document.fullscreenElement) close();
      if (e.target instanceof HTMLVideoElement) return;
      if (e.key === "ArrowLeft" && previous) open(previous.id, true);
      if (e.key === "ArrowRight" && next) open(next.id, true);
    };
    addEventListener("keydown", onKey);
    return () => {
      removeEventListener("keydown", onKey);
      document.title = "FujiHDR";
    };
  }, [asset.name, previous, next]);

  return (
    <div class="viewer movie">
      <header class="movie-bar">
        <button type="button" class="icon" aria-label="Back to the day" onClick={close}><ArrowLeft /></button>
        <span class="name">{asset.name}</span>
        {asset.transfer === "arib-std-b67" && <span>HLG</span>}
        <span class="spacer" />
        <button type="button" class="icon" aria-label="Previous item" disabled={!previous} onClick={() => previous && open(previous.id, true)}>
          <ChevronLeft />
        </button>
        <button type="button" class="icon" aria-label="Next item" disabled={!next} onClick={() => next && open(next.id, true)}>
          <ChevronRight />
        </button>
        {asset.export && (
          <div class="seg" role="group" aria-label="Version">
            <button type="button" aria-pressed={!original} onClick={() => choose(false)}>
              Export
            </button>
            <button type="button" aria-pressed={original} onClick={() => choose(true)}>
              Original
            </button>
          </div>
        )}
        {exported ? (
          <DownloadLink href={`${src}?download`} label="Download export" onError={setProblem} />
        ) : (
          <a class="icon" href={originalUrl(asset)} download aria-label="Download original video"><Download /></a>
        )}
        <LinkButton />
      </header>
      {problem && <p class="reason" role="alert">{problem}</p>}
      <main class="frame">
        {failed ? (
          <p role="alert">This video could not play. <a href={originalUrl(asset)} download>Download original</a></p>
        ) : (
          <video
            key={`${src}-${webm}`}
            controls
            playsInline
            preload="auto"
            poster={thumbUrl(asset)}
            src={webm ? `${src}${exported ? "?" : "&"}webm` : src}
            onLoadedData={() => setWaiting(false)}
            onError={() => {
              if (webm) setFailed(true);
              else setWebm(true);
            }}
          />
        )}
        {waiting && !failed && <LoaderCircle class="spin" role="status" aria-label="Preparing video" />}
      </main>
    </div>
  );
}

function Photo({ asset, list }: Props) {
  const stageRef = useRef<HTMLElement>(null);
  const controls = controlsShown.value;
  /** The recipe under the user's hand, until the server has rendered it. */
  const [draft, setDraft] = useState<Recipe | null>(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);
  const [explained, setExplained] = useState(false);
  /** The HDR file on screen. A new one replaces it only once it has loaded. */
  const [front, setFront] = useState<string | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const pending = useRef<AbortController>(undefined);
  const originalWanted = useRef(false);

  const at = list.indexOf(asset);
  const turn = (direction: 1 | -1): void => {
    const to = list[at + direction];
    if (to) open(to.id, true);
  };

  /** Returns to the day, with the photograph settling onto its tile. */
  const close = (): void =>
    morph(stageRef.current?.querySelector(".frame") ?? null, "shrink", () => open(""), () => tile(asset.id));

  const frame = (): Zoom | null => {
    const stage = stageRef.current;
    const img = [...(stage?.querySelectorAll<HTMLImageElement>("img.photo") ?? [])].find((i) => i.naturalWidth > 0);
    if (!stage || !img) return null;
    const bounds = imageRect(img);
    const full = Math.max(img.naturalWidth / ((bounds.r - bounds.l) * devicePixelRatio), 2);
    return {
      s: 1,
      x: 0,
      y: 0,
      bounds,
      vw: stage.clientWidth,
      vh: stage.clientHeight,
      full,
      max: Math.max(full * 2, MAX_SCALE),
    };
  };

  const { zoom, moving, reset, zoomIn, zoomOut } = usePanZoom({
    stage: stageRef,
    frame,
    onTurn: turn,
    onTap: () => (controlsShown.value = !controlsShown.value),
  });

  const render = (recipe: Recipe, delay: number, verify = false): void => {
    clearTimeout(timer.current);
    pending.current?.abort();
    const controller = new AbortController();
    pending.current = controller;
    setBusy(true);
    setFailure(null);
    timer.current = setTimeout(async () => {
      try {
        await renderAsset(asset.id, recipe, controller.signal, verify);
        if (controller.signal.aborted) return;
        setDraft(null);
        setBusy(false);
      } catch (err) {
        if (controller.signal.aborted) return;
        setBusy(false);
        setFailure(err instanceof ApiError ? err.message : "The server did not answer.");
      }
    }, delay);
  };

  // A photograph opened for the first time is rendered with its recipe.
  useEffect(() => {
    if (asset.hasRaw && !asset.hdr && !asset.problem) render(asset.recipe, 0);
    return () => {
      clearTimeout(timer.current);
      pending.current?.abort();
    };
  }, []);

  useEffect(() => {
    document.title = asset.name;
    return () => {
      document.title = "FujiHDR";
    };
  }, [asset.name]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent): void => {
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.target instanceof HTMLInputElement || modalOpen()) return;
      if (e.key === " " && e.target instanceof HTMLButtonElement) return;
      const actions: Record<string, () => void> = {
        ArrowRight: () => turn(1),
        ArrowLeft: () => turn(-1),
        Escape: close,
        " ": () => (mode.value = mode.value === "hdr" ? "sdr" : "hdr"),
        "+": zoomIn,
        "=": zoomIn,
        "-": zoomOut,
        "0": reset,
      };
      const action = actions[e.key];
      if (!action) return;
      e.preventDefault();
      action();
    };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  });

  const hdr = asset.hdr;
  const recipe = draft ?? asset.recipe;
  const latest = hdr ? hdrUrl(asset, hdr) : null;
  const shownHdr = latest && (front ?? null);
  const sdr = mode.value === "sdr";
  // Kept once loaded, so switching back and forth does not decode it again.
  const showCamera = sdr && (asset.rawOnly || !CAN_LIMIT_RANGE || hdr?.recipe.recover !== 0);
  if (!latest || showCamera) originalWanted.current = true;
  const hdrFiles = [...new Set([shownHdr, latest])].filter((url) => url !== null);

  const change = (next: Recipe): void => {
    setDraft(next);
    render(next, SETTLE_MS);
  };

  const tags = [
    placeOf({ kind: "photo", asset })?.name,
    asset.skip && "Skipped",
    !asset.hasRaw && "No RAW",
    hdr && !hdrScreen.value && "SDR screen",
    hdr?.check && "HDR checked",
  ].filter((t): t is string => typeof t === "string" && t !== "");
  const trouble = failure ?? (asset.problem ? `${asset.problem}.` : null);

  return (
    <div class="viewer" data-controls={controls}>
      <main
        class="stage"
        ref={stageRef}
        data-zoomed={zoom !== null || undefined}
        data-moving={moving || undefined}
      >
        <div
          class="frame"
          style={{
            "--thumb": `url("${thumbUrl(asset)}")`,
            transform: zoom ? `translate(${zoom.x}px, ${zoom.y}px) scale(${zoom.s})` : undefined,
          }}
        >
          {originalWanted.current && (
            <img class="photo" src={originalUrl(asset)} decoding="async" alt="" draggable={false} />
          )}
          {hdrFiles.map((url) => (
            <img
              key={url}
              class="photo"
              src={url}
              decoding="async"
              alt=""
              draggable={false}
              data-hidden={url !== shownHdr || showCamera || undefined}
              data-limit={sdr || undefined}
              onLoad={() => url === latest && setFront(url)}
            />
          ))}
        </div>
      </main>
      <div class="tags">
        <ShotBadges shot={asset.shot} />
        <ShotReadout shot={asset.shot} />
        {tags.map((tag) => (
          <span key={tag} class="tag">
            {tag}
          </span>
        ))}
      </div>
      <footer class="bar">
        <div class="bar-blur" data-flat={zoom !== null || pinched.value || undefined}>
          <GradualBlur position="bottom" height="100%" strength={1.2} layers={6} tint="var(--tint)" zIndex={0} />
        </div>
        <div class="bar-main">
          {trouble && explained && (
            <p class="reason" id="reason">
              <span>{trouble}</span>
              {asset.hasRaw && (!hdr || asset.problem) && (
                <button type="button" class="text" disabled={busy} onClick={() => render(recipe, 0)}>
                  Try again
                </button>
              )}
            </p>
          )}
          <div class="bar-group">
            <button type="button" class="icon" aria-label="Back to the day" onClick={close}>
              <ArrowLeft />
            </button>
            <span class="name">{asset.name}</span>
            {trouble && (
              <button
                type="button"
                class="icon latch"
                aria-label="Problem"
                aria-expanded={explained}
                aria-controls="reason"
                onClick={() => setExplained(!explained)}
              >
                <TriangleAlert />
              </button>
            )}
            {hdr && !hdr.check && !busy && !asset.refining && (
              <button class="text" type="button" onClick={() => render(recipe, 0, true)}>Check HDR</button>
            )}
            {(busy || asset.refining) && <LoaderCircle class="spin" role="status" aria-label="Rendering" />}
          </div>
          {asset.hasRaw && (
            <div class="sliders">
              <label class="slide">
                <span>Strength</span>
                <input
                  type="range"
                  min={0}
                  max={1}
                  step={0.05}
                  value={recipe.strength}
                  onInput={(e) => change({ ...recipe, strength: Number(e.currentTarget.value) })}
                />
                <output>{percent.format(recipe.strength)}</output>
              </label>
              <label class="slide">
                <span>Headroom</span>
                <input
                  type="range"
                  min={0.5}
                  max={4}
                  step={0.25}
                  value={recipe.headroomStops}
                  onInput={(e) => change({ ...recipe, headroomStops: Number(e.currentTarget.value) })}
                />
                <output>{recipe.headroomStops.toFixed(2)} stops</output>
              </label>
              <label class="slide">
                <span>Recover</span>
                <input
                  type="range"
                  min={0}
                  max={1}
                  step={0.05}
                  value={recipe.recover}
                  onInput={(e) => change({ ...recipe, recover: Number(e.currentTarget.value) })}
                />
                <output>{percent.format(recipe.recover)}</output>
              </label>
            </div>
          )}
          <div class="bar-group end">
            {asset.hasRaw && !asset.rawOnly && (
              <button
                type="button"
                class="icon latch"
                aria-label="Recover at full resolution"
                title="Recover at full resolution"
                aria-pressed={recipe.detail}
                disabled={recipe.recover === 0}
                onClick={() => change({ ...recipe, detail: !recipe.detail })}
              >
                <Focus />
              </button>
            )}
            <button
              type="button"
              class="icon latch"
              aria-label="Skip in batches"
              title="Skip in batches"
              aria-pressed={asset.skip}
              onClick={() => {
                setSkip(asset.id, !asset.skip).catch((err: unknown) =>
                  setFailure(err instanceof ApiError ? err.message : "The server did not answer."),
                );
              }}
            >
              <EyeOff />
            </button>
            <PlaceButton scope={{ kind: "photo", asset }} />
            {hdr && (
              <div class="seg" role="group" aria-label="Rendition">
                <button type="button" aria-pressed={!sdr} onClick={() => (mode.value = "hdr")}>
                  HDR
                </button>
                <button type="button" title={asset.rawOnly ? "Camera preview" : "Original camera JPEG"} aria-pressed={sdr} onClick={() => (mode.value = "sdr")}>
                  {asset.rawOnly ? "Preview" : hdr.recipe.recover > 0 ? "Original" : "SDR"}
                </button>
              </div>
            )}
            {(sdr || (latest && !busy)) && (
              <DownloadLink
                href={sdr ? `${originalUrl(asset)}&download` : `${latest}?download`}
                label={
                  sdr
                    ? asset.rawOnly ? "Download original RAF" : "Download camera JPEG"
                    : settings.value?.format === "jpeg"
                      ? "Download as JPEG"
                      : "Download as HEIF"
                }
                onError={setFailure}
              />
            )}
            {desktop.value && <PhoneButton />}
            <LinkButton />
          </div>
        </div>
      </footer>
    </div>
  );
}
