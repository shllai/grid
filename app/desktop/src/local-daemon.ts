/**
 * Local-daemon pure logic — rk binary candidate resolution, GUI-PATH
 * augmentation, daemon-status/menu decisions, `rk --version` output parsing,
 * session-count parsing, and rk-invocation error classification. (The
 * per-platform "This Mac"/"This Machine" heading lives inline in welcome.ts,
 * which is deliberately import-free.)
 *
 * Deliberately electron-free (the `hosts.ts` / `window-open.ts` precedent):
 * filesystem access is injected (`exists` predicate) so the module is fully
 * covered by the sibling `local-daemon.test.ts` under plain `node --test`.
 *
 * The impure glue — execFile invocations, health pings, IPC — lives in
 * `main.ts`. On `Grid.app` launch, the shell probes local supervised `gridd`
 * and kicks off a single non-blocking startup when `installed && state ===
 * "stopped"` and `localDaemon.autoStart !== false`. An explicit user Stop
 * suppresses any auto-start for the remainder of the app session; the shell
 * never auto-updates itself (Constitution VI).
 */

import { posix } from "node:path";

/** Detection result shape returned over the `daemon:status` channel. */
export type DaemonStatus =
  | { installed: false; mode?: "none"; classification?: string; summary?: string; recoveryHint?: string }
  | {
      installed: true;
      state: "stopped" | "wedged";
      /** From `rk --version`, without the leading "v"; null when unparseable. */
      version: string | null;
      /** Config-derived local origin from `rk url` (never hardcoded). */
      origin: string;
      mode?: "supervised" | "legacy";
      supervisorRegistered?: boolean;
      classification?: string;
      summary?: string;
      recoveryHint?: string;
      enginesRunning?: number;
    }
  | {
      installed: true;
      state: "running";
      version: string | null;
      origin: string;
      /** Hostname the health ping returned (names the auto-registered entry). */
      hostname: string;
      /** From `GET {origin}/api/sessions`; null when the fetch/parse failed. */
      sessions: number | null;
      mode?: "supervised" | "legacy";
      supervisorRegistered?: boolean;
      classification?: string;
      summary?: string;
      recoveryHint?: string;
      enginesRunning?: number;
    };

export type DaemonAction = "start" | "restart" | "restart-full" | "stop";

/** Menu-relevant projection of the detected daemon state. */
export interface DaemonMenuInfo {
  /** Whether a local grid/gridd binary is installed (default true). */
  installed?: boolean;
  state: "running" | "stopped" | "wedged";
  /** Bare version from `rk --version`; null when unparseable. */
  version: string | null;
  /** Explicit lifecycle action currently running, if any. */
  action: DaemonAction | null;
  /** Whether local control targets OS-supervised gridd or legacy tmux daemon. */
  mode?: "supervised" | "legacy";
  /** Optional offline diagnostic classification (e.g. server_down_engines_alive). */
  classification?: string;
}

export interface DaemonMenuItemModel {
  label: string;
  enabled: boolean;
}

export interface DaemonMenuModel {
  installed: boolean;
  statusLabel: string;
  start: DaemonMenuItemModel;
  restart: DaemonMenuItemModel;
  restartFull: DaemonMenuItemModel;
  stop: DaemonMenuItemModel;
}

export interface SuperviseStatusReport {
  supervisorSupported: boolean;
  registered: boolean;
  enabled: boolean;
  active: string;
  pid: number | null;
  stale: boolean;
  classification: string | null;
  serverRunning: boolean;
  httpHealthy: boolean;
  host: string | null;
  port: number | null;
  legacyTmuxRunning: boolean;
}

export interface SuperviseDiagnoseReport {
  classification: string;
  summary: string;
  recoveryHint: string | null;
  serverRunning: boolean;
  httpHealthy: boolean;
  host: string | null;
  port: number | null;
  legacyTmuxRunning: boolean;
  supervisorRegistered: boolean;
  supervisorActive: string | null;
  enginesTotal: number;
  enginesRunning: number;
}

/** Verdicts for a `state.db` gridd refuses to open: starting it again cannot work. */
const UNUSABLE_STORE_CLASSIFICATIONS: ReadonlySet<string> = new Set([
  "store_incompatible",
  "store_corrupt",
]);

