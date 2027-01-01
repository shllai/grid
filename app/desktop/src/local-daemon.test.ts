/**
 * node:test suite for the local-daemon pure logic (run via `pnpm run test`
 * after compile — the `hosts.test.ts` convention). Compiled output is
 * excluded from packaging via the electron-builder `files` pattern.
 */
import assert from "node:assert/strict";
import test from "node:test";
import {
  augmentPath,
  createAutoStartSessionState,
  daemonActionArgs,
  daemonMenuModel,
  decideLocalAttachAction,
  evaluateStartupAutoStart,
  hasLocalCliBinary,
  isDaemonAlreadyRunning,
  isExecTimeout,
  markExplicitLocalDaemonStop,
  parseDaemonStatusRunning,
  parseRkVersion,
  parseSessionCount,
  parseSuperviseDiagnose,
  parseSuperviseStatus,
  resolveRkBinary,
  rkCandidatePaths,
  rkInvocationErrorMessage,
  rkTimeoutMessage,
  shllBinDir,
  superviseActionArgs,
  superviseInstallNowArgs,
  unusableStoreError,
  waitForServerStart,
  type DaemonStatus,
  type SuperviseDiagnoseReport,
} from "./local-daemon";

const SHLL_BIN = "/Users/me/.local/share/shll/bin";

// ─── shllBinDir ─────────────────────────────────────────────────────────────

test("shllBinDir defaults to ~/.local/share/shll/bin on darwin and linux", () => {
  assert.equal(shllBinDir("darwin", {}, "/Users/me"), SHLL_BIN);
  assert.equal(shllBinDir("linux", {}, "/home/me"), "/home/me/.local/share/shll/bin");
});

test("shllBinDir follows shll's override order: SHLL_HOME, then XDG_DATA_HOME", () => {
  assert.equal(shllBinDir("linux", { XDG_DATA_HOME: "/data" }, "/home/me"), "/data/shll/bin");
  assert.equal(
    shllBinDir("linux", { SHLL_HOME: "/opt/shll/", XDG_DATA_HOME: "/data" }, "/home/me"),
    "/opt/shll/bin",
  );
});

test("shllBinDir ignores blank overrides", () => {
  assert.equal(shllBinDir("darwin", { SHLL_HOME: " ", XDG_DATA_HOME: "" }, "/Users/me"), SHLL_BIN);
});

test("shllBinDir is null where shll has no installs", () => {
  assert.equal(shllBinDir("win32", { SHLL_HOME: "C:\\shll" }, "C:\\Users\\me"), null);
  assert.equal(shllBinDir("sunos", {}, "/home/me"), null);
});

// ─── rkCandidatePaths ───────────────────────────────────────────────────────

test("darwin candidates are shll, then homebrew, then /usr/local", () => {
  assert.deepEqual(rkCandidatePaths("darwin", SHLL_BIN), [
    `${SHLL_BIN}/grid`,
    "/opt/homebrew/bin/grid",
    "/usr/local/bin/grid",
  ]);
});

test("linux candidates are shll, then linuxbrew, then /usr/local", () => {
  assert.deepEqual(rkCandidatePaths("linux", "/home/me/.local/share/shll/bin"), [
    "/home/me/.local/share/shll/bin/grid",
    "/home/linuxbrew/.linuxbrew/bin/grid",
    "/usr/local/bin/grid",
  ]);
});

test("win32 has no candidates (no rk daemon concept)", () => {
  assert.deepEqual(rkCandidatePaths("win32", null), []);
});

// ─── resolveRkBinary ────────────────────────────────────────────────────────

test("resolveRkBinary picks the first existing candidate", () => {
  const resolved = resolveRkBinary(
    ["/opt/homebrew/bin/grid", "/usr/local/bin/grid"],
    (path) => path === "/usr/local/bin/grid",
  );
  assert.equal(resolved, "/usr/local/bin/grid");
});

test("resolveRkBinary prefers the earlier candidate when both exist", () => {
  const resolved = resolveRkBinary(["/opt/homebrew/bin/grid", "/usr/local/bin/grid"], () => true);
  assert.equal(resolved, "/opt/homebrew/bin/grid");
});

test("resolveRkBinary falls back to a bare PATH lookup when no candidate exists", () => {
  const resolved = resolveRkBinary(["/opt/homebrew/bin/grid", "/usr/local/bin/grid"], () => false);
  assert.equal(resolved, "grid");
});

test("resolveRkBinary with no candidates (win32) is the bare PATH lookup", () => {
  assert.equal(resolveRkBinary([], () => true), "grid");
});

