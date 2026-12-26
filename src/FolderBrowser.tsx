// Adapted from the folder browser in T3 Code's command palette, github.com/pingdotgg/t3code.
// MIT License, Copyright (c) 2026 T3 Tools Inc.

import { useEffect, useId, useLayoutEffect, useRef, useState } from "preact/hooks";
import type { TargetedKeyboardEvent } from "preact";
import { ArrowRight, ArrowUp, ChevronRight, Folder, FolderPlus, HardDrive, LoaderCircle, X } from "lucide-preact";
import { asDirectory, browsePath, filterEntries, sortEntries, tabCompletion } from "./folders.ts";
import { addLibraryFolder, ApiError, libraryFolders, listFolders, removeLibraryFolder } from "./state.ts";
import type { FolderListing } from "./types.ts";
import "./folder-browser.css";

/** What the server said is inside the folder `of`, or why it could not say. */
type Listing = { of: string } & (FolderListing | { error: string });

type Props = {
  title: string;
  /** The folder chosen so far, which the browser opens in. */
  folder: string;
  /** True when a folder that does not exist yet may be chosen, to be made. */
  creates?: boolean;
  chooseLabel?: string;
  /** Resolves once the folder is taken. A rejection is shown and the browser stays open. */
  onChoose: (folder: string) => Promise<void>;
  onClose: () => void;
};

const reason = (err: unknown): string => (err instanceof ApiError ? err.message : "The server did not answer.");

export function FolderBrowser({ title, folder, creates = false, chooseLabel = "Choose folder", onChoose, onClose }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const listId = useId();
  const [query, setQuery] = useState(() => asDirectory(folder));
  const [listing, setListing] = useState<Listing | null>(null);
  const [highlight, setHighlight] = useState(-1);
  const [busy, setBusy] = useState(false);
  const [newFolder, setNewFolder] = useState<string | null>(null);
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
      (found) => {
        if (!controller.signal.aborted) setListing({ ...found, of: directory, entries: sortEntries(found.entries) });
      },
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
  const parent = found ? found.parent : browse.parent;
  const active = highlight < visible.length ? highlight : -1;

  useEffect(() => {
    if (active >= 0) document.getElementById(`${listId}-${active}`)?.scrollIntoView({ block: "nearest" });
  }, [active, listId]);

  // What Choose takes: the folder listed, the one whose name is typed in full, or one to be made.
  let target = "";
  let exists = false;
  if (directory !== "") {
    if (browse.filter === "") {
      if (found) [target, exists] = [found.path, true];
      else if (current) target = query;
    } else if (exact) [target, exists] = [exact.path, true];
    else if (current) target = query;
  }
  if (newFolder !== null) {
    target = newFolder.trim() && !/[\\/]/.test(newFolder) && !/^\.+$/.test(newFolder.trim())
      ? asDirectory(directory) + newFolder.trim()
      : "";
    exists = false;
  }
  const canChoose = target !== "" && (exists || creates) && !busy;

  const go = (to: string): void => {
    moved.current = true;
    setHighlight(-1);
    setNewFolder(null);
    setFailure(null);
    setQuery(to);
    input.current?.focus();
  };

  const enter = (path: string): void => go(asDirectory(path));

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
    const row = visible[active];
    if (e.key === "Enter") {
      e.preventDefault();
      if (e.ctrlKey || e.metaKey) choose();
      else if (row) enter(row.path);
      else if (directory !== "" && browse.filter !== "") enter(exact?.path ?? query);
      else choose();
      return;
    }
    if (e.altKey && e.key === "ArrowUp" && parent !== null) {
      e.preventDefault();
      enter(parent);
      return;
    }
    if (e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      setHighlight(e.key === "ArrowDown" ? Math.min(active + 1, visible.length - 1) : Math.max(active - 1, -1));
      return;
    }
    if (e.key !== "Tab" || browse.filter === "") return;
    const completion = tabCompletion(visible, browse.filter);
    if (!completion) return;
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
      <div class="folder-navigation">
        <button type="button" class="icon" aria-label="Locations" title="Locations"
          disabled={query === "" || busy} onClick={() => go("")}
        >
          <HardDrive />
        </button>
        <button type="button" class="icon" aria-label="Parent folder" title="Parent folder"
          disabled={parent === null || busy} onClick={() => enter(parent ?? "")}
        >
          <ArrowUp />
        </button>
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
          placeholder={title}
          disabled={busy}
          value={query}
          onInput={(e) => {
            setHighlight(-1);
            setNewFolder(null);
            setFailure(null);
            setQuery(e.currentTarget.value);
          }}
          onKeyDown={onKeyDown}
        />
        {browse.filter && directory && (
          <button type="button" class="icon" aria-label="Open path" title="Open path"
            disabled={busy} onClick={() => enter(exact?.path ?? query)}
          >
            <ArrowRight />
          </button>
        )}
        {creates && found && directory && (
          <button type="button" class="icon" aria-label="New folder" title="New folder"
            disabled={busy} onClick={() => setNewFolder(newFolder === null ? "" : null)}>
            <FolderPlus />
          </button>
        )}
        <button type="button" class="icon" aria-label="Close" title="Close" onClick={() => dialog.current?.close()}>
          <X />
        </button>
      </div>
      {newFolder !== null && (
        <form class="folder-navigation" onSubmit={(e) => { e.preventDefault(); choose(); }}>
          <FolderPlus />
          <input type="text" class="path-input" autofocus aria-label="New folder name" placeholder="New folder name"
            value={newFolder} disabled={busy} onInput={(e) => setNewFolder(e.currentTarget.value)} />
          <button type="button" class="text" onClick={() => setNewFolder(null)}>Cancel</button>
        </form>
      )}
      <div class="folders" aria-busy={!current}>
        <ul key={directory} id={listId} role="listbox" aria-label="Folders">
          {visible.map((entry, i) => (
            <li
              key={entry.path}
              id={`${listId}-${i}`}
              role="option"
              aria-selected={i === active}
              title={entry.path}
              onPointerMove={(e) => {
                if (e.pointerType === "mouse" && active !== i) setHighlight(i);
              }}
              // Keeps the caret in the path while a folder is entered.
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => !busy && enter(entry.path)}
            >
              {directory === "" && entry.path === entry.name ? <HardDrive /> : <Folder />}
              <span>{entry.name}</span>
              <ChevronRight aria-hidden="true" />
            </li>
          ))}
        </ul>
        {!current && <p class="note" role="status">Loading folders…</p>}
        {none && <p class="note">{none}</p>}
        {trouble && (
          <p class="note" role="alert">
            {trouble}
          </p>
        )}
      </div>
      <footer>
        <span class="folder-keys">
          <kbd>↑</kbd><kbd>↓</kbd> Navigate
          <kbd>Enter</kbd> Open
          <kbd>Tab</kbd> Complete
        </span>
        <button type="button" class="text" disabled={!canChoose} onClick={choose}>
          {busy && <LoaderCircle class="spin" />}
          {exists || !creates ? chooseLabel : "Create folder"}
          <kbd>{/Mac/.test(navigator.platform) ? "⌘" : "Ctrl"} Enter</kbd>
        </button>
      </footer>
    </dialog>
  );
}

