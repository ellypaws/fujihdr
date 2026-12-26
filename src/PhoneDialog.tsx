import { useEffect, useRef, useState } from "preact/hooks";
import { Check, Copy, RefreshCw, Smartphone, Trash, X } from "lucide-preact";
import {
  ApiError,
  canQuit,
  sharingSettings,
  devicesChanged,
  insecure,
  listDevices,
  networkChanged,
  pair,
  pairingNetwork,
  publicAddress,
  removeDevice,
  setFunnel,
  setShareAccess,
} from "./state.ts";
import type { Device, FunnelStatus, Pairing, PairingLinks } from "./types.ts";
import "./PhoneDialog.css";

const QUIET = 4;
const RENEW_EARLY_MS = 10_000;
const pairedOn = new Intl.DateTimeFormat(undefined, { dateStyle: "medium" });

const directions: Record<Pairing["kind"], string> = {
  lan: "Scan on a device connected to the same home network.",
  tailnet: "Scan on a device connected to your tailnet.",
  funnel: "Send the link to the device you want to pair. Public DNS can take up to 10 minutes.",
  proxy: "Send the link to the device you want to pair.",
};

const funnelText = (status: FunnelStatus): string => {
  switch (status.state) {
    case "unavailable":
    case "error":
      return status.error;
    case "starting":
      return "Starting Tailscale Funnel…";
    case "stopping":
      return "Stopping public sharing…";
    case "on":
      return "Public sharing is on. Visitors need a pairing link.";
    case "off":
      return "Publish FujiHDR over the internet with Tailscale Funnel. Anyone you pair can use the shared library.";
  }
};

const reasonOf = (error: unknown): string => (error instanceof ApiError ? error.message : "The server did not answer.");

export function PhoneButton() {
  const [open, setOpen] = useState(false);
  const direct = insecure.value;
  const title = "Share FujiHDR";
  return (
    <>
      <button type="button" class="icon" title={title} aria-label={title} onClick={() => setOpen(true)}>
        <Smartphone />
      </button>
      {open && <PhoneDialog direct={direct} title={title} onClose={() => setOpen(false)} onSettings={canQuit.value ? () => { setOpen(false); sharingSettings.value = true; } : undefined} />}
    </>
  );
}

