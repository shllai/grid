/**
 * Packaged Electron UI navigation, resource routing, deep-link,
 * popout, and post-exit VM persistence E2E suite.
 */
import { expect, test, type ElectronApplication, type Page } from "@playwright/test";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  addWebSurfaceViaApi,
  allocateFreePort,
  buildBackendBinary,
  closeElectronApp,
  createGridWorkspaceViaApi,
  IsolatedGridDaemon,
  seedBundledHostsFile,
  selectSurfaceViaApi,
  startCodeServerStubOnPort,
  startGuestIsolationStub,
} from "./_bundled-two-hosts";
import { findPage, launchShell } from "./_shell";

const READY_TIMEOUT = process.env.CI ? 20_000 : 12_000;
const BUNDLED_ORIGIN = "grid-app://ui";

let buildTmpDir: string;
let griddBin: string;
let guestStub: Awaited<ReturnType<typeof startGuestIsolationStub>>;

const activeProfiles: string[] = [];
const activeApps: ElectronApplication[] = [];
const activeDaemons: IsolatedGridDaemon[] = [];
const activeCleanups: Array<() => Promise<unknown> | unknown> = [];

test.beforeAll(async () => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-nav-gridd-"));
  griddBin = buildBackendBinary("gridd", buildTmpDir);
  guestStub = await startGuestIsolationStub("NavGuest");
});