test("hasLocalCliBinary checks candidates and PATH without spawning", () => {
  assert.equal(
    hasLocalCliBinary(["/opt/homebrew/bin/grid"], "/usr/bin:/bin", ["grid"], (p) => p === "/opt/homebrew/bin/grid"),
    true,
  );
  assert.equal(
    hasLocalCliBinary(["/opt/homebrew/bin/grid"], "/usr/local/custom:/bin", ["grid"], (p) => p === "/usr/local/custom/grid"),
    true,
  );
  assert.equal(
    hasLocalCliBinary(["/opt/homebrew/bin/grid"], "/usr/bin:/bin", ["grid"], () => false),
    false,
  );
});

// ─── augmentPath ────────────────────────────────────────────────────────────

test("augmentPath appends both brew dirs to the darwin GUI PATH", () => {
  assert.equal(
    augmentPath("darwin", "/usr/bin:/bin:/usr/sbin:/sbin", null),
    "/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin",
  );
});

test("augmentPath appends only the missing dir (no duplicates)", () => {
  assert.equal(
    augmentPath("darwin", "/opt/homebrew/bin:/usr/bin:/bin", null),
    "/opt/homebrew/bin:/usr/bin:/bin:/usr/local/bin",
  );
});

test("augmentPath leaves a PATH that already has every brew dir unchanged", () => {
  const path = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin";
  assert.equal(augmentPath("darwin", path, null), path);
});

test("augmentPath with an undefined or empty PATH yields just the brew dirs", () => {
  assert.equal(augmentPath("darwin", undefined, null), "/opt/homebrew/bin:/usr/local/bin");
  assert.equal(augmentPath("darwin", "", null), "/opt/homebrew/bin:/usr/local/bin");
});

test("augmentPath does not double the separator when PATH ends with a colon", () => {
  assert.equal(
    augmentPath("darwin", "/usr/bin:", null),
    "/usr/bin:/opt/homebrew/bin:/usr/local/bin",
  );
});

test("augmentPath appends the linuxbrew prefix on linux", () => {
  assert.equal(
    augmentPath("linux", "/usr/bin:/bin", null),
    "/usr/bin:/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin",
  );
});

test("augmentPath passes win32 and unknown platforms through unchanged", () => {
  assert.equal(augmentPath("win32", "C:\\Windows\\system32", null), "C:\\Windows\\system32");
  assert.equal(augmentPath("sunos", "/usr/bin", null), "/usr/bin");
  assert.equal(augmentPath("win32", undefined, null), "");
});

test("augmentPath puts shll's bin dir first so its managed tmux wins", () => {
  assert.equal(
    augmentPath("darwin", "/usr/bin:/bin", SHLL_BIN),
    `${SHLL_BIN}:/usr/bin:/bin:/opt/homebrew/bin:/usr/local/bin`,
  );
  assert.equal(
    augmentPath("darwin", "/opt/homebrew/bin:/usr/local/bin:/usr/bin", SHLL_BIN),
    `${SHLL_BIN}:/opt/homebrew/bin:/usr/local/bin:/usr/bin`,
  );
});

test("augmentPath keeps the user's position for a shll dir already on PATH", () => {
  const path = `/opt/homebrew/bin:/usr/local/bin:${SHLL_BIN}:/usr/bin`;
  assert.equal(augmentPath("darwin", path, SHLL_BIN), path);
});

test("augmentPath with an empty PATH yields shll's dir then the brew dirs", () => {
  assert.equal(
    augmentPath("darwin", "", SHLL_BIN),
    `${SHLL_BIN}:/opt/homebrew/bin:/usr/local/bin`,
  );
});

// ─── parseRkVersion ─────────────────────────────────────────────────────────

test("parseRkVersion parses the real CLI output shape", () => {
  assert.equal(parseRkVersion("run-kit version v3.12.7\n"), "3.12.7");
});

test("parseRkVersion tolerates a bare version without the v prefix", () => {
  assert.equal(parseRkVersion("3.12.7"), "3.12.7");
});

test("parseRkVersion keeps pre-release suffixes", () => {
  assert.equal(parseRkVersion("run-kit version v0.0.0-dev"), "0.0.0-dev");
});

test("parseRkVersion returns null on unrecognizable output", () => {
  assert.equal(parseRkVersion("command not found"), null);
  assert.equal(parseRkVersion(""), null);
});

// ─── parseSessionCount ──────────────────────────────────────────────────────

test("parseSessionCount counts a sessions array", () => {
  assert.equal(parseSessionCount([{ name: "a" }, { name: "b" }]), 2);
  assert.equal(parseSessionCount([]), 0);
});

test("parseSessionCount returns null for non-array bodies", () => {
  assert.equal(parseSessionCount({ sessions: [] }), null);
  assert.equal(parseSessionCount("nope"), null);
  assert.equal(parseSessionCount(null), null);
});

// ─── daemon status + menu decisions ────────────────────────────────────────