export function PhoneDialog({ direct, title, onClose, onSettings }: { direct: boolean; title: string; onClose: () => void; onSettings?: (() => void) | undefined }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const link = useRef<HTMLInputElement>(null);
  const [pairing, setPairing] = useState<PairingLinks | null>(null);
  const [devices, setDevices] = useState<Device[]>([]);
  const [failure, setFailure] = useState<string | null>(null);
  const [copyFailure, setCopyFailure] = useState<string | null>(null);
  const [copied, setCopied] = useState<string | null>(null);
  const [draftAddress, setDraftAddress] = useState(publicAddress.value);
  const [sharingChange, setSharingChange] = useState<"start" | "stop" | null>(null);
  const [accessPending, setAccessPending] = useState<string | null>(null);
  const changed = direct ? 0 : devicesChanged.value;
  const networkRevision = networkChanged.value;
  const address = direct ? "" : publicAddress.value;

  useEffect(() => {
    dialog.current?.showModal();
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const issue = async (): Promise<void> => {
      try {
        const next = await pair(controller.signal, address);
        if (controller.signal.aborted) return;
        setPairing(next);
        setAccessPending(null);
        setFailure(null);
        if (next.expires) {
          const renew = new Date(next.expires).getTime() - Date.now() - RENEW_EARLY_MS;
          timer = setTimeout(() => void issue(), Math.max(renew, RENEW_EARLY_MS));
        }
      } catch (error) {
        if (!controller.signal.aborted) {
          setAccessPending(null);
          setFailure(reasonOf(error));
        }
      }
    };
    void issue();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [changed, networkRevision, address]);

  useEffect(() => {
    if (direct) return;
    const controller = new AbortController();
    listDevices(controller.signal).then(
      (next) => {
        if (!controller.signal.aborted) setDevices(next);
      },
      (error: unknown) => {
        if (!controller.signal.aborted) setFailure(reasonOf(error));
      },
    );
    return () => controller.abort();
  }, [changed, direct]);

  const options = pairing?.options.filter((option) => sharingChange !== "stop" || option.kind !== "funnel");
  const shown = options?.find((option) => option.id === pairingNetwork.value) ?? options?.[0];
  const side = shown ? shown.size + QUIET * 2 : 0;
  const funnel = direct ? null : pairing?.funnel;
  const canStart = funnel?.state === "off" || funnel?.state === "error";
  const canStop = funnel?.state === "starting" || funnel?.state === "on";

  const changeFunnel = async (enable: boolean): Promise<void> => {
    setSharingChange(enable ? "start" : "stop");
    try {
      await setFunnel(enable);
      if (enable) {
        pairingNetwork.value = "funnel";
      } else {
        setPairing((current) =>
          current && {
            ...current,
            funnel: { state: "stopping" },
            options: current.options.filter((option) => option.kind !== "funnel"),
          },
        );
      }
      networkChanged.value++;
    } catch (error) {
      setFailure(reasonOf(error));
    } finally {
      setSharingChange(null);
    }
  };

  const changeAccess = async (option: Pairing, open: boolean): Promise<void> => {
    setAccessPending(option.id);
    setCopyFailure(null);
    try {
      await setShareAccess(option.id, option.address, open);
      networkChanged.value++;
    } catch (error) {
      setAccessPending(null);
      setFailure(reasonOf(error));
    }
  };

  const copyLink = async (url: string): Promise<void> => {
    try {
      if (!navigator.clipboard) throw new Error("Clipboard is unavailable");
      await navigator.clipboard.writeText(url);
      setCopied(url);
      setCopyFailure(null);
    } catch {
      link.current?.focus();
      link.current?.select();
      setCopyFailure(url);
    }
  };

  return (
    <dialog
      ref={dialog}
      class="sheet phone-sheet"
      aria-labelledby="phone-title"
      onClose={onClose}
      onClick={(event) => event.target === event.currentTarget && dialog.current?.close()}
    >
      <header>
        <h2 id="phone-title">{title}</h2>
        <div class="phone-actions">
          <button
            type="button"
            class="icon"
            aria-label="Refresh networks"
            title="Refresh networks"
            onClick={() => networkChanged.value++}
          >
            <RefreshCw />
          </button>
          <button type="button" class="icon" aria-label="Close" onClick={() => dialog.current?.close()}>
            <X />
          </button>
        </div>
      </header>
      {shown && (
        <>
          {options && options.length > 1 ? (
            <label class="phone-network">
              Share over
              <select
                value={shown.id}
                onChange={(event) => {
                  pairingNetwork.value = event.currentTarget.value;
                }}
              >
                {options.map((option) => (
                  <option key={option.id} value={option.id}>
                    {option.open && !direct ? option.label + " with open access" : option.label}
                  </option>
                ))}
              </select>
            </label>
          ) : (
            <h3 class="phone-network-name">{shown.label}</h3>
          )}
          {shown.canOpen && (
            <fieldset class="phone-access" disabled={accessPending !== null}>
              <legend>Access</legend>
              <label>
                <input
                  type="radio"
                  name="share-access"
                  checked={!shown.open}
                  onChange={() => void changeAccess(shown, false)}
                />
                Require pairing
              </label>
              <label>
                <input
                  type="radio"
                  name="share-access"
                  checked={shown.open}
                  onChange={() => void changeAccess(shown, true)}
                />
                Open without pairing
              </label>
            </fieldset>
          )}
          <p class="note phone-direction" role="status">
            {accessPending === shown.id
              ? "Updating access…"
              : shown.open
                ? direct
                  ? "Anyone who can reach this link has full access to FujiHDR."
                  : "Anyone who can reach this address can open the library. Choose Require pairing to close the link."
                : directions[shown.kind]}
          </p>
          <svg class="qr phone-qr" viewBox={`${-QUIET} ${-QUIET} ${side} ${side}`} role="img" aria-label={shown.open ? "Sharing QR code" : "Pairing QR code"}>
            <rect x={-QUIET} y={-QUIET} width={side} height={side} fill="#fff" />
            <path d={shown.path} fill="#000" />
          </svg>
          <div class="phone-link">
            <input
              ref={link}
              class="path-input"
              type="text"
              aria-label={shown.open ? "Sharing link" : "Pairing link"}
              readonly
              disabled={accessPending === shown.id}
              value={shown.url}
              onFocus={(event) => event.currentTarget.select()}
            />
            <button type="button" class="text" disabled={accessPending === shown.id} onClick={() => void copyLink(shown.url)}>
              {copied === shown.url ? <Check /> : <Copy />}
              {copied === shown.url ? "Copied" : "Copy link"}
            </button>
          </div>
          {copyFailure === shown.url && <p class="note" role="status">Copy the selected link from the field.</p>}
        </>
      )}
      {pairing && options?.length === 0 && (
        <p class="note">
          Choose a network on the computer to connect a phone.{" "}
          {onSettings && <button class="text" type="button" onClick={onSettings}>Open sharing settings</button>}
        </p>
      )}
      {!pairing && !failure && <p class="note" role="status">Finding networks…</p>}
      {failure && <p class="note" role="alert">{failure}</p>}
      {funnel && (
        <details class="phone-sharing" open={canStop || funnel.state === "stopping"}>
          <summary>Share over the internet</summary>
          <p class="note" role="status">{funnelText(funnel)}</p>
          {canStart && (
            <button type="button" class="text" disabled={sharingChange !== null} onClick={() => void changeFunnel(true)}>
              Start public sharing
            </button>
          )}
          {canStop && (
            <button type="button" class="text" disabled={sharingChange !== null} onClick={() => void changeFunnel(false)}>
              {funnel.state === "starting" ? "Cancel setup" : "Stop public sharing"}
            </button>
          )}
          {(funnel.state === "error" || funnel.state === "unavailable") && pairing?.canUseProxy && (
            <p class="note">
              <a href="https://tailscale.com/docs/features/tailscale-funnel#get-started-with-funnel" target="_blank" rel="noreferrer">
                Tailscale Funnel setup
              </a>
            </p>
          )}
          {pairing?.canUseProxy && (
            <details class="phone-proxy">
              <summary>{pairing.proxyError ? "Check the custom public address" : "Use a custom public address"}</summary>
              <form
                class="phone-link"
                onSubmit={(event) => {
                  event.preventDefault();
                  const next = draftAddress.trim();
                  publicAddress.value = next;
                  if (next !== "") pairingNetwork.value = "proxy";
                  networkChanged.value++;
                }}
              >
                <input
                  class="path-input"
                  type="url"
                  aria-label="Public HTTPS address"
                  placeholder="https://your-public-address"
                  autocomplete="off"
                  spellcheck={false}
                  value={draftAddress}
                  onInput={(event) => setDraftAddress(event.currentTarget.value)}
                />
                <button type="submit" class="text">Apply</button>
              </form>
              {pairing.proxyError && <p class="note" role="alert">{pairing.proxyError}</p>}
            </details>
          )}
        </details>
      )}
      {!direct && devices.length > 0 && (
        <ul class="devices" aria-label="Paired devices">
          {devices.map((device) => (
            <li key={device.id}>
              <span>{device.name}</span>
              <span class="when">
                {device.connected ? "Open now" : `Paired ${pairedOn.format(new Date(device.paired))}`}
              </span>
              <button
                type="button"
                class="icon"
                aria-label={`Remove ${device.name}`}
                onClick={() => removeDevice(device.id).catch((error: unknown) => setFailure(reasonOf(error)))}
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