/**
 * The cause and recovery step when the local store keeps gridd from starting,
 * else null. An older CLI never reports these verdicts, so it always gets null.
 */
export function unusableStoreError(
  report: { classification?: string; summary?: string; recoveryHint?: string | null } | null,
): string | null {
  if (!report?.classification || !UNUSABLE_STORE_CLASSIFICATIONS.has(report.classification)) {
    return null;
  }
  const cause = report.summary || "Grid server cannot open its saved workspace";
  return report.recoveryHint ? `${cause}\n${report.recoveryHint}` : cause;
}

export interface ServerStartWait<P extends { ok: boolean }> {
  ping: () => Promise<P>;
  /** Offline diagnosis, or null when it is unavailable (legacy daemon, older CLI). */
  diagnose: () => Promise<SuperviseDiagnoseReport | null>;
  delay: (ms: number) => Promise<void>;
  now: () => number;
  pollMs: number;
  timeoutMs: number;
  timeoutError: string;
}

/**
 * Poll until the started server answers, its store is found unusable, or the
 * wait times out. Diagnosis overlaps the poll delay so a healthy start connects
 * no later than it would without it. The store verdict must repeat on two polls
 * in a row: a first start briefly exposes a `state.db` whose schema is not
 * committed yet.
 */
export async function waitForServerStart<P extends { ok: boolean }>(
  wait: ServerStartWait<P>,
): Promise<P | { ok: false; error: string }> {
  const deadline = wait.now() + wait.timeoutMs;
  let storeError: string | null = null;
  let confirmed = false;
  for (;;) {
    const ping = await wait.ping();
    if (ping.ok) return ping;
    if (confirmed && storeError !== null) return { ok: false, error: storeError };
    if (wait.now() >= deadline) return { ok: false, error: wait.timeoutError };
    const [report] = await Promise.all([wait.diagnose(), wait.delay(wait.pollMs)]);
    const latest = unusableStoreError(report);
    confirmed = latest !== null && latest === storeError;
    storeError = latest;
  }
}

/**
 * Pure Daemon menu decision. An action in flight overlays the
 * detected state: its item gets progress copy and every lifecycle verb is
 * disabled until the action settles. When `installed === false` (clean Mac
 * without local CLI/gridd), returns a graceful optional disabled model.
 */
export function daemonMenuModel(info: DaemonMenuInfo): DaemonMenuModel {
  if (info.installed === false) {
    return {
      installed: false,
      statusLabel: "○ not installed (optional)",
      start: { label: "Start", enabled: false },
      restart: { label: "Restart", enabled: false },
      restartFull: { label: "Restart Full", enabled: false },
      stop: { label: "Stop", enabled: false },
    };
  }
  const status =
    info.state === "running"
      ? "● running"
      : info.state === "wedged"
        ? "◐ not responding"
        : info.classification === "server_down_engines_alive"
          ? "○ stopped (terminals alive)"
          : unusableStoreError(info) !== null
            ? "○ stopped (can't open saved workspace)"
            : "○ stopped";
  const modeSuffix = info.mode === "supervised" ? " · supervised" : "";
  const versionSuffix = info.version !== null ? ` · v${info.version}` : "";
  const start = { label: info.action === "start" ? "Starting…" : "Start", enabled: false };
  const restart = {
    label: info.action === "restart" ? "Restarting…" : "Restart",
    enabled: false,
  };
  const restartFull = {
    label: info.action === "restart-full" ? "Restarting (full)…" : "Restart Full",
    enabled: false,
  };
  const stop = { label: info.action === "stop" ? "Stopping…" : "Stop", enabled: false };
  if (info.action === null) {
    start.enabled = info.state === "stopped";
    restart.enabled = true;
    restartFull.enabled = true;
    stop.enabled = info.state !== "stopped";
  }
  return {
    installed: true,
    statusLabel: `${status}${modeSuffix}${versionSuffix}`,
    start,
    restart,
    restartFull,
    stop,
  };
}

/** The environment variables that relocate shll's managed root. */
export interface ShllEnv {
  SHLL_HOME?: string | undefined;
  XDG_DATA_HOME?: string | undefined;
}

