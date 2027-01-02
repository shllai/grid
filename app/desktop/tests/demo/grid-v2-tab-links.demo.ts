/**
 * Shell demo: `grid://open?url=...` handoff in Grid.app, normal 401 auth
 * retention on Host B, cross-host switching preserving Host A's layout, and
 * visible non-fallback error on unregistered origins (`just demo grid-v2-tab-links`).
 */

import { test as base, expect, type ElectronApplication, type Page } from "@playwright/test";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  allocateFreePort,
  buildBackendBinary,
  closeElectronApp,
  IsolatedGridDaemon,
  seedBundledHostsFile,
} from "../e2e/_bundled-two-hosts";
import { launchShell } from "../e2e/_shell";
import { beat, DisplayRecorder, pace, READY_TIMEOUT, recordingPath } from "./_demo";

const BUNDLED_ORIGIN = "grid-app://ui";

let buildTmpDir: string;
let griddBin: string;

base.beforeAll(() => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-demo-tab-handoff-gridd-"));
  griddBin = buildBackendBinary("gridd", buildTmpDir);
});

base.afterAll(() => {
  if (buildTmpDir) rmSync(buildTmpDir, { recursive: true, force: true });
});

async function createWebviewPage(
  origin: string,
  title: string,
  token?: string,
): Promise<{ pageId: string; tabId: string }> {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    "X-Grid-Api-Version": "2",
  };
  if (token) headers.Authorization = `Bearer ${token}`;
  const wsRes = await fetch(`${origin}/api/grid/workspace`, { headers });
  const wsBody = (await wsRes.json()) as { workspace: { rev: number } };
  const pageRes = await fetch(`${origin}/api/grid/pages`, {
    method: "POST",
    headers,
    body: JSON.stringify({
      expected_rev: wsBody.workspace.rev,
      title,
      tab: {
        kind: "webview",
        title: `${title} Tab`,
        webview: { url: "https://example.org/docs" },
      },
    }),
  });
  const created = (await pageRes.json()) as { page: { id: string }; tab: { id: string } };
  return { pageId: created.page.id, tabId: created.tab.id };
}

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

base("grid://open handoff cross-host with 401 auth retention and visible unregistered-origin rejection", async () => {
  base.setTimeout(90_000);
  const portA = await allocateFreePort();
  const portB = await allocateFreePort();
  const daemonA = new IsolatedGridDaemon(griddBin, portA, "demo-handoff-a");
  const daemonB = new IsolatedGridDaemon(griddBin, portB, "demo-handoff-b", [], {
    GRID_API_TOKEN: "secret-token-b",
  });
  writeFileSync(
    join(daemonA.configDir, "config.yaml"),
    'canonical_origin: "https://host-a.example.org"\n',
    "utf8",
  );
  writeFileSync(
    join(daemonB.configDir, "config.yaml"),
    'canonical_origin: "https://host-b.example.org"\n',
    "utf8",
  );
  const profile = mkdtempSync(join(tmpdir(), "grid-demo-handoff-profile-"));

  let app: ElectronApplication | null = null;
  let recorder: DisplayRecorder | null = null;

  try {
    await Promise.all([daemonA.start(), daemonB.start()]);
    await createWebviewPage(daemonA.origin, "AlphaOne");
    const pageA2 = await createWebviewPage(daemonA.origin, "AlphaTwo");
    const pageB = await createWebviewPage(daemonB.origin, "BetaOne", "secret-token-b");

    seedBundledHostsFile(profile, "host-a", [
      {
        id: "host-a",
        name: "Host A",
        url: daemonA.origin,
        canonicalUrl: "https://host-a.example.org",
      },
      {
        id: "host-b",
        name: "Host B",
        url: daemonB.origin,
        canonicalUrl: "https://host-b.example.org",
      },
    ]);

    app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
    });

    const winA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get(),
      )) as { hostId: string | null };
      return b.hostId === "host-a";
    });
    const outFile = recordingPath();
    if (outFile) recorder = new DisplayRecorder(outFile);

    await winA.evaluate(async (tabPath) => {
      await (window as { gridShell: { hosts: { openPath: (id: string, p: string) => Promise<unknown> } } }).gridShell.hosts.openPath("host-a", tabPath);
    }, `/${pageA2.tabId}`);
    await expect(winA.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      pageA2.tabId,
      { timeout: READY_TIMEOUT },
    );
    await beat(winA, 700);

    // Trigger grid://open targeting token-protected Host B
    await app.evaluate(({ app: electronApp }, rawUrl) => {
      electronApp.emit("open-url", { preventDefault: () => {} }, rawUrl);
    }, `grid://open?url=${encodeURIComponent(`https://host-b.example.org/${pageB.tabId}`)}`);

    const winB = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get(),
      )) as { hostId: string | null };
      return b.hostId === "host-b";
    });
    await expect(winB.getByTestId("host-recovery-auth-form")).toBeVisible({ timeout: READY_TIMEOUT });
    await beat(winB, 600);
    await winB.getByTestId("host-recovery-auth-token-input").fill("secret-token-b");
    await pace(winB);
    await winB.getByTestId("host-recovery-auth-submit").click();
    await expect(winB.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      pageB.tabId,
      { timeout: READY_TIMEOUT },
    );
    await beat(winB, 700);

    // Emit unregistered origin -> visible error banner without fallback
    await app.evaluate(({ app: electronApp }, rawUrl) => {
      electronApp.emit("open-url", { preventDefault: () => {} }, rawUrl);
    }, `grid://open?url=${encodeURIComponent(`https://unregistered.example.org/${pageA2.tabId}`)}`);
    await expect(winB.getByTestId("grid-v2-deeplink-error")).toHaveAttribute(
      "data-error-reason",
      "unregistered_origin",
      { timeout: READY_TIMEOUT },
    );
    await beat(winB, 900);
  } finally {
    await recorder?.stop().catch(() => {});
    await closeElectronApp(app).catch(() => {});
    await Promise.all([
      daemonA.destroy().catch(() => {}),
      daemonB.destroy().catch(() => {}),
    ]);
    rmSync(profile, { recursive: true, force: true });
  }
});
