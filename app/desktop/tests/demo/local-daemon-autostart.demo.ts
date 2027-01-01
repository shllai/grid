/**
 * Shell demo: Client-only offline `/workspace` launch with single top-bar chrome
 * followed by `Grid.app` launch with local supervised `gridd` stopped — showing
 * non-blocking auto-start and seamless attachment of the local workspace without
 * manual `Start Local Server` clicks.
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
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-demo-autostart-gridd-"));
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

base("single-bar offline /workspace boot -> auto-start local supervised gridd -> workspace ready", async () => {
  base.setTimeout(90_000);
  const port = await allocateFreePort();
  const daemon = new IsolatedGridDaemon(griddBin, port, "demo-autostart");
  const clientOnlyProfile = mkdtempSync(join(tmpdir(), "grid-demo-client-only-"));
  const emptyShll = mkdtempSync(join(tmpdir(), "grid-demo-empty-shll-"));
  const autoProfile = mkdtempSync(join(tmpdir(), "grid-demo-autostart-profile-"));
  const stubShll = mkdtempSync(join(tmpdir(), "grid-demo-autostart-shll-"));

  seedBundledHostsFile(clientOnlyProfile, null, []);
  seedBundledHostsFile(autoProfile, null, []);

  let app: ElectronApplication | null = null;
  let recorder: DisplayRecorder | null = null;

  try {
    // Seed a local workspace, then stop gridd before launch.
    await daemon.start();
    const ws = await createGridWorkspaceViaApi(daemon.origin, "local-dev", "Local Dev", daemon.homeDir);
    await daemon.stop();

    const stubBinDir = join(stubShll, "bin");
    createSupervisedGriddStub(daemon, stubBinDir, {
      initialRegistered: true,
      stoppedClassification: "idle",
      stoppedSummary: "gridd is stopped",
    });

    // 1. Client-only launch (no local gridd) -> boots straight to /workspace with single top bar.
    app = await launchShell(clientOnlyProfile, {
      args: ["--bundled-ui"],
      env: {
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        SHLL_HOME: emptyShll,
        PATH: "/usr/bin:/bin",
      },
    });
    const offlinePage = await findPage(app, (url) => url.startsWith(`${BUNDLED_ORIGIN}/`), READY_TIMEOUT);
    await expect(offlinePage.getByTestId("shell-titlebar-strip")).toBeVisible({ timeout: READY_TIMEOUT });

    const outFile = recordingPath();
    if (outFile) {
      recorder = new DisplayRecorder(outFile);
    }
    await beat(offlinePage, 1500);
    await closeElectronApp(app);
    app = null;

    // 2. Launch with stopped local supervised gridd -> auto-starts asynchronously & attaches workspace.
    app = await launchShell(autoProfile, {
      args: ["--bundled-ui"],
      env: {
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        SHLL_HOME: stubShll,
        PATH: `${stubBinDir}:/usr/bin:/bin`,
      },
    });
    const connectedPage = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ origin: string | null }> } } }).gridShell.host.get(),
      )) as { origin: string | null };
      return b.origin === daemon.origin;
    });
    await expect(connectedPage.locator('[data-page-title="local-dev"]')).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    await beat(connectedPage, 800);
    await connectedPage.locator('[data-page-title="local-dev"]').click();
    const term = connectedPage.getByTestId(`grid-terminal-${ws.surfaceId}`);
    await expect(term).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await beat(connectedPage, 1200);
  } finally {
    await recorder?.stop().catch(() => {});
    await closeElectronApp(app).catch(() => {});
    await daemon.destroy().catch(() => {});
    rmSync(clientOnlyProfile, { recursive: true, force: true });
    rmSync(emptyShll, { recursive: true, force: true });
    rmSync(autoProfile, { recursive: true, force: true });
    rmSync(stubShll, { recursive: true, force: true });
  }
});
