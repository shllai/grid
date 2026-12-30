// Run Playwright directly in its own process group, streaming stdout/stderr
// live, reaping orphaned grandchildren that keep pipes open after exit, and
// bounding post-summary exit hangs so test-e2e.sh reaches cleanup() promptly
// while preserving Playwright's exit code and flushed reports.
import { spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { constants } from "node:os";
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";

// Strip ANSI SGR codes when matching Playwright's terminal summary lines.
const ANSI_RE = /\x1b\[[0-9;]*m/g;
const SUMMARY_END_RE = /^\s*\d+\s+(?:passed|failed|interrupted|did not run)\s+\([^)]+\)\s*$/;
const FAILURE_LINE_RE = /^\s*\d+\s+(?:failed|interrupted)\b/;

export function runPlaywright(
  args,
  {
    cwd = process.cwd(),
    env = process.env,
    graceMs = Number(env.GRID_E2E_PW_EXIT_GRACE_MS ?? 15_000),
    pipeReapGraceMs = 500,
    killEscalationMs = 1_500,
    command,
    subcommand = "test",
  } = {},
) {
  const localBin = resolve(cwd, "node_modules/.bin/playwright");
  const bin = command ?? (existsSync(localBin) ? localBin : "pnpm");
  const binArgs =
    command !== undefined
      ? subcommand
        ? [subcommand, ...args]
        : [...args]
      : existsSync(localBin)
        ? ["test", ...args]
        : ["exec", "playwright", "test", ...args];

  return new Promise((resolveExit) => {
    const child = spawn(bin, binArgs, {
      cwd,
      env: {
        PWTEST_CHILD_PROCESS_TIMEOUT: "15000",
        ...env,
      },
      stdio: ["inherit", "pipe", "pipe"],
      detached: true,
    });

    let lineBuf = "";
    let sawSummary = false;
    let sawFailure = false;
    let watchdog;
    let killTimer;
    let pipeReapTimer;
    let exited = false;
    let finished = false;
    let timedOutCode;
    let exitStatus;

    function signalGroup(signal) {
      if (!child.pid) return false;
      try {
        return process.kill(-child.pid, signal);
      } catch (err) {
        if (err.code !== "ESRCH") throw err;
        return false;
      }
    }

    function armWatchdog() {
      if (!sawSummary || exited || timedOutCode !== undefined) return;
      clearTimeout(watchdog);
      watchdog = setTimeout(() => {
        if (exited || finished) return;
        timedOutCode = sawFailure ? 1 : 124;
        console.error(
          `[e2e harness] playwright hung ${graceMs}ms after reporting results — terminating process group`,
        );
        signalGroup("SIGTERM");
        killTimer = setTimeout(() => {
          signalGroup("SIGKILL");
          done(timedOutCode);
        }, killEscalationMs);
      }, graceMs);
    }

    function scanChunk(text) {
      lineBuf += text;
      const lines = lineBuf.split(/\r?\n/);
      lineBuf = lines.pop() ?? "";
      for (const raw of lines) {
        const clean = raw.replace(ANSI_RE, "");
        if (FAILURE_LINE_RE.test(clean)) sawFailure = true;
        if (SUMMARY_END_RE.test(clean)) sawSummary = true;
      }
      armWatchdog();
    }

    function done(code) {
      if (finished) return;
      finished = true;
      clearTimeout(watchdog);
      clearTimeout(killTimer);
      clearTimeout(pipeReapTimer);
      for (const [sig, handler] of handlers) process.off(sig, handler);
      resolveExit(code);
    }

    const handlers = ["SIGINT", "SIGTERM", "SIGHUP"].map((sig) => {
      const handler = () => {
        if (finished) return;
        timedOutCode = 128 + constants.signals[sig];
        clearTimeout(watchdog);
        clearTimeout(killTimer);
        clearTimeout(pipeReapTimer);
        signalGroup("SIGTERM");
        killTimer = setTimeout(() => {
          signalGroup("SIGKILL");
          done(timedOutCode);
        }, killEscalationMs);
      };
      process.on(sig, handler);
      return [sig, handler];
    });

    child.stdout.on("data", (chunk) => {
      process.stdout.write(chunk);
      scanChunk(chunk.toString("utf8"));
    });

    child.stderr.on("data", (chunk) => {
      process.stderr.write(chunk);
      armWatchdog();
    });

    child.once("error", (err) => {
      console.error(`[e2e harness] failed to launch playwright: ${err.message}`);
      done(127);
    });

    child.once("exit", (code, signal) => {
      exited = true;
      clearTimeout(watchdog);
      exitStatus =
        timedOutCode ?? (signal ? 128 + constants.signals[signal] : code < 0 ? 127 : code);
      // If a grandchild (Chromium/worker) inherited stdout/stderr pipes and
      // keeps them open past Playwright's own exit, reap the group promptly.
      if (signalGroup(0)) {
        pipeReapTimer = setTimeout(() => {
          if (signalGroup(0)) {
            signalGroup("SIGTERM");
            killTimer = setTimeout(() => {
              signalGroup("SIGKILL");
              done(exitStatus);
            }, killEscalationMs);
          } else {
            done(exitStatus);
          }
        }, pipeReapGraceMs);
      }
    });

    child.once("close", (code, signal) => {
      const status = exited
        ? exitStatus
        : (timedOutCode ?? (signal ? 128 + constants.signals[signal] : code < 0 ? 127 : code));
      done(status);
    });
  });
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  process.exitCode = await runPlaywright(process.argv.slice(2));
}
