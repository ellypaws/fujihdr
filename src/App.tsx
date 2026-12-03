import { useEffect } from "preact/hooks";
import { inFolder } from "./albums.ts";
import { Grid } from "./Grid.tsx";
import { QueuePanel } from "./Queue.tsx";
import { Shelf } from "./Shelf.tsx";
import { Viewer } from "./Viewer.tsx";
import { assets, cycleTheme, openDay, openId, scope } from "./state.ts";

export function App() {
  useEffect(() => {
    const onKey = (e: KeyboardEvent): void => {
      if (e.target instanceof HTMLInputElement) return;
      if (e.key === "t" && !e.ctrlKey && !e.metaKey && !e.altKey) cycleTheme();
    };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  }, []);

  const list = assets.value;
  if (!list) return null;
  const asset = list.find((a) => a.id === openId.value);
  const day = openDay.value;
  const onDay = list.filter((a) => a.day === day);
  const scoped = onDay.filter((a) => inFolder(a, scope.value));
  // A photograph another device opened may sit outside this device's folder.
  const photos = scoped.length > 0 && (!asset || scoped.includes(asset)) ? scoped : onDay;

  // The day stays mounted under the viewer, so it keeps its scroll position.
  return (
    <>
      {photos.length > 0 ? <Grid key={day} day={day} list={photos} covered={asset !== undefined} /> : <Shelf all={list} />}
      <QueuePanel covered={asset !== undefined} />
      {asset && <Viewer key={asset.id} asset={asset} list={photos} />}
    </>
  );
}
