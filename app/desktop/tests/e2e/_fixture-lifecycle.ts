/**
 * Shared isolated-fixture process lifecycle, ownership tracking, bounded
 * teardown, survivor reporting, and resource-inventory helpers.
 *
 * Uses only Node builtins and erasable TypeScript syntax so it loads identically
 * under CommonJS (desktop Playwright), ESM (frontend Playwright), and native
 * Node execution (`bundled-ui-latency.mjs`, interruption test workers).
 *
 * Ownership invariants:
 * - Never matches or kills processes by global process name (`gridd`, `gmuxd`,
 *   `tmux`, `ssh`, `sshd`, `bash`, `zsh`).
 * - Every fixture tags spawned processes with a unique `GRID_TEST_FIXTURE_ID`
 *   env marker and tracks direct children, descendants, PID files/ledgers,
 *   ephemeral ports, and private `mkdtemp` root/tmux directories BEFORE waiting
 *   for readiness.
 * - Temporary `stop()` on `IsolatedGridDaemon` stops only `gridd` (and its own
 *   process group), preserving `gmuxd` and live terminals for restart tests.
 * - Final `destroy()` closes pages (with auth token + active-work confirmation),
 *   stops `gridd` (direct & supervised), stops `gmuxd`, kills isolated tmux
 *   servers strictly inside `this.tmuxDir` via `-S <socketPath>`, sweeps any
 *   reparented fixture-owned descendants even if `rootDir` was already removed,
 *   waits for exit with bounded SIGTERM -> SIGKILL escalation before deleting
 *   scratch directories, and returns a structured `TeardownReport`.
 */
import { execFileSync, spawn } from "node:child_process";
import type { ChildProcess } from "node:child_process";
import { randomUUID } from "node:crypto";
import {
  chmodSync,
  copyFileSync,
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  readlinkSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import net from "node:net";
import { tmpdir, userInfo } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

export const FIXTURE_ID_ENV = "GRID_TEST_FIXTURE_ID";

function selfFile(): string {
  const match = (new Error().stack ?? "").match(
    /\(?(file:\/\/[^)\s]+|[A-Za-z]:[\\/][^)]+|\/[^)]+):\d+:\d+/,
  );
  if (!match) throw new Error("could not locate _fixture-lifecycle.ts from its stack frame");
  return match[1].startsWith("file://") ? fileURLToPath(match[1]) : match[1];
}

const REPO_ROOT = join(dirname(selfFile()), "..", "..", "..", "..");
const BACKEND_DIR = join(REPO_ROOT, "app", "backend");

export interface ProcessRecord {
  pid: number;
  ppid: number;
  pgid: number;
  comm: string;
  args: string;
  matchReason: string;
}

export interface ListenerRecord {
  pid: number | null;
  port: number;
  address: string;
  comm: string;
}

export interface SocketRecord {
  path: string;
  kind: "gmux" | "tmux" | "unix";
}

export interface FixtureInventory {
  processes: ProcessRecord[];
  listeners: ListenerRecord[];
  sockets: SocketRecord[];
  hasOrphanedPolling: boolean;
}

export interface FixtureOwnershipSpec {
  fixtureId: string;
  rootDirs?: string[];
  trackedPids?: Iterable<number>;
  ports?: Iterable<number>;
  tmuxDirs?: string[];
}

export interface TeardownReport {
  fixtureId: string;
  label: string;
  rootDir?: string;
  elapsedMs: number;
  terminatedPids: number[];
  escalatedKillPids: number[];
  killedTmuxServers: string[];
  survivors: FixtureInventory;
  rootDirRemoved: boolean;
  clean: boolean;
}

export interface ManagedFixture {
  readonly fixtureId: string;
  readonly label: string;
  isDisposed(): boolean;
  dispose(): Promise<TeardownReport>;
  disposeSync(): void;
}

interface RawProcessInfo {
  pid: number;
  ppid: number;
  pgid: number;
  comm: string;
  args: string;
  envEntries: string[];
  argsAndEnv: string;
  cwd: string;
  exe: string;
}

const SIGNAL_EXIT_CODES: Record<string, number> = {
  SIGHUP: 129,
  SIGINT: 130,
  SIGTERM: 143,
};

function sleepSync(ms: number): void {
  if (ms <= 0) return;
  try {
    Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
  } catch {
    const end = Date.now() + ms;
    while (Date.now() < end) {
      // fallback busy wait only if SharedArrayBuffer is unavailable
    }
  }
}

function delay(ms: number): Promise<void> {
  return new Promise((r) => setTimeout(r, ms));
}

export function isPidAlive(pid: number): boolean {
  if (!Number.isInteger(pid) || pid <= 1) return false;
  try {
    process.kill(pid, 0);
    return true;
  } catch (err: unknown) {
    if (typeof err === "object" && err !== null && "code" in err && err.code === "EPERM") {
      return true;
    }
    return false;
  }
}

function normalizePath(p: string): string {
  const abs = resolve(p);
  return abs.length > 1 && abs.endsWith("/") ? abs.slice(0, -1) : abs;
}

function stripDeletedSuffix(p: string): string {
  return p.endsWith(" (deleted)") ? p.slice(0, -" (deleted)".length) : p;
}

function pathMatchesDir(candidate: string, dir: string): boolean {
  if (!candidate || !dir) return false;
  const clean = stripDeletedSuffix(candidate);
  return clean === dir || clean.startsWith(`${dir}/`);
}

const LEFT_BOUNDARY = new Set(["", " ", "\t", "\n", "=", '"', "'", ":", ",", "(", ";"]);
const RIGHT_BOUNDARY = new Set(["", " ", "\t", "\n", "/", '"', "'", ":", ",", ")", ";", "\0"]);

function textContainsPathToken(haystack: string, dir: string): boolean {
  if (!haystack || !dir) return false;
  let idx = haystack.indexOf(dir);
  while (idx !== -1) {
    const prev = idx > 0 ? haystack[idx - 1] : "";
    const next = idx + dir.length < haystack.length ? haystack[idx + dir.length] : "";
    if (LEFT_BOUNDARY.has(prev) && RIGHT_BOUNDARY.has(next)) {
      return true;
    }
    idx = haystack.indexOf(dir, idx + 1);
  }
  return false;
}

function textContainsEnvToken(haystack: string, token: string): boolean {
  if (!haystack || !token) return false;
  let idx = haystack.indexOf(token);
  while (idx !== -1) {
    const prev = idx > 0 ? haystack[idx - 1] : "";
    const next = idx + token.length < haystack.length ? haystack[idx + token.length] : "";
    const leftOk = prev === "" || prev === " " || prev === "\t" || prev === "\n" || prev === "\0";
    const rightOk = next === "" || next === " " || next === "\t" || next === "\n" || next === "\0";
    if (leftOk && rightOk) return true;
    idx = haystack.indexOf(token, idx + 1);
  }
  return false;
}

function listUserProcesses(): RawProcessInfo[] {
  if (process.platform === "linux") {
    return listLinuxProcesses();
  }
  return listPosixPsProcesses();
}

function listLinuxProcesses(): RawProcessInfo[] {
  const result: RawProcessInfo[] = [];
  let entries: string[];
  try {
    entries = readdirSync("/proc");
  } catch {
    return result;
  }

  for (const entry of entries) {
    if (!/^\d+$/.test(entry)) continue;
    const pid = Number(entry);
    if (!Number.isInteger(pid) || pid <= 1) continue;

    let stat: string;
    try {
      stat = readFileSync(`/proc/${pid}/stat`, "utf8");
    } catch {
      continue;
    }
    const rparen = stat.lastIndexOf(")");
    if (rparen === -1) continue;
    const fields = stat.slice(rparen + 2).trim().split(/\s+/);
    const state = fields[0] ?? "";
    if (state === "Z") continue; // ignore already-exited zombies awaiting reap
    const ppid = Number(fields[1] ?? 0);
    const pgid = Number(fields[2] ?? 0);

    let comm = "";
    try {
      comm = readFileSync(`/proc/${pid}/comm`, "utf8").trim();
    } catch {
      // process may have exited
    }

    let args = "";
    try {
      args = readFileSync(`/proc/${pid}/cmdline`, "utf8")
        .replace(/\0+/g, " ")
        .trim();
    } catch {
      // ignore
    }

    let envEntries: string[] = [];
    try {
      const rawEnv = readFileSync(`/proc/${pid}/environ`, "utf8");
      if (rawEnv) {
        envEntries = rawEnv.split("\0").filter((item) => item.length > 0);
      }
    } catch {
      // unreadable environ belongs to another user or kernel thread
    }

    let cwd = "";
    try {
      cwd = readlinkSync(`/proc/${pid}/cwd`);
    } catch {
      // ignore
    }

    let exe = "";
    try {
      exe = readlinkSync(`/proc/${pid}/exe`);
    } catch {
      // ignore
    }

    result.push({
      pid,
      ppid,
      pgid,
      comm,
      args,
      envEntries,
      argsAndEnv: "",
      cwd,
      exe,
    });
  }
  return result;
}

