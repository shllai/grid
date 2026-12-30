/**
 * Standalone OpenSSH local port-forwarding tunnel manager (electron-free).
 *
 * Manages per-host loopback forwards (`-L 127.0.0.1:<localPort>:127.0.0.1:<remotePort>`)
 * using the system OpenSSH client (`ssh`) spawned via `child_process.spawn` with
 * explicit argument slices — NEVER shell strings (Constitution I).
 *
 * Zero credentials, passwords, passphrases, or tokens are ever accepted or
 * persisted; authentication relies exclusively on OpenSSH (`~/.ssh/config`,
 * `ssh-agent`, key-based auth) and strict `known_hosts` verification.
 */
import { spawn } from "node:child_process";
import net from "node:net";
import { checkServerApiCompatibility, type HealthApiVersion } from "./api-version";

export const DEFAULT_SSH_REMOTE_PORT = 6133;
export const SSH_TUNNEL_MAX_TARGET_LENGTH = 255;
export const SSH_TUNNEL_MAX_IDENTITY_PATH_LENGTH = 1024;
export const SSH_TUNNEL_READY_TIMEOUT_MS = 12_000;
export const SSH_TUNNEL_STOP_GRACE_MS = 1500;

export const SSH_PREREQUISITES_HINT =
  "Requires OpenSSH client (`ssh`), key-based / ssh-agent / ~/.ssh/config auth, and a trusted known_hosts entry.";

export interface SshTunnelConfig {
  target: string;
  remotePort: number;
  sshPort?: number;
  identityFile?: string;
}

export type SshTunnelState = "idle" | "starting" | "connected" | "disconnected" | "error";

export type SshTunnelErrorCode =
  | "ssh_missing"
  | "host_key_failed"
  | "auth_failed"
  | "forward_failed"
  | "connection_refused"
  | "api_incompatible"
  | "timeout"
  | "unknown";

export interface SshTunnelStatus {
  hostId: string;
  state: SshTunnelState;
  localOrigin: string | null;
  localPort: number | null;
  lastError: string | null;
  errorCode: SshTunnelErrorCode | null;
  sshPrerequisites: string;
}

export interface SshTunnelTestResult {
  ok: boolean;
  error?: string;
  errorCode?: SshTunnelErrorCode;
  instanceName?: string;
  instanceColor?: string;
  canonicalUrl?: string;
  version?: string;
  os?: string;
  latencyMs?: number;
}

export type ValidateSshTunnelResult =
  | { ok: true; config: SshTunnelConfig }
  | { ok: false; error: string };