test("parseDaemonStatusRunning reads full rk daemon status reports", () => {
  const running = `{
  "daemon": {
    "running": true,
    "socket": "grid-daemon",
    "session": "grid-daemon",
    "window": "serve",
    "target": "=grid-daemon:=serve",
    "pid": 4242
  },
  "port": {
    "host": "127.0.0.1",
    "port": 3000,
    "state": "held-by-daemon",
    "holder_pid": 4242,
    "holder_command": "grid"
  }
}
`;
  const stopped = `{
  "daemon": {
    "running": false
  },
  "port": {
    "host": "127.0.0.1",
    "port": 3000,
    "state": "free"
  }
}
`;
  assert.equal(parseDaemonStatusRunning(running), true);
  assert.equal(parseDaemonStatusRunning(stopped), false);
});

test("parseDaemonStatusRunning reads the envelope form from current rk", () => {
  const running = `{
  "ok": true,
  "result": {
    "daemon": { "running": true, "socket": "grid-daemon", "pid": 4242 },
    "port": { "host": "127.0.0.1", "port": 3000, "state": "held-by-daemon" }
  }
}
`;
  const stopped = `{
  "ok": true,
  "result": {
    "daemon": { "running": false },
    "port": { "host": "127.0.0.1", "port": 3000, "state": "free" }
  }
}
`;
  assert.equal(parseDaemonStatusRunning(running), true);
  assert.equal(parseDaemonStatusRunning(stopped), false);
});

test("parseDaemonStatusRunning still reads the bare form from an older rk", () => {
  assert.equal(parseDaemonStatusRunning('{"daemon":{"running":false}}'), false);
  assert.equal(parseDaemonStatusRunning('{"daemon":{"running":true}}'), true);
});

test("parseDaemonStatusRunning degrades to null on an ok:false envelope", () => {
  const failure = `{
  "ok": false,
  "error": { "code": "daemon_unreachable", "message": "socket gone" }
}
`;
  assert.equal(parseDaemonStatusRunning(failure), null);
});

test("parseDaemonStatusRunning tolerates malformed envelope payloads", () => {
  assert.equal(parseDaemonStatusRunning('{"ok":true}'), null);
  assert.equal(parseDaemonStatusRunning('{"ok":true,"result":{}}'), null);
  assert.equal(parseDaemonStatusRunning('{"ok":true,"result":{"daemon":{}}}'), null);
  assert.equal(parseDaemonStatusRunning('{"ok":true,"result":{"daemon":{"running":"yes"}}}'), null);
});

test("parseDaemonStatusRunning tolerates missing or malformed output", () => {
  assert.equal(parseDaemonStatusRunning('{"daemon":{}}'), null);
  assert.equal(parseDaemonStatusRunning('{"other":{"running":true}}'), null);
  assert.equal(parseDaemonStatusRunning("not json"), null);
  assert.equal(parseDaemonStatusRunning(""), null);
});

test("daemonMenuModel covers stopped, running, and wedged enablement", () => {
  assert.deepEqual(
    daemonMenuModel({ state: "stopped", version: "3.18.17", action: null }),
    {
      installed: true,
      statusLabel: "○ stopped · v3.18.17",
      start: { label: "Start", enabled: true },
      restart: { label: "Restart", enabled: true },
      restartFull: { label: "Restart Full", enabled: true },
      stop: { label: "Stop", enabled: false },
    },
  );
  assert.deepEqual(
    daemonMenuModel({ state: "running", version: null, action: null }),
    {
      installed: true,
      statusLabel: "● running",
      start: { label: "Start", enabled: false },
      restart: { label: "Restart", enabled: true },
      restartFull: { label: "Restart Full", enabled: true },
      stop: { label: "Stop", enabled: true },
    },
  );
  assert.deepEqual(
    daemonMenuModel({ state: "wedged", version: "3.18.17", action: null }),
    {
      installed: true,
      statusLabel: "◐ not responding · v3.18.17",
      start: { label: "Start", enabled: false },
      restart: { label: "Restart", enabled: true },
      restartFull: { label: "Restart Full", enabled: true },
      stop: { label: "Stop", enabled: true },
    },
  );
  assert.deepEqual(
    daemonMenuModel({ installed: false, state: "stopped", version: null, action: null }),
    {
      installed: false,
      statusLabel: "○ not installed (optional)",
      start: { label: "Start", enabled: false },
      restart: { label: "Restart", enabled: false },
      restartFull: { label: "Restart Full", enabled: false },
      stop: { label: "Stop", enabled: false },
    },
  );
});

