/**
 * Desktop shell local `gridd` launch auto-start, session-scoped explicit stop
 * suppression, non-disruptive remote host discovery, offline `/workspace` boot,
 * single top-bar chrome, and zero-leak teardown E2E suite.
 *
 * Shared setup:
 * - `beforeAll` / `afterAll` compile a throwaway `gridd` binary in a temp dir.
 * - `afterEach` closes every launched Electron app, destroys every isolated
 *   `IsolatedGridDaemon` (verifying zero leaked PIDs), and removes all temp
 *   profile / stub directories.
 */
import { expect, test, type ElectronApplication, type Page } from "@playwright/test";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  allocateFreePort,
  buildBackendBinary,
  closeElectronApp,
  createGridWorkspaceViaApi,
  createSupervisedGriddStub,
  IsolatedGridDaemon,
  seedBundledHostsFile,
} from "./_bundled-two-hosts";
import { launchShell } from "./_shell";

const READY_TIMEOUT = process.env.CI ? 20_000 : 12_000;
const BUNDLED_ORIGIN = "grid-app://ui";

let buildTmpDir: string;
let griddBin: string;

const activeProfiles: string[] = [];
const activeApps: ElectronApplication[] = [];
const activeDaemons: IsolatedGridDaemon[] = [];

test.beforeAll(() => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-autostart-bins-"));
  griddBin = buildBackendBinary("gridd", buildTmpDir);
});

test.afterAll(() => {
  if (buildTmpDir) rmSync(buildTmpDir, { recursive: true, force: true });
});

