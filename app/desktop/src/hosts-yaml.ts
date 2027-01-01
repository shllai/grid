/**
 * Direct on-disk store for `~/.config/grid/hosts.yaml` (schema version 2).
 *
 * Deliberately electron-free with zero runtime dependencies — mirrors Go's
 * `app/backend/internal/hosts` and `app/backend/internal/apphome` contracts so
 * Desktop Shell, `grid hosts` CLI, and the local `gridd` read and write one
 * shared host registry without requiring a running daemon.
 *
 * Schema version 2 (`docs/specs/hosts.md#shared-registry-format-version-2`):
 *   version: 2
 *   hosts:
 *     - url: https://grid-build.tail1234.ts.net
 *       host_id: host_y8m4k2qx7n3p
 *   default_host: host_y8m4k2qx7n3p
 *   cache:
 *     host_y8m4k2qx7n3p:
 *       name: Build
 *       instance_color: blue-3
 *
 * Legacy version 1 files are imported safely in memory (preserving direct HTTPS
 * entries as unverified and surfacing unresolved defaults / non-HTTPS entries
 * for review). Unsupported versions (e.g. version 3) and malformed or
 * credential-bearing files fail closed and are never silently overwritten.
 */
import { randomBytes } from "node:crypto";
import {
  closeSync,
  constants,
  existsSync,
  mkdirSync,
  openSync,
  readFileSync,
  renameSync,
  rmSync,
  statSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import os from "node:os";
import { basename, dirname, join } from "node:path";
import { isValidPublicId } from "./grid-v2-contract";
import { isValidInstanceColor, normalizeInstanceColor } from "./host-colors";
import { isLoopbackOrigin } from "./recover";

export const HOSTS_YAML_VERSION = 2;
export const HOSTS_YAML_LEGACY_VERSION = 1;
export const HOSTS_YAML_MAX_NAME_LENGTH = 64;

const LEGACY_HOST_NAME_PATTERN = /^[A-Za-z0-9_][A-Za-z0-9_-]{0,63}$/;
const WHITESPACE_OR_CONTROL = /[\s\x00-\x1f\x7f]/;
const CONTROL_CHARS = /[\x00-\x1f\x7f]/;
const BARE_TSNET_PATTERN = /^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*\.ts\.net$/i;
const TMP_WRITE_ATTEMPTS = 16;

export const WLOCK_SUFFIX = ".wlock";
export const WLOCK_OWNER_FILE = "owner.json";
export const WLOCK_WAIT_MS = 5000;
export const WLOCK_POLL_MS = 25;
export const WLOCK_STALE_MS = 30_000;

export interface WlockOptions {
  waitMs?: number;
  pollMs?: number;
  staleMs?: number;
}

interface WlockOwner {
  pid: number;
  ts: number;
  token: string;
}

export interface HostsYamlEntry {
  url: string;
  host_id?: string;
}

export interface HostsYamlCacheEntry {
  name?: string;
  instance_color?: string;
}

export interface HostsYamlFile {
  version: 2;
  hosts: HostsYamlEntry[];
  default_host?: string;
  cache?: Record<string, HostsYamlCacheEntry>;
}

export type LegacyImportIssueKind =
  | "dropped_http"
  | "dropped_loopback"
  | "unresolved_default"
  | "ambiguous_default"
  | "duplicate_url";

export interface LegacyHostsYamlIssue {
  kind: LegacyImportIssueKind;
  name?: string;
  url?: string;
  detail: string;
}

export interface LegacyHostsYamlSkippedEntry {
  name: string;
  url: string;
  reason: string;
}

export interface LegacyHostsYamlImport {
  sourceVersion: 1;
  /** Legacy v1 `default_host` name that could not be resolved to a verified host_id offline. */
  unresolvedDefaultName?: string;
  /** Unambiguous HTTPS URL matched to the legacy v1 `default_host`, when available. */
  unresolvedDefaultUrl?: string;
  /** Structured review issues matching Go `internal/hosts` `legacy_issues`. */
  issues: LegacyHostsYamlIssue[];
  /** Entries skipped during v1→v2 upgrade (loopback, non-HTTPS, or duplicate URL). */
  skippedEntries: LegacyHostsYamlSkippedEntry[];
  /** Display-only name hints from legacy v1 entries (never trusted for routing). */
  legacyNamesByUrl: Record<string, string>;
}

const FORBIDDEN_CREDENTIAL_KEYS = new Set([
  "token",
  "password",
  "passwd",
  "pass",
  "authorization",
  "auth",
  "secret",
  "api_key",
  "apikey",
  "bearer",
  "credential",
  "credentials",
  "access_token",
  "refresh_token",
  "auth_token",
  "private_key",
]);

export function isForbiddenCredentialKey(key: string): boolean {
  const norm = key.trim().toLowerCase().replace(/-/g, "_");
  return FORBIDDEN_CREDENTIAL_KEYS.has(norm);
}

export type StrictOriginResult =
  | { ok: true; origin: string }
  | { ok: false; error: string };

export type ParseHostsYamlResult =
  | {
      ok: true;
      file: HostsYamlFile;
      sourceVersion: 1 | 2;
      legacyImport?: LegacyHostsYamlImport;
    }
  | { ok: false; error: string };

export type LoadHostsYamlResult =
  | {
      ok: true;
      file: HostsYamlFile;
      missing: boolean;
      sourceVersion: 1 | 2;
      legacyImport?: LegacyHostsYamlImport;
    }
  | { ok: false; error: string };

export type MutateHostsYamlResult =
  | { ok: true; file: HostsYamlFile }
  | { ok: false; error: string };

export interface ResolveHostsYamlOptions {
  homeName?: string;
}

/**
 * Resolve Grid's shared `hosts.yaml` path identically to Go's
 * `internal/hosts.DefaultPath()` and `internal/apphome.ConfigDir()`:
 *   1. Non-whitespace `GRID_CONFIG_DIR` -> `<GRID_CONFIG_DIR>/hosts.yaml`
 *   2. `$HOME/.config/<homeName>/hosts.yaml` (default `"grid"`)
 * Never consults `$XDG_CONFIG_HOME`, Electron's `userData`, or foreign
 * HexoKit / Run Kit directories.
 */
export function resolveHostsYamlPath(
  env: NodeJS.ProcessEnv = process.env,
  homeDir: string = os.homedir(),
  _exists: (p: string) => boolean = existsSync,
  options?: ResolveHostsYamlOptions,
): string {
  const override = env.GRID_CONFIG_DIR?.trim();
  if (override) {
    return join(override, "hosts.yaml");
  }
  const homeName = options?.homeName ?? "grid";
  return join(homeDir, ".config", homeName, "hosts.yaml");
}

function hasAuthorityAtSign(trimmedUrl: string): boolean {
  const schemeSep = trimmedUrl.indexOf("://");
  if (schemeSep < 0) return false;
  const afterScheme = trimmedUrl.slice(schemeSep + 3);
  const slashIdx = afterScheme.search(/[/?#]/);
  const authority = slashIdx >= 0 ? afterScheme.slice(0, slashIdx) : afterScheme;
  return authority.includes("@");
}

/**
 * Normalize a raw HTTP(S) URL into a canonical bare origin
 * (`scheme://host[:port]`): trims whitespace, lowercases scheme and host,
 * omits default ports (`:80`/`:443`), keeps IPv6 bracketed, and strips any
 * path, query, or fragment. Rejects empty strings, embedded whitespace or
 * control characters, non-`http`/`https` schemes, missing hostnames, invalid
 * ports (including `:0`), and embedded credentials.
 */
export function normalizeStrictOrigin(raw: string): StrictOriginResult {
  const trimmed = raw.trim();
  if (trimmed === "") {
    return { ok: false, error: "Not a valid URL — include the scheme, e.g. https://host.tail1234.ts.net" };
  }
  if (WHITESPACE_OR_CONTROL.test(trimmed)) {
    return { ok: false, error: "URL must not contain whitespace or control characters" };
  }
  let url: URL;
  try {
    url = new URL(trimmed);
  } catch {
    return { ok: false, error: "Not a valid URL — include the scheme, e.g. https://host.tail1234.ts.net" };
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") {
    return {
      ok: false,
      error: `Unsupported scheme "${url.protocol}" — only http and https work`,
    };
  }
  if (url.username !== "" || url.password !== "" || hasAuthorityAtSign(trimmed)) {
    return { ok: false, error: "URL must not contain embedded credentials" };
  }
  if (url.hostname === "") {
    return { ok: false, error: "URL must include a hostname" };
  }
  if (url.port !== "") {
    const portNum = Number(url.port);
    if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
      return { ok: false, error: `URL has invalid port "${url.port}"` };
    }
  }
  return { ok: true, origin: url.origin };
}

/**
 * Normalize user-supplied host address input: accepts either a full HTTP(S) URL
 * or a bare `*.ts.net` Tailscale FQDN (normalized to `https://<fqdn>`).
 */
export function normalizeHostAddressInput(raw: string): StrictOriginResult {
  const trimmed = raw.trim();
  if (trimmed === "") return normalizeStrictOrigin(trimmed);
  if (!trimmed.includes("://") && BARE_TSNET_PATTERN.test(trimmed)) {
    return normalizeStrictOrigin(`https://${trimmed}`);
  }
  return normalizeStrictOrigin(trimmed);
}

/**
 * Enforce strict origin format on persisted store entries: `raw` must already
 * equal its canonical `normalizeStrictOrigin` output with no whitespace,
 * credentials, path, query, or fragment. Returns `""` when valid.
 */
export function validateStrictOrigin(raw: string): string {
  if (raw === "") return "origin cannot be empty";
  if (raw !== raw.trim()) return "origin must not have leading or trailing whitespace";
  if (/[?#]/.test(raw)) return "origin must not contain query or fragment";
  const norm = normalizeStrictOrigin(raw);
  if (!norm.ok) return norm.error;
  if (raw !== norm.origin) {
    return `origin must be in canonical form "${norm.origin}"`;
  }
  return "";
}

/** True when `id` is a valid durable Grid host identifier (`host_<12>`). */
export function isValidHostId(id: string): boolean {
  return isValidPublicId("host", id);
}

/** Validate a durable Grid `host_<12>` identifier. Returns `""` when valid. */
export function validateHostId(id: string): string {
  if (id === "") return "host_id cannot be empty";
  if (!isValidHostId(id)) {
    return `host_id "${id}" must match host_<12> Crockford Base32`;
  }
  return "";
}

/**
 * Validate a legacy v1 host entry name: non-empty, `<= 64` chars, no leading
 * `-`, `[A-Za-z0-9_][A-Za-z0-9_-]{0,63}`. Returns `""` when valid.
 */
export function validateYamlHostName(name: string): string {
  if (name === "") return "Host name cannot be empty";
  if (name.length > HOSTS_YAML_MAX_NAME_LENGTH) {
    return `Host name exceeds maximum length of ${HOSTS_YAML_MAX_NAME_LENGTH} characters`;
  }
  if (name.startsWith("-")) return "Host name must not start with a hyphen";
  if (!LEGACY_HOST_NAME_PATTERN.test(name)) {
    return "Host name must contain only letters, digits, hyphens, and underscores";
  }
  return "";
}

const IPV4_LITERAL = /^\d+(?:\.\d+){3}$/;

/**
 * Derive a short default display label from a raw OS/DNS hostname by taking
 * the substring before the first dot (e.g.
 * `"dev-ws-sahil-04.asia-south1-a.c.dev2-k8s.internal"` -> `"dev-ws-sahil-04"`).
 * Leaves IPv4 literals and leading-dot strings intact.
 */
export function shortHostLabel(hostname: string): string {
  const trimmed = hostname.trim();
  if (trimmed === "" || IPV4_LITERAL.test(trimmed)) return trimmed;
  const dot = trimmed.indexOf(".");
  return dot > 0 ? trimmed.slice(0, dot) : trimmed;
}

/**
 * Validate a v2 `HostsYamlFile`. Returns `""` when valid, else a human-readable
 * validation error.
 */
function validateHostsFileV2(file: HostsYamlFile): string {
  if (file.version !== HOSTS_YAML_VERSION) {
    return `unsupported hosts.yaml version ${file.version} (expected ${HOSTS_YAML_VERSION})`;
  }
  if (file.default_host !== undefined && file.default_host !== "") {
    const defErr = validateHostId(file.default_host);
    if (defErr !== "") {
      return `default_host "${file.default_host}" is invalid (${defErr})`;
    }
  }

  const seenUrls = new Set<string>();
  const seenIds = new Set<string>();
  for (const entry of file.hosts) {
    const urlErr = validateStrictOrigin(entry.url);
    if (urlErr !== "") {
      return `host has invalid url "${entry.url}" (${urlErr})`;
    }
    if (!entry.url.startsWith("https://")) {
      return `host url "${entry.url}" must use https:// in version 2 hosts.yaml`;
    }
    if (isLoopbackOrigin(entry.url)) {
      return `host url "${entry.url}" must be a remote origin (loopback is discovered separately)`;
    }
    if (seenUrls.has(entry.url)) {
      return `duplicate host url "${entry.url}"`;
    }
    seenUrls.add(entry.url);

    if (entry.host_id !== undefined && entry.host_id !== "") {
      const idErr = validateHostId(entry.host_id);
      if (idErr !== "") {
        return `host "${entry.url}" has invalid host_id (${idErr})`;
      }
      if (seenIds.has(entry.host_id)) {
        return `duplicate host_id "${entry.host_id}"`;
      }
      seenIds.add(entry.host_id);
    }
  }

  if (file.cache !== undefined) {
    for (const [hostId, cached] of Object.entries(file.cache)) {
      if (isForbiddenCredentialKey(hostId)) {
        return `forbidden credential key "${hostId}" in cache — credentials must not be stored in hosts.yaml`;
      }
      const idErr = validateHostId(hostId);
      if (idErr !== "") {
        return `cache key "${hostId}" is invalid (${idErr})`;
      }
      if (cached.name !== undefined) {
        if (CONTROL_CHARS.test(cached.name)) {
          return `cache "${hostId}" name contains control characters`;
        }
      }
      if (cached.instance_color !== undefined && cached.instance_color !== "") {
        if (!isValidInstanceColor(cached.instance_color)) {
          return `cache "${hostId}" has invalid instance_color "${cached.instance_color}"`;
        }
      }
    }
  }
  return "";
}

function stripInlineComment(raw: string): string {
  for (let i = 0; i < raw.length; i++) {
    if (raw[i] === "#" && (i === 0 || raw[i - 1] === " " || raw[i - 1] === "\t")) {
      return raw.slice(0, i).trim();
    }
  }
  return raw.trim();
}

function parseYamlScalar(raw: string): { ok: true; value: string } | { ok: false; error: string } {
  const trimmed = raw.trim();
  if (trimmed === "") return { ok: true, value: "" };

  if (trimmed[0] === '"') {
    let out = "";
    let i = 1;
    let closed = false;
    while (i < trimmed.length) {
      const ch = trimmed[i];
      if (ch === '"') {
        closed = true;
        i++;
        break;
      }
      if (ch === "\\") {
        i++;
        if (i >= trimmed.length) return { ok: false, error: "unterminated escape in double-quoted string" };
        const esc = trimmed[i];
        switch (esc) {
          case '"':
            out += '"';
            break;
          case "\\":
            out += "\\";
            break;
          case "/":
            out += "/";
            break;
          case "n":
            out += "\n";
            break;
          case "r":
            out += "\r";
            break;
          case "t":
            out += "\t";
            break;
          case "0":
            out += "\0";
            break;
          default:
            return { ok: false, error: `unsupported escape \\${esc} in double-quoted string` };
        }
        i++;
        continue;
      }
      out += ch;
      i++;
    }
    if (!closed) return { ok: false, error: "unterminated double-quoted string" };
    const rest = trimmed.slice(i).trim();
    if (rest !== "" && !rest.startsWith("#")) {
      return { ok: false, error: `unexpected trailing characters after quoted string: ${rest}` };
    }
    return { ok: true, value: out };
  }

  if (trimmed[0] === "'") {
    let out = "";
    let i = 1;
    let closed = false;
    while (i < trimmed.length) {
      const ch = trimmed[i];
      if (ch === "'") {
        if (i + 1 < trimmed.length && trimmed[i + 1] === "'") {
          out += "'";
          i += 2;
          continue;
        }
        closed = true;
        i++;
        break;
      }
      out += ch;
      i++;
    }
    if (!closed) return { ok: false, error: "unterminated single-quoted string" };
    const rest = trimmed.slice(i).trim();
    if (rest !== "" && !rest.startsWith("#")) {
      return { ok: false, error: `unexpected trailing characters after quoted string: ${rest}` };
    }
    return { ok: true, value: out };
  }

  return { ok: true, value: stripInlineComment(trimmed) };
}

function splitMappingLine(
  content: string,
): { ok: true; key: string; rawValue: string } | { ok: false; error: string } {
  const colonIdx = content.indexOf(":");
  if (colonIdx <= 0) {
    return { ok: false, error: `expected key: value pair, got "${content}"` };
  }
  const afterColon = content[colonIdx + 1];
  if (afterColon !== undefined && afterColon !== " " && afterColon !== "\t") {
    return { ok: false, error: `expected space after ":" in "${content}"` };
  }
  const key = content.slice(0, colonIdx).trim();
  if (key === "") {
    return { ok: false, error: `empty mapping key in "${content}"` };
  }
  const rawValue = content.slice(colonIdx + 1).trim();
  return { ok: true, key, rawValue };
}

interface ParsedItemDraft {
  fields: Record<string, string>;
  seenKeys: Set<string>;
}

interface ParsedCacheDraft {
  hostId: string;
  name?: string;
  instance_color?: string;
  seenKeys: Set<string>;
}

function importLegacyV1(
  items: readonly ParsedItemDraft[],
  defaultHostValue: string | undefined,
): ParseHostsYamlResult {
  if (defaultHostValue !== undefined && defaultHostValue !== "") {
    const defErr = validateYamlHostName(defaultHostValue);
    if (defErr !== "") {
      return { ok: false, error: `default_host "${defaultHostValue}" is invalid (${defErr})` };
    }
  }

  const validatedV1: Array<{ name: string; url: string; canonical_url?: string }> = [];

  for (const item of items) {
    for (const key of item.seenKeys) {
      if (key !== "name" && key !== "url" && key !== "canonical_url") {
        return { ok: false, error: `unknown key "${key}" in legacy v1 host entry` };
      }
    }
    const name = item.fields.name ?? "";
    const url = item.fields.url ?? "";
    const canonical = item.fields.canonical_url;

    const nameErr = validateYamlHostName(name);
    if (nameErr !== "") {
      return { ok: false, error: `host name "${name}" is invalid (${nameErr})` };
    }

    const urlErr = validateStrictOrigin(url);
    if (urlErr !== "") {
      return { ok: false, error: `host "${name}" has invalid url "${url}" (${urlErr})` };
    }
    if (canonical !== undefined && canonical !== "") {
      const canonErr = validateStrictOrigin(canonical);
      if (canonErr !== "") {
        return { ok: false, error: `host "${name}" has invalid canonical_url "${canonical}" (${canonErr})` };
      }
    }
    validatedV1.push({
      name,
      url,
      ...(canonical !== undefined && canonical !== "" ? { canonical_url: canonical } : {}),
    });
  }

  const importedHosts: HostsYamlEntry[] = [];
  const seenUrls = new Set<string>();
  const issues: LegacyHostsYamlIssue[] = [];
  const skippedEntries: LegacyHostsYamlSkippedEntry[] = [];
  const legacyNamesByUrl: Record<string, string> = {};
  const importedUrlsByName = new Map<string, string[]>();

  for (const entry of validatedV1) {
    // Prefer canonical_url when it is a non-loopback HTTPS origin; otherwise use url.
    const candidate =
      entry.canonical_url &&
      entry.canonical_url.startsWith("https://") &&
      !isLoopbackOrigin(entry.canonical_url)
        ? entry.canonical_url
        : entry.url;

    if (isLoopbackOrigin(candidate)) {
      const reason = "loopback address is discovered locally and not imported as a remote host";
      issues.push({ kind: "dropped_loopback", name: entry.name, url: candidate, detail: reason });
      skippedEntries.push({ name: entry.name, url: candidate, reason });
      continue;
    }
    if (!candidate.startsWith("https://")) {
      const reason = "non-HTTPS legacy entry requires manual review before adding";
      issues.push({ kind: "dropped_http", name: entry.name, url: candidate, detail: reason });
      skippedEntries.push({ name: entry.name, url: candidate, reason });
      continue;
    }
    if (seenUrls.has(candidate)) {
      const reason = "duplicate HTTPS origin";
      issues.push({ kind: "duplicate_url", name: entry.name, url: candidate, detail: reason });
      skippedEntries.push({ name: entry.name, url: candidate, reason });
      continue;
    }
    seenUrls.add(candidate);
    importedHosts.push({ url: candidate });
    legacyNamesByUrl[candidate] = entry.name;
    const list = importedUrlsByName.get(entry.name) ?? [];
    list.push(candidate);
    importedUrlsByName.set(entry.name, list);
  }

  const legacyImport: LegacyHostsYamlImport = {
    sourceVersion: 1,
    issues,
    skippedEntries,
    legacyNamesByUrl,
  };
  if (defaultHostValue !== undefined && defaultHostValue !== "") {
    legacyImport.unresolvedDefaultName = defaultHostValue;
    const matchedUrls = importedUrlsByName.get(defaultHostValue) ?? [];
    if (matchedUrls.length > 1) {
      issues.push({
        kind: "ambiguous_default",
        name: defaultHostValue,
        detail: `legacy default_host "${defaultHostValue}" matches multiple HTTPS hosts`,
      });
    } else {
      if (matchedUrls.length === 1) {
        legacyImport.unresolvedDefaultUrl = matchedUrls[0];
      }
      issues.push({
        kind: "unresolved_default",
        name: defaultHostValue,
        ...(matchedUrls.length === 1 ? { url: matchedUrls[0] } : {}),
        detail: `legacy default_host "${defaultHostValue}" needs verification before setting default_host`,
      });
    }
  }

  const file: HostsYamlFile = {
    version: 2,
    hosts: importedHosts,
  };
  const err = validateHostsFileV2(file);
  if (err !== "") return { ok: false, error: err };
  return { ok: true, file, sourceVersion: 1, legacyImport };
}

/**
 * Parse and validate a `hosts.yaml` v2 document (or safely import a legacy v1
 * document) without external YAML deps. Supports comments, blank lines,
 * LF/CRLF, 2- and 4-space indentation (including Go `gopkg.in/yaml.v3` 4-space
 * output), quoted scalars, `hosts: []`, `cache: {}`, and empty blocks. Rejects
 * unsupported versions, malformed syntax, credential keys, embedded URL
 * credentials, and invalid or duplicate entries.
 */
export function parseHostsYaml(raw: string): ParseHostsYamlResult {
  const normalizedNewlines = raw.replace(/^\uFEFF/, "").replace(/\r\n/g, "\n");
  if (normalizedNewlines.includes("\r")) {
    return { ok: false, error: "hosts.yaml contains unsupported CR line endings" };
  }
  const lines = normalizedNewlines.split("\n");

  let topIndent: number | null = null;
  let versionSeen = false;
  let versionValue: number | null = null;
  let defaultHostSeen = false;
  let defaultHostValue: string | undefined;
  let hostsSeen = false;
  let cacheSeen = false;

  let blockMode: "none" | "hosts" | "cache" = "none";
  let hostsSeqIndent: number | null = null;
  let currentItem: ParsedItemDraft | null = null;
  let currentItemKeyIndent: number | null = null;
  const parsedItems: ParsedItemDraft[] = [];

  let cacheHostIndent: number | null = null;
  let currentCache: ParsedCacheDraft | null = null;
  let currentCacheFieldIndent: number | null = null;
  const seenCacheIds = new Set<string>();
  const parsedCache: ParsedCacheDraft[] = [];

  const flushItem = (): void => {
    if (currentItem !== null) {
      parsedItems.push(currentItem);
      currentItem = null;
      currentItemKeyIndent = null;
    }
  };

  const flushCache = (): void => {
    if (currentCache !== null) {
      parsedCache.push(currentCache);
      currentCache = null;
      currentCacheFieldIndent = null;
    }
  };

  for (let lineIdx = 0; lineIdx < lines.length; lineIdx++) {
    const lineNo = lineIdx + 1;
    const line = lines[lineIdx];
    let indent = 0;
    while (indent < line.length) {
      if (line[indent] === " ") {
        indent++;
      } else if (line[indent] === "\t") {
        return { ok: false, error: `line ${lineNo}: tabs are not allowed for YAML indentation` };
      } else {
        break;
      }
    }
    const content = line.slice(indent);
    if (content === "" || content.startsWith("#")) continue;

    if (topIndent === null) {
      topIndent = indent;
    }

    // ── Nested inside `hosts:` sequence ──────────────────────────────────
    if (blockMode === "hosts" && indent > topIndent) {
      const isSeqDash = content === "-" || content.startsWith("- ") || content.startsWith("-\t");
      if (isSeqDash) {
        if (hostsSeqIndent === null) {
          hostsSeqIndent = indent;
        } else if (indent !== hostsSeqIndent) {
          return { ok: false, error: `line ${lineNo}: inconsistent sequence indentation` };
        }
        flushItem();
        currentItem = { fields: {}, seenKeys: new Set() };
        const afterDash = content.slice(1);
        const wsCount = afterDash.length - afterDash.trimStart().length;
        const remainder = afterDash.trimStart();
        if (remainder !== "" && !remainder.startsWith("#")) {
          if (afterDash[0] === "\t") {
            return { ok: false, error: `line ${lineNo}: tabs are not allowed after "-"` };
          }
          const kv = splitMappingLine(remainder);
          if (!kv.ok) return { ok: false, error: `line ${lineNo}: ${kv.error}` };
          if (isForbiddenCredentialKey(kv.key)) {
            return {
              ok: false,
              error: `line ${lineNo}: forbidden credential key "${kv.key}" — credentials must not be stored in hosts.yaml`,
            };
          }
          const scalar = parseYamlScalar(kv.rawValue);
          if (!scalar.ok) return { ok: false, error: `line ${lineNo}: ${scalar.error}` };
          currentItem.seenKeys.add(kv.key);
          if (scalar.value !== "null" && scalar.value !== "~") {
            currentItem.fields[kv.key] = scalar.value;
          }
          currentItemKeyIndent = indent + 1 + wsCount;
        }
        continue;
      }

      if (currentItem === null || hostsSeqIndent === null || indent <= hostsSeqIndent) {
        return { ok: false, error: `line ${lineNo}: unexpected indentation inside hosts list` };
      }
      if (currentItemKeyIndent === null) {
        currentItemKeyIndent = indent;
      } else if (indent !== currentItemKeyIndent) {
        return { ok: false, error: `line ${lineNo}: inconsistent mapping indentation inside host entry` };
      }
      const kv = splitMappingLine(content);
      if (!kv.ok) return { ok: false, error: `line ${lineNo}: ${kv.error}` };
      if (isForbiddenCredentialKey(kv.key)) {
        return {
          ok: false,
          error: `line ${lineNo}: forbidden credential key "${kv.key}" — credentials must not be stored in hosts.yaml`,
        };
      }
      if (currentItem.seenKeys.has(kv.key)) {
        return { ok: false, error: `line ${lineNo}: duplicate key "${kv.key}" in host entry` };
      }
      const scalar = parseYamlScalar(kv.rawValue);
      if (!scalar.ok) return { ok: false, error: `line ${lineNo}: ${scalar.error}` };
      currentItem.seenKeys.add(kv.key);
      if (scalar.value !== "null" && scalar.value !== "~") {
        currentItem.fields[kv.key] = scalar.value;
      }
      continue;
    }

    // Zero-indent sequence item directly under `hosts:` (`hosts:\n- url: ...`).
    if (
      blockMode === "hosts" &&
      indent === topIndent &&
      (content === "-" || content.startsWith("- ") || content.startsWith("-\t"))
    ) {
      if (hostsSeqIndent === null) {
        hostsSeqIndent = indent;
      } else if (indent !== hostsSeqIndent) {
        return { ok: false, error: `line ${lineNo}: inconsistent sequence indentation` };
      }
      flushItem();
      currentItem = { fields: {}, seenKeys: new Set() };
      const afterDash = content.slice(1);
      const wsCount = afterDash.length - afterDash.trimStart().length;
      const remainder = afterDash.trimStart();
      if (remainder !== "" && !remainder.startsWith("#")) {
        if (afterDash[0] === "\t") {
          return { ok: false, error: `line ${lineNo}: tabs are not allowed after "-"` };
        }
        const kv = splitMappingLine(remainder);
        if (!kv.ok) return { ok: false, error: `line ${lineNo}: ${kv.error}` };
        if (isForbiddenCredentialKey(kv.key)) {
          return {
            ok: false,
            error: `line ${lineNo}: forbidden credential key "${kv.key}" — credentials must not be stored in hosts.yaml`,
          };
        }
        const scalar = parseYamlScalar(kv.rawValue);
        if (!scalar.ok) return { ok: false, error: `line ${lineNo}: ${scalar.error}` };
        currentItem.seenKeys.add(kv.key);
        if (scalar.value !== "null" && scalar.value !== "~") {
          currentItem.fields[kv.key] = scalar.value;
        }
        currentItemKeyIndent = indent + 1 + wsCount;
      }
      continue;
    }

    // ── Nested inside `cache:` mapping ───────────────────────────────────
    if (blockMode === "cache" && indent > topIndent) {
      if (cacheHostIndent === null) {
        cacheHostIndent = indent;
      }

      if (indent === cacheHostIndent) {
        flushCache();
        const kv = splitMappingLine(content);
        if (!kv.ok) return { ok: false, error: `line ${lineNo}: ${kv.error}` };
        if (isForbiddenCredentialKey(kv.key)) {
          return {
            ok: false,
            error: `line ${lineNo}: forbidden credential key "${kv.key}" — credentials must not be stored in hosts.yaml`,
          };
        }
        if (seenCacheIds.has(kv.key)) {
          return { ok: false, error: `line ${lineNo}: duplicate cache entry "${kv.key}"` };
        }
        seenCacheIds.add(kv.key);
        const val = stripInlineComment(kv.rawValue);
        if (val === "{}" || val === "" || val === "null" || val === "~") {
          currentCache = { hostId: kv.key, seenKeys: new Set() };
          if (val === "{}") {
            flushCache();
          }
        } else {
          return { ok: false, error: `line ${lineNo}: cache entry "${kv.key}" must be a mapping` };
        }
        continue;
      }

      if (currentCache === null || indent < cacheHostIndent) {
        return { ok: false, error: `line ${lineNo}: unexpected indentation inside cache block` };
      }

      if (currentCacheFieldIndent === null) {
        currentCacheFieldIndent = indent;
      } else if (indent !== currentCacheFieldIndent) {
        return { ok: false, error: `line ${lineNo}: inconsistent mapping indentation inside cache entry` };
      }

      const kv = splitMappingLine(content);
      if (!kv.ok) return { ok: false, error: `line ${lineNo}: ${kv.error}` };
      if (isForbiddenCredentialKey(kv.key)) {
        return {
          ok: false,
          error: `line ${lineNo}: forbidden credential key "${kv.key}" — credentials must not be stored in hosts.yaml`,
        };
      }
      if (currentCache.seenKeys.has(kv.key)) {
        return { ok: false, error: `line ${lineNo}: duplicate key "${kv.key}" in cache entry "${currentCache.hostId}"` };
      }
      const scalar = parseYamlScalar(kv.rawValue);
      if (!scalar.ok) return { ok: false, error: `line ${lineNo}: ${scalar.error}` };
      currentCache.seenKeys.add(kv.key);
      if (kv.key === "name") {
        if (scalar.value !== "" && scalar.value !== "null" && scalar.value !== "~") {
          currentCache.name = scalar.value;
        }
      } else if (kv.key === "instance_color") {
        if (scalar.value !== "" && scalar.value !== "null" && scalar.value !== "~") {
          currentCache.instance_color = scalar.value;
        }
      } else {
        return { ok: false, error: `line ${lineNo}: unknown cache key "${kv.key}"` };
      }
      continue;
    }

    if (indent !== topIndent) {
      return { ok: false, error: `line ${lineNo}: unexpected indentation` };
    }

    flushItem();
    flushCache();
    blockMode = "none";
    hostsSeqIndent = null;
    cacheHostIndent = null;

    const topKv = splitMappingLine(content);
    if (!topKv.ok) return { ok: false, error: `line ${lineNo}: ${topKv.error}` };

    if (isForbiddenCredentialKey(topKv.key)) {
      return {
        ok: false,
        error: `line ${lineNo}: forbidden credential key "${topKv.key}" — credentials must not be stored in hosts.yaml`,
      };
    }

    if (topKv.key === "version") {
      if (versionSeen) return { ok: false, error: `line ${lineNo}: duplicate "version" key` };
      versionSeen = true;
      const scalar = parseYamlScalar(topKv.rawValue);
      if (!scalar.ok) return { ok: false, error: `line ${lineNo}: ${scalar.error}` };
      if (!/^\d+$/.test(scalar.value)) {
        return { ok: false, error: `unsupported hosts.yaml version "${scalar.value}"` };
      }
      versionValue = Number(scalar.value);
    } else if (topKv.key === "default_host") {
      if (defaultHostSeen) return { ok: false, error: `line ${lineNo}: duplicate "default_host" key` };
      defaultHostSeen = true;
      const scalar = parseYamlScalar(topKv.rawValue);
      if (!scalar.ok) return { ok: false, error: `line ${lineNo}: ${scalar.error}` };
      if (scalar.value !== "" && scalar.value !== "null" && scalar.value !== "~") {
        defaultHostValue = scalar.value;
      }
    } else if (topKv.key === "hosts") {
      if (hostsSeen) return { ok: false, error: `line ${lineNo}: duplicate "hosts" key` };
      hostsSeen = true;
      const val = stripInlineComment(topKv.rawValue);
      if (val === "[]") {
        blockMode = "none";
      } else if (val === "" || val === "null" || val === "~") {
        blockMode = "hosts";
      } else {
        return { ok: false, error: `line ${lineNo}: "hosts" must be a sequence` };
      }
    } else if (topKv.key === "cache") {
      if (cacheSeen) return { ok: false, error: `line ${lineNo}: duplicate "cache" key` };
      cacheSeen = true;
      const val = stripInlineComment(topKv.rawValue);
      if (val === "{}") {
        blockMode = "none";
      } else if (val === "" || val === "null" || val === "~") {
        blockMode = "cache";
      } else {
        return { ok: false, error: `line ${lineNo}: "cache" must be a mapping` };
      }
    } else {
      return { ok: false, error: `line ${lineNo}: unknown top-level key "${topKv.key}"` };
    }
  }

  flushItem();
  flushCache();

  if (!versionSeen) {
    return {
      ok: false,
      error: `unsupported hosts.yaml version missing (expected ${HOSTS_YAML_VERSION})`,
    };
  }

  if (versionValue === HOSTS_YAML_LEGACY_VERSION) {
    if (cacheSeen) {
      return { ok: false, error: `unknown top-level key "cache" in version 1 hosts.yaml` };
    }
    return importLegacyV1(parsedItems, defaultHostValue);
  }

  if (versionValue !== HOSTS_YAML_VERSION) {
    return {
      ok: false,
      error: `unsupported hosts.yaml version ${versionValue} (expected ${HOSTS_YAML_VERSION})`,
    };
  }

  const hosts: HostsYamlEntry[] = [];
  for (const item of parsedItems) {
    for (const key of item.seenKeys) {
      if (key !== "url" && key !== "host_id") {
        return { ok: false, error: `unknown key "${key}" in version 2 host entry` };
      }
    }
    const entry: HostsYamlEntry = {
      url: item.fields.url ?? "",
    };
    if (item.fields.host_id !== undefined && item.fields.host_id !== "") {
      entry.host_id = item.fields.host_id;
    }
    hosts.push(entry);
  }

  let cache: Record<string, HostsYamlCacheEntry> | undefined;
  if (parsedCache.length > 0) {
    cache = {};
    for (const c of parsedCache) {
      const entry: HostsYamlCacheEntry = {};
      if (c.name !== undefined && c.name !== "") entry.name = c.name;
      if (c.instance_color !== undefined && c.instance_color !== "") {
        entry.instance_color = c.instance_color;
      }
      if (entry.name !== undefined || entry.instance_color !== undefined) {
        cache[c.hostId] = entry;
      }
    }
    if (Object.keys(cache).length === 0) cache = undefined;
  }

  const file: HostsYamlFile = {
    version: 2,
    hosts,
    ...(defaultHostValue !== undefined && defaultHostValue !== ""
      ? { default_host: defaultHostValue }
      : {}),
    ...(cache !== undefined ? { cache } : {}),
  };

  const err = validateHostsFileV2(file);
  if (err !== "") return { ok: false, error: err };
  return { ok: true, file, sourceVersion: 2 };
}

function formatYamlScalar(value: string): string {
  if (
    value !== "" &&
    value === value.trim() &&
    !/^[-?:,\[\]{}#&*!|>'"%@`]/.test(value) &&
    !/[\x00-\x1f\x7f\n\r]/.test(value) &&
    !/:\s|:$|\s#/.test(value) &&
    value !== "null" &&
    value !== "true" &&
    value !== "false" &&
    value !== "~"
  ) {
    return value;
  }
  return JSON.stringify(value);
}

/**
 * Update or clear a host's optional display cache entry in `file`.
 * Passing empty/undefined `name` or `instance_color` clears that field;
 * when both fields are empty the host's cache entry is removed cleanly.
 * Returns `true` iff `file.cache` changed.
 */
export function setYamlCacheEntry(
  file: HostsYamlFile,
  hostId: string,
  next: { name?: string; instanceColor?: string },
): boolean {
  if (!isValidHostId(hostId)) return false;
  const cleanName = next.name?.trim() || undefined;
  const cleanColor =
    next.instanceColor !== undefined && next.instanceColor.trim() !== ""
      ? normalizeInstanceColor(next.instanceColor)
      : undefined;

  const prev = file.cache?.[hostId];
  const prevName = prev?.name;
  const prevColor = prev?.instance_color;
  if (prevName === cleanName && prevColor === cleanColor) return false;

  if (cleanName === undefined && cleanColor === undefined) {
    if (!file.cache || !(hostId in file.cache)) return false;
    delete file.cache[hostId];
    if (Object.keys(file.cache).length === 0) {
      delete file.cache;
    }
    return true;
  }

  if (!file.cache) file.cache = {};
  const entry: HostsYamlCacheEntry = {};
  if (cleanName !== undefined) entry.name = cleanName;
  if (cleanColor !== undefined) entry.instance_color = cleanColor;
  file.cache[hostId] = entry;
  return true;
}

/** Remove `hostId` from `file.cache` if present. Returns `true` if removed. */
export function pruneYamlCache(file: HostsYamlFile, hostId: string): boolean {
  if (!file.cache || !(hostId in file.cache)) return false;
  delete file.cache[hostId];
  if (Object.keys(file.cache).length === 0) {
    delete file.cache;
  }
  return true;
}

/**
 * Validate and serialize a `hosts.yaml` v2 document. Stamps `version: 2`.
 * Throws if any entry fails origin, host_id, color, or uniqueness validation.
 */
export function serializeHostsYaml(file: HostsYamlFile): string {
  const normalizedCache: Record<string, HostsYamlCacheEntry> = {};
  if (file.cache !== undefined) {
    for (const hostId of Object.keys(file.cache).sort()) {
      const c = file.cache[hostId];
      if (!c) continue;
      const entry: HostsYamlCacheEntry = {};
      if (c.name !== undefined && c.name.trim() !== "") entry.name = c.name.trim();
      if (c.instance_color !== undefined && c.instance_color.trim() !== "") {
        entry.instance_color = c.instance_color.trim();
      }
      if (entry.name !== undefined || entry.instance_color !== undefined) {
        normalizedCache[hostId] = entry;
      }
    }
  }

  const normalized: HostsYamlFile = {
    version: 2,
    hosts: file.hosts.map((h) => ({
      url: h.url,
      ...(h.host_id !== undefined && h.host_id !== "" ? { host_id: h.host_id } : {}),
    })),
    ...(file.default_host !== undefined && file.default_host !== ""
      ? { default_host: file.default_host }
      : {}),
    ...(Object.keys(normalizedCache).length > 0 ? { cache: normalizedCache } : {}),
  };

  const err = validateHostsFileV2(normalized);
  if (err !== "") {
    throw new Error(`Invalid hosts.yaml data: ${err}`);
  }

  const lines = ["version: 2"];
  if (normalized.hosts.length === 0) {
    lines.push("hosts: []");
  } else {
    lines.push("hosts:");
    for (const h of normalized.hosts) {
      lines.push(`  - url: ${formatYamlScalar(h.url)}`);
      if (h.host_id !== undefined) {
        lines.push(`    host_id: ${formatYamlScalar(h.host_id)}`);
      }
    }
  }

  if (normalized.default_host !== undefined) {
    lines.push(`default_host: ${formatYamlScalar(normalized.default_host)}`);
  }

  if (normalized.cache !== undefined) {
    lines.push("cache:");
    for (const hostId of Object.keys(normalized.cache).sort()) {
      const c = normalized.cache[hostId];
      lines.push(`  ${formatYamlScalar(hostId)}:`);
      if (c.name !== undefined) {
        lines.push(`    name: ${formatYamlScalar(c.name)}`);
      }
      if (c.instance_color !== undefined) {
        lines.push(`    instance_color: ${formatYamlScalar(c.instance_color)}`);
      }
    }
  }

  return `${lines.join("\n")}\n`;
}

function isErrnoCode(err: unknown, code: string): boolean {
  return typeof err === "object" && err !== null && "code" in err && err.code === code;
}

/**
 * Read `hosts.yaml` from disk. Missing files return `{ ok: true, file: empty,
 * missing: true, sourceVersion: 2 }`. Unreadable, corrupt, unsupported-version,
 * or validation-failing files return `{ ok: false, error }` without throwing
 * or modifying the file.
 */
export function loadHostsYaml(path: string): LoadHostsYamlResult {
  let raw: string;
  try {
    raw = readFileSync(path, "utf8");
  } catch (err) {
    if (isErrnoCode(err, "ENOENT")) {
      return { ok: true, file: { version: 2, hosts: [] }, missing: true, sourceVersion: 2 };
    }
    return {
      ok: false,
      error: `Failed to read ${path}: ${err instanceof Error ? err.message : String(err)}`,
    };
  }
  const parsed = parseHostsYaml(raw);
  if (!parsed.ok) return parsed;
  return {
    ok: true,
    file: parsed.file,
    missing: false,
    sourceVersion: parsed.sourceVersion,
    ...(parsed.legacyImport ? { legacyImport: parsed.legacyImport } : {}),
  };
}

/**
 * Validate and atomically write `hosts.yaml` via exclusive temp-file creation
 * (`O_CREAT|O_EXCL`, mode `0o644`) followed by `renameSync`. Unlinks any
 * leftover temp file on failure.
 */
export function saveHostsYaml(path: string, file: HostsYamlFile): void {
  const content = serializeHostsYaml(file);
  const dir = dirname(path);
  mkdirSync(dir, { recursive: true });
  const base = basename(path);
  for (let attempt = 0; attempt < TMP_WRITE_ATTEMPTS; attempt++) {
    const tmp = join(dir, `${base}.tmp-${process.pid}-${attempt}`);
    let fd: number;
    try {
      fd = openSync(tmp, constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL, 0o644);
    } catch (err) {
      if (isErrnoCode(err, "EEXIST")) continue;
      throw err;
    }
    let renamed = false;
    try {
      writeFileSync(fd, content, "utf8");
      closeSync(fd);
      fd = -1;
      renameSync(tmp, path);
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
  throw new Error(`Could not allocate atomic temp file for ${path}`);
}

function sleepSync(ms: number): void {
  if (ms <= 0) return;
  const buf = new Int32Array(new SharedArrayBuffer(4));
  Atomics.wait(buf, 0, 0, ms);
}

function newWlockToken(): string {
  return `${process.pid}-${Date.now()}-${randomBytes(8).toString("hex")}`;
}

function isWlockStale(wlockDir: string, staleMs: number): boolean {
  if (staleMs <= 0) return false;
  const ownerPath = join(wlockDir, WLOCK_OWNER_FILE);
  try {
    const raw = readFileSync(ownerPath, "utf8");
    const parsed: unknown = JSON.parse(raw);
    if (
      typeof parsed === "object" &&
      parsed !== null &&
      "ts" in parsed &&
      typeof parsed.ts === "number" &&
      Number.isFinite(parsed.ts) &&
      parsed.ts > 0
    ) {
      return Date.now() - parsed.ts >= staleMs;
    }
  } catch {
    // Fall through to directory mtime check when owner.json is missing or corrupt.
  }
  try {
    const st = statSync(wlockDir);
    return Date.now() - st.mtimeMs >= staleMs;
  } catch {
    return false;
  }
}

/**
 * Acquire an exclusive cross-process directory lock (`<hostsPath>.wlock`) via
 * atomic `mkdirSync`, recording `{ pid, ts, token }` in `owner.json` for
 * safe stale-lock reaping. Matches Go `internal/fsatomic.AcquireDirLock`.
 */
export function acquireHostsYamlWlock(
  hostsPath: string,
  opts?: WlockOptions,
): () => void {
  const waitMs = opts?.waitMs ?? WLOCK_WAIT_MS;
  const pollMs = opts?.pollMs ?? WLOCK_POLL_MS;
  const staleMs = opts?.staleMs ?? WLOCK_STALE_MS;
  const wlockDir = `${hostsPath}${WLOCK_SUFFIX}`;
  mkdirSync(dirname(hostsPath), { recursive: true });
  const deadline = Date.now() + waitMs;

  for (;;) {
    try {
      mkdirSync(wlockDir, { mode: 0o700 });
      const token = newWlockToken();
      const owner: WlockOwner = { pid: process.pid, ts: Date.now(), token };
      try {
        writeFileSync(join(wlockDir, WLOCK_OWNER_FILE), JSON.stringify(owner), {
          encoding: "utf8",
          mode: 0o600,
        });
      } catch {
        // Best effort — unlock cleans up even if owner.json write fails.
      }
      return () => {
        try {
          const raw = readFileSync(join(wlockDir, WLOCK_OWNER_FILE), "utf8");
          const cur: unknown = JSON.parse(raw);
          if (
            typeof cur === "object" &&
            cur !== null &&
            "token" in cur &&
            typeof cur.token === "string" &&
            cur.token !== "" &&
            cur.token !== token
          ) {
            return;
          }
        } catch {
          // Proceed with cleanup when owner.json is absent/unreadable.
        }
        const relDir = `${wlockDir}.rel-${token}`;
        try {
          renameSync(wlockDir, relDir);
          rmSync(relDir, { recursive: true, force: true });
          return;
        } catch {
          try {
            rmSync(wlockDir, { recursive: true, force: true });
          } catch {
            // Ignore cleanup failure on unlock.
          }
        }
      };
    } catch (err) {
      if (!isErrnoCode(err, "EEXIST")) {
        throw err;
      }
    }

    if (isWlockStale(wlockDir, staleMs)) {
      const reapDir = `${wlockDir}.reap-${newWlockToken()}`;
      try {
        renameSync(wlockDir, reapDir);
        rmSync(reapDir, { recursive: true, force: true });
        continue;
      } catch {
        // Another writer reaped or released it concurrently.
      }
    }

    const remaining = deadline - Date.now();
    if (remaining <= 0) {
      throw new Error(`Timed out waiting for hosts.yaml write lock: ${wlockDir}`);
    }
    sleepSync(Math.min(remaining, pollMs));
  }
}

function cloneHostsYamlFile(file: HostsYamlFile): HostsYamlFile {
  let cache: Record<string, HostsYamlCacheEntry> | undefined;
  if (file.cache !== undefined) {
    cache = {};
    for (const [k, v] of Object.entries(file.cache)) {
      cache[k] = { ...v };
    }
  }
  return {
    version: 2,
    hosts: file.hosts.map((h) => ({ ...h })),
    ...(file.default_host !== undefined && file.default_host !== ""
      ? { default_host: file.default_host }
      : {}),
    ...(cache !== undefined ? { cache } : {}),
  };
}

export type LookupHostsYamlErrorCode =
  | "ambiguous"
  | "unverified"
  | "not_found"
  | "no_default"
  | "dangling_default"
  | "legacy_default_review";

export type LookupHostsYamlResult =
  | { ok: true; entry: HostsYamlEntry }
  | { ok: false; code: LookupHostsYamlErrorCode; error: string };

/**
 * Resolve `default_host` in a v2 registry. Fails closed on unresolved legacy
 * defaults and dangling `default_host` references without silently retargeting.
 */
export function lookupHostsYamlDefault(
  file: HostsYamlFile,
  legacyImport?: LegacyHostsYamlImport,
): LookupHostsYamlResult {
  if (legacyImport?.unresolvedDefaultName) {
    return {
      ok: false,
      code: "legacy_default_review",
      error: `Legacy default_host "${legacyImport.unresolvedDefaultName}" requires review before routing`,
    };
  }
  if (!file.default_host) {
    return { ok: false, code: "no_default", error: "No default_host is set" };
  }
  const match = file.hosts.find((h) => h.host_id === file.default_host);
  if (!match) {
    return {
      ok: false,
      code: "dangling_default",
      error: `default_host "${file.default_host}" is not in hosts list`,
    };
  }
  return { ok: true, entry: match };
}

function shortOriginHostname(origin: string): string {
  try {
    return shortHostLabel(new URL(origin).hostname.replace(/^\[|\]$/g, "")).toLowerCase();
  } catch {
    return "";
  }
}

/**
 * Resolve a target selector (`host_id`, HTTPS origin, bare `*.ts.net`, or
 * unambiguous verified label shorthand) against a v2 registry. Never routes to
 * an unverified entry or an ambiguous cached label.
 */
export function lookupHostsYamlTarget(
  file: HostsYamlFile,
  selector: string,
): LookupHostsYamlResult {
  const trimmed = selector.trim();
  if (trimmed === "") {
    return { ok: false, code: "not_found", error: "Selector cannot be empty" };
  }

  // 1. Exact host_id lookup.
  if (isValidHostId(trimmed)) {
    const byId = file.hosts.find((h) => h.host_id === trimmed);
    if (!byId) {
      return { ok: false, code: "not_found", error: `Unknown host_id "${trimmed}"` };
    }
    return { ok: true, entry: byId };
  }

  // 2. Exact URL or bare *.ts.net lookup.
  const norm = normalizeHostAddressInput(trimmed);
  if (norm.ok) {
    const byUrl = file.hosts.find((h) => h.url === norm.origin);
    if (byUrl) {
      if (!byUrl.host_id) {
        return {
          ok: false,
          code: "unverified",
          error: `Host "${byUrl.url}" is unverified (missing host_id)`,
        };
      }
      return { ok: true, entry: byUrl };
    }
  }

  // 3. Shorthand label lookup (cached name or short URL hostname) — verified only & unambiguous.
  const lower = trimmed.toLowerCase();
  const verifiedMatches: HostsYamlEntry[] = [];
  let sawUnverifiedMatch = false;

  for (const h of file.hosts) {
    const cachedName = h.host_id ? file.cache?.[h.host_id]?.name?.trim().toLowerCase() : undefined;
    const urlShort = shortOriginHostname(h.url);
    const matches = cachedName === lower || urlShort === lower;
    if (!matches) continue;
    if (!h.host_id) {
      sawUnverifiedMatch = true;
      continue;
    }
    verifiedMatches.push(h);
  }

  if (verifiedMatches.length > 1) {
    return {
      ok: false,
      code: "ambiguous",
      error: `Host label "${trimmed}" is ambiguous (${verifiedMatches.length} hosts match); use host_id or URL`,
    };
  }
  if (verifiedMatches.length === 1) {
    return { ok: true, entry: verifiedMatches[0] };
  }
  if (sawUnverifiedMatch) {
    return {
      ok: false,
      code: "unverified",
      error: `Host matching "${trimmed}" is unverified (missing host_id)`,
    };
  }
  return { ok: false, code: "not_found", error: `Unknown host "${trimmed}"` };
}

export interface MutateHostsYamlOptions extends WlockOptions {
  /** Allow upgrading a legacy v1 file that has an unresolved default_host. Default false (fail closed). */
  allowUpgradeUnresolvedLegacyDefault?: boolean;
}

/**
 * Read fresh from `path` under the cross-process `.wlock` directory lock,
 * apply `fn(file)`, and write atomically only when `fn` returns `true`.
 * Aborts without touching disk if the existing file is corrupt, unsupported
 * (e.g. version 3), invalid, or a legacy v1 file with an unresolved
 * `default_host` — never clobbers hand-edited, unresolved, or future files.
 */
export function mutateHostsYaml(
  path: string,
  fn: (file: HostsYamlFile) => boolean,
  opts?: MutateHostsYamlOptions,
): MutateHostsYamlResult {
  let unlock: (() => void) | null = null;
  try {
    unlock = acquireHostsYamlWlock(path, opts);
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : String(err) };
  }
  try {
    const loaded = loadHostsYaml(path);
    if (!loaded.ok) return loaded;
    if (
      loaded.sourceVersion === 1 &&
      loaded.legacyImport?.unresolvedDefaultName &&
      !opts?.allowUpgradeUnresolvedLegacyDefault
    ) {
      return {
        ok: false,
        error: `Legacy v1 hosts.yaml has unresolved default_host "${loaded.legacyImport.unresolvedDefaultName}" — review before modifying`,
      };
    }
    const working = cloneHostsYamlFile(loaded.file);
    let changed: boolean;
    try {
      changed = fn(working);
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : String(err) };
    }
    if (!changed) {
      return { ok: true, file: working };
    }
    try {
      saveHostsYaml(path, working);
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : String(err) };
    }
    return { ok: true, file: working };
  } finally {
    unlock();
  }
}
