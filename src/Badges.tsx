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

/** Up to one decimal, without a trailing ".0". */
const short = (n: number): string => String(Number(n.toFixed(1)));

/** Whole seconds and fractions the way the camera counts them: 1/500, 1/8, 0.8", 2". */
function shutterText(seconds: number): string {
  const per = 1 / seconds;
  return per >= 2 ? `1/${Math.round(per)}` : `${short(seconds)}"`;
}

const THIRDS = ["", "⅓", "⅔"];

/** Compensation rounded to the camera's third-stop steps, as +1⅔. */
function biasText(stops: number): string {
  const thirds = Math.round(Math.abs(stops) * 3);
  const whole = Math.floor(thirds / 3);
  const part = THIRDS[thirds % 3];
  return `${stops > 0 ? "+" : "−"}${whole > 0 || !part ? whole : ""}${part}`;
}

/** The lens as maker and model, with Sigma's release year dropped and f-numbers written ƒ1.8. */
function lensName(make: string, model: string): string {
  let name = model;
  if (/^sigma$/i.test(make)) name = name.replace(/\s+0\d\d$/, "");
  name = name.replace(/\b(\d{2,3})\/(\d+(?:\.\d+)?)\b/, "$1mm ƒ$2").replace(/(?<=[\dm\s])F(?=\d)/g, "ƒ");
  const maker = /^fujifilm$/i.test(make) || name.toLowerCase().startsWith(make.toLowerCase()) ? "" : make;
  // Makers that record their name in capitals, such as VILTROX, read as words.
  const shown = maker.length > 4 && maker === maker.toUpperCase() ? maker[0] + maker.slice(1).toLowerCase() : maker;
  return shown ? `${shown} ${name}` : name;
}

/** The camera's exposure compensation mark: a plus over a minus, split by the diagonal. */
function BiasMark() {
  return (
    <svg viewBox="0 0 14 14" aria-hidden="true">
      <path fill-rule="evenodd" d="M0 0h14v14H0zM1 1h11L1 12zM8 10h4v1H8z" />
      <path d="M2 4h5v1H2zM4 2h1v5H4z" />
    </svg>
  );
}

/** Exposure and lens, with the small labels the camera's playback screen puts before each value. */
export function ShotReadout({ shot }: { shot: Shot }) {
  const lens = shot.lensModel && lensName(shot.lensMake, shot.lensModel);
  const bias = Math.round(shot.exposureBias * 3) !== 0;
  return (
    <>
      {shot.focalLength > 0 && (
        <span class="reading" role="img" aria-label={`Focal length ${short(shot.focalLength)} mm`}>
          {short(shot.focalLength)}mm
        </span>
      )}
      {shot.shutter > 0 && (
        <span class="reading" role="img" aria-label={`Shutter speed ${shutterText(shot.shutter)} s`}>
          <small>S.S.</small>
          {shutterText(shot.shutter)}
        </span>
      )}
      {shot.aperture > 0 && (
        <span class="reading" role="img" aria-label={`Aperture f/${short(shot.aperture)}`}>
          <small>F</small>
          {short(shot.aperture)}
        </span>
      )}
      {shot.iso > 0 && (
        <span class="reading" role="img" aria-label={`ISO ${shot.iso}`}>
          <small>ISO</small>
          {shot.iso}
        </span>
      )}
      {bias && (
        <span class="reading" role="img" aria-label={`Exposure compensation ${biasText(shot.exposureBias)} stops`}>
          <BiasMark />
          {biasText(shot.exposureBias)}
        </span>
      )}
      {lens && <span class="lens">{lens}</span>}
    </>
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
