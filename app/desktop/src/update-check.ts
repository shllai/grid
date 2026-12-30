/**
 * Update-check pure logic — `rk desktop status` stdout parsing, availability
 * derivation, the check-cadence throttle predicate, and the Restart-to-Update
 * menu item-group model.
 *
 * Deliberately electron-free (the `hosts.ts` / `window-open.ts` /
 * `local-daemon.ts` precedent) so the sibling `update-check.test.ts` covers it
 * under plain `node --test`. The impure glue — spawning `rk desktop status`,
 * caching the result, rebuilding the menu — lives in `main.ts`; the menus
 * render `updateMenuItems`' model in `menu.ts`.
 *
 * Contract: `rk desktop status` prints DATA on stdout (Toolkit Principle 9 —
 * stable, machine-consumable lines):
 *
 *   Installed: v3.12.7          (or "Installed: not installed")
 *   Latest:    v3.13.0
 *   Update available — run 'rk desktop update'.   (or "Up to date.")
 *
 * Parsing keys on the `Installed:`/`Latest:` v-prefixed version lines and the
 * `Update available` marker prefix. Anything unrecognizable derives to "no
 * update" — absence states are silent by design (no menu item, no error).
 */

/** Parsed shape of `rk desktop status` stdout. */
export interface DesktopStatusReport {
  /** From `Installed: vX`; null for "not installed" or an absent/odd line. */
  installedVersion: string | null;
  /** From `Latest:    vY`; null when absent or unparseable. */
  latestVersion: string | null;
  /** The `Update available` marker line was present. */
  updateAvailable: boolean;
}

/**
 * The `v` prefix is required: the CLI always prints `v%s` for a real version,
 * and requiring it keeps "Installed: not installed" from parsing as one.
 */
const INSTALLED_LINE = /^Installed:\s+v(\S+)\s*$/m;
const LATEST_LINE = /^Latest:\s+v(\S+)\s*$/m;
/** Marker prefix only — the trailing hint text is not load-bearing. */
const UPDATE_AVAILABLE_MARKER = /^Update available\b/m;

/** Parse `rk desktop status` stdout. Never throws; unmatched fields are null/false. */
export function parseDesktopStatus(stdout: string): DesktopStatusReport {
  return {
    installedVersion: INSTALLED_LINE.exec(stdout)?.[1] ?? null,
    latestVersion: LATEST_LINE.exec(stdout)?.[1] ?? null,
    updateAvailable: UPDATE_AVAILABLE_MARKER.test(stdout),
  };
}

/**
 * Derive the available update from status stdout: the latest version string
 * (bare, no leading "v") when the marker is present AND the `Latest:` line
 * parsed — the menu label needs the version, so a marker without one derives
 * to null (silent) rather than a broken label. Everything else (up to date,
 * not installed, garbage) is null.
 */
export function availableUpdateVersion(stdout: string): string | null {
  const report = parseDesktopStatus(stdout);
  return report.updateAvailable ? report.latestVersion : null;
}

/**
 * Check cadence: at most one `rk desktop status` attempt per hour — the
 * command round-trips the GitHub releases API (unauthenticated rate limits),
 * so checks ride natural events (startup, window focus) through this throttle
 * instead of a perpetual timer (the menu-cache pattern).
 */
export const UPDATE_CHECK_INTERVAL_MS = 60 * 60 * 1000;

/**
 * Whether a check attempt is due. `lastCheckedAt` is the epoch-ms timestamp
 * of the previous ATTEMPT (failures consume the window too — rate limits
 * count requests, not successes); null means never checked.
 */
export function isUpdateCheckDue(lastCheckedAt: number | null, now: number): boolean {
  if (lastCheckedAt === null) return true;
  // A clock that moved backwards (now earlier than the recorded attempt) is
  // due — a negative delta would otherwise suppress checks until the clock
  // re-passes the stale timestamp.
  if (now < lastCheckedAt) return true;
  return now - lastCheckedAt >= UPDATE_CHECK_INTERVAL_MS;
}