const CONTROL_CHARS = /[\u0000-\u001F\u007F]/;
const WHITESPACE_OR_CONTROL = /[\s\u0000-\u001F\u007F]/;
const SHELL_METACHARS = /[;&|`$()<>\\'"\n\r*?{}!]/;

const FORBIDDEN_TUNNEL_CREDENTIAL_KEYS = new Set([
  "password",
  "passwd",
  "pass",
  "passphrase",
  "token",
  "secret",
  "auth",
  "authorization",
  "privatekey",
  "private_key",
  "apikey",
  "api_key",
]);

function hasForbiddenKey(obj: Record<string, unknown>): string | null {
  for (const key of Object.keys(obj)) {
    const norm = key.trim().toLowerCase().replace(/-/g, "_");
    if (FORBIDDEN_TUNNEL_CREDENTIAL_KEYS.has(norm)) {
      return key;
    }
  }
  return null;
}

function parsePortValue(raw: unknown, fieldName: string): number | string {
  if (typeof raw === "number") {
    if (!Number.isInteger(raw) || raw < 1 || raw > 65535) {
      return `${fieldName} must be an integer between 1 and 65535`;
    }
    return raw;
  }
  if (typeof raw === "string" && raw.trim() !== "") {
    if (!/^\d+$/.test(raw.trim())) {
      return `${fieldName} must be an integer between 1 and 65535`;
    }
    const n = Number(raw.trim());
    if (!Number.isInteger(n) || n < 1 || n > 65535) {
      return `${fieldName} must be an integer between 1 and 65535`;
    }
    return n;
  }
  return `${fieldName} must be an integer between 1 and 65535`;
}

/**
 * Validate and normalize an SSH tunnel configuration. Rejects shell
 * metacharacters, leading `-`, whitespace/control characters, invalid ports,
 * and any credential/password/passphrase properties.
 */
export function validateSshTunnelConfig(raw: unknown): ValidateSshTunnelResult {
  if (typeof raw !== "object" || raw === null || Array.isArray(raw)) {
    return { ok: false, error: "SSH tunnel config must be an object" };
  }
  const obj = raw as Record<string, unknown>;
  const forbidden = hasForbiddenKey(obj);
  if (forbidden !== null) {
    return {
      ok: false,
      error: `SSH tunnel config must not include "${forbidden}" — use ssh-agent or key-based auth`,
    };
  }

  if (typeof obj.target !== "string") {
    return { ok: false, error: "SSH target is required (e.g. user@host or ~/.ssh/config alias)" };
  }
  const target = obj.target.trim();
  if (target === "") {
    return { ok: false, error: "SSH target is required (e.g. user@host or ~/.ssh/config alias)" };
  }
  if (target.length > SSH_TUNNEL_MAX_TARGET_LENGTH) {
    return {
      ok: false,
      error: `SSH target exceeds maximum length of ${SSH_TUNNEL_MAX_TARGET_LENGTH} characters`,
    };
  }
  if (target.startsWith("-")) {
    return { ok: false, error: "SSH target must not start with '-'" };
  }
  if (WHITESPACE_OR_CONTROL.test(target) || SHELL_METACHARS.test(target)) {
    return {
      ok: false,
      error: "SSH target contains unsupported whitespace, control, or shell characters",
    };
  }
  if (target.includes("://") || target.includes("/") || target.includes("?") || target.includes("#")) {
    return {
      ok: false,
      error: "Enter an SSH host or user@host (not an HTTP URL)",
    };
  }
  const atCount = target.split("@").length - 1;
  if (atCount > 1) {
    return { ok: false, error: "SSH target may contain at most one '@'" };
  }
  if (atCount === 1) {
    const [user, host] = target.split("@");
    if (!user || !host) {
      return { ok: false, error: "SSH target with '@' must be in user@host form" };
    }
  }

  let remotePort = DEFAULT_SSH_REMOTE_PORT;
  if (obj.remotePort !== undefined && obj.remotePort !== null && obj.remotePort !== "") {
    const parsed = parsePortValue(obj.remotePort, "Remote port");
    if (typeof parsed === "string") return { ok: false, error: parsed };
    remotePort = parsed;
  }

  let sshPort: number | undefined;
  if (obj.sshPort !== undefined && obj.sshPort !== null && obj.sshPort !== "") {
    const parsed = parsePortValue(obj.sshPort, "SSH port");
    if (typeof parsed === "string") return { ok: false, error: parsed };
    sshPort = parsed;
  }

  let identityFile: string | undefined;
  if (obj.identityFile !== undefined && obj.identityFile !== null) {
    if (typeof obj.identityFile !== "string") {
      return { ok: false, error: "Identity file path must be a string" };
    }
    const trimmedId = obj.identityFile.trim();
    if (trimmedId !== "") {
      if (trimmedId.length > SSH_TUNNEL_MAX_IDENTITY_PATH_LENGTH) {
        return { ok: false, error: "Identity file path is too long" };
      }
      if (CONTROL_CHARS.test(trimmedId) || trimmedId.startsWith("-")) {
        return { ok: false, error: "Identity file path is invalid" };
      }
      if (trimmedId.includes("-----BEGIN")) {
        return {
          ok: false,
          error: "Identity file must be a local file path, never private key contents",
        };
      }
      identityFile = trimmedId;
    }
  }

  return {
    ok: true,
    config: {
      target,
      remotePort,
      ...(sshPort !== undefined ? { sshPort } : {}),
      ...(identityFile !== undefined ? { identityFile } : {}),
    },
  };
}

export function sshTunnelConfigsEqual(
  a: SshTunnelConfig | undefined,
  b: SshTunnelConfig | undefined,
): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  return (
    a.target === b.target &&
    a.remotePort === b.remotePort &&
    a.sshPort === b.sshPort &&
    a.identityFile === b.identityFile
  );
}

/**
 * Build the explicit OpenSSH `ssh` argument vector for a non-interactive local
 * forward. Never sets `StrictHostKeyChecking=no` and never uses a shell.
 */
export function buildSshTunnelArgs(cfg: SshTunnelConfig, localPort: number): string[] {
  if (!Number.isInteger(localPort) || localPort < 1 || localPort > 65535) {
    throw new Error(`Invalid local port: ${localPort}`);
  }
  const args = [
    "-N",
    "-T",
    "-o",
    "BatchMode=yes",
    "-o",
    "ExitOnForwardFailure=yes",
    "-o",
    "ServerAliveInterval=15",
    "-o",
    "ServerAliveCountMax=3",
    "-o",
    "ConnectTimeout=10",
  ];
  if (cfg.sshPort !== undefined) {
    args.push("-p", String(cfg.sshPort));
  }
  if (cfg.identityFile !== undefined && cfg.identityFile !== "") {
    args.push("-i", cfg.identityFile);
  }
  args.push("-L", `127.0.0.1:${localPort}:127.0.0.1:${cfg.remotePort}`, "--", cfg.target);
  return args;
}

export function classifySshTunnelError(
  stderr: string,
  spawnErr?: unknown,
  target?: string,
  remotePort?: number,
): { code: SshTunnelErrorCode; message: string } {
  const errCode =
    typeof spawnErr === "object" && spawnErr !== null && "code" in spawnErr
      ? (spawnErr as { code?: unknown }).code
      : undefined;
  if (errCode === "ENOENT") {
    return {
      code: "ssh_missing",
      message:
        "OpenSSH client (`ssh`) was not found on PATH. Install OpenSSH to connect over an SSH tunnel.",
    };
  }

  const text = stderr.trim();
  if (/host key verification failed|known_hosts|remote host identification has changed/i.test(text)) {
    const hintTarget = target ? `ssh ${target}` : "ssh <target>";
    return {
      code: "host_key_failed",
      message: `SSH host key is not trusted in known_hosts. Run \`${hintTarget}\` in a terminal to verify and trust the host key.`,
    };
  }
  if (/permission denied|authentication failed|batchmode|no more authentication methods|publickey/i.test(text)) {
    return {
      code: "auth_failed",
      message:
        "SSH authentication failed (BatchMode requires key-based auth, ssh-agent, or ~/.ssh/config — password prompts are not supported).",
    };
  }
  if (
    /port forwarding failed|administratively prohibited|cannot assign requested address|address already in use|could not request local forwarding/i.test(
      text,
    )
  ) {
    const portNote = remotePort !== undefined ? ` on remote 127.0.0.1:${remotePort}` : "";
    return {
      code: "forward_failed",
      message: `SSH local port forwarding failed${portNote}. Verify AllowTcpForwarding and that gridd is listening remotely.`,
    };
  }
  if (
    /connection refused|could not resolve hostname|name or service not known|connection timed out|operation timed out|network is unreachable|no route to host/i.test(
      text,
    )
  ) {
    return {
      code: "connection_refused",
      message: text || "Could not reach SSH host or remote Grid port.",
    };
  }
  if (text !== "") {
    const firstLine = text.split("\n").map((l) => l.trim()).find(Boolean) ?? text;
    return { code: "unknown", message: firstLine };
  }
  if (spawnErr instanceof Error && spawnErr.message) {
    return { code: "unknown", message: spawnErr.message };
  }
  return { code: "unknown", message: "SSH tunnel closed unexpectedly" };
}

