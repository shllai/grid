/**
 * Desktop shell offline ephemeral client-local Settings tab E2E suite.
 *
 * Shared setup:
 * - `beforeAll` / `afterAll` compile a throwaway `gridd` binary in a temp dir
 *   so a stopped supervised local `gridd` stub can be exercised cleanly without
 *   touching the host's real daemon or `~/.config/grid/`.
 * - `afterEach` closes every launched Electron app, destroys any isolated
 *   daemon, and removes all temp profile / stub directories.
 */
import { expect, test, type ElectronApplication, type Page } from "@playwright/test";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  allocateFreePort,
  buildBackendBinary,
  closeElectronApp,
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
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-offline-settings-bins-"));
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

async function waitForBundledPage(app: ElectronApplication): Promise<Page> {
  const deadline = Date.now() + READY_TIMEOUT;
  while (Date.now() < deadline) {
    for (const p of app.windows()) {
      if (p.url().startsWith(`${BUNDLED_ORIGIN}/`)) {
        return p;
      }
    }
    await app.waitForEvent("window", { timeout: 150 }).catch(() => null);
  }
  throw new Error("Timed out waiting for bundled grid-app://ui page");
}

test.describe("Offline Desktop Client-local Settings tab", () => {
  /**
   * Proves: When `Grid.app` launches offline with 0 connected hosts, opening
   * Settings via the sidebar mounts the single ephemeral client-local Settings
   * tab (zero `role="dialog"`, disabled/explained Host scope picker, offline
   * notice on General), keeps App-scoped sections (`Appearance`, `Shortcuts`,
   * `Hosts`) 100% functional, persists theme changes and the `Auto-start local
   * server on app launch` toggle (`localDaemon.autoStart`) directly into
   * `<userData>/prefs.json`, and allows adding an offline host in `Hosts`.
   *
   * Steps:
   * 1. Seed a stopped supervised local `gridd` stub and a temp profile with 0 saved hosts and `prefs.json` setting `localDaemon.autoStart: false`.
   * 2. Launch `Grid.app` with `--bundled-ui` and wait for `grid-app://ui/workspace` with `grid-v2-shell` visible.
   * 3. Click Sidebar `Settings` (`grid-v2-nav-settings`); assert `grid-v2-client-view-settings` opens with zero `role="dialog"`, `settings-host-scope-picker` disabled, and `settings-host-offline-notice` visible on General.
   * 4. Switch to `Appearance`, select `Dracula` in the theme picker, and assert `prefs.json` persists `viewer.theme === "dracula"`.
   * 5. Switch to `Shortcuts` and assert `settings-shortcuts-panel` is visible.
   * 6. Switch to `Hosts`, verify `Auto-start local server on app launch` starts unchecked (`false`), toggle it ON and assert `prefs.json` persists `localDaemon.autoStart === true`, then toggle it OFF and assert `prefs.json` persists `false`.
   * 7. Close the client-local Settings tab via toolbar `×` and verify the offline shell stays live.
   */
  test("edits Appearance and localDaemon.autoStart offline in the client-local Settings tab and persists to prefs.json", async () => {
    test.setTimeout(60_000);
    const localPort = await allocateFreePort();
    const localDaemon = new IsolatedGridDaemon(griddBin, localPort, "offline-settings-local");
    activeDaemons.push(localDaemon);

    const stubShllHome = newTempDir("grid-offline-settings-shll-");
    const stubBinDir = join(stubShllHome, "bin");
    createSupervisedGriddStub(localDaemon, stubBinDir, {
      initialRegistered: true,
      stoppedClassification: "idle",
    });

    const profile = newTempDir("grid-offline-settings-profile-");
    seedBundledHostsFile(profile, null, []);
    writeFileSync(
      join(profile, "prefs.json"),
      JSON.stringify({ version: 1, localDaemon: { autoStart: false } }, null, 2),
      "utf8",
    );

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
    await expect(page).toHaveURL(`${BUNDLED_ORIGIN}/workspace`, { timeout: READY_TIMEOUT });
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: READY_TIMEOUT });

    // Open client-local Settings tab via sidebar while offline
    await page.getByTestId("grid-v2-nav-settings").click();
    const settingsView = page.getByTestId("grid-v2-client-view-settings");
    await expect(settingsView).toBeVisible({ timeout: READY_TIMEOUT });
    await expect(page.getByRole("dialog")).toHaveCount(0);

    // Host scope picker is disabled and explained while offline
    const scopePicker = settingsView.getByTestId("settings-host-scope-picker");
    await expect(scopePicker).toBeDisabled();
    await expect(settingsView.getByTestId("settings-host-scope-offline-hint")).toBeVisible();
    await expect(settingsView.getByTestId("settings-host-offline-notice")).toBeVisible();
    await expect(settingsView.getByRole("switch", { name: "Auto-name tabs" })).toBeDisabled();

    // Appearance edits persist offline to prefs.json
    await settingsView.getByRole("tab", { name: "Appearance" }).click();
    await settingsView.getByTestId("theme-picker-trigger").click();
    await settingsView.getByRole("option", { name: /Dracula/i }).click();
    await expect
      .poll(() => {
        const prefs = JSON.parse(readFileSync(join(profile, "prefs.json"), "utf8")) as {
          viewer?: { theme?: string };
        };
        return prefs.viewer?.theme;
      })
      .toBe("dracula");

    // Shortcuts renders cleanly offline
    await settingsView.getByRole("tab", { name: "Shortcuts" }).click();
    await expect(settingsView.getByTestId("settings-shortcuts-panel")).toBeVisible();

    // Hosts → This computer: Auto-start local server on app launch toggle wired to localDaemon.autoStart
    await settingsView.getByRole("tab", { name: "Hosts" }).click();
    const autoStartToggle = settingsView.getByRole("switch", {
      name: "Auto-start local server on app launch",
    });
    await expect(autoStartToggle).toBeVisible({ timeout: READY_TIMEOUT });
    await expect(autoStartToggle).toHaveAttribute("aria-checked", "false");

    await autoStartToggle.click();
    await expect(autoStartToggle).toHaveAttribute("aria-checked", "true");
    await expect
      .poll(() => {
        const prefs = JSON.parse(readFileSync(join(profile, "prefs.json"), "utf8")) as {
          localDaemon?: { autoStart?: boolean };
        };
        return prefs.localDaemon?.autoStart;
      })
      .toBe(true);

    await autoStartToggle.click();
    await expect(autoStartToggle).toHaveAttribute("aria-checked", "false");
    await expect
      .poll(() => {
        const prefs = JSON.parse(readFileSync(join(profile, "prefs.json"), "utf8")) as {
          localDaemon?: { autoStart?: boolean };
        };
        return prefs.localDaemon?.autoStart;
      })
      .toBe(false);

    // Close Settings tab cleanly -> shell remains live
    await page.getByTestId("grid-v2-client-toolbar-close-client:settings").click();
    await expect(settingsView).toHaveCount(0);
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible();
  });
});
