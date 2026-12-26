import { signal } from "@preact/signals";
import {
  Check,
  Clock,
  FolderOpen,
  ListChecks,
  LoaderCircle,
  Pause,
  Play,
  RotateCcw,
  SkipForward,
  TriangleAlert,
  X,
} from "lucide-preact";
import { useState } from "preact/hooks";
import { wanted } from "./albums.ts";
import Counter from "./components/Counter/Counter.tsx";
import { FolderBrowser } from "./FolderBrowser.tsx";
import {
  ApiError,
  assets,
  clearQueue,
  desktop,
  enqueue,
  maxConcurrency,
  open,
  pauseQueue,
  queue,
  queueOpen,
  resumeQueue,
  retryJob,
  revealExports,
  saveSettings,
  settings,
  skipJob,
} from "./state.ts";
import { thumbUrl, type Asset, type Format, type Job, type Settings } from "./types.ts";

const FORMATS: { value: Format; label: string }[] = [
  { value: "heic", label: "HEIF" },
  { value: "jpeg", label: "JPEG" },
];

const perMinute = new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 });
const secondsTaken = new Intl.NumberFormat(undefined, { style: "unit", unit: "second", maximumFractionDigits: 1 });
const duration = (seconds: number): string =>
  seconds < 90
    ? new Intl.NumberFormat(undefined, { style: "unit", unit: "second", unitDisplay: "long" }).format(Math.ceil(seconds))
    : new Intl.NumberFormat(undefined, { style: "unit", unit: "minute", unitDisplay: "long" }).format(
        Math.ceil(seconds / 60),
      );

const EXTENSIONS: Record<Format, string> = { heic: ".HEIC", jpeg: ".JPG" };