function listPosixPsProcesses(): RawProcessInfo[] {
  const result: RawProcessInfo[] = [];
  const uid = process.getuid?.();
  const baseArgs = uid !== undefined ? ["-u", String(uid)] : ["-e"];
  let rawPs = "";
  try {
    rawPs = execFileSync("ps", [...baseArgs, "-ww", "-o", "pid=,ppid=,pgid=,comm=,args="], {
      encoding: "utf8",
      timeout: 3_000,
      stdio: ["ignore", "pipe", "ignore"],
    });
  } catch {
    return result;
  }

  const envByPid = new Map<number, string>();
  if (process.platform === "darwin") {
    try {
      const rawEnv = execFileSync("ps", [...baseArgs, "-Eww", "-o", "pid=,args="], {
        encoding: "utf8",
        timeout: 3_000,
        stdio: ["ignore", "pipe", "ignore"],
      });
      for (const line of rawEnv.split("\n")) {
        const m = line.match(/^\s*(\d+)\s+(.*)$/);
        if (m) envByPid.set(Number(m[1]), m[2]);
      }
    } catch {
      // best-effort on macOS
    }
  }

  for (const line of rawPs.split("\n")) {
    const m = line.match(/^\s*(\d+)\s+(\d+)\s+(\d+)\s+(\S+)\s*(.*)$/);
    if (!m) continue;
    const pid = Number(m[1]);
    if (!Number.isInteger(pid) || pid <= 1) continue;
    result.push({
      pid,
      ppid: Number(m[2]),
      pgid: Number(m[3]),
      comm: m[4],
      args: m[5] ?? "",
      envEntries: [],
      argsAndEnv: envByPid.get(pid) ?? "",
      cwd: "",
      exe: "",
    });
  }
  return result;
}

function getProtectedProcessSets(allProcs: RawProcessInfo[]): {
  pids: Set<number>;
  pgids: Set<number>;
} {
  const byPid = new Map<number, RawProcessInfo>();
  for (const p of allProcs) byPid.set(p.pid, p);

  const pids = new Set<number>([process.pid]);
  const pgids = new Set<number>();

  let cur: number | undefined = process.pid;
  const visited = new Set<number>();
  while (cur !== undefined && cur > 1 && !visited.has(cur)) {
    visited.add(cur);
    pids.add(cur);
    const info = byPid.get(cur);
    if (info) {
      if (info.pgid > 1) pgids.add(info.pgid);
      cur = info.ppid;
    } else if (cur === process.pid && process.ppid > 1) {
      cur = process.ppid;
    } else {
      break;
    }
  }
  return { pids, pgids };
}

export function findOwnedProcesses(spec: FixtureOwnershipSpec): ProcessRecord[] {
  const allProcs = listUserProcesses();
  const protectedSets = getProtectedProcessSets(allProcs);
  const trackedSet = new Set<number>();
  if (spec.trackedPids) {
    for (const pid of spec.trackedPids) {
      if (Number.isInteger(pid) && pid > 1 && !protectedSets.pids.has(pid)) {
        trackedSet.add(pid);
      }
    }
  }
  const normalizedDirs = (spec.rootDirs ?? [])
    .filter((d) => typeof d === "string" && d.length > 0)
    .map(normalizePath);
  const fixtureEnvNeedle = spec.fixtureId ? `${FIXTURE_ID_ENV}=${spec.fixtureId}` : "";

  const matched = new Map<number, ProcessRecord>();
  const childrenByPpid = new Map<number, RawProcessInfo[]>();

  for (const p of allProcs) {
    const list = childrenByPpid.get(p.ppid);
    if (list) list.push(p);
    else childrenByPpid.set(p.ppid, [p]);
  }

  for (const p of allProcs) {
    if (protectedSets.pids.has(p.pid)) continue;
    let reason = "";
    if (trackedSet.has(p.pid)) {
      reason = "tracked-pid";
    } else if (
      fixtureEnvNeedle &&
      (p.envEntries.includes(fixtureEnvNeedle) || textContainsEnvToken(p.argsAndEnv, fixtureEnvNeedle))
    ) {
      reason = "fixture-id";
    } else if (normalizedDirs.length > 0) {
      for (const dir of normalizedDirs) {
        if (
          pathMatchesDir(p.cwd, dir) ||
          pathMatchesDir(p.exe, dir) ||
          textContainsPathToken(p.args, dir) ||
          textContainsPathToken(p.argsAndEnv, dir) ||
          p.envEntries.some((entry) => {
            const eq = entry.indexOf("=");
            if (eq === -1) return false;
            const val = entry.slice(eq + 1);
            return pathMatchesDir(val, dir) || textContainsPathToken(val, dir);
          })
        ) {
          reason = "root-dir";
          break;
        }
      }
    }
    if (reason) {
      matched.set(p.pid, {
        pid: p.pid,
        ppid: p.ppid,
        pgid: p.pgid,
        comm: p.comm,
        args: p.args,
        matchReason: reason,
      });
    }
  }

  // BFS descendant closure starting from direct matches and any tracked PIDs.
  const queue: number[] = [...matched.keys()];
  for (const pid of trackedSet) {
    if (!matched.has(pid)) queue.push(pid);
  }
  const visited = new Set<number>(queue);
  while (queue.length > 0) {
    const parentPid = queue.shift()!;
    const kids = childrenByPpid.get(parentPid);
    if (!kids) continue;
    for (const child of kids) {
      if (protectedSets.pids.has(child.pid)) continue;
      if (!matched.has(child.pid)) {
        matched.set(child.pid, {
          pid: child.pid,
          ppid: child.ppid,
          pgid: child.pgid,
          comm: child.comm,
          args: child.args,
          matchReason: "descendant",
        });
      }
      if (!visited.has(child.pid)) {
        visited.add(child.pid);
        queue.push(child.pid);
      }
    }
  }

  return [...matched.values()].sort((a, b) => a.pid - b.pid);
}

function isLoopbackAddress(addr: string): boolean {
  const clean = addr.replace(/^\[|\]$/g, "");
  return (
    clean === "127.0.0.1" ||
    clean === "::1" ||
    clean === "localhost" ||
    clean === "*" ||
    clean === "0.0.0.0" ||
    clean === "::"
  );
}

function parseAddressPort(endpoint: string): { address: string; port: number } | null {
  const lastColon = endpoint.lastIndexOf(":");
  if (lastColon === -1) return null;
  const port = Number(endpoint.slice(lastColon + 1));
  if (!Number.isInteger(port) || port <= 0) return null;
  return { address: endpoint.slice(0, lastColon), port };
}

