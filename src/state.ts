import { batch, computed, effect, signal } from "@preact/signals";
import type {
  Asset,
  Device,
  FolderListing,
  Geotags,
  LibraryFolder,
  Mode,
  PairingLinks,
  Place,
  PlaceScope,
  Queue,
  Recipe,
  ServerMessage,
  Settings,
  Snapshot,
  SubjectProgress,
  View,
} from "./types.ts";
import { NO_PLACE } from "./types.ts";

const read = (key: string): string | null => {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
};

const write = (key: string, value: string): void => {
  try {
    localStorage.setItem(key, value);
  } catch {}
};

const media = (query: string) => {
  const list = matchMedia(query);
  const s = signal(list.matches);
  list.addEventListener("change", (e) => (s.value = e.matches));
  return s;
};

export const landscape = media("(orientation: landscape)");
export const canHover = media("(hover: hover) and (pointer: fine)");
/** True when this screen can show brightness above SDR white. */
export const hdrScreen = media("(dynamic-range: high)");

/** True while a dialog is open over the page, which then takes the keys. */
export const modalOpen = (): boolean => document.querySelector("dialog[open]") !== null;

/** True while the browser's own pinch zoom has the page scaled. */
export const pinched = signal(false);
visualViewport?.addEventListener("resize", () => (pinched.value = visualViewport!.scale > 1.01));

const THEMES = ["light", "dark"] as const;
export type Theme = (typeof THEMES)[number];
const isTheme = (v: string | null): v is Theme => THEMES.some((t) => t === v);

const systemDark = media("(prefers-color-scheme: dark)");
const storedTheme = read("theme");
const themePref = signal<Theme | null>(isTheme(storedTheme) ? storedTheme : null);
export const theme = computed<Theme>(() => themePref.value ?? (systemDark.value ? "dark" : "light"));

export const cycleTheme = (): void => {
  const next = theme.value === "dark" ? "light" : "dark";
  themePref.value = next;
  write("theme", next);
};

effect(() => {
  const root = document.documentElement;
  root.classList.add("changing-theme");
  root.dataset.theme = theme.value;
  void root.offsetWidth;
  requestAnimationFrame(() => root.classList.remove("changing-theme"));
});

export const path = signal(location.pathname);

export const navigate = (to: string, replace = false): void => {
  if (to === path.value) return;
  try {
    if (replace) history.replaceState(null, "", to);
    else history.pushState(null, "", to);
  } catch {}
  path.value = to;
};

addEventListener("popstate", () => (path.value = location.pathname));

export const photoPath = (id: string): string => `/p/${id}`;
export const dayPath = (day: string): string => `/d/${day}`;

/** The photograph open in the viewer, or "" when none is. */
export const openId = computed(() => /^\/p\/([0-9a-f]+)$/.exec(path.value)?.[1] ?? "");

/** Whether the viewer shows its controls. It holds from photograph to photograph until a tap or the viewer closes. */
export const controlsShown = signal(true);
effect(() => {
  if (!openId.value) controlsShown.value = true;
});

/** Every photograph in the library in the order they were taken, null until the server has sent them. */
export const assets = signal<Asset[] | null>(null);
export const libraryFolders = signal<LibraryFolder[]>([]);

/** The day whose photographs are on screen: the open photograph's, or the one in the address. "" on the shelf. */
export const openDay = computed(() => {
  const id = openId.value;
  if (id) return assets.value?.find((a) => a.id === id)?.day ?? "";
  return /^\/d\/(\d{4}-\d{2}-\d{2})$/.exec(path.value)?.[1] ?? "";
});

/** The day last on screen, which the shelf returns to. */
export const lastDay = signal("");
effect(() => {
  if (openDay.value) lastDay.value = openDay.value;
});