/** Allocate an ephemeral free loopback TCP port on `127.0.0.1`. */
export function allocateLoopbackPort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      if (!addr || typeof addr === "string") {
        srv.close(() => reject(new Error("Could not allocate loopback port")));
        return;
      }
      const { port } = addr;
      srv.close((err) => {
        if (err) reject(err);
        else resolve(port);
      });
    });
  });
}

function canConnectTcp(host: string, port: number, timeoutMs = 400): Promise<boolean> {
  return new Promise((resolve) => {
    const sock = net.createConnection({ host, port });
    let done = false;
    const finish = (ok: boolean) => {
      if (done) return;
      done = true;
      sock.destroy();
      resolve(ok);
    };
    sock.setTimeout(timeoutMs);
    sock.once("connect", () => finish(true));
    sock.once("timeout", () => finish(false));
    sock.once("error", () => finish(false));
  });
}

export interface TunnelChildLike {
  readonly pid?: number;
  readonly killed?: boolean;
  readonly exitCode: number | null;
  readonly stderr: NodeJS.ReadableStream | null;
  kill(signal?: NodeJS.Signals | number): boolean;
  once(event: "error", listener: (err: Error) => void): this;
  once(event: "exit", listener: (code: number | null, signal: NodeJS.Signals | null) => void): this;
}

