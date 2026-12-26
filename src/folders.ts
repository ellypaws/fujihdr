// Adapted from the filesystem browser in T3 Code, github.com/pingdotgg/t3code.
// MIT License, Copyright (c) 2026 T3 Tools Inc.

import type { FolderEntry } from "./types.ts";

type Separator = "/" | "\\";

const isDrivePath = (value: string): boolean => /^[a-zA-Z]:([/\\]|$)/.test(value);
const isUncPath = (value: string): boolean => value.startsWith("\\\\");
const isWindowsPath = (value: string): boolean => isDrivePath(value) || isUncPath(value);

const separatorOf = (value: string): Separator => (isWindowsPath(value) ? "\\" : "/");

const hasTrailingSeparator = (value: string): boolean => (value.startsWith("/") ? /\/$/ : /[\\/]$/).test(value);

const lastSeparator = (value: string): number =>
  value.startsWith("/") ? value.lastIndexOf("/") : Math.max(value.lastIndexOf("/"), value.lastIndexOf("\\"));

const splitAbsolute = (value: string): { root: string; separator: Separator; segments: string[] } | null => {
  if (isDrivePath(value)) {
    return {
      root: `${value.slice(0, 2)}\\`,
      separator: "\\",
      segments: value.slice(3).split(/[\\/]+/).filter(Boolean),
    };
  }
  if (isUncPath(value)) {
    const [server, share, ...segments] = value.split(/[\\/]+/).filter(Boolean);
    if (!server || !share) return null;
    return { root: `\\\\${server}\\${share}\\`, separator: "\\", segments };
  }
  if (value.startsWith("/")) return { root: "/", separator: "/", segments: value.split(/\/+/).filter(Boolean) };
  return null;
};

/** The folder above one, "" for the list of drives above a drive, or null when nothing is above. */
const parentOf = (directory: string): string | null => {
  const split = splitAbsolute(directory);
  if (!split) return null;
  if (split.segments.length === 0) return "";
  return split.root + split.segments.slice(0, -1).map((segment) => segment + split.separator).join("");
};

/** A folder's path ending in a separator, which is how the folders inside it are asked for. */
export const asDirectory = (path: string): string =>
  path === "" || hasTrailingSeparator(path) ? path : path + separatorOf(path);

export type Browse = {
  /** The folder to list, ending in a separator. "" lists the drives. */
  directory: string;
  /** The start of a name inside it, as far as it has been typed. */
  filter: string;
  parent: string | null;
};

/** Splits what is typed into the folder to list and the name being typed inside it. */
export const browsePath = (typed: string): Browse => {
  // A bare drive has no separator, so it would otherwise only narrow the list of drives.
  const query = /^[a-zA-Z]:$/.test(typed) ? `${typed}\\` : typed;
  if (!isWindowsPath(query) && !query.startsWith("/")) return { directory: "", filter: query, parent: null };
  const at = lastSeparator(query);
  const directory = hasTrailingSeparator(query) || at < 0 ? query : query.slice(0, at + 1);
  return {
    directory,
    filter: hasTrailingSeparator(query) ? "" : query.slice(at + 1),
    parent: parentOf(directory),
  };
};

const byName = new Intl.Collator(undefined, { numeric: true });

export const sortEntries = (entries: FolderEntry[]): FolderEntry[] =>
  entries.toSorted((a, b) => byName.compare(a.name, b.name));

/** Windows names match whatever their capitals, and macOS stores accents apart from their letters. */
const fold = (value: string): string => value.normalize("NFC").toLowerCase();

const BOUNDARIES = [" ", "-", "_", "."];

/** Scores the letters of query appearing in order in value. Gaps between them count against it. */
const scoreSubsequence = (value: string, query: string): number | null => {
  let next = 0;
  let first = -1;
  let last = -1;
  let gaps = 0;
  for (let i = 0; i < value.length && next < query.length; i++) {
    if (value[i] !== query[next]) continue;
    if (first < 0) first = i;
    if (last >= 0) gaps += i - last - 1;
    last = i;
    next++;
  }
  if (next < query.length) return null;
  const span = last - first + 1 - query.length;
  return first * 2 + gaps * 3 + span + Math.min(64, value.length - query.length);
};

/**
 * Ranks a name against what is typed, lower first: the name itself, then a name starting
 * with it, a word in the name starting with it, a name holding it, and its letters in order.
 * Penalties within a tier stay under 1000, so tiers never overlap.
 */
const score = (value: string, query: string): number | null => {
  if (value === query) return 0;
  const longer = Math.min(64, Math.max(0, value.length - query.length));
  if (value.startsWith(query)) return 1000 + longer;
  const words = BOUNDARIES.map((mark) => value.indexOf(mark + query)).filter((at) => at >= 0);
  if (words.length > 0) return 2000 + (Math.min(...words) + 1) * 2 + longer;
  const at = value.indexOf(query);
  if (at >= 0) return 3000 + at * 2 + longer;
  const loose = scoreSubsequence(value, query);
  return loose === null ? null : 4000 + loose;
};

/** The folders matching the name being typed, best first, and the one it names outright. */
export const filterEntries = (
  entries: FolderEntry[],
  typed: string,
): { visible: FolderEntry[]; exact: FolderEntry | null } => {
  const query = fold(typed);
  const candidates = typed.startsWith(".") ? entries : entries.filter((entry) => !entry.name.startsWith("."));
  if (query === "") return { visible: candidates, exact: null };
  const visible = candidates
    .map((entry) => ({ entry, score: score(fold(entry.name), query) }))
    .filter((match): match is { entry: FolderEntry; score: number } => match.score !== null)
    .sort((a, b) => a.score - b.score)
    .map((match) => match.entry);
  const exact = visible.find((entry) => entry.name === typed);
  const equivalent = visible.filter((entry) => fold(entry.name) === query);
  return { visible, exact: exact ?? (equivalent.length === 1 ? equivalent[0]! : null) };
};

/** Shell-style Tab: a single match is entered, several extend the name to what they share. */
export const tabCompletion = (
  visible: FolderEntry[],
  typed: string,
): { entry: FolderEntry } | { prefix: string } | null => {
  const query = fold(typed);
  const [first, ...rest] = visible.filter((entry) => fold(entry.name).startsWith(query));
  if (!first) return null;
  if (rest.length === 0) return { entry: first };
  let shared = Array.from(first.name);
  for (const entry of rest) {
    const letters = Array.from(entry.name);
    let length = 0;
    while (length < shared.length && length < letters.length && fold(shared[length]!) === fold(letters[length]!)) {
      length++;
    }
    shared = shared.slice(0, length);
  }
  const prefix = shared.join("");
  return prefix.length > typed.length ? { prefix } : null;
};
