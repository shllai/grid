/**
 * Shell demo: Packaged Electron UI (`grid-app://ui/`) offline boot + two
 * isolated headless `gridd` hosts (`just demo bundled-ui-two-hosts`).
 *
 * Shared setup:
 * - `beforeAll` / `afterAll` build a throwaway `gridd` binary and start two
 *   isolated `IsolatedGridDaemon` instances (A and B) with overlapping
 *   `shared-ws` workspaces.
 * - Teardown stops the ffmpeg x11grab `DisplayRecorder`, closes Electron, and
 *   destroys all isolated `gridd`/`gmuxd` processes and temp directories.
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
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-demo-gridd-"));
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

base("bundled electron UI offline boot -> two gridd hosts -> interrupt A while typing B -> resync A", async () => {
  base.setTimeout(90_000);
  const portA = await allocateFreePort();
  const portB = await allocateFreePort();
  const daemonA = new IsolatedGridDaemon(griddBin, portA, "demo-a");
  const daemonB = new IsolatedGridDaemon(griddBin, portB, "demo-b");
  const profile = mkdtempSync(join(tmpdir(), "grid-demo-bundled-profile-"));
  seedBundledHostsFile(profile, null, []);

  let app: ElectronApplication | null = null;
  let recorder: DisplayRecorder | null = null;

  try {
    await Promise.all([daemonA.start(), daemonB.start()]);
    const wsA = await createGridWorkspaceViaApi(daemonA.origin, "shared-ws", "Shared Workspace", daemonA.homeDir);
    const wsB = await createGridWorkspaceViaApi(daemonB.origin, "shared-ws", "Shared Workspace", daemonB.homeDir);

    app = await launchShell(profile, { args: ["--bundled-ui"] });
    const offlinePage = await findPage(app, (url) => url.startsWith(`${BUNDLED_ORIGIN}/`), READY_TIMEOUT);
    await expect(offlinePage.getByTestId("bundled-offline-title")).toBeVisible({ timeout: READY_TIMEOUT });

    const outFile = recordingPath();
    if (outFile) {
      recorder = new DisplayRecorder(outFile);
    }
    await beat(offlinePage, 900);

    // Connect Host A from the offline UI's Add Host form.
    const form = offlinePage.getByTestId("bundled-offline-add-host-form");
    await form.getByLabel("Host name").fill("Host A");
    await pace(offlinePage);
    await form.getByLabel("Host URL").fill(daemonA.origin);
    await pace(offlinePage);
    await form.getByRole("button", { name: "Connect Host" }).click();

    const winA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ origin: string | null }> } } }).gridShell.host.get())) as { origin: string | null };
      return b.origin === daemonA.origin;
    });
    await expect(winA.locator('[data-page-title="shared-ws"]')).toBeVisible({ timeout: READY_TIMEOUT });
    await beat(winA, 600);
    await winA.locator('[data-page-title="shared-ws"]').click();
    const termA = winA.getByTestId(`grid-terminal-${wsA.surfaceId}`);
    await expect(termA).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await termA.click();
    await winA.keyboard.type("echo HOST_A_CONNECTED");
    await winA.keyboard.press("Enter");
    await expect(termA.getByTestId("grid-accessible-layer")).toContainText("HOST_A_CONNECTED", {
      timeout: READY_TIMEOUT,
    });
    await beat(winA, 700);

    // Register Host B, open Window 2 side-by-side, and switch Window 2 to Host B.
    await winA.evaluate(async (urlB) => {
      await (window as { gridShell: { hosts: { add: (p: { name: string; url: string }) => Promise<unknown> } } }).gridShell.hosts.add({ name: "Host B", url: urlB });
    }, daemonB.origin);
    const beforeWin2 = new Set(app.windows());
    await winA.evaluate(() => (window as { gridShell: { windows: { newWindow: () => Promise<unknown> } } }).gridShell.windows.newWindow());
    const win2Raw = await waitForBundledPage(app, async (p) => !beforeWin2.has(p));
    const beforeSwitchB = new Set(app.windows());
    await win2Raw.evaluate(async () => {
      const list = (await (window as { gridShell: { hosts: { list: () => Promise<{ hosts: Array<{ id: string; name: string }> }> } } }).gridShell.hosts.list()).hosts;
      const hostB = list.find((h) => h.name === "Host B");
      if (hostB) {
        await (window as { gridShell: { hosts: { switch: (id: string) => Promise<unknown> } } }).gridShell.hosts.switch(hostB.id);
      }
    });
    const winB = await waitForBundledPage(app, async (p) => {
      if (beforeSwitchB.has(p)) return false;
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ origin: string | null }> } } }).gridShell.host.get())) as { origin: string | null };
      return b.origin === daemonB.origin;
    });

    // Tile both Electron windows side-by-side in Xvfb so the recording shows both hosts.
    await app.evaluate(({ BrowserWindow }) => {
      const wins = BrowserWindow.getAllWindows();
      if (wins[0]) wins[0].setBounds({ x: 0, y: 0, width: 640, height: 800 });
      if (wins[1]) wins[1].setBounds({ x: 640, y: 0, width: 640, height: 800 });
    });

    await winB.locator('[data-page-title="shared-ws"]').click();
    const termB = winB.getByTestId(`grid-terminal-${wsB.surfaceId}`);
    await expect(termB).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await beat(winB, 600);

    // Interrupt Host A while typing into Host B, then restart Host A and verify resync.
    const stopA = daemonA.stop();
    await winB.bringToFront();
    await termB.click();
    await winB.keyboard.type("echo HOST_B_UNINTERRUPTED");
    await winB.keyboard.press("Enter");
    await stopA;
    await expect(termB.getByTestId("grid-accessible-layer")).toContainText("HOST_B_UNINTERRUPTED", {
      timeout: READY_TIMEOUT,
    });
    await beat(winB, 700);

    await daemonA.start();
    await expect(termA).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await winA.bringToFront();
    await termA.click();
    await termA.getByTestId("grid-ime-input").focus();
    await winA.keyboard.type("echo HOST_A_RESYNCED");
    await winA.keyboard.press("Enter");
    await expect(termA.getByTestId("grid-accessible-layer")).toContainText("HOST_A_RESYNCED", {
      timeout: READY_TIMEOUT,
    });
    await beat(winA, 1000);
  } finally {
    let recorderErr: unknown;
    try {
      await recorder?.stop();
    } catch (err) {
      recorderErr = err;
    }
    await closeElectronApp(app).catch(() => {});
    await Promise.all([
      daemonA.destroy().catch(() => {}),
      daemonB.destroy().catch(() => {}),
    ]);
    rmSync(profile, { recursive: true, force: true });
    if (recorderErr) throw recorderErr;
  }
});