export interface SshTunnelManagerDeps {
  sshBinary?: string;
  spawnFn?: (command: string, args: readonly string[]) => TunnelChildLike;
  allocatePortFn?: () => Promise<number>;
  tcpProbeFn?: (host: string, port: number) => Promise<boolean>;
  fetchFn?: (url: string, init?: { signal?: AbortSignal }) => Promise<Response>;
  readyTimeoutMs?: number;
  pollIntervalMs?: number;
  stopGraceMs?: number;
  onStatusChange?: (status: SshTunnelStatus) => void;
}

interface ActiveTunnelEntry {
  hostId: string;
  config: SshTunnelConfig;
  generation: number;
  state: SshTunnelState;
  localPort: number | null;
  localOrigin: string | null;
  lastError: string | null;
  errorCode: SshTunnelErrorCode | null;
  child: TunnelChildLike | null;
  stderrBuf: string;
  stopping: boolean;
  connectPromise: Promise<SshTunnelStatus> | null;
}

interface HealthProbeOutcome {
  ok: boolean;
  error?: string;
  errorCode?: SshTunnelErrorCode;
  instanceName?: string;
  instanceColor?: string;
  canonicalUrl?: string;
  version?: string;
  os?: string;
  latencyMs?: number;
}

async function probeTunneledHealth(
  origin: string,
  fetchFn: (url: string, init?: { signal?: AbortSignal }) => Promise<Response>,
): Promise<HealthProbeOutcome> {
  const start = Date.now();
  try {
    const res = await fetchFn(`${origin}/api/health`, {
      signal: AbortSignal.timeout(2500),
    });
    if (!res.ok) {
      return { ok: false, error: `Remote Grid returned HTTP ${res.status}`, errorCode: "connection_refused" };
    }
    const data = (await res.json()) as {
      status?: string;
      version?: string;
      api?: HealthApiVersion;
      host?: {
        hostname?: string;
        os?: string;
        instanceName?: string;
        instanceColor?: string;
        canonicalUrl?: string;
      };
      hostname?: string;
      os?: string;
      instanceName?: string;
      instanceColor?: string;
      canonicalUrl?: string;
    };
    if (!data || data.status !== "ok") {
      return { ok: false, error: "Unexpected response from remote /api/health", errorCode: "connection_refused" };
    }
    const compat = checkServerApiCompatibility(data.api);
    if (!compat.ok) {
      return { ok: false, error: compat.error, errorCode: "api_incompatible" };
    }
    return {
      ok: true,
      instanceName: data.host?.instanceName ?? data.instanceName ?? data.host?.hostname ?? data.hostname,
      instanceColor: data.host?.instanceColor ?? data.instanceColor,
      canonicalUrl: data.host?.canonicalUrl ?? data.canonicalUrl,
      version: data.version,
      os: data.host?.os ?? data.os,
      latencyMs: Date.now() - start,
    };
  } catch (err) {
    return {
      ok: false,
      error: err instanceof Error ? err.message : String(err),
      errorCode: "connection_refused",
    };
  }
}