test("parseSuperviseStatus, parseSuperviseDiagnose, and superviseActionArgs handle offline supervised gridd reports", () => {
  const diagnoseOut = JSON.stringify({
    ok: true,
    result: {
      classification: "server_down_engines_alive",
      summary: "gridd is down while 2 gmuxd workspace engine(s) remain running.",
      recovery_hint: "Run `grid daemon supervise start` to reconnect.",
      server: {
        running: false,
        http_healthy: false,
        host: "127.0.0.1",
        port: 6133,
        legacy_tmux_running: false,
        supervisor: {
          registered: true,
          enabled: true,
          active: "stopped",
          pid: 0,
          stale: false,
        },
      },
      engine: { status: "running", reachable: true },
    },
  });

  const st = parseSuperviseStatus(diagnoseOut);
  assert.deepEqual(st, {
    supervisorSupported: true,
    registered: true,
    enabled: true,
    active: "stopped",
    pid: 0,
    stale: false,
    classification: "server_down_engines_alive",
    serverRunning: false,
    httpHealthy: false,
    host: "127.0.0.1",
    port: 6133,
    legacyTmuxRunning: false,
  });

  const unregisteredSupported = parseSuperviseStatus(JSON.stringify({
    ok: true,
    result: {
      classification: "idle",
      server: {
        running: false,
        http_healthy: false,
        host: "127.0.0.1",
        port: 6133,
        legacy_tmux_running: false,
        supervisor_supported: true,
        supervisor: {
          registered: false,
          enabled: false,
          active: "stopped",
          stale: false,
        },
      },
      engine: { status: "stopped", reachable: false },
    },
  }));
  assert.equal(unregisteredSupported?.supervisorSupported, true);
  assert.equal(unregisteredSupported?.registered, false);
  assert.equal(unregisteredSupported?.legacyTmuxRunning, false);

  const unsupported = parseSuperviseStatus(JSON.stringify({
    ok: true,
    result: {
      classification: "idle",
      server: {
        running: false,
        http_healthy: false,
        host: "127.0.0.1",
        port: 6133,
        legacy_tmux_running: false,
        supervisor_supported: false,
      },
      engine: { status: "stopped", reachable: false },
    },
  }));
  assert.equal(unsupported?.supervisorSupported, false);
  assert.equal(unsupported?.registered, false);

  const diag = parseSuperviseDiagnose(diagnoseOut);
  assert.equal(diag?.classification, "server_down_engines_alive");
  assert.equal(diag?.enginesTotal, 1);
  assert.equal(diag?.enginesRunning, 1);
  assert.equal(diag?.supervisorRegistered, true);

  assert.deepEqual(superviseActionArgs("start"), ["daemon", "supervise", "start", "--json"]);
  assert.deepEqual(superviseActionArgs("restart-full"), ["daemon", "supervise", "restart", "--json"]);
  assert.deepEqual(superviseActionArgs("stop"), ["daemon", "supervise", "stop", "--json"]);
  assert.deepEqual(superviseInstallNowArgs(), ["daemon", "supervise", "on", "--now", "--json"]);

  const supervisedMenu = daemonMenuModel({
    state: "stopped",
    version: "0.2.0",
    action: null,
    mode: "supervised",
    classification: "server_down_engines_alive",
  });
  assert.equal(supervisedMenu.statusLabel, "○ stopped (terminals alive) · supervised · v0.2.0");
  assert.equal(supervisedMenu.start.enabled, true);
});

const STORE_SUMMARY = "Grid server cannot start: the saved workspace is from an older, incompatible Grid";
const STORE_HINT = "stop the server, move state.db to a backup folder, then start again";

function diagnosis(classification: string): SuperviseDiagnoseReport {
  const report = parseSuperviseDiagnose(JSON.stringify({
    ok: true,
    result: { classification, summary: STORE_SUMMARY, recovery_hint: STORE_HINT },
  }));
  assert.ok(report);
  return report;
}

/** Drives waitForServerStart on a fake clock that only `delay` advances. */
async function startWait(
  pings: boolean[],
  verdicts: (string | null)[],
): Promise<{ result: { ok: boolean; error?: string }; waitedMs: number }> {
  let clock = 0;
  let poll = 0;
  const at = <T>(values: T[], index: number): T | undefined => values[Math.min(index, values.length - 1)];
  const result = await waitForServerStart<{ ok: boolean; error?: string }>({
    ping: async () => ({ ok: at(pings, poll) === true }),
    diagnose: async () => {
      const verdict = at(verdicts, poll);
      return verdict ? diagnosis(verdict) : null;
    },
    delay: async (ms) => {
      clock += ms;
      poll += 1;
    },
    now: () => clock,
    pollMs: 1000,
    timeoutMs: 30_000,
    timeoutError: "timed out",
  });
  return { result, waitedMs: clock };
}