function collectListeningSockets(
  matchedPids: Set<number>,
  trackedPorts: Set<number>,
): ListenerRecord[] {
  if (matchedPids.size === 0 && trackedPorts.size === 0) return [];
  const listeners: ListenerRecord[] = [];
  const seen = new Set<string>();

  const addListener = (rec: ListenerRecord) => {
    const key = `${rec.pid ?? "?"}:${rec.address}:${rec.port}`;
    if (seen.has(key)) return;
    seen.add(key);
    listeners.push(rec);
  };

  if (process.platform === "linux") {
    try {
      const out = execFileSync("ss", ["-H", "-ltnp"], {
        encoding: "utf8",
        timeout: 3_000,
        stdio: ["ignore", "pipe", "ignore"],
      });
      for (const line of out.split("\n")) {
        const trimmed = line.trim();
        if (!trimmed) continue;
        const parts = trimmed.split(/\s+/);
        if (parts.length < 4) continue;
        const local = parseAddressPort(parts[3]);
        if (!local) continue;

        const usersCol = parts.slice(5).join(" ");
        const matches = [...usersCol.matchAll(/\("([^"]+)",pid=(\d+)/g)];
        if (matches.length > 0) {
          for (const m of matches) {
            const comm = m[1];
            const pid = Number(m[2]);
            const ownedByPid = matchedPids.has(pid);
            const ownedByPort = trackedPorts.has(local.port) && isLoopbackAddress(local.address);
            if (ownedByPid || ownedByPort) {
              addListener({ pid, port: local.port, address: local.address, comm });
            }
          }
        } else {
          const ownedByPort = trackedPorts.has(local.port) && isLoopbackAddress(local.address);
          if (ownedByPort) {
            addListener({ pid: null, port: local.port, address: local.address, comm: "" });
          }
        }
      }
      return listeners;
    } catch {
      // fall through to lsof
    }
  }

  try {
    const out = execFileSync("lsof", ["-nP", "-iTCP", "-sTCP:LISTEN", "-FpcPn"], {
      encoding: "utf8",
      timeout: 3_000,
      stdio: ["ignore", "pipe", "ignore"],
    });
    let curPid: number | null = null;
    let curComm = "";
    for (const line of out.split("\n")) {
      if (!line) continue;
      const tag = line[0];
      const val = line.slice(1);
      if (tag === "p") {
        curPid = Number(val);
        curComm = "";
      } else if (tag === "c") {
        curComm = val;
      } else if (tag === "n") {
        const local = parseAddressPort(val);
        if (!local) continue;
        const ownedByPid = curPid !== null && matchedPids.has(curPid);
        const ownedByPort = trackedPorts.has(local.port) && isLoopbackAddress(local.address);
        if (ownedByPid || ownedByPort) {
          addListener({ pid: curPid, port: local.port, address: local.address, comm: curComm });
        }
      }
    }
  } catch {
    // lsof unavailable or exited non-zero without listeners
  }

  return listeners;
}

function scanSocketsUnderDir(dir: string, out: SocketRecord[], seen: Set<string>, depth = 0): void {
  if (depth > 5 || !existsSync(dir)) return;
  let entries: string[];
  try {
    entries = readdirSync(dir);
  } catch {
    return;
  }
  for (const name of entries) {
    const full = join(dir, name);
    if (seen.has(full)) continue;
    let st;
    try {
      st = lstatSync(full);
    } catch {
      continue;
    }
    if (st.isSocket()) {
      seen.add(full);
      const kind: SocketRecord["kind"] =
        name === "gmux.sock" ? "gmux" : full.includes("/tmux-") ? "tmux" : "unix";
      out.push({ path: full, kind });
    } else if (st.isDirectory()) {
      scanSocketsUnderDir(full, out, seen, depth + 1);
    }
  }
}

export function collectFixtureInventory(spec: FixtureOwnershipSpec): FixtureInventory {
  const processes = findOwnedProcesses(spec);
  const matchedPids = new Set<number>(processes.map((p) => p.pid));
  const trackedPorts = new Set<number>();
  if (spec.ports) {
    for (const port of spec.ports) {
      if (Number.isInteger(port) && port > 0) trackedPorts.add(port);
    }
  }
  const listeners = collectListeningSockets(matchedPids, trackedPorts);

  const sockets: SocketRecord[] = [];
  const seenSockets = new Set<string>();
  for (const dir of spec.rootDirs ?? []) {
    scanSocketsUnderDir(dir, sockets, seenSockets);
  }
  for (const tmuxDir of spec.tmuxDirs ?? []) {
    scanSocketsUnderDir(tmuxDir, sockets, seenSockets);
  }

  const hasOrphanedPolling = processes.some(
    (p) => p.comm === "gridd" || p.comm === "lsof" || p.args.includes("lsof -nP -iTCP"),
  );

  return {
    processes,
    listeners,
    sockets,
    hasOrphanedPolling,
  };
}

function readSinglePidFile(pidFile: string): number | null {
  try {
    const pid = Number(readFileSync(pidFile, "utf8").trim());
    return Number.isInteger(pid) && pid > 1 ? pid : null;
  } catch {
    return null;
  }
}

function readPidLedgerFile(ledgerFile: string): number[] {
  const pids: number[] = [];
  try {
    const raw = readFileSync(ledgerFile, "utf8");
    for (const line of raw.split(/\r?\n/)) {
      const pid = Number(line.trim());
      if (Number.isInteger(pid) && pid > 1) pids.push(pid);
    }
  } catch {
    // ignore missing ledger
  }
  return pids;
}

function readJsonPidFile(jsonFile: string): number | null {
  try {
    const parsed = JSON.parse(readFileSync(jsonFile, "utf8")) as { pid?: unknown };
    const pid = typeof parsed.pid === "number" ? parsed.pid : Number(parsed.pid);
    return Number.isInteger(pid) && pid > 1 ? pid : null;
  } catch {
    return null;
  }
}

function sanitizedTmuxEnv(tmuxDir: string): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = { ...process.env, TMUX_TMPDIR: tmuxDir };
  delete env.TMUX;
  delete env.TMUX_PANE;
  return env;
}

export function killIsolatedTmuxDir(
  tmuxDir: string,
  timeoutMs = 3_000,
): { killedServers: string[]; capturedPids: number[] } {
  const killedServers: string[] = [];
  const capturedPids = new Set<number>();
  if (!tmuxDir || !existsSync(tmuxDir)) {
    return { killedServers, capturedPids: [] };
  }

  const uid = process.getuid?.();
  if (uid === undefined) {
    return { killedServers, capturedPids: [] };
  }
  const sockDir = join(tmuxDir, `tmux-${uid}`);
  if (!existsSync(sockDir)) {
    return { killedServers, capturedPids: [] };
  }

  let entries: string[];
  try {
    entries = readdirSync(sockDir);
  } catch {
    return { killedServers, capturedPids: [] };
  }

  const env = sanitizedTmuxEnv(tmuxDir);
  for (const name of entries) {
    const sockPath = join(sockDir, name);
    try {
      const st = lstatSync(sockPath);
      if (!st.isSocket()) continue;
    } catch {
      continue;
    }

    // Capture server PID and pane PIDs before kill-server so any surviving
    // pane shells can still be waited on and reaped if needed.
    try {
      const srvPidRaw = execFileSync(
        "tmux",
        ["-S", sockPath, "display-message", "-p", "#{pid}"],
        { env, encoding: "utf8", timeout: Math.min(timeoutMs, 1_500), stdio: ["ignore", "pipe", "ignore"] },
      ).trim();
      const srvPid = Number(srvPidRaw);
      if (Number.isInteger(srvPid) && srvPid > 1) capturedPids.add(srvPid);
    } catch {
      // server may already be dead or socket stale
    }

    try {
      const panePidsRaw = execFileSync(
        "tmux",
        ["-S", sockPath, "list-panes", "-a", "-F", "#{pane_pid}"],
        { env, encoding: "utf8", timeout: Math.min(timeoutMs, 1_500), stdio: ["ignore", "pipe", "ignore"] },
      );
      for (const line of panePidsRaw.split(/\r?\n/)) {
        const pid = Number(line.trim());
        if (Number.isInteger(pid) && pid > 1) capturedPids.add(pid);
      }
    } catch {
      // ignore
    }

    try {
      execFileSync("tmux", ["-S", sockPath, "kill-server"], {
        env,
        timeout: timeoutMs,
        stdio: "ignore",
      });
      killedServers.push(name);
    } catch {
      // server may have already exited
    }

    try {
      rmSync(sockPath, { force: true });
    } catch {
      // ignore
    }
  }

  return { killedServers, capturedPids: [...capturedPids] };
}

export async function terminatePidsBounded(
  pids: Iterable<number>,
  opts: {
    graceMs?: number;
    killWaitMs?: number;
    signalProcessGroups?: Iterable<number>;
  } = {},
): Promise<{
  terminatedPids: number[];
  escalatedKillPids: number[];
  survivingPids: number[];
}> {
  const graceMs = opts.graceMs ?? 2_500;
  const killWaitMs = opts.killWaitMs ?? 1_500;
  const allProcs = listUserProcesses();
  const protectedSets = getProtectedProcessSets(allProcs);

  const targets = new Set<number>();
  for (const pid of pids) {
    if (Number.isInteger(pid) && pid > 1 && !protectedSets.pids.has(pid) && isPidAlive(pid)) {
      targets.add(pid);
    }
  }

  const safePgids = new Set<number>();
  if (opts.signalProcessGroups) {
    for (const pgid of opts.signalProcessGroups) {
      if (Number.isInteger(pgid) && pgid > 1 && !protectedSets.pgids.has(pgid)) {
        safePgids.add(pgid);
      }
    }
  }

  if (targets.size === 0 && safePgids.size === 0) {
    return { terminatedPids: [], escalatedKillPids: [], survivingPids: [] };
  }

  for (const pgid of safePgids) {
    try {
      process.kill(-pgid, "SIGTERM");
    } catch {
      // group may already be empty
    }
  }
  for (const pid of targets) {
    try {
      process.kill(pid, "SIGTERM");
    } catch {
      // already exited
    }
  }

  const graceDeadline = Date.now() + graceMs;
  while (Date.now() < graceDeadline) {
    let anyAlive = false;
    for (const pid of targets) {
      if (isPidAlive(pid)) {
        anyAlive = true;
        break;
      }
    }
    if (!anyAlive) break;
    await delay(25);
  }

  const escalatedKillPids: number[] = [];
  for (const pid of targets) {
    if (isPidAlive(pid)) {
      escalatedKillPids.push(pid);
    }
  }

  if (escalatedKillPids.length > 0) {
    for (const pgid of safePgids) {
      try {
        process.kill(-pgid, "SIGKILL");
      } catch {
        // ignore
      }
    }
    for (const pid of escalatedKillPids) {
      try {
        process.kill(pid, "SIGKILL");
      } catch {
        // ignore
      }
    }

    const killDeadline = Date.now() + killWaitMs;
    while (Date.now() < killDeadline) {
      let anyAlive = false;
      for (const pid of escalatedKillPids) {
        if (isPidAlive(pid)) {
          anyAlive = true;
          break;
        }
      }
      if (!anyAlive) break;
      await delay(25);
    }
  }

  const terminatedPids: number[] = [];
  const survivingPids: number[] = [];
  for (const pid of targets) {
    if (isPidAlive(pid)) survivingPids.push(pid);
    else terminatedPids.push(pid);
  }

  return { terminatedPids, escalatedKillPids, survivingPids };
}

