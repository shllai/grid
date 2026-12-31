import { strict as assert } from "node:assert";
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { setTimeout as delay } from "node:timers/promises";
import { budget, runUnit, units } from "./run-check.mjs";
import { runPlaywright } from "./playwright-exec.mjs";
import {
  DEFAULT_WEIGHT_SEC,
  discoverSpecs,
  parseShardArg,
  partitionSpecs,
  verifyPartition,
} from "./e2e-shard.mjs";
import { reapGmuxdDir } from "../app/frontend/tests/e2e/global-teardown.ts";

test("the maximum includes cleanup and a caller can only shorten it", () => {
  assert.equal(budget(), 360_000);
  assert.equal(budget("60"), 60_000);
  for (const invalid of ["0", "-1", "361", "", "1m", "NaN"]) {
    assert.throws(() => budget(invalid), /GRID_CHECK_SECONDS/);
  }
});

test("default shards cover the entire range and explicit filters run once", () => {
  const command = ["--shards=2", "pnpm", "test", "--"];
  assert.deepEqual(units(command), [
    ["pnpm", "test", "--shard=1/2"],
    ["pnpm", "test", "--shard=2/2"],
  ]);
  for (const filter of [["--shard=4/8"], ["-g", "two words"]]) {
    assert.deepEqual(units([...command, ...filter]), [["pnpm", "test", ...filter]]);
  }
  assert.deepEqual(units(["bench", "--only", "echo"]), [["bench", "--only", "echo"]]);
});

test("preserve success, failures and missing executables", async () => {
  assert.equal(await runUnit(["true"], 2000), 0);
  assert.equal(await runUnit(["sh", "-c", "exit 17"], 2000), 17);
  assert.equal(await runUnit(["./no-such-executable"], 2000), 127);
});

test("a timeout signals the group, allows cleanup and still fails", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "check-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const marker = join(dir, "cleanup");
  const script = 'trap \'echo done > "$1"; exit 0\' TERM; sleep 8';
  assert.equal(await runUnit(["bash", "-c", script, "test", marker], 1000), 124);
  assert.equal(readFileSync(marker, "utf8"), "done\n");
});

test("a check ignoring TERM is killed at the hard deadline", async () => {
  const start = performance.now();
  assert.equal(await runUnit(["sh", "-c", "trap '' TERM; exec sleep 8"], 1000), 124);
  assert.ok(performance.now() - start < 4000);
});

test("a failing check with lingering group children reaps them promptly and preserves failure exit code", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "check-reap-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const pidFile = join(dir, "lingering.pid");
  const script = 'sleep 30 & echo $! > "$1"; exit 17';
  const start = performance.now();
  const code = await runUnit(["bash", "-c", script, "test", pidFile], 20_000);
  const elapsed = performance.now() - start;
  assert.equal(code, 17);
  assert.ok(elapsed < 4000, `expected prompt teardown, took ${elapsed}ms`);
  const lingeringPid = Number.parseInt(readFileSync(pidFile, "utf8").trim(), 10);
  await delay(50);
  assert.throws(() => process.kill(lingeringPid, 0), { code: "ESRCH" });
});

test("a failing check whose lingering child ignores TERM escalates to SIGKILL and preserves exit code", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "check-kill-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const pidFile = join(dir, "stubborn.pid");
  const script = '(trap "" TERM; exec sleep 30) & echo $! > "$1"; sleep 0.1; exit 23';
  const start = performance.now();
  const code = await runUnit(["bash", "-c", script, "test", pidFile], 20_000);
  const elapsed = performance.now() - start;
  assert.equal(code, 23);
  assert.ok(elapsed < 5000, `expected SIGKILL escalation teardown, took ${elapsed}ms`);
  const stubbornPid = Number.parseInt(readFileSync(pidFile, "utf8").trim(), 10);
  await delay(50);
  assert.throws(() => process.kill(stubbornPid, 0), { code: "ESRCH" });
});

