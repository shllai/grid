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
import { mkdirSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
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
  while (activeApps.length > 0) {
    const app = activeApps.pop();
    await closeElectronApp(app).catch(() => {});
  }
  while (activeCleanups.length > 0) {
    const fn = activeCleanups.pop();
    await Promise.resolve(fn?.()).catch(() => {});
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
   * auto-registers and auto-starts unregistered local supervised `gridd` via
   * `grid daemon supervise on --now --json` on launch without manual clicks,
   * and restarts `gridd` via `grid daemon supervise restart --json` while
   * preserving live `gmuxd` workspace/terminal state.
   *
   * Steps:
   * 1. Seed an isolated `IsolatedGridDaemon` state home with a workspace +
   *    terminal tab, then stop `gridd` so the local server is stopped and
   *    unregistered in the stubbed `grid` CLI.
   * 2. Launch `launchShell` with `GRID_DESKTOP_BUNDLED_UI: ""` (no `--bundled-ui`
   *    flag) and `SHLL_HOME` + `PATH` pointing to the stub `grid` CLI.
   * 3. Assert Electron opens `grid-app://ui/` by default, automatically runs
   *    `daemon supervise on --now --json`, and transitions cleanly to the
   *    workspace + live terminal surface without a manual Start click.
   * 4. Trigger supervised `gridd` restart via the Electron `Daemon` -> `Restart`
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
    const stub = createSupervisedGriddStub(localDaemon, stubBinDir, {
      initialRegistered: false,
      stoppedClassification: "idle",
      stoppedSummary: "gridd is stopped",
    });
    const { pidFile, callsFile } = stub;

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

    await expect(page.locator('[data-page-title="rc-ws"]')).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    const callsLog = readFileSync(callsFile, "utf8");
    expect(callsLog).toContain(JSON.stringify(["daemon", "supervise", "on", "--now", "--json"]));

    // Open terminal and verify live gmuxd survives a local gridd restart.
    await page.locator('[data-page-title="rc-ws"]').click();
    await expect(page).toHaveURL(/\/workspace\/host_[0-9a-z]{12}/, { timeout: READY_TIMEOUT });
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
    await page.evaluate((testId) => {
      const win = window as unknown as { __rcOwnerDropped?: boolean };
      win.__rcOwnerDropped = false;
      const check = () => {
        const cur = document.querySelector(`[data-testid="${testId}"]`);
        if (!cur || cur.getAttribute("data-is-owner") !== "true") {
          win.__rcOwnerDropped = true;
        }
      };
      const obs = new MutationObserver(check);
      obs.observe(document.body, {
        subtree: true,
        childList: true,
        attributes: true,
        attributeFilter: ["data-is-owner"],
      });
    }, `grid-terminal-${ws.surfaceId}`);

    // Wait for background auto-start to settle so Daemon -> Restart is enabled
    // before triggering the menu item.
    await expect
      .poll(
        () =>
          app.evaluate(({ Menu }) => {
            const menu = Menu.getApplicationMenu();
            const daemonMenu = menu?.items.find((item) => item.label === "Daemon");
            const restartItem = daemonMenu?.submenu?.items.find((item) => item.label === "Restart");
            return Boolean(restartItem && restartItem.enabled);
          }),
        { timeout: READY_TIMEOUT },
      )
      .toBe(true);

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