function terminatePidsBoundedSync(
  pids: Iterable<number>,
  opts: {
    graceMs?: number;
    killWaitMs?: number;
    signalProcessGroups?: Iterable<number>;
  } = {},
): void {
  const graceMs = opts.graceMs ?? 600;
  const killWaitMs = opts.killWaitMs ?? 400;
  const allProcs = listUserProcesses();
  const protectedSets = getProtectedProcessSets(allProcs);

  const targets = new Set<number>();
  for (const pid of pids) {
    if (Number.isInteger(pid) && pid > 1 && !protectedSets.pids.has(pid) && isPidAlive(pid)) {
      targets.add(pid);
    }
  }
  const safePgids = new Set<number>();
  if (opts.signalProcessGroups) {
    for (const pgid of opts.signalProcessGroups) {
      if (Number.isInteger(pgid) && pgid > 1 && !protectedSets.pgids.has(pgid)) {
        safePgids.add(pgid);
      }
    }
  }
  if (targets.size === 0 && safePgids.size === 0) return;

  for (const pgid of safePgids) {
    try {
      process.kill(-pgid, "SIGTERM");
    } catch {
      // ignore
    }
  }
  for (const pid of targets) {
    try {
      process.kill(pid, "SIGTERM");
    } catch {
      // ignore
    }
  }

  const graceDeadline = Date.now() + graceMs;
  while (Date.now() < graceDeadline) {
    let anyAlive = false;
    for (const pid of targets) {
      if (isPidAlive(pid)) {
        anyAlive = true;
        break;
      }
    }
    if (!anyAlive) return;
    sleepSync(25);
  }

  const stillAlive: number[] = [];
  for (const pid of targets) {
    if (isPidAlive(pid)) stillAlive.push(pid);
  }
  if (stillAlive.length === 0) return;

  for (const pgid of safePgids) {
    try {
      process.kill(-pgid, "SIGKILL");
    } catch {
      // ignore
    }
  }
  for (const pid of stillAlive) {
    try {
      process.kill(pid, "SIGKILL");
    } catch {
      // ignore
    }
  }

  const killDeadline = Date.now() + killWaitMs;
  while (Date.now() < killDeadline) {
    let anyAlive = false;
    for (const pid of stillAlive) {
      if (isPidAlive(pid)) {
        anyAlive = true;
        break;
      }
    }
    if (!anyAlive) return;
    sleepSync(25);
  }
}

class FixtureRegistry {
  private readonly fixtures = new Set<ManagedFixture>();
  private installed = false;
  private signalInProgress = false;
  private readonly signalHandlers = new Map<NodeJS.Signals, () => void>();

  register(fixture: ManagedFixture): void {
    this.fixtures.add(fixture);
    this.ensureHooks();
  }

  unregister(fixture: ManagedFixture): void {
    this.fixtures.delete(fixture);
  }

  activeCount(): number {
    return this.fixtures.size;
  }

  async disposeAll(): Promise<TeardownReport[]> {
    const items = [...this.fixtures].reverse();
    const reports: TeardownReport[] = [];
    for (const item of items) {
      if (item.isDisposed()) {
        this.fixtures.delete(item);
        continue;
      }
      try {
        reports.push(await item.dispose());
      } catch {
        // continue tearing down remaining fixtures
      }
    }
    return reports;
  }

  disposeAllSync(): void {
    const items = [...this.fixtures].reverse();
    for (const item of items) {
      if (item.isDisposed()) {
        this.fixtures.delete(item);
        continue;
      }
      try {
        item.disposeSync();
      } catch {
        // best-effort on synchronous exit
      }
    }
  }

  private ensureHooks(): void {
    if (this.installed) return;
    this.installed = true;

    const signals: NodeJS.Signals[] = ["SIGINT", "SIGTERM", "SIGHUP"];
    for (const sig of signals) {
      const handler = () => {
        const otherListeners = process.listenerCount(sig) - 1;
        if (this.fixtures.size === 0) {
          if (otherListeners === 0) {
            process.removeListener(sig, handler);
            try {
              process.kill(process.pid, sig);
            } catch {
              process.exit(SIGNAL_EXIT_CODES[sig] ?? 1);
            }
          }
          return;
        }

        if (this.signalInProgress) return;
        this.signalInProgress = true;

        const cleanupPromise = Promise.race([
          this.disposeAll(),
          delay(6_000).then(() => {
            this.disposeAllSync();
          }),
        ]);

        if (otherListeners === 0) {
          void cleanupPromise.finally(() => {
            this.disposeAllSync();
            process.exit(SIGNAL_EXIT_CODES[sig] ?? 1);
          });
        } else {
          // Another runner (e.g. Playwright) owns process exit; run async
          // teardown now and let the synchronous `exit` hook finish anything
          // still alive if the runner exits early.
          void cleanupPromise.finally(() => {
            this.signalInProgress = false;
          });
        }
      };
      this.signalHandlers.set(sig, handler);
      process.on(sig, handler);
    }

    process.on("exit", () => {
      if (this.fixtures.size > 0) {
        this.disposeAllSync();
      }
    });
  }
}

export const fixtureRegistry = new FixtureRegistry();

export async function allocateFreePort(): Promise<number> {
  return new Promise((resolvePort, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      if (!addr || typeof addr === "string") {
        srv.close(() => reject(new Error("failed to allocate loopback port")));
        return;
      }
      const { port } = addr;
      srv.close((err) => {
        if (err) reject(err);
        else resolvePort(port);
      });
    });
  });
}

function ensureTmuxConfForGoEmbed(): void {
  const src = join(REPO_ROOT, "configs", "tmux", "default.conf");
  const dst = join(BACKEND_DIR, "build", "tmux.conf");
  if (!existsSync(dst)) {
    mkdirSync(join(BACKEND_DIR, "build"), { recursive: true });
    copyFileSync(src, dst);
  }
}

export function buildBackendBinary(target: "gridd" | "grid", outDir: string): string {
  ensureTmuxConfForGoEmbed();
  mkdirSync(outDir, { recursive: true });
  const binPath = join(outDir, target);
  execFileSync("go", ["build", "-o", binPath, `./cmd/${target}`], {
    cwd: BACKEND_DIR,
    timeout: 90_000,
    stdio: "pipe",
  });
  return binPath;
}

export interface ElectronAppLike {
  close(): Promise<void>;
  process?(): ChildProcess | undefined;
}

/**
 * Close an ElectronApplication with a bounded graceful timeout, capturing its
 * PID and descendants before close and escalating SIGTERM -> SIGKILL if needed.
 */
export async function closeElectronApp(
  app: ElectronAppLike | null | undefined,
  timeoutMs = 8_000,
): Promise<void> {
  if (!app) return;
  const proc = app.process?.();
  const rootPid = proc?.pid;
  const tracked = new Set<number>();
  if (rootPid && rootPid > 1) {
    tracked.add(rootPid);
    for (const p of findOwnedProcesses({ fixtureId: "", trackedPids: [rootPid] })) {
      tracked.add(p.pid);
    }
  }

  let closedGracefully = false;
  try {
    await Promise.race([
      app.close().then(() => {
        closedGracefully = true;
      }),
      delay(timeoutMs),
    ]);
  } catch {
    // fall through to bounded termination of any remaining app PIDs
  }

  if (rootPid && rootPid > 1) {
    for (const p of findOwnedProcesses({ fixtureId: "", trackedPids: [rootPid] })) {
      tracked.add(p.pid);
    }
  }

  const stillAlive = [...tracked].filter((pid) => isPidAlive(pid));
  if (stillAlive.length > 0 || !closedGracefully) {
    await terminatePidsBounded(stillAlive, { graceMs: 1_500, killWaitMs: 1_500 });
  }
}

export class IsolatedGridDaemon implements ManagedFixture {
  readonly fixtureId: string;
  readonly label: string;
  readonly port: number;
  readonly origin: string;
  readonly rootDir: string;
  readonly stateDir: string;
  readonly configDir: string;
  readonly homeDir: string;
  readonly tmuxDir: string;
  readonly binaryPath: string;
  private proc: ChildProcess | null = null;
  private daemonPgid: number | null = null;
  private readonly extraArgs: string[];
  private readonly extraEnv: Record<string, string>;
  private readonly trackedPids = new Set<number>();
  private readonly externalPidFiles = new Set<string>();
  private readonly externalPidLedgers = new Set<string>();
  private disposed = false;
  private destroyPromise: Promise<TeardownReport> | null = null;
  private lastReport: TeardownReport | null = null;

  constructor(
    binaryPath: string,
    port: number,
    label: string,
    extraArgs: string[] = [],
    extraEnv: Record<string, string> = {},
  ) {
    this.binaryPath = binaryPath;
    this.port = port;
    this.label = label;
    this.fixtureId = `grid-daemon-${label.replace(/[^a-zA-Z0-9_-]/g, "_")}-${randomUUID().slice(0, 8)}`;
    this.origin = `http://127.0.0.1:${port}`;
    this.extraArgs = [...extraArgs];
    this.extraEnv = { ...extraEnv };
    this.rootDir = mkdtempSync(join(tmpdir(), `grid-isolated-${label}-`));
    this.stateDir = join(this.rootDir, "state");
    this.configDir = join(this.rootDir, "config");
    this.homeDir = join(this.rootDir, "home");
    this.tmuxDir = join(this.rootDir, "tmux");
    mkdirSync(this.stateDir, { recursive: true });
    mkdirSync(this.configDir, { recursive: true });
    mkdirSync(this.homeDir, { recursive: true });
    mkdirSync(this.tmuxDir, { recursive: true });
    // Prevent interactive first-run wizards (e.g. zsh-newuser-install) in isolated HOME.
    writeFileSync(join(this.homeDir, ".zshrc"), "PS1='$ '\n", "utf8");
    writeFileSync(join(this.homeDir, ".bashrc"), "PS1='$ '\n", "utf8");

    // Track ownership before any process starts or readiness wait begins.
    fixtureRegistry.register(this);
  }

