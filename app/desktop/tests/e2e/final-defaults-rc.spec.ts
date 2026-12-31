/**
 * Release-candidate smoke spec for final defaults:
 * - Default packaged Electron UI (`grid-app://ui/`) without `--bundled-ui` or
 *   `GRID_DESKTOP_BUNDLED_UI` overrides.
 * - Supervised local server auto-registration (`grid daemon supervise on --now --json`)
 *   and restart continuity (`grid daemon supervise restart --json`) preserving
 *   detached `gmuxd` engine/terminal state across `gridd` restarts.
 *
 * Shared setup:
 * - `beforeAll` / `afterAll` build a throwaway `gridd` binary and start/stop
 *   isolated `IsolatedGridDaemon` harnesses with temp `XDG_STATE_HOME`,
 *   `GRID_CONFIG_DIR`, `HOME`, and `TMUX_TMPDIR`.
 * - `afterEach` closes Electron apps and cleans temp directories + stubbed
 *   `gridd` PIDs so no live workspace or daemon is touched.
 */
import { test, expect, type ElectronApplication, type Page } from "@playwright/test";
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  allocateFreePort,
  buildBackendBinary,
  createGridWorkspaceViaApi,
  IsolatedGridDaemon,
  seedBundledHostsFile,
} from "./_bundled-two-hosts";
import { launchShell } from "./_shell";

const BUNDLED_ORIGIN = "grid-app://ui";
const READY_TIMEOUT = 15_000;

let buildTmpDir: string;
let griddBin: string;
const activeProfiles: string[] = [];
const activeApps: ElectronApplication[] = [];
const activeDaemons: IsolatedGridDaemon[] = [];
const activeCleanups: Array<() => Promise<void> | void> = [];

function newTempDir(prefix: string): string {
  const dir = mkdtempSync(join(tmpdir(), prefix));
  activeProfiles.push(dir);
  return dir;
}

test.beforeAll(() => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-rc-gridd-"));
  griddBin = buildBackendBinary("gridd", buildTmpDir);
});

test.afterAll(() => {
  if (buildTmpDir) rmSync(buildTmpDir, { recursive: true, force: true });
});

test.afterEach(async () => {
  while (activeCleanups.length > 0) {
    const fn = activeCleanups.pop();
    await Promise.resolve(fn?.()).catch(() => {});
  }
  while (activeApps.length > 0) {
    const app = activeApps.pop();
    if (app) {
      await Promise.race([
        app.close().catch(() => {}),
        new Promise<void>((resolve) => setTimeout(() => {
          try { app.process()?.kill("SIGKILL"); } catch {}
          resolve();
        }, 5000)),
      ]);
    }
  }
  while (activeDaemons.length > 0) {
    const daemon = activeDaemons.pop();
    await daemon?.destroy().catch(() => {});
  }
  while (activeProfiles.length > 0) {
    const dir = activeProfiles.pop();
    if (dir) rmSync(dir, { recursive: true, force: true });
  }
});

async function waitForBundledPage(app: ElectronApplication): Promise<Page> {
  const deadline = Date.now() + READY_TIMEOUT;
  while (Date.now() < deadline) {
    for (const p of app.windows()) {
      if (p.url().startsWith(`${BUNDLED_ORIGIN}/`)) return p;
    }
    await app.waitForEvent("window", { timeout: 150 }).catch(() => null);
  }
  throw new Error("Timed out waiting for default grid-app://ui/ page");
}