/**
 * The bin directory of shll's managed installs. Must match shll's own
 * resolution order (`ManagedHomeWithEnv` in sahil87/shll): `$SHLL_HOME`, then
 * `$XDG_DATA_HOME/shll`, then `~/.local/share/shll`. Null where shll has no
 * installs.
 */
export function shllBinDir(platform: string, env: ShllEnv, homeDir: string): string | null {
  if (platform !== "darwin" && platform !== "linux") return null;
  const shllHome = env.SHLL_HOME?.trim();
  if (shllHome) return posix.join(shllHome, "bin");
  const dataHome = env.XDG_DATA_HOME?.trim();
  if (dataHome) return posix.join(dataHome, "shll", "bin");
  return posix.join(homeDir, ".local", "share", "shll", "bin");
}

/**
 * Per-platform brew bin directories. Windows has no rk daemon/tmux
 * concept — no dirs, local section suppressed.
 */
function brewBinDirs(platform: string): string[] {
  switch (platform) {
    case "darwin":
      return ["/opt/homebrew/bin", "/usr/local/bin"];
    case "linux":
      return ["/home/linuxbrew/.linuxbrew/bin", "/usr/local/bin"];
    default:
      return [];
  }
}

/**
 * Fixed rk binary candidates per platform, checked BEFORE any PATH lookup:
 * GUI-launched Electron does not inherit the login-shell PATH on macOS (it
 * gets `/usr/bin:/bin:…`), so neither a shll-managed nor a Homebrew-installed
 * `rk` resolves via PATH there. Linux GUI sessions have the same trap. shll
 * comes first: a Homebrew copy beside it is a leftover of the older install.
 */
export function rkCandidatePaths(
  platform: string,
  shllBin: string | null,
  binaryNames: string[] = ["grid"],
): string[] {
  const dirs = brewBinDirs(platform);
  const allDirs = shllBin === null ? dirs : [shllBin, ...dirs];
  return allDirs.flatMap((dir) => binaryNames.map((bin) => `${dir}/${bin}`));
}

/**
 * Add shll's and the platform's brew bin dirs to a PATH when missing — the spawn-site
 * half of the GUI PATH trap: resolving the rk BINARY via `rkCandidatePaths`
 * is not enough, because the spawned rk inherits Electron's GUI PATH
 * (`/usr/bin:/bin:…` on macOS) and its own `exec.LookPath("tmux")` then
 * fails. `main.ts` `runRk` passes the augmented PATH as an env override, and
 * the tmux server tree started by `rk daemon start` inherits it wholesale.
 * The brew dirs are appended so they never shadow system binaries. shll's dir
 * is prepended: it holds only the toolkit's own commands, and its managed
 * tmux must win over a system or Homebrew one.
 * Dirs already present are not duplicated; win32/unknown platforms (and a
 * PATH that already carries every dir) pass through unchanged.
 */
export function augmentPath(
  platform: string,
  currentPath: string | undefined,
  shllBin: string | null,
): string {
  const path = currentPath ?? "";
  const present = new Set(path.split(":").filter((p) => p !== ""));
  const before = shllBin !== null && !present.has(shllBin) ? [shllBin] : [];
  const after = brewBinDirs(platform).filter((dir) => !present.has(dir));
  if (path === "") return [...before, ...after].join(":");
  // Reuse an existing trailing separator rather than doubling it — "::" is an
  // empty PATH segment, which POSIX resolves as the current directory.
  const base = after.length > 0 && path.endsWith(":") ? path.slice(0, -1) : path;
  return [...before, base, ...after].join(":");
}

/**
 * Resolve the rk binary: first existing fixed candidate, else the bare "rk"
 * PATH fallback (whose absence surfaces as ENOENT at invocation time — the
 * not-installed signal).
 */
export function resolveRkBinary(
  candidates: string[],
  exists: (path: string) => boolean,
  fallback: string = "grid",
): string {
  return candidates.find((candidate) => exists(candidate)) ?? fallback;
}

/**
 * Pure existence check across fixed candidate paths and `PATH` directories
 * without spawning a subprocess. Allows a clean Mac with no local `grid`
 * CLI to skip subprocess probes cleanly.
 */