function terminateChild(child: TunnelChildLike, graceMs: number): Promise<void> {
  if (child.exitCode !== null) return Promise.resolve();
  return new Promise((resolve) => {
    let settled = false;
    const done = () => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve();
    };
    child.once("exit", done);
    try {
      child.kill("SIGTERM");
    } catch {
      done();
      return;
    }
    const timer = setTimeout(() => {
      if (child.exitCode === null) {
        try {
          child.kill("SIGKILL");
        } catch {
          // ignore
        }
      }
      done();
    }, graceMs);
  });
}

function statusFromEntry(entry: ActiveTunnelEntry): SshTunnelStatus {
  return {
    hostId: entry.hostId,
    state: entry.state,
    localOrigin: entry.localOrigin,
    localPort: entry.localPort,
    lastError: entry.lastError,
    errorCode: entry.errorCode,
    sshPrerequisites: SSH_PREREQUISITES_HINT,
  };
}

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

/**
 * Manages active per-host OpenSSH tunnels in Electron's main process.
 * Remote VM `gridd`/`gmuxd` processes remain completely independent of local
 * `ssh` tunnel termination.
 */
export class SshTunnelManager {
  private readonly sshBinary: string;
  private readonly spawnFn: (command: string, args: readonly string[]) => TunnelChildLike;
  private readonly allocatePortFn: () => Promise<number>;
  private readonly tcpProbeFn: (host: string, port: number) => Promise<boolean>;
  private readonly fetchFn: (url: string, init?: { signal?: AbortSignal }) => Promise<Response>;
  private readonly readyTimeoutMs: number;
  private readonly pollIntervalMs: number;
  private readonly stopGraceMs: number;
  private readonly onStatusChange?: (status: SshTunnelStatus) => void;
  private readonly entries = new Map<string, ActiveTunnelEntry>();
  private nextGeneration = 1;

  constructor(deps: SshTunnelManagerDeps = {}) {
    this.sshBinary = deps.sshBinary ?? "ssh";
    this.spawnFn =
      deps.spawnFn ??
      ((cmd, args) =>
        spawn(cmd, [...args], {
          stdio: ["ignore", "ignore", "pipe"],
          windowsHide: true,
        }) as unknown as TunnelChildLike);
    this.allocatePortFn = deps.allocatePortFn ?? allocateLoopbackPort;
    this.tcpProbeFn = deps.tcpProbeFn ?? canConnectTcp;
    this.fetchFn = deps.fetchFn ?? ((url, init) => fetch(url, init));
    this.readyTimeoutMs = deps.readyTimeoutMs ?? SSH_TUNNEL_READY_TIMEOUT_MS;
    this.pollIntervalMs = deps.pollIntervalMs ?? 80;
    this.stopGraceMs = deps.stopGraceMs ?? SSH_TUNNEL_STOP_GRACE_MS;
    this.onStatusChange = deps.onStatusChange;
  }

  getStatus(hostId: string): SshTunnelStatus {
    const entry = this.entries.get(hostId);
    if (!entry) {
      return {
        hostId,
        state: "idle",
        localOrigin: null,
        localPort: null,
        lastError: null,
        errorCode: null,
        sshPrerequisites: SSH_PREREQUISITES_HINT,
      };
    }
    return statusFromEntry(entry);
  }

  listStatuses(): SshTunnelStatus[] {
    return Array.from(this.entries.values(), statusFromEntry);
  }

  private emitStatus(entry: ActiveTunnelEntry): void {
    this.onStatusChange?.(statusFromEntry(entry));
  }

