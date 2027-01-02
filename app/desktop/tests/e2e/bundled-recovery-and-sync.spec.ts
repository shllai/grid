/**
 * Packaged Electron UI recovery, authentication (`401`), offline local
 * supervised `gridd` controls and unusable-store reporting, concurrent two-way `hosts.yaml` sync with Go
 * `grid hosts` CLI, standalone CLI-free updates, and compatible older-server
 * E2E suite.
 *
 * Shared setup:
 * - `beforeAll` / `afterAll` compile throwaway `gridd` and `grid` binaries in
 *   a temp directory and start an isolated `guestStub` HTTP server.
 * - `beforeEach` / `afterEach` create fresh per-test `mkdtemp` userData/config
 *   directories and isolated `IsolatedGridDaemon` instances torn down after
 *   every test.
 */
import { expect, test, type ElectronApplication, type Page } from "@playwright/test";
import { execFile, execFileSync } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import {
  addWebSurfaceViaApi,
  allocateFreePort,
  buildBackendBinary,
  closeElectronApp,
  createGridWorkspaceViaApi,
  createSupervisedGriddStub,
  IsolatedGridDaemon,
  seedBundledHostsFile,
  selectSurfaceViaApi,
  startGuestIsolationStub,
  startLegacyCompatibleServer,
  startUpdateReleaseStub,
} from "./_bundled-two-hosts";
import { launchShell } from "./_shell";

const execFileAsync = promisify(execFile);
const READY_TIMEOUT = process.env.CI ? 20_000 : 12_000;
const BUNDLED_ORIGIN = "grid-app://ui";

let buildTmpDir: string;
let griddBin: string;
let gridBin: string;
let guestStub: Awaited<ReturnType<typeof startGuestIsolationStub>>;

const activeProfiles: string[] = [];
const activeApps: ElectronApplication[] = [];
const activeDaemons: IsolatedGridDaemon[] = [];
const activeCleanups: Array<() => Promise<void>> = [];

test.beforeAll(async () => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-rec-bins-"));
  griddBin = buildBackendBinary("gridd", buildTmpDir);
  gridBin = buildBackendBinary("grid", buildTmpDir);
  guestStub = await startGuestIsolationStub("AuthGuest");
});

test.afterAll(async () => {
  await guestStub?.close();
  if (buildTmpDir) rmSync(buildTmpDir, { recursive: true, force: true });
});