export function hasLocalCliBinary(
  candidates: readonly string[],
  pathEnv: string | undefined,
  binaryNames: readonly string[],
  exists: (path: string) => boolean,
  sep: string = ":",
): boolean {
  if (candidates.some((c) => exists(c))) return true;
  if (!pathEnv) return false;
  const dirs = pathEnv.split(sep).filter((d) => d.trim() !== "");
  for (const dir of dirs) {
    for (const bin of binaryNames) {
      if (exists(posix.join(dir, bin))) return true;
    }
  }
  return false;
}

/**
 * Parse `rk --version` output ("run-kit version v3.12.7") to the bare version
 * ("3.12.7"). Returns null on anything unrecognizable — callers omit the
 * version fragment rather than erroring (it is cosmetic).
 */
export function parseRkVersion(output: string): string | null {
  const match = /\bv?(\d+\.\d+\.\d+[^\s]*)/.exec(output);
  return match ? match[1] : null;
}

/**
 * Parse the `GET /api/sessions` response body to a session count. The
 * endpoint returns a JSON array of sessions; anything else is null (the
 * detail line degrades to the origin alone — never an error state).
 */
export function parseSessionCount(body: unknown): number | null {
  return Array.isArray(body) ? body.length : null;
}

/**
 * Parse the read-only `rk daemon status --json` running bit. Current rk wraps
 * the report in an envelope (`{"ok":true,"result":{daemon:…,port:…}}` /
 * `{"ok":false,"error":…}`); an older rk behind a newer shell emits the bare
 * report (`{"daemon":{…},"port":{…}}`). The envelope form is detected by a
 * boolean `ok`; `ok:false` yields null (the daemon detail line degrades,
 * never an error state).
 */
export function parseDaemonStatusRunning(output: string): boolean | null {
  let value: unknown;
  try {
    value = JSON.parse(output);
  } catch {
    return null;
  }
  if (typeof value !== "object" || value === null) return null;
  let report: unknown = value;
  if ("ok" in value && typeof value.ok === "boolean") {
    if (!value.ok) return null;
    report = "result" in value ? value.result : undefined;
  }
  if (typeof report !== "object" || report === null || !("daemon" in report)) return null;
  const daemon = report.daemon;
  if (typeof daemon !== "object" || daemon === null || !("running" in daemon)) return null;
  return typeof daemon.running === "boolean" ? daemon.running : null;
}

function unwrapEnvelope(output: string): Record<string, unknown> | null {
  let value: unknown;
  try {
    value = JSON.parse(output);
  } catch {
    return null;
  }
  if (typeof value !== "object" || value === null || Array.isArray(value)) return null;
  const obj = value as Record<string, unknown>;
  if ("ok" in obj && typeof obj.ok === "boolean") {
    if (!obj.ok) return null;
    if (typeof obj.result === "object" && obj.result !== null && !Array.isArray(obj.result)) {
      return obj.result as Record<string, unknown>;
    }
    return null;
  }
  return obj;
}

/**
 * Parse `grid daemon supervise diagnose --json` stdout into a compact
 * offline-capable summary (works even when local `gridd` HTTP API is down).
 */
export function parseSuperviseDiagnose(output: string): SuperviseDiagnoseReport | null {
  const report = unwrapEnvelope(output);
  if (!report) return null;
  if (typeof report.classification !== "string" || typeof report.summary !== "string") {
    return null;
  }
  const server =
    typeof report.server === "object" && report.server !== null
      ? (report.server as Record<string, unknown>)
      : {};
  const sup =
    typeof server.supervisor === "object" && server.supervisor !== null
      ? (server.supervisor as Record<string, unknown>)
      : null;
  const engineObj =
    typeof report.engine === "object" && report.engine !== null && !Array.isArray(report.engine)
      ? (report.engine as Record<string, unknown>)
      : null;
  let enginesTotal = 0;
  let enginesRunning = 0;
  if (engineObj) {
    enginesTotal = 1;
    if (engineObj.status === "running") {
      enginesRunning = 1;
    }
  } else {
    const engines = Array.isArray(report.engines) ? report.engines : [];
    enginesTotal = engines.length;
    for (const eng of engines) {
      if (
        typeof eng === "object" &&
        eng !== null &&
        "status" in eng &&
        (eng as { status?: unknown }).status === "running"
      ) {
        enginesRunning++;
      }
    }
  }
  return {
    classification: report.classification,
    summary: report.summary,
    recoveryHint: typeof report.recovery_hint === "string" ? report.recovery_hint : null,
    serverRunning: server.running === true,
    httpHealthy: server.http_healthy === true,
    host: typeof server.host === "string" ? server.host : null,
    port: typeof server.port === "number" && Number.isInteger(server.port) ? server.port : null,
    legacyTmuxRunning: server.legacy_tmux_running === true,
    supervisorRegistered: sup ? sup.registered === true : false,
    supervisorActive: sup && typeof sup.active === "string" ? sup.active : null,
    enginesTotal,
    enginesRunning,
  };
}

