/**
 * Shell demo: Default packaged `Grid.app` (`grid-app://ui/` with no
 * `--bundled-ui` flag) connecting to a headless `gridd` host, running a live
 * `gmuxd` terminal, restarting `gridd`, and verifying live terminal continuity.
 */
import { test as base, expect, type ElectronApplication, type Page } from "@playwright/test";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  allocateFreePort,
  buildBackendBinary,
  closeElectronApp,
  createGridWorkspaceViaApi,
  IsolatedGridDaemon,
  seedBundledHostsFile,
} from "../e2e/_bundled-two-hosts";
import { findPage, launchShell } from "../e2e/_shell";
import { beat, DisplayRecorder, pace, READY_TIMEOUT, recordingPath } from "./_demo";

const BUNDLED_ORIGIN = "grid-app://ui";

let buildTmpDir: string;
let griddBin: string;

base.beforeAll(() => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-demo-final-gridd-"));
  griddBin = buildBackendBinary("gridd", buildTmpDir);
});

base.afterAll(() => {
  if (buildTmpDir) rmSync(buildTmpDir, { recursive: true, force: true });
});

async function waitForBundledPage(
  app: ElectronApplication,
  predicate: (page: Page) => Promise<boolean>,
): Promise<Page> {
  const deadline = Date.now() + READY_TIMEOUT;
  while (Date.now() < deadline) {
    for (const p of app.windows()) {
      if (p.url().startsWith(`${BUNDLED_ORIGIN}/`)) {
        try {
          if (await predicate(p)) return p;
        } catch {
          // retry
        }
      }
    }
    await app.waitForEvent("window", { timeout: 150 }).catch(() => null);
  }
  throw new Error("Timed out waiting for bundled page");
}

base("default packaged Grid.app -> headless gridd -> restart gridd -> gmuxd terminal survives", async () => {
  base.setTimeout(90_000);
  const port = await allocateFreePort();
  const daemon = new IsolatedGridDaemon(griddBin, port, "final-defaults");
  const profile = mkdtempSync(join(tmpdir(), "grid-demo-final-profile-"));
  seedBundledHostsFile(profile, null, []);

  let app: ElectronApplication | null = null;
  let recorder: DisplayRecorder | null = null;

  try {
    await daemon.start();
    const ws = await createGridWorkspaceViaApi(daemon.origin, "alpha-ws", "Alpha Workspace", daemon.homeDir);

    // Launch with default bundled UI (no --bundled-ui flag, empty override).
    app = await launchShell(profile, {
      env: { GRID_DESKTOP_BUNDLED_UI: "" },
    });
    const offlinePage = await findPage(app, (url) => url.startsWith(`${BUNDLED_ORIGIN}/`), READY_TIMEOUT);
    await expect(offlinePage.getByTestId("bundled-offline-title")).toBeVisible({ timeout: READY_TIMEOUT });

    const outFile = recordingPath();
    if (outFile) {
      recorder = new DisplayRecorder(outFile);
    }
    await beat(offlinePage, 700);

    const form = offlinePage.getByTestId("bundled-offline-add-host-form");
    await form.getByLabel("Host name").fill("Headless Host");
    await pace(offlinePage);
    await form.getByLabel("Host URL").fill(daemon.origin);
    await pace(offlinePage);
    await form.getByRole("button", { name: "Connect Host" }).click();

    const win = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ origin: string | null }> } } }).gridShell.host.get(),
      )) as { origin: string | null };
      return b.origin === daemon.origin;
    });
    await expect(win.locator('[data-page-title="alpha-ws"]')).toBeVisible({ timeout: READY_TIMEOUT });
    await beat(win, 500);
    await win.locator('[data-page-title="alpha-ws"]').click();

    const term = win.getByTestId(`grid-terminal-${ws.surfaceId}`);
    await expect(term).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await term.click();
    await win.keyboard.type("echo BEFORE_GRIDD_RESTART");
    await win.keyboard.press("Enter");
    await expect(term.getByTestId("grid-accessible-layer")).toContainText("BEFORE_GRIDD_RESTART", {
      timeout: READY_TIMEOUT,
    });
    await beat(win, 700);

    // Restart headless gridd and verify live gmuxd terminal survives and reconnects.
    await daemon.stop();
    await beat(win, 600);
    await daemon.start();

    await expect(term).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await expect(term.getByTestId("grid-accessible-layer")).toContainText("BEFORE_GRIDD_RESTART", {
      timeout: READY_TIMEOUT,
    });
    await term.click();
    await pace(win);
    await win.keyboard.type("echo AFTER_GRIDD_RESTART");
    await win.keyboard.press("Enter");
    await expect(term.getByTestId("grid-accessible-layer")).toContainText("AFTER_GRIDD_RESTART", {
      timeout: READY_TIMEOUT,
    });
    await beat(win, 1000);
  } finally {
    let recorderErr: unknown;
    try {
      await recorder?.stop();
    } catch (err) {
      recorderErr = err;
    }
    await closeElectronApp(app).catch(() => {});
    await daemon.destroy().catch(() => {});
    rmSync(profile, { recursive: true, force: true });
    if (recorderErr) throw recorderErr;
  }
});
