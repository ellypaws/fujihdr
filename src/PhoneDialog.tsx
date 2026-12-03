import { useEffect, useRef, useState } from "preact/hooks";
import { Smartphone, Trash, X } from "lucide-preact";
import { ApiError, devicesChanged, listDevices, pair, pairingNetwork, removeDevice } from "./state.ts";
import type { Device, Pairing } from "./types.ts";

/** Blank modules around the code, which scanners need to find it. */
const QUIET = 4;
/** A new code is fetched this long before the one on screen lapses. */
const RENEW_EARLY_MS = 10_000;

const pairedOn = new Intl.DateTimeFormat(undefined, { dateStyle: "medium" });

const reasonOf = (err: unknown): string => (err instanceof ApiError ? err.message : "The server did not answer.");

export function PhoneButton() {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" class="icon" aria-label="Phone" onClick={() => setOpen(true)}>
        <Smartphone />
      </button>
      {open && <PhoneDialog onClose={() => setOpen(false)} />}
    </>
  );
}

function PhoneDialog({ onClose }: { onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [options, setOptions] = useState<Pairing[] | null>(null);
  const [devices, setDevices] = useState<Device[]>([]);
  const [failure, setFailure] = useState<string | null>(null);
  const changed = devicesChanged.value;

  useEffect(() => {
    dialog.current?.showModal();
  }, []);

  // A code is spent by the first device that uses it and lapses after a few minutes, so a
  // fresh one is fetched on both.
  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const issue = async (): Promise<void> => {
      try {
        const next = await pair(controller.signal);
        setOptions(next.options);
        setFailure(null);
        const life = new Date(next.expires).getTime() - Date.now();
        timer = setTimeout(() => void issue(), Math.max(life - RENEW_EARLY_MS, RENEW_EARLY_MS));
      } catch (err) {
        if (!controller.signal.aborted) setFailure(reasonOf(err));
      }
    };
    void issue();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [changed]);

  useEffect(() => {
    const controller = new AbortController();
    listDevices(controller.signal).then(setDevices, (err: unknown) => {
      if (!controller.signal.aborted) setFailure(reasonOf(err));
    });
    return () => controller.abort();
  }, [changed]);

  const shown = options?.find((o) => o.label === pairingNetwork.value) ?? options?.[0];
  const side = shown ? shown.size + QUIET * 2 : 0;

  return (
    <dialog
      ref={dialog}
      class="sheet"
      aria-label="Phone"
      onClose={onClose}
      onClick={(e) => e.target === e.currentTarget && dialog.current?.close()}
    >
      <header>
        <h2>Phone</h2>
        <button type="button" class="icon" aria-label="Close" onClick={() => dialog.current?.close()}>
          <X />
        </button>
      </header>
      {shown && (
        <>
          <svg class="qr" viewBox={`${-QUIET} ${-QUIET} ${side} ${side}`} role="img" aria-label="Pairing code">
            <rect x={-QUIET} y={-QUIET} width={side} height={side} fill="#fff" />
            <path d={shown.path} fill="#000" />
          </svg>
          {options && options.length > 1 && (
            <select
              aria-label="Network"
              value={shown.label}
              onChange={(e) => {
                pairingNetwork.value = e.currentTarget.value;
              }}
            >
              {options.map((o) => (
                <option key={o.url} value={o.label}>
                  {o.label}
                </option>
              ))}
            </select>
          )}
          <p class="address">{new URL(shown.url).host}</p>
        </>
      )}
      {options?.length === 0 && <p class="note">No network address was found for phones to reach.</p>}
      {failure && <p class="note">{failure}</p>}
      {devices.length > 0 && (
        <ul class="devices">
          {devices.map((d) => (
            <li key={d.id}>
              <span>{d.name}</span>
              <span class="when">{d.connected ? "Open now" : `Paired ${pairedOn.format(new Date(d.paired))}`}</span>
              <button
                type="button"
                class="icon"
                aria-label={`Remove ${d.name}`}
                onClick={() => {
                  removeDevice(d.id).catch((err: unknown) => setFailure(reasonOf(err)));
                }}
              >
                <Trash />
              </button>
            </li>
          ))}
        </ul>
      )}
    </dialog>
  );
}
