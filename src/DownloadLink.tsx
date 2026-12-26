import { useEffect, useRef, useState } from "preact/hooks";
import { Download, LoaderCircle, Share } from "lucide-preact";
import { ApiError, call } from "./state.ts";

/** On a phone the share sheet can save an image to Photos, where a download lands in Files. */
const SHARES = matchMedia("(pointer: coarse)").matches && typeof navigator.canShare === "function";

/** The name the server gives the file. */
const nameOf = (res: Response): string => {
  const header = res.headers.get("Content-Disposition") ?? "";
  const encoded = /filename\*=utf-8''([^;]+)/i.exec(header)?.[1];
  return encoded ? decodeURIComponent(encoded) : (/filename="?([^";]+)"?/i.exec(header)?.[1] ?? "photo");
};

type Props = { href: string; label: string; onError: (message: string) => void };

export function DownloadLink({ href, label, onError }: Props) {
  const [loading, setLoading] = useState(false);
  /** A fetched file, kept for another tap when the share sheet refused one that came too late. */
  const [held, setHeld] = useState<{ href: string; file: File } | null>(null);
  const aborts = useRef(new AbortController());
  useEffect(() => () => aborts.current.abort(), []);

  const waiting = held?.href === href ? held.file : null;

  const save = async (): Promise<void> => {
    let file = waiting;
    if (!file) {
      setLoading(true);
      try {
        const res = await call(href, { signal: aborts.current.signal });
        const blob = await res.blob();
        file = new File([blob], nameOf(res), { type: blob.type });
      } catch (err) {
        if (!aborts.current.signal.aborted) onError(err instanceof ApiError ? err.message : "The server did not answer.");
        return;
      } finally {
        setLoading(false);
      }
    }
    if (!navigator.canShare({ files: [file] })) {
      location.assign(href);
      return;
    }
    try {
      await navigator.share({ files: [file] });
      setHeld(null);
    } catch (err) {
      if (!(err instanceof DOMException)) throw err;
      // The tap stops counting while a large file downloads.
      if (err.name === "NotAllowedError") setHeld({ href, file });
      else if (err.name !== "AbortError") onError(err.message);
    }
  };

  return (
    <a
      class="icon"
      href={href}
      download
      aria-label={waiting ? "Share" : label}
      title={waiting ? "Share" : label}
      aria-busy={loading || undefined}
      onClick={(e) => {
        if (!SHARES) return;
        e.preventDefault();
        if (!loading) void save();
      }}
    >
      {loading ? <LoaderCircle class="spin" /> : waiting ? <Share /> : <Download />}
    </a>
  );
}
