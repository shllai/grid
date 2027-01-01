/**
 * Desktop host registry backed by the shared `~/.config/grid/hosts.yaml` (v2)
 * for remote hosts and `<userData>/prefs.json` for viewer preferences and local
 * loopback discovery. Retires Electron's duplicate `<userData>/hosts.json`
 * store (one-time read-only upgrade migration; `hosts.json` is never written).
 *
 * Verified state (cache, default_host, active selection, sidebar order,
 * lastPath, guest partitions) is keyed by durable `host_<12>` IDs. Unverified
 * remote entries (added offline without a `host_id`) use a deterministic
 * `unverified:<origin>` key and promote to `host_<12>` upon `/api/health`
 * verification. Legacy SSH-only records never become localhost registrations;
 * they are recorded in `prefs.json` as retired SSH notices so former SSH users
 * can add the host's HTTPS address.
 *
 * Deliberately electron-free — `userDataDir` and `yamlPath` are explicit
 * parameters so every rule is unit-testable under plain `node --test`.
 */
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import {
  normalizeInstanceColor,
  resolveInstanceColorToHex,
} from "./host-colors";
import {
  type HostsYamlEntry,
  isValidHostId,
  loadHostsYaml,
  mutateHostsYaml,
  normalizeHostAddressInput,
  normalizeStrictOrigin,
  pruneYamlCache,
  resolveHostsYamlPath,
  setYamlCacheEntry,
  shortHostLabel,
} from "./hosts-yaml";
import {
  type HostsViewerPrefs,
  type LocalHostPrefsEntry,
  type RetiredSshHostNotice,
  loadHostViewerPrefs,
  updateHostViewerPrefs,
} from "./prefs";
import { isLoopbackOrigin } from "./recover";

export { isHostAccentHex } from "./host-colors";
export type { RetiredSshHostNotice } from "./prefs";

export const UNVERIFIED_KEY_PREFIX = "unverified:";
export const LOCAL_KEY_PREFIX = "local:";

export function unverifiedHostKey(origin: string): string {
  return `${UNVERIFIED_KEY_PREFIX}${origin}`;
}

export function localHostKey(origin: string): string {
  return `${LOCAL_KEY_PREFIX}${origin}`;
}

export interface HostEntry {
  /**
   * Stable host key:
   * - Verified host: its durable `host_<12>` ID.
   * - Unverified remote host: `unverified:<origin>`.
   * - Unverified local loopback host: `local:<origin>`.
   */
  id: string;
  /** Durable verified `host_<12>` when known; absent until verified. */
  hostId?: string;
  /** True when `hostId` is verified. */
  verified?: boolean;
  /** Display label (cached from host health / fallback to hostname or origin). Never trusted for routing. */
  name: string;
  /** Normalized HTTP(S) origin where Desktop connects. */
  url: string;
  /** Last-visited SPA route remainder (`pathname + search`), persisted in `prefs.json`. */
  lastPath?: string;
  /** Resolved `#RGB`/`#RRGGBB` accent hex for strip/chrome painting. */
  accentColor?: string;
  /** Raw `instance_color` token (`blue-3` or `#…`) from host health / cache. */
  instanceColor?: string;
  /** Canonical externally-reachable HTTPS origin (for local deduplication & Tab links). */
  canonicalUrl?: string;
  /** True when this entry represents a local loopback host on this machine. */
  isLocal?: boolean;
  /** True when this entry's verified `hostId` is `hosts.yaml`'s `default_host`. */
  isDefault?: boolean;
}

export interface HostList {
  version: 1 | 2;
  activeId: string | null;
  hosts: HostEntry[];
  /** Verified `host_<12>` CLI default from `hosts.yaml`, when set. */
  defaultHostId?: string;
  /** Non-empty when `hosts.yaml` could not be parsed (corrupt or unsupported version). */
  yamlError?: string;
  /** Former SSH-tunneled hosts retired during upgrade, surfaced so users can add their HTTPS address. */
  retiredSshHosts?: RetiredSshHostNotice[];
  /** Unresolved legacy v1 choices surfaced for review without silently retargeting commands. */
  legacyReviews?: string[];
}

export type NormalizeResult =
  | { ok: true; origin: string }
  | { ok: false; error: string };

export interface HostHealthSnapshot {
  hostId?: string;
  hostname: string;
  instanceName?: string;
  instanceColor?: string;
  canonicalUrl?: string;
}

export interface HostIdConflict {
  url: string;
  expectedHostId?: string;
  reportedHostId: string;
  existingHostId?: string;
  existingUrl?: string;
  reason: "mismatch" | "duplicate" | "matches_local";
}

export type AddResult =
  | { ok: true; list: HostList; host: HostEntry }
  | { ok: false; error: string; conflict?: HostIdConflict };

export interface AddHostOptions {
  hostId?: string;
  canonicalUrl?: string;
  accentColor?: string;
  instanceColor?: string;
  setActive?: boolean;
  yamlPath?: string;
}

export interface SyncHostsResult {
  list: HostList;
  changed: boolean;
  removedIds: string[];
  yamlError?: string;
}

export type MigrateUrlResult =
  | { ok: true; list: HostList; changed: boolean; host: HostEntry }
  | { ok: false; error: string; conflict?: HostIdConflict };

export type ReconcileHealthResult =
  | {
      ok: true;
      list: HostList;
      host: HostEntry;
      id: string;
      promotedFrom?: string;
      changed: boolean;
    }
  | {
      ok: false;
      error: string;
      conflict: HostIdConflict;
    };

export interface RefreshHostNameOptions {
  forceInstanceName?: boolean;
}

export interface RefreshHostNameResult {
  list: HostList;
  name: string;
  changed: boolean;
}

const LEGACY_HOSTS_JSON_FILE = "hosts.json";

export function emptyList(): HostList {
  return { version: 2, activeId: null, hosts: [] };
}

/**
 * Normalize user input to a bare HTTP(S) origin (`https://host` or
 * `http://host:port`), also expanding bare `*.ts.net` names to `https://`.
 * Rejects credentials, whitespace, control chars, and invalid ports.
 */
export function normalizeOrigin(input: string): NormalizeResult {
  return normalizeHostAddressInput(input);
}

function normOriginOrRaw(raw: string): string {
  const res = normalizeStrictOrigin(raw);
  return res.ok ? res.origin : raw;
}

function fallbackDisplayLabel(origin: string): string {
  try {
    const parsed = new URL(origin);
    const host = parsed.hostname.replace(/^\[|\]$/g, "");
    if (isLoopbackOrigin(origin)) {
      return parsed.port ? `localhost:${parsed.port}` : "localhost";
    }
    return shortHostLabel(host) || origin;
  } catch {
    return origin;
  }
}

function resolveYamlPath(yamlPath?: string): string {
  return yamlPath ?? resolveHostsYamlPath();
}

/** True iff this entry is a remote (non-loopback) host belonging in `hosts.yaml`. */
export function isDirectRemoteEntry(entry: HostEntry): boolean {
  return !entry.isLocal && !isLoopbackOrigin(entry.url);
}

/**
 * True iff `origin` normalizes to a valid HTTP(S) origin whose hostname
 * strictly ends with `.ts.net` (never bare `ts.net`).
 */
export function isTsnetOrigin(origin: string): boolean {
  const norm = normalizeStrictOrigin(origin);
  if (!norm.ok) return false;
  try {
    const hostname = new URL(norm.origin).hostname.toLowerCase();
    return hostname.endsWith(".ts.net") && hostname.length > ".ts.net".length;
  } catch {
    return false;
  }
}

/**
 * True iff a host entry may automatically migrate its stored `url` to
 * `canonicalUrl` after a reachability probe: non-loopback, both origins
 * `*.ts.net`, and distinct normalized origins.
 */
export function canAutoSwitchHostUrl(entry: HostEntry, canonicalUrl?: string): boolean {
  const normCur = normalizeStrictOrigin(entry.url);
  if (!normCur.ok || isLoopbackOrigin(normCur.origin) || !isTsnetOrigin(normCur.origin)) {
    return false;
  }
  if (canonicalUrl === undefined || canonicalUrl.trim() === "") return false;
  const normCanon = normalizeStrictOrigin(canonicalUrl);
  if (!normCanon.ok || !isTsnetOrigin(normCanon.origin)) return false;
  return normCanon.origin !== normCur.origin;
}

/**
 * Merge `settings=<tab>` into a host's `lastPath` route remainder while
 * preserving the underlying pathname and any existing query parameters.
 */
