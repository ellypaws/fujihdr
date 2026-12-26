import { useEffect } from "preact/hooks";
import { filtered } from "./albums.ts";
import { Grid } from "./Grid.tsx";
import { QueuePanel } from "./Queue.tsx";
import { Shelf } from "./Shelf.tsx";
import { Viewer } from "./Viewer.tsx";
import { assets, cycleTheme, loadProblem, loadSnapshot, modalOpen, openDay, openId, stopped } from "./state.ts";

export function App() {
  useEffect(() => {
    const onKey = (e: KeyboardEvent): void => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLSelectElement || modalOpen()) return;
      if (e.key === "t" && !e.ctrlKey && !e.metaKey && !e.altKey) cycleTheme();
    };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  }, []);

  if (stopped.value) return (
    <main class="startup">
      <h1>FujiHDR has closed</h1>
      <p>You can close this tab. Open FujiHDR again to view your photos.</p>
    </main>
  );
  const list = assets.value;
  if (!list) return (
    <main class="startup">
      <h1>FujiHDR</h1>
      <p role="status">{loadProblem.value || "Opening library…"}</p>
      {loadProblem.value && <button type="button" class="text" onClick={() => void loadSnapshot()}>Retry</button>}
    </main>
  );
  const asset = list.find((a) => a.id === openId.value);
  const day = openDay.value;
  const onDay = list.filter((a) => a.day === day);
  const visible = filtered(list);
  const scoped = visible.filter((a) => a.day === day);
  // A photograph another device opened may sit outside this device's folder.
  const photos = scoped.length > 0 && (!asset || scoped.includes(asset)) ? scoped : onDay;

  // The day stays mounted under the viewer, so it keeps its scroll position.
  return (
    <>
      {photos.length > 0 ? <Grid key={day} day={day} list={photos} covered={asset !== undefined} /> : <Shelf all={list} visible={visible} />}
      <QueuePanel covered={asset !== undefined} visible={photos.length ? photos : visible} />
      {asset && <Viewer key={asset.version} asset={asset} list={photos} />}
    </>
  );
}