  async connect(hostId: string, config: SshTunnelConfig): Promise<SshTunnelStatus> {
    const existing = this.entries.get(hostId);
    if (existing && sshTunnelConfigsEqual(existing.config, config)) {
      if (existing.state === "connected" && existing.child && existing.child.exitCode === null) {
        return statusFromEntry(existing);
      }
      if (existing.state === "starting" && existing.connectPromise) {
        return existing.connectPromise;
      }
    }

    await this.stop(hostId);

    const generation = this.nextGeneration++;
    const entry: ActiveTunnelEntry = {
      hostId,
      config,
      generation,
      state: "starting",
      localPort: null,
      localOrigin: null,
      lastError: null,
      errorCode: null,
      child: null,
      stderrBuf: "",
      stopping: false,
      connectPromise: null,
    };
    this.entries.set(hostId, entry);
    this.emitStatus(entry);

    const promise = this.startEntry(entry).finally(() => {
      if (entry.connectPromise === promise) {
        entry.connectPromise = null;
      }
    });
    entry.connectPromise = promise;
    return promise;
  }

  private isCurrent(entry: ActiveTunnelEntry): boolean {
    return this.entries.get(entry.hostId) === entry && !entry.stopping;
  }

  private async startEntry(entry: ActiveTunnelEntry): Promise<SshTunnelStatus> {
    let localPort: number;
    try {
      localPort = await this.allocatePortFn();
    } catch (err) {
      if (!this.isCurrent(entry)) return statusFromEntry(entry);
      entry.state = "error";
      entry.lastError = err instanceof Error ? err.message : String(err);
      entry.errorCode = "unknown";
      this.emitStatus(entry);
      return statusFromEntry(entry);
    }

    if (!this.isCurrent(entry)) return statusFromEntry(entry);
    entry.localPort = localPort;
    entry.localOrigin = `http://127.0.0.1:${localPort}`;

    const args = buildSshTunnelArgs(entry.config, localPort);
    let child: TunnelChildLike;
    try {
      child = this.spawnFn(this.sshBinary, args);
    } catch (err) {
      if (!this.isCurrent(entry)) return statusFromEntry(entry);
      const classified = classifySshTunnelError("", err, entry.config.target, entry.config.remotePort);
      entry.state = "error";
      entry.lastError = classified.message;
      entry.errorCode = classified.code;
      entry.localOrigin = null;
      entry.localPort = null;
      this.emitStatus(entry);
      return statusFromEntry(entry);
    }

    entry.child = child;
    child.stderr?.on("data", (chunk: Buffer | string) => {
      if (entry.stderrBuf.length < 8192) {
        entry.stderrBuf += typeof chunk === "string" ? chunk : chunk.toString("utf8");
      }
    });

    let spawnFailure: Error | null = null;
    let exitedEarly = false;

    child.once("error", (err) => {
      spawnFailure = err;
      if (entry.stopping || this.entries.get(entry.hostId) !== entry) return;
      const classified = classifySshTunnelError(
        entry.stderrBuf,
        err,
        entry.config.target,
        entry.config.remotePort,
      );
      entry.state = "error";
      entry.lastError = classified.message;
      entry.errorCode = classified.code;
      entry.localOrigin = null;
      entry.localPort = null;
      this.emitStatus(entry);
    });

    child.once("exit", (code) => {
      exitedEarly = true;
      if (entry.stopping || this.entries.get(entry.hostId) !== entry) return;
      if (entry.state === "connected") {
        const classified =
          entry.stderrBuf.trim() !== "" || (code !== null && code !== 0)
            ? classifySshTunnelError(
                entry.stderrBuf,
                spawnFailure ?? undefined,
                entry.config.target,
                entry.config.remotePort,
              )
            : { code: "unknown" as const, message: "SSH tunnel disconnected" };
        entry.state = "disconnected";
        entry.lastError = classified.message;
        entry.errorCode = classified.code;
        this.emitStatus(entry);
      } else if (entry.state === "starting") {
        const classified = classifySshTunnelError(
          entry.stderrBuf,
          spawnFailure ?? undefined,
          entry.config.target,
          entry.config.remotePort,
        );
        entry.state = "error";
        entry.lastError = classified.message;
        entry.errorCode = classified.code;
        entry.localOrigin = null;
        entry.localPort = null;
        this.emitStatus(entry);
      }
    });

    const deadline = Date.now() + this.readyTimeoutMs;
    while (this.isCurrent(entry) && !exitedEarly && spawnFailure === null) {
      const tcpUp = await this.tcpProbeFn("127.0.0.1", localPort);
      if (tcpUp && this.isCurrent(entry) && !exitedEarly) {
        const health = await probeTunneledHealth(entry.localOrigin!, this.fetchFn);
        if (health.ok) {
          if (!this.isCurrent(entry) || exitedEarly) break;
          entry.state = "connected";
          entry.lastError = null;
          entry.errorCode = null;
          this.emitStatus(entry);
          return statusFromEntry(entry);
        }
        if (health.errorCode === "api_incompatible") {
          entry.stopping = true;
          await terminateChild(child, this.stopGraceMs);
          if (this.entries.get(entry.hostId) === entry) {
            entry.state = "error";
            entry.lastError = health.error ?? "Incompatible Grid server API version";
            entry.errorCode = "api_incompatible";
            entry.localOrigin = null;
            entry.localPort = null;
            this.emitStatus(entry);
          }
          return statusFromEntry(entry);
        }
      }
      if (Date.now() >= deadline) {
        entry.stopping = true;
        await terminateChild(child, this.stopGraceMs);
        if (this.entries.get(entry.hostId) === entry) {
          const classified =
            entry.stderrBuf.trim() !== ""
              ? classifySshTunnelError(
                  entry.stderrBuf,
                  undefined,
                  entry.config.target,
                  entry.config.remotePort,
                )
              : {
                  code: "timeout" as const,
                  message: `Timed out waiting for Grid server on ${entry.config.target}:${entry.config.remotePort}`,
                };
          entry.state = "error";
          entry.lastError = classified.message;
          entry.errorCode = classified.code;
          entry.localOrigin = null;
          entry.localPort = null;
          this.emitStatus(entry);
        }
        return statusFromEntry(entry);
      }
      await delay(this.pollIntervalMs);
    }

    return statusFromEntry(entry);
  }