/** Where the server saves a photograph under the export folder. It fills the pattern in the same way. */
const savedAs = (pattern: string, a: Asset, format: Format): string => {
  const values: Record<string, string> = { name: a.name, date: a.day, film: a.shot.film };
  const parts = pattern.split(/[\\/]/).map((part) =>
    part
      .replace(/\{(name|date|film)\}/g, (_, token: string) => values[token] ?? "")
      .replace(/[<>:"/\\|?*]/g, "-")
      .replace(/^[. ]+|[. ]+$/g, ""),
  );
  return parts.filter(Boolean).join("/") + EXTENSIONS[format];
};

const failure = signal<string | null>(null);

/** Runs a queue action and shows why it failed, if it did, in the queue panel. */
export const act = (action: Promise<void>): void => {
  action.then(
    () => (failure.value = null),
    (err: unknown) => {
      failure.value = err instanceof ApiError ? err.message : "The server did not answer.";
      queueOpen.value = true;
    },
  );
};

const tally = (jobs: Job[]) => {
  let finished = 0;
  let failures = 0;
  let timed = 0;
  let seconds = 0;
  for (const j of jobs) {
    if (j.state === "waiting" || j.state === "running") continue;
    finished++;
    if (j.state === "failed") failures++;
    if (j.seconds) {
      timed++;
      seconds += j.seconds;
    }
  }
  return { finished, failures, total: jobs.length, left: jobs.length - finished, each: timed ? seconds / timed : 0 };
};

export function QueueButton() {
  const { finished, total, left } = tally(queue.value.jobs);
  return (
    <button
      type="button"
      class="queue-button latch"
      aria-label={left > 0 ? `Queue: ${finished} of ${total}` : "Queue"}
      aria-pressed={queueOpen.value}
      title="Queue and export settings"
      onClick={() => (queueOpen.value = !queueOpen.value)}
    >
      <ListChecks />
      {left > 0 && (
        <>
          <span class="queue-count" aria-hidden="true">
            <Counter value={finished} fontSize={13} intro={false} /> / {total}
          </span>
          <span class="meter" style={{ "--part": finished / total }} />
        </>
      )}
    </button>
  );
}

/** covered is true while a photograph is open over the panel. */
export function QueuePanel({ covered, visible }: { covered: boolean; visible: Asset[] }) {
  const q = queue.value;
  const chosen = settings.value;
  const list = assets.value ?? [];
  const byId = new Map(list.map((a) => [a.id, a]));
  const { finished, failures, total, left, each } = tally(q.jobs);
  const renderable = visible.filter(wanted);
  const targets = renderable.map((a) => a.id);
  const unrendered = renderable.filter((a) => !a.hdr).length;
  const [browsing, setBrowsing] = useState(false);
  /** The file name as typed, until the server has taken it. */
  const [draft, setDraft] = useState<string | null>(null);
  const pattern = draft ?? chosen?.pattern ?? "";
  // The preview names a real photograph: the next one in the queue, or the library's first.
  const sample = byId.get(q.jobs.find((j) => j.state === "waiting" || j.state === "running")?.id ?? "") ?? renderable[0];
  const pace =
    chosen && each > 0 && left > 0 && !q.paused
      ? { rate: (chosen.concurrency * 60) / each, left: (left * each) / chosen.concurrency }
      : null;

  const change = (patch: Partial<Settings>): void => {
    if (chosen) act(saveSettings({ ...chosen, ...patch }));
  };

  return (
    <aside class="queue" aria-label="Queue" data-open={queueOpen.value} inert={!queueOpen.value || covered}>
      <header>
        <h2>Queue</h2>
        <button type="button" class="icon" aria-label="Close" onClick={() => (queueOpen.value = false)}>
          <X />
        </button>
      </header>

      <div class="queue-body">
        {total > 0 && (
          <section class="progress">
            <p class="tally">
              <Counter value={finished} fontSize={28} fontWeight={600} intro={false} />
              <span class="of">of {total}</span>
              {q.paused && left > 0 && <span class="tag">Paused</span>}
            </p>
            <div
              class="meter"
              role="progressbar"
              aria-label="Photographs finished"
              aria-valuemin={0}
              aria-valuemax={total}
              aria-valuenow={finished}
              style={{ "--part": finished / total }}
            />
            {(pace || failures > 0) && (
              <dl class="stats">
                {pace && (
                  <div>
                    <dt>Speed</dt>
                    <dd>{perMinute.format(pace.rate)} per minute</dd>
                  </div>
                )}
                {pace && (
                  <div>
                    <dt>Time left</dt>
                    <dd>{duration(pace.left)}</dd>
                  </div>
                )}
                {failures > 0 && (
                  <div>
                    <dt>Failed</dt>
                    <dd>{failures}</dd>
                  </div>
                )}
              </dl>
            )}
            <div class="row">
              {left > 0 &&
                (q.paused ? (
                  <button type="button" class="text" onClick={() => act(resumeQueue())}>
                    <Play /> Resume
                  </button>
                ) : (
                  <button type="button" class="text" onClick={() => act(pauseQueue())}>
                    <Pause /> Pause
                  </button>
                ))}
              {failures > 0 && (
                <button
                  type="button"
                  class="text"
                  onClick={() => q.jobs.filter((j) => j.state === "failed").forEach((j) => act(retryJob(j.id)))}
                >
                  <RotateCcw /> Retry failed
                </button>
              )}
              <button type="button" class="text" onClick={() => act(clearQueue())}>
                {left > 0 ? "Cancel" : "Clear"}
              </button>
            </div>
          </section>
        )}

        {renderable.length > 0 && (
          <section class="row">
            {unrendered > 0 && (
              <button type="button" class="text" onClick={() => act(enqueue(targets, false))}>
                Render {unrendered}
              </button>
            )}
            <button type="button" class="text" onClick={() => act(enqueue(targets, true))}>
              Export {targets.length}
            </button>
          </section>
        )}

        {chosen && (
          <section class="options">
            <div class="option">
              <span>Format</span>
              <div class="seg" role="group" aria-label="Format">
                {FORMATS.map((f) => (
                  <button
                    key={f.value}
                    type="button"
                    aria-pressed={chosen.format === f.value}
                    onClick={() => change({ format: f.value })}
                  >
                    {f.label}
                  </button>
                ))}
              </div>
            </div>
            <label class="verify-export">
              <input type="checkbox" checked={chosen.verify} onChange={(e) => change({ verify: e.currentTarget.checked })} />
              Check HDR before export
            </label>
            <label class="slide">
              <span>Jobs</span>
              <input
                type="range"
                min={1}
                max={maxConcurrency.value}
                step={1}
                value={chosen.concurrency}
                onInput={(e) => change({ concurrency: Number(e.currentTarget.value) })}
              />
              <output>{chosen.concurrency}</output>
            </label>
            {desktop.value && (
              <>
                <div class="field">
                  <span id="export-folder">Folder</span>
                  <button
                    type="button"
                    class="path"
                    aria-labelledby="export-folder export-folder-path"
                    onClick={() => setBrowsing(true)}
                  >
                    <bdi id="export-folder-path">{chosen.folder}</bdi>
                  </button>
                  <button
                    type="button"
                    class="icon"
                    aria-label="Show the export folder"
                    onClick={() => act(revealExports())}
                  >
                    <FolderOpen />
                  </button>
                </div>
                {browsing && (
                  <FolderBrowser
                    title="Export folder"
                    folder={chosen.folder}
                    creates
                    onChoose={(folder) => saveSettings({ ...chosen, folder })}
                    onClose={() => setBrowsing(false)}
                  />
                )}
                <label class="field">
                  <span>File name</span>
                  <input
                    type="text"
                    spellcheck={false}
                    value={pattern}
                    aria-describedby="pattern-hint"
                    onInput={(e) => setDraft(e.currentTarget.value)}
                    onChange={() => {
                      if (draft === null || draft === chosen.pattern) setDraft(null);
                      else act(saveSettings({ ...chosen, pattern: draft }).then(() => setDraft(null)));
                    }}
                  />
                </label>
              </>
            )}
            {sample && (
              <div class="option">
                <span>Example</span>
                <output class="saved">{savedAs(pattern, sample, chosen.format)}</output>
              </div>
            )}
            {desktop.value && (
              <p class="note" id="pattern-hint">
                {"{name}"} is the camera's file name, {"{date}"} the capture date and {"{film}"} the film simulation. A
                slash starts a folder. Existing names get a numbered suffix.
              </p>
            )}
          </section>
        )}

        {failure.value && (
          <p class="note" role="alert">
            {failure.value}
          </p>
        )}

        {total > 0 && (
          <ul class="jobs">
            {q.jobs.map((job) => (
              <Row key={job.id} job={job} asset={byId.get(job.id)} />
            ))}
          </ul>
        )}
      </div>
    </aside>
  );
}

function Row({ job, asset }: { job: Job; asset: Asset | undefined }) {
  const name = asset?.name ?? job.id;
  const detail = job.error ?? job.file;
  return (
    <li data-state={job.state}>
      <button type="button" class="job" onClick={() => open(job.id)}>
        {asset && <img src={thumbUrl(asset)} loading="lazy" decoding="async" alt="" draggable={false} />}
        <span class="job-name">{name}</span>
        {detail && <span class="job-detail">{detail}</span>}
      </button>
      <span class="job-state" key={job.state}>
        {job.state === "waiting" && <Clock role="img" aria-label="Waiting" />}
        {job.state === "running" && <LoaderCircle class="spin" role="img" aria-label="Working" />}
        {job.state === "done" && (
          <>
            {job.seconds !== undefined && <span class="took">{secondsTaken.format(job.seconds)}</span>}
            <Check role="img" aria-label="Done" />
          </>
        )}
        {job.state === "failed" && <TriangleAlert role="img" aria-label="Failed" />}
        {job.state === "skipped" && <span class="took">Skipped</span>}
      </span>
      {job.state === "waiting" && (
        <button type="button" class="icon" aria-label={`Skip ${name}`} onClick={() => act(skipJob(job.id))}>
          <SkipForward />
        </button>
      )}
      {(job.state === "failed" || job.state === "skipped") && (
        <button type="button" class="icon" aria-label={`Retry ${name}`} onClick={() => act(retryJob(job.id))}>
          <RotateCcw />
        </button>
      )}
    </li>
  );
}