  isDisposed(): boolean {
    return this.disposed;
  }

  /**
   * Returns the complete isolated environment for `gridd` (and supervised
   * `grid` CLI stubs launching `gridd` against this fixture's state).
   */
  fixtureEnv(): NodeJS.ProcessEnv {
    const env: NodeJS.ProcessEnv = {
      ...process.env,
      HOME: this.homeDir,
      XDG_STATE_HOME: this.stateDir,
      XDG_CONFIG_HOME: this.configDir,
      GRID_CONFIG_DIR: this.configDir,
      GRID_HOST: "127.0.0.1",
      GRID_PORT: String(this.port),
      GRID_CODE_SERVER_PORT: String(this.port + 100),
      TMUX_TMPDIR: this.tmuxDir,
      ...this.extraEnv,
      [FIXTURE_ID_ENV]: this.fixtureId,
    };
    delete env.TMUX;
    delete env.TMUX_PANE;
    return env;
  }

  registerExternalPidFile(pidFile: string): void {
    this.externalPidFiles.add(pidFile);
  }

  registerExternalPidLedger(ledgerFile: string): void {
    this.externalPidLedgers.add(ledgerFile);
  }

  trackPid(pid: number): void {
    if (Number.isInteger(pid) && pid > 1) {
      this.trackedPids.add(pid);
    }
  }

  ownershipSpec(): FixtureOwnershipSpec {
    const pids = new Set<number>(this.trackedPids);
    for (const pid of this.collectRecordedPids()) pids.add(pid);
    return {
      fixtureId: this.fixtureId,
      rootDirs: [this.rootDir],
      trackedPids: pids,
      ports: [this.port],
      tmuxDirs: [this.tmuxDir],
    };
  }

  inventory(): FixtureInventory {
    return collectFixtureInventory(this.ownershipSpec());
  }

  private collectServerPids(): number[] {
    const pids = new Set<number>();
    if (this.proc?.pid && this.proc.pid > 1) pids.add(this.proc.pid);
    const lockPid = readJsonPidFile(join(this.stateDir, "grid", "grid", "server.lock"));
    if (lockPid) pids.add(lockPid);
    for (const pf of this.externalPidFiles) {
      const pid = readSinglePidFile(pf);
      if (pid) pids.add(pid);
    }
    for (const lf of this.externalPidLedgers) {
      for (const pid of readPidLedgerFile(lf)) pids.add(pid);
    }
    return [...pids];
  }

  private collectMuxPids(): number[] {
    const pids = new Set<number>();
    const muxRoot = join(this.stateDir, "grid", "mux");
    const addDir = (dir: string) => {
      const p1 = readSinglePidFile(join(dir, "gmuxd.pid"));
      if (p1) pids.add(p1);
      const p2 = readJsonPidFile(join(dir, "gmuxd.meta.json"));
      if (p2) pids.add(p2);
    };
    addDir(muxRoot);
    try {
      for (const entry of readdirSync(muxRoot)) {
        addDir(join(muxRoot, entry));
      }
    } catch {
      // ignore missing mux dir
    }
    return [...pids];
  }

  private collectRecordedPids(): number[] {
    const pids = new Set<number>();
    for (const pid of this.collectServerPids()) pids.add(pid);
    for (const pid of this.collectMuxPids()) pids.add(pid);
    return [...pids];
  }

  async start(timeoutMs = 15_000): Promise<void> {
    if (this.disposed) {
      throw new Error(`IsolatedGridDaemon(${this.label}) has already been destroyed`);
    }
    if (this.proc && this.proc.exitCode === null) return;

    const child = spawn(this.binaryPath, this.extraArgs, {
      cwd: this.homeDir,
      env: this.fixtureEnv(),
      // Own process group so temporary stop() can cleanly signal gridd and
      // direct helpers (e.g. lsof, gig, hop) without disturbing gmuxd (which
      // runs in its own Setsid session).
      detached: true,
      stdio: ["ignore", "pipe", "pipe"],
    });
    this.proc = child;
    if (child.pid && child.pid > 1) {
      this.daemonPgid = child.pid;
      this.trackedPids.add(child.pid);
    }

    let stderrTail = "";
    let stdoutTail = "";
    const spawnState: { err: Error | null } = { err: null };
    child.on("error", (err) => {
      spawnState.err = err;
    });
    child.stderr?.on("data", (chunk: Buffer) => {
      stderrTail = (stderrTail + chunk.toString("utf8")).slice(-2000);
    });
    child.stdout?.on("data", (chunk: Buffer) => {
      stdoutTail = (stdoutTail + chunk.toString("utf8")).slice(-2000);
    });

    try {
      const deadline = Date.now() + timeoutMs;
      while (Date.now() < deadline) {
        if (spawnState.err) {
          throw new Error(`Failed to spawn isolated daemon (${this.label}): ${spawnState.err.message}`);
        }
        if (child.exitCode !== null || child.signalCode !== null) {
          throw new Error(
            `Isolated daemon exited early (code ${child.exitCode}, signal ${child.signalCode}): stdout=${stdoutTail} stderr=${stderrTail}`,
          );
        }
        try {
          const res = await fetch(`${this.origin}/api/health`, {
            signal: AbortSignal.timeout(1_000),
          });
          if (res.ok) {
            const data = (await res.json()) as { status?: string };
            if (data.status === "ok") return;
          }
        } catch {
          // retry until deadline
        }
        await delay(100);
      }
      throw new Error(
        `Timed out waiting for ${this.origin}/api/health: stdout=${stdoutTail} stderr=${stderrTail}`,
      );
    } catch (err) {
      // Partial setup failure: stop the spawned daemon before rethrowing so
      // readiness timeouts or early failures never leak gridd.
      await this.stop().catch(() => {});
      throw err;
    }
  }

  /**
   * Temporary stop (e.g., for testing gridd restart while preserving live
   * gmuxd terminals). Stops only `gridd` and its direct process group; never
   * stops `gmuxd`, never closes pages, and never deletes `rootDir`.
   */
  async stop(graceMs = 3_000): Promise<{
    terminatedPids: number[];
    escalatedKillPids: number[];
    survivingPids: number[];
  }> {
    const child = this.proc;
    const pgid = this.daemonPgid;
    this.proc = null;
    this.daemonPgid = null;

    const muxPids = new Set<number>(this.collectMuxPids());
    const serverPids = new Set<number>();
    if (child?.pid && child.pid > 1) serverPids.add(child.pid);
    for (const pid of this.collectServerPids()) {
      if (!muxPids.has(pid)) serverPids.add(pid);
    }

    const pgids: number[] = [];
    if (pgid && pgid > 1 && !muxPids.has(pgid)) pgids.push(pgid);
    // External supervised gridd processes are also spawned detached (PGID == PID).
    for (const pid of serverPids) {
      if (!muxPids.has(pid)) pgids.push(pid);
    }

    if (serverPids.size === 0 && (!child || child.exitCode !== null)) {
      return { terminatedPids: [], escalatedKillPids: [], survivingPids: [] };
    }

    const exitPromise =
      child && child.exitCode === null
        ? new Promise<void>((resolveExit) => {
            child.once("exit", () => resolveExit());
          })
        : Promise.resolve();

    const stopRes = await terminatePidsBounded(serverPids, {
      graceMs,
      killWaitMs: 1_500,
      signalProcessGroups: pgids,
    });

    await Promise.race([exitPromise, delay(250)]);
    return stopRes;
  }

  private authHeaders(): Record<string, string> {
    const headers: Record<string, string> = {
      "Content-Type": "application/json",
      "X-Grid-Api-Version": "2",
    };
    const token = this.extraEnv.GRID_API_TOKEN;
    if (token) {
      headers.Authorization = `Bearer ${token}`;
    }
    return headers;
  }

  async destroy(): Promise<TeardownReport> {
    if (this.destroyPromise) return this.destroyPromise;
    if (this.disposed && this.lastReport) return this.lastReport;

    this.destroyPromise = this.performDestroy();
    return this.destroyPromise;
  }

  dispose(): Promise<TeardownReport> {
    return this.destroy();
  }