export function LibraryDialog({ onClose }: { onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const roots = libraryFolders.value;

  useEffect(() => dialog.current?.showModal(), []);

  const remove = async (id: string): Promise<void> => {
    setRemoving(id);
    setFailure(null);
    try {
      await removeLibraryFolder(id);
    } catch (err) {
      setFailure(reason(err));
    } finally {
      setRemoving(null);
    }
  };

  return (
    <>
      <dialog ref={dialog} class="sheet library-folders" aria-label="Library folders" onClose={onClose}>
        <header>
          <h2>Library folders</h2>
          <button type="button" class="icon" aria-label="Close" onClick={() => dialog.current?.close()}>
            <X />
          </button>
        </header>
        <ul class="library-roots">
          {roots.map((root) => (
            <li key={root.id}>
              <Folder aria-hidden="true" />
              <div>
                <span>{root.name}</span>
                <bdi title={root.path}>{root.path}</bdi>
                {root.unavailable && <span class="note">Unavailable</span>}
              </div>
              <button
                type="button"
                class="text"
                aria-label={`Remove ${root.path ?? root.name}`}
                disabled={removing !== null}
                onClick={() => void remove(root.id)}
              >
                {removing === root.id && <LoaderCircle class="spin" />}
                Remove
              </button>
            </li>
          ))}
        </ul>
        {failure && <p class="note" role="alert">{failure}</p>}
        <footer>
          <button type="button" class="text" onClick={() => setAdding(true)} disabled={removing !== null}>
            <FolderPlus /> Add folder
          </button>
        </footer>
      </dialog>
      {adding && (
        <FolderBrowser
          title="Add library folder"
          folder={roots.findLast((root) => !root.unavailable)?.path ?? ""}
          chooseLabel="Add folder"
          onChoose={addLibraryFolder}
          onClose={() => setAdding(false)}
        />
      )}
    </>
  );
}