/**
 * Parse `grid daemon supervise status --json` stdout. Supports both the full
 * `DiagnoseReport` payload (emitted by `grid daemon supervise status --json`)
 * and direct `SuperviseStatus` objects.
 */
export function parseSuperviseStatus(output: string): SuperviseStatusReport | null {
  const report = unwrapEnvelope(output);
  if (!report) return null;

  // Direct SuperviseStatus shape: { registered, enabled, active, ... }
  if (typeof report.registered === "boolean") {
    return {
      supervisorSupported: true,
      registered: report.registered,
      enabled: report.enabled === true,
      active: typeof report.active === "string" ? report.active : "stopped",
      pid: typeof report.pid === "number" && Number.isInteger(report.pid) ? report.pid : null,
      stale: report.stale === true,
      classification: null,
      serverRunning: report.active === "running",
      httpHealthy: false,
      host: null,
      port: null,
      legacyTmuxRunning: false,
    };
  }

  // DiagnoseReport shape from `grid daemon supervise status --json`.
  const server =
    typeof report.server === "object" && report.server !== null
      ? (report.server as Record<string, unknown>)
      : null;
  if (!server) return null;
  const sup =
    typeof server.supervisor === "object" && server.supervisor !== null
      ? (server.supervisor as Record<string, unknown>)
      : null;
  const supervisorSupported = server.supervisor_supported === true || sup !== null;
  if (!sup || typeof sup.registered !== "boolean") {
    if (server.supervisor_supported === false) {
      return {
        supervisorSupported: false,
        registered: false,
        enabled: false,
        active: "stopped",
        pid: null,
        stale: false,
        classification: typeof report.classification === "string" ? report.classification : null,
        serverRunning: server.running === true,
        httpHealthy: server.http_healthy === true,
        host: typeof server.host === "string" ? server.host : null,
        port: typeof server.port === "number" && Number.isInteger(server.port) ? server.port : null,
        legacyTmuxRunning: server.legacy_tmux_running === true,
      };
    }
    return null;
  }

  return {
    supervisorSupported,
    registered: sup.registered,
    enabled: sup.enabled === true,
    active: typeof sup.active === "string" ? sup.active : "stopped",
    pid: typeof sup.pid === "number" && Number.isInteger(sup.pid) ? sup.pid : null,
    stale: sup.stale === true,
    classification: typeof report.classification === "string" ? report.classification : null,
    serverRunning: server.running === true,
    httpHealthy: server.http_healthy === true,
    host: typeof server.host === "string" ? server.host : null,
    port: typeof server.port === "number" && Number.isInteger(server.port) ? server.port : null,
    legacyTmuxRunning: server.legacy_tmux_running === true,
  };
}

/** Explicit argv slice for OS-supervised `gridd` lifecycle controls. */
export function superviseActionArgs(action: DaemonAction): string[] {
  const verb = action === "restart-full" ? "restart" : action;
  return ["daemon", "supervise", verb, "--json"];
}

/** Argv slice to register and immediately start supervised `gridd`. */
export function superviseInstallNowArgs(): string[] {
  return ["daemon", "supervise", "on", "--now", "--json"];
}