  private async performDestroy(): Promise<TeardownReport> {
    const startedAt = Date.now();
    const terminatedSet = new Set<number>();
    const escalatedSet = new Set<number>();
    const killedTmuxServers: string[] = [];

    // 1. Best-effort close all Grid Pages via API (including auth token +
    //    confirm_active_work so live terminals shut down cleanly first).
    try {
      const headers = this.authHeaders();
      const wsRes = await fetch(`${this.origin}/api/grid/workspace`, {
        headers,
        signal: AbortSignal.timeout(1_500),
      });
      if (wsRes.ok) {
        const wsDoc = (await wsRes.json()) as {
          workspace?: { rev?: number; page_order?: string[] };
        };
        let rev = wsDoc.workspace?.rev ?? 1;
        for (const pageId of wsDoc.workspace?.page_order ?? []) {
          const delRes = await fetch(
            `${this.origin}/api/grid/pages/${encodeURIComponent(pageId)}/close`,
            {
              method: "POST",
              headers,
              body: JSON.stringify({ expected_rev: rev, confirm_active_work: true }),
              signal: AbortSignal.timeout(2_000),
            },
          ).catch(() => null);
          if (delRes?.ok) {
            try {
              const closed = (await delRes.json()) as { workspace?: { rev?: number } };
              rev = closed.workspace?.rev ?? rev + 1;
            } catch {
              rev += 1;
            }
          }
        }
      }
    } catch {
      // daemon may already be stopped or unreachable
    }

    // 2. Capture all currently live fixture-owned PIDs BEFORE terminating
    //    parents so reparented children remain tracked even if parents exit
    //    or scratch dirs were already deleted.
    for (const p of findOwnedProcesses(this.ownershipSpec())) {
      this.trackedPids.add(p.pid);
    }
    for (const pid of this.collectRecordedPids()) {
      this.trackedPids.add(pid);
    }

    // 3. Stop gridd (direct + supervised external PIDs) and wait for exit.
    const stopRes = await this.stop(2_500);
    for (const pid of stopRes.terminatedPids) terminatedSet.add(pid);
    for (const pid of stopRes.escalatedKillPids) escalatedSet.add(pid);

    // 4. Stop isolated gmuxd engine(s) and their process groups + children.
    const muxPids = this.collectMuxPids();
    if (muxPids.length > 0) {
      const muxDescendants = findOwnedProcesses({
        fixtureId: "",
        trackedPids: muxPids,
      });
      const muxTargetPids = new Set<number>(muxPids);
      for (const d of muxDescendants) {
        muxTargetPids.add(d.pid);
        this.trackedPids.add(d.pid);
      }
      const muxRes = await terminatePidsBounded(muxTargetPids, {
        graceMs: 2_000,
        killWaitMs: 1_500,
        signalProcessGroups: muxPids,
      });
      for (const pid of muxRes.terminatedPids) terminatedSet.add(pid);
      for (const pid of muxRes.escalatedKillPids) escalatedSet.add(pid);
    }

    // 5. Stop ALL isolated tmux servers rooted strictly inside this.tmuxDir.
    const tmuxRes = killIsolatedTmuxDir(this.tmuxDir, 3_000);
    for (const name of tmuxRes.killedServers) killedTmuxServers.push(name);
    for (const pid of tmuxRes.capturedPids) this.trackedPids.add(pid);

    // 6. Final bounded sweep of ANY remaining fixture-owned processes
    //    (including reparented shells, tmux servers, gig/hop/lsof helpers,
    //    even if rootDir was already removed externally).
    for (let pass = 0; pass < 2; pass++) {
      const owned = findOwnedProcesses(this.ownershipSpec());
      if (owned.length === 0) break;
      const targetPids = new Set<number>(owned.map((p) => p.pid));
      const pgids = new Set<number>();
      for (const p of owned) {
        this.trackedPids.add(p.pid);
        if (p.pgid > 1 && p.pgid === p.pid) pgids.add(p.pgid);
      }
      const res = await terminatePidsBounded(targetPids, {
        graceMs: pass === 0 ? 1_500 : 500,
        killWaitMs: 1_000,
        signalProcessGroups: pgids,
      });
      for (const pid of res.terminatedPids) terminatedSet.add(pid);
      for (const pid of res.escalatedKillPids) escalatedSet.add(pid);
    }

    // 7. Remove scratch directory ONLY after owned processes have exited.
    let preRemoveInventory = this.inventory();
    let rootDirRemoved = false;
    if (preRemoveInventory.processes.length === 0) {
      try {
        rmSync(this.rootDir, { recursive: true, force: true });
        rootDirRemoved = !existsSync(this.rootDir);
      } catch {
        rootDirRemoved = !existsSync(this.rootDir);
      }
    }

    const survivors = this.inventory();
    const clean =
      survivors.processes.length === 0 &&
      survivors.listeners.length === 0 &&
      survivors.sockets.length === 0;

    if (!clean) {
      console.error(
        `[fixture-teardown] survivors remain after bounded cleanup of IsolatedGridDaemon(${this.label}, fixtureId=${this.fixtureId}):`,
        JSON.stringify(survivors),
      );
    }

    this.disposed = true;
    fixtureRegistry.unregister(this);

    const report: TeardownReport = {
      fixtureId: this.fixtureId,
      label: this.label,
      rootDir: this.rootDir,
      elapsedMs: Date.now() - startedAt,
      terminatedPids: [...terminatedSet].sort((a, b) => a - b),
      escalatedKillPids: [...escalatedSet].sort((a, b) => a - b),
      killedTmuxServers,
      survivors,
      rootDirRemoved,
      clean,
    };
    this.lastReport = report;
    return report;
  }

  disposeSync(): void {
    if (this.disposed) return;
    this.disposed = true;
    fixtureRegistry.unregister(this);

    const tmuxRes = killIsolatedTmuxDir(this.tmuxDir, 1_000);
    for (const pid of tmuxRes.capturedPids) this.trackedPids.add(pid);

    const owned = findOwnedProcesses(this.ownershipSpec());
    const targetPids = new Set<number>(this.trackedPids);
    for (const pid of this.collectRecordedPids()) targetPids.add(pid);
    const pgids = new Set<number>();
    if (this.daemonPgid && this.daemonPgid > 1) pgids.add(this.daemonPgid);
    for (const pid of this.collectMuxPids()) pgids.add(pid);
    for (const p of owned) {
      targetPids.add(p.pid);
      if (p.pgid > 1 && p.pgid === p.pid) pgids.add(p.pgid);
    }

    terminatePidsBoundedSync(targetPids, {
      graceMs: 600,
      killWaitMs: 400,
      signalProcessGroups: pgids,
    });

    const remaining = findOwnedProcesses(this.ownershipSpec());
    if (remaining.length === 0) {
      try {
        rmSync(this.rootDir, { recursive: true, force: true });
      } catch {
        // ignore
      }
    }
  }
}

export interface SupervisedGriddStubHandle {
  readonly binDir: string;
  readonly gridPath: string;
  readonly pidFile: string;
  readonly pidLedgerFile: string;
  readonly regFile: string;
  readonly callsFile: string;
}

/**
 * Create an isolated stub `grid` CLI for testing local supervised `gridd`
 * controls (`grid daemon supervise status|diagnose|on --now|start|restart`).
 *
 * Every spawned `gridd` receives `daemon.fixtureEnv()` (including
 * `GRID_TEST_FIXTURE_ID`), records its PID to both `gridd.pid` and the
 * append-only `gridd.pids` ledger, and registers both with `daemon` so final
 * `daemon.destroy()` stops and waits for all supervised `gridd` processes.
 */