test("unusableStoreError carries the cause and recovery only for store verdicts", () => {
  for (const verdict of ["store_incompatible", "store_corrupt"]) {
    assert.equal(unusableStoreError(diagnosis(verdict)), `${STORE_SUMMARY}\n${STORE_HINT}`);
    assert.equal(
      daemonMenuModel({ state: "stopped", version: "0.2.0", action: null, classification: verdict }).statusLabel,
      "○ stopped (can't open saved workspace) · v0.2.0",
    );
  }
  assert.equal(unusableStoreError(diagnosis("idle")), null);
  assert.equal(unusableStoreError({}), null);
  assert.equal(unusableStoreError(null), null);
});

test("waitForServerStart fails with the store cause well before the timeout", async () => {
  const { result, waitedMs } = await startWait([false], ["store_incompatible"]);
  assert.deepEqual(result, { ok: false, error: `${STORE_SUMMARY}\n${STORE_HINT}` });
  assert.equal(waitedMs, 2000);
});

test("waitForServerStart paces polls without waiting for a slow diagnosis first", async () => {
  let finishDiagnosis = (): void => {};
  let pings = 0;
  const result = await waitForServerStart<{ ok: boolean; error?: string }>({
    ping: async () => ({ ok: ++pings === 2 }),
    diagnose: () => new Promise((resolve) => (finishDiagnosis = () => resolve(null))),
    delay: async () => finishDiagnosis(),
    now: () => 0,
    pollMs: 1000,
    timeoutMs: 30_000,
    timeoutError: "timed out",
  });
  assert.equal(result.ok, true);
});

test("waitForServerStart ignores a single store verdict during a first start", async () => {
  const { result } = await startWait([false, false, true], ["store_incompatible", "idle"]);
  assert.equal(result.ok, true);
});

test("waitForServerStart keeps the full timeout for older CLIs and other verdicts", async () => {
  for (const verdict of [null, "idle"]) {
    const { result, waitedMs } = await startWait([false], [verdict]);
    assert.deepEqual(result, { ok: false, error: "timed out" });
    assert.equal(waitedMs, 30_000);
  }
});

test("daemonMenuModel overlays each in-flight action and disables every item", () => {
  for (const [action, key, activeLabel] of [
    ["start", "start", "Starting…"],
    ["restart", "restart", "Restarting…"],
    ["restart-full", "restartFull", "Restarting (full)…"],
    ["stop", "stop", "Stopping…"],
  ] as const) {
    const model = daemonMenuModel({ state: "running", version: null, action });
    assert.equal(model[key].label, activeLabel);
    assert.equal(model.start.enabled, false);
    assert.equal(model.restart.enabled, false);
    assert.equal(model.restartFull.enabled, false);
    assert.equal(model.stop.enabled, false);
  }
});

// ─── isDaemonAlreadyRunning ─────────────────────────────────────────────────

test("the daemon already running error is already-started success", () => {
  assert.equal(isDaemonAlreadyRunning("Error: daemon already running"), true);
  assert.equal(isDaemonAlreadyRunning("daemon already running"), true);
});

test("other start failures are NOT classified as already running", () => {
  assert.equal(isDaemonAlreadyRunning("port 3000 already serving on :3000"), false);
  assert.equal(isDaemonAlreadyRunning("tmux: command not found"), false);
  assert.equal(isDaemonAlreadyRunning(""), false);
});

// ─── isExecTimeout / rkTimeoutMessage ───────────────────────────────────────

test("the timeout kill shape (SIGTERM + null code) is classified as a timeout", () => {
  // The verified execFile error shape when the `timeout` option fires:
  // message="Command failed: …", signal="SIGTERM", code=null, stderr=undefined.
  assert.equal(
    isExecTimeout({ message: "Command failed: /opt/homebrew/bin/grid daemon start", killed: true, signal: "SIGTERM", code: null }),
    true,
  );
});

test("non-timeout failures are NOT classified as timeouts", () => {
  // Normal non-zero exit: code set, no signal.
  assert.equal(isExecTimeout({ signal: null, code: 1 }), false);
  // Missing binary: string code, no signal.
  assert.equal(isExecTimeout({ signal: null, code: "ENOENT" }), false);
  // A different signal is not our timeout kill.
  assert.equal(isExecTimeout({ signal: "SIGKILL", code: null }), false);
  assert.equal(isExecTimeout(null), false);
  assert.equal(isExecTimeout("Command failed"), false);
});

test("rkTimeoutMessage names the xk args and the timeout, never the binary path", () => {
  const message = rkTimeoutMessage(["daemon", "start"], 30_000);
  assert.equal(message, "`grid daemon start` timed out after 30s");
  assert.ok(!message.includes("/"));
});

