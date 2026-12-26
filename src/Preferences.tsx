import { useEffect, useRef, useState } from "preact/hooks";
import { Check, ChevronRight, FolderOpen, LoaderCircle, Plus, Settings, X } from "lucide-preact";
import { FolderBrowser, LibraryDialog } from "./FolderBrowser.tsx";
import { PhoneDialog } from "./PhoneDialog.tsx";
import { call, insecure, libraryFolders, maxConcurrency, networkChanged, revealExports, saveSettings, scope, settings, sharingSettings } from "./state.ts";
import { FilmColors } from "./FilmColors.tsx";
import "./preferences.css";

type Collection = {
  id: string;
  name: string;
  data: string;
  listen: string;
  https: boolean;
  funnel: boolean;
  insecure: boolean;
};
type Preferences = {
  active: string;
  collections: Collection[];
  port: number;
  openBrowser: boolean;
  networks: { name: string; address: string }[];
  url: string;
  secure: boolean;
  colors: number[] | null;
};
type Panel = "Libraries" | "Exports" | "Sharing" | "Advanced";
type Picker = "existing" | "photos" | "storage" | "destination" | "newStorage";
const panels: Panel[] = ["Libraries", "Exports", "Sharing", "Advanced"];
const reason = (err: unknown) => err instanceof Error ? err.message : "Could not reach FujiHDR.";

export function PreferencesButton() {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button class="icon" type="button" title="Settings" aria-label="Settings" onClick={() => setOpen(true)}>
        <Settings />
      </button>
      {(open || sharingSettings.value) && <PreferencesDialog close={() => { setOpen(false); sharingSettings.value = false; }} />}
    </>
  );
}

