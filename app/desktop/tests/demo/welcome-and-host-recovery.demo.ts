/**
 * Shell demo: Welcome State B (zero-host client-only launch) followed by
 * non-blocking Per-Host Recovery (`auth_required` 401 token flow) inside the
 * stage while `GridV2Sidebar` keeps healthy Host B live and clickable
 * (`just demo welcome-and-host-recovery`).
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
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-demo-welcome-rec-gridd-"));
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

base("welcome state B zero-host launch -> non-blocking auth_required recovery with live sidebar host switching", async () => {
  base.setTimeout(90_000);
  const secretToken = "demo-tok-shl248";
  const portA = await allocateFreePort();
  const portB = await allocateFreePort();
  const daemonA = new IsolatedGridDaemon(griddBin, portA, "demo-rec-a", [], {
    GRID_API_TOKEN: secretToken,
  });
  const daemonB = new IsolatedGridDaemon(griddBin, portB, "demo-rec-b");

  const emptyProfile = mkdtempSync(join(tmpdir(), "grid-demo-empty-profile-"));
  const emptyShll = mkdtempSync(join(tmpdir(), "grid-demo-empty-shll-"));
  const multiProfile = mkdtempSync(join(tmpdir(), "grid-demo-multi-profile-"));

  let app: ElectronApplication | null = null;
  let recorder: DisplayRecorder | null = null;

  try {
    await Promise.all([daemonA.start(), daemonB.start()]);

    // Create a workspace on auth-protected Host A and healthy Host B
    const wsARes0 = await fetch(`${daemonA.origin}/api/grid/workspace`, {
      headers: { Authorization: `Bearer ${secretToken}` },
    });
    const wsADoc0 = (await wsARes0.json()) as { workspace: { rev: number } };
    const createA = await fetch(`${daemonA.origin}/api/grid/pages`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Grid-Api-Version": "2",
        Authorization: `Bearer ${secretToken}`,
      },
      body: JSON.stringify({
        expected_rev: wsADoc0.workspace.rev,
        title: "auth-box",
        tab: {
          kind: "terminal",
          title: "dev",
          terminal: { spawn: { cwd: daemonA.homeDir } },
        },
      }),
    });
    expect(createA.ok).toBe(true);
    await createGridWorkspaceViaApi(daemonB.origin, "healthy-box", "Healthy Box", daemonB.homeDir);

    seedBundledHostsFile(emptyProfile, null, []);
    const ids = seedBundledHostsFile(multiProfile, "host-a", [
      { id: "host-a", name: "Host A (Auth)", url: daemonA.origin },
      { id: "host-b", name: "Host B (Live)", url: daemonB.origin },
    ]);
    const hostAId = ids["host-a"];
    const hostBId = ids["host-b"];

    // 1. Client-only zero-host Welcome State B
    app = await launchShell(emptyProfile, {
      args: ["--bundled-ui"],
      env: {
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        SHLL_HOME: emptyShll,
        PATH: "/usr/bin:/bin",
      },
    });
    const welcomePage = await findPage(app, (u) => u.startsWith(`${BUNDLED_ORIGIN}/`), READY_TIMEOUT);
    await expect(welcomePage.getByTestId("welcome-zero-hosts-title")).toBeVisible({
      timeout: READY_TIMEOUT,
    });

    const outFile = recordingPath();
    if (outFile) {
      recorder = new DisplayRecorder(outFile);
    }
    await beat(welcomePage, 1400);
    await closeElectronApp(app);
    app = null;

    // 2. Multi-host launch: Host A is 401 auth_required inside stage, sidebar keeps Host B clickable!
    app = await launchShell(multiProfile, {
      args: ["--bundled-ui"],
      env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
    });
    const pageA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get(),
      )) as { hostId: string | null };
      return b.hostId === hostAId;
    });
    await expect(pageA.getByTestId("host-recovery-title")).toHaveAttribute(
      "data-recovery-kind",
      "auth_required",
      { timeout: READY_TIMEOUT },
    );
    await expect(pageA.getByTestId("grid-sidebar")).toBeVisible();
    await beat(pageA, 1200);

    // Click healthy Host B directly in the live sidebar while Host A is auth-gated
    await pageA.getByTestId(`grid-v2-host-btn-${hostBId}`).click();
    const pageB = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get(),
      )) as { hostId: string | null };
      return b.hostId === hostBId;
    });
    await expect(pageB.locator('[data-page-title="healthy-box"]')).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    await beat(pageB, 1000);

    // Switch back to Host A via sidebar and sign in with in-memory bearer token
    await pageB.getByTestId(`grid-v2-host-btn-${hostAId}`).click();
    const pageARecover = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get(),
      )) as { hostId: string | null };
      return b.hostId === hostAId;
    });
    await expect(pageARecover.getByTestId("host-recovery-auth-form")).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    await beat(pageARecover, 600);
    await pageARecover.getByTestId("host-recovery-auth-token-input").fill(secretToken);
    await pace(pageARecover);
    await pageARecover.getByTestId("host-recovery-auth-submit").click();
    await expect(pageARecover.locator('[data-page-title="auth-box"]')).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    await beat(pageARecover, 1200);
  } finally {
    await recorder?.stop().catch(() => {});
    await closeElectronApp(app).catch(() => {});
    await daemonA.destroy().catch(() => {});
    await daemonB.destroy().catch(() => {});
    rmSync(emptyProfile, { recursive: true, force: true });
    rmSync(emptyShll, { recursive: true, force: true });
    rmSync(multiProfile, { recursive: true, force: true });
  }
});
