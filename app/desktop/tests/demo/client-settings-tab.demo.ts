/**
 * Shell demo: Offline ephemeral client-local Settings tab in bundled `Grid.app`
 * (`just demo client-settings-tab`) — showing disabled/explained Host scope
 * picker on General, offline Appearance editing, and the `Auto-start local
 * server on app launch` toggle (`localDaemon.autoStart`) under Hosts → This
 * computer.
 */
import { test as base, expect, type ElectronApplication } from "@playwright/test";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  allocateFreePort,
  buildBackendBinary,
  closeElectronApp,
  createSupervisedGriddStub,
  IsolatedGridDaemon,
  seedBundledHostsFile,
} from "../e2e/_bundled-two-hosts";
import { findPage, launchShell } from "../e2e/_shell";
import { beat, DisplayRecorder, READY_TIMEOUT, recordingPath } from "./_demo";

const BUNDLED_ORIGIN = "grid-app://ui";

let buildTmpDir: string;
let griddBin: string;

base.beforeAll(() => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-demo-settings-gridd-"));
  griddBin = buildBackendBinary("gridd", buildTmpDir);
});

base.afterAll(() => {
  if (buildTmpDir) rmSync(buildTmpDir, { recursive: true, force: true });
});

base("offline client-local Settings tab with Appearance & localDaemon.autoStart toggle", async () => {
  base.setTimeout(90_000);
  const port = await allocateFreePort();
  const daemon = new IsolatedGridDaemon(griddBin, port, "demo-settings");
  const profile = mkdtempSync(join(tmpdir(), "grid-demo-settings-profile-"));
  const stubShll = mkdtempSync(join(tmpdir(), "grid-demo-settings-shll-"));

  seedBundledHostsFile(profile, null, []);
  writeFileSync(
    join(profile, "prefs.json"),
    JSON.stringify({ version: 1, localDaemon: { autoStart: false } }, null, 2),
    "utf8",
  );

  const stubBinDir = join(stubShll, "bin");
  createSupervisedGriddStub(daemon, stubBinDir, {
    initialRegistered: true,
    stoppedClassification: "idle",
    stoppedSummary: "gridd is stopped",
  });

  let app: ElectronApplication | null = null;
  let recorder: DisplayRecorder | null = null;

  try {
    app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: {
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        SHLL_HOME: stubShll,
        PATH: `${stubBinDir}:/usr/bin:/bin`,
      },
    });
    const page = await findPage(app, (url) => url.startsWith(`${BUNDLED_ORIGIN}/`), READY_TIMEOUT);
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: READY_TIMEOUT });

    const outFile = recordingPath();
    if (outFile) {
      recorder = new DisplayRecorder(outFile);
    }
    await beat(page, 600);

    // Open client-local Settings tab from sidebar while offline
    await page.getByTestId("grid-v2-nav-settings").click();
    const settingsView = page.getByTestId("grid-v2-client-view-settings");
    await expect(settingsView).toBeVisible({ timeout: READY_TIMEOUT });
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await beat(page, 800);

    // Appearance editing works offline
    await settingsView.getByRole("tab", { name: "Appearance" }).click();
    await settingsView.getByTestId("theme-picker-trigger").click();
    await beat(page, 400);
    await settingsView.getByRole("option", { name: /Dracula/i }).click();
    await beat(page, 700);

    // Hosts -> This computer: toggle Auto-start local server on app launch
    await settingsView.getByRole("tab", { name: "Hosts" }).click();
    const toggle = settingsView.getByRole("switch", {
      name: "Auto-start local server on app launch",
    });
    await expect(toggle).toBeVisible({ timeout: READY_TIMEOUT });
    await beat(page, 500);
    await toggle.click();
    await expect(toggle).toHaveAttribute("aria-checked", "true");
    await beat(page, 800);

    // Close Settings tab cleanly
    await page.getByTestId("grid-v2-client-toolbar-close-client:settings").click();
    await expect(settingsView).toHaveCount(0);
    await beat(page, 600);
  } finally {
    await recorder?.stop().catch(() => {});
    await closeElectronApp(app).catch(() => {});
    await daemon.destroy().catch(() => {});
    rmSync(profile, { recursive: true, force: true });
    rmSync(stubShll, { recursive: true, force: true });
  }
});
