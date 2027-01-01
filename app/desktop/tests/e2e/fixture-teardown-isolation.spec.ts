/**
 * Regression suite for isolated desktop/Grid Pages test fixture process
 * ownership, bounded teardown, interruption safety, parallel-fixture survival,
 * and gridd-restart terminal continuity (SHL-216).
 *
 * Every test uses disposable isolated fixtures and captures real before/during/
 * after process, listener, and Unix socket inventories without touching live
 * workspaces or ambient daemons.
 */
import { expect, test } from "@playwright/test";
import { execFileSync, spawn } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  allocateFreePort,
  buildBackendBinary,
  collectFixtureInventory,
  createGridWorkspaceViaApi,
  createSupervisedGriddStub,
  FIXTURE_ID_ENV,
  IsolatedGridDaemon,
  isPidAlive,
  killIsolatedTmuxDir,
  setupIsolatedSshFixture,
  terminatePidsBounded,
  type FixtureInventory,
} from "./_bundled-two-hosts";

const LIFECYCLE_MODULE_PATH = join(__dirname, "_fixture-lifecycle.ts");

let buildTmpDir = "";
let griddBin = "";

function readMuxPid(stateDir: string): number | null {
  try {
    const pid = Number(readFileSync(join(stateDir, "grid", "mux", "gmuxd.pid"), "utf8").trim());
    return Number.isInteger(pid) && pid > 1 ? pid : null;
  } catch {
    return null;
  }
}

function assertCleanInventory(inv: FixtureInventory, context: string): void {
  expect(
    inv.processes,
    `${context}: lingering processes: ${JSON.stringify(inv.processes)}`,
  ).toEqual([]);
  expect(
    inv.listeners,
    `${context}: lingering listeners: ${JSON.stringify(inv.listeners)}`,
  ).toEqual([]);
  expect(
    inv.sockets,
    `${context}: lingering sockets: ${JSON.stringify(inv.sockets)}`,
  ).toEqual([]);
  expect(inv.hasOrphanedPolling, `${context}: orphaned gridd/lsof polling detected`).toBe(false);
}

test.beforeAll(() => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-teardown-reg-bin-"));
  griddBin = buildBackendBinary("gridd", buildTmpDir);
});

test.afterAll(() => {
  if (buildTmpDir) rmSync(buildTmpDir, { recursive: true, force: true });
});