test("rk timeout and fallback errors hide restart implementation details", () => {
  const args = ["daemon", "restart", "--full"];
  const timeout = rkInvocationErrorMessage(
    {
      message: "Command failed: /opt/homebrew/bin/grid daemon restart --full",
      signal: "SIGTERM",
      code: null,
    },
    args,
    60_000,
    "/opt/homebrew/bin/grid",
  );
  const fallback = rkInvocationErrorMessage(
    {
      message: "Command failed: /opt/homebrew/bin/grid daemon restart --full",
      signal: null,
      code: 1,
    },
    args,
    60_000,
    "/opt/homebrew/bin/grid",
  );
  assert.equal(timeout, "`grid daemon restart` timed out after 60s");
  assert.equal(fallback, "`grid daemon restart` failed");
  for (const message of [timeout, fallback]) {
    assert.equal(message.includes("--full"), false);
    assert.equal(message.includes("/opt/homebrew"), false);
  }
});

test("rk stderr stays useful while private flags and the binary path are redacted", () => {
  const message = rkInvocationErrorMessage(
    {
      signal: null,
      code: 1,
      stderr: "Error: /opt/homebrew/bin/grid daemon restart --full failed",
    },
    ["daemon", "restart", "--full"],
    60_000,
    "/opt/homebrew/bin/grid",
  );
  assert.equal(message, "Error: grid daemon restart failed");
});

test("an unsupported private restart flag becomes actionable version-skew guidance", () => {
  const message = rkInvocationErrorMessage(
    { signal: null, code: 1, stderr: "Error: unknown flag: --full" },
    ["daemon", "restart", "--full"],
    60_000,
    "/opt/homebrew/bin/grid",
  );
  assert.equal(
    message,
    "`grid daemon restart` requires a newer Grid version; update Grid and try again",
  );
  assert.equal(message.includes("--full"), false);
});

test("private flag text embedded in another token falls back without leaking it", () => {
  const message = rkInvocationErrorMessage(
    { signal: null, code: 1, stderr: "restart mode --full-preview failed" },
    ["daemon", "restart", "--full"],
    60_000,
    "grid",
  );
  assert.equal(message, "`grid daemon restart` failed");
  assert.equal(message.includes("--full"), false);
});

// ─── daemonActionArgs ───────────────────────────────────────────────────────

const HELP_WITH_FLAG = `Start the run-kit daemon

Flags:
  -f, --force          SIGTERM a non-daemon port owner before starting
      --via-launchd    Start through a one-off launchd job (macOS only)
`;
const HELP_WITHOUT_FLAG = `Start the run-kit daemon

Flags:
  -f, --force            SIGTERM a non-daemon port owner before starting
      --if-not-running   Exit 0 when the daemon is already running
`;

test("darwin with an advertising rk appends --via-launchd to every lifecycle verb", () => {
  assert.deepEqual(daemonActionArgs("start", "darwin", HELP_WITH_FLAG), [
    "daemon",
    "start",
    "--via-launchd",
  ]);
  assert.deepEqual(daemonActionArgs("restart", "darwin", HELP_WITH_FLAG), [
    "daemon",
    "restart",
    "--via-launchd",
  ]);
  assert.deepEqual(daemonActionArgs("restart-full", "darwin", HELP_WITH_FLAG), [
    "daemon",
    "restart",
    "--full",
    "--via-launchd",
  ]);
});

test("an older rk whose help lacks the flag keeps today's args", () => {
  assert.deepEqual(daemonActionArgs("start", "darwin", HELP_WITHOUT_FLAG), ["daemon", "start"]);
  assert.deepEqual(daemonActionArgs("restart-full", "darwin", HELP_WITHOUT_FLAG), [
    "daemon",
    "restart",
    "--full",
  ]);
});

test("a failed or skipped help probe (null) keeps today's args", () => {
  assert.deepEqual(daemonActionArgs("start", "darwin", null), ["daemon", "start"]);
  assert.deepEqual(daemonActionArgs("restart", "darwin", null), ["daemon", "restart"]);
});

test("non-darwin platforms never get the flag, even when help advertises it", () => {
  for (const platform of ["linux", "win32"]) {
    assert.deepEqual(daemonActionArgs("start", platform, HELP_WITH_FLAG), ["daemon", "start"]);
    assert.deepEqual(daemonActionArgs("restart", platform, HELP_WITH_FLAG), ["daemon", "restart"]);
  }
});

test("a longer flag that merely contains the name is not an advertisement", () => {
  assert.deepEqual(daemonActionArgs("start", "darwin", "  --via-launchd-legacy  old\n"), [
    "daemon",
    "start",
  ]);
});

test("the launchd flag never appears in user-facing failure text", () => {
  const message = rkInvocationErrorMessage(
    { signal: "SIGTERM", code: null },
    ["daemon", "start", "--via-launchd"],
    30_000,
    "/opt/homebrew/bin/grid",
  );
  assert.equal(message.includes("--via-launchd"), false);
});