/** The library folder this device's shelf is narrowed to, or "" for every folder. */
export const scope = signal(read("libraryFolder") ?? "");
export const sortBy = signal("capture");
export const subject = signal("all");
export const subjectProgress = signal<SubjectProgress | undefined>(undefined);
export const hidePeople = signal(false);
effect(() => write("libraryFolder", scope.value));
export const showNames = signal(read("showNames") === "on");
effect(() => write("showNames", showNames.value ? "on" : "off"));
export const denseGrid = signal(read("dense") === "on");
effect(() => write("dense", denseGrid.value ? "on" : "off"));
export const loadProblem = signal("");
/** True in the browser on the computer running the server, null until the server has said. */
export const libraryName = signal("");
export const canQuit = signal(false);
export const sharingSettings = signal(location.hash === "#sharing");
export const stopped = signal(false);
export const desktop = signal<boolean | null>(null);
export const insecure = signal(false);
export const mode = signal<Mode>("hdr");
export const queue = signal<Queue>({ jobs: [], paused: false });
/** Null until the server has sent them. */
export const settings = signal<Settings | null>(null);
export const maxConcurrency = signal(1);
export const geotags = signal<Geotags>({ places: [], default: "", days: {}, photos: {} });

/** The reference a scope holds itself: a place's id, NO_PLACE, or "" when it takes what is set above it. */
export const ownPlace = (scope: PlaceScope): string => {
  const g = geotags.value;
  if (scope.kind === "default") return g.default;
  return (scope.kind === "day" ? g.days[scope.day] : g.photos[scope.asset.id]) ?? "";
};

/** The place a scope ends up with, following what is set above it, or null for no location. */
export const placeOf = (scope: PlaceScope): Place | null => {
  const g = geotags.value;
  const refs =
    scope.kind === "photo"
      ? [g.photos[scope.asset.id], g.days[scope.asset.day], g.default]
      : scope.kind === "day"
        ? [g.days[scope.day], g.default]
        : [g.default];
  for (const ref of refs) {
    if (ref === NO_PLACE) return null;
    const place = g.places.find((p) => p.id === ref);
    if (place) return place;
  }
  return null;
};
export const queueOpen = signal(false);

/** The photographs picked in the grid, or null when the grid is not in its picking mode. */
export const picked = signal<ReadonlySet<string> | null>(null);
/** Rises whenever a device is paired, removed, connects or leaves. */
export const devicesChanged = signal(0);

/** The view the server holds, or will hold once everything this device has sent arrives. */
let held: View = { assetId: "", mode: "hdr", rev: 0 };
/** Views this device has sent that the server has not answered yet. */
let unanswered = 0;

/** Whether this device shows the same view as the other linked devices. Off, it browses on its own. */
export const linked = signal(read("linked") !== "off");

/** Where closing the open photograph leads: its day. */
const behind = (): string => (openDay.value ? dayPath(openDay.value) : "/");

const adopt = (v: View): void =>
  batch(() => {
    mode.value = v.mode;
    if (v.assetId) navigate(photoPath(v.assetId), true);
    else if (openId.value) navigate(behind(), true);
  });

export const setLinked = (on: boolean): void =>
  batch(() => {
    linked.value = on;
    write("linked", on ? "on" : "off");
    if (on) adopt(held);
  });

/** Opens a photograph, or with an empty id closes the open one. */
export const open = (id: string, replace = false): void => navigate(id ? photoPath(id) : behind(), replace);

export const upsert = (next: Asset): void => {
  assets.value = assets.value?.map((a) => (a.id === next.id && a.version === next.version ? next : a)) ?? null;
};

export class ApiError extends Error {}

export const call = async (url: string, init?: RequestInit): Promise<Response> => {
  const res = await fetch(url, init);
  if (res.ok) return res;
  const body: unknown = await res.json().catch(() => null);
  const reason = typeof body === "object" && body !== null && "error" in body ? String(body.error) : res.statusText;
  throw new ApiError(reason);
};

const request = async <T>(url: string, init?: RequestInit): Promise<T> =>
  (await (await call(url, init)).json()) as T;

let loading: AbortController | undefined;

