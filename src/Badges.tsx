import type { Shot } from "./types.ts";

/** The letters the camera's own display uses for each film simulation. */
const FILM_CODES: Record<string, string> = {
  Provia: "STD",
  Velvia: "V",
  Astia: "S",
  "Classic Chrome": "CC",
  "Pro Neg. Hi": "NH",
  "Pro Neg. Std": "NS",
  "Classic Neg.": "NC",
  "Nostalgic Neg.": "NN",
  Eterna: "E",
  "Bleach Bypass": "EB",
  "Reala Ace": "RA",
};

/** A film cartridge with the simulation's letters cut out of it, as the camera draws it. */
function FilmBadge({ name }: { name: string }) {
  const code = FILM_CODES[name];
  if (!code) return <span class="tag">{name}</span>;
  return (
    <svg class="badge" viewBox="0 0 30 22" role="img" aria-label={`Film simulation ${name}`}>
      <path
        fill-rule="evenodd"
        d="M0 3h4V1h7v2h17v12h-3v6H0zM20 5.4h1.7v1.7H20zM22.7 5.4h1.7v1.7h-1.7zM25.4 5.4h1.7v1.7h-1.7zM20 17h1.7v1.7H20zM22.7 17h1.7v1.7h-1.7z"
      />
      <text
        class="cut"
        x="9.5"
        y="18"
        text-anchor="middle"
        font-size={code.length > 1 ? 11 : 16}
        textLength={code.length > 1 ? 15 : undefined}
        lengthAdjust="spacingAndGlyphs"
      >
        {code}
      </text>
    </svg>
  );
}

/** A heading over an inverted box holding its value, the way the camera shows dynamic range. */
function RangeBadge({ heading, value, label }: { heading: string; value: string; label: string }) {
  return (
    <svg class="badge" viewBox="0 0 30 22" role="img" aria-label={label}>
      <text x="15" y="7.5" text-anchor="middle" font-size="9" textLength="27" lengthAdjust="spacingAndGlyphs">
        {heading}
      </text>
      <rect y="9.5" width="30" height="12.5" />
      <text
        class="cut"
        x="15"
        y="19.6"
        text-anchor="middle"
        font-size="11"
        textLength={value.length > 3 ? 26 : 22}
        lengthAdjust="spacingAndGlyphs"
      >
        {value}
      </text>
    </svg>
  );
}

export function ShotBadges({ shot }: { shot: Shot }) {
  return (
    <>
      {shot.film && <FilmBadge name={shot.film} />}
      {shot.hdr ? (
        shot.hdrLevel ? (
          <RangeBadge heading="HDR" value={shot.hdrLevel} label={`HDR drive mode ${shot.hdrLevel}`} />
        ) : (
          <span class="tag">HDR</span>
        )
      ) : (
        shot.dynamicRange > 0 && (
          <RangeBadge heading="DR" value={String(shot.dynamicRange)} label={`Dynamic range ${shot.dynamicRange}%`} />
        )
      )}
    </>
  );
}