test("playwright-exec reaps a runner that hangs after printing failure summary and preserves non-zero exit", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "pw-exec-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const pidFile = join(dir, "hung.pid");
  const script = [
    "console.log('  1 failed');",
    "console.log('    [chromium] › tests/e2e/plan-dag.spec.ts:726:3');",
    "console.log('  34 passed (51.5s)');",
    "require('node:fs').writeFileSync(process.env.TEST_PID_FILE, String(process.pid));",
    "setInterval(() => {}, 1000);",
  ].join("\n");
  const start = performance.now();
  const code = await runPlaywright(["-e", script], {
    command: process.execPath,
    subcommand: null,
    env: { ...process.env, TEST_PID_FILE: pidFile },
    graceMs: 150,
    killEscalationMs: 200,
  });
  const elapsed = performance.now() - start;
  assert.equal(code, 1);
  assert.ok(elapsed < 3000, `expected prompt watchdog exit, took ${elapsed}ms`);
  const hungPid = Number.parseInt(readFileSync(pidFile, "utf8").trim(), 10);
  await delay(50);
  assert.throws(() => process.kill(hungPid, 0), { code: "ESRCH" });
});

test("playwright-exec reaps orphaned grandchild holding pipes open on exit and keeps exact exit code", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "pw-pipe-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const pidFile = join(dir, "orphan.pid");
  const script = [
    "const { spawn } = require('node:child_process');",
    "const { writeFileSync } = require('node:fs');",
    "const child = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'inherit' });",
    "writeFileSync(process.env.TEST_PID_FILE, String(child.pid));",
    "process.exit(3);",
  ].join("\n");
  const start = performance.now();
  const code = await runPlaywright(["-e", script], {
    command: process.execPath,
    subcommand: null,
    env: { ...process.env, TEST_PID_FILE: pidFile },
    pipeReapGraceMs: 100,
    killEscalationMs: 200,
  });
  const elapsed = performance.now() - start;
  assert.equal(code, 3);
  assert.ok(elapsed < 3000, `expected prompt pipe reap, took ${elapsed}ms`);
  const orphanPid = Number.parseInt(readFileSync(pidFile, "utf8").trim(), 10);
  await delay(50);
  assert.throws(() => process.kill(orphanPid, 0), { code: "ESRCH" });
});

test("playwright-exec ignores bare 'N passed' lines without Playwright duration parenthetical", async () => {
  const script = [
    "console.log('3 passed');",
    "setTimeout(() => { console.log('  1 passed (0.2s)'); process.exit(0); }, 250);",
  ].join("\n");
  const code = await runPlaywright(["-e", script], {
    command: process.execPath,
    subcommand: null,
    graceMs: 80,
    killEscalationMs: 100,
  });
  assert.equal(code, 0);
});