/**
 * Menu-relevant desktop-update state (cached in main, refreshed by the
 * `rk desktop status` check on startup/focus). `null` hides the
 * Restart-to-Update item entirely — win32, rk missing, status failure, or up
 * to date.
 */
export interface UpdateMenuInfo {
  /** Latest release version from `rk desktop status` or GitHub Releases (no leading "v"). */
  latestVersion: string;
  /** An update action is in flight — retitle + disable the item. */
  updating: boolean;
  /** CLI-managed update vs standalone direct release download (clean Mac without CLI). */
  mode?: "cli" | "standalone";
  /** Validated HTTPS release/asset URL for standalone downloads. */
  downloadUrl?: string;
}

/** Post-click label while the detached CLI drives quit → swap → relaunch. */
const UPDATING_LABEL = "Updating…";
const OPENING_DOWNLOAD_LABEL = "Opening Download…";

function restartToUpdateLabel(latestVersion: string): string {
  return `Restart to Update (v${latestVersion} available)…`;
}

function downloadUpdateLabel(latestVersion: string): string {
  return `Download Update (v${latestVersion} available)…`;
}

/**
 * One row of the update item group — the electron-free model both platform
 * menus render (the daemonMenuModel pattern: menu.ts imports electron, so the
 * item contract can only run under `node --test` from here).
 */
export type UpdateMenuItemModel =
  | { kind: "item"; label: string; enabled: boolean }
  | { kind: "separator" };

/**
 * The Restart-to-Update / Download Update group: an accelerator-less item
 * followed by a separator, or nothing when no update is cached.
 */
export function updateMenuItems(update: UpdateMenuInfo | null): UpdateMenuItemModel[] {
  if (update === null) return [];
  if (update.mode === "standalone") {
    const item: UpdateMenuItemModel = update.updating
      ? { kind: "item", label: OPENING_DOWNLOAD_LABEL, enabled: false }
      : { kind: "item", label: downloadUpdateLabel(update.latestVersion), enabled: true };
    return [item, { kind: "separator" }];
  }
  const item: UpdateMenuItemModel = update.updating
    ? { kind: "item", label: UPDATING_LABEL, enabled: false }
    : { kind: "item", label: restartToUpdateLabel(update.latestVersion), enabled: true };
  return [item, { kind: "separator" }];
}

export const LATEST_DESKTOP_RELEASE_API_URL =
  "https://api.github.com/repos/shllai/grid/releases/latest";
export const LATEST_DESKTOP_RELEASE_PAGE_URL =
  "https://github.com/shllai/grid/releases/latest";

export interface GithubReleaseAsset {
  name: string;
  browser_download_url: string;
}

export interface StandaloneReleaseCheckResult {
  latestVersion: string;
  updateAvailable: boolean;
  downloadUrl: string;
  releaseNotesUrl: string;
}

interface ParsedSemver {
  major: number;
  minor: number;
  patch: number;
  prerelease: string[];
}

export function parseSemver(raw: string): ParsedSemver | null {
  const trimmed = raw.trim().replace(/^v/i, "");
  const match = /^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$/.exec(trimmed);
  if (!match) return null;
  return {
    major: Number(match[1]),
    minor: Number(match[2]),
    patch: Number(match[3]),
    prerelease: match[4] ? match[4].split(".") : [],
  };
}

export function compareSemver(aRaw: string, bRaw: string): number | null {
  const a = parseSemver(aRaw);
  const b = parseSemver(bRaw);
  if (!a || !b) return null;
  if (a.major !== b.major) return a.major > b.major ? 1 : -1;
  if (a.minor !== b.minor) return a.minor > b.minor ? 1 : -1;
  if (a.patch !== b.patch) return a.patch > b.patch ? 1 : -1;
  if (a.prerelease.length === 0 && b.prerelease.length === 0) return 0;
  if (a.prerelease.length === 0) return 1;
  if (b.prerelease.length === 0) return -1;
  const len = Math.max(a.prerelease.length, b.prerelease.length);
  for (let i = 0; i < len; i++) {
    const ai = a.prerelease[i];
    const bi = b.prerelease[i];
    if (ai === undefined) return -1;
    if (bi === undefined) return 1;
    if (ai === bi) continue;
    const aNum = /^\d+$/.test(ai);
    const bNum = /^\d+$/.test(bi);
    if (aNum && bNum) return Number(ai) > Number(bi) ? 1 : -1;
    if (aNum !== bNum) return aNum ? -1 : 1;
    return ai > bi ? 1 : -1;
  }
  return 0;
}