/**
 * Classify an `rk daemon start` failure as "daemon already running"
 * (internal/daemon.Start() errors on a live daemon). User intent behind
 * starting is to get in, so this failure mode is already-started SUCCESS —
 * the flow proceeds to the health poll.
 */
export function isDaemonAlreadyRunning(message: string): boolean {
  return /daemon already running/i.test(message);
}

/**
 * Classify an `execFile` rejection as the timeout kill: node enforces the
 * `timeout` option by SIGTERM-killing the child, which surfaces as
 * `signal: "SIGTERM"` with `code: null` (a normal failure carries an exit
 * code and no signal; ENOENT carries the string code "ENOENT"). The
 * raw-callback `execFile` form attaches no `stderr` to the error — unlike
 * the promisified one — so without an explicit branch a timeout surfaces as
 * node's generic "Command failed: /abs/path/rk …" message: a leaked binary
 * path saying nothing about time.
 */
export function isExecTimeout(err: unknown): boolean {
  if (typeof err !== "object" || err === null) return false;
  const signal = "signal" in err ? err.signal : undefined;
  const code = "code" in err ? err.code : undefined;
  return signal === "SIGTERM" && code === null;
}

/** The launchd-spawn flag of `rk daemon start|restart`; macOS only. */
export const VIA_LAUNCHD_FLAG = "--via-launchd";

/**
 * Args for the explicit daemon lifecycle verbs. On macOS the shell asks rk to
 * spawn the daemon through launchd, so the daemon, its tmux server and every
 * agent land in a launchd-owned resource coalition instead of the app's (the
 * Energy tab otherwise bills agent CPU to Grid). The flag is only added
 * when the installed rk advertises it in the verb's `--help` — an older rk
 * rejects unknown flags — so a missing or unreadable help text (`null`) and
 * every other platform get today's args unchanged.
 */
export function daemonActionArgs(
  action: Exclude<DaemonAction, "stop">,
  platform: string,
  helpText: string | null,
): string[] {
  const args =
    action === "start"
      ? ["daemon", "start"]
      : action === "restart"
        ? ["daemon", "restart"]
        : ["daemon", "restart", "--full"];
  if (platform === "darwin" && helpText !== null && helpAdvertisesFlag(helpText, VIA_LAUNCHD_FLAG)) {
    args.push(VIA_LAUNCHD_FLAG);
  }
  return args;
}

function helpAdvertisesFlag(helpText: string, flag: string): boolean {
  return new RegExp(`(^|[^A-Za-z0-9-])${flag}(?![A-Za-z0-9-])`).test(helpText);
}

function userFacingRkCommand(args: string[], cliName: string = "grid"): string {
  const visibleArgs = args.filter((arg) => arg !== "--full" && arg !== VIA_LAUNCHD_FLAG);
  return visibleArgs.length === 0 ? cliName : `${cliName} ${visibleArgs.join(" ")}`;
}

function reportsUnsupportedFullFlag(message: string): boolean {
  if (!message.includes("--full")) return false;
  return (
    /\b(?:unknown|unrecognized|unsupported|invalid|unexpected)\s+(?:flag|option|argument)\b[^\n]*--full\b/i.test(message) ||
    /\bflag provided but not defined\b[^\n]*--full\b/i.test(message) ||
    /\b(?:flag|option|argument)\b[^\n]*--full\b[^\n]*\bnot (?:defined|recognized|supported)\b/i.test(message)
  );
}

