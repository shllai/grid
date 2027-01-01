/**
 * Host instance color validation and palette-to-hex resolution for the desktop
 * shell. Mirrors `configs/host-colors.json` and `app/frontend/src/lib/host-colors.ts`
 * so `hosts.yaml` v2 `cache.<host_id>.instance_color` tokens (e.g. `blue-3`)
 * validate without runtime JSON imports and resolve to strict `#rrggbb` hex
 * values for titlebar strips, host squares, and welcome rows.
 */

const HOST_ACCENT_HEX = /^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$/;

const PALETTE_HEX_BY_TOKEN: Readonly<Record<string, string>> = {
  "red-1": "#fdc2a5",
  "red-2": "#fd8079",
  "red-3": "#da534f",
  "red-4": "#b02a2d",
  "orange-1": "#fec674",
  "orange-2": "#fa8927",
  "orange-3": "#ca6800",
  "orange-4": "#954d0c",
  "amber-1": "#e4d530",
  "amber-2": "#d5a21b",
  "amber-3": "#a87f09",
  "amber-4": "#7e5e02",
  "lime-1": "#90ec7e",
  "lime-2": "#9eb919",
  "lime-3": "#7c9206",
  "lime-4": "#5b6c00",
  "green-1": "#40f3b0",
  "green-2": "#47c86e",
  "green-3": "#03a14a",
  "green-4": "#107737",
  "teal-1": "#02f1d9",
  "teal-2": "#22c4b5",
  "teal-3": "#0e9b8f",
  "teal-4": "#04736a",
  "cyan-1": "#0fecff",
  "cyan-2": "#23bedc",
  "cyan-3": "#0f96ae",
  "cyan-4": "#056f82",
  "blue-1": "#92ddfe",
  "blue-2": "#61b0fe",
  "blue-3": "#1289e7",
  "blue-4": "#0765ae",
  "violet-1": "#bcd1fe",
  "violet-2": "#98a2fd",
  "violet-3": "#7177ea",
  "violet-4": "#5152c1",
  "purple-1": "#dfc3ff",
  "purple-2": "#c38efc",
  "purple-3": "#9e66d7",
  "purple-4": "#7a41af",
  "magenta-1": "#feb6eb",
  "magenta-2": "#ea7dd5",
  "magenta-3": "#c158ae",
  "magenta-4": "#9a3289",
  "rose-1": "#ffbcc9",
  "rose-2": "#fc7a9d",
  "rose-3": "#d55078",
  "rose-4": "#ac2856",
  "slate-1": "#c7d2de",
  "slate-2": "#a2acb7",
  "slate-3": "#7d8792",
  "slate-4": "#5b646f",
};

const HUE_DEFAULT_STEP = 3;

const HEX_TO_PALETTE_TOKEN: ReadonlyMap<string, string> = new Map(
  Object.entries(PALETTE_HEX_BY_TOKEN).map(([token, hex]) => [hex.toLowerCase(), token]),
);

/** True when `value` is a strict `#RGB`/`#RRGGBB`/`#RRGGBBAA` hex color. */
export function isHostAccentHex(value: string): boolean {
  return HOST_ACCENT_HEX.test(value);
}

/**
 * True when `value` is a valid host `instance_color`: a palette token
 * (`blue-3`, bare hue `blue`) or a strict hex color (`#1289e7`).
 */
export function isValidInstanceColor(value: string): boolean {
  const trimmed = value.trim();
  if (trimmed === "") return false;
  if (HOST_ACCENT_HEX.test(trimmed)) return true;
  const lower = trimmed.toLowerCase();
  if (Object.hasOwn(PALETTE_HEX_BY_TOKEN, lower)) return true;
  return Object.hasOwn(PALETTE_HEX_BY_TOKEN, `${lower}-${HUE_DEFAULT_STEP}`);
}

/**
 * Resolve an `instance_color` value (palette token like `blue-3`, bare hue
 * like `blue`, or `#RGB`/`#RRGGBB`/`#RRGGBBAA` hex) to a strict `#…` hex
 * string suitable for strip/chrome painting. Returns `undefined` when invalid
 * or empty.
 */
export function resolveInstanceColorToHex(value: string | undefined): string | undefined {
  if (value === undefined) return undefined;
  const trimmed = value.trim();
  if (trimmed === "") return undefined;
  if (HOST_ACCENT_HEX.test(trimmed)) return trimmed;
  const lower = trimmed.toLowerCase();
  if (Object.hasOwn(PALETTE_HEX_BY_TOKEN, lower)) {
    return PALETTE_HEX_BY_TOKEN[lower];
  }
  const withDefaultStep = `${lower}-${HUE_DEFAULT_STEP}`;
  if (Object.hasOwn(PALETTE_HEX_BY_TOKEN, withDefaultStep)) {
    return PALETTE_HEX_BY_TOKEN[withDefaultStep];
  }
  return undefined;
}

/**
 * Normalize an incoming color value for storage in `hosts.yaml` `cache`:
 * preserves canonical palette tokens (`blue-3`), maps matching palette hex
 * values back to their token, and retains custom strict hex strings.
 */
export function normalizeInstanceColor(value: string | undefined): string | undefined {
  if (value === undefined) return undefined;
  const trimmed = value.trim();
  if (trimmed === "") return undefined;
  const lower = trimmed.toLowerCase();
  if (Object.hasOwn(PALETTE_HEX_BY_TOKEN, lower)) return lower;
  if (Object.hasOwn(PALETTE_HEX_BY_TOKEN, `${lower}-${HUE_DEFAULT_STEP}`)) {
    return `${lower}-${HUE_DEFAULT_STEP}`;
  }
  if (HOST_ACCENT_HEX.test(trimmed)) {
    const expanded =
      lower.length === 4
        ? `#${lower[1]}${lower[1]}${lower[2]}${lower[2]}${lower[3]}${lower[3]}`
        : lower.slice(0, 7);
    return HEX_TO_PALETTE_TOKEN.get(expanded) ?? trimmed;
  }
  return undefined;
}