export function mergeSettingsTabIntoRoute(lastPath: string | undefined, tab: string): string {
  const safeBase =
    lastPath && lastPath.startsWith("/") && !lastPath.startsWith("//") ? lastPath : "/";
  const url = new URL(safeBase, "http://grid.local");
  url.searchParams.set("settings", tab);
  return url.pathname + url.search;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isLegacySshEntry(raw: Record<string, unknown>): { target: string } | null {
  if ("sshTunnel" in raw && isRecord(raw.sshTunnel)) {
    const target =
      typeof raw.sshTunnel.target === "string" && raw.sshTunnel.target.trim() !== ""
        ? raw.sshTunnel.target.trim()
        : typeof raw.name === "string" && raw.name.trim() !== ""
          ? raw.name.trim()
          : "ssh-host";
    return { target };
  }
  if ("remote" in raw && typeof raw.remote === "string" && raw.remote.trim() !== "") {
    return { target: raw.remote.trim() };
  }
  return null;
}

/**
 * One-time read-only upgrade from legacy `<userData>/hosts.json`:
 * - Direct remote entries → imported into `hosts.yaml` v2 (under `.wlock`,
 *   deduplicated by URL, never overwriting corrupt/unsupported `hosts.yaml`).
 * - Loopback non-SSH entries → moved to `prefs.json` (`hosts.localHosts`).
 * - Legacy SSH-only entries (`sshTunnel` / `remote`) → NEVER turned into
 *   localhost or remote entries; recorded in `prefs.json` (`hosts.retiredSshHosts`)
 *   so former SSH users can add the host's HTTPS address.
 * - Viewer choices (`activeId`, sidebar order, `lastPath`) → moved to `prefs.json`.
 * - `hosts.json` is NEVER written.
 */
function migrateLegacyHostsJsonIfNeeded(dir: string, yamlPath: string): void {
  const viewerPrefs = loadHostViewerPrefs(dir);
  if (viewerPrefs.migratedFromHostsJson) return;

  const legacyPath = join(dir, LEGACY_HOSTS_JSON_FILE);
  if (!existsSync(legacyPath)) return;

  let rawText: string;
  try {
    rawText = readFileSync(legacyPath, "utf8");
  } catch {
    return;
  }

  let parsed: unknown;
  try {
    parsed = JSON.parse(rawText);
  } catch {
    updateHostViewerPrefs(dir, (h) => {
      h.migratedFromHostsJson = true;
      return true;
    });
    return;
  }

  if (!isRecord(parsed) || parsed.version !== 1 || !Array.isArray(parsed.hosts)) {
    updateHostViewerPrefs(dir, (h) => {
      h.migratedFromHostsJson = true;
      return true;
    });
    return;
  }

  // Peek existing hosts.yaml so we can map legacy IDs to any already-verified host_id
  // and refuse to write into a corrupt/unsupported hosts.yaml.
  const yamlPreload = loadHostsYaml(yamlPath);
  const existingUrlToHostId = new Map<string, string>();
  if (yamlPreload.ok) {
    for (const y of yamlPreload.file.hosts) {
      if (y.host_id) existingUrlToHostId.set(y.url, y.host_id);
    }
  }

  const importedRemoteUrls: string[] = [];
  const seenImportedUrls = new Set<string>();
  const importedLocalHosts: LocalHostPrefsEntry[] = [];
  const seenLocalUrls = new Set<string>();
  const retiredSsh: RetiredSshHostNotice[] = [];
  const legacyIdToNewKey = new Map<string, string | null>();
  const importedOrder: string[] = [];
  const importedLastPaths: Record<string, string> = {};
  const importedUnverifiedLabels: Record<string, string> = {};

  for (const item of parsed.hosts) {
    if (!isRecord(item)) continue;
    const legacyId = typeof item.id === "string" ? item.id : "";
    const rawName = typeof item.name === "string" ? item.name.trim() : "";
    const rawUrl = typeof item.url === "string" ? item.url : "";
    const rawCanonical = typeof item.canonicalUrl === "string" ? item.canonicalUrl.trim() : "";
    const rawAccent = typeof item.accentColor === "string" ? item.accentColor.trim() : "";
    const rawLastPath =
      typeof item.lastPath === "string" &&
      item.lastPath.startsWith("/") &&
      !item.lastPath.startsWith("//")
        ? item.lastPath
        : undefined;

    let canonicalOrigin: string | undefined;
    if (rawCanonical !== "") {
      const c = normalizeStrictOrigin(rawCanonical);
      if (c.ok && !isLoopbackOrigin(c.origin)) {
        canonicalOrigin = c.origin;
      }
    }

    // 1. Legacy SSH record: NEVER become localhost or a remote hosts.yaml entry!
    const ssh = isLegacySshEntry(item);
    if (ssh !== null) {
      if (legacyId) legacyIdToNewKey.set(legacyId, null);
      const notice: RetiredSshHostNotice = {
        name: rawName || ssh.target,
        target: ssh.target,
      };
      if (canonicalOrigin && canonicalOrigin.startsWith("https://")) {
        notice.suggestedUrl = canonicalOrigin;
      }
      retiredSsh.push(notice);
      continue;
    }

    const normUrl = normalizeStrictOrigin(rawUrl);
    if (!normUrl.ok) continue;

    // 2. Local loopback non-SSH record: keep in prefs.json localHosts (never hosts.yaml).
    if (isLoopbackOrigin(normUrl.origin)) {
      const key = localHostKey(normUrl.origin);
      if (legacyId) legacyIdToNewKey.set(legacyId, key);
      if (!seenLocalUrls.has(normUrl.origin)) {
        seenLocalUrls.add(normUrl.origin);
        const normColor = normalizeInstanceColor(rawAccent);
        importedLocalHosts.push({
          url: normUrl.origin,
          ...(rawName ? { name: rawName } : {}),
          ...(normColor ? { instanceColor: normColor } : {}),
          ...(canonicalOrigin ? { canonicalUrl: canonicalOrigin } : {}),
        });
        importedOrder.push(key);
      }
      if (rawLastPath) importedLastPaths[key] = rawLastPath;
      continue;
    }

    // 3. Direct remote HTTPS record: import into hosts.yaml v2 (preferring HTTPS canonicalUrl when present).
    const remoteUrl =
      canonicalOrigin && canonicalOrigin.startsWith("https://")
        ? canonicalOrigin
        : normUrl.origin;

    if (!remoteUrl.startsWith("https://")) {
      // Non-HTTPS legacy remote entry cannot enter v2 hosts.yaml; leave it out safely.
      if (legacyId) legacyIdToNewKey.set(legacyId, null);
      continue;
    }

    const existingHostId =
      existingUrlToHostId.get(remoteUrl) ?? existingUrlToHostId.get(normUrl.origin);
    const key = existingHostId ?? unverifiedHostKey(remoteUrl);
    if (legacyId) legacyIdToNewKey.set(legacyId, key);

    if (!seenImportedUrls.has(remoteUrl)) {
      seenImportedUrls.add(remoteUrl);
      importedRemoteUrls.push(remoteUrl);
      importedOrder.push(key);
    }
    if (rawLastPath) importedLastPaths[key] = rawLastPath;
    if (!existingHostId && rawName) {
      importedUnverifiedLabels[remoteUrl] = rawName;
    }
  }

  // Write imported direct remote entries into hosts.yaml (only if hosts.yaml is healthy/missing).
  if (importedRemoteUrls.length > 0 && yamlPreload.ok) {
    const localCanonicals = new Set(
      importedLocalHosts
        .map((l) => l.canonicalUrl)
        .filter((c): c is string => typeof c === "string"),
    );
    const toAppend = importedRemoteUrls.filter((u) => !localCanonicals.has(u));
    if (toAppend.length > 0) {
      mutateHostsYaml(yamlPath, (file) => {
        const existingUrls = new Set(file.hosts.map((h) => h.url));
        let changed = false;
        for (const u of toAppend) {
          if (!existingUrls.has(u)) {
            file.hosts.push({ url: u });
            existingUrls.add(u);
            changed = true;
          }
        }
        return changed;
      });
    }
  }

  const legacyActiveId = typeof parsed.activeId === "string" ? parsed.activeId : null;
  let mappedActive: string | null = null;
  if (legacyActiveId !== null) {
    const resolved = legacyIdToNewKey.get(legacyActiveId);
    if (typeof resolved === "string") {
      mappedActive = resolved;
    }
  }
  if (mappedActive === null && importedOrder.length > 0) {
    mappedActive = importedOrder[0];
  }

  updateHostViewerPrefs(dir, (h) => {
    h.migratedFromHostsJson = true;
    for (const local of importedLocalHosts) {
      if (!h.localHosts.some((existing) => existing.url === local.url)) {
        h.localHosts.push(local);
      }
    }
    for (const key of importedOrder) {
      if (!h.order.includes(key)) h.order.push(key);
    }
    for (const [k, v] of Object.entries(importedLastPaths)) {
      if (!(k in h.lastPaths)) h.lastPaths[k] = v;
    }
    if (Object.keys(importedUnverifiedLabels).length > 0) {
      h.unverifiedLabels = { ...(h.unverifiedLabels ?? {}), ...importedUnverifiedLabels };
    }
    if (retiredSsh.length > 0) {
      const existingTargets = new Set((h.retiredSshHosts ?? []).map((n) => n.target));
      const merged = [...(h.retiredSshHosts ?? [])];
      for (const n of retiredSsh) {
        if (!existingTargets.has(n.target)) {
          merged.push(n);
          existingTargets.add(n.target);
        }
      }
      h.retiredSshHosts = merged;
    }
    if (h.activeKey === null && mappedActive !== null) {
      h.activeKey = mappedActive;
    }
    return true;
  });
}

function migrateViewerKey(h: HostsViewerPrefs, oldKey: string, newKey: string): boolean {
  if (oldKey === newKey) return false;
  let changed = false;
  if (h.activeKey === oldKey) {
    h.activeKey = newKey;
    changed = true;
  }
  const orderIdx = h.order.indexOf(oldKey);
  if (orderIdx >= 0) {
    const existingNewIdx = h.order.indexOf(newKey);
    if (existingNewIdx >= 0) {
      h.order.splice(orderIdx, 1);
    } else {
      h.order[orderIdx] = newKey;
    }
    changed = true;
  }
  if (oldKey in h.lastPaths) {
    if (!(newKey in h.lastPaths)) {
      h.lastPaths[newKey] = h.lastPaths[oldKey];
    }
    delete h.lastPaths[oldKey];
    changed = true;
  }
  return changed;
}

function findMatchingYamlIndex(
  yamlHosts: readonly HostsYamlEntry[],
  idOrUrl: { id?: string; hostId?: string; url?: string },
): number {
  const targetHostId = idOrUrl.hostId ?? (idOrUrl.id && isValidHostId(idOrUrl.id) ? idOrUrl.id : undefined);
  if (targetHostId) {
    const byId = yamlHosts.findIndex((y) => y.host_id === targetHostId);
    if (byId >= 0) return byId;
  }
  if (idOrUrl.id && idOrUrl.id.startsWith(UNVERIFIED_KEY_PREFIX)) {
    const rawUrl = idOrUrl.id.slice(UNVERIFIED_KEY_PREFIX.length);
    const byKeyUrl = yamlHosts.findIndex((y) => y.url === rawUrl);
    if (byKeyUrl >= 0) return byKeyUrl;
  }
  if (idOrUrl.url) {
    const norm = normOriginOrRaw(idOrUrl.url);
    const byUrl = yamlHosts.findIndex((y) => normOriginOrRaw(y.url) === norm);
    if (byUrl >= 0) return byUrl;
  }
  return -1;
}

/**
 * Load the combined desktop host list from shared `hosts.yaml` (remote hosts)
 * and `<userData>/prefs.json` (viewer choices & local loopback hosts).
 * Runs one-time read-only migration from legacy `hosts.json` if present.
 * Fails soft with `yamlError` when `hosts.yaml` is corrupt or unsupported —
 * never overwrites `hosts.yaml` and never writes `hosts.json`.
 */
export function loadHosts(dir: string, yamlPath?: string): HostList {
  const resolvedYamlPath = resolveYamlPath(yamlPath);
  migrateLegacyHostsJsonIfNeeded(dir, resolvedYamlPath);

  const viewerPrefs = loadHostViewerPrefs(dir);
  const yamlRes = loadHostsYaml(resolvedYamlPath);

  const localEntries: HostEntry[] = viewerPrefs.localHosts.map((local) => {
    const id = local.hostId ?? localHostKey(local.url);
    const accentColor = resolveInstanceColorToHex(local.instanceColor);
    const lastPath = viewerPrefs.lastPaths[id] ?? viewerPrefs.lastPaths[localHostKey(local.url)];
    return {
      id,
      ...(local.hostId ? { hostId: local.hostId, verified: true } : { verified: false }),
      name: local.name || fallbackDisplayLabel(local.url),
      url: local.url,
      ...(lastPath !== undefined ? { lastPath } : {}),
      ...(accentColor !== undefined ? { accentColor } : {}),
      ...(local.instanceColor !== undefined ? { instanceColor: local.instanceColor } : {}),
      ...(local.canonicalUrl !== undefined ? { canonicalUrl: local.canonicalUrl } : {}),
      isLocal: true,
    };
  });

  const selfHostIds = new Set<string>();
  const selfCanonicals = new Set<string>();
  for (const local of localEntries) {
    if (local.hostId) selfHostIds.add(local.hostId);
    if (local.canonicalUrl) selfCanonicals.add(normOriginOrRaw(local.canonicalUrl));
  }

  const remoteEntries: HostEntry[] = [];
  let defaultHostId: string | undefined;
  let yamlError: string | undefined;
  let legacyReviews: string[] | undefined;

  if (!yamlRes.ok) {
    yamlError = yamlRes.error;
  } else {
    const file = yamlRes.file;
    defaultHostId = file.default_host;
    const legacyNames = yamlRes.legacyImport?.legacyNamesByUrl ?? {};

    if (yamlRes.legacyImport) {
      const reviews: string[] = [];
      if (yamlRes.legacyImport.unresolvedDefaultName) {
        reviews.push(
          yamlRes.legacyImport.unresolvedDefaultUrl
            ? `Legacy default host "${yamlRes.legacyImport.unresolvedDefaultName}" (${yamlRes.legacyImport.unresolvedDefaultUrl}) needs verification before setting default_host.`
            : `Legacy default host "${yamlRes.legacyImport.unresolvedDefaultName}" could not be resolved to an HTTPS host.`,
        );
      }
      for (const skipped of yamlRes.legacyImport.skippedEntries) {
        reviews.push(`Skipped legacy host "${skipped.name}" (${skipped.url}): ${skipped.reason}.`);
      }
      if (reviews.length > 0) legacyReviews = reviews;
    }

    for (const y of file.hosts) {
      // Local deduplication: if a hosts.yaml entry matches the local loopback
      // host by verified host_id OR by advertised canonical HTTPS origin, keep
      // a single local loopback sidebar entry and merge canonical/default info.
      const matchedLocal = localEntries.find(
        (local) =>
          (y.host_id !== undefined && local.hostId === y.host_id) ||
          (local.canonicalUrl !== undefined && normOriginOrRaw(local.canonicalUrl) === y.url),
      );
      if (matchedLocal) {
        if (!matchedLocal.canonicalUrl) matchedLocal.canonicalUrl = y.url;
        if (y.host_id && file.default_host === y.host_id) {
          matchedLocal.isDefault = true;
        }
        continue;
      }

      const id = y.host_id ?? unverifiedHostKey(y.url);
      const cached = y.host_id ? file.cache?.[y.host_id] : undefined;
      const instanceColor = cached?.instance_color;
      const accentColor = resolveInstanceColorToHex(instanceColor);
      const unverifiedLabel = !y.host_id
        ? (viewerPrefs.unverifiedLabels?.[y.url] ?? legacyNames[y.url])
        : undefined;
      const name = cached?.name || unverifiedLabel || fallbackDisplayLabel(y.url);
      const lastPath =
        viewerPrefs.lastPaths[id] ??
        (y.host_id ? viewerPrefs.lastPaths[unverifiedHostKey(y.url)] : undefined);

      remoteEntries.push({
        id,
        ...(y.host_id ? { hostId: y.host_id, verified: true } : { verified: false }),
        name,
        url: y.url,
        ...(lastPath !== undefined ? { lastPath } : {}),
        ...(accentColor !== undefined ? { accentColor } : {}),
        ...(instanceColor !== undefined ? { instanceColor } : {}),
        isLocal: false,
        ...(y.host_id && file.default_host === y.host_id ? { isDefault: true } : {}),
      });
    }
  }

  // Apply viewer sidebar ordering from prefs.json while appending new entries
  // (e.g. added by CLI or local gridd) in deterministic order.
  const allById = new Map<string, HostEntry>();
  for (const h of localEntries) allById.set(h.id, h);
  for (const h of remoteEntries) allById.set(h.id, h);

  const ordered: HostEntry[] = [];
  const placed = new Set<string>();
  for (const key of viewerPrefs.order) {
    const entry = allById.get(key);
    if (entry && !placed.has(entry.id)) {
      ordered.push(entry);
      placed.add(entry.id);
    }
  }
  for (const h of localEntries) {
    if (!placed.has(h.id)) {
      ordered.push(h);
      placed.add(h.id);
    }
  }
  for (const h of remoteEntries) {
    if (!placed.has(h.id)) {
      ordered.push(h);
      placed.add(h.id);
    }
  }

  let activeId = viewerPrefs.activeKey;
  if (activeId !== null && !ordered.some((h) => h.id === activeId)) {
    activeId = ordered.length > 0 ? ordered[0].id : null;
  } else if (activeId === null && ordered.length > 0) {
    activeId = ordered[0].id;
  }

  return {
    version: 2,
    activeId,
    hosts: ordered,
    ...(defaultHostId !== undefined ? { defaultHostId } : {}),
    ...(yamlError !== undefined ? { yamlError } : {}),
    ...(viewerPrefs.retiredSshHosts && viewerPrefs.retiredSshHosts.length > 0
      ? { retiredSshHosts: viewerPrefs.retiredSshHosts }
      : {}),
    ...(legacyReviews !== undefined ? { legacyReviews } : {}),
  };
}

function listProjectionSignature(list: HostList): string {
  return JSON.stringify({
    activeId: list.activeId,
    defaultHostId: list.defaultHostId ?? null,
    yamlError: list.yamlError ?? null,
    hosts: list.hosts.map((h) => ({
      id: h.id,
      hostId: h.hostId ?? null,
      name: h.name,
      url: h.url,
      accentColor: h.accentColor ?? null,
      instanceColor: h.instanceColor ?? null,
      canonicalUrl: h.canonicalUrl ?? null,
      isLocal: Boolean(h.isLocal),
      isDefault: Boolean(h.isDefault),
    })),
  });
}

/**
 * Reconcile desktop host state against `hosts.yaml` (used on startup, focus,
 * `fs.watch` events, and demand). Computes `removedIds` against `previousList`
 * (when provided) and fails soft on corrupt/unsupported `hosts.yaml` without
 * modifying any file on disk.
 */
export function syncHostsWithYaml(
  dir: string,
  yamlPath: string,
  previousList?: HostList | null,
): SyncHostsResult {
  const nextList = loadHosts(dir, yamlPath);
  if (nextList.yamlError !== undefined) {
    return {
      list: previousList ?? nextList,
      changed: false,
      removedIds: [],
      yamlError: nextList.yamlError,
    };
  }
  const nextIds = new Set(nextList.hosts.map((h) => h.id));
  const removedIds = previousList
    ? previousList.hosts.filter((h) => !nextIds.has(h.id)).map((h) => h.id)
    : [];
  const changed =
    previousList != null
      ? listProjectionSignature(previousList) !== listProjectionSignature(nextList)
      : false;
  return { list: nextList, changed, removedIds };
}

/**
 * Validate + normalize, add to `hosts.yaml` (remote) or `prefs.json` (local
 * loopback), update viewer preferences (`activeKey` when `setActive !== false`,
 * `order`), and return the refreshed list. Never writes `hosts.json`.
 */
export function addHost(
  dir: string,
  name: string,
  urlInput: string,
  opts?: AddHostOptions,
): AddResult {
  const normalized = normalizeOrigin(urlInput);
  if (!normalized.ok) return normalized;

  const resolvedYamlPath = resolveYamlPath(opts?.yamlPath);
  const current = loadHosts(dir, resolvedYamlPath);

  let canonicalUrl: string | undefined;
  if (opts?.canonicalUrl !== undefined && opts.canonicalUrl.trim() !== "") {
    const normCanon = normalizeStrictOrigin(opts.canonicalUrl);
    if (normCanon.ok && !isLoopbackOrigin(normCanon.origin)) {
      canonicalUrl = normCanon.origin;
    }
  }

  const hostId = opts?.hostId && isValidHostId(opts.hostId) ? opts.hostId : undefined;
  const rawColor = opts?.instanceColor ?? opts?.accentColor;
  const instanceColor = normalizeInstanceColor(rawColor);
  const trimmedName = name.trim();
  const shouldActivate = opts?.setActive ?? true;

  // 1. Local loopback host → stored strictly in prefs.json (never hosts.yaml).
  if (isLoopbackOrigin(normalized.origin)) {
    const existingLocal = current.hosts.find(
      (h) =>
        h.isLocal &&
        (h.url === normalized.origin || (hostId !== undefined && h.hostId === hostId)),
    );
    if (existingLocal) {
      // Refresh local metadata and optionally activate.
      const key = hostId ?? existingLocal.hostId ?? localHostKey(normalized.origin);
      updateHostViewerPrefs(dir, (prefs) => {
        const entry = prefs.localHosts.find(
          (l) => l.url === normalized.origin || (hostId !== undefined && l.hostId === hostId),
        );
        if (entry) {
          if (hostId) {
            migrateViewerKey(prefs, localHostKey(entry.url), hostId);
            entry.hostId = hostId;
          }
          if (trimmedName) entry.name = trimmedName;
          if (instanceColor !== undefined) entry.instanceColor = instanceColor;
          if (canonicalUrl !== undefined) entry.canonicalUrl = canonicalUrl;
        }
        if (shouldActivate) prefs.activeKey = key;
        if (!prefs.order.includes(key)) prefs.order.push(key);
        return true;
      });
      const updated = loadHosts(dir, resolvedYamlPath);
      const host = updated.hosts.find((h) => h.id === key) ?? existingLocal;
      return { ok: true, list: updated, host };
    }

    const key = hostId ?? localHostKey(normalized.origin);
    updateHostViewerPrefs(dir, (prefs) => {
      prefs.localHosts.push({
        url: normalized.origin,
        ...(hostId ? { hostId } : {}),
        ...(trimmedName ? { name: trimmedName } : {}),
        ...(instanceColor !== undefined ? { instanceColor } : {}),
        ...(canonicalUrl !== undefined ? { canonicalUrl } : {}),
      });
      if (!prefs.order.includes(key)) prefs.order.push(key);
      if (shouldActivate) prefs.activeKey = key;
      return true;
    });
    const next = loadHosts(dir, resolvedYamlPath);
    const host = next.hosts.find((h) => h.id === key)!;
    return { ok: true, list: next, host };
  }

  // 2. Remote host → check local deduplication and identity collisions first.
  const localMatch = current.hosts.find(
    (h) =>
      h.isLocal &&
      ((hostId !== undefined && h.hostId === hostId) ||
        (h.canonicalUrl !== undefined &&
          (normOriginOrRaw(h.canonicalUrl) === normalized.origin ||
            (canonicalUrl !== undefined && normOriginOrRaw(h.canonicalUrl) === canonicalUrl)))),
  );
  if (localMatch) {
    return {
      ok: false,
      error: `Already registered as "${localMatch.name}" (${localMatch.url})`,
      ...(hostId
        ? {
            conflict: {
              url: normalized.origin,
              reportedHostId: hostId,
              existingHostId: localMatch.hostId,
              existingUrl: localMatch.url,
              reason: "matches_local" as const,
            },
          }
        : {}),
    };
  }

  // Check remote host_id / URL collisions inside hosts.yaml under .wlock.
  let conflictOut: HostIdConflict | undefined;
  let duplicateMsg: string | undefined;
  const yamlRes = mutateHostsYaml(resolvedYamlPath, (file) => {
    const byUrl = file.hosts.find((y) => y.url === normalized.origin);
    if (byUrl) {
      if (hostId && byUrl.host_id && byUrl.host_id !== hostId) {
        conflictOut = {
          url: normalized.origin,
          expectedHostId: byUrl.host_id,
          reportedHostId: hostId,
          reason: "mismatch",
        };
        duplicateMsg = `Host at ${normalized.origin} reported identity ${hostId}, expected ${byUrl.host_id}`;
        return false;
      }
      duplicateMsg = `Already registered (${byUrl.url})`;
      return false;
    }
    if (hostId) {
      const byId = file.hosts.find((y) => y.host_id === hostId);
      if (byId) {
        conflictOut = {
          url: normalized.origin,
          reportedHostId: hostId,
          existingHostId: hostId,
          existingUrl: byId.url,
          reason: "duplicate",
        };
        duplicateMsg = `Already registered as "${file.cache?.[hostId]?.name ?? byId.url}" (${byId.url})`;
        return false;
      }
    }
    file.hosts.push({
      url: normalized.origin,
      ...(hostId ? { host_id: hostId } : {}),
    });
    if (hostId) {
      setYamlCacheEntry(file, hostId, {
        ...(trimmedName ? { name: trimmedName } : {}),
        ...(instanceColor !== undefined ? { instanceColor } : {}),
      });
    }
    return true;
  });

  if (!yamlRes.ok) return yamlRes;
  if (duplicateMsg) {
    return { ok: false, error: duplicateMsg, ...(conflictOut ? { conflict: conflictOut } : {}) };
  }

  const key = hostId ?? unverifiedHostKey(normalized.origin);
  updateHostViewerPrefs(dir, (prefs) => {
    if (!prefs.order.includes(key)) prefs.order.push(key);
    if (shouldActivate) prefs.activeKey = key;
    if (!hostId && trimmedName) {
      prefs.unverifiedLabels = { ...(prefs.unverifiedLabels ?? {}), [normalized.origin]: trimmedName };
    }
    return true;
  });

  const next = loadHosts(dir, resolvedYamlPath);
  const host = next.hosts.find((h) => h.id === key);
  if (!host) {
    return { ok: false, error: "Host could not be loaded after save" };
  }
  return { ok: true, list: next, host };
}

/**
 * Verify a host against a live `/api/health` snapshot:
 * - Detects `host_id` mismatch (stops without overwriting `hosts.yaml` or `cache`).
 * - Detects `host_id` collision with another host or with the local host.
 * - Promotes an unverified entry (`unverified:<url>` / `local:<url>`) to its
 *   durable `host_<12>` key across `hosts.yaml` and `prefs.json`.
 * - Refreshes cached `name` and `instance_color`, including clearing removed
 *   values!
 */
export function reconcileHostHealth(
  dir: string,
  id: string,
  health: HostHealthSnapshot,
  yamlPath?: string,
): ReconcileHealthResult {
  const resolvedYamlPath = resolveYamlPath(yamlPath);
  const list = loadHosts(dir, resolvedYamlPath);
  const entry = list.hosts.find((h) => h.id === id);
  if (!entry) {
    return {
      ok: false,
      error: "Unknown host",
      conflict: {
        url: "",
        reportedHostId: health.hostId ?? "",
        reason: "mismatch",
      },
    };
  }

  const reportedHostId =
    health.hostId && isValidHostId(health.hostId) ? health.hostId : undefined;
  const resolvedName =
    health.instanceName?.trim() || shortHostLabel(health.hostname) || undefined;
  const resolvedColor =
    health.instanceColor !== undefined && health.instanceColor.trim() !== ""
      ? normalizeInstanceColor(health.instanceColor)
      : undefined;
  let resolvedCanonical: string | undefined;
  if (health.canonicalUrl !== undefined && health.canonicalUrl.trim() !== "") {
    const normCanon = normalizeStrictOrigin(health.canonicalUrl);
    if (normCanon.ok && !isLoopbackOrigin(normCanon.origin)) {
      resolvedCanonical = normCanon.origin;
    }
  }

  // 1. Local loopback host reconciliation.
  if (entry.isLocal) {
    if (entry.hostId && reportedHostId && entry.hostId !== reportedHostId) {
      return {
        ok: false,
        error: `Host at ${entry.url} reported identity ${reportedHostId}, expected ${entry.hostId}`,
        conflict: {
          url: entry.url,
          expectedHostId: entry.hostId,
          reportedHostId,
          reason: "mismatch",
        },
      };
    }

    let promotedFrom: string | undefined;
    let changed = false;
    const nextId = reportedHostId ?? entry.hostId ?? entry.id;

    updateHostViewerPrefs(dir, (prefs) => {
      const local = prefs.localHosts.find(
        (l) => l.url === entry.url || (entry.hostId !== undefined && l.hostId === entry.hostId),
      );
      if (!local) return false;

      if (reportedHostId && local.hostId !== reportedHostId) {
        const oldKey = local.hostId ?? localHostKey(local.url);
        local.hostId = reportedHostId;
        migrateViewerKey(prefs, oldKey, reportedHostId);
        promotedFrom = oldKey;
        changed = true;
      }
      if (resolvedName !== undefined && local.name !== resolvedName) {
        local.name = resolvedName;
        changed = true;
      } else if (resolvedName === undefined && local.name !== undefined) {
        delete local.name;
        changed = true;
      }
      if (resolvedColor !== undefined && local.instanceColor !== resolvedColor) {
        local.instanceColor = resolvedColor;
        changed = true;
      } else if (resolvedColor === undefined && local.instanceColor !== undefined) {
        delete local.instanceColor;
        changed = true;
      }
      if (health.canonicalUrl !== undefined) {
        if (resolvedCanonical !== undefined && local.canonicalUrl !== resolvedCanonical) {
          local.canonicalUrl = resolvedCanonical;
          changed = true;
        } else if (resolvedCanonical === undefined && local.canonicalUrl !== undefined) {
          delete local.canonicalUrl;
          changed = true;
        }
      }
      return changed;
    });

    const nextList = loadHosts(dir, resolvedYamlPath);
    const nextHost = nextList.hosts.find((h) => h.id === nextId) ?? entry;
    return {
      ok: true,
      list: nextList,
      host: nextHost,
      id: nextHost.id,
      ...(promotedFrom ? { promotedFrom } : {}),
      changed,
    };
  }

  // 2. Remote host reconciliation: stop on ID mismatch!
  if (entry.hostId && reportedHostId && entry.hostId !== reportedHostId) {
    return {
      ok: false,
      error: `Host at ${entry.url} reported identity ${reportedHostId}, expected ${entry.hostId}`,
      conflict: {
        url: entry.url,
        expectedHostId: entry.hostId,
        reportedHostId,
        reason: "mismatch",
      },
    };
  }

  // Check collision against local host when promoting an unverified remote entry.
  if (!entry.hostId && reportedHostId) {
    const localCollision = list.hosts.find((h) => h.isLocal && h.hostId === reportedHostId);
    if (localCollision) {
      return {
        ok: false,
        error: `Host at ${entry.url} has the same identity (${reportedHostId}) as local host ${localCollision.url}`,
        conflict: {
          url: entry.url,
          reportedHostId,
          existingHostId: localCollision.hostId,
          existingUrl: localCollision.url,
          reason: "matches_local",
        },
      };
    }
  }

  let conflictOut: HostIdConflict | undefined;
  let yamlChanged = false;
  let promotedFrom: string | undefined;
  const effectiveHostId = reportedHostId ?? entry.hostId;

  const yamlRes = mutateHostsYaml(resolvedYamlPath, (file) => {
    const idx = findMatchingYamlIndex(file.hosts, entry);
    if (idx < 0) return false;
    const target = file.hosts[idx];

    if (target.host_id && reportedHostId && target.host_id !== reportedHostId) {
      conflictOut = {
        url: target.url,
        expectedHostId: target.host_id,
        reportedHostId,
        reason: "mismatch",
      };
      return false;
    }

    if (!target.host_id && reportedHostId) {
      const other = file.hosts.find((y, i) => i !== idx && y.host_id === reportedHostId);
      if (other) {
        conflictOut = {
          url: target.url,
          reportedHostId,
          existingHostId: reportedHostId,
          existingUrl: other.url,
          reason: "duplicate",
        };
        return false;
      }
      promotedFrom = unverifiedHostKey(target.url);
      target.host_id = reportedHostId;
      yamlChanged = true;
    }

    const cacheId = target.host_id;
    if (cacheId) {
      if (
        setYamlCacheEntry(file, cacheId, {
          name: resolvedName,
          instanceColor: resolvedColor,
        })
      ) {
        yamlChanged = true;
      }
    }
    return yamlChanged;
  });

  if (conflictOut) {
    return {
      ok: false,
      error:
        conflictOut.reason === "mismatch"
          ? `Host at ${conflictOut.url} reported identity ${conflictOut.reportedHostId}, expected ${conflictOut.expectedHostId}`
          : `Host identity ${conflictOut.reportedHostId} is already registered at ${conflictOut.existingUrl}`,
      conflict: conflictOut,
    };
  }
  if (!yamlRes.ok) {
    // Keep going fail-soft if hosts.yaml became unreadable mid-probe.
    return {
      ok: true,
      list,
      host: entry,
      id: entry.id,
      changed: false,
    };
  }

  let prefsChanged = false;
  if (promotedFrom && effectiveHostId) {
    updateHostViewerPrefs(dir, (prefs) => {
      const moved = migrateViewerKey(prefs, promotedFrom!, effectiveHostId);
      let droppedLabel = false;
      if (prefs.unverifiedLabels && entry.url in prefs.unverifiedLabels) {
        delete prefs.unverifiedLabels[entry.url];
        droppedLabel = true;
      }
      prefsChanged = moved || droppedLabel;
      return prefsChanged;
    });
  } else if (!effectiveHostId && resolvedName) {
    // Unverified host with no host_id reported (older server): update display hint only.
    updateHostViewerPrefs(dir, (prefs) => {
      if (prefs.unverifiedLabels?.[entry.url] === resolvedName) return false;
      prefs.unverifiedLabels = { ...(prefs.unverifiedLabels ?? {}), [entry.url]: resolvedName };
      prefsChanged = true;
      return true;
    });
  }

  const nextId = effectiveHostId ?? entry.id;
  const nextList = loadHosts(dir, resolvedYamlPath);
  const nextHost = nextList.hosts.find((h) => h.id === nextId) ?? entry;
  return {
    ok: true,
    list: nextList,
    host: nextHost,
    id: nextHost.id,
    ...(promotedFrom ? { promotedFrom } : {}),
    changed: yamlChanged || prefsChanged,
  };
}

/**
 * Explicitly replace a host's verified `host_id` after the user confirms a
 * `host_id_mismatch` conflict. Clears `default_host` when it referenced the
 * superseded ID (never silently retargets the CLI default), updates `cache`,
 * and migrates viewer prefs (`activeKey`, `order`, `lastPaths`) to the new ID.
 */
export function replaceHostIdentity(
  dir: string,
  id: string,
  health: HostHealthSnapshot,
  yamlPath?: string,
): { ok: true; list: HostList; host: HostEntry; previousId: string } | { ok: false; error: string } {
  if (!health.hostId || !isValidHostId(health.hostId)) {
    return { ok: false, error: "Invalid replacement host_id" };
  }
  const newHostId = health.hostId;
  const resolvedYamlPath = resolveYamlPath(yamlPath);
  const list = loadHosts(dir, resolvedYamlPath);
  const entry = list.hosts.find((h) => h.id === id);
  if (!entry) return { ok: false, error: "Unknown host" };

  const resolvedName = health.instanceName?.trim() || shortHostLabel(health.hostname) || undefined;
  const resolvedColor =
    health.instanceColor !== undefined && health.instanceColor.trim() !== ""
      ? normalizeInstanceColor(health.instanceColor)
      : undefined;

  if (entry.isLocal) {
    updateHostViewerPrefs(dir, (prefs) => {
      const local = prefs.localHosts.find((l) => l.url === entry.url);
      if (!local) return false;
      const oldKey = local.hostId ?? localHostKey(local.url);
      local.hostId = newHostId;
      if (resolvedName !== undefined) local.name = resolvedName;
      else delete local.name;
      if (resolvedColor !== undefined) local.instanceColor = resolvedColor;
      else delete local.instanceColor;
      migrateViewerKey(prefs, oldKey, newHostId);
      return true;
    });
    const nextList = loadHosts(dir, resolvedYamlPath);
    const nextHost = nextList.hosts.find((h) => h.id === newHostId);
    if (!nextHost) return { ok: false, error: "Failed to reload local host" };
    return { ok: true, list: nextList, host: nextHost, previousId: id };
  }

  let collisionError: string | undefined;
  const yamlRes = mutateHostsYaml(resolvedYamlPath, (file) => {
    const idx = findMatchingYamlIndex(file.hosts, entry);
    if (idx < 0) return false;
    const collision = file.hosts.find((y, i) => i !== idx && y.host_id === newHostId);
    if (collision) {
      collisionError = `Host identity ${newHostId} is already registered at ${collision.url}`;
      return false;
    }
    const oldHostId = file.hosts[idx].host_id;
    file.hosts[idx].host_id = newHostId;
    if (oldHostId && file.default_host === oldHostId) {
      delete file.default_host;
    }
    if (oldHostId) {
      pruneYamlCache(file, oldHostId);
    }
    setYamlCacheEntry(file, newHostId, {
      name: resolvedName,
      instanceColor: resolvedColor,
    });
    return true;
  });

  if (collisionError) return { ok: false, error: collisionError };
  if (!yamlRes.ok) return yamlRes;

  updateHostViewerPrefs(dir, (prefs) => {
    const moved = migrateViewerKey(prefs, id, newHostId);
    let droppedLabel = false;
    if (prefs.unverifiedLabels && entry.url in prefs.unverifiedLabels) {
      delete prefs.unverifiedLabels[entry.url];
      droppedLabel = true;
    }
    return moved || droppedLabel;
  });

  const nextList = loadHosts(dir, resolvedYamlPath);
  const nextHost = nextList.hosts.find((h) => h.id === newHostId);
  if (!nextHost) return { ok: false, error: "Failed to reload replaced host" };
  return { ok: true, list: nextList, host: nextHost, previousId: id };
}

/**
 * Remove a host by id. Removes remote entries from `hosts.yaml` (clearing
 * `default_host` when it matched and pruning `cache`), or local loopback
 * entries from `prefs.json`. Updates viewer active selection and order.
 */
export function removeHost(dir: string, id: string, yamlPath?: string): HostList {
  const resolvedYamlPath = resolveYamlPath(yamlPath);
  const list = loadHosts(dir, resolvedYamlPath);
  const target = list.hosts.find((h) => h.id === id);
  if (!target) return list;

  if (!target.isLocal) {
    mutateHostsYaml(resolvedYamlPath, (file) => {
      const idx = findMatchingYamlIndex(file.hosts, target);
      if (idx < 0) return false;
      const [removed] = file.hosts.splice(idx, 1);
      if (removed?.host_id) {
        if (file.default_host === removed.host_id) {
          delete file.default_host;
        }
        pruneYamlCache(file, removed.host_id);
      }
      return true;
    });
  }

  updateHostViewerPrefs(dir, (prefs) => {
    if (target.isLocal) {
      prefs.localHosts = prefs.localHosts.filter(
        (l) => l.url !== target.url && (target.hostId === undefined || l.hostId !== target.hostId),
      );
    }
    prefs.order = prefs.order.filter((k) => k !== id);
    delete prefs.lastPaths[id];
    if (prefs.unverifiedLabels && target.url in prefs.unverifiedLabels) {
      delete prefs.unverifiedLabels[target.url];
    }
    if (prefs.activeKey === id) {
      const remaining = list.hosts.filter((h) => h.id !== id);
      prefs.activeKey = remaining.length > 0 ? remaining[0].id : null;
    }
    return true;
  });

  return loadHosts(dir, resolvedYamlPath);
}

/** Persist active host viewer choice in `prefs.json` (never mutates `hosts.yaml` or `default_host`). */
export function setActiveHost(dir: string, id: string, yamlPath?: string): HostList {
  const resolvedYamlPath = resolveYamlPath(yamlPath);
  const list = loadHosts(dir, resolvedYamlPath);
  if (!list.hosts.some((h) => h.id === id)) return list;
  updateHostViewerPrefs(dir, (prefs) => {
    if (prefs.activeKey === id) return false;
    prefs.activeKey = id;
    return true;
  });
  return loadHosts(dir, resolvedYamlPath);
}

/**
 * Record the last-visited SPA path for a host in `prefs.json`.
 * Unknown id or unchanged value is a no-op (nothing written).
 */
export function setHostLastPath(
  dir: string,
  id: string,
  lastPath: string,
  yamlPath?: string,
): HostList {
  const resolvedYamlPath = resolveYamlPath(yamlPath);
  const list = loadHosts(dir, resolvedYamlPath);
  const entry = list.hosts.find((h) => h.id === id);
  if (!entry || entry.lastPath === lastPath) return list;
  if (!lastPath.startsWith("/") || lastPath.startsWith("//")) return list;
  updateHostViewerPrefs(dir, (prefs) => {
    if (prefs.lastPaths[id] === lastPath) return false;
    prefs.lastPaths[id] = lastPath;
    return true;
  });
  return loadHosts(dir, resolvedYamlPath);
}

/**
 * Update a host's cached display name (e.g. after editing `instance_name` on
 * that host's Settings API). Never changes routing or `default_host`.
 */
export function setHostName(
  dir: string,
  id: string,
  name: string,
  yamlPath?: string,
): HostList {
  const resolvedYamlPath = resolveYamlPath(yamlPath);
  const list = loadHosts(dir, resolvedYamlPath);
  const trimmed = name.trim();
  const entry = list.hosts.find((h) => h.id === id);
  if (!entry || trimmed === "" || entry.name === trimmed) return list;

  if (entry.isLocal) {
    updateHostViewerPrefs(dir, (prefs) => {
      const local = prefs.localHosts.find((l) => l.url === entry.url);
      if (!local || local.name === trimmed) return false;
      local.name = trimmed;
      return true;
    });
  } else if (entry.hostId) {
    mutateHostsYaml(resolvedYamlPath, (file) =>
      setYamlCacheEntry(file, entry.hostId!, {
        name: trimmed,
        instanceColor: file.cache?.[entry.hostId!]?.instance_color,
      }),
    );
  } else {
    updateHostViewerPrefs(dir, (prefs) => {
      prefs.unverifiedLabels = { ...(prefs.unverifiedLabels ?? {}), [entry.url]: trimmed };
      return true;
    });
  }
  return loadHosts(dir, resolvedYamlPath);
}

/**
 * Refresh a host's cached display name from live SPA identity reports or
 * `/api/health`. Updates `hosts.yaml` `cache[host_id].name` (or `prefs.json`
 * for local / unverified hosts).
 */
export function refreshCachedHostName(
  dir: string,
  id: string,
  reportedName: string,
  yamlPath?: string,
  _opts?: RefreshHostNameOptions,
): RefreshHostNameResult {
  const resolvedYamlPath = resolveYamlPath(yamlPath);
  const list = loadHosts(dir, resolvedYamlPath);
  const entry = list.hosts.find((h) => h.id === id);
  if (!entry) return { list, name: "", changed: false };
  const trimmed = reportedName.trim();
  if (trimmed === "" || entry.name === trimmed) {
    return { list, name: entry.name, changed: false };
  }
  const next = setHostName(dir, id, trimmed, resolvedYamlPath);
  const updated = next.hosts.find((h) => h.id === id);
  return {
    list: next,
    name: updated?.name ?? trimmed,
    changed: updated !== undefined && updated.name !== entry.name,
  };
}

/**
 * Re-point a host registration at a new origin, dropping `lastPath`.
 * Remote→remote updates `hosts.yaml` in place (preserving `host_id`,
 * `default_host`, and `cache`). Remote→loopback removes from `hosts.yaml` and
 * moves to `prefs.json` `localHosts`; loopback→remote moves into `hosts.yaml`.
 */
export function setHostUrl(
  dir: string,
  id: string,
  origin: string,
  yamlPath?: string,
): HostList {
  const norm = normalizeOrigin(origin);
  if (!norm.ok) return loadHosts(dir, yamlPath);
  const nextOrigin = norm.origin;

  const resolvedYamlPath = resolveYamlPath(yamlPath);
  const list = loadHosts(dir, resolvedYamlPath);
  const entry = list.hosts.find((h) => h.id === id);
  if (!entry || entry.url === nextOrigin) return list;

  const wasLocal = Boolean(entry.isLocal);
  const nowLocal = isLoopbackOrigin(nextOrigin);

  if (!wasLocal && !nowLocal) {
    const res = mutateHostsYaml(resolvedYamlPath, (file) => {
      const idx = findMatchingYamlIndex(file.hosts, entry);
      if (idx < 0) return false;
      if (file.hosts.some((y, i) => i !== idx && y.url === nextOrigin)) {
        throw new Error(`Duplicate host URL ${nextOrigin}`);
      }
      file.hosts[idx].url = nextOrigin;
      return true;
    });
    if (!res.ok) return list;
    updateHostViewerPrefs(dir, (prefs) => {
      let changed = false;
      if (!entry.hostId) {
        const oldKey = unverifiedHostKey(entry.url);
        const newKey = unverifiedHostKey(nextOrigin);
        if (migrateViewerKey(prefs, oldKey, newKey)) changed = true;
        if (prefs.unverifiedLabels && entry.url in prefs.unverifiedLabels) {
          prefs.unverifiedLabels[nextOrigin] = prefs.unverifiedLabels[entry.url];
          delete prefs.unverifiedLabels[entry.url];
          changed = true;
        }
        if (newKey in prefs.lastPaths) {
          delete prefs.lastPaths[newKey];
          changed = true;
        }
      } else if (entry.id in prefs.lastPaths) {
        delete prefs.lastPaths[entry.id];
        changed = true;
      }
      return changed;
    });
  } else if (!wasLocal && nowLocal) {
    mutateHostsYaml(resolvedYamlPath, (file) => {
      const idx = findMatchingYamlIndex(file.hosts, entry);
      if (idx < 0) return false;
      const [removed] = file.hosts.splice(idx, 1);
      if (removed?.host_id) {
        if (file.default_host === removed.host_id) delete file.default_host;
        pruneYamlCache(file, removed.host_id);
      }
      return true;
    });
    updateHostViewerPrefs(dir, (prefs) => {
      const newKey = entry.hostId ?? localHostKey(nextOrigin);
      if (!prefs.localHosts.some((l) => l.url === nextOrigin)) {
        prefs.localHosts.push({
          url: nextOrigin,
          ...(entry.hostId ? { hostId: entry.hostId } : {}),
          ...(entry.name ? { name: entry.name } : {}),
          ...(entry.instanceColor ? { instanceColor: entry.instanceColor } : {}),
        });
      }
      migrateViewerKey(prefs, entry.id, newKey);
      delete prefs.lastPaths[newKey];
      return true;
    });
  } else if (wasLocal && !nowLocal) {
    const res = mutateHostsYaml(resolvedYamlPath, (file) => {
      if (file.hosts.some((y) => y.url === nextOrigin)) {
        throw new Error(`Duplicate host URL ${nextOrigin}`);
      }
      file.hosts.push({
        url: nextOrigin,
        ...(entry.hostId ? { host_id: entry.hostId } : {}),
      });
      if (entry.hostId) {
        setYamlCacheEntry(file, entry.hostId, {
          name: entry.name,
          instanceColor: entry.instanceColor,
        });
      }
      return true;
    });
    if (!res.ok) return list;
    updateHostViewerPrefs(dir, (prefs) => {
      const newKey = entry.hostId ?? unverifiedHostKey(nextOrigin);
      prefs.localHosts = prefs.localHosts.filter((l) => l.url !== entry.url);
      migrateViewerKey(prefs, entry.id, newKey);
      delete prefs.lastPaths[newKey];
      return true;
    });
  } else {
    // local -> local (e.g. stale port fix)
    updateHostViewerPrefs(dir, (prefs) => {
      const local = prefs.localHosts.find((l) => l.url === entry.url);
      if (!local) return false;
      const oldKey = local.hostId ?? localHostKey(local.url);
      local.url = nextOrigin;
      const newKey = local.hostId ?? localHostKey(nextOrigin);
      migrateViewerKey(prefs, oldKey, newKey);
      delete prefs.lastPaths[newKey];
      return true;
    });
  }

  return loadHosts(dir, resolvedYamlPath);
}

/**
 * In-place verified host URL migration (used for `*.ts.net` auto-switch and
 * Settings `Edit URL` / `Use this URL`):
 * - When `expectedHealthHostId` is provided and the entry is verified, requires
 *   the target address to report the SAME `host_id` before accepting the change.
 * - Updates `hosts.yaml` under `.wlock`, preserving `host_id`, `default_host`,
 *   `cache`, `lastPath`, and sidebar order while rejecting collisions.
 */
export function migrateHostUrl(
  dir: string,
  id: string,
  newOrigin: string,
  yamlPath?: string,
  canonicalUrl?: string,
  reportedHostId?: string,
): MigrateUrlResult {
  const normNew = normalizeOrigin(newOrigin);
  if (!normNew.ok) return normNew;

  let nextCanonical: string | undefined;
  if (canonicalUrl !== undefined && canonicalUrl.trim() !== "") {
    const normCanon = normalizeStrictOrigin(canonicalUrl);
    if (!normCanon.ok) return normCanon;
    if (!isLoopbackOrigin(normCanon.origin)) nextCanonical = normCanon.origin;
  }

  const resolvedYamlPath = resolveYamlPath(yamlPath);
  const list = loadHosts(dir, resolvedYamlPath);
  const entry = list.hosts.find((h) => h.id === id);
  if (!entry) return { ok: false, error: "Unknown host" };

  // Identity guard: verify the same host_id before accepting an address change.
  if (entry.hostId && reportedHostId && isValidHostId(reportedHostId) && reportedHostId !== entry.hostId) {
    return {
      ok: false,
      error: `Refusing address change: ${normNew.origin} reported identity ${reportedHostId}, expected ${entry.hostId}`,
      conflict: {
        url: normNew.origin,
        expectedHostId: entry.hostId,
        reportedHostId,
        reason: "mismatch",
      },
    };
  }

  for (const other of list.hosts) {
    if (other.id === entry.id) continue;
    if (
      normOriginOrRaw(other.url) === normNew.origin ||
      (other.canonicalUrl !== undefined && normOriginOrRaw(other.canonicalUrl) === normNew.origin)
    ) {
      return { ok: false, error: `Already registered as "${other.name}" (${other.url})` };
    }
  }

  if (entry.url === normNew.origin && (!nextCanonical || entry.canonicalUrl === nextCanonical)) {
    return { ok: true, list, changed: false, host: entry };
  }

  if (entry.isLocal && isLoopbackOrigin(normNew.origin)) {
    updateHostViewerPrefs(dir, (prefs) => {
      const local = prefs.localHosts.find((l) => l.url === entry.url);
      if (!local) return false;
      const oldKey = local.hostId ?? localHostKey(local.url);
      local.url = normNew.origin;
      if (nextCanonical !== undefined) local.canonicalUrl = nextCanonical;
      const newKey = local.hostId ?? localHostKey(normNew.origin);
      migrateViewerKey(prefs, oldKey, newKey);
      return true;
    });
    const nextList = loadHosts(dir, resolvedYamlPath);
    const updated = nextList.hosts.find((h) => h.url === normNew.origin) ?? entry;
    return { ok: true, list: nextList, changed: true, host: updated };
  }

  if (isLoopbackOrigin(normNew.origin)) {
    const nextList = setHostUrl(dir, id, normNew.origin, resolvedYamlPath);
    const updated = nextList.hosts.find((h) => h.url === normNew.origin);
    if (!updated) return { ok: false, error: "Could not migrate host URL" };
    return { ok: true, list: nextList, changed: true, host: updated };
  }

  const verifiedId =
    entry.hostId ?? (reportedHostId && isValidHostId(reportedHostId) ? reportedHostId : undefined);
  const yamlRes = mutateHostsYaml(resolvedYamlPath, (file) => {
    const yamlIdx = findMatchingYamlIndex(file.hosts, entry);
    for (let i = 0; i < file.hosts.length; i++) {
      if (i === yamlIdx) continue;
      if (file.hosts[i].url === normNew.origin) {
        throw new Error(`Already registered (${file.hosts[i].url})`);
      }
      if (verifiedId && file.hosts[i].host_id === verifiedId) {
        throw new Error(`Already registered (${file.hosts[i].url})`);
      }
    }
    if (yamlIdx >= 0) {
      file.hosts[yamlIdx].url = normNew.origin;
      if (verifiedId && !file.hosts[yamlIdx].host_id) {
        file.hosts[yamlIdx].host_id = verifiedId;
      }
      return true;
    }
    file.hosts.push({
      url: normNew.origin,
      ...(verifiedId ? { host_id: verifiedId } : {}),
    });
    return true;
  });
  if (!yamlRes.ok) return yamlRes;

  const newKey = verifiedId ?? unverifiedHostKey(normNew.origin);
  if (entry.id !== newKey) {
    updateHostViewerPrefs(dir, (prefs) => {
      const moved = migrateViewerKey(prefs, entry.id, newKey);
      let movedLabel = false;
      if (prefs.unverifiedLabels && entry.url in prefs.unverifiedLabels) {
        if (!verifiedId) prefs.unverifiedLabels[normNew.origin] = prefs.unverifiedLabels[entry.url];
        delete prefs.unverifiedLabels[entry.url];
        movedLabel = true;
      }
      return moved || movedLabel;
    });
  }

  const nextList = loadHosts(dir, resolvedYamlPath);
  const updated = nextList.hosts.find((h) => h.id === newKey) ?? entry;
  return { ok: true, list: nextList, changed: true, host: updated };
}

/**
 * Record or clear a local host's advertised canonical HTTPS URL (used for
 * local deduplication against `hosts.yaml` and cross-host Tab links).
 * Passing `""` clears `canonicalUrl`.
 */
export function setHostCanonicalUrl(
  dir: string,
  id: string,
  canonicalUrl: string,
  yamlPath?: string,
): HostList {
  const resolvedYamlPath = resolveYamlPath(yamlPath);
  const list = loadHosts(dir, resolvedYamlPath);
  const entry = list.hosts.find((h) => h.id === id);
  if (!entry) return list;

  const trimmed = canonicalUrl.trim();
  let nextCanonical: string | undefined;
  if (trimmed !== "") {
    const norm = normalizeStrictOrigin(trimmed);
    if (!norm.ok || isLoopbackOrigin(norm.origin)) return list;
    nextCanonical = norm.origin;
  }

  if (entry.isLocal) {
    if (entry.canonicalUrl === nextCanonical) return list;
    updateHostViewerPrefs(dir, (prefs) => {
      const local = prefs.localHosts.find((l) => l.url === entry.url);
      if (!local || local.canonicalUrl === nextCanonical) return false;
      if (nextCanonical === undefined) delete local.canonicalUrl;
      else local.canonicalUrl = nextCanonical;
      return true;
    });
    return loadHosts(dir, resolvedYamlPath);
  }

  // Remote hosts store their canonical URL as `url` in hosts.yaml; no separate field.
  return list;
}

/**
 * Record or clear a host's cached instance color (`""` clears!).
 * Updates `hosts.yaml` `cache[host_id].instance_color` for verified remote
 * hosts or `prefs.json` for local hosts.
 */
export function setHostAccentColor(
  dir: string,
  id: string,
  accentColor: string,
  yamlPath?: string,
): HostList {
  const resolvedYamlPath = resolveYamlPath(yamlPath);
  const list = loadHosts(dir, resolvedYamlPath);
  const entry = list.hosts.find((h) => h.id === id);
  if (!entry) return list;

  const trimmed = accentColor.trim();
  const nextInstanceColor = trimmed === "" ? undefined : normalizeInstanceColor(trimmed);
  if (trimmed !== "" && nextInstanceColor === undefined) return list;
  if (entry.instanceColor === nextInstanceColor) return list;

  if (entry.isLocal) {
    updateHostViewerPrefs(dir, (prefs) => {
      const local = prefs.localHosts.find((l) => l.url === entry.url);
      if (!local || local.instanceColor === nextInstanceColor) return false;
      if (nextInstanceColor === undefined) delete local.instanceColor;
      else local.instanceColor = nextInstanceColor;
      return true;
    });
  } else if (entry.hostId) {
    mutateHostsYaml(resolvedYamlPath, (file) =>
      setYamlCacheEntry(file, entry.hostId!, {
        name: file.cache?.[entry.hostId!]?.name,
        instanceColor: nextInstanceColor,
      }),
    );
  }
  return loadHosts(dir, resolvedYamlPath);
}

/**
 * Move a host to `toIndex` in the viewer's sidebar / accelerator order
 * (`prefs.json`). Never modifies `hosts.yaml` or `default_host`.
 */
export function moveHost(
  dir: string,
  id: string,
  toIndex: number,
  yamlPath?: string,
): HostList {
  const resolvedYamlPath = resolveYamlPath(yamlPath);
  const list = loadHosts(dir, resolvedYamlPath);
  const from = list.hosts.findIndex((h) => h.id === id);
  if (from === -1) return list;
  const to = Math.min(Math.max(toIndex, 0), list.hosts.length - 1);
  if (to === from) return list;
  const order = list.hosts.map((h) => h.id);
  const [moved] = order.splice(from, 1);
  order.splice(to, 0, moved);
  updateHostViewerPrefs(dir, (prefs) => {
    prefs.order = order;
    return true;
  });
  return loadHosts(dir, resolvedYamlPath);
}

/** Dismiss one (or all, when `target` is omitted) retired SSH host notice in `prefs.json`. */
export function dismissRetiredSshHost(
  dir: string,
  target?: string,
  yamlPath?: string,
): HostList {
  updateHostViewerPrefs(dir, (prefs) => {
    if (!prefs.retiredSshHosts || prefs.retiredSshHosts.length === 0) return false;
    if (target === undefined || target === "") {
      delete prefs.retiredSshHosts;
      return true;
    }
    const next = prefs.retiredSshHosts.filter((n) => n.target !== target);
    if (next.length === prefs.retiredSshHosts.length) return false;
    if (next.length === 0) delete prefs.retiredSshHosts;
    else prefs.retiredSshHosts = next;
    return true;
  });
  return loadHosts(dir, resolveYamlPath(yamlPath));
}

/**
 * Resolve the host to load at startup / after a mutation: the active entry,
 * falling back to the first host when `activeId` dangles, `null` when empty.
 */
export function resolveActiveHost(list: HostList): HostEntry | null {
  if (list.hosts.length === 0) return null;
  return list.hosts.find((h) => h.id === list.activeId) ?? list.hosts[0];
}

/** Resolve which entry owns a displayed origin (preferring active on tie). */
export function findHostByOrigin(list: HostList, origin: string): HostEntry | null {
  const norm = normOriginOrRaw(origin);
  const matches = list.hosts.filter((h) => normOriginOrRaw(h.url) === norm);
  return matches.find((h) => h.id === list.activeId) ?? matches[0] ?? null;
}

/**
 * Match any existing host whose normalized `url`, `canonicalUrl`, or verified
 * `hostId` matches the candidate (preferring `activeId` on tie).
 */
export function findHostByIdentity(
  list: HostList,
  origin: string,
  canonicalUrl?: string,
  hostId?: string,
): HostEntry | null {
  if (hostId && isValidHostId(hostId)) {
    const byId = list.hosts.find((h) => h.hostId === hostId || h.id === hostId);
    if (byId) return byId;
  }

  const candidates = new Set<string>();
  const normOrigin = normalizeStrictOrigin(origin);
  if (normOrigin.ok) candidates.add(normOrigin.origin);
  if (canonicalUrl !== undefined && canonicalUrl.trim() !== "") {
    const normCanon = normalizeStrictOrigin(canonicalUrl);
    if (normCanon.ok) candidates.add(normCanon.origin);
  }
  if (candidates.size === 0) return null;

  const matches = list.hosts.filter((h) => {
    if (candidates.has(normOriginOrRaw(h.url))) return true;
    if (h.canonicalUrl && candidates.has(normOriginOrRaw(h.canonicalUrl))) return true;
    return false;
  });
  return matches.find((h) => h.id === list.activeId) ?? matches[0] ?? null;
}

export interface HostInfo {
  id: string;
  name: string;
  url: string;
  active: boolean;
  /** Durable verified `host_<12>` when verified. */
  hostId?: string;
  /** True when `hostId` is verified; false for unverified offline entries. */
  verified?: boolean;
  /** True when this host is the CLI `default_host` in `hosts.yaml`. */
  isDefault?: boolean;
  /** Resolved hex accent color (`#…`), when known. */
  accentColor?: string;
  /** Raw `instance_color` token (`blue-3` or `#…`), when known. */
  instanceColor?: string;
  /** Canonical externally-reachable URL reported by the host, when known. */
  canonicalUrl?: string;
  /** Cached waiting-agent count from the view registry (joined by main.ts). */
  waiting?: number;
  /** Nameplate preview fields reported by the host's SPA (joined by main.ts). */
  machine?: string;
  os?: string;
  agents?: number;
  /** True on the entry for the host the asking view shows (joined by main.ts). */
  current?: boolean;
}

/**
 * Read-only projection of the list for the `servers:list` and `hosts:list`
 * IPC surfaces: every entry plus an `active` flag derived via `resolveActiveHost`.
 */
export function hostInfos(list: HostList): HostInfo[] {
  const activeId = resolveActiveHost(list)?.id ?? null;
  return list.hosts.map(
    ({ id, hostId, verified, isDefault, name, url, accentColor, instanceColor, canonicalUrl }) => ({
      id,
      name,
      url,
      active: id === activeId,
      ...(hostId !== undefined ? { hostId } : {}),
      ...(verified !== undefined ? { verified } : {}),
      ...(isDefault ? { isDefault: true } : {}),
      ...(accentColor !== undefined ? { accentColor } : {}),
      ...(instanceColor !== undefined ? { instanceColor } : {}),
      ...(canonicalUrl !== undefined ? { canonicalUrl } : {}),
    }),
  );
}