function PreferencesDialog({ close }: { close: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [info, setInfo] = useState<Preferences | null>(null);
  const [failure, setFailure] = useState("");
  const [busy, setBusy] = useState(false);
  const networkRevision = networkChanged.value;
  useEffect(() => {
    dialog.current?.showModal();
    if (location.hash === "#sharing") history.replaceState(null, "", location.pathname);
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void call("/api/v1/preferences", { signal: controller.signal })
      .then((res) => res.json())
      .then((next: Preferences) => {
        if (!controller.signal.aborted) setInfo((prev) => prev?.active === next.active
          ? { ...prev, secure: next.secure, networks: next.networks } : next);
      })
      .catch((err: unknown) => { if (!controller.signal.aborted) setFailure(reason(err)); });
    return () => controller.abort();
  }, [networkRevision]);
  const current = info?.collections.find((item) => item.id === info.active);
  return (
    <dialog class="sheet preferences" ref={dialog} aria-label="Settings" onClose={close}
      onCancel={(event) => { if (busy) event.preventDefault(); }}>
      <header>
        <h2>Settings</h2>
        <button type="button" class="icon" aria-label="Close settings" disabled={busy} onClick={close}><X /></button>
      </header>
      {info && current ? (
        <Options key={info.active} info={info} current={current} busy={busy} setBusy={setBusy} />
      ) : <p class="note" role="status">{failure || "Opening settings…"}</p>}
    </dialog>
  );
}

type OptionsProps = { info: Preferences; current: Collection; busy: boolean; setBusy: (value: boolean) => void };

function Options({ info, current, busy, setBusy }: OptionsProps) {
  const [panel, setPanel] = useState<Panel>(sharingSettings.value ? "Sharing" : "Libraries");
  const [picker, setPicker] = useState<Picker | null>(null);
  const [manage, setManage] = useState(false);
  const [share, setShare] = useState(false);
  const [creating, setCreating] = useState(false);
  const [existing, setExisting] = useState("");
  const [newName, setNewName] = useState("");
  const [folders, setFolders] = useState<string[]>([]);
  const [parent, setParent] = useState("");
  const [draft, setDraft] = useState(current);
  const [openBrowser, setOpenBrowser] = useState(info.openBrowser);
  const [port, setPort] = useState(String(info.port));
  const [problem, setProblem] = useState("");
  const [status, setStatus] = useState("");
  const roots = libraryFolders.value;
  const output = settings.value;
  const local = draft.listen === "127.0.0.1" || draft.listen === "::1";
  const changed = draft.name !== current.name || draft.listen !== current.listen ||
    draft.https !== current.https || draft.funnel !== current.funnel || draft.insecure !== current.insecure || port !== String(info.port) || openBrowser !== info.openBrowser;

  const perform = async (task: () => Promise<void>, message = ""): Promise<void> => {
    setProblem("");
    setStatus("");
    setBusy(true);
    try {
      await task();
      setStatus(message);
    } catch (err) {
      setProblem(reason(err));
    } finally {
      setBusy(false);
    }
  };

  const apply = (body: object, reopenSharing = false) => perform(async () => {
    const res = await call("/api/v1/preferences", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ ...body, active: info.active }),
    });
    const next: { url: string } = await res.json();
    scope.value = "";
    const destination = new URL(next.url);
    if (reopenSharing) destination.hash = "sharing";
    if (destination.origin === location.origin) {
      history.replaceState(null, "", destination.href);
      location.reload();
    } else {
      location.replace(destination.href);
    }
  });

  const save = () => {
    if (draft.insecure && !current.insecure && !confirm("Anyone who can reach this address will have full library access, including originals and folder controls. Allow this without pairing?")) return;
    if (draft.funnel && !current.funnel && !confirm("Start a public internet link whenever this library opens? Visitors still need to pair.")) return;
    void apply({ action: "save", ...draft, port: Number(port), openBrowser }, panel === "Sharing");
  };

  const choose = async (path: string): Promise<void> => {
    switch (picker) {
      case "existing": setExisting(path); setCreating(true); break;
      case "photos": setFolders((prev) => [...new Set([...prev, path])]); break;
      case "destination": if (output) await saveSettings({ ...output, folder: path }); break;
      case "newStorage": setParent(path); break;
      case "storage":
        if (confirm(`Use a new library folder inside ${path}? FujiHDR copies settings and pairings, then recreates previews. The old files stay where they are.`)) {
          await apply({ action: "storage", parent: path });
        }
        break;
    }
  };
  const paths = [...new Set([...roots.flatMap((root) => root.path ? [root.path] : []), ...folders])];
  const update = (patch: Partial<Collection>) => setDraft({ ...draft, ...patch });
  const changeOutput = (patch: Partial<NonNullable<typeof output>>) => {
    if (output) void perform(() => saveSettings({ ...output, ...patch }), "Export settings saved");
  };

  return (
    <>
      <nav aria-label="Settings sections">
        {panels.map((item) => (
          <button type="button" key={item} aria-pressed={panel === item} disabled={busy}
            onClick={() => { setPanel(item); setProblem(""); setStatus(""); }}>{item}</button>
        ))}
      </nav>
      <fieldset disabled={busy}>
        {panel === "Libraries" && !creating && (
          <>
            <h3>Open library</h3>
            {info.collections.map((item) => (
              <div class="pref-library" key={item.id}>
              <button type="button" class="pref-row" disabled={item.id === info.active || changed}
                onClick={() => {
                  if ((item.funnel || item.insecure) && !confirm(`Opening ${item.name} will resume ${item.funnel ? "public sharing" : "access without pairing"}. Continue?`)) return;
                  void apply({ action: "switch", id: item.id });
                }}>
                <span>{item.name}</span>
                {item.id === info.active ? <Check aria-label="Current library" /> : <ChevronRight />}
              </button>
              {item.id !== info.active && item.id !== "main" && (
                <button class="icon" type="button" title="Remove from list" disabled={changed} aria-label={`Remove ${item.name} from list`}
                  onClick={() => {
                    if (confirm(`Remove ${item.name} from this list? Your photos and settings stay on disk. You can open the library again from ${item.data}.`)) {
                      void apply({ action: "forget", id: item.id });
                    }
                  }}><X /></button>
              )}
              </div>
            ))}
            <div class="pref-links">
              <button type="button" class="text" disabled={changed} onClick={() => { setCreating(true); setExisting(""); }}><Plus /> New library</button>
              <button type="button" class="text" disabled={changed} onClick={() => setPicker("existing")}>Open saved library</button>
            </div>
            <p class="note">Each library has its own photos, paired devices and export settings. Only the open library is available.</p>
            <h3>Current library</h3>
            <label class="pref-line">Name<input type="text" value={draft.name} maxLength={60}
              onInput={(e) => update({ name: e.currentTarget.value })} /></label>
            <button type="button" class="pref-row" disabled={changed} onClick={() => setManage(true)}>
              <span>Photo folders</span><span>{roots.length}</span><ChevronRight />
            </button>
            <button type="button" class="pref-row" disabled={changed} onClick={() => setPicker("storage")}>
              <span>Change library storage<bdi>{current.data}</bdi></span><FolderOpen />
            </button>
            <p class="note">Storage holds settings, pairings and previews. Original photos stay in their folders.</p>
          </>
        )}
        {panel === "Libraries" && creating && (
          <>
            <h3>{existing ? "Open saved library" : "New library"}</h3>
            <label class="pref-line">Name<input type="text" placeholder="Family trip" value={newName}
              maxLength={60} onInput={(e) => setNewName(e.currentTarget.value)} /></label>
            {existing ? (
              <p class="note">Open only settings you trust. Saved folders, devices and queued exports will return. Network sharing starts off.<br /><bdi>{existing}</bdi></p>
            ) : <>
            <p class="note">Start with just the folders you choose. Sharing starts off.</p>
            {paths.map((path) => (
              <label class="pref-row" key={path}>
                <input type="checkbox" checked={folders.includes(path)}
                  onChange={(e) => setFolders(e.currentTarget.checked ? [...folders, path] : folders.filter((f) => f !== path))} />
                <bdi>{path}</bdi>
              </label>
            ))}
            <button type="button" class="text" onClick={() => setPicker("photos")}><Plus /> Add another folder</button>
            <button type="button" class="pref-row" onClick={() => setPicker("newStorage")}>
              <span>Library storage<bdi>{parent || "Use the default location"}</bdi></span><FolderOpen />
            </button>
            </>}
            <div class="pref-actions">
              <button type="button" class="text" onClick={() => { setCreating(false); setFolders([]); setParent(""); setNewName(""); setExisting(""); }}>Cancel</button>
              <button type="button" class="text primary" disabled={!newName.trim()}
                onClick={() => void apply(existing ? { action: "open", name: newName, parent: existing } : { action: "create", name: newName, folders, parent })}>
                {existing ? "Open library" : "Create and open"}
              </button>
            </div>
          </>
        )}
        {panel === "Exports" && output && (
          <>
            <h3>Save copies</h3>
            <button type="button" class="pref-row" onClick={() => setPicker("destination")}>
              <span>Export folder<bdi>{output.folder}</bdi></span><FolderOpen />
            </button>
            <button type="button" class="text" onClick={() => void perform(revealExports)}>Show in folder</button>
            <label class="pref-line">File type
              <select value={output.format} onChange={(e) => changeOutput({ format: e.currentTarget.value === "jpeg" ? "jpeg" : "heic" })}>
                <option value="jpeg">JPEG</option><option value="heic">HEIF</option>
              </select>
            </label>
            <label class="pref-line">Organize by
              <select value={output.pattern} onChange={(e) => changeOutput({ pattern: e.currentTarget.value })}>
                <option value="{name}">One folder</option>
                <option value="{date}/{name}">Day</option>
                <option value="{film}/{name}">Film simulation</option>
                <option value="{date}/{film}/{name}">Day and film simulation</option>
                {!["{name}", "{date}/{name}", "{film}/{name}", "{date}/{film}/{name}"].includes(output.pattern) &&
                  <option value={output.pattern}>Custom name from Queue</option>}
              </select>
            </label>
            <label class="pref-line">Photos at once
              <select value={output.concurrency} onChange={(e) => changeOutput({ concurrency: Number(e.currentTarget.value) })}>
                {Array.from({ length: maxConcurrency.value }, (_, i) => <option key={i} value={i+1}>{i+1}</option>)}
              </select>
            </label>
            <label class="pref-row"><input type="checkbox" checked={output.verify}
              onChange={(e) => changeOutput({ verify: e.currentTarget.checked })} /> Check HDR before export</label>
            <p class="note">This takes longer because FujiHDR reopens each photo to measure its brightness.</p>
          </>
        )}
        {panel === "Sharing" && (
          <>
            <h3>Who can connect</h3>
            <label class="pref-line">Network
              <select value={draft.listen} onChange={(e) => {
                const listen = e.currentTarget.value;
                update(listen === "127.0.0.1" ? { listen, https: false, insecure: false, funnel: false } : { listen });
              }}>
                <option value="127.0.0.1">Only this computer</option>
                <option value="">All networks</option>
                <option value="0.0.0.0">All IPv4 networks</option>
                <option value="::">All IPv6 networks</option>
                {info.networks.map((n) => <option key={n.address} value={n.address}>{n.name} {n.address}</option>)}
                {draft.listen && !["127.0.0.1", "0.0.0.0", "::"].includes(draft.listen) && !info.networks.some((n) => n.address === draft.listen) &&
                  <option value={draft.listen}>{draft.listen}</option>}
              </select>
            </label>
            {local ? <p class="note">Choose All networks to pair a phone on your Wi-Fi.</p> : (
              <>
                <label class="pref-row"><input type="checkbox" checked={!draft.insecure}
                  onChange={(e) => update({ insecure: !e.currentTarget.checked, funnel: false })} /> Require pairing</label>
                {draft.insecure && <p class="note" role="alert">Anyone who reaches FujiHDR can browse your folders and download originals.</p>}
                <h3>Tailscale</h3>
                <label class="pref-row"><input type="checkbox" checked={draft.https}
                  onChange={(e) => update({ https: e.currentTarget.checked })} /> Use HTTPS on my private network</label>
                {current.https && draft.https && (
                  <p class="note" role="status">{info.secure
                    ? "HTTPS is running on Tailscale."
                    : "HTTPS is not active yet. Check that Tailscale is connected, this network includes it and certificates are enabled."}</p>
                )}
                <p class="note">Requesting a certificate records the computer’s Tailscale name in public certificate logs.</p>
                <label class="pref-row"><input type="checkbox" checked={draft.funnel} disabled={draft.insecure}
                  onChange={(e) => update({ funnel: e.currentTarget.checked })} /> Start public sharing when this library opens</label>
                <p class="note">Public sharing uses Tailscale Funnel. Visitors still need a pairing link.</p>
              </>
            )}
            <button type="button" class="pref-row" disabled={changed} onClick={() => setShare(true)}>
              <span>{local ? "Manage paired devices" : "Pair a phone or manage devices"}</span><ChevronRight />
            </button>
          </>
        )}
        {panel === "Advanced" && (
          <>
            <h3>Startup</h3>
            <label class="pref-row"><input type="checkbox" checked={openBrowser}
              onChange={(e) => setOpenBrowser(e.currentTarget.checked)} /> Open the browser when FujiHDR starts</label>
            <label class="pref-line">Port<input type="number" min={1} max={65535} value={port}
              onInput={(e) => setPort(e.currentTarget.value)} /></label>
            <p class="note">Bookmark <a href={info.url}>{info.url}</a> to reopen FujiHDR while it runs.</p>
            {!changed && <FilmColors saved={info.colors ?? []} apply={apply} />}
          </>
        )}
      </fieldset>
      {changed && !(creating && panel === "Libraries") && (
        <div class="pref-actions">
          <button type="button" class="text" disabled={busy} onClick={() => { setDraft(current); setPort(String(info.port)); setOpenBrowser(info.openBrowser); }}>Undo</button>
          <button type="button" class="text primary" disabled={busy || !draft.name.trim()} onClick={save}>Save and reconnect</button>
        </div>
      )}
      {busy && <p role="status" class="note"><LoaderCircle class="spin" /> Applying changes…</p>}
      {problem ? <p class="note" role="alert">{problem}</p> : status && <p class="note" role="status">{status}</p>}
      {manage && <LibraryDialog onClose={() => setManage(false)} />}
      {share && <PhoneDialog title="Share FujiHDR" direct={insecure.value} onClose={() => setShare(false)} onSettings={() => setShare(false)} />}
      {picker && <FolderBrowser
        title={{ existing: "Open saved library", photos: "Add photos", destination: "Export folder", storage: "Library storage", newStorage: "Library storage" }[picker]}
        folder={picker === "destination" ? output?.folder ?? "" : picker === "photos" ? folders.at(-1) ?? "" : parent}
        creates={picker !== "photos" && picker !== "existing"} onChoose={choose} onClose={() => setPicker(null)}
      />}
    </>
  );
}