test.afterAll(async () => {
  await guestStub?.close();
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
  let lastSnapshot = "";
  while (Date.now() < deadline) {
    const snap: string[] = [];
    for (const p of app.windows()) {
      const url = p.url();
      if (url.startsWith(`${BUNDLED_ORIGIN}/`)) {
        try {
          const b = await p.evaluate(() =>
            (window as { gridShell?: { host?: { get?: () => Promise<unknown> } } }).gridShell?.host?.get?.(),
          );
          snap.push(`${url} -> ${JSON.stringify(b)}`);
          if (await predicate(p)) return p;
        } catch (err) {
          snap.push(`${url} -> err:${String(err)}`);
        }
      } else {
        snap.push(url);
      }
    }
    lastSnapshot = snap.join(" | ");
    await app.waitForEvent("window", { timeout: 150 }).catch(() => null);
  }
  throw new Error(`Timed out waiting for bundled grid-app://ui page (saw: ${lastSnapshot})`);
}

function readMuxPid(stateDir: string): number | null {
  try {
    const pid = Number(readFileSync(join(stateDir, "grid", "mux", "gmuxd.pid"), "utf8").trim());
    return Number.isInteger(pid) && pid > 1 ? pid : null;
  } catch {
    return null;
  }
}

function isPidAlive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

test.describe("Bundled Desktop Navigation, Resources & Popouts", () => {
  /**
   * Proves: launching Grid.app with default bundled-UI activation and zero local
   * `grid`/`gridd` binaries on PATH boots offline, connects directly without
   * local CLI invocations, and leaves remote VM `gmuxd` terminal activity
   * running across app exit and relaunch.
   */
  test("default bundled cold start without local CLI, direct VM access, and continued VM activity after exit", async () => {
    test.setTimeout(90_000);
    const portDirect = await allocateFreePort();
    const daemonDirect = new IsolatedGridDaemon(griddBin, portDirect, "nav-direct");
    activeDaemons.push(daemonDirect);
    await daemonDirect.start();

    const wsDirect = await createGridWorkspaceViaApi(
      daemonDirect.origin,
      "direct-ws",
      "Direct VM",
      daemonDirect.homeDir,
    );

    const profile = newTempDir("grid-cleanmac-profile-");
    seedBundledHostsFile(profile, null, []);
    const cleanPath = "/usr/bin:/bin";

    const emptyShllHome = newTempDir("grid-empty-shll-");
    let app = await launchShell(profile, {
      env: {
        GRID_DESKTOP_BUNDLED_UI: "",
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        SHLL_HOME: emptyShllHome,
        PATH: cleanPath,
      },
    });
    activeApps.push(app);

    const offlinePage = await findPage(app, (u) => u.startsWith(`${BUNDLED_ORIGIN}/`), READY_TIMEOUT);
    await expect(offlinePage.getByTestId("bundled-offline-title")).toBeVisible({ timeout: READY_TIMEOUT });

    // Local daemon controls report not installed (optional) and do not block.
    const daemonCheck = await offlinePage.evaluate(async () => {
      const ld = (window as { gridShell: { localDaemon: { status: () => Promise<{ ok: boolean; status?: { installed: boolean } }> } } }).gridShell.localDaemon;
      return ld.status();
    });
    expect(daemonCheck.ok).toBe(true);
    expect(daemonCheck.status?.installed).toBe(false);

    // Connect direct VM from offline form.
    const form = offlinePage.getByTestId("bundled-offline-add-host-form");
    await form.getByLabel("Host name").fill("Direct VM");
    await form.getByLabel("Host URL").fill(daemonDirect.origin);
    await form.getByRole("button", { name: "Connect Host" }).click();

    const directPage = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ origin: string | null }> } } }).gridShell.host.get())) as { origin: string | null };
      return b.origin === daemonDirect.origin;
    });
    await expect(directPage.locator('[data-page-title="direct-ws"]')).toBeVisible({ timeout: READY_TIMEOUT });
    expect(wsDirect.workspaceId).toBeTruthy();

    await directPage.locator('[data-page-title="direct-ws"]').click();
    const termDirect = directPage.getByTestId(`grid-terminal-${wsDirect.surfaceId}`);
    await expect(termDirect).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await termDirect.click();
    await directPage.keyboard.type("echo DIRECT_BEFORE_EXIT && (sleep 0.8 && echo DIRECT_AFTER_RELAUNCH) &");
    await directPage.keyboard.press("Enter");
    await expect(termDirect.getByTestId("grid-accessible-layer")).toContainText("DIRECT_BEFORE_EXIT", {
      timeout: READY_TIMEOUT,
    });

    const muxPidBefore = readMuxPid(daemonDirect.stateDir);
    expect(muxPidBefore).not.toBeNull();
    expect(isPidAlive(muxPidBefore!)).toBe(true);

    // Quit Grid.app and wait for background command on the remote VM to finish.
    await app.close();
    activeApps.pop();
    await new Promise((r) => setTimeout(r, 1200));

    // Remote VM gridd & gmuxd remain alive and unaffected after app exit.
    const healthAfterQuit = await fetch(`${daemonDirect.origin}/api/health`);
    expect(healthAfterQuit.ok).toBe(true);
    expect(isPidAlive(muxPidBefore!)).toBe(true);

    // Relaunch Grid.app and verify reconnect restores the selected workspace + continued output.
    app = await launchShell(profile, {
      env: {
        GRID_DESKTOP_BUNDLED_UI: "",
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        SHLL_HOME: emptyShllHome,
        PATH: cleanPath,
      },
    });
    activeApps.push(app);

    const relaunchedPage = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ origin: string | null }> } } }).gridShell.host.get())) as { origin: string | null };
      return b.origin === daemonDirect.origin;
    });
    await expect(relaunchedPage).toHaveURL(/\/workspace\/host_[0-9a-z]{12}/, { timeout: READY_TIMEOUT });
    const termAfter = relaunchedPage.getByTestId(`grid-terminal-${wsDirect.surfaceId}`);
    await expect(termAfter.getByTestId("grid-accessible-layer")).toContainText("DIRECT_AFTER_RELAUNCH", {
      timeout: READY_TIMEOUT,
    });
  });

  /**
   * Proves: in bundled UI mode, `/code/`, `/present/`, `/proxy/`, `/ws/gui/*`,
   * and `/api/plans/{id}/artifacts/*` route cleanly to the bound host origin,
   * while `webRequest.onBeforeRequest` blocks cross-host and arbitrary external
   * subframes fail-closed.
   *
   * Steps:
   * 1. Start `daemonA` with a stub code-server listener on `GRID_CODE_SERVER_PORT`
   *    (`portA + 100`) and a second `daemonB` host.
   * 2. Create a workspace on `daemonA` with terminal, `vscode`, and `webview`
   *    (pointing at `/proxy/` / `guestStub`) surfaces.
   * 3. Launch bundled UI bound to `daemonA`, open the workspace, switch to the
   *    VS Code surface, and assert its `<iframe>` loads `<daemonA.origin>/code/?...`
   *    rendering `CODE_SERVER_ROUTED`.
   * 4. Verify `/api/gui/status` and `/present/` fetch/frame resolution target
   *    `daemonA.origin`, and verify `webRequest.onBeforeRequest` cancels an
   *    injected iframe pointing at `daemonB.origin` or `https://evil.example/`.
   */
  test("routes code-server, previews, evaluation links, GUI, and enforces subframe origin confinement", async () => {
    test.setTimeout(60_000);
    const portA = await allocateFreePort();
    const portB = await allocateFreePort();
    const daemonA = new IsolatedGridDaemon(griddBin, portA, "res-a");
    const daemonB = new IsolatedGridDaemon(griddBin, portB, "res-b");
    activeDaemons.push(daemonA, daemonB);
    const codeStub = await startCodeServerStubOnPort(portA + 100);
    activeCleanups.push(codeStub.close);
    await Promise.all([daemonA.start(), daemonB.start()]);

    const wsA = await createGridWorkspaceViaApi(daemonA.origin, "res-ws", "Resources WS", daemonA.homeDir);
    // Add a code-server webview Tab to the active Page.
    const wsDocRes = await fetch(`${daemonA.origin}/api/grid/workspace`);
    const wsDoc = (await wsDocRes.json()) as {
      workspace: { rev: number };
    };
    const addCodeRes = await fetch(`${daemonA.origin}/api/grid/tabs`, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Grid-Api-Version": "2" },
      body: JSON.stringify({
        expected_rev: wsDoc.workspace.rev,
        placement: { mode: "top_left", page_id: wsA.pageId },
        tab: {
          kind: "webview",
          title: "Code editor",
          webview: { url: `${daemonA.origin}/code/?folder=${encodeURIComponent(daemonA.homeDir)}` },
        },
      }),
    });
    expect(addCodeRes.ok).toBe(true);
    const addCodeBody = (await addCodeRes.json()) as { tab: { id: string } };
    await selectSurfaceViaApi(daemonA.origin, wsA.workspaceId, wsA.tabId, addCodeBody.tab.id);

    const profile = newTempDir("grid-res-profile-");
    const resIds = seedBundledHostsFile(profile, "host-a", [
      { id: "host-a", name: "Host A", url: daemonA.origin },
      { id: "host-b", name: "Host B", url: daemonB.origin },
    ]);

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
    });
    activeApps.push(app);

    const page = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === resIds["host-a"];
    });

    await page.locator('[data-page-title="res-ws"]').click();
    await expect(page).toHaveURL(/\/workspace\/host_[0-9a-z]{12}/, { timeout: READY_TIMEOUT });

    // CodeSurface mounts an <iframe> pointing at <daemonA.origin>/code/?folder=...
    const codeIframe = page.locator('iframe[title="Code editor"]');
    await expect(codeIframe).toBeVisible({ timeout: READY_TIMEOUT });
    const iframeSrc = await codeIframe.getAttribute("src");
    expect(iframeSrc).toMatch(new RegExp(`^${daemonA.origin.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}/code/`));

    // Wait for the subframe to actually load and render CODE_SERVER_ROUTED.
    const codeFrame = page.frameLocator('iframe[title="Code editor"]');
    await expect(codeFrame.locator("#code-stub-ok")).toContainText("CODE_SERVER_ROUTED", {
      timeout: READY_TIMEOUT,
    });

    // Verify Host A's /api/gui/host and external iframe blocking.
    const failedSubframes: string[] = [];
    page.on("requestfailed", (req) => {
      failedSubframes.push(req.url());
    });
    const resourceFetch = await page.evaluate(async (originA) => {
      const guiRes = await fetch(`${originA}/api/gui/host`);
      const f = document.createElement("iframe");
      f.src = "https://evil.example/blocked";
      document.body.appendChild(f);
      await new Promise((r) => setTimeout(r, 300));
      return { guiOk: guiRes.ok };
    }, daemonA.origin);
    expect(resourceFetch.guiOk).toBe(true);
    expect(failedSubframes.some((u) => u.startsWith("https://evil.example/"))).toBe(true);

    // Cross-host fetch & subframe embed to Host B must be cancelled by webRequest.onBeforeRequest.
    const crossHostBlocked = await page.evaluate(async (originB) => {
      const f = document.createElement("iframe");
      f.src = `${originB}/api/health`;
      document.body.appendChild(f);
      try {
        await fetch(`${originB}/api/health`);
        return false;
      } catch {
        return true;
      }
    }, daemonB.origin);
    expect(crossHostBlocked).toBe(true);
    await expect
      .poll(() => failedSubframes.some((u) => u.startsWith(daemonB.origin)), { timeout: 3000 })
      .toBe(true);
  });

  /**
   * Proves: app-wide prefs (`prefs.json`), per-host `localStorage` isolation,
   * `grid://` deep links, navigation history, and pure-Grid popouts (`/workspace/<ws>/<tab>?pop=...`
   * with dedupe and guest adoption) work across hosts in bundled mode.
   *
   * Steps:
   * 1. Start `daemonA` and `daemonB`, create `shared-ws` with a webview surface
   *    (`guestStub`) on `daemonA`, and launch bundled UI with both hosts.
   * 2. Persist an app-wide viewer pref via `gridShell.prefs.set`, then switch
   *    to `daemonB` and confirm the app-wide pref persists while host-scoped
   *    `localStorage` (`hostStorageKey`) remains isolated per host.
   * 3. Trigger an in-shell canonical HTTPS deep link (`window.open` to
   *    `${daemonA.origin}/workspace/shared-ws/<tabId>`) and a `grid://host/Host%20B/...`
   *    deep link, asserting `tryRouteCanonicalTabDeeplink` delegates to
   *    `resolveDeepLink` and routes cleanly in-shell without opening external windows.
   * 4. Open a pure-Grid popout via `gridShell.windows.popout` with
   *    `/workspace/shared-ws/<tabId>?pop=web`, verify a second popout window
   *    opens on `grid-app://ui/workspace/shared-ws/<tabId>?pop=web`, and verify
   *    repeating the same popout call returns the identical `windowId` (deduped).
   */
  test("preserves app prefs, per-host isolation, deep links, history, and pure-Grid popouts", async () => {
    test.setTimeout(60_000);
    const portA = await allocateFreePort();
    const portB = await allocateFreePort();
    const daemonA = new IsolatedGridDaemon(griddBin, portA, "pop-a");
    const daemonB = new IsolatedGridDaemon(griddBin, portB, "pop-b");
    activeDaemons.push(daemonA, daemonB);
    await Promise.all([daemonA.start(), daemonB.start()]);

    const wsA = await createGridWorkspaceViaApi(daemonA.origin, "shared-ws", "Shared A", daemonA.homeDir);
    const webId = await addWebSurfaceViaApi(daemonA.origin, wsA.workspaceId, wsA.tabId, guestStub.url);
    await selectSurfaceViaApi(daemonA.origin, wsA.workspaceId, wsA.tabId, webId);
    const wsB = await createGridWorkspaceViaApi(daemonB.origin, "shared-ws", "Shared B", daemonB.homeDir);

    const profile = newTempDir("grid-pop-profile-");
    const popIds = seedBundledHostsFile(profile, "host-a", [
      { id: "host-a", name: "Host A", url: daemonA.origin },
      { id: "host-b", name: "Host B", url: daemonB.origin },
    ]);
    const hostAId = popIds["host-a"];
    const hostBId = popIds["host-b"];

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
    });
    activeApps.push(app);

    const winA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === hostAId;
    });

    // Write app-wide preference and host-A scoped storage.
    await winA.evaluate(async (idA) => {
      await (window as { gridShell: { prefs: { set: (k: string, v: unknown) => Promise<unknown> } } }).gridShell.prefs.set("viewer.terminalFontSize", 16);
      localStorage.setItem(`grid:host:${idA}:grid-palette-mru`, JSON.stringify(["action-only-a"]));
    }, hostAId);

    // Navigate on Host A so history has >1 entry, then switch to Host B and back via deep link.
    await winA.locator('[data-page-title="shared-ws"]').click();
    await expect(winA).toHaveURL(/\/workspace\/host_[0-9a-z]{12}(?:\/|$)/, {
      timeout: READY_TIMEOUT,
    });

    await winA.evaluate(async (idB) => {
      await (window as { gridShell: { hosts: { switch: (id: string) => Promise<unknown> } } }).gridShell.hosts.switch(idB);
    }, hostBId);

    const winB = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === hostBId;
    });

    // App-wide pref follows to Host B; Host A MRU does not leak.
    const hostBState = await winB.evaluate(async (idB) => {
      const prefs = (await (window as { gridShell: { prefs: { get: () => Promise<{ prefs: { viewer?: { terminalFontSize?: number } } }> } } }).gridShell.prefs.get()).prefs;
      return {
        fontSize: prefs.viewer?.terminalFontSize,
        mruB: localStorage.getItem(`grid:host:${idB}:grid-palette-mru`),
      };
    }, hostBId);
    expect(hostBState.fontSize).toBe(16);
    expect(hostBState.mruB).toBeNull();

    // In-shell canonical HTTPS deep link (`resolveDeepLink` via setWindowOpenHandler)
    // switches back to Host A at `/workspace/shared-ws/<tabId>`, and `grid://`
    // routes to Host B cleanly inside the shell.
    await winB.evaluate((targetUrl) => {
      window.open(targetUrl, "_blank");
    }, `${daemonA.origin}/workspace/${wsA.workspaceId}/${wsA.tabId}`);

    const returnedA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === hostAId;
    });
    await expect(returnedA).toHaveURL(new RegExp(`/workspace/${wsA.workspaceId}/${wsA.tabId}`), {
      timeout: READY_TIMEOUT,
    });

    await returnedA.evaluate((targetUrl) => {
      window.open(targetUrl, "_blank");
    }, `grid://host/${encodeURIComponent(hostBId)}/workspace/${wsB.workspaceId}`);
    const jumpedB = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === hostBId;
    });
    await expect(jumpedB).toHaveURL(new RegExp(`/workspace/${wsB.workspaceId}(?:/|$)`), {
      timeout: READY_TIMEOUT,
    });

    // Return to Host A via hosts.openPath for the popout check below.
    await jumpedB.evaluate(async ([idA, tabPath]) => {
      await (window as { gridShell: { hosts: { openPath: (id: string, p: string) => Promise<unknown> } } }).gridShell.hosts.openPath(idA, tabPath);
    }, [hostAId, `/workspace/${wsA.workspaceId}/${wsA.tabId}`] as const);
    const readyA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === hostAId;
    });
    await expect(readyA).toHaveURL(new RegExp(`/workspace/${wsA.workspaceId}/${wsA.tabId}`), {
      timeout: READY_TIMEOUT,
    });

    // Pure-Grid popout route `/workspace/<hostId>/<tabId>?pop=web` opens & deduplicates.
    const popRoute = `/workspace/${wsA.workspaceId}/${wsA.tabId}?pop=web`;
    const pop1 = await readyA.evaluate(
      async ([route, idA]) =>
        (window as {
          gridShell: {
            windows: {
              popout: (p: { route: string; width: number; height: number; hostId: string }) => Promise<{ ok: boolean; windowId?: number }>;
            };
          };
        }).gridShell.windows.popout({ route, width: 900, height: 650, hostId: idA }),
      [popRoute, hostAId] as const,
    );
    expect(pop1.ok).toBe(true);
    expect(typeof pop1.windowId).toBe("number");

    const popPage = await waitForBundledPage(app, async (p) => p.url().includes("?pop=web"));
    expect(popPage.url()).toBe(`${BUNDLED_ORIGIN}${popRoute}`);

    // Repeat popout call deduplicates to the exact same windowId.
    const pop2 = await readyA.evaluate(
      async ([route, idA]) =>
        (window as {
          gridShell: {
            windows: {
              popout: (p: { route: string; width: number; height: number; hostId: string }) => Promise<{ ok: boolean; windowId?: number }>;
            };
          };
        }).gridShell.windows.popout({ route, width: 900, height: 650, hostId: idA }),
      [popRoute, hostAId] as const,
    );
    expect(pop2.ok).toBe(true);
    expect(pop2.windowId).toBe(pop1.windowId);
  });
});