test("rkCandidatePaths and resolveRkBinary support grid binary names", () => {
  const candidates = rkCandidatePaths("darwin", SHLL_BIN, ["grid", "grid"]);
  assert.deepEqual(candidates, [
    `${SHLL_BIN}/grid`,
    `${SHLL_BIN}/grid`,
    "/opt/homebrew/bin/grid",
    "/opt/homebrew/bin/grid",
    "/usr/local/bin/grid",
    "/usr/local/bin/grid",
  ]);
  assert.equal(
    resolveRkBinary(candidates, (p) => p === `${SHLL_BIN}/grid`, "grid"),
    `${SHLL_BIN}/grid`,
  );
  assert.equal(resolveRkBinary(candidates, () => false, "grid"), "grid");
});

test("rkInvocationErrorMessage uses channel-specific CLI and product names when provided", () => {
  assert.equal(
    rkInvocationErrorMessage(
      { signal: "SIGTERM", code: null },
      ["daemon", "start"],
      30_000,
      "/usr/local/bin/grid",
      undefined,
      "grid",
      "Grid",
    ),
    "`grid daemon start` timed out after 30s",
  );
  assert.equal(
    rkInvocationErrorMessage(
      { stderr: "unknown flag: --full" },
      ["daemon", "restart", "--full"],
      60_000,
      "/usr/local/bin/grid",
      undefined,
      "grid",
      "Grid",
    ),
    "`grid daemon restart` requires a newer Grid version; update Grid and try again",
  );
  assert.equal(
    rkInvocationErrorMessage(
      { stderr: "/opt/homebrew/bin/grid: port busy" },
      ["daemon", "start"],
      30_000,
      "/opt/homebrew/bin/grid",
      undefined,
      "grid",
      "Grid",
    ),
    "grid: port busy",
  );
});

// ─── Startup auto-start & explicit stop suppression ─────────────────────────

const STOPPED_SUPERVISED_REGISTERED: DaemonStatus = {
  installed: true,
  mode: "supervised",
  supervisorRegistered: true,
  state: "stopped",
  version: "0.2.0",
  origin: "http://127.0.0.1:6133",
  classification: "idle",
  recoveryHint: "Run `grid daemon supervise start`",
};

const STOPPED_SUPERVISED_UNREGISTERED: DaemonStatus = {
  ...STOPPED_SUPERVISED_REGISTERED,
  supervisorRegistered: false,
};

test("evaluateStartupAutoStart starts stopped supervised gridd by default (registered and unregistered)", () => {
  const session = createAutoStartSessionState(1000);

  const registered = evaluateStartupAutoStart(session, STOPPED_SUPERVISED_REGISTERED, true, 1001);
  assert.equal(registered.shouldStart, true);
  if (registered.shouldStart) {
    assert.deepEqual(registered.args, ["daemon", "supervise", "start", "--json"]);
    assert.equal(registered.origin, "http://127.0.0.1:6133");
    assert.deepEqual(registered.lifecycle, {
      phase: "starting",
      autoStart: true,
      origin: "http://127.0.0.1:6133",
      version: "0.2.0",
      classification: "idle",
      timestamp: 1001,
    });
  }

  const unregistered = evaluateStartupAutoStart(session, STOPPED_SUPERVISED_UNREGISTERED, true, 1002);
  assert.equal(unregistered.shouldStart, true);
  if (unregistered.shouldStart) {
    assert.deepEqual(unregistered.args, ["daemon", "supervise", "on", "--now", "--json"]);
    assert.equal(unregistered.lifecycle.phase, "starting");
    assert.equal(unregistered.lifecycle.autoStart, true);
  }
});

test("evaluateStartupAutoStart respects opt-out (localDaemon.autoStart === false)", () => {
  const session = createAutoStartSessionState(1000);
  const decision = evaluateStartupAutoStart(session, STOPPED_SUPERVISED_REGISTERED, false, 1005);
  assert.equal(decision.shouldStart, false);
  if (!decision.shouldStart) {
    assert.equal(decision.reason, "disabled_by_pref");
    assert.equal(decision.lifecycle.phase, "stopped");
    assert.equal(decision.lifecycle.origin, "http://127.0.0.1:6133");
  }
});

