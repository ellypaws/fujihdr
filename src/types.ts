export type Recipe = {
  /** Stops of highlight rise per stop of scene light where the camera's curve flattens. */
  strength: number;
  /** The most the HDR rendition may rise above SDR white. */
  headroomStops: number;
  /** How far the SDR rendition's highlights are pulled back from clipping. 0 keeps the camera JPEG. */
  recover: number;
  /** Take recovered areas from the RAW at full resolution, which is slower to make. */
  detail: boolean;
};

export type Camera = {
  model: string;
  lens: string;
  iso: number;
  shutter: number;
  aperture: number;
  focalLength: number;
};

export type Analysis = {
  width: number;
  height: number;
  /** Registration residual between RAW and JPEG, in JPEG pixels. */
  alignmentError: number;
  clippedJPEG: number;
  clippedRAW: number;
  /** Stops of scene light the RAW holds above what the JPEG renders as white. */
  sceneHeadroom: number;
  camera: Camera;
};

export type Rendering = {
  hash: string;
  recipe: Recipe;
  peakStops: number;
  /** Fraction of the frame lifted by more than a quarter stop. */
  boosted: number;
  bytes: number;
  analysis: Analysis;
  /** Present once an independent decoder has confirmed the file. */
  check?: { planError: number; peakStops: number };
};

/** How the camera was set, as the JPEG records it. Numbers are 0 and strings empty when unknown. */
export type Shot = {
  lensMake: string;
  lensModel: string;
  /** In millimetres, as the lens was set. */
  focalLength: number;
  aperture: number;
  iso: number;
  /** Exposure time in seconds. */
  shutter: number;
  /** Exposure compensation in stops. */
  exposureBias: number;
  /** Film simulation name, empty when unknown. */
  film: string;
  /** Dynamic range setting in percent, 0 when unknown. */
  dynamicRange: number;
  /** True for the HDR drive mode, where the camera merges several frames. */
  hdr: boolean;
  /** The HDR drive mode's setting when the file tells it, such as "PLUS". */
  hdrLevel: string;
};

export type Asset = {
  id: string;
  name: string;
  /** Where the photograph sits under the library folder, with forward slashes. "" at its root. */
  folder: string;
  captured: string;
  /** The day it was taken on the camera's clock, as 2026-11-28. */
  day: string;
  hasRaw: boolean;
  shot: Shot;
  recipe: Recipe;
  hdr: Rendering | null;
  problem?: string;
  /** True while hdr is the quick version of the recipe and the full one is being made. */
  refining?: boolean;
};

export type Mode = "hdr" | "sdr";

/** What the linked devices show. */
export type View = { assetId: string; mode: Mode; rev: number };

export type JobState = "waiting" | "running" | "done" | "failed" | "skipped";

/** One photograph's place in the queue. id is the photograph's. */
export type Job = {
  id: string;
  state: JobState;
  /** True when the rendering is also written into the export folder. */
  export: boolean;
  error?: string;
  /** How long a finished job ran. */
  seconds?: number;
  /** Where the photograph was exported, under the export folder. */
  file?: string;
};

/** The photographs being rendered or exported, in the order they run. */
export type Queue = { jobs: Job[]; paused: boolean };

export type Format = "heic" | "jpeg";

/** The choices every export and download follows. */
export type Settings = {
  /** How many queued photographs are worked on at once. */
  concurrency: number;
  format: Format;
  folder: string;
  /** Names an exported file, without its extension, from {name}, {date} and {film}. A slash starts a folder. */
  pattern: string;
  /** The folder the photographs are read from, with its subfolders. */
  library: string;
};

export type Snapshot = {
  assets: Asset[];
  view: View;
  queue: Queue;
  desktop: boolean;
  settings: Settings;
  maxConcurrency: number;
  libraryError?: string;
};

export type FolderEntry = { name: string; path: string };

/** The folders inside one folder on the computer. path is "" for the list of drives. */
export type FolderListing = { path: string; entries: FolderEntry[] };

export type Pairing = {
  /** The network the link goes through: "Tailscale" or a network adapter's name. */
  label: string;
  url: string;
  /** Side of the QR code in modules. */
  size: number;
  /** SVG path of the dark modules. */
  path: string;
};

export type Device = { id: string; name: string; paired: string; connected: boolean };

export type ServerMessage =
  | { type: "asset.updated"; asset: Asset }
  /** own marks the answer to a view this device sent. */
  | { type: "view.changed"; view: View; own?: boolean }
  | { type: "presence"; phones: number }
  | { type: "devices.changed" }
  | { type: "queue"; queue: Queue }
  | { type: "queue.job"; job: Job }
  | { type: "settings"; settings: Settings }
  | { type: "library.changed" };

export const thumbUrl = (a: Asset): string => `/api/v1/assets/${a.id}/thumb`;
export const originalUrl = (a: Asset): string => `/api/v1/assets/${a.id}/original`;
export const hdrUrl = (a: Asset, r: Rendering): string => `/api/v1/assets/${a.id}/hdr/${r.hash}`;
