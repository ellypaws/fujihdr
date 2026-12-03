import { useEffect, useRef, useState } from "preact/hooks";
import { FolderSearch, X } from "lucide-preact";
import { ApiError, libraryError, saveSettings, settings } from "./state.ts";

export function LibraryButton() {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" class="icon" aria-label="Library folder" onClick={() => setOpen(true)}>
        <FolderSearch />
      </button>
      {open && <LibraryDialog onClose={() => setOpen(false)} />}
    </>
  );
}

function LibraryDialog({ onClose }: { onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const chosen = settings.value;

  useEffect(() => {
    dialog.current?.showModal();
  }, []);

  const save = (library: string): void => {
    if (!chosen || library === chosen.library) return;
    saveSettings({ ...chosen, library }).then(
      () => setFailure(null),
      (err: unknown) => setFailure(err instanceof ApiError ? err.message : "The server did not answer."),
    );
  };

  const trouble = failure ?? (libraryError.value || null);

  return (
    <dialog
      ref={dialog}
      class="sheet"
      aria-label="Library"
      onClose={onClose}
      onClick={(e) => e.target === e.currentTarget && dialog.current?.close()}
    >
      <header>
        <h2>Library</h2>
        <button type="button" class="icon" aria-label="Close" onClick={() => dialog.current?.close()}>
          <X />
        </button>
      </header>
      {chosen && (
        <label class="field">
          <span>Folder</span>
          <input
            key={chosen.library}
            type="text"
            spellcheck={false}
            defaultValue={chosen.library}
            onChange={(e) => save(e.currentTarget.value)}
          />
        </label>
      )}
      <p class="note">Photographs in this folder and the folders inside it are shown.</p>
      {trouble && (
        <p class="note" role="alert">
          {trouble}
        </p>
      )}
    </dialog>
  );
}