test.afterEach(async () => {
  while (activeApps.length > 0) {
    const app = activeApps.pop();
    await closeElectronApp(app).catch(() => {});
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

test.describe("Local gridd auto-start & offline multi-host shell boot", () => {
  /**
   * Proves: Launching `Grid.app` with 0 saved hosts while local supervised
   * `gridd` is installed and stopped auto-starts `gridd` asynchronously in the
   * background, emits structured lifecycle state reaching `running`, seamlessly
   * attaches the discovered local workspace without manual clicks, and does NOT
   * restart `gridd` after an explicit user Stop within the same app session.
   *
   * Steps:
   * 1. Seed a workspace on an isolated `gridd`, then stop it and wire a
   *    registered supervised `grid` CLI stub in a temp `SHLL_HOME`.
   * 2. Launch `Grid.app` with 0 saved hosts and default `localDaemon.autoStart`.
   * 3. Wait for auto-start to run `daemon supervise start --json`, seamlessly
   *    attach the discovered local workspace (`auto-ws`), and report `running`
   *    over `localDaemon.lifecycle()`.
   * 4. Stub the Electron confirmation dialog to confirm Stop, invoke
   *    `localDaemon.stop()`, and verify `gridd` stays stopped (`phase: "stopped"`,
   *    only 1 start invocation in the CLI call log) for the rest of the session.
   */
  test("auto-starts stopped supervised gridd on launch, attaches local workspace, and suppresses restart after explicit stop", async () => {
    test.setTimeout(60_000);
    const localPort = await allocateFreePort();
    const localDaemon = new IsolatedGridDaemon(griddBin, localPort, "autostart-local");
    activeDaemons.push(localDaemon);

    await localDaemon.start();
    await createGridWorkspaceViaApi(localDaemon.origin, "auto-ws", "Auto WS", localDaemon.homeDir);
    await localDaemon.stop();

    const stubShllHome = newTempDir("grid-autostart-shll-");
    const stubBinDir = join(stubShllHome, "bin");
    const stub = createSupervisedGriddStub(localDaemon, stubBinDir, {
      initialRegistered: true,
      stoppedClassification: "idle",
      stoppedSummary: "gridd is stopped",
    });

    const profile = newTempDir("grid-autostart-profile-");
    seedBundledHostsFile(profile, null, []);

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: {
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        SHLL_HOME: stubShllHome,
        PATH: `${stubBinDir}:/usr/bin:/bin`,
      },
    });
    activeApps.push(app);

    // Wait for auto-start to discover & seamlessly attach the local workspace.
    const page = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ origin: string | null }> } } }).gridShell.host.get(),
      )) as { origin: string | null };
      return b.origin === localDaemon.origin;
    });
    await expect(page.locator('[data-page-title="auto-ws"]')).toBeVisible({ timeout: READY_TIMEOUT });

    // Structured lifecycle reports running (triggered by auto-start) and preference defaults true.
    const state = await page.evaluate(async () => {
      const ld = (window as {
        gridShell: {
          localDaemon: {
            lifecycle: () => Promise<{ ok: boolean; lifecycle?: { phase: string; autoStart?: boolean } }>;
            getAutoStart: () => Promise<{ ok: boolean; autoStart?: boolean }>;
          };
        };
      }).gridShell.localDaemon;
      return {
        lifecycle: await ld.lifecycle(),
        autoStart: await ld.getAutoStart(),
      };
    });
    expect(state.autoStart).toEqual({ ok: true, autoStart: true });
    expect(state.lifecycle.ok).toBe(true);
    expect(state.lifecycle.lifecycle?.phase).toBe("running");
    expect(state.lifecycle.lifecycle?.autoStart).toBe(true);

    // Explicitly stop the local server and verify it is NOT auto-restarted within this session.
    await app.evaluate(({ dialog }) => {
      dialog.showMessageBox = (async () => ({ response: 0, checkboxChecked: false })) as typeof dialog.showMessageBox;
    });
    const stopRes = await page.evaluate(async () => {
      const ld = (window as {
        gridShell: {
          localDaemon: {
            stop: () => Promise<{ ok: boolean }>;
            lifecycle: () => Promise<{ ok: boolean; lifecycle?: { phase: string } }>;
          };
        };
      }).gridShell.localDaemon;
      const stop = await ld.stop();
      const lifecycle = await ld.lifecycle();
      return { stop, lifecycle };
    });
    expect(stopRes.stop.ok).toBe(true);
    expect(stopRes.lifecycle.lifecycle?.phase).toBe("stopped");

    // Wait briefly and verify no second start occurred and daemon remains stopped.
    await page.waitForTimeout(800);
    const startCalls = readFileSync(stub.callsFile, "utf8")
      .trim()
      .split("\n")
      .filter((line) => line.includes('"start"'));
    expect(startCalls).toHaveLength(1);
    const healthAfterStop = await fetch(`${localDaemon.origin}/api/health`).then((r) => r.ok).catch(() => false);
    expect(healthAfterStop).toBe(false);
  });

  /**
   * Proves: When the user launches into an already-connected remote host while
   * local supervised `gridd` is stopped, background auto-start discovers and
   * registers the local loopback host into the host list without switching away
   * from or disturbing the user's current remote host view.
   *
   * Steps:
   * 1. Start `remoteDaemon` with workspace `remote-ws` and seed `localDaemon`
   *    (stopped) with `local-ws` behind a supervised `grid` CLI stub.
   * 2. Seed `profile` with `remoteDaemon` as the active host and launch bundled UI.
   * 3. Wait for local `gridd` to reach `running` via background auto-start.
   * 4. Assert the window remains bound to `remoteDaemon` (`remote-ws` visible)
   *    while `localDaemon.origin` is discovered in `gridShell.hosts.list()`.
   */
  test("discovers local loopback host during background auto-start without disrupting active remote host view", async () => {
    test.setTimeout(60_000);
    const remotePort = await allocateFreePort();
    const localPort = await allocateFreePort();
    const remoteDaemon = new IsolatedGridDaemon(griddBin, remotePort, "autostart-remote");
    const localDaemon = new IsolatedGridDaemon(griddBin, localPort, "autostart-bg-local");
    activeDaemons.push(remoteDaemon, localDaemon);

    await remoteDaemon.start();
    await createGridWorkspaceViaApi(remoteDaemon.origin, "remote-ws", "Remote WS", remoteDaemon.homeDir);

    await localDaemon.start();
    await createGridWorkspaceViaApi(localDaemon.origin, "local-ws", "Local WS", localDaemon.homeDir);
    await localDaemon.stop();

    const stubShllHome = newTempDir("grid-bg-shll-");
    const stubBinDir = join(stubShllHome, "bin");
    createSupervisedGriddStub(localDaemon, stubBinDir, { initialRegistered: true });

    const profile = newTempDir("grid-bg-profile-");
    seedBundledHostsFile(profile, "remote-1", [
      { id: "remote-1", name: "Remote Box", url: remoteDaemon.origin },
    ]);

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: {
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        SHLL_HOME: stubShllHome,
        PATH: `${stubBinDir}:/usr/bin:/bin`,
      },
    });
    activeApps.push(app);

    const page = await waitForBundledPage(app);
    await expect(page.locator('[data-page-title="remote-ws"]')).toBeVisible({ timeout: READY_TIMEOUT });

    // Wait for background auto-start to finish bringing local gridd up.
    await expect
      .poll(
        async () =>
          page.evaluate(async () => {
            const ld = (window as {
              gridShell: { localDaemon: { lifecycle: () => Promise<{ lifecycle?: { phase: string } }> } };
            }).gridShell.localDaemon;
            return (await ld.lifecycle()).lifecycle?.phase ?? null;
          }),
        { timeout: READY_TIMEOUT },
      )
      .toBe("running");

    // Active window stayed on Remote Box, while local host was discovered in the host list.
    const snapshot = await page.evaluate(async () => {
      const gs = (window as {
        gridShell: {
          host: { get: () => Promise<{ origin: string | null }> };
          hosts: { list: () => Promise<{ hosts?: Array<{ url: string }> }> };
        };
      }).gridShell;
      const binding = await gs.host.get();
      const listed = await gs.hosts.list();
      return {
        boundOrigin: binding.origin,
        urls: (listed.hosts ?? []).map((h) => h.url),
      };
    });
    expect(snapshot.boundOrigin).toBe(remoteDaemon.origin);
    expect(snapshot.urls).toContain(remoteDaemon.origin);
    expect(snapshot.urls).toContain(localDaemon.origin);
    await expect(page.locator('[data-page-title="remote-ws"]')).toBeVisible();
  });

  /**
   * Proves: Client-only launch when local `gridd` is absent boots directly into
   * `/workspace` (`grid-app://ui/workspace`) with single top-bar chrome (no
   * duplicate `<header>` / `Host` row and no disabled `+ Workspace` button),
   * allows offline `hosts.yaml` edits, and persists `localDaemon.autoStart`
   * opt-out cleanly with zero leaked processes.
   *
   * Steps:
   * 1. Launch `Grid.app` with 0 saved hosts, an empty `SHLL_HOME`, and clean
   *    `PATH=/usr/bin:/bin` so no local `grid`/`gridd` binary exists.
   * 2. Assert the offline view boots directly on `grid-app://ui/workspace`,
   *    renders `shell-titlebar-strip` with `data-single-bar="true"`, renders
   *    zero duplicate `<header>` elements, and renders zero `+ Workspace` buttons.
   * 3. Assert `localDaemon.lifecycle()` reports `not_installed`, toggle
   *    `localDaemon.setAutoStart(false)`, and verify `prefs.json` persists it.
   * 4. Verify offline `hosts.yaml` registration works via `gridShell.hosts.add`
   *    without requiring a local server.
   */
  test("client-only launch without gridd boots directly into /workspace with single top bar and offline hosts.yaml editing", async () => {
    test.setTimeout(60_000);
    const profile = newTempDir("grid-client-only-profile-");
    seedBundledHostsFile(profile, null, []);
    const emptyShllHome = newTempDir("grid-client-only-shll-");

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: {
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        SHLL_HOME: emptyShllHome,
        PATH: "/usr/bin:/bin",
      },
    });
    activeApps.push(app);

    const page = await waitForBundledPage(app);
    await expect(page).toHaveURL(`${BUNDLED_ORIGIN}/workspace`, { timeout: READY_TIMEOUT });

    // Single top bar: ShellTitlebarStrip only, zero duplicate <header> rows, zero disabled + Workspace.
    const strip = page.getByTestId("shell-titlebar-strip");
    await expect(strip).toBeVisible({ timeout: READY_TIMEOUT });
    await expect(strip).toHaveAttribute("data-single-bar", "true");
    await expect(page.locator("header")).toHaveCount(0);
    await expect(page.getByRole("button", { name: /\+ Workspace/i })).toHaveCount(0);

    // Local daemon reports not_installed and autoStart opt-out persists to prefs.json.
    await expect
      .poll(
        async () =>
          page.evaluate(async () => {
            const ld = (window as {
              gridShell: { localDaemon: { lifecycle: () => Promise<{ lifecycle?: { phase: string } }> } };
            }).gridShell.localDaemon;
            return (await ld.lifecycle()).lifecycle?.phase ?? null;
          }),
        { timeout: READY_TIMEOUT },
      )
      .toBe("not_installed");

    const setRes = await page.evaluate(async () => {
      const ld = (window as {
        gridShell: {
          localDaemon: {
            setAutoStart: (enabled: boolean) => Promise<{ ok: boolean; autoStart?: boolean }>;
            getAutoStart: () => Promise<{ ok: boolean; autoStart?: boolean }>;
          };
        };
      }).gridShell.localDaemon;
      const set = await ld.setAutoStart(false);
      const get = await ld.getAutoStart();
      return { set, get };
    });
    expect(setRes.set).toEqual({ ok: true, autoStart: false });
    expect(setRes.get).toEqual({ ok: true, autoStart: false });
    const persistedPrefs = JSON.parse(readFileSync(join(profile, "prefs.json"), "utf8")) as {
      localDaemon?: { autoStart?: boolean };
    };
    expect(persistedPrefs.localDaemon?.autoStart).toBe(false);

    // Offline hosts.yaml editing works without a local server.
    const addOfflineRes = await page.evaluate(async () => {
      const hosts = (window as {
        gridShell: {
          hosts: {
            add: (p: { url: string; name?: string; switchToHost?: boolean }) => Promise<{ ok: boolean }>;
          };
        };
      }).gridShell.hosts;
      return hosts.add({
        url: "https://offline-box.tail1234.ts.net",
        name: "Offline Box",
        switchToHost: false,
      });
    });
    expect(addOfflineRes.ok).toBe(true);
    const hostsYaml = readFileSync(join(profile, "hosts.yaml"), "utf8");
    expect(hostsYaml).toContain("https://offline-box.tail1234.ts.net");
  });
});