export function createSupervisedGriddStub(
  daemon: IsolatedGridDaemon,
  stubBinDir: string,
  opts: {
    initialRegistered?: boolean;
    stoppedClassification?: string;
    stoppedSummary?: string;
    recoveryHint?: string;
    includeEngineBlock?: boolean;
  } = {},
): SupervisedGriddStubHandle {
  mkdirSync(stubBinDir, { recursive: true });
  const pidFile = join(stubBinDir, "gridd.pid");
  const pidLedgerFile = join(stubBinDir, "gridd.pids");
  const regFile = join(stubBinDir, "registered");
  const callsFile = join(stubBinDir, "calls.log");
  const gridPath = join(stubBinDir, "grid");

  if (opts.initialRegistered) {
    writeFileSync(regFile, "1", "utf8");
  }

  daemon.registerExternalPidFile(pidFile);
  daemon.registerExternalPidLedger(pidLedgerFile);

  const daemonEnv = daemon.fixtureEnv();
  const envOverrides: Record<string, string> = {};
  for (const key of [
    "HOME",
    "XDG_STATE_HOME",
    "XDG_CONFIG_HOME",
    "GRID_CONFIG_DIR",
    "GRID_HOST",
    "GRID_PORT",
    "GRID_CODE_SERVER_PORT",
    "TMUX_TMPDIR",
    FIXTURE_ID_ENV,
  ]) {
    if (daemonEnv[key] !== undefined) envOverrides[key] = daemonEnv[key]!;
  }

  const stoppedClassification = opts.stoppedClassification ?? "idle";
  const stoppedSummary = opts.stoppedSummary ?? "gridd is stopped";
  const recoveryHint = opts.recoveryHint;
  const includeEngineBlock = opts.includeEngineBlock ?? false;

  writeFileSync(
    gridPath,
    `#!/usr/bin/env node
const { spawn } = require("node:child_process");
const fs = require("node:fs");
const args = process.argv.slice(2);
fs.appendFileSync(${JSON.stringify(callsFile)}, JSON.stringify(args) + "\\n");
const port = ${daemon.port};
const pidFile = ${JSON.stringify(pidFile)};
const pidLedgerFile = ${JSON.stringify(pidLedgerFile)};
const regFile = ${JSON.stringify(regFile)};
const envOverrides = ${JSON.stringify(envOverrides)};
function isRegistered() { return fs.existsSync(regFile); }
function readPid() {
  try {
    const pid = Number(fs.readFileSync(pidFile, "utf8").trim());
    return Number.isInteger(pid) && pid > 1 ? pid : null;
  } catch { return null; }
}
function isRunning() {
  const pid = readPid();
  if (!pid) return false;
  try { process.kill(pid, 0); return true; } catch { return false; }
}
function startGridd() {
  const env = { ...process.env, ...envOverrides };
  delete env.TMUX;
  delete env.TMUX_PANE;
  const child = spawn(${JSON.stringify(daemon.binaryPath)}, [], {
    cwd: envOverrides.HOME,
    detached: true,
    stdio: "ignore",
    env,
  });
  fs.writeFileSync(pidFile, String(child.pid));
  fs.appendFileSync(pidLedgerFile, String(child.pid) + "\\n");
  child.unref();
}
function stopGriddSync() {
  const pid = readPid();
  if (!pid) return;
  try { process.kill(-pid, "SIGTERM"); } catch {}
  try { process.kill(pid, "SIGTERM"); } catch {}
  const deadline = Date.now() + 5000;
  while (Date.now() < deadline) {
    try { process.kill(pid, 0); } catch { return; }
    Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 50);
  }
  try { process.kill(-pid, "SIGKILL"); } catch {}
  try { process.kill(pid, "SIGKILL"); } catch {}
  const killDeadline = Date.now() + 1500;
  while (Date.now() < killDeadline) {
    try { process.kill(pid, 0); } catch { return; }
    Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 25);
  }
}
if (args[0] === "--version") { console.log("grid version v0.2.0"); process.exit(0); }
if (args[0] === "url") { console.log("http://127.0.0.1:" + port); process.exit(0); }
if (args[0] === "daemon" && args[1] === "supervise") {
  const sub = args[2];
  if (sub === "status" || sub === "diagnose") {
    const up = isRunning();
    const reg = isRegistered();
    const payload = {
      ok: true,
      result: {
        classification: up ? "healthy" : ${JSON.stringify(stoppedClassification)},
        summary: up ? "gridd is healthy" : ${JSON.stringify(stoppedSummary)},
        ${recoveryHint ? `recovery_hint: ${JSON.stringify(recoveryHint)},` : ""}
        server: {
          running: up,
          http_healthy: up,
          host: "127.0.0.1",
          port,
          legacy_tmux_running: false,
          supervisor_supported: true,
          supervisor: { registered: reg, enabled: reg, active: up ? "running" : "stopped", pid: 0, stale: false }
        },
        ${includeEngineBlock ? `engine: { status: "running", reachable: true }` : `engines: []`}
      }
    };
    console.log(JSON.stringify(payload));
    process.exit(0);
  }
  if (sub === "on" && args.includes("--now")) {
    fs.writeFileSync(regFile, "1");
    if (!isRunning()) startGridd();
    console.log(JSON.stringify({ ok: true, result: { name: "gridd.service", changed: true, started: true } }));
    process.exit(0);
  }
  if (sub === "start") {
    if (!isRunning()) startGridd();
    console.log(JSON.stringify({ ok: true, result: { action: "start" } }));
    process.exit(0);
  }
  if (sub === "stop") {
    stopGriddSync();
    console.log(JSON.stringify({ ok: true, result: { action: "stop" } }));
    process.exit(0);
  }
  if (sub === "restart") {
    stopGriddSync();
    startGridd();
    console.log(JSON.stringify({ ok: true, result: { action: "restart" } }));
    process.exit(0);
  }
}
process.exit(1);
`,
    { encoding: "utf8", mode: 0o755 },
  );
  chmodSync(gridPath, 0o755);

  return {
    binDir: stubBinDir,
    gridPath,
    pidFile,
    pidLedgerFile,
    regFile,
    callsFile,
  };
}

export interface IsolatedSshFixture {
  readonly fixtureId: string;
  readonly target: string;
  readonly sshPort: number;
  readonly binDir: string;
  readonly sshDir: string;
  inventory(): FixtureInventory;
  close(): Promise<TeardownReport>;
}

/**
 * Start an isolated OpenSSH `sshd` on loopback with ephemeral host/user keys
 * and a `~/.ssh/config` alias inside `homeDir` (never touching the user's
 * `~/.ssh`). Falls back to a Node TCP forwarder `ssh` shim in `binDir` if
 * `/usr/sbin/sshd` is unavailable.
 *
 * Tracks ownership of `sshd`, forked `sshd` session children, and spawned
 * `ssh` client processes BEFORE waiting for readiness, cleans up on partial
 * setup failure, and waits for bounded exit in `close()`.
 */