test("reapGmuxdDir and test-e2e reap_gmuxd_under reap detached gmuxd.pid under both grid/mux and hexokit/mux", async (t) => {
  const stateHome = mkdtempSync(join(tmpdir(), "gmuxd-reap-"));
  t.after(() => rmSync(stateHome, { recursive: true, force: true }));

  const spawnDetached = (muxSubdir, nested = false) => {
    const dir = nested
      ? join(stateHome, muxSubdir, "mux", "mux_ws_1")
      : join(stateHome, muxSubdir, "mux");
    mkdirSync(dir, { recursive: true });
    // Reparent via a short-lived subshell (mirroring a Setsid daemon) so the
    // exited process is reaped by init rather than sitting as an unawaited zombie.
    const res = spawnSync(
      "bash",
      ["-c", "sleep 30 </dev/null >/dev/null 2>&1 & echo $!"],
      { encoding: "utf8" },
    );
    assert.equal(res.status, 0, res.stderr);
    const pid = Number.parseInt(res.stdout.trim(), 10);
    assert.ok(Number.isInteger(pid) && pid > 0);
    writeFileSync(join(dir, "gmuxd.pid"), `${pid}\n`);
    t.after(() => {
      try {
        process.kill(pid, "SIGKILL");
      } catch {
        // Already reaped.
      }
    });
    return pid;
  };

  // 1. global-teardown.ts reapGmuxdDir handles flat grid/mux/gmuxd.pid, flat hexokit/mux/gmuxd.pid, and nested legacy pidfiles
  const gridPid = spawnDetached("grid", false);
  const hexokitPid = spawnDetached("hexokit", false);
  const legacyPid = spawnDetached("grid", true);
  reapGmuxdDir(stateHome);
  await delay(100);
  assert.throws(() => process.kill(gridPid, 0), { code: "ESRCH" });
  assert.throws(() => process.kill(hexokitPid, 0), { code: "ESRCH" });
  assert.throws(() => process.kill(legacyPid, 0), { code: "ESRCH" });

  // 2. scripts/test-e2e.sh reap_gmuxd_under handles flat grid/mux/gmuxd.pid, hexokit/mux/gmuxd.pid, and nested legacy pidfiles
  const shGridPid = spawnDetached("grid", false);
  const shHexokitPid = spawnDetached("hexokit", false);
  const shLegacyPid = spawnDetached("hexokit", true);
  const extract = spawnSync(
    "bash",
    [
      "-c",
      'eval "$(sed -n "/^reap_gmuxd_under()/,/^}/p" scripts/test-e2e.sh)"; reap_gmuxd_under "$1"',
      "bash",
      stateHome,
    ],
    { encoding: "utf8" },
  );
  assert.equal(extract.status, 0, extract.stderr);
  await delay(50);
  assert.throws(() => process.kill(shGridPid, 0), { code: "ESRCH" });
  assert.throws(() => process.kill(shHexokitPid, 0), { code: "ESRCH" });
  assert.throws(() => process.kill(shLegacyPid, 0), { code: "ESRCH" });
});

test("e2e-shard covers every spec file exactly once with zero empty shards for N=5,6,7", () => {
  const specs = discoverSpecs();
  assert.ok(specs.length >= 20, `expected >= 20 web E2E specs, found ${specs.length}`);

  for (const total of [5, 6, 7]) {
    const shards = verifyPartition(specs, total);
    assert.equal(shards.length, total);
    const flattened = shards.flatMap((s) => s.specs).sort();
    assert.deepEqual(flattened, specs);
    // Deterministic across repeated runs.
    assert.deepEqual(
      shards.map((s) => s.specs),
      partitionSpecs(specs, total).map((s) => s.specs),
    );
  }
});

test("e2e-shard auto-includes unlisted newly added specs and rejects invalid shard args", () => {
  const synthetic = [...discoverSpecs(), "brand-new-unlisted-feature.spec.ts"];
  const shards = verifyPartition(synthetic, 5);
  const owner = shards.find((s) => s.specs.includes("brand-new-unlisted-feature.spec.ts"));
  assert.ok(owner, "newly added unlisted spec must be assigned to a shard");
  assert.ok(owner.totalWeight >= DEFAULT_WEIGHT_SEC);

  for (const bad of ["0/5", "6/5", "1/0", "abc", "1/2/3", ""]) {
    assert.throws(() => parseShardArg(bad), /shard/);
  }
  assert.throws(() => partitionSpecs(["a.spec.ts", "b.spec.ts"], 3), /exceeds spec count/);

  const verifyRun = spawnSync(process.execPath, ["scripts/e2e-shard.mjs", "--verify", "5"], {
    encoding: "utf8",
    timeout: 5_000,
  });
  assert.equal(verifyRun.status, 0, verifyRun.stderr);

  const listRun = spawnSync(process.execPath, ["scripts/e2e-shard.mjs", "--list", "1/5"], {
    encoding: "utf8",
    timeout: 5_000,
  });
  assert.equal(listRun.status, 0, listRun.stderr);
  assert.match(listRun.stdout, /^tests\/e2e\/.+\.spec\.ts$/m);

  const badRun = spawnSync(process.execPath, ["scripts/e2e-shard.mjs", "--list", "6/5"], {
    encoding: "utf8",
    timeout: 5_000,
  });
  assert.notEqual(badRun.status, 0);
  assert.match(badRun.stderr, /out of range/);
});
