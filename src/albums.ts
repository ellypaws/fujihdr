import type { Asset, LibraryFolder } from "./types.ts";
import { hidePeople, libraryFolders, scope, sortBy, subject } from "./state.ts";

/** The photographs taken on one day, in the order they were taken. */
export type Album = { day: string; photos: Asset[] };

/** True for a photograph the queue can render: one with a RAW the camera did not merge itself. */
export const canRender = (a: Asset): boolean => a.hasRaw && !a.problem;

/** True for a photograph that takes part in what is done to many at once. */
export const wanted = (a: Asset): boolean => canRender(a) && !a.skip;

/** A scope contains the root ID followed by the path under it. An empty scope takes every item. */
export const inFolder = (a: Asset, scope: string): boolean => {
  if (!scope) return true;
  const at = scope.indexOf("/");
  if (at < 0) return false;
  const relative = a.folders[scope.slice(0, at)];
  const folder = scope.slice(at + 1);
  return relative !== undefined && (!folder || relative === folder || relative.startsWith(`${folder}/`));
};

const byName = new Intl.Collator(undefined, { numeric: true });

/** Use one selection for shelf covers, the grid, viewer navigation and batch exports. */
export const filtered = (all: Asset[]): Asset[] => {
  const folder = libraryFolders.value.some((root) => scope.value.startsWith(`${root.id}/`)) ? scope.value : "";
  const visible = all.filter((a) => {
    if (!inFolder(a, folder)) return false;
    if (hidePeople.value && (!a.subjects || a.subjects.person)) return false;
    if (subject.value === "animals") return a.subjects?.animal;
    if (subject.value === "people") return a.subjects?.person;
    if (subject.value === "pairs") return a.hasRaw;
    return true;
  });
  if (sortBy.value === "new") return visible.reverse();
  if (sortBy.value === "name") return visible.sort((a, b) => byName.compare(a.name, b.name));
  if (sortBy.value === "animals") return visible.sort((a, b) => Number(!!b.subjects?.animal) - Number(!!a.subjects?.animal));
  if (sortBy.value === "clipped") return visible.sort((a, b) => (b.subjects?.clipped ?? -1) - (a.subjects?.clipped ?? -1));
  return visible;
};

/** Include intermediate folders even when all their photographs are in subfolders. */
export const foldersOf = (list: Asset[], roots: LibraryFolder[]) => {
  const byRoot = new Map(roots.map((root) => [root.id, new Set<string>()]));
  for (const item of list) {
    for (const [id, folder] of Object.entries(item.folders)) {
      const paths = byRoot.get(id);
      if (!paths) continue;
      const parts = folder.split("/");
      let path = "";
      for (const part of parts) {
        if (part === "") continue;
        path = path ? `${path}/${part}` : part;
        paths.add(path);
      }
    }
  }
  return roots.map((root) => ({
    root,
    value: `${root.id}/`,
    options: Array.from(byRoot.get(root.id) ?? []).sort(byName.compare).map((folder) => ({
      folder,
      value: `${root.id}/${folder}`,
    })),
  }));
};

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