export async function setupIsolatedSshFixture(
  homeDir: string,
  opts: { readyTimeoutMs?: number; sshdBinaryOverride?: string | null } = {},
): Promise<IsolatedSshFixture> {
  const fixtureId = `grid-ssh-${randomUUID().slice(0, 8)}`;
  const sshDir = join(homeDir, ".ssh");
  const binDir = join(homeDir, "ssh-bin");
  const clientPidLedger = join(sshDir, "ssh-clients.pids");
  const pidFile = join(sshDir, "sshd.pid");
  mkdirSync(sshDir, { recursive: true, mode: 0o700 });
  mkdirSync(binDir, { recursive: true });

  const trackedPids = new Set<number>();
  let sshdProc: ChildProcess | null = null;
  let sshPort = 22;
  let disposed = false;
  let closePromise: Promise<TeardownReport> | null = null;

  const ownershipSpec = (): FixtureOwnershipSpec => {
    const pids = new Set<number>(trackedPids);
    const mainPid = readSinglePidFile(pidFile);
    if (mainPid) pids.add(mainPid);
    for (const pid of readPidLedgerFile(clientPidLedger)) pids.add(pid);
    return {
      fixtureId,
      rootDirs: [sshDir, binDir],
      trackedPids: pids,
      ports: sshdProc ? [sshPort] : [],
    };
  };

  const performClose = async (): Promise<TeardownReport> => {
    const startedAt = Date.now();
    const terminatedSet = new Set<number>();
    const escalatedSet = new Set<number>();

    for (const p of findOwnedProcesses(ownershipSpec())) {
      trackedPids.add(p.pid);
    }
    const mainPid = readSinglePidFile(pidFile);
    if (mainPid) trackedPids.add(mainPid);
    for (const pid of readPidLedgerFile(clientPidLedger)) trackedPids.add(pid);

    for (let pass = 0; pass < 2; pass++) {
      const owned = findOwnedProcesses(ownershipSpec());
      const targets = new Set<number>(trackedPids);
      const pgids = new Set<number>();
      if (sshdProc?.pid && sshdProc.pid > 1) {
        targets.add(sshdProc.pid);
        pgids.add(sshdProc.pid);
      }
      for (const p of owned) {
        targets.add(p.pid);
        trackedPids.add(p.pid);
        if (p.pgid > 1 && p.pgid === p.pid) pgids.add(p.pgid);
      }
      const liveTargets = [...targets].filter((pid) => isPidAlive(pid));
      if (liveTargets.length === 0) break;

      const res = await terminatePidsBounded(liveTargets, {
        graceMs: pass === 0 ? 2_000 : 500,
        killWaitMs: 1_500,
        signalProcessGroups: pgids,
      });
      for (const pid of res.terminatedPids) terminatedSet.add(pid);
      for (const pid of res.escalatedKillPids) escalatedSet.add(pid);
    }

    const survivors = collectFixtureInventory(ownershipSpec());
    const clean =
      survivors.processes.length === 0 &&
      survivors.listeners.length === 0 &&
      survivors.sockets.length === 0;

    if (!clean) {
      console.error(
        `[fixture-teardown] survivors remain after closing IsolatedSshFixture(${fixtureId}):`,
        JSON.stringify(survivors),
      );
    }

    disposed = true;
    fixtureRegistry.unregister(managed);

    return {
      fixtureId,
      label: "ssh",
      rootDir: sshDir,
      elapsedMs: Date.now() - startedAt,
      terminatedPids: [...terminatedSet].sort((a, b) => a - b),
      escalatedKillPids: [...escalatedSet].sort((a, b) => a - b),
      killedTmuxServers: [],
      survivors,
      rootDirRemoved: false,
      clean,
    };
  };

  const close = (): Promise<TeardownReport> => {
    if (closePromise) return closePromise;
    closePromise = performClose();
    return closePromise;
  };

  const managed: ManagedFixture = {
    fixtureId,
    label: "ssh",
    isDisposed: () => disposed,
    dispose: close,
    disposeSync: () => {
      if (disposed) return;
      disposed = true;
      fixtureRegistry.unregister(managed);
      const targets = new Set<number>(trackedPids);
      const mainPid = readSinglePidFile(pidFile);
      if (mainPid) targets.add(mainPid);
      for (const pid of readPidLedgerFile(clientPidLedger)) targets.add(pid);
      const pgids = new Set<number>();
      if (sshdProc?.pid && sshdProc.pid > 1) pgids.add(sshdProc.pid);
      for (const p of findOwnedProcesses(ownershipSpec())) {
        targets.add(p.pid);
        if (p.pgid > 1 && p.pgid === p.pid) pgids.add(p.pgid);
      }
      terminatePidsBoundedSync(targets, {
        graceMs: 600,
        killWaitMs: 400,
        signalProcessGroups: pgids,
      });
    },
  };

  // Register ownership BEFORE spawning sshd or waiting for readiness.
  fixtureRegistry.register(managed);

  const sshdBin =
    opts.sshdBinaryOverride !== undefined
      ? opts.sshdBinaryOverride
      : existsSync("/usr/sbin/sshd")
        ? "/usr/sbin/sshd"
        : null;

  try {
    if (sshdBin) {
      sshPort = await allocateFreePort();
      const hostKey = join(sshDir, "host_ed25519");
      const userKey = join(sshDir, "id_ed25519");
      const authKeys = join(sshDir, "authorized_keys");
      const knownHosts = join(sshDir, "known_hosts");
      const sshdCfg = join(sshDir, "sshd_config");

      execFileSync("ssh-keygen", ["-t", "ed25519", "-N", "", "-f", hostKey, "-q"], { stdio: "pipe" });
      execFileSync("ssh-keygen", ["-t", "ed25519", "-N", "", "-f", userKey, "-q"], { stdio: "pipe" });
      copyFileSync(`${userKey}.pub`, authKeys);
      chmodSync(authKeys, 0o600);
      const hostPub = readFileSync(`${hostKey}.pub`, "utf8").trim();
      writeFileSync(knownHosts, `[127.0.0.1]:${sshPort} ${hostPub}\n`, {
        encoding: "utf8",
        mode: 0o600,
      });

      writeFileSync(
        sshdCfg,
        [
          `Port ${sshPort}`,
          "ListenAddress 127.0.0.1",
          `HostKey ${hostKey}`,
          `AuthorizedKeysFile ${authKeys}`,
          "StrictModes no",
          "UsePAM no",
          "PasswordAuthentication no",
          "PubkeyAuthentication yes",
          "AllowTcpForwarding yes",
          "Subsystem sftp internal-sftp",
          `PidFile ${pidFile}`,
          "",
        ].join("\n"),
        "utf8",
      );

      const user = userInfo().username;
      writeFileSync(
        join(sshDir, "config"),
        [
          "Host isolated-vm",
          "  HostName 127.0.0.1",
          `  Port ${sshPort}`,
          `  User ${user}`,
          `  IdentityFile ${userKey}`,
          `  UserKnownHostsFile ${knownHosts}`,
          "  StrictHostKeyChecking yes",
          "",
        ].join("\n"),
        { encoding: "utf8", mode: 0o600 },
      );

      const proc = spawn(sshdBin, ["-f", sshdCfg, "-e", "-D"], {
        detached: true,
        env: { ...process.env, [FIXTURE_ID_ENV]: fixtureId },
        stdio: ["ignore", "pipe", "pipe"],
      });
      sshdProc = proc;
      if (proc.pid && proc.pid > 1) trackedPids.add(proc.pid);

      let stderrTail = "";
      const spawnState: { err: Error | null } = { err: null };
      proc.on("error", (err) => {
        spawnState.err = err;
      });
      proc.stderr?.on("data", (chunk: Buffer) => {
        stderrTail = (stderrTail + chunk.toString("utf8")).slice(-2000);
      });

      const sshWrapper = join(binDir, "ssh");
      writeFileSync(
        sshWrapper,
        [
          "#!/bin/sh",
          `export ${FIXTURE_ID_ENV}=${JSON.stringify(fixtureId)}`,
          `echo "$$" >> ${JSON.stringify(clientPidLedger)}`,
          `exec /usr/bin/ssh -F ${JSON.stringify(join(sshDir, "config"))} "$@"`,
          "",
        ].join("\n"),
        { encoding: "utf8", mode: 0o755 },
      );
      chmodSync(sshWrapper, 0o755);

      const deadline = Date.now() + (opts.readyTimeoutMs ?? 8_000);
      let ready = false;
      while (Date.now() < deadline) {
        if (spawnState.err) {
          throw new Error(`Failed to spawn isolated sshd: ${spawnState.err.message}`);
        }
        if (proc.exitCode !== null || proc.signalCode !== null) {
          throw new Error(
            `Isolated sshd exited early (code ${proc.exitCode}, signal ${proc.signalCode}): ${stderrTail}`,
          );
        }
        const ok = await new Promise<boolean>((resolveProbe) => {
          const s = net.createConnection({ host: "127.0.0.1", port: sshPort });
          s.once("connect", () => {
            s.destroy();
            resolveProbe(true);
          });
          s.once("error", () => resolveProbe(false));
        });
        if (ok) {
          ready = true;
          break;
        }
        await delay(80);
      }
      if (!ready) {
        throw new Error(`Timed out waiting for isolated sshd on 127.0.0.1:${sshPort}: ${stderrTail}`);
      }

      return {
        fixtureId,
        target: "isolated-vm",
        sshPort,
        binDir,
        sshDir,
        inventory: () => collectFixtureInventory(ownershipSpec()),
        close,
      };
    }

    // Fallback TCP forwarder shim when /usr/sbin/sshd is absent.
    const sshShim = join(binDir, "ssh");
    writeFileSync(
      sshShim,
      `#!/usr/bin/env node
const fs = require("node:fs");
const net = require("node:net");
process.env[${JSON.stringify(FIXTURE_ID_ENV)}] = ${JSON.stringify(fixtureId)};
try { fs.appendFileSync(${JSON.stringify(clientPidLedger)}, String(process.pid) + "\\n"); } catch {}
const args = process.argv.slice(2);
const lIdx = args.indexOf("-L");
if (lIdx < 0 || !args[lIdx + 1]) process.exit(2);
const parts = args[lIdx + 1].split(":");
const localPort = Number(parts[1]);
const remotePort = Number(parts[3]);
const server = net.createServer((client) => {
  const upstream = net.createConnection({ host: "127.0.0.1", port: remotePort });
  client.pipe(upstream);
  upstream.pipe(client);
  client.on("error", () => upstream.destroy());
  upstream.on("error", () => client.destroy());
});
server.listen(localPort, "127.0.0.1");
process.on("SIGTERM", () => server.close(() => process.exit(0)));
`,
      { encoding: "utf8", mode: 0o755 },
    );
    chmodSync(sshShim, 0o755);

    return {
      fixtureId,
      target: "isolated-vm",
      sshPort: 22,
      binDir,
      sshDir,
      inventory: () => collectFixtureInventory(ownershipSpec()),
      close,
    };
  } catch (err) {
    // Partial setup failure: stop sshd/helpers before rethrowing.
    await close().catch(() => {});
    throw err;
  }
}

/**
 * Structured LIFO teardown scope for specs and demos: closes Electron apps
 * first, then runs cleanups, destroys daemons, and finally removes temp dirs.
 * Every step runs even if an earlier cleanup throws.
 */
export class FixtureScope {
  private readonly apps: ElectronAppLike[] = [];
  private readonly cleanups: Array<() => Promise<unknown> | unknown> = [];
  private readonly daemons: IsolatedGridDaemon[] = [];
  private readonly tempDirs: string[] = [];

  trackApp<T extends ElectronAppLike>(app: T): T {
    this.apps.push(app);
    return app;
  }

  untrackApp(app: ElectronAppLike): void {
    const idx = this.apps.indexOf(app);
    if (idx !== -1) this.apps.splice(idx, 1);
  }

  trackDaemon(daemon: IsolatedGridDaemon): IsolatedGridDaemon {
    this.daemons.push(daemon);
    return daemon;
  }

  trackCleanup(fn: () => Promise<unknown> | unknown): void {
    this.cleanups.push(fn);
  }

  newTempDir(prefix: string): string {
    const dir = mkdtempSync(join(tmpdir(), prefix));
    this.tempDirs.push(dir);
    return dir;
  }

  async disposeAll(): Promise<TeardownReport[]> {
    const reports: TeardownReport[] = [];
    while (this.apps.length > 0) {
      const app = this.apps.pop();
      await closeElectronApp(app).catch(() => {});
    }
    while (this.cleanups.length > 0) {
      const fn = this.cleanups.pop();
      try {
        const res = await fn?.();
        if (res && typeof res === "object" && "clean" in res && "survivors" in res) {
          reports.push(res as TeardownReport);
        }
      } catch {
        // continue running remaining cleanups
      }
    }
    while (this.daemons.length > 0) {
      const daemon = this.daemons.pop();
      if (daemon) {
        try {
          reports.push(await daemon.destroy());
        } catch {
          // continue
        }
      }
    }
    while (this.tempDirs.length > 0) {
      const dir = this.tempDirs.pop();
      if (dir) {
        try {
          rmSync(dir, { recursive: true, force: true });
        } catch {
          // ignore
        }
      }
    }
    return reports;
  }
}
