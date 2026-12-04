import type { Asset } from "./types.ts";

/** The photographs taken on one day, in the order they were taken. */
export type Album = { day: string; photos: Asset[] };

/** True for a photograph the queue can render: one with a RAW the camera did not merge itself. */
export const canRender = (a: Asset): boolean => a.hasRaw && !a.problem;

/** True for a photograph that takes part in what is done to many at once. */
export const wanted = (a: Asset): boolean => canRender(a) && !a.skip;

/** True for a photograph in folder or anywhere under it. An empty folder takes every photograph. */
export const inFolder = (a: Asset, folder: string): boolean =>
  !folder || a.folder === folder || a.folder.startsWith(`${folder}/`);

/** Every folder that holds photographs. */
export const foldersOf = (list: Asset[]): string[] =>
  [...new Set(list.map((a) => a.folder))].filter((f) => f !== "").sort();

/** Groups photographs, which arrive in the order they were taken, into days with the latest first. */
export const albumsOf = (list: Asset[]): Album[] => {
  const byDay = new Map<string, Asset[]>();
  for (const a of list) {
    const photos = byDay.get(a.day);
    if (photos) photos.push(a);
    else byDay.set(a.day, [a]);
  }
  return [...byDay].map(([day, photos]) => ({ day, photos })).sort((a, b) => (a.day < b.day ? 1 : -1));
};

const dayFormat = new Intl.DateTimeFormat(undefined, { day: "numeric", month: "long", year: "numeric" });

/** Writes a day such as 2026-11-28 the way the reader's language does. */
export const formatDay = (day: string): string => {
  const [y, m, d] = day.split("-").map(Number);
  return y && m && d ? dayFormat.format(new Date(y, m - 1, d)) : day;
};