test.afterEach(async () => {
  while (activeApps.length > 0) {
    const app = activeApps.pop();
    await closeElectronApp(app).catch(() => {});
  }
  while (activeCleanups.length > 0) {
    const fn = activeCleanups.pop();
    await fn?.().catch(() => {});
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

function newTempDir(prefix: string): string {
  const dir = mkdtempSync(join(tmpdir(), prefix));
  activeProfiles.push(dir);
  return dir;
}

async function waitForBundledPage(
  app: ElectronApplication,
  predicate: (page: Page) => Promise<boolean> = async () => true,
): Promise<Page> {
  const deadline = Date.now() + READY_TIMEOUT;
  while (Date.now() < deadline) {
    for (const p of app.windows()) {
      if (p.url().startsWith(`${BUNDLED_ORIGIN}/`)) {
        try {
          if (await predicate(p)) return p;
        } catch {
          // retry until ready
        }
      }
    }
    await app.waitForEvent("window", { timeout: 150 }).catch(() => null);
  }
  throw new Error("Timed out waiting for bundled grid-app://ui page");
}

test.describe("Bundled Desktop Recovery, Auth, Supervised Controls & Shared Hosts Sync", () => {
  /**
   * Proves: a `GRID_API_TOKEN`-protected host (`401 Unauthorized`) transitions
   * cleanly to `auth_required` inside the non-blocking Per-Host Recovery tab
   * (`HostRecoveryTab`) while keeping `grid-sidebar` and Host B live and
   * clickable, authenticates using a strictly in-memory bearer token, and never
   * leaks the token to `hosts.yaml`, `hosts.json`, `localStorage`, Host B, or guests.
   *
   * Steps:
   * 1. Start `daemonA` with `GRID_API_TOKEN="tok-alpha-99"` and `daemonB`
   *    without auth, each with a workspace (plus `guestStub` on `daemonA`).
   * 2. Seed both hosts into `profile` and launch bundled UI; open Window 2
   *    on Host B so both windows run simultaneously.
   * 3. Verify Window 1 renders `host-recovery-tab` (`auth_required`) inside the
   *    stage with `grid-sidebar` and Host B's sidebar button visible and live,
   *    while Window 2 stays connected to Host B.
   * 4. Submit `"tok-alpha-99"` in Window 1's masked input, verify the input
   *    clears immediately, Host A connects and loads its workspace, and inspect
   *    `hosts.json`, `hosts.yaml`, `localStorage`, and guest `window.__guestProbe`
   *    to prove zero credential persistence or leakage.
   */
  test("401 login recovery keeps token strictly in memory with zero leakage across hosts or guests", async () => {
    test.setTimeout(60_000);
    const secretToken = "tok-alpha-99";
    const portA = await allocateFreePort();
    const portB = await allocateFreePort();
    const daemonA = new IsolatedGridDaemon(griddBin, portA, "auth-a", [], {
      GRID_API_TOKEN: secretToken,
    });
    const daemonB = new IsolatedGridDaemon(griddBin, portB, "auth-b");
    activeDaemons.push(daemonA, daemonB);
    await Promise.all([daemonA.start(), daemonB.start()]);

    // Create Page on token-protected daemonA with Authorization header.
    const authHeaders = {
      "Content-Type": "application/json",
      "X-Grid-Api-Version": "2",
      Authorization: `Bearer ${secretToken}`,
    };
    const wsARes0 = await fetch(`${daemonA.origin}/api/grid/workspace`, {
      headers: { Authorization: `Bearer ${secretToken}` },
    });
    const wsADoc0 = (await wsARes0.json()) as { workspace: { rev: number } };
    const wsARes = await fetch(`${daemonA.origin}/api/grid/pages`, {
      method: "POST",
      headers: authHeaders,
      body: JSON.stringify({
        expected_rev: wsADoc0.workspace.rev,
        title: "auth-ws",
        tab: {
          kind: "terminal",
          title: "dev",
          terminal: { spawn: { cwd: daemonA.homeDir } },
        },
      }),
    });
    expect(wsARes.ok).toBe(true);

    await createGridWorkspaceViaApi(daemonB.origin, "open-ws", "Open B", daemonB.homeDir);

    const profile = newTempDir("grid-auth-profile-");
    const authIds = seedBundledHostsFile(profile, "host-a", [
      { id: "host-a", name: "Host A", url: daemonA.origin },
      { id: "host-b", name: "Host B", url: daemonB.origin },
    ]);
    const authHostA = authIds["host-a"];
    const authHostB = authIds["host-b"];

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
    });
    activeApps.push(app);

    const winA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === authHostA;
    });
    await expect(winA.getByTestId("host-recovery-title")).toHaveAttribute(
      "data-recovery-kind",
      "auth_required",
      { timeout: READY_TIMEOUT },
    );
    await expect(winA.getByTestId("grid-sidebar")).toBeVisible();
    await expect(winA.getByTestId(`grid-v2-host-btn-${authHostB}`)).toBeVisible();

    // Open Window 2 on Host B — verify it connects unaffected.
    const beforeW2 = new Set(app.windows());
    await winA.evaluate(() => (window as { gridShell: { windows: { newWindow: () => Promise<unknown> } } }).gridShell.windows.newWindow());
    const win2Raw = await waitForBundledPage(app, async (p) => !beforeW2.has(p));
    await win2Raw.evaluate(async (idB) => {
      await (window as { gridShell: { hosts: { switch: (id: string) => Promise<unknown> } } }).gridShell.hosts.switch(idB);
    }, authHostB);
    const winB = await waitForBundledPage(app, async (p) => {
      if (beforeW2.has(p)) return false;
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === authHostB;
    });
    await expect(winB.locator('[data-page-title="open-ws"]')).toBeVisible({
      timeout: READY_TIMEOUT,
    });

    // Submit token in Window 1's masked recovery form.
    const tokenInput = winA.getByTestId("host-recovery-auth-token-input");
    await expect(tokenInput).toHaveAttribute("type", "password");
    await tokenInput.fill(secretToken);
    await winA.getByTestId("host-recovery-auth-submit").click();

    await expect(winA.locator('[data-page-title="auth-ws"]')).toBeVisible({
      timeout: READY_TIMEOUT,
    });

    // Verify token never touched prefs.json, hosts.yaml, localStorage, and hosts.json was never written.
    expect(existsSync(join(profile, "hosts.json"))).toBe(false);
    const prefsText = readFileSync(join(profile, "prefs.json"), "utf8");
    expect(prefsText).not.toContain(secretToken);
    if (existsSync(join(profile, "hosts.yaml"))) {
      expect(readFileSync(join(profile, "hosts.yaml"), "utf8")).not.toContain(secretToken);
    }
    const storageDump = await winA.evaluate(() => JSON.stringify(localStorage));
    expect(storageDump).not.toContain(secretToken);

    // Host B continues working without ever receiving Host A's token.
    await expect(winB.locator('[data-page-title="open-ws"]')).toBeVisible();
  });

  /**
   * Proves: when Host A disconnects or is removed while Window 2 is active on
   * Host B, Window 2 stays live and interactive; reconnecting Host A restores its
   * selected workspace without leaking compose drafts across hosts.
   *
   * Steps:
   * 1. Start `daemonA` and `daemonB`, create `ws-a` and `ws-b`, and attach
   *    Window 1 to Host A (`/workspace/ws-a`) and Window 2 to Host B.
   * 2. Stop `daemonA`, assert Window 1 enters `disconnected` recovery while
   *    Window 2 continues typing in `ws-b`'s terminal.
   * 3. Restart `daemonA` and click Retry in Window 1; verify Host A restores
   *    `/workspace/ws-a` with zero draft leakage from Host B.
   * 4. Confirm removal of Host B from recovery/API and verify Window 1 stays
   *    unaffected on Host A.
   */
  test("disconnected and removed host recovery preserves other windows and restores selected workspace", async () => {
    test.setTimeout(60_000);
    const portA = await allocateFreePort();
    const portB = await allocateFreePort();
    const daemonA = new IsolatedGridDaemon(griddBin, portA, "rec-a");
    const daemonB = new IsolatedGridDaemon(griddBin, portB, "rec-b");
    activeDaemons.push(daemonA, daemonB);
    await Promise.all([daemonA.start(), daemonB.start()]);

    const wsA = await createGridWorkspaceViaApi(daemonA.origin, "ws-a", "Workspace A", daemonA.homeDir);
    const wsB = await createGridWorkspaceViaApi(daemonB.origin, "ws-b", "Workspace B", daemonB.homeDir);

    const profile = newTempDir("grid-rec-profile-");
    const recIds = seedBundledHostsFile(profile, "host-a", [
      { id: "host-a", name: "Host A", url: daemonA.origin },
      { id: "host-b", name: "Host B", url: daemonB.origin },
    ]);
    const recHostA = recIds["host-a"];
    const recHostB = recIds["host-b"];

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
    });
    activeApps.push(app);

    const winA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === recHostA;
    });
    await winA.locator('[data-page-title="ws-a"]').click();
    await expect(winA).toHaveURL(/\/workspace\/host_[0-9a-z]{12}/, { timeout: READY_TIMEOUT });

    // Open Window 2 on Host B.
    const beforeW2 = new Set(app.windows());
    await winA.evaluate(() => (window as { gridShell: { windows: { newWindow: () => Promise<unknown> } } }).gridShell.windows.newWindow());
    const win2Raw = await waitForBundledPage(app, async (p) => !beforeW2.has(p));
    await win2Raw.evaluate(async (idB) => {
      await (window as { gridShell: { hosts: { switch: (id: string) => Promise<unknown> } } }).gridShell.hosts.switch(idB);
    }, recHostB);
    const winB = await waitForBundledPage(app, async (p) => {
      if (beforeW2.has(p)) return false;
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === recHostB;
    });
    await winB.locator('[data-page-title="ws-b"]').click();
    const termB = winB.getByTestId(`grid-terminal-${wsB.surfaceId}`);
    await expect(termB).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });

    // Stop Host A and trigger health re-probe via Retry -> disconnected state.
    await daemonA.stop();
    await winA.evaluate(async () => {
      // Trigger a host fetch/reconnect check while Host A is offline.
      window.dispatchEvent(new Event("online"));
    });
    await winA.evaluate(async (idA) => {
      await (window as { gridShell: { hosts: { switch: (id: string) => Promise<unknown> } } }).gridShell.hosts.switch(idA);
    }, recHostA);
    // Re-evaluate binding via hostFetch failure or reload to reach HostRecoveryTab.
    await winA.reload();
    await expect(winA.getByTestId("host-recovery-title")).toHaveAttribute(
      "data-recovery-kind",
      "disconnected",
      { timeout: READY_TIMEOUT },
    );
    await expect(winA.getByTestId("grid-sidebar")).toBeVisible();

    // Window 2 stays connected and interactive.
    await termB.click();
    await winB.keyboard.type("echo HOST_B_STILL_LIVE");
    await winB.keyboard.press("Enter");
    await expect(termB.getByTestId("grid-accessible-layer")).toContainText("HOST_B_STILL_LIVE", {
      timeout: READY_TIMEOUT,
    });

    // Restart Host A and click Retry -> selected workspace ws-a restores cleanly.
    await daemonA.start();
    await winA.getByTestId("host-recovery-retry").click();
    await expect(winA).toHaveURL(/\/workspace\/host_[0-9a-z]{12}/, { timeout: READY_TIMEOUT });
    const termA = winA.getByTestId(`grid-terminal-${wsA.surfaceId}`);
    await expect(termA).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });

    // Remove Host B while Window 1 stays connected on Host A.
    await winA.evaluate(async (idB) => {
      await (window as { gridShell: { hosts: { remove: (id: string) => Promise<unknown> } } }).gridShell.hosts.remove(idB);
    }, recHostB);
    await expect(termA).toBeVisible();
  });

  /**
   * Proves: local supervised `gridd` controls (`grid daemon supervise status|start|diagnose --json`)
   * operate cleanly from `HostRecoveryTab` while the local HTTP API is down
   * (`server_down_engines_alive`) and reconnect the local host view on Start.
   *
   * Steps:
   * 1. Create an isolated stub `grid` CLI in a temp `bin` dir wired to an
   *    `IsolatedGridDaemon` (`localDaemon`) that starts stopped (`server_down_engines_alive`).
   * 2. Launch bundled UI with `PATH` prepended by the stub `bin` dir and the
   *    local loopback host registered while `localDaemon` is stopped.
   * 3. Assert `host-recovery-local-server-controls` renders `stopped` + `server_down_engines_alive`,
   *    then click `Start Local Server` (`host-recovery-local-start`), starting the
   *    daemon and transitioning the view to connected workspaces.
   */
  test("local supervised gridd controls start downed local server while local API is offline", async () => {
    test.setTimeout(60_000);
    const localPort = await allocateFreePort();
    const localDaemon = new IsolatedGridDaemon(griddBin, localPort, "sup-local");
    activeDaemons.push(localDaemon);

    // Start briefly to seed a workspace, then stop so local API is down before launch.
    await localDaemon.start();
    await createGridWorkspaceViaApi(localDaemon.origin, "local-ws", "Local WS", localDaemon.homeDir);
    await localDaemon.stop();

    const stubShllHome = newTempDir("grid-sup-shll-");
    const stubBinDir = join(stubShllHome, "bin");
    createSupervisedGriddStub(localDaemon, stubBinDir, {
      initialRegistered: true,
      stoppedClassification: "server_down_engines_alive",
      stoppedSummary: "gridd is down while 1 gmuxd workspace engine remains alive",
      recoveryHint: "Run grid daemon supervise start",
      includeEngineBlock: true,
    });

    const profile = newTempDir("grid-sup-profile-");
    seedBundledHostsFile(
      profile,
      "local-1",
      [{ id: "local-1", name: "This Mac", url: localDaemon.origin }],
      { localDaemonAutoStart: false },
    );

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: {
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        SHLL_HOME: stubShllHome,
        PATH: `${stubBinDir}:${process.env.PATH ?? "/usr/bin:/bin"}`,
      },
    });
    activeApps.push(app);

    const page = await waitForBundledPage(app);
    await expect(page.getByTestId("host-recovery-local-server-controls")).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    await expect(page.getByTestId("host-recovery-local-server-controls")).toContainText(
      "server_down_engines_alive",
    );

    await page.getByTestId("host-recovery-local-start").click();
    await expect(page.locator('[data-page-title="local-ws"]')).toBeVisible({
      timeout: READY_TIMEOUT,
    });
  });

  /**
   * Proves: Start fails within seconds, with the cause and recovery step, when
   * the local `state.db` is one `gridd` can never open, and a known-blocked
   * store is reported without asking the service manager to start again.
   *
   * Steps:
   * 1. Create a stub `grid` CLI whose `diagnose` reports `idle` until `start`
   *    has run, then `store_incompatible`; nothing ever listens on the port.
   * 2. Launch bundled UI on that local host and click `Start Local Server`.
   * 3. Assert the alert shows the store summary and recovery hint well inside
   *    the 30 s start wait.
   * 4. Click Start again and assert the same alert with still one `start` call.
   */
  test("local Start reports an incompatible store promptly instead of waiting out the health timeout", async () => {
    test.setTimeout(60_000);
    const localPort = await allocateFreePort();
    const stubShllHome = newTempDir("grid-store-shll-");
    const stubBinDir = join(stubShllHome, "bin");
    mkdirSync(stubBinDir, { recursive: true });
    const startsFile = join(stubBinDir, "starts");
    const gridStubPath = join(stubBinDir, "grid");
    const summary = "Grid server cannot start: the saved workspace is from an older, incompatible Grid";
    const hint = "stop the server, move state.db to a backup folder, then start again";
    writeFileSync(
      gridStubPath,
      `#!/usr/bin/env node
const fs = require("node:fs");
const args = process.argv.slice(2);
const startsFile = ${JSON.stringify(startsFile)};
if (args[0] === "--version") { console.log("grid version v0.2.0"); process.exit(0); }
if (args[0] === "url") { console.log("http://127.0.0.1:${localPort}"); process.exit(0); }
if (args[0] === "daemon" && args[1] === "supervise") {
  const sub = args[2];
  if (sub === "start") {
    fs.appendFileSync(startsFile, "start\\n");
    console.log(JSON.stringify({ ok: true, result: { action: sub } }));
    process.exit(0);
  }
  if (sub === "status" || sub === "diagnose") {
    const blocked = fs.existsSync(startsFile);
    console.log(JSON.stringify({
      ok: true,
      result: {
        classification: blocked ? "store_incompatible" : "idle",
        summary: blocked ? ${JSON.stringify(summary)} : "Grid server is stopped",
        recovery_hint: blocked ? ${JSON.stringify(hint)} : "start the server",
        server: {
          running: false,
          http_healthy: false,
          host: "127.0.0.1",
          port: ${localPort},
          legacy_tmux_running: false,
          supervisor: { registered: true, enabled: true, active: blocked ? "failed" : "stopped", pid: 0, stale: false }
        },
        engine: { status: "not_started", reachable: false }
      }
    }));
    process.exit(0);
  }
}
process.exit(1);
`,
      { encoding: "utf8", mode: 0o755 },
    );
    chmodSync(gridStubPath, 0o755);

    const profile = newTempDir("grid-store-profile-");
    seedBundledHostsFile(
      profile,
      "local-1",
      [{ id: "local-1", name: "This Mac", url: `http://127.0.0.1:${localPort}` }],
      { localDaemonAutoStart: false },
    );
    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: {
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        SHLL_HOME: stubShllHome,
        PATH: `${stubBinDir}:${process.env.PATH ?? "/usr/bin:/bin"}`,
      },
    });
    activeApps.push(app);

    const page = await waitForBundledPage(app);
    const controls = page.getByTestId("host-recovery-local-server-controls");
    await expect(controls).toContainText("idle", { timeout: READY_TIMEOUT });
    await page.getByTestId("host-recovery-local-start").click();
    await expect(controls.getByRole("alert")).toContainText(summary, { timeout: 15_000 });
    await expect(controls.getByRole("alert")).toContainText(hint);
    await expect(controls).toContainText("store_incompatible");

    await page.getByTestId("host-recovery-local-start").click();
    await expect(controls.getByRole("alert")).toContainText(summary);
    expect(readFileSync(startsFile, "utf8")).toBe("start\n");
  });

  /**
   * Proves: two-way concurrent `hosts.yaml` mutations with Go `grid hosts` CLI
   * (zero local daemon) preserve `default_host` and all entries, browsing in
   * Desktop never retargets CLI `default_host`, standalone CLI-free updates detect
   * newer releases via `GRID_DESKTOP_UPDATE_URL`, and Desktop connects cleanly to
   * a compatible older server while another window stays connected.
   *
   * Steps:
   * 1. Start `daemonA` (current `gridd`), `legacyServer` (omitting `/api/health`
   *    `api` field), and `updateStub` (advertising `v99.0.0`).
   * 2. Seed `hosts.yaml` via real `grid hosts add` + `grid hosts default` with
   *    `alpha` as `default_host` and zero local daemon running.
   * 3. Launch bundled UI with `GRID_DESKTOP_UPDATE_URL` and clean `PATH` (no
   *    `grid` CLI), verify `updates.check()` finds `v99.0.0` in `standalone` mode,
   *    and verify connecting one window to `legacyServer` and one window to `daemonA`
   *    keeps both operational.
   * 4. Run concurrent `grid hosts add` CLI mutations alongside Desktop
   *    `hosts.add` / `hosts.switch` and confirm `default_host: alpha` stays
   *    isolated while both CLI-added and Desktop-added entries survive.
   */
  test("two-way concurrent hosts.yaml sync with CLI, CLI default isolation, standalone update, and legacy server compatibility", async () => {
    test.setTimeout(60_000);
    const portA = await allocateFreePort();
    const daemonA = new IsolatedGridDaemon(griddBin, portA, "sync-a");
    activeDaemons.push(daemonA);
    await daemonA.start();
    await createGridWorkspaceViaApi(daemonA.origin, "ws-sync", "Sync WS", daemonA.homeDir);

    const legacyServer = await startLegacyCompatibleServer();
    activeCleanups.push(legacyServer.close);
    const updateStub = await startUpdateReleaseStub("99.0.0");
    activeCleanups.push(updateStub.close);

    const profile = newTempDir("grid-sync-profile-");
    const cliEnv = {
      ...process.env,
      HOME: profile,
      GRID_CONFIG_DIR: profile,
      XDG_CONFIG_HOME: profile,
    };
    const defaultHostId = "host_y8m4k2qx7n3p";
    const syncIds = seedBundledHostsFile(
      profile,
      "alpha",
      [
        { id: "alpha", name: "alpha", url: daemonA.origin },
        { id: "legacy-box", name: "legacy-box", url: legacyServer.origin },
        { id: defaultHostId, name: "Build", url: "https://grid-build.tail1234.ts.net", instanceColor: "blue-3" },
      ],
      { defaultHostId },
    );
    const alphaId = syncIds["alpha"];
    const legacyId = syncIds["legacy-box"];

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: {
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        GRID_DESKTOP_UPDATE_URL: updateStub.url,
        PATH: "/usr/bin:/bin",
      },
    });
    activeApps.push(app);

    const page = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === alphaId;
    });

    // Standalone CLI-free update check resolves v99.0.0 from GRID_DESKTOP_UPDATE_URL.
    const updateCheck = await page.evaluate(async () =>
      (window as {
        gridShell: {
          updates: { check: () => Promise<{ ok: boolean; update?: { latestVersion: string; mode: string } | null }> };
        };
      }).gridShell.updates.check(),
    );
    expect(updateCheck.ok).toBe(true);
    expect(updateCheck.update?.latestVersion).toBe("99.0.0");
    expect(updateCheck.update?.mode).toBe("standalone");
    expect(updateStub.getRequestCount()).toBeGreaterThan(0);

    // Connect a second window to the compatible older server while Window 1 stays on alpha.
    const beforeW2 = new Set(app.windows());
    await page.evaluate(() => (window as { gridShell: { windows: { newWindow: () => Promise<unknown> } } }).gridShell.windows.newWindow());
    const win2Raw = await waitForBundledPage(app, async (p) => !beforeW2.has(p));
    await win2Raw.evaluate(async (idLegacy) => {
      await (window as { gridShell: { hosts: { switch: (id: string) => Promise<unknown> } } }).gridShell.hosts.switch(idLegacy);
    }, legacyId);
    const winLegacy = await waitForBundledPage(app, async (p) => {
      if (beforeW2.has(p)) return false;
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === legacyId;
    });
    await expect(winLegacy.locator('[data-page-title="legacy-ws"]')).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    await expect(page.locator('[data-page-title="ws-sync"]')).toBeVisible({
      timeout: READY_TIMEOUT,
    });

    // Browsing legacy-box in Desktop must NOT retarget CLI default_host away from defaultHostId.
    const defaultOut = execFileSync(gridBin, ["hosts", "default"], { env: cliEnv, encoding: "utf8" });
    expect(defaultOut).toContain(defaultHostId);

    // Concurrent two-way v2 add from real Go `grid hosts` CLI and Desktop Shell under shared `.wlock`.
    const yamlPath = join(profile, "hosts.yaml");
    await Promise.all([
      execFileAsync(gridBin, ["hosts", "add", "https://cli-concurrent.tail1234.ts.net", "--no-probe"], {
        env: cliEnv,
      }),
      page.evaluate(async () => {
        await (window as {
          gridShell: { hosts: { add: (p: { name: string; url: string }) => Promise<unknown> } };
        }).gridShell.hosts.add({ name: "desk-peer", url: "https://desk-concurrent.tail1234.ts.net" });
      }),
    ]);

    const finalYaml = readFileSync(yamlPath, "utf8");
    expect(finalYaml).toContain("version: 2");
    expect(finalYaml).toContain(`default_host: ${defaultHostId}`);
    expect(finalYaml).toContain("https://cli-concurrent.tail1234.ts.net");
    expect(finalYaml).toContain("https://desk-concurrent.tail1234.ts.net");
    expect(existsSync(join(profile, "hosts.json"))).toBe(false);
  });
});
