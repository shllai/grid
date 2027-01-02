/**
 * Shell demo: Clicking Workspaces `+` beside another linked host (`AWS`) while
 * viewing local host (`Air`) creates exactly one terminal Page on `AWS`,
 * switches to `AWS`, and focuses the new terminal across both cold (0 Pages)
 * and warm target views, then shows an actionable error without mutating `Air`
 * when `AWS` becomes unavailable (`just demo remote-host-new-page`).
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
import { launchShell } from "../e2e/_shell";
import { beat, DisplayRecorder, pace, READY_TIMEOUT, recordingPath } from "./_demo";

const BUNDLED_ORIGIN = "grid-app://ui";

let buildTmpDir: string;
let griddBin: string;

base.beforeAll(() => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-demo-remote-newpage-"));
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

base("sidebar + on another linked host creates and focuses terminal across cold, warm, and unavailable states", async () => {
  base.setTimeout(90_000);
  const daemonA = new IsolatedGridDaemon(griddBin, await allocateFreePort(), "demo-air");
  const daemonB = new IsolatedGridDaemon(griddBin, await allocateFreePort(), "demo-aws");
  const profile = mkdtempSync(join(tmpdir(), "grid-demo-remote-newpage-profile-"));

  let app: ElectronApplication | null = null;
  let recorder: DisplayRecorder | null = null;

  const fetchWorkspace = async (origin: string) => {
    const res = await fetch(`${origin}/api/grid/workspace`, {
      headers: { "X-Grid-Api-Version": "2" },
    });
    expect(res.ok).toBe(true);
    return (await res.json()).workspace as {
      host_id: string;
      page_order: string[];
      selected_page_id: string;
      pages: Record<string, { focused_tab_id: string }>;
    };
  };

  try {
    await Promise.all([daemonA.start(), daemonB.start()]);
    const original = await createGridWorkspaceViaApi(
      daemonA.origin,
      "local",
      "Local",
      daemonA.homeDir,
    );
    const hostA = original.workspaceId;
    const hostB = (await fetchWorkspace(daemonB.origin)).host_id;

    seedBundledHostsFile(profile, hostA, [
      { id: hostA, name: "Air", url: daemonA.origin },
      { id: hostB, name: "AWS", url: daemonB.origin },
    ]);

    app = await launchShell(profile, { args: ["--bundled-ui"] });
    const source = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (
          window as { gridShell: { host: { get: () => Promise<{ hostId: string }> } } }
        ).gridShell.host.get(),
      )) as { hostId: string };
      return b.hostId === hostA;
    });

    const outFile = recordingPath();
    if (outFile) {
      recorder = new DisplayRecorder(outFile);
    }

    await source.locator('[data-page-title="local"]').click();
    await expect(source.getByTestId(`grid-v2-host-section-${hostB}`)).toContainText("No Pages yet", {
      timeout: READY_TIMEOUT,
    });
    await beat(source, 700);

    // 1. Cold view: click + beside AWS while viewing Air.
    const plus = source.getByTestId(`grid-v2-host-add-page-${hostB}`);
    await plus.click();
    await expect
      .poll(async () => (await fetchWorkspace(daemonB.origin)).page_order.length, {
        timeout: READY_TIMEOUT,
      })
      .toBe(1);
    const remote1 = await fetchWorkspace(daemonB.origin);
    const tab1 = remote1.pages[remote1.selected_page_id].focused_tab_id;
    const dest = await waitForBundledPage(app, async (p) => p !== source);
    const term1 = dest.getByTestId(`grid-terminal-${tab1}`);
    await expect(term1).toBeVisible({ timeout: READY_TIMEOUT });
    await expect(dest.getByTestId(`grid-v2-tab-view-${tab1}`)).toHaveAttribute(
      "data-tab-focused",
      "true",
      { timeout: READY_TIMEOUT },
    );
    await expect(term1).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await term1.click();
    await pace(dest);
    await dest.keyboard.type("echo CREATED_ON_AWS_COLD");
    await dest.keyboard.press("Enter");
    await expect(term1.getByTestId("grid-accessible-layer")).toContainText("CREATED_ON_AWS_COLD", {
      timeout: READY_TIMEOUT,
    });
    await beat(dest, 700);

    // 2. Switch back to Air and click + beside AWS again (warm view).
    await dest.getByTestId(`grid-v2-host-btn-${hostA}`).click();
    await expect(plus).toBeVisible({ timeout: READY_TIMEOUT });
    await beat(source, 500);
    await plus.click();
    await expect
      .poll(async () => (await fetchWorkspace(daemonB.origin)).page_order.length, {
        timeout: READY_TIMEOUT,
      })
      .toBe(2);
    const remote2 = await fetchWorkspace(daemonB.origin);
    const tab2 = remote2.pages[remote2.selected_page_id].focused_tab_id;
    const term2 = dest.getByTestId(`grid-terminal-${tab2}`);
    await expect(term2).toBeVisible({ timeout: READY_TIMEOUT });
    await expect(dest.getByTestId(`grid-v2-tab-view-${tab2}`)).toHaveAttribute(
      "data-tab-focused",
      "true",
      { timeout: READY_TIMEOUT },
    );
    await expect(term2).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await term2.click();
    await pace(dest);
    await dest.keyboard.type("echo CREATED_ON_AWS_WARM");
    await dest.keyboard.press("Enter");
    await expect(term2.getByTestId("grid-accessible-layer")).toContainText("CREATED_ON_AWS_WARM", {
      timeout: READY_TIMEOUT,
    });
    await beat(dest, 700);

    // 3. Switch back to Air, stop AWS, and click + -> actionable error toast on Air, zero mutation.
    await dest.getByTestId(`grid-v2-host-btn-${hostA}`).click();
    await expect(plus).toBeVisible({ timeout: READY_TIMEOUT });
    await daemonB.stop();
    await beat(source, 400);
    await plus.click();
    await expect(source.getByTestId("toast-stack")).toContainText(
      /Cannot reach .+:.*ERR_CONNECTION_REFUSED/i,
      { timeout: READY_TIMEOUT },
    );
    expect((await fetchWorkspace(daemonA.origin)).page_order).toEqual([original.pageId]);
    await beat(source, 900);
  } finally {
    if (recorder) await recorder.stop().catch(() => {});
    if (app) await closeElectronApp(app).catch(() => {});
    await Promise.all([daemonA.destroy().catch(() => {}), daemonB.destroy().catch(() => {})]);
    rmSync(profile, { recursive: true, force: true });
  }
});