test.describe("final defaults release-candidate smoke", () => {
  /**
   * Proves: Launching Electron with no `--bundled-ui` flag and no
   * `GRID_DESKTOP_BUNDLED_UI` env override defaults to packaged `grid-app://ui/`,
   * registers and starts unregistered local supervised `gridd` via
   * `grid daemon supervise on --now --json` when clicked, and restarts `gridd`
   * via `grid daemon supervise restart --json` while preserving live `gmuxd`
   * workspace/terminal state.
   *
   * Steps:
   * 1. Seed an isolated `IsolatedGridDaemon` state home with a workspace +
   *    terminal tab, then stop `gridd` so the local server is stopped and
   *    unregistered in the stubbed `grid` CLI.
   * 2. Launch `launchShell` with `GRID_DESKTOP_BUNDLED_UI: ""` (no `--bundled-ui`
   *    flag) and `SHLL_HOME` + `PATH` pointing to the stub `grid` CLI.
   * 3. Assert Electron opens `grid-app://ui/` by default and displays
   *    `bundled-local-server-controls`.
   * 4. Click `bundled-local-start` and assert the stub received
   *    `daemon supervise on --now --json` and the workspace + live terminal
   *    surface render cleanly.
   * 5. Trigger supervised `gridd` restart via the Electron `Daemon` -> `Restart`
   *    menu item, verify `daemon supervise restart --json` ran, and assert the
   *    live `gmuxd` terminal preserves `SURVIVED_RC_RESTART` and accepts new input.
   */
  test("default packaged Grid.app auto-registers supervised gridd and preserves gmuxd terminal across restart", async () => {
    test.setTimeout(90_000);
    const localPort = await allocateFreePort();
    const localDaemon = new IsolatedGridDaemon(griddBin, localPort, "rc-sup");
    activeDaemons.push(localDaemon);

    await localDaemon.start();
    const ws = await createGridWorkspaceViaApi(localDaemon.origin, "rc-ws", "RC Workspace", localDaemon.homeDir);
    await localDaemon.stop();

    const stubShllHome = newTempDir("grid-rc-shll-");
    const stubBinDir = join(stubShllHome, "bin");
    mkdirSync(stubBinDir, { recursive: true });
    const pidFile = join(stubBinDir, "gridd.pid");
    const regFile = join(stubBinDir, "registered");
    const callsFile = join(stubBinDir, "calls.log");
    const gridStubPath = join(stubBinDir, "grid");

    writeFileSync(
      gridStubPath,
      `#!/usr/bin/env node
const { spawn } = require("node:child_process");
const fs = require("node:fs");
const args = process.argv.slice(2);
fs.appendFileSync(${JSON.stringify(callsFile)}, JSON.stringify(args) + "\\n");
const port = ${localPort};
const pidFile = ${JSON.stringify(pidFile)};
const regFile = ${JSON.stringify(regFile)};
function isRegistered() { return fs.existsSync(regFile); }
function isRunning() {
  try {
    const pid = Number(fs.readFileSync(pidFile, "utf8").trim());
    process.kill(pid, 0);
    return true;
  } catch { return false; }
}
function startGridd() {
  const child = spawn(${JSON.stringify(griddBin)}, [], {
    detached: true,
    stdio: "ignore",
    env: {
      ...process.env,
      HOME: ${JSON.stringify(localDaemon.homeDir)},
      XDG_STATE_HOME: ${JSON.stringify(localDaemon.stateDir)},
      XDG_CONFIG_HOME: ${JSON.stringify(localDaemon.configDir)},
      GRID_CONFIG_DIR: ${JSON.stringify(localDaemon.configDir)},
      GRID_HOST: "127.0.0.1",
      GRID_PORT: String(port),
      TMUX_TMPDIR: ${JSON.stringify(localDaemon.tmuxDir)}
    }
  });
  fs.writeFileSync(pidFile, String(child.pid));
  child.unref();
}
function stopGriddSync() {
  try {
    const pid = Number(fs.readFileSync(pidFile, "utf8").trim());
    if (Number.isInteger(pid) && pid > 1) {
      process.kill(pid, "SIGTERM");
      const deadline = Date.now() + 5000;
      while (Date.now() < deadline) {
        try {
          process.kill(pid, 0);
        } catch {
          return;
        }
        Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 50);
      }
      try { process.kill(pid, "SIGKILL"); } catch {}
    }
  } catch {}
}
if (args[0] === "--version") { console.log("grid version v0.2.0"); process.exit(0); }
if (args[0] === "url") { console.log("http://127.0.0.1:" + port); process.exit(0); }
if (args[0] === "daemon" && args[1] === "supervise") {
  const sub = args[2];
  if (sub === "status" || sub === "diagnose") {
    const up = isRunning();
    const reg = isRegistered();
    console.log(JSON.stringify({
      ok: true,
      result: {
        classification: up ? "healthy" : "idle",
        summary: up ? "gridd is healthy" : "gridd is stopped",
        server: {
          running: up,
          http_healthy: up,
          host: "127.0.0.1",
          port,
          legacy_tmux_running: false,
          supervisor_supported: true,
          supervisor: { registered: reg, enabled: reg, active: up ? "running" : "stopped", pid: 0, stale: false }
        },
        engines: []
      }
    }));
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
    chmodSync(gridStubPath, 0o755);
    activeCleanups.push(() => {
      try {
        const pid = Number(readFileSync(pidFile, "utf8").trim());
        if (Number.isInteger(pid) && pid > 1) process.kill(pid, "SIGTERM");
      } catch {
        // ignore
      }
    });

    const profile = newTempDir("grid-rc-profile-");
    seedBundledHostsFile(profile, "local-1", [
      { id: "local-1", name: "This Mac", url: localDaemon.origin },
    ]);

    const app = await launchShell(profile, {
      env: {
        GRID_DESKTOP_BUNDLED_UI: "",
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        SHLL_HOME: stubShllHome,
        PATH: `${stubBinDir}:${process.env.PATH ?? "/usr/bin:/bin"}`,
      },
    });
    activeApps.push(app);

    const page = await waitForBundledPage(app);
    expect(page.url()).toMatch(/^grid-app:\/\/ui\//);

    await expect(page.getByTestId("bundled-local-server-controls")).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    await page.getByTestId("bundled-local-start").click();

    await expect(page.getByTestId("grid-workspace-card-rc-ws")).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    const callsLog = readFileSync(callsFile, "utf8");
    expect(callsLog).toContain(JSON.stringify(["daemon", "supervise", "on", "--now", "--json"]));

    // Open terminal and verify live gmuxd survives a local gridd restart.
    await page.getByTestId("grid-workspace-card-rc-ws").click();
    const term = page.getByTestId(`grid-terminal-${ws.surfaceId}`);
    await expect(term).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await term.click();
    await page.keyboard.type("echo SURVIVED_RC_RESTART");
    await page.keyboard.press("Enter");
    await expect(term.getByTestId("grid-accessible-layer")).toContainText("SURVIVED_RC_RESTART", {
      timeout: READY_TIMEOUT,
    });

    // Restart supervised gridd through Electron's Daemon -> Restart menu item
    // and verify the live gmuxd terminal survives and accepts new input.
    const pidBefore = Number(readFileSync(pidFile, "utf8").trim());
    expect(Number.isInteger(pidBefore) && pidBefore > 1).toBe(true);
    await term.evaluate((el) => {
      const win = window as unknown as { __rcOwnerDropped?: boolean };
      win.__rcOwnerDropped = false;
      const obs = new MutationObserver(() => {
        if (el.getAttribute("data-is-owner") !== "true") {
          win.__rcOwnerDropped = true;
        }
      });
      obs.observe(el, { attributes: true, attributeFilter: ["data-is-owner"] });
    });

    const triggered = await app.evaluate(({ Menu, BrowserWindow }) => {
      const menu = Menu.getApplicationMenu();
      const daemonMenu = menu?.items.find((item) => item.label === "Daemon");
      const restartItem = daemonMenu?.submenu?.items.find((item) => item.label === "Restart");
      const win = BrowserWindow.getAllWindows()[0];
      if (!restartItem || !restartItem.enabled || !win) return false;
      restartItem.click(restartItem, win, {});
      return true;
    });
    expect(triggered).toBe(true);
    await expect.poll(() => readFileSync(callsFile, "utf8"), { timeout: READY_TIMEOUT }).toContain(
      JSON.stringify(["daemon", "supervise", "restart", "--json"]),
    );
    await expect
      .poll(
        () => {
          try {
            const pid = Number(readFileSync(pidFile, "utf8").trim());
            return Number.isInteger(pid) && pid > 1 && pid !== pidBefore;
          } catch {
            return false;
          }
        },
        { timeout: READY_TIMEOUT },
      )
      .toBe(true);
    await expect
      .poll(
        async () => {
          try {
            const res = await fetch(`${localDaemon.origin}/api/health`);
            return res.ok;
          } catch {
            return false;
          }
        },
        { timeout: READY_TIMEOUT },
      )
      .toBe(true);
    await expect
      .poll(
        () =>
          page.evaluate(
            () => (window as unknown as { __rcOwnerDropped?: boolean }).__rcOwnerDropped === true,
          ),
        { timeout: READY_TIMEOUT },
      )
      .toBe(true);

    const termAfter = page.getByTestId(`grid-terminal-${ws.surfaceId}`);
    await expect(termAfter).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await expect(termAfter.getByTestId("grid-accessible-layer")).toContainText("SURVIVED_RC_RESTART", {
      timeout: READY_TIMEOUT,
    });
    await termAfter.click();
    await termAfter.getByTestId("grid-ime-input").focus();
    await page.keyboard.type("echo AFTER_SUPERVISED_RESTART");
    await page.keyboard.press("Enter");
    await expect(termAfter.getByTestId("grid-accessible-layer")).toContainText(
      "AFTER_SUPERVISED_RESTART",
      { timeout: READY_TIMEOUT },
    );
  });
});
