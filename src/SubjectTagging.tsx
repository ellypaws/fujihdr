import { useState } from "preact/hooks";
import { call, subjectProgress } from "./state.ts";

export function SubjectTagging({ hasUntagged }: { hasUntagged: boolean }) {
  const progress = subjectProgress.value;
  const [starting, setStarting] = useState(false);
  const [problem, setProblem] = useState("");
  if (!progress) return null;

  const { phase, done, skipped, total, error } = progress;
  const active = starting || phase === "setup" || phase === "download" || phase === "scan" || phase === "pausing";
  const status =
    phase === "error" ? error :
    phase === "pausing" ? "Finishing the current step…" :
    phase === "paused" ? "Tagging paused" :
    phase === "setup" ? "Setting up photo tagging…" :
    phase === "download" ? "Downloading the detector…" :
    phase === "scan" ? `Checking photos, ${done + skipped} of ${total}` :
    phase === "done" && !hasUntagged && done > 0 ? `Checked ${done} ${done === 1 ? "photo" : "photos"}` :
    "";

  async function start() {
    setStarting(true);
    setProblem("");
    try {
      await call("/api/v1/subjects", { method: active ? "DELETE" : "POST" });
    } catch (err) {
      setProblem(err instanceof Error ? err.message : "Could not start photo tagging. Try again.");
    } finally {
      setStarting(false);
    }
  }

  return (
    <span class="subject-tagging">
      {hasUntagged && !active && (
        <button class="text" type="button" title="The first scan downloads the detector. Photos stay on this computer." onClick={start}>
          {error || problem ? "Try tagging again" : phase === "paused" ? "Resume tagging" : "Find animals and people"}
        </button>
      )}
      {active && !starting && phase !== "pausing" && (
        <button class="text" type="button" onClick={start}>Pause tagging</button>
      )}
      <span role="status">{problem || status}</span>
    </span>
  );
}
