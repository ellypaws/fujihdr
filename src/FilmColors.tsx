import { useEffect, useRef, useState } from "preact/hooks";
import { assets, call, libraryFolders } from "./state.ts";

type Result = { profile: string; report: { Before: number; After: number; Pairs: number } };
type Props = { saved: number[]; apply: (request: object) => Promise<void> };

export function FilmColors({ saved, apply }: Props) {
  const [folder, setFolder] = useState("");
  const [code, setCode] = useState("");
  const [done, setDone] = useState<number | null>(null);
  const [error, setError] = useState("");
  const [result, setResult] = useState<Result | null>(null);
  const task = useRef<AbortController | null>(null);
  useEffect(() => () => task.current?.abort(), []);

  const pairs = (assets.value ?? []).filter((a) => a.hasRaw && !a.rawOnly && a.shot.film);
  const folders = libraryFolders.value.filter((root) => pairs.some((a) => root.id in a.folders));
  const chosen = folder || folders[0]?.id || "";
  const matches = pairs.filter((a) => chosen in a.folders);
  const films = new Map(matches.map((a) => [String(a.shot.filmCode), a.shot.film]));
  const film = Number(code || films.keys().next().value);
  const total = matches.filter((a) => a.shot.filmCode === film).length;

  async function measure() {
    const controller = new AbortController();
    task.current = controller;
    setError("");
    setResult(null);
    setDone(0);
    try {
      const res = await call("/api/v1/film-colors", {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ folder: chosen, film }), signal: controller.signal,
      });
      if (!res.body) throw new Error("Could not read the color measurements.");
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
      let buffer = "";
      for (;;) {
        const chunk = await reader.read();
        if (chunk.done) break;
        const lines = (buffer + chunk.value).split("\n");
        buffer = lines.pop() ?? "";
        for (const line of lines) {
          const update: Result | { done: number } | { error: string } = JSON.parse(line);
          if ("error" in update) throw new Error(update.error);
          if ("done" in update) setDone(update.done);
          else setResult(update);
        }
      }
    } catch (err) {
      if (!controller.signal.aborted) setError(err instanceof Error ? err.message : "Could not measure these photos.");
    } finally {
      task.current = null;
      setDone(null);
    }
  }

  return (
    <>
      <h3>Match camera colors</h3>
      <p class="note">Use matching RAF and JPEG files to learn how your camera renders a film simulation. The result applies only to this library.</p>
      {folders.length === 0 && <p class="note">Add a folder with original JPEG and RAF pairs in Libraries to get started.</p>}
      {folders.length > 0 && (
        <>
          <label class="pref-line">Photo folder
            <select value={chosen} disabled={done !== null} onChange={(e) => {
              setFolder(e.currentTarget.value); setCode(""); setResult(null);
            }}>
              {folders.map((f) => <option value={f.id} key={f.id}>{f.path ?? f.name}</option>)}
            </select>
          </label>
          <label class="pref-line">Film simulation
            <select value={String(film)} disabled={done !== null} onChange={(e) => { setCode(e.currentTarget.value); setResult(null); }}>
              {[...films].map(([id, name]) => <option value={id} key={id}>{name}</option>)}
            </select>
          </label>
          {done === null ? (
            <button type="button" class="text" disabled={!total} onClick={() => void measure()}>Measure {total} {total === 1 ? "pair" : "pairs"}</button>
          ) : (
            <div class="pref-line"><span role="status">Checked {done} of {total}</span>
              <button type="button" class="text" onClick={() => task.current?.abort()}>Cancel</button>
            </div>
          )}
          {error && <p class="note" role="alert">{error}</p>}
          {result && (
            <>
              <p class="note">Used {result.report.Pairs} of {total} pairs. Average color error went from {result.report.Before.toFixed(1)} to {result.report.After.toFixed(1)} out of 255. Lower is better.</p>
              <button type="button" class="text" onClick={() => void apply({ action: "colors", film, profile: result.profile })}>
                Use these colors
              </button>
            </>
          )}
        </>
      )}
      {saved.map((id) => (
        <div class="pref-line" key={id}>
          <span>{pairs.find((a) => a.shot.filmCode === id)?.shot.film ?? `Film ${id}`}</span>
          <a href={`/api/v1/film-colors/${id}`} download>Download</a>
          <button type="button" class="text" onClick={() => void apply({ action: "colors", film: id })}>Restore default</button>
        </div>
      ))}
    </>
  );
}
