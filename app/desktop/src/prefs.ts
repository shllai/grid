/**
 * Desktop-app preferences store: `<userData>/prefs.json` (schema version 1) —
 * settings that belong to the desktop APP rather than to any one host: they
 * cannot live in localStorage (every host is a separate origin inside the
 * shell, so a choice made on one host would vanish on switching) nor in a
 * host's config.yaml (the app is not a property of any host).
 *
 * The SPA mirrors the titlebar strip's effect, motion and glint sets in
 * lib/shell-strip.ts. The View menu and the page's `view.change` own `view.zoomLevel`.
 *
 * Deliberately electron-free — the data directory is a parameter (main.ts
 * passes `app.getPath('userData')`), the `windows.ts` discipline: tmp-file-
 * then-rename writes (atomic on POSIX), and a missing, corrupt, or
 * wrong-shape file recovers as the defaults; an unknown value for one key
 * falls back to that key's default without discarding the others.
 */

import {
  closeSync,
  constants,
  mkdirSync,
  openSync,
  readFileSync,
  renameSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";
import { isValidInstanceColor } from "./host-colors";
import { isValidHostId, normalizeStrictOrigin } from "./hosts-yaml";
import { isLoopbackOrigin } from "./recover";

export const STRIP_EFFECTS = ["glow", "livery", "halftone", "hex", "scan", "edge", "harlequin", "rays", "flat"] as const;
export type StripEffect = (typeof STRIP_EFFECTS)[number];

export const STRIP_MOTIONS = ["cut", "fade", "slide", "flash", "wipe"] as const;
export type StripMotion = (typeof STRIP_MOTIONS)[number];

/** A motion this store may hold: the five above plus the retired `sweep`,
 *  which older host SPAs still write; it stays stored and broadcast raw so
 *  those SPAs keep rendering it, and normalizes to slide + glint on the next
 *  `strip.motion`/`strip.glint` write (setPref). */
export type StoredStripMotion = StripMotion | "sweep";

export const SESSIONS_SCOPES = ["all", "current"] as const;
export type SessionsScope = (typeof SESSIONS_SCOPES)[number];

export const STATUS_BADGE_STYLES = ["hex", "matrix4", "matrix3"] as const;
export type StatusBadgeStyle = (typeof STATUS_BADGE_STYLES)[number];

interface ViewerValues {
  terminalFontSize: number | null;
  sidebarOpen: boolean;
  sidebarWidth: number;
  shellNotifications: boolean;
  quakeOpacity: number;
  sidebarSectionBoards: boolean;
  sidebarSectionServer: boolean;
  sidebarSectionPane: boolean;
  sidebarSectionHost: boolean;
  panelBoardsOpen: boolean;
  panelServerOpen: boolean;
  panelWindowOpen: boolean;
  panelHostOpen: boolean;
  panelBoardsHeight: number;
  panelServerHeight: number;
  panelWindowHeight: number;
  panelHostHeight: number;
  sessionsScope: SessionsScope;
  theme: string;
  themeDark: string;
  themeLight: string;
  statusBadgeStyle: StatusBadgeStyle;
  easterEggs: boolean;
}

/** An absent key is seedable. An explicit null font is a saved reset. */
type ViewerPrefs = Partial<ViewerValues>;
type ViewerKey = keyof ViewerValues;

/** Retired desktop-only SSH tunnel record surfaced so former SSH users can add its HTTPS address. */
export interface RetiredSshHostNotice {
  name: string;
  target: string;
  suggestedUrl?: string;
}

/** Local loopback host viewer state (never written to shared `hosts.yaml`). */
export interface LocalHostPrefsEntry {
  /** Durable verified `host_<12>` when probed from `/api/health`. */
  hostId?: string;
  /** Canonical loopback origin (`http://localhost:6133`, `http://127.0.0.1:<port>`, etc.). */
  url: string;
  /** Cached display name from local `/api/health` (disposable). */
  name?: string;
  /** Cached `instance_color` (palette token or hex) from local `/api/health` (disposable). */
  instanceColor?: string;
  /** Advertised canonical HTTPS origin from local `/api/health` (used to deduplicate `hosts.yaml`). */
  canonicalUrl?: string;
}

/**
 * Per-viewer host choices stored in `<userData>/prefs.json` (retiring Electron's
 * duplicate `hosts.json` registry). Keyed by durable `host_<12>` when verified,
 * or deterministic `unverified:<url>` / `local:<url>` before verification.
 */
export interface HostsViewerPrefs {
  activeKey: string | null;
  order: string[];
  lastPaths: Record<string, string>;
  localHosts: LocalHostPrefsEntry[];
  migratedFromHostsJson?: boolean;
  retiredSshHosts?: RetiredSshHostNotice[];
  unverifiedLabels?: Record<string, string>;
}

export interface ShellPrefs {
  strip: { effect: StripEffect; motion: StoredStripMotion; glint: boolean };
  view: { zoomLevel: number };
  ui: { bundledUi: boolean };
  localDaemon: { autoStart: boolean };
  viewer: ViewerPrefs;
  /** Additive viewer-only host choices (active host, sidebar order, lastPaths, local host state). */
  hosts?: HostsViewerPrefs;
}

export function defaultHostsViewerPrefs(): HostsViewerPrefs {
  return {
    activeKey: null,
    order: [],
    lastPaths: {},
    localHosts: [],
  };
}

const FILE_NAME = "prefs.json";

export const DEFAULT_STRIP_EFFECT: StripEffect = "glow";
export const DEFAULT_STRIP_MOTION: StripMotion = "slide";
export const DEFAULT_STRIP_GLINT = true;
export const DEFAULT_ZOOM_LEVEL = 0;
export const DEFAULT_BUNDLED_UI = true;
export const DEFAULT_LOCAL_DAEMON_AUTO_START = true;
export const ZOOM_LEVEL_STEP = 0.5;
// The menu's half-level steps nearest Chromium's 0.25× and 5× limits.
export const ZOOM_LEVEL_MIN = -7.5;
export const ZOOM_LEVEL_MAX = 8.5;

export type ZoomStep = "in" | "out" | "reset";

const ZOOM_STEPS: readonly ZoomStep[] = ["in", "out", "reset"];

export function parseZoomStep(value: unknown): ZoomStep | null {
  return ZOOM_STEPS.find((step) => step === value) ?? null;
}

/** The `changeAppZoom` argument for a page-requested step: a level delta, or `"reset"`. */
export function zoomChangeFor(step: ZoomStep): number | "reset" {
  switch (step) {
    case "in":
      return ZOOM_LEVEL_STEP;
    case "out":
      return -ZOOM_LEVEL_STEP;
    case "reset":
      return "reset";
  }
}

export function clampZoomLevel(level: number): number {
  if (!Number.isFinite(level)) return DEFAULT_ZOOM_LEVEL;
  return Math.min(ZOOM_LEVEL_MAX, Math.max(ZOOM_LEVEL_MIN, level));
}

export function defaultPrefs(): ShellPrefs {
  return {
    strip: { effect: DEFAULT_STRIP_EFFECT, motion: DEFAULT_STRIP_MOTION, glint: DEFAULT_STRIP_GLINT },
    view: { zoomLevel: DEFAULT_ZOOM_LEVEL },
    ui: { bundledUi: DEFAULT_BUNDLED_UI },
    localDaemon: { autoStart: DEFAULT_LOCAL_DAEMON_AUTO_START },
    viewer: {},
  };
}

export function isStripEffect(value: unknown): value is StripEffect {
  return typeof value === "string" && STRIP_EFFECTS.some((e) => e === value);
}

export function isStripMotion(value: unknown): value is StripMotion {
  return typeof value === "string" && STRIP_MOTIONS.some((m) => m === value);
}

export function isStoredStripMotion(value: unknown): value is StoredStripMotion {
  return isStripMotion(value) || value === "sweep";
}

// Keep these viewer bounds aligned with app/frontend/src/lib/viewer-prefs.ts.
const FONT_BOUNDS = { min: 8, max: 24 };
const WIDTH_BOUNDS = { min: 160, max: 480 };
const QUAKE_OPACITY_BOUNDS = { min: 0.5, max: 1 };
const PANEL_HEIGHT_BOUNDS = { min: 48, max: 1200 };
const SERVER_PANEL_HEIGHT_BOUNDS = { min: 50, max: 1200 };
const THEME_ID_PATTERN = /^[a-z0-9-]{1,64}$/;

function isRecord(value: unknown): value is Record<string, unknown> {
  if (typeof value !== "object" || value === null) return false;
  const prototype: unknown = Object.getPrototypeOf(value);
  return prototype === Object.prototype || prototype === null;
}

function parseBoundedNumber(value: unknown, bounds: { min: number; max: number }): number | undefined {
  if (typeof value === "number" && Number.isFinite(value)) {
    return Math.min(bounds.max, Math.max(bounds.min, value));
  }
}

function parseRoundedBoundedNumber(value: unknown, bounds: { min: number; max: number }): number | undefined {
  const clamped = parseBoundedNumber(value, bounds);
  if (clamped !== undefined) return Math.round(clamped);
}

function parseBoolean(value: unknown): boolean | undefined {
  if (typeof value === "boolean") return value;
}

function parseSessionsScope(value: unknown): SessionsScope | undefined {
  if (typeof value === "string") return SESSIONS_SCOPES.find((s) => s === value);
}

function parseThemeId(value: unknown): string | undefined {
  if (typeof value === "string" && THEME_ID_PATTERN.test(value)) return value;
}

function parseStatusBadgeStyle(value: unknown): StatusBadgeStyle | undefined {
  if (typeof value === "string") return STATUS_BADGE_STYLES.find((s) => s === value);
}

const VIEWER_VALIDATORS: { [K in keyof ViewerValues]: (value: unknown) => ViewerValues[K] | undefined } = {
  terminalFontSize: (value) => value === null ? null : parseBoundedNumber(value, FONT_BOUNDS),
  sidebarOpen: parseBoolean,
  sidebarWidth: (value) => parseBoundedNumber(value, WIDTH_BOUNDS),
  shellNotifications: parseBoolean,
  quakeOpacity: (value) => parseBoundedNumber(value, QUAKE_OPACITY_BOUNDS),
  sidebarSectionBoards: parseBoolean,
  sidebarSectionServer: parseBoolean,
  sidebarSectionPane: parseBoolean,
  sidebarSectionHost: parseBoolean,
  panelBoardsOpen: parseBoolean,
  panelServerOpen: parseBoolean,
  panelWindowOpen: parseBoolean,
  panelHostOpen: parseBoolean,
  panelBoardsHeight: (value) => parseRoundedBoundedNumber(value, PANEL_HEIGHT_BOUNDS),
  panelServerHeight: (value) => parseRoundedBoundedNumber(value, SERVER_PANEL_HEIGHT_BOUNDS),
  panelWindowHeight: (value) => parseRoundedBoundedNumber(value, PANEL_HEIGHT_BOUNDS),
  panelHostHeight: (value) => parseRoundedBoundedNumber(value, PANEL_HEIGHT_BOUNDS),
  sessionsScope: parseSessionsScope,
  theme: parseThemeId,
  themeDark: parseThemeId,
  themeLight: parseThemeId,
  statusBadgeStyle: parseStatusBadgeStyle,
  easterEggs: parseBoolean,
};

function isViewerKey(key: string): key is ViewerKey {
  return Object.hasOwn(VIEWER_VALIDATORS, key);
}

function applyViewerValue<K extends ViewerKey>(viewer: ViewerPrefs, key: K, raw: unknown): boolean {
  const value = VIEWER_VALIDATORS[key](raw);
  if (value === undefined) return false;
  viewer[key] = value;
  return true;
}

function parseHostsViewerPrefs(value: unknown): HostsViewerPrefs | undefined {
  if (!isRecord(value)) return undefined;
  const out = defaultHostsViewerPrefs();

  if ("activeKey" in value && typeof value.activeKey === "string" && value.activeKey !== "") {
    out.activeKey = value.activeKey;
  }
  if ("order" in value && Array.isArray(value.order)) {
    const seen = new Set<string>();
    for (const item of value.order) {
      if (typeof item === "string" && item !== "" && !seen.has(item)) {
        seen.add(item);
        out.order.push(item);
      }
    }
  }
  if ("lastPaths" in value && isRecord(value.lastPaths)) {
    for (const [key, raw] of Object.entries(value.lastPaths)) {
      if (key !== "" && typeof raw === "string" && raw.startsWith("/") && !raw.startsWith("//")) {
        out.lastPaths[key] = raw;
      }
    }
  }
  if ("localHosts" in value && Array.isArray(value.localHosts)) {
    const seenUrls = new Set<string>();
    const seenIds = new Set<string>();
    for (const raw of value.localHosts) {
      if (!isRecord(raw) || typeof raw.url !== "string") continue;
      const norm = normalizeStrictOrigin(raw.url);
      if (!norm.ok || !isLoopbackOrigin(norm.origin)) continue;
      if (seenUrls.has(norm.origin)) continue;
      const entry: LocalHostPrefsEntry = { url: norm.origin };
      if (typeof raw.hostId === "string" && isValidHostId(raw.hostId) && !seenIds.has(raw.hostId)) {
        entry.hostId = raw.hostId;
        seenIds.add(raw.hostId);
      }
      if (typeof raw.name === "string" && raw.name.trim() !== "") {
        entry.name = raw.name.trim();
      }
      if (typeof raw.instanceColor === "string" && isValidInstanceColor(raw.instanceColor)) {
        entry.instanceColor = raw.instanceColor.trim();
      }
      if (typeof raw.canonicalUrl === "string" && raw.canonicalUrl.trim() !== "") {
        const canon = normalizeStrictOrigin(raw.canonicalUrl);
        if (canon.ok && !isLoopbackOrigin(canon.origin)) {
          entry.canonicalUrl = canon.origin;
        }
      }
      seenUrls.add(norm.origin);
      out.localHosts.push(entry);
    }
  }
  if ("migratedFromHostsJson" in value && value.migratedFromHostsJson === true) {
    out.migratedFromHostsJson = true;
  }
  if ("retiredSshHosts" in value && Array.isArray(value.retiredSshHosts)) {
    const notices: RetiredSshHostNotice[] = [];
    const seenTargets = new Set<string>();
    for (const raw of value.retiredSshHosts) {
      if (!isRecord(raw)) continue;
      const target = typeof raw.target === "string" ? raw.target.trim() : "";
      const name = typeof raw.name === "string" ? raw.name.trim() : "";
      if (target === "" || seenTargets.has(target)) continue;
      seenTargets.add(target);
      const notice: RetiredSshHostNotice = { name: name || target, target };
      if (typeof raw.suggestedUrl === "string" && raw.suggestedUrl.trim() !== "") {
        const norm = normalizeStrictOrigin(raw.suggestedUrl);
        if (norm.ok && !isLoopbackOrigin(norm.origin)) {
          notice.suggestedUrl = norm.origin;
        }
      }
      notices.push(notice);
    }
    if (notices.length > 0) out.retiredSshHosts = notices;
  }
  if ("unverifiedLabels" in value && isRecord(value.unverifiedLabels)) {
    const labels: Record<string, string> = {};
    for (const [urlKey, raw] of Object.entries(value.unverifiedLabels)) {
      if (typeof raw !== "string" || raw.trim() === "") continue;
      const norm = normalizeStrictOrigin(urlKey);
      if (norm.ok && !isLoopbackOrigin(norm.origin)) {
        labels[norm.origin] = raw.trim();
      }
    }
    if (Object.keys(labels).length > 0) out.unverifiedLabels = labels;
  }

  return isEmptyHostsViewerPrefs(out) ? undefined : out;
}

function isEmptyHostsViewerPrefs(h: HostsViewerPrefs): boolean {
  return (
    h.activeKey === null &&
    h.order.length === 0 &&
    Object.keys(h.lastPaths).length === 0 &&
    h.localHosts.length === 0 &&
    h.migratedFromHostsJson !== true &&
    (h.retiredSshHosts === undefined || h.retiredSshHosts.length === 0) &&
    (h.unverifiedLabels === undefined || Object.keys(h.unverifiedLabels).length === 0)
  );
}

function parsePrefs(value: unknown): ShellPrefs {
  const prefs = defaultPrefs();
  if (typeof value !== "object" || value === null) return prefs;
  if ("strip" in value && typeof value.strip === "object" && value.strip !== null) {
    const strip = value.strip;
    if ("effect" in strip && isStripEffect(strip.effect)) prefs.strip.effect = strip.effect;
    if ("motion" in strip && isStoredStripMotion(strip.motion)) prefs.strip.motion = strip.motion;
    // An ABSENT glint key (a pre-glint file) resolves as `motion === "sweep"`
    // — the only stored motion that carried the highlight — so a stored plain
    // slide or cut keeps its no-highlight behaviour. A PRESENT but non-boolean
    // key falls back to the default per key (never discarding the other strip
    // keys, never inheriting the legacy inference).
    if (!("glint" in strip)) prefs.strip.glint = prefs.strip.motion === "sweep";
    else if (typeof strip.glint === "boolean") prefs.strip.glint = strip.glint;
  }
  if ("view" in value && typeof value.view === "object" && value.view !== null) {
    const view = value.view;
    if ("zoomLevel" in view && typeof view.zoomLevel === "number") {
      prefs.view.zoomLevel = clampZoomLevel(view.zoomLevel);
    }
  }
  if ("ui" in value && isRecord(value.ui)) {
    if ("bundledUi" in value.ui && typeof value.ui.bundledUi === "boolean") {
      prefs.ui.bundledUi = value.ui.bundledUi;
    }
  }
  if ("localDaemon" in value && isRecord(value.localDaemon)) {
    if ("autoStart" in value.localDaemon && typeof value.localDaemon.autoStart === "boolean") {
      prefs.localDaemon.autoStart = value.localDaemon.autoStart;
    }
  }
  if ("viewer" in value && isRecord(value.viewer)) {
    for (const [key, raw] of Object.entries(value.viewer)) {
      if (isViewerKey(key)) applyViewerValue(prefs.viewer, key, raw);
    }
  }
  if ("hosts" in value) {
    const parsedHosts = parseHostsViewerPrefs(value.hosts);
    if (parsedHosts !== undefined) {
      prefs.hosts = parsedHosts;
    }
  }
  return prefs;
}

/** Load the prefs; missing/unreadable/corrupt → defaults. */
export function loadPrefs(dir: string): ShellPrefs {
  let raw: string;
  try {
    raw = readFileSync(join(dir, FILE_NAME), "utf8");
  } catch {
    return defaultPrefs();
  }
  try {
    return parsePrefs(JSON.parse(raw));
  } catch {
    return defaultPrefs();
  }
}

function isErrnoEexist(err: unknown): boolean {
  return typeof err === "object" && err !== null && "code" in err && err.code === "EEXIST";
}

/** Persist atomically: write an exclusive tmp file in the same directory, then rename over the target. */
export function savePrefs(dir: string, prefs: ShellPrefs): void {
  mkdirSync(dir, { recursive: true });
  const target = join(dir, FILE_NAME);
  const payload: Record<string, unknown> = {
    version: 1,
    strip: prefs.strip,
    view: prefs.view,
    ui: prefs.ui,
    localDaemon: prefs.localDaemon,
    viewer: prefs.viewer,
  };
  if (prefs.hosts !== undefined && !isEmptyHostsViewerPrefs(prefs.hosts)) {
    payload.hosts = prefs.hosts;
  }
  const serialized = JSON.stringify(payload, null, 2) + "\n";
  for (let attempt = 0; attempt < 16; attempt++) {
    const tmp = join(dir, `${FILE_NAME}.tmp-${process.pid}-${attempt}`);
    let fd: number;
    try {
      fd = openSync(tmp, constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL, 0o644);
    } catch (err) {
      if (isErrnoEexist(err)) continue;
      throw err;
    }
    let renamed = false;
    try {
      writeFileSync(fd, serialized, "utf8");
      closeSync(fd);
      fd = -1;
      renameSync(tmp, target);
      renamed = true;
      return;
    } finally {
      if (fd >= 0) {
        try {
          closeSync(fd);
        } catch {
          // ignore close error on cleanup
        }
      }
      if (!renamed) {
        try {
          unlinkSync(tmp);
        } catch {
          // ignore unlink error on cleanup
        }
      }
    }
  }
  throw new Error(`Could not allocate atomic temp file for ${target}`);
}

/** Read viewer host preferences from `<dir>/prefs.json`. */
export function loadHostViewerPrefs(dir: string): HostsViewerPrefs {
  const prefs = loadPrefs(dir);
  return prefs.hosts ? {
    activeKey: prefs.hosts.activeKey,
    order: [...prefs.hosts.order],
    lastPaths: { ...prefs.hosts.lastPaths },
    localHosts: prefs.hosts.localHosts.map((h) => ({ ...h })),
    ...(prefs.hosts.migratedFromHostsJson ? { migratedFromHostsJson: true } : {}),
    ...(prefs.hosts.retiredSshHosts
      ? { retiredSshHosts: prefs.hosts.retiredSshHosts.map((n) => ({ ...n })) }
      : {}),
    ...(prefs.hosts.unverifiedLabels
      ? { unverifiedLabels: { ...prefs.hosts.unverifiedLabels } }
      : {}),
  } : defaultHostsViewerPrefs();
}

/**
 * Mutate viewer host preferences in `<dir>/prefs.json` while preserving all
 * strip, view, ui, and viewer preferences. Persists atomically only when
 * `fn(hosts)` returns `true`.
 */
export function updateHostViewerPrefs(
  dir: string,
  fn: (hosts: HostsViewerPrefs) => boolean,
): HostsViewerPrefs {
  const prefs = loadPrefs(dir);
  const working = prefs.hosts
    ? {
        activeKey: prefs.hosts.activeKey,
        order: [...prefs.hosts.order],
        lastPaths: { ...prefs.hosts.lastPaths },
        localHosts: prefs.hosts.localHosts.map((h) => ({ ...h })),
        ...(prefs.hosts.migratedFromHostsJson ? { migratedFromHostsJson: true } : {}),
        ...(prefs.hosts.retiredSshHosts
          ? { retiredSshHosts: prefs.hosts.retiredSshHosts.map((n) => ({ ...n })) }
          : {}),
        ...(prefs.hosts.unverifiedLabels
          ? { unverifiedLabels: { ...prefs.hosts.unverifiedLabels } }
          : {}),
      }
    : defaultHostsViewerPrefs();
  const changed = fn(working);
  if (!changed) return working;
  if (working.retiredSshHosts && working.retiredSshHosts.length === 0) {
    delete working.retiredSshHosts;
  }
  if (working.unverifiedLabels && Object.keys(working.unverifiedLabels).length === 0) {
    delete working.unverifiedLabels;
  }
  if (isEmptyHostsViewerPrefs(working)) {
    delete prefs.hosts;
  } else {
    prefs.hosts = working;
  }
  savePrefs(dir, prefs);
  return working;
}

/** A new-style strip write first rewrites a stored legacy `sweep` to slide +
 *  glint on, then the incoming key lands on top — so a stored `sweep` never
 *  silently swallows a Glint toggle or a motion change. */
function normalizeStoredSweep(prefs: ShellPrefs): void {
  if (prefs.strip.motion !== "sweep") return;
  prefs.strip.motion = "slide";
  prefs.strip.glint = true;
}

/**
 * Apply one validated update and persist it. Returns the new prefs, or null
 * when the key or value is invalid (nothing written).
 */
export function setPref(dir: string, key: unknown, value: unknown): ShellPrefs | null {
  if (typeof key !== "string") return null;
  const prefs = loadPrefs(dir);
  if (key === "strip.effect" && isStripEffect(value)) prefs.strip.effect = value;
  else if (key === "strip.motion" && isStoredStripMotion(value)) {
    normalizeStoredSweep(prefs);
    prefs.strip.motion = value;
  } else if (key === "strip.glint" && typeof value === "boolean") {
    normalizeStoredSweep(prefs);
    prefs.strip.glint = value;
  } else if (key === "ui.bundledUi" && typeof value === "boolean") {
    prefs.ui.bundledUi = value;
  } else if (key === "localDaemon.autoStart" && typeof value === "boolean") {
    prefs.localDaemon.autoStart = value;
  } else if (key.startsWith("viewer.")) {
    const viewerKey = key.slice("viewer.".length);
    if (!isViewerKey(viewerKey) || !applyViewerValue(prefs.viewer, viewerKey, value)) return null;
  } else return null;
  savePrefs(dir, prefs);
  return prefs;
}

/** Validate the batch before changing anything and fill absent keys in one write. */
export function seedViewerPrefs(dir: string, entries: unknown): { prefs: ShellPrefs; changedKeys: string[] } | null {
  if (!isRecord(entries)) return null;
  const seed: ViewerPrefs = {};
  for (const [key, raw] of Object.entries(entries)) {
    if (!isViewerKey(key) || !applyViewerValue(seed, key, raw)) return null;
  }
  const prefs = loadPrefs(dir);
  const missing = Object.entries(seed).filter(([key]) => !Object.hasOwn(prefs.viewer, key));
  if (missing.length > 0) {
    Object.assign(prefs.viewer, Object.fromEntries(missing));
    savePrefs(dir, prefs);
  }
  return { prefs, changedKeys: missing.map(([key]) => `viewer.${key}`) };
}

const LEGACY_PREFS_CHANGED_KEYS = new Set<string>([
  "viewer.terminalFontSize",
  "viewer.sidebarOpen",
  "viewer.sidebarWidth",
]);

export function prefChangeChannels(keys: readonly string[]): Set<"prefs:changed" | "prefs:viewer-changed"> {
  // Older host pages treat every prefs:changed event as a reason to reopen
  // their sidebar. Only strip keys and the original three viewer keys ride
  // prefs:changed; newer viewer keys and `ui.*` keys ride prefs:viewer-changed.
  const channels = keys.map((key) =>
    (key.startsWith("viewer.") && !LEGACY_PREFS_CHANGED_KEYS.has(key)) ||
    key.startsWith("ui.") ||
    key.startsWith("localDaemon.")
      ? "prefs:viewer-changed"
      : "prefs:changed",
  );
  return new Set(channels);
}

export function setZoomLevelPref(dir: string, level: number): ShellPrefs {
  const prefs = loadPrefs(dir);
  prefs.view.zoomLevel = clampZoomLevel(level);
  savePrefs(dir, prefs);
  return prefs;
}