function sanitizeRkFailureText(message: string, binary: string, cliName: string = "grid"): string {
  let safe = message.trim();
  if (binary !== cliName) safe = safe.split(binary).join(cliName);
  safe = safe.replace(/(^|[^A-Za-z0-9_-])--full(?=$|[^A-Za-z0-9_-])/g, "$1");
  if (safe.includes("--full")) return "";
  return safe
    .split("\n")
    .map((line) => line.replace(/[ \t]{2,}/g, " ").replace(/[ \t]+`/g, "`").trimEnd())
    .join("\n")
    .trim();
}

/** The user-facing timeout message — public command label, never private flags or paths. */
export function rkTimeoutMessage(
  args: string[],
  timeoutMs: number,
  cliName: string = "grid",
): string {
  return `\`${userFacingRkCommand(args, cliName)}\` timed out after ${Math.round(timeoutMs / 1000)}s`;
}

/** Convert an execFile failure into text that is safe for dialogs and renderer error rows. */
export function rkInvocationErrorMessage(
  err: unknown,
  args: string[],
  timeoutMs: number,
  binary: string,
  callbackStderr?: string,
  cliName: string = "grid",
  productName: string = "Grid",
): string {
  if (isExecTimeout(err)) return rkTimeoutMessage(args, timeoutMs, cliName);
  let stderr = callbackStderr?.trim() ?? "";
  if (
    stderr === "" &&
    typeof err === "object" &&
    err !== null &&
    "stderr" in err &&
    typeof err.stderr === "string"
  ) {
    stderr = err.stderr.trim();
  }
  if (stderr !== "") {
    if (args.includes("--full") && reportsUnsupportedFullFlag(stderr)) {
      return `\`${userFacingRkCommand(args, cliName)}\` requires a newer ${productName} version; update ${productName} and try again`;
    }
    const sanitized = sanitizeRkFailureText(stderr, binary, cliName);
    if (sanitized !== "") return sanitized;
  }
  return `\`${userFacingRkCommand(args, cliName)}\` failed`;
}

// ─── Startup auto-start & structured lifecycle events ───────────────────────

export type LocalDaemonLifecyclePhase =
  | "idle"
  | "not_installed"
  | "stopped"
  | "starting"
  | "running"
  | "failed"
  | "wedged";

/** Structured local daemon lifecycle event emitted over `local-daemon:lifecycle`. */
export interface LocalDaemonLifecycleEvent {
  phase: LocalDaemonLifecyclePhase;
  origin?: string;
  hostname?: string;
  hostId?: string;
  version?: string | null;
  autoStart?: boolean;
  classification?: string;
  error?: string;
  recoveryHint?: string;
  timestamp: number;
}

/** Per-app-session state governing launch-only auto-start and explicit stop suppression. */
export interface AutoStartSessionState {
  /** True once the single app-launch auto-start evaluation has been claimed. */
  launchAttempted: boolean;
  /** True after an explicit user Stop action in this app session (never restarts). */
  explicitlyStopped: boolean;
  /** Most recent structured lifecycle event for pull-on-mount consumers. */
  lifecycle: LocalDaemonLifecycleEvent;
}

export function createAutoStartSessionState(now: number = Date.now()): AutoStartSessionState {
  return {
    launchAttempted: false,
    explicitlyStopped: false,
    lifecycle: { phase: "idle", timestamp: now },
  };
}

export type AutoStartSkipReason =
  | "already_attempted"
  | "explicitly_stopped"
  | "disabled_by_pref"
  | "not_installed"
  | "not_supervised"
  | "already_running"
  | "wedged"
  | "unusable_store";

export type AutoStartDecision =
  | {
      shouldStart: true;
      args: string[];
      origin: string;
      lifecycle: LocalDaemonLifecycleEvent;
    }
  | {
      shouldStart: false;
      reason: AutoStartSkipReason;
      lifecycle: LocalDaemonLifecycleEvent;
    };

/**
 * Pure launch-time auto-start policy for local supervised `gridd`.
 *
 * Starts asynchronously ONLY when:
 * - auto-start has not already run this session (`!session.launchAttempted`),
 * - the user has not explicitly stopped the server this session (`!session.explicitlyStopped`),
 * - `autoStartPref !== false` (default `true`),
 * - local `gridd` is installed in `"supervised"` mode with `state === "stopped"`, and
 * - the saved store is not already known to be incompatible/corrupt.
 */
export function evaluateStartupAutoStart(
  session: AutoStartSessionState,
  status: DaemonStatus,
  autoStartPref: boolean,
  now: number = Date.now(),
): AutoStartDecision {
  if (session.explicitlyStopped) {
    return {
      shouldStart: false,
      reason: "explicitly_stopped",
      lifecycle: {
        phase: "stopped",
        ...(status.installed ? { origin: status.origin, version: status.version } : {}),
        timestamp: now,
      },
    };
  }
  if (session.launchAttempted) {
    return {
      shouldStart: false,
      reason: "already_attempted",
      lifecycle: session.lifecycle,
    };
  }
  if (!status.installed) {
    return {
      shouldStart: false,
      reason: "not_installed",
      lifecycle: { phase: "not_installed", timestamp: now },
    };
  }
  if (status.state === "running") {
    return {
      shouldStart: false,
      reason: "already_running",
      lifecycle: {
        phase: "running",
        origin: status.origin,
        hostname: status.hostname,
        version: status.version,
        ...(status.classification ? { classification: status.classification } : {}),
        timestamp: now,
      },
    };
  }
  if (status.state === "wedged") {
    return {
      shouldStart: false,
      reason: "wedged",
      lifecycle: {
        phase: "wedged",
        origin: status.origin,
        version: status.version,
        ...(status.classification ? { classification: status.classification } : {}),
        ...(status.summary ? { error: status.summary } : {}),
        ...(status.recoveryHint ? { recoveryHint: status.recoveryHint } : {}),
        timestamp: now,
      },
    };
  }
  if (status.mode !== "supervised") {
    return {
      shouldStart: false,
      reason: "not_supervised",
      lifecycle: {
        phase: "stopped",
        origin: status.origin,
        version: status.version,
        ...(status.classification ? { classification: status.classification } : {}),
        ...(status.recoveryHint ? { recoveryHint: status.recoveryHint } : {}),
        timestamp: now,
      },
    };
  }
  if (autoStartPref === false) {
    return {
      shouldStart: false,
      reason: "disabled_by_pref",
      lifecycle: {
        phase: "stopped",
        origin: status.origin,
        version: status.version,
        ...(status.classification ? { classification: status.classification } : {}),
        ...(status.recoveryHint ? { recoveryHint: status.recoveryHint } : {}),
        timestamp: now,
      },
    };
  }
  const storeErr = unusableStoreError(status);
  if (storeErr !== null) {
    return {
      shouldStart: false,
      reason: "unusable_store",
      lifecycle: {
        phase: "failed",
        autoStart: true,
        origin: status.origin,
        version: status.version,
        ...(status.classification ? { classification: status.classification } : {}),
        error: status.summary || storeErr,
        ...(status.recoveryHint ? { recoveryHint: status.recoveryHint } : {}),
        timestamp: now,
      },
    };
  }
  const args = status.supervisorRegistered ? superviseActionArgs("start") : superviseInstallNowArgs();
  return {
    shouldStart: true,
    args,
    origin: status.origin,
    lifecycle: {
      phase: "starting",
      autoStart: true,
      origin: status.origin,
      version: status.version,
      ...(status.classification ? { classification: status.classification } : {}),
      timestamp: now,
    },
  };
}

/**
 * Record an explicit user `Stop Local Server` action so auto-start is
 * permanently suppressed for the remainder of the app session.
 */
export function markExplicitLocalDaemonStop(
  session: AutoStartSessionState,
  origin?: string,
  now: number = Date.now(),
): AutoStartSessionState {
  return {
    ...session,
    launchAttempted: true,
    explicitlyStopped: true,
    lifecycle: {
      phase: "stopped",
      ...(origin ? { origin } : {}),
      timestamp: now,
    },
  };
}

export type LocalAttachAction = "attach" | "reconnect" | "keep";

/**
 * Decide how an open desktop window should react when background auto-start
 * brings local `gridd` to `running`:
 * - `"attach"` when the window is currently offline (`offlineHostId` or null),
 *   so 0-host launches seamlessly land in the discovered local workspace.
 * - `"reconnect"` when the window is already bound to the local host (or its
 *   pre-promotion id), so a disconnected local view reconnects in place.
 * - `"keep"` when the window is viewing any other (e.g. remote) host, so the
 *   user's current view and remote navigation are never disrupted.
 */
export function decideLocalAttachAction(
  windowActiveHostId: string | null,
  targetHostId: string,
  previousLocalIds: readonly string[],
  offlineHostId: string,
): LocalAttachAction {
  if (windowActiveHostId === null || windowActiveHostId === offlineHostId) {
    return "attach";
  }
  if (windowActiveHostId === targetHostId || previousLocalIds.includes(windowActiveHostId)) {
    return "reconnect";
  }
  return "keep";
}