export function isNewerSemver(candidate: string, current: string): boolean {
  const cmp = compareSemver(candidate, current);
  return cmp !== null && cmp > 0;
}

export function isValidGithubReleaseDownloadUrl(rawUrl: unknown): rawUrl is string {
  if (typeof rawUrl !== "string") return false;
  const trimmed = rawUrl.trim();
  if (trimmed === "" || /[\s\x00-\x1f\x7f]/.test(trimmed)) return false;
  try {
    const u = new URL(trimmed);
    if (u.protocol !== "https:") return false;
    if (u.username !== "" || u.password !== "") return false;
    const host = u.hostname.toLowerCase();
    if (host === "github.com") {
      return u.pathname.startsWith("/shllai/grid/releases/");
    }
    return false;
  } catch {
    return false;
  }
}

/**
 * Select the matching desktop release asset (`grid-desktop-<version>-<arch>.{dmg,AppImage,exe}`)
 * for the given Node platform and architecture.
 */
export function selectDesktopReleaseAsset(
  assets: readonly GithubReleaseAsset[],
  platform: string,
  arch: string,
): GithubReleaseAsset | null {
  let ext: string;
  let archTokens: string[];
  if (platform === "darwin") {
    ext = ".dmg";
    archTokens = arch === "arm64" ? ["arm64"] : ["x64", "amd64"];
  } else if (platform === "linux") {
    ext = ".AppImage";
    archTokens = arch === "arm64" ? ["arm64", "aarch64"] : ["x86_64", "x64", "amd64"];
  } else if (platform === "win32") {
    ext = ".exe";
    archTokens = arch === "arm64" ? ["arm64"] : ["x64", "amd64"];
  } else {
    return null;
  }

  const candidates = assets.filter(
    (a) =>
      typeof a?.name === "string" &&
      a.name.startsWith("grid-desktop-") &&
      a.name.endsWith(ext) &&
      isValidGithubReleaseDownloadUrl(a.browser_download_url),
  );
  if (candidates.length === 0) return null;

  for (const token of archTokens) {
    const match = candidates.find((c) => c.name.toLowerCase().includes(`-${token}.`) || c.name.toLowerCase().includes(`-${token}-`));
    if (match) return match;
  }
  return candidates.length === 1 ? candidates[0] : null;
}

/**
 * Parse a GitHub Releases `/releases/latest` JSON payload and determine whether
 * a newer standalone desktop release is available for `currentVersion`.
 */
export function parseLatestGithubRelease(
  payload: unknown,
  currentVersion: string,
  platform: string,
  arch: string,
): StandaloneReleaseCheckResult | null {
  if (typeof payload !== "object" || payload === null || Array.isArray(payload)) return null;
  const obj = payload as Record<string, unknown>;
  if (obj.draft === true || obj.prerelease === true) return null;
  if (typeof obj.tag_name !== "string") return null;

  const parsedTag = parseSemver(obj.tag_name);
  if (!parsedTag) return null;
  const latestVersion = obj.tag_name.trim().replace(/^v/i, "");

  const rawAssets = Array.isArray(obj.assets) ? (obj.assets as GithubReleaseAsset[]) : [];
  const asset = selectDesktopReleaseAsset(rawAssets, platform, arch);
  const releasePage = isValidGithubReleaseDownloadUrl(obj.html_url)
    ? obj.html_url
    : LATEST_DESKTOP_RELEASE_PAGE_URL;
  const downloadUrl = asset?.browser_download_url ?? releasePage;

  return {
    latestVersion,
    updateAvailable: isNewerSemver(latestVersion, currentVersion),
    downloadUrl,
    releaseNotesUrl: releasePage,
  };
}