test("evaluateStartupAutoStart skips not-installed, running, wedged, legacy, and unusable-store states", () => {
  const session = createAutoStartSessionState(1000);

  const notInstalled = evaluateStartupAutoStart(session, { installed: false, mode: "none" }, true, 1010);
  assert.equal(notInstalled.shouldStart, false);
  if (!notInstalled.shouldStart) {
    assert.equal(notInstalled.reason, "not_installed");
    assert.equal(notInstalled.lifecycle.phase, "not_installed");
  }

  const running = evaluateStartupAutoStart(
    session,
    {
      installed: true,
      mode: "supervised",
      state: "running",
      version: "0.2.0",
      origin: "http://127.0.0.1:6133",
      hostname: "macbook",
      sessions: 2,
      classification: "healthy",
    },
    true,
    1011,
  );
  assert.equal(running.shouldStart, false);
  if (!running.shouldStart) {
    assert.equal(running.reason, "already_running");
    assert.equal(running.lifecycle.phase, "running");
    assert.equal(running.lifecycle.hostname, "macbook");
  }

  const wedged = evaluateStartupAutoStart(
    session,
    {
      installed: true,
      mode: "supervised",
      state: "wedged",
      version: "0.2.0",
      origin: "http://127.0.0.1:6133",
      summary: "not responding",
      recoveryHint: "Restart local server",
    },
    true,
    1012,
  );
  assert.equal(wedged.shouldStart, false);
  if (!wedged.shouldStart) {
    assert.equal(wedged.reason, "wedged");
    assert.equal(wedged.lifecycle.phase, "wedged");
    assert.equal(wedged.lifecycle.recoveryHint, "Restart local server");
  }

  const legacy = evaluateStartupAutoStart(
    session,
    {
      installed: true,
      mode: "legacy",
      state: "stopped",
      version: "0.1.0",
      origin: "http://127.0.0.1:6133",
    },
    true,
    1013,
  );
  assert.equal(legacy.shouldStart, false);
  if (!legacy.shouldStart) {
    assert.equal(legacy.reason, "not_supervised");
    assert.equal(legacy.lifecycle.phase, "stopped");
  }

  const unusable = evaluateStartupAutoStart(
    session,
    {
      ...STOPPED_SUPERVISED_REGISTERED,
      classification: "store_incompatible",
      summary: "Saved workspace schema is too new",
      recoveryHint: "Upgrade Grid or move state.db",
    },
    true,
    1014,
  );
  assert.equal(unusable.shouldStart, false);
  if (!unusable.shouldStart) {
    assert.equal(unusable.reason, "unusable_store");
    assert.equal(unusable.lifecycle.phase, "failed");
    assert.equal(unusable.lifecycle.error, "Saved workspace schema is too new");
    assert.equal(unusable.lifecycle.recoveryHint, "Upgrade Grid or move state.db");
  }
});

test("explicit stop and launchAttempted suppress auto-start for the remainder of the app session", () => {
  const initial = createAutoStartSessionState(1000);

  // Once launchAttempted is true, subsequent checks do not re-trigger auto-start.
  const attempted = { ...initial, launchAttempted: true };
  const second = evaluateStartupAutoStart(attempted, STOPPED_SUPERVISED_REGISTERED, true, 2000);
  assert.equal(second.shouldStart, false);
  if (!second.shouldStart) {
    assert.equal(second.reason, "already_attempted");
  }

  // An explicit user Stop marks explicitlyStopped and suppresses any restart even with autoStart: true.
  const stopped = markExplicitLocalDaemonStop(initial, "http://127.0.0.1:6133", 3000);
  assert.equal(stopped.explicitlyStopped, true);
  assert.equal(stopped.launchAttempted, true);
  assert.equal(stopped.lifecycle.phase, "stopped");
  assert.equal(stopped.lifecycle.origin, "http://127.0.0.1:6133");

  const afterStop = evaluateStartupAutoStart(stopped, STOPPED_SUPERVISED_REGISTERED, true, 3001);
  assert.equal(afterStop.shouldStart, false);
  if (!afterStop.shouldStart) {
    assert.equal(afterStop.reason, "explicitly_stopped");
    assert.equal(afterStop.lifecycle.phase, "stopped");
  }
});

test("decideLocalAttachAction attaches offline windows, reconnects local windows, and keeps remote windows undisturbed", () => {
  const OFFLINE = "__offline__";
  const LOCAL_DURABLE = "host_111111111111";
  const LOCAL_LEGACY = "local:http://127.0.0.1:6133";
  const REMOTE = "host_999999999999";

  assert.equal(decideLocalAttachAction(null, LOCAL_DURABLE, [LOCAL_LEGACY], OFFLINE), "attach");
  assert.equal(decideLocalAttachAction(OFFLINE, LOCAL_DURABLE, [LOCAL_LEGACY], OFFLINE), "attach");
  assert.equal(decideLocalAttachAction(LOCAL_DURABLE, LOCAL_DURABLE, [LOCAL_LEGACY], OFFLINE), "reconnect");
  assert.equal(decideLocalAttachAction(LOCAL_LEGACY, LOCAL_DURABLE, [LOCAL_LEGACY], OFFLINE), "reconnect");
  assert.equal(decideLocalAttachAction(REMOTE, LOCAL_DURABLE, [LOCAL_LEGACY], OFFLINE), "keep");
});