test.describe("Isolated fixture process ownership & teardown regression (SHL-216)", () => {
  test("repeated runs (standard + token-protected + active terminal + isolated tmux) leave zero lingering processes, listeners, sockets, or growth", async () => {
    test.setTimeout(90_000);
    const repetitions = 3;
    const perRunAfterCounts: Array<{ processes: number; listeners: number; sockets: number }> = [];

    for (let i = 0; i < repetitions; i++) {
      const portA = await allocateFreePort();
      const portB = await allocateFreePort();
      const token = `tok-rep-${i}`;
      const daemonA = new IsolatedGridDaemon(griddBin, portA, `rep-a-${i}`);
      const daemonB = new IsolatedGridDaemon(griddBin, portB, `rep-b-${i}`, [], {
        GRID_API_TOKEN: token,
      });

      const beforeA = daemonA.inventory();
      const beforeB = daemonB.inventory();
      assertCleanInventory(beforeA, `rep ${i} before A`);
      assertCleanInventory(beforeB, `rep ${i} before B`);

      try {
        await Promise.all([daemonA.start(), daemonB.start()]);
        await createGridWorkspaceViaApi(daemonA.origin, `ws-a-${i}`, "WS A", daemonA.homeDir);
        await createGridWorkspaceViaApi(daemonB.origin, `ws-b-${i}`, "WS B", daemonB.homeDir, token);

        // Also spawn an explicit extra isolated tmux server inside daemonA.tmuxDir.
        const extraTmuxEnv = { ...daemonA.fixtureEnv() };
        execFileSync(
          "tmux",
          ["-L", `extra-${i}`, "new-session", "-d", "-s", "extra", "sleep 60"],
          { env: extraTmuxEnv, stdio: "ignore", timeout: 5_000 },
        );

        const duringA = daemonA.inventory();
        const duringB = daemonB.inventory();
        expect(duringA.processes.length).toBeGreaterThanOrEqual(2);
        expect(duringA.listeners.some((l) => l.port === portA)).toBe(true);
        expect(duringA.sockets.some((s) => s.kind === "gmux")).toBe(true);
        expect(duringA.sockets.some((s) => s.kind === "tmux")).toBe(true);

        expect(duringB.processes.length).toBeGreaterThanOrEqual(2);
        expect(duringB.listeners.some((l) => l.port === portB)).toBe(true);
        expect(duringB.sockets.some((s) => s.kind === "gmux")).toBe(true);
      } finally {
        const [reportA, reportB] = await Promise.all([daemonA.destroy(), daemonB.destroy()]);
        expect(reportA.clean, `rep ${i} daemonA teardown: ${JSON.stringify(reportA)}`).toBe(true);
        expect(reportB.clean, `rep ${i} daemonB teardown: ${JSON.stringify(reportB)}`).toBe(true);
        expect(reportA.rootDirRemoved).toBe(true);
        expect(reportB.rootDirRemoved).toBe(true);
        expect(existsSync(daemonA.rootDir)).toBe(false);
        expect(existsSync(daemonB.rootDir)).toBe(false);

        const afterA = daemonA.inventory();
        const afterB = daemonB.inventory();
        assertCleanInventory(afterA, `rep ${i} after A`);
        assertCleanInventory(afterB, `rep ${i} after B`);

        perRunAfterCounts.push({
          processes: afterA.processes.length + afterB.processes.length,
          listeners: afterA.listeners.length + afterB.listeners.length,
          sockets: afterA.sockets.length + afterB.sockets.length,
        });
      }
    }

    expect(perRunAfterCounts).toEqual([
      { processes: 0, listeners: 0, sockets: 0 },
      { processes: 0, listeners: 0, sockets: 0 },
      { processes: 0, listeners: 0, sockets: 0 },
    ]);
  });

  test("temporary stop/restart and supervised gridd restart preserve live gmuxd terminal, while final destroy reaps everything", async () => {
    test.setTimeout(60_000);
    const port = await allocateFreePort();
    const daemon = new IsolatedGridDaemon(griddBin, port, "restart-sup");
    const stubDir = mkdtempSync(join(tmpdir(), "grid-teardown-stub-"));

    try {
      // 1. Direct start + live gmuxd terminal
      await daemon.start();
      const ws = await createGridWorkspaceViaApi(daemon.origin, "persist-ws", "Persist WS", daemon.homeDir);

      const wsBefore = (await (await fetch(`${daemon.origin}/api/grid/workspace`)).json()) as {
        tabs?: Record<string, { kind?: string; state?: string; terminal?: { state?: string; shell_pid?: number } }>;
      };
      const termBefore = wsBefore.tabs?.[ws.tabId]?.terminal;
      expect(termBefore?.state).toBe("live");
      const shellPidBefore = termBefore?.shell_pid ?? 0;
      expect(shellPidBefore).toBeGreaterThan(1);
      expect(isPidAlive(shellPidBefore)).toBe(true);

      const muxPidBefore = readMuxPid(daemon.stateDir);
      expect(muxPidBefore).not.toBeNull();
      expect(isPidAlive(muxPidBefore!)).toBe(true);

      // 2. Temporary stop() stops ONLY gridd; gmuxd and live terminal shell stay alive.
      await daemon.stop();
      expect(isPidAlive(muxPidBefore!)).toBe(true);
      expect(isPidAlive(shellPidBefore)).toBe(true);
      await expect(fetch(`${daemon.origin}/api/health`)).rejects.toThrow();

      // 3. Supervised start + restart via createSupervisedGriddStub
      const stub = createSupervisedGriddStub(daemon, stubDir, { initialRegistered: false });
      execFileSync(stub.gridPath, ["daemon", "supervise", "on", "--now", "--json"], {
        stdio: "pipe",
        timeout: 10_000,
      });

      const deadline1 = Date.now() + 10_000;
      while (Date.now() < deadline1) {
        try {
          const r = await fetch(`${daemon.origin}/api/health`);
          if (r.ok) break;
        } catch {
          // retry
        }
        await new Promise((r) => setTimeout(r, 80));
      }
      const pidAfterStart = Number(readFileSync(stub.pidFile, "utf8").trim());
      expect(isPidAlive(pidAfterStart)).toBe(true);
      expect(isPidAlive(muxPidBefore!)).toBe(true);
      expect(isPidAlive(shellPidBefore)).toBe(true);

      // Supervised restart swaps gridd PID while keeping the SAME gmuxd engine and shell alive.
      execFileSync(stub.gridPath, ["daemon", "supervise", "restart", "--json"], {
        stdio: "pipe",
        timeout: 10_000,
      });
      const deadline2 = Date.now() + 10_000;
      while (Date.now() < deadline2) {
        try {
          const r = await fetch(`${daemon.origin}/api/health`);
          if (r.ok) break;
        } catch {
          // retry
        }
        await new Promise((r) => setTimeout(r, 80));
      }
      const pidAfterRestart = Number(readFileSync(stub.pidFile, "utf8").trim());
      expect(pidAfterRestart).not.toBe(pidAfterStart);
      expect(isPidAlive(pidAfterStart)).toBe(false);
      expect(isPidAlive(pidAfterRestart)).toBe(true);
      expect(isPidAlive(muxPidBefore!)).toBe(true);
      expect(isPidAlive(shellPidBefore)).toBe(true);

      // Verify the live terminal Tab still has the EXACT SAME shell_pid and state="live"
      // after temporary stop + supervised start + supervised gridd restart.
      const wsAfter = (await (await fetch(`${daemon.origin}/api/grid/workspace`)).json()) as {
        tabs?: Record<string, { kind?: string; state?: string; terminal?: { state?: string; shell_pid?: number } }>;
      };
      const termAfter = wsAfter.tabs?.[ws.tabId]?.terminal;
      expect(termAfter?.state).toBe("live");
      expect(termAfter?.shell_pid).toBe(shellPidBefore);

      // 4. Final destroy() reaps supervised gridd, gmuxd, shells, and tmux servers.
      const report = await daemon.destroy();
      expect(report.clean, JSON.stringify(report)).toBe(true);
      expect(isPidAlive(pidAfterRestart)).toBe(false);
      expect(isPidAlive(muxPidBefore!)).toBe(false);
      expect(isPidAlive(shellPidBefore)).toBe(false);
      assertCleanInventory(daemon.inventory(), "after supervised destroy");
    } finally {
      await daemon.destroy().catch(() => {});
      rmSync(stubDir, { recursive: true, force: true });
    }
  });

  test("SSH tunnel fixture cleans up sshd, forked sessions, and active ssh clients without leaking listeners", async () => {
    test.setTimeout(60_000);
    const daemonPort = await allocateFreePort();
    const localForwardPort = await allocateFreePort();
    const daemon = new IsolatedGridDaemon(griddBin, daemonPort, "ssh-teardown");
    const sshHome = mkdtempSync(join(tmpdir(), "grid-ssh-reg-home-"));
    let sshFix: Awaited<ReturnType<typeof setupIsolatedSshFixture>> | null = null;

    try {
      await daemon.start();
      sshFix = await setupIsolatedSshFixture(sshHome);

      // Open a real SSH tunnel client via sshFix.binDir/ssh (simulating Electron SshTunnelManager)
      // and intentionally leave it running when sshFix.close() runs (simulating abrupt Electron crash).
      const sshClient = spawn(
        join(sshFix.binDir, "ssh"),
        [
          "-N",
          "-o",
          "ExitOnForwardFailure=yes",
          "-L",
          `127.0.0.1:${localForwardPort}:127.0.0.1:${daemonPort}`,
          sshFix.target,
        ],
        {
          env: { ...process.env, HOME: sshHome, SSH_AUTH_SOCK: "" },
          stdio: "ignore",
        },
      );
      sshClient.unref();

      const deadline = Date.now() + 8_000;
      let tunnelReady = false;
      while (Date.now() < deadline) {
        try {
          const r = await fetch(`http://127.0.0.1:${localForwardPort}/api/health`);
          if (r.ok) {
            tunnelReady = true;
            break;
          }
        } catch {
          // retry
        }
        await new Promise((r) => setTimeout(r, 100));
      }
      expect(tunnelReady).toBe(true);

      const duringSsh = sshFix.inventory();
      expect(duringSsh.processes.length).toBeGreaterThanOrEqual(1);

      const sshReport = await sshFix.close();
      expect(sshReport.clean, JSON.stringify(sshReport)).toBe(true);
      assertCleanInventory(sshFix.inventory(), "after sshFix.close()");

      // Confirm neither sshd nor the forwarded localPort listener survived.
      const forwardedInv = collectFixtureInventory({
        fixtureId: sshFix.fixtureId,
        rootDirs: [sshFix.sshDir, sshFix.binDir],
        ports: [sshFix.sshPort, localForwardPort],
      });
      assertCleanInventory(forwardedInv, "SSH + forwarded port after close");

      const daemonReport = await daemon.destroy();
      expect(daemonReport.clean, JSON.stringify(daemonReport)).toBe(true);
      assertCleanInventory(daemon.inventory(), "daemon after SSH test destroy");
    } finally {
      await sshFix?.close().catch(() => {});
      await daemon.destroy().catch(() => {});
      rmSync(sshHome, { recursive: true, force: true });
    }
  });

  test("partial setup failures before start/setup returns stop spawned processes with zero survivors", async () => {
    test.setTimeout(45_000);
    const fakeDir = mkdtempSync(join(tmpdir(), "grid-partial-fail-"));
    const fakeHangingBin = join(fakeDir, "hang-bin");
    writeFileSync(
      fakeHangingBin,
      "#!/bin/sh\nexec sleep 60\n",
      { encoding: "utf8", mode: 0o755 },
    );
    chmodSync(fakeHangingBin, 0o755);

    const port = await allocateFreePort();
    const failingDaemon = new IsolatedGridDaemon(fakeHangingBin, port, "partial-fail");
    const sshHome = mkdtempSync(join(tmpdir(), "grid-partial-ssh-"));

    try {
      await expect(failingDaemon.start(600)).rejects.toThrow(/Timed out waiting/);
      // Even before destroy() is called, start() must have stopped its spawned child.
      assertCleanInventory(failingDaemon.inventory(), "after failed daemon.start()");

      const report = await failingDaemon.destroy();
      expect(report.clean).toBe(true);

      await expect(
        setupIsolatedSshFixture(sshHome, {
          readyTimeoutMs: 600,
          sshdBinaryOverride: fakeHangingBin,
        }),
      ).rejects.toThrow(/Timed out waiting/);

      const sshLeftovers = collectFixtureInventory({
        fixtureId: "",
        rootDirs: [join(sshHome, ".ssh"), join(sshHome, "ssh-bin")],
      });
      assertCleanInventory(sshLeftovers, "after failed setupIsolatedSshFixture()");
    } finally {
      await failingDaemon.destroy().catch(() => {});
      rmSync(fakeDir, { recursive: true, force: true });
      rmSync(sshHome, { recursive: true, force: true });
    }
  });

  test("reparented children are still discovered and terminated even after rootDir has already been deleted", async () => {
    test.setTimeout(45_000);
    const port = await allocateFreePort();
    const daemon = new IsolatedGridDaemon(griddBin, port, "reparented-deleted");

    try {
      // Spawn a detached sleeper inheriting daemon.fixtureEnv() (so it is reparented
      // and carries GRID_TEST_FIXTURE_ID), then delete rootDir BEFORE destroy().
      const orphan = spawn(process.execPath, ["-e", "setInterval(() => {}, 1000)"], {
        detached: true,
        stdio: "ignore",
        env: daemon.fixtureEnv(),
      });
      const orphanPid = orphan.pid!;
      orphan.unref();

      expect(isPidAlive(orphanPid)).toBe(true);
      rmSync(daemon.rootDir, { recursive: true, force: true });
      expect(existsSync(daemon.rootDir)).toBe(false);

      // Even with rootDir already gone, inventory & destroy still find and stop it.
      const beforeDestroy = daemon.inventory();
      expect(beforeDestroy.processes.some((p) => p.pid === orphanPid)).toBe(true);

      const report = await daemon.destroy();
      expect(report.clean, JSON.stringify(report)).toBe(true);
      expect(isPidAlive(orphanPid)).toBe(false);
      assertCleanInventory(daemon.inventory(), "after reparented-deleted destroy");
    } finally {
      await daemon.destroy().catch(() => {});
    }
  });

  test("interrupted worker (SIGINT & SIGTERM) cleans up all isolated fixtures while a separate live control fixture & control tmux session survive untouched", async () => {
    test.setTimeout(90_000);

    // 1. Start a SEPARATE live control fixture + separate control tmux server
    //    that MUST survive both subject teardowns and worker interruptions.
    const controlPort = await allocateFreePort();
    const controlDaemon = new IsolatedGridDaemon(griddBin, controlPort, "live-control");
    const controlTmuxDir = mkdtempSync(join(tmpdir(), "grid-control-tmux-"));
    const controlTmuxEnv: NodeJS.ProcessEnv = { ...process.env, TMUX_TMPDIR: controlTmuxDir };
    delete controlTmuxEnv.TMUX;
    delete controlTmuxEnv.TMUX_PANE;

    const workerScriptDir = mkdtempSync(join(tmpdir(), "grid-interrupt-worker-"));
    const workerScriptPath = join(workerScriptDir, "worker.mjs");
    writeFileSync(
      workerScriptPath,
      `
import { execFileSync, spawn } from "node:child_process";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  allocateFreePort,
  createSupervisedGriddStub,
  IsolatedGridDaemon,
  setupIsolatedSshFixture,
} from ${JSON.stringify(LIFECYCLE_MODULE_PATH)};

const griddBin = process.argv[2];
const portDirect = await allocateFreePort();
const portSup = await allocateFreePort();
const localFwdPort = await allocateFreePort();

const daemonDirect = new IsolatedGridDaemon(griddBin, portDirect, "int-direct");
const daemonSup = new IsolatedGridDaemon(griddBin, portSup, "int-sup");
const sshHome = mkdtempSync(join(tmpdir(), "grid-int-ssh-home-"));
const stubDir = mkdtempSync(join(tmpdir(), "grid-int-stub-"));

await daemonDirect.start();
const wsRes = await fetch(daemonDirect.origin + "/api/grid/workspace");
const wsDoc = await wsRes.json();
await fetch(daemonDirect.origin + "/api/grid/pages", {
  method: "POST",
  headers: { "Content-Type": "application/json", "X-Grid-Api-Version": "2" },
  body: JSON.stringify({
    expected_rev: wsDoc.workspace.rev,
    title: "int-ws",
    tab: { kind: "terminal", title: "dev", terminal: { spawn: { cwd: daemonDirect.homeDir } } },
  }),
});

const stub = createSupervisedGriddStub(daemonSup, stubDir, { initialRegistered: false });
execFileSync(stub.gridPath, ["daemon", "supervise", "on", "--now", "--json"], { stdio: "pipe", timeout: 10000 });
const dSupDeadline = Date.now() + 10000;
while (Date.now() < dSupDeadline) {
  try {
    const r = await fetch(daemonSup.origin + "/api/health");
    if (r.ok) break;
  } catch {}
  await new Promise((r) => setTimeout(r, 80));
}

const sshFix = await setupIsolatedSshFixture(sshHome);
const sshClient = spawn(
  join(sshFix.binDir, "ssh"),
  ["-N", "-o", "ExitOnForwardFailure=yes", "-L", "127.0.0.1:" + localFwdPort + ":127.0.0.1:" + portDirect, sshFix.target],
  { env: { ...process.env, HOME: sshHome, SSH_AUTH_SOCK: "" }, stdio: "ignore" },
);
sshClient.unref();
const fwdDeadline = Date.now() + 8000;
while (Date.now() < fwdDeadline) {
  try {
    const r = await fetch("http://127.0.0.1:" + localFwdPort + "/api/health");
    if (r.ok) break;
  } catch {}
  await new Promise((r) => setTimeout(r, 80));
}

process.stdout.write("READY " + JSON.stringify({
  direct: { fixtureId: daemonDirect.fixtureId, rootDir: daemonDirect.rootDir, tmuxDir: daemonDirect.tmuxDir, port: portDirect },
  sup: { fixtureId: daemonSup.fixtureId, rootDir: daemonSup.rootDir, tmuxDir: daemonSup.tmuxDir, port: portSup },
  ssh: { fixtureId: sshFix.fixtureId, sshDir: sshFix.sshDir, binDir: sshFix.binDir, sshPort: sshFix.sshPort, localFwdPort, sshHome, stubDir },
}) + "\\n");

// Wait indefinitely until parent interrupts this worker with SIGINT / SIGTERM.
setInterval(() => {}, 1000);
`,
      "utf8",
    );

    try {
      await controlDaemon.start();
      await createGridWorkspaceViaApi(
        controlDaemon.origin,
        "control-ws",
        "Control WS",
        controlDaemon.homeDir,
      );
      const controlMuxPid = readMuxPid(controlDaemon.stateDir);
      expect(controlMuxPid).not.toBeNull();
      expect(isPidAlive(controlMuxPid!)).toBe(true);

      execFileSync(
        "tmux",
        ["-L", "control-live", "new-session", "-d", "-s", "ctrl", "sleep 120"],
        { env: controlTmuxEnv, stdio: "ignore", timeout: 5_000 },
      );
      const controlTmuxPid = Number(
        execFileSync("tmux", ["-L", "control-live", "display-message", "-p", "#{pid}"], {
          env: controlTmuxEnv,
          encoding: "utf8",
          timeout: 5_000,
        }).trim(),
      );
      expect(isPidAlive(controlTmuxPid)).toBe(true);

      // Run intentionally interrupted workers for BOTH SIGINT and SIGTERM.
      for (const sig of ["SIGINT", "SIGTERM"] as const) {
        const worker = spawn(process.execPath, [workerScriptPath, griddBin], {
          stdio: ["ignore", "pipe", "pipe"],
        });

        let readyMeta: {
          direct: { fixtureId: string; rootDir: string; tmuxDir: string; port: number };
          sup: { fixtureId: string; rootDir: string; tmuxDir: string; port: number };
          ssh: {
            fixtureId: string;
            sshDir: string;
            binDir: string;
            sshPort: number;
            localFwdPort: number;
            sshHome: string;
            stubDir: string;
          };
        } | null = null;
        let stderr = "";
        worker.stderr?.on("data", (chunk: Buffer) => {
          stderr += chunk.toString("utf8");
        });

        await new Promise<void>((resolveReady, rejectReady) => {
          let buf = "";
          const timer = setTimeout(() => {
            rejectReady(new Error(`worker (${sig}) timed out waiting for READY; stderr=${stderr}`));
          }, 25_000);
          worker.stdout?.on("data", (chunk: Buffer) => {
            buf += chunk.toString("utf8");
            const idx = buf.indexOf("\n");
            if (idx !== -1) {
              const line = buf.slice(0, idx).trim();
              if (line.startsWith("READY ")) {
                clearTimeout(timer);
                readyMeta = JSON.parse(line.slice("READY ".length));
                resolveReady();
              }
            }
          });
          worker.once("exit", (code, signal) => {
            clearTimeout(timer);
            if (!readyMeta) {
              rejectReady(new Error(`worker exited early (code=${code}, signal=${signal}): ${stderr}`));
            }
          });
        });

        expect(readyMeta).not.toBeNull();
        const meta = readyMeta!;

        try {
          // Verify resources are genuinely live BEFORE interrupting the worker.
          const duringDirect = collectFixtureInventory({
            fixtureId: meta.direct.fixtureId,
            rootDirs: [meta.direct.rootDir],
            ports: [meta.direct.port],
            tmuxDirs: [meta.direct.tmuxDir],
          });
          const duringSup = collectFixtureInventory({
            fixtureId: meta.sup.fixtureId,
            rootDirs: [meta.sup.rootDir],
            ports: [meta.sup.port],
            tmuxDirs: [meta.sup.tmuxDir],
          });
          const duringSsh = collectFixtureInventory({
            fixtureId: meta.ssh.fixtureId,
            rootDirs: [meta.ssh.sshDir, meta.ssh.binDir],
            ports: [meta.ssh.sshPort, meta.ssh.localFwdPort],
          });
          expect(duringDirect.processes.length).toBeGreaterThanOrEqual(2);
          expect(duringDirect.listeners.some((l) => l.port === meta.direct.port)).toBe(true);
          expect(duringSup.processes.length).toBeGreaterThanOrEqual(1);
          expect(duringSup.listeners.some((l) => l.port === meta.sup.port)).toBe(true);
          expect(duringSsh.processes.length).toBeGreaterThanOrEqual(1);

          // Interrupt the worker with SIGINT / SIGTERM and wait for bounded exit.
          const exitPromise = new Promise<{ code: number | null; signal: NodeJS.Signals | null }>((res) => {
            worker.once("exit", (code, signal) => res({ code, signal }));
          });
          worker.kill(sig);
          const exitStatus = await Promise.race([
            exitPromise,
            new Promise<null>((res) => setTimeout(() => res(null), 15_000)),
          ]);
          expect(exitStatus, `worker did not exit cleanly after ${sig}`).not.toBeNull();

          // Verify ZERO lingering processes, listeners, sockets, or orphaned polling!
          const afterDirect = collectFixtureInventory({
            fixtureId: meta.direct.fixtureId,
            rootDirs: [meta.direct.rootDir],
            ports: [meta.direct.port],
            tmuxDirs: [meta.direct.tmuxDir],
          });
          const afterSup = collectFixtureInventory({
            fixtureId: meta.sup.fixtureId,
            rootDirs: [meta.sup.rootDir],
            ports: [meta.sup.port],
            tmuxDirs: [meta.sup.tmuxDir],
          });
          const afterSsh = collectFixtureInventory({
            fixtureId: meta.ssh.fixtureId,
            rootDirs: [meta.ssh.sshDir, meta.ssh.binDir],
            ports: [meta.ssh.sshPort, meta.ssh.localFwdPort],
          });

          assertCleanInventory(afterDirect, `interrupted (${sig}) direct daemon`);
          assertCleanInventory(afterSup, `interrupted (${sig}) supervised daemon`);
          assertCleanInventory(afterSsh, `interrupted (${sig}) SSH fixture`);

          // Verify the SEPARATE live control fixture & control tmux server survived 100% untouched!
          const ctrlHealth = await fetch(`${controlDaemon.origin}/api/health`);
          expect(ctrlHealth.ok).toBe(true);
          expect(isPidAlive(controlMuxPid!)).toBe(true);
          expect(isPidAlive(controlTmuxPid)).toBe(true);
          const ctrlSessions = execFileSync("tmux", ["-L", "control-live", "list-sessions", "-F", "#{session_name}"], {
            env: controlTmuxEnv,
            encoding: "utf8",
            timeout: 5_000,
          });
          expect(ctrlSessions.trim()).toBe("ctrl");
        } finally {
          if (worker.exitCode === null) {
            try {
              worker.kill("SIGKILL");
            } catch {
              // ignore
            }
          }
          rmSync(meta.ssh.sshHome, { recursive: true, force: true });
          rmSync(meta.ssh.stubDir, { recursive: true, force: true });
        }
      }
    } finally {
      // Tear down our own control fixture & control tmux server cleanly.
      const tmuxKill = killIsolatedTmuxDir(controlTmuxDir, 3_000);
      if (tmuxKill.capturedPids.length > 0) {
        await terminatePidsBounded(tmuxKill.capturedPids, { graceMs: 1_500, killWaitMs: 1_000 });
      }
      rmSync(controlTmuxDir, { recursive: true, force: true });
      const ctrlReport = await controlDaemon.destroy();
      expect(ctrlReport.clean, JSON.stringify(ctrlReport)).toBe(true);
      assertCleanInventory(controlDaemon.inventory(), "control daemon after final teardown");
      rmSync(workerScriptDir, { recursive: true, force: true });
    }
  });
});
