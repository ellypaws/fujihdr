// Adapted from the folder browser in T3 Code's command palette, github.com/pingdotgg/t3code.
// MIT License, Copyright (c) 2026 T3 Tools Inc.

import { useEffect, useId, useLayoutEffect, useRef, useState } from "preact/hooks";
import type { TargetedKeyboardEvent } from "preact";
import { CornerLeftUp, Folder, FolderSearch, HardDrive, LoaderCircle, X } from "lucide-preact";
import { asDirectory, browsePath, filterEntries, sortEntries, tabCompletion } from "./folders.ts";
import { ApiError, listFolders, saveSettings, settings } from "./state.ts";
import type { FolderEntry } from "./types.ts";

/** What the server said is inside the folder `of`, or why it could not say. */
type Listing = { of: string } & ({ path: string; entries: FolderEntry[] } | { error: string });

type Row = { up: string } | { entry: FolderEntry };

type Props = {
  title: string;
  /** The folder chosen so far, which the browser opens in. */
  folder: string;
  /** True when a folder that does not exist yet may be chosen, to be made. */
  creates?: boolean;
  note?: string;
  /** Resolves once the folder is taken. A rejection is shown and the browser stays open. */
  onChoose: (folder: string) => Promise<void>;
  onClose: () => void;
};

const reason = (err: unknown): string => (err instanceof ApiError ? err.message : "The server did not answer.");

export function FolderBrowser({ title, folder, creates = false, note, onChoose, onClose }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const listId = useId();
  const [query, setQuery] = useState(() => asDirectory(folder));
  const [listing, setListing] = useState<Listing | null>(null);
  const [highlight, setHighlight] = useState(-1);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);
  /** Set when the path was changed for the user, so the end of it is brought into view. */
  const moved = useRef(true);

  const browse = browsePath(query);
  const { directory } = browse;

  useEffect(() => {
    dialog.current?.showModal();
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    listFolders(directory, controller.signal).then(
      (found) => setListing({ of: directory, path: found.path, entries: sortEntries(found.entries) }),
      (err: unknown) => {
        if (!controller.signal.aborted) setListing({ of: directory, error: reason(err) });
      },
    );
    return () => controller.abort();
  }, [directory]);

  useLayoutEffect(() => {
    const el = input.current;
    if (!moved.current || !el) return;
    moved.current = false;
    el.setSelectionRange(el.value.length, el.value.length);
    el.scrollLeft = el.scrollWidth;
  });

  const current = listing?.of === directory ? listing : null;
  const found = current && "entries" in current ? current : null;
  const { visible, exact } = filterEntries(found?.entries ?? [], browse.filter);
  const rows: Row[] = [
    ...(browse.parent === null ? [] : [{ up: browse.parent }]),
    ...visible.map((entry) => ({ entry })),
  ];
  const active = highlight < rows.length ? highlight : -1;

  useEffect(() => {
    if (active >= 0) document.getElementById(`${listId}-${active}`)?.scrollIntoView({ block: "nearest" });
  }, [active]);

  // What Choose takes: the folder listed, the one whose name is typed in full, or one to be made.
  let target = "";
  let exists = false;
  if (directory !== "") {
    if (browse.filter === "") {
      if (found) [target, exists] = [found.path, true];
      else if (current) target = query.trim();
    } else if (exact) [target, exists] = [exact.path, true];
    else if (current) target = query.trim();
  }
  const canChoose = target !== "" && (exists || creates) && !busy;

  const go = (to: string): void => {
    moved.current = true;
    setHighlight(-1);
    setFailure(null);
    setQuery(to);
    input.current?.focus();
  };

  const enter = (row: Row): void => go("up" in row ? row.up : asDirectory(row.entry.path));

  const choose = (): void => {
    if (!canChoose) return;
    setBusy(true);
    setFailure(null);
    onChoose(target).then(
      () => dialog.current?.close(),
      (err: unknown) => {
        setBusy(false);
        setFailure(reason(err));
      },
    );
  };

  const onKeyDown = (e: TargetedKeyboardEvent<HTMLInputElement>): void => {
    if (e.isComposing) return;
    const row = rows[active];
    if (e.key === "Enter") {
      e.preventDefault();
      if (row && !e.ctrlKey && !e.metaKey) enter(row);
      else choose();
      return;
    }
    if (e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      setHighlight(e.key === "ArrowDown" ? Math.min(active + 1, rows.length - 1) : Math.max(active - 1, -1));
      return;
    }
    if (e.key !== "Tab") return;
    if (row) {
      e.preventDefault();
      enter(row);
      return;
    }
    const completion = tabCompletion(visible, browse.filter);
    if (!completion) {
      // Nothing to complete yet. Tab is kept, so typing ahead of the listing does not leave the field.
      if (!current) e.preventDefault();
      return;
    }
    e.preventDefault();
    go("entry" in completion ? asDirectory(completion.entry.path) : directory + completion.prefix);
  };

  const trouble = failure ?? (current && "error" in current ? current.error : null);
  const none = found && visible.length === 0 ? (browse.filter ? "No folder matches." : "No folders inside.") : null;

  return (
    <dialog
      ref={dialog}
      class="sheet browser"
      aria-label={title}
      onClose={onClose}
      onClick={(e) => e.target === e.currentTarget && dialog.current?.close()}
    >
      <header>
        <h2>{title}</h2>
        <button type="button" class="icon" aria-label="Close" onClick={() => dialog.current?.close()}>
          <X />
        </button>
      </header>
      <input
        ref={input}
        class="path-input"
        type="text"
        role="combobox"
        aria-label="Folder path"
        aria-expanded="true"
        aria-controls={listId}
        aria-autocomplete="list"
        aria-activedescendant={active >= 0 ? `${listId}-${active}` : undefined}
        autofocus
        autocomplete="off"
        spellcheck={false}
        value={query}
        onInput={(e) => {
          setHighlight(-1);
          setFailure(null);
          setQuery(e.currentTarget.value);
        }}
        onKeyDown={onKeyDown}
      />
      <div class="folders">
        <ul id={listId} role="listbox" aria-label="Folders">
          {rows.map((row, i) => (
            <li
              key={"up" in row ? ".." : row.entry.path}
              id={`${listId}-${i}`}
              role="option"
              aria-selected={i === active}
              // Keeps the caret in the path while a folder is entered.
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => enter(row)}
            >
              {"up" in row ? <CornerLeftUp /> : directory === "" ? <HardDrive /> : <Folder />}
              <span>{"up" in row ? ".." : row.entry.name}</span>
            </li>
          ))}
        </ul>
        {none && <p class="note">{none}</p>}
        {trouble && (
          <p class="note" role="alert">
            {trouble}
          </p>
        )}
      </div>
      <footer>
        {note && <p class="note">{note}</p>}
        <button type="button" class="text" disabled={!canChoose} onClick={choose}>
          {busy && <LoaderCircle class="spin" />}
          {exists || !creates ? "Choose" : "Create folder"}
        </button>
      </footer>
    </dialog>
  );
}

export function LibraryButton() {
  const [open, setOpen] = useState(false);
  const chosen = settings.value;
  return (
    <>
      <button type="button" class="icon" aria-label="Library folder" onClick={() => setOpen(true)}>
        <FolderSearch />
      </button>
      {open && chosen && (
        <FolderBrowser
          title="Library"
          folder={chosen.library}
          note="Photographs in this folder and the folders inside it are shown."
          onChoose={(library) => saveSettings({ ...chosen, library })}
          onClose={() => setOpen(false)}
        />
      )}
    </>
  );
}