export const loadSnapshot = async (): Promise<void> => {
  loading?.abort();
  const controller = new AbortController();
  loading = controller;
  try {
    const snap = await request<Snapshot>("/api/v1/snapshot", { signal: controller.signal });
    if (controller.signal.aborted) return;
    batch(() => {
      loadProblem.value = "";
      assets.value = snap.assets;
      subjectProgress.value = snap.subjectProgress;
      libraryFolders.value = snap.libraryFolders;
      queue.value = snap.queue;
      settings.value = snap.settings;
      maxConcurrency.value = snap.maxConcurrency;
      geotags.value = snap.geotags;
      desktop.value = snap.desktop;
      canQuit.value = snap.canQuit;
      libraryName.value = snap.libraryName ?? "";
      insecure.value = snap.insecure;
      if (unanswered > 0 || snap.view.rev < held.rev) return;
      held = snap.view;
      // Every browser takes the shared view. A restarted server has none yet, so the first
      // browser to reconnect restores its own.
      if (linked.value && snap.view.rev > 0) adopt(snap.view);
    });
    report();
  } catch (err) {
    if (!controller.signal.aborted) {
      loadProblem.value = err instanceof ApiError ? err.message : "Could not reach FujiHDR.";
    }
  }
};

export const renderAsset = async (
  id: string,
  recipe: Recipe,
  signal: AbortSignal,
  verify = false,
): Promise<Asset> => {
  const asset = await request<Asset>(`/api/v1/assets/${id}/render`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ recipe, verify }),
    signal,
  });
  upsert(asset);
  return asset;
};

const post = async (url: string, body?: unknown, method = "POST"): Promise<void> => {
  await call(url, {
    method,
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
};

/** Queues the photographs named, or with null every one that can be rendered. */
export const enqueue = (ids: string[] | null, exporting: boolean): Promise<void> =>
  post("/api/v1/queue", { ids, export: exporting });
export const pauseQueue = (): Promise<void> => post("/api/v1/queue/pause");
export const resumeQueue = (): Promise<void> => post("/api/v1/queue/resume");
export const clearQueue = (): Promise<void> => post("/api/v1/queue", undefined, "DELETE");
export const skipJob = (id: string): Promise<void> => post(`/api/v1/queue/jobs/${id}/skip`);
export const retryJob = (id: string): Promise<void> => post(`/api/v1/queue/jobs/${id}/retry`);
export const saveSettings = (next: Settings): Promise<void> => post("/api/v1/settings", next, "PUT");
export const addLibraryFolder = async (path: string): Promise<void> => {
  await post("/api/v1/library-folders", { path });
  await loadSnapshot();
};
export const removeLibraryFolder = async (id: string): Promise<void> => {
  await post(`/api/v1/library-folders/${id}`, undefined, "DELETE");
  await loadSnapshot();
};
export const revealExports = (): Promise<void> => post("/api/v1/export/reveal");

export const setSkip = (id: string, skip: boolean): Promise<void> =>
  post(`/api/v1/assets/${id}/skip`, { skip }, "PUT");

/** Adds a place, or with an id changes one. */
export const savePlace = (place: Omit<Place, "id"> & { id?: string }): Promise<Place> =>
  request("/api/v1/places", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(place),
  });
export const removePlace = (id: string): Promise<void> => post(`/api/v1/places/${id}`, undefined, "DELETE");

/** Sets a scope's place to a place's id or NO_PLACE, or with "" lets it take what is set above it. */
export const setPlace = (scope: PlaceScope, place: string): Promise<void> =>
  post(
    "/api/v1/geotags",
    { scope: scope.kind, key: scope.kind === "day" ? scope.day : scope.kind === "photo" ? scope.asset.id : "", place },
    "PUT",
  );

/** Lists the folders inside a folder on the computer, or with "" its drives. */
export const listFolders = (path: string, signal: AbortSignal): Promise<FolderListing> =>
  request("/api/v1/folders", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ path }),
    signal,
  });

export const networkChanged = signal(0);

/** The network whose pairing code the computer shows, kept between visits. */
export const pairingNetwork = signal(read("network") ?? "");
effect(() => write("network", pairingNetwork.value));

