import { useEffect, useRef, useState } from "preact/hooks";
import L from "leaflet";
import "leaflet/dist/leaflet.css";
import { ArrowLeft, Check, MapPin, Pencil, Plus, X } from "lucide-preact";
import { formatDay } from "./albums.ts";
import { ApiError, geotags, ownPlace, placeOf, removePlace, savePlace, setPlace } from "./state.ts";
import { NO_PLACE, type Place, type PlaceScope } from "./types.ts";

type Point = { lat: number; lon: number };

const reason = (err: unknown): string => (err instanceof ApiError ? err.message : "The server did not answer.");

const written = (at: Point): string => `${at.lat.toFixed(5)}, ${at.lon.toFixed(5)}`;

/** Reads a latitude and a longitude out of typed or pasted text, such as a map link. */
const parsePoint = (text: string): Point | null => {
  const found = /(-?\d{1,2}(?:\.\d+)?)\s*[,\s]\s*(-?\d{1,3}(?:\.\d+)?)/.exec(text);
  if (!found) return null;
  const [lat, lon] = [Number(found[1]), Number(found[2])];
  return Math.abs(lat) <= 90 && Math.abs(lon) <= 180 ? { lat, lon } : null;
};

/**
 * OpenStreetMap serves tiles only to requests that say which page they come from. The app is
 * reached by a bare address on the computer and on the home network, which tells nothing. A
 * name, such as the computer's on a tailnet, would identify it, so then no tiles are loaded.
 */
const TILES_ALLOWED = location.hostname === "localhost" || /^[\d.]+$|:/.test(location.hostname);

type MapProps = {
  at: Point | null;
  /** Where the map opens when there is no point yet. */
  near: Point | null;
  onPick: (at: Point) => void;
};

/** A map that marks one point and reports the point clicked. Its tiles are loaded from OpenStreetMap. */
function PlaceMap({ at, near, onPick }: MapProps) {
  const box = useRef<HTMLDivElement>(null);
  const map = useRef<L.Map>(undefined);
  const pin = useRef<L.CircleMarker>(undefined);
  const pick = useRef(onPick);
  pick.current = onPick;

  useEffect(() => {
    if (!box.current) return;
    const m = L.map(box.current);
    const centre = at ?? near;
    m.setView(centre ? [centre.lat, centre.lon] : [20, 0], at ? 15 : centre ? 10 : 2);
    if (TILES_ALLOWED) {
      L.tileLayer("https://tile.openstreetmap.org/{z}/{x}/{y}.png", {
        maxZoom: 19,
        referrerPolicy: "origin",
        attribution: '&copy; <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a> contributors',
      }).addTo(m);
    }
    m.on("click", (e) => {
      const { lat, lng } = e.latlng.wrap();
      pick.current({ lat, lon: lng });
    });
    map.current = m;
    return () => {
      m.remove();
      map.current = undefined;
      pin.current = undefined;
    };
  }, []);

  useEffect(() => {
    const m = map.current;
    if (!m) return;
    if (!at) {
      pin.current?.remove();
      pin.current = undefined;
      return;
    }
    const spot: L.LatLngTuple = [at.lat, at.lon];
    if (pin.current) pin.current.setLatLng(spot);
    else {
      pin.current = L.circleMarker(spot, {
        radius: 8,
        weight: 3,
        color: "#fff",
        fillColor: "#1b1b1b",
        fillOpacity: 1,
        interactive: false,
      }).addTo(m);
    }
    // A point typed in may lie off the part of the map on screen.
    if (!m.getBounds().contains(spot)) m.setView(spot, Math.max(m.getZoom(), 13));
  }, [at?.lat, at?.lon]);

  return <div class="map" ref={box} />;
}

type EditorProps = {
  /** The place being changed, or null for a new one. */
  place: Place | null;
  near: Point | null;
  onBack: () => void;
  onSaved: (place: Place, isNew: boolean) => void;
};

function Editor({ place, near, onBack, onSaved }: EditorProps) {
  const [name, setName] = useState(place?.name ?? "");
  const [at, setAt] = useState<Point | null>(place ? { lat: place.lat, lon: place.lon } : null);
  /** The position as typed, until the map is clicked. */
  const [typed, setTyped] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);

  const run = (action: Promise<void>): void => {
    setBusy(true);
    setFailure(null);
    action.catch((err: unknown) => {
      setBusy(false);
      setFailure(reason(err));
    });
  };

  const save = (): void => {
    if (!at || name.trim() === "") return;
    run(savePlace({ id: place?.id, name: name.trim(), ...at }).then((saved) => onSaved(saved, place === null)));
  };

  return (
    <form
      class="place-editor"
      onSubmit={(e) => {
        e.preventDefault();
        save();
      }}
    >
      <label class="field">
        <span>Name</span>
        <input type="text" autofocus={place === null} value={name} onInput={(e) => setName(e.currentTarget.value)} />
      </label>
      <PlaceMap
        at={at}
        near={near}
        onPick={(point) => {
          setAt(point);
          setTyped(null);
        }}
      />
      <label class="field">
        <span>Position</span>
        <input
          type="text"
          spellcheck={false}
          autocomplete="off"
          value={typed ?? (at ? written(at) : "")}
          onInput={(e) => {
            setTyped(e.currentTarget.value);
            const point = parsePoint(e.currentTarget.value);
            if (point) setAt(point);
          }}
        />
      </label>
      {failure && (
        <p class="note" role="alert">
          {failure}
        </p>
      )}
      <footer>
        {place && (
          <button type="button" class="text" disabled={busy} onClick={() => run(removePlace(place.id).then(onBack))}>
            Delete
          </button>
        )}
        <span class="spacer" />
        <button type="button" class="text" onClick={onBack}>
          <ArrowLeft /> Places
        </button>
        <button type="submit" class="text" disabled={busy || !at || name.trim() === ""}>
          Save
        </button>
      </footer>
    </form>
  );
}