  async reconnect(hostId: string, config: SshTunnelConfig): Promise<SshTunnelStatus> {
    await this.stop(hostId);
    return this.connect(hostId, config);
  }

  /**
   * Ephemeral test probe for the Add/Edit SSH Tunnel dialog: opens a temporary
   * tunnel, probes `/api/health`, tears down the temporary tunnel immediately,
   * and returns the probed host identity or classified error.
   */
  async testConnection(config: SshTunnelConfig): Promise<SshTunnelTestResult> {
    const tempId = `__probe__${this.nextGeneration++}`;
    const status = await this.connect(tempId, config);
    try {
      if (status.state !== "connected" || !status.localOrigin) {
        return {
          ok: false,
          error: status.lastError ?? "Could not establish SSH tunnel",
          errorCode: status.errorCode ?? "unknown",
        };
      }
      const health = await probeTunneledHealth(status.localOrigin, this.fetchFn);
      if (!health.ok) {
        return {
          ok: false,
          error: health.error ?? "Health probe failed over SSH tunnel",
          errorCode: health.errorCode ?? "unknown",
        };
      }
      return {
        ok: true,
        instanceName: health.instanceName,
        instanceColor: health.instanceColor,
        canonicalUrl: health.canonicalUrl,
        version: health.version,
        os: health.os,
        latencyMs: health.latencyMs,
      };
    } finally {
      await this.stop(tempId);
    }
  }

  async stop(hostId: string): Promise<void> {
    const entry = this.entries.get(hostId);
    if (!entry) return;
    entry.stopping = true;
    this.entries.delete(hostId);
    if (entry.child) {
      await terminateChild(entry.child, this.stopGraceMs);
    }
  }

  async stopAll(): Promise<void> {
    const ids = Array.from(this.entries.keys());
    await Promise.all(ids.map((id) => this.stop(id)));
  }
}