/** The https address a reverse proxy such as cloudflared serves this computer at, kept between visits. */
export const publicAddress = signal(read("public") ?? "");
effect(() => write("public", publicAddress.value));

export const pair = (signal: AbortSignal, publicAddress: string): Promise<PairingLinks> =>
  request("/api/v1/pair", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ public: publicAddress }),
    signal,
  });

export const setShareAccess = (network: string, address: string, open: boolean): Promise<void> =>
  post("/api/v1/share-access", { network, address, open }, "PUT");

export const setFunnel = (enabled: boolean): Promise<void> =>
  post("/api/v1/funnel", undefined, enabled ? "POST" : "DELETE");

export const listDevices = (signal: AbortSignal): Promise<Device[]> => request("/api/v1/devices", { signal });

export const removeDevice = async (id: string): Promise<void> => {
  await call(`/api/v1/devices/${id}`, { method: "DELETE" });
};

const RETRY_MIN_MS = 500;
const RETRY_MAX_MS = 8000;

let socket: WebSocket | undefined;
let retry = RETRY_MIN_MS;
const connected = signal(false);

const receive = (m: ServerMessage): void => {
  switch (m.type) {
    case "asset.updated":
      upsert(m.asset);
      break;
    case "view.changed":
      if (m.own) {
        unanswered = Math.max(unanswered - 1, 0);
        held = { ...held, rev: Math.max(held.rev, m.view.rev) };
        break;
      }
      // The server applies what this device sent after anything that arrives before its answer.
      if (unanswered > 0 || m.view.rev <= held.rev) break;
      held = m.view;
      if (linked.value && desktop.value !== null) adopt(m.view);
      break;
    case "presence":
    case "devices.changed":
      devicesChanged.value++;
      break;
    case "network.changed":
      networkChanged.value++;
      break;
    case "queue":
      queue.value = m.queue;
      break;
    case "queue.job": {
      const jobs = queue.value.jobs;
      const known = jobs.some((j) => j.id === m.job.id);
      queue.value = {
        ...queue.value,
        jobs: known ? jobs.map((j) => (j.id === m.job.id ? m.job : j)) : [...jobs, m.job],
      };
      break;
    }
    case "settings":
      settings.value = m.settings;
      break;
    case "geotags":
      geotags.value = m.geotags;
      break;
    case "subjects":
      subjectProgress.value = m.subjects;
      break;
    case "library.changed":
      void loadSnapshot();
      break;
  }
};

export const connect = (): void => {
  if (stopped.value) return;
  const scheme = location.protocol === "https:" ? "wss" : "ws";
  const ws = new WebSocket(`${scheme}://${location.host}/api/v1/ws`);
  socket = ws;
  ws.onopen = () => {
    retry = RETRY_MIN_MS;
    // A restarted server counts its views from zero again.
    held = { ...held, rev: 0 };
    unanswered = 0;
    connected.value = true;
    networkChanged.value++;
    // Anything missed while disconnected is in the snapshot.
    void loadSnapshot();
  };
  ws.onmessage = (e) => {
    if (typeof e.data === "string") receive(JSON.parse(e.data) as ServerMessage);
  };
  ws.onclose = () => {
    if (socket === ws) {
      if (desktop.value === false) {
        assets.value = null;
        loadProblem.value = "Connection closed. Reconnect to the computer or pair with the open library.";
      }
      socket = undefined;
      connected.value = false;
    }
    setTimeout(connect, retry);
    retry = Math.min(retry * 2, RETRY_MAX_MS);
  };
};

/** Sends this device's view when it is linked and the server holds a different one. */
const report = (): void => {
  const assetId = openId.value;
  const shown = mode.value;
  if (!socket || !connected.value || desktop.value === null || !linked.value) return;
  if (assetId === held.assetId && shown === held.mode) return;
  held = { assetId, mode: shown, rev: held.rev };
  unanswered++;
  socket.send(JSON.stringify({ type: "view.set", view: held }));
};

effect(report);