const titleOf = (scope: PlaceScope): string =>
  scope.kind === "default"
    ? "Default place"
    : scope.kind === "day"
      ? `Place on ${formatDay(scope.day)}`
      : `Place of ${scope.asset.name}`;

function PlaceDialog({ scope, onClose }: { scope: PlaceScope; onClose: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  /** The place in the editor, null for a new one, or undefined while the list is shown. */
  const [editing, setEditing] = useState<Place | null | undefined>(undefined);
  const [failure, setFailure] = useState<string | null>(null);
  const { places } = geotags.value;
  // The library has no place above it, so holding none is its "No location".
  const own = ownPlace(scope) || (scope.kind === "default" ? NO_PLACE : "");
  const current = placeOf(scope);

  useEffect(() => {
    dialog.current?.showModal();
  }, []);

  const choose = (place: string): void => {
    setPlace(scope, place).then(
      () => dialog.current?.close(),
      (err: unknown) => setFailure(reason(err)),
    );
  };

  const above: PlaceScope | null =
    scope.kind === "photo" ? { kind: "day", day: scope.asset.day } : scope.kind === "day" ? { kind: "default" } : null;

  const choice = (value: string, label: string, detail?: string) => (
    <button type="button" class="choice" role="radio" aria-checked={own === value} onClick={() => choose(value)}>
      <Check />
      <span>{label}</span>
      {detail && <span class="detail">{detail}</span>}
    </button>
  );

  return (
    <dialog
      ref={dialog}
      class="sheet places"
      aria-label={titleOf(scope)}
      onClose={onClose}
      onClick={(e) => e.target === e.currentTarget && dialog.current?.close()}
    >
      <header>
        <h2>{editing === undefined ? titleOf(scope) : editing ? editing.name : "New place"}</h2>
        <button type="button" class="icon" aria-label="Close" onClick={() => dialog.current?.close()}>
          <X />
        </button>
      </header>
      {editing === undefined ? (
        <>
          <ul class="choices" role="radiogroup" aria-label="Place">
            {above && (
              <li>
                {choice(
                  "",
                  above.kind === "day" ? "Same as the day" : "Default place",
                  placeOf(above)?.name ?? "No location",
                )}
              </li>
            )}
            {places.map((place) => (
              <li key={place.id}>
                {choice(place.id, place.name)}
                <button type="button" class="icon" aria-label={`Edit ${place.name}`} onClick={() => setEditing(place)}>
                  <Pencil />
                </button>
              </li>
            ))}
            <li>{choice(NO_PLACE, "No location")}</li>
          </ul>
          {failure && (
            <p class="note" role="alert">
              {failure}
            </p>
          )}
          <footer>
            <button type="button" class="text" onClick={() => setEditing(null)}>
              <Plus /> New place
            </button>
          </footer>
        </>
      ) : (
        <Editor
          key={editing?.id ?? "new"}
          place={editing}
          near={current ?? places.at(-1) ?? null}
          onBack={() => setEditing(undefined)}
          onSaved={(saved, isNew) => {
            // A place made here is the one wanted here.
            if (isNew) choose(saved.id);
            else setEditing(undefined);
          }}
        />
      )}
    </dialog>
  );
}

type ButtonProps = {
  scope: PlaceScope;
  /** Shows the place's name beside the icon. */
  named?: boolean;
};

export function PlaceButton({ scope, named = false }: ButtonProps) {
  const [open, setOpen] = useState(false);
  const place = placeOf(scope);
  const what = scope.kind === "default" ? "Default place" : "Place";
  const label = `${what}: ${place?.name ?? "none"}`;
  return (
    <>
      <button
        type="button"
        class={named ? "text place-button" : "icon"}
        aria-label={label}
        title={named ? undefined : label}
        onClick={() => setOpen(true)}
      >
        <MapPin />
        {named && <span>{place?.name ?? "No location"}</span>}
      </button>
      {open && <PlaceDialog scope={scope} onClose={() => setOpen(false)} />}
    </>
  );
}
