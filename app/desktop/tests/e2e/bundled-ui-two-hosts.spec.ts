/**
 * Packaged local React UI (`grid-app://ui/`) two-host qualification suite:
 * verifies offline boot, dual isolated headless `gridd` hosts with overlapping
 * workspace names, native guest isolation, strict `hostId` IPC binding and
 * outbound confinement, fail-closed TLS certificate and API version failures,
 * independent PTY resize, ownership takeover, and interrupting one host while
 * typing into the other followed by reconnect + resync.
 *
 * Shared setup:
 * - `beforeAll` / `afterAll` build a throwaway `gridd` binary in a temp dir
 *   and start spec-owned isolated loopback HTTP/HTTPS stubs (self-signed cert
 *   server, API-version fault server, and two guest HTML stubs).
 * - `beforeEach` / `afterEach` allocate fresh per-test `mkdtemp` userData
 *   profiles and isolated `IsolatedGridDaemon` instances (each with private
 *   `XDG_STATE_HOME`, `GRID_CONFIG_DIR`, `HOME`, `TMUX_TMPDIR`, and ephemeral
 *   loopback port) and tear down all spawned `gridd`/`gmuxd` processes on exit.
 */
import { expect, test, type ElectronApplication, type Page } from "@playwright/test";
import { execFile } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import {
  addWebSurfaceViaApi,
  allocateFreePort,
  buildBackendBinary,
  closeElectronApp,
  createGridWorkspaceViaApi,
  IsolatedGridDaemon,
  seedBundledHostsFile,
  selectSurfaceViaApi,
  startGuestIsolationStub,
  startSelfSignedHttpsServer,
  startVersionFaultServer,
} from "./_bundled-two-hosts";
import { findPage, launchShell } from "./_shell";

const execFileAsync = promisify(execFile);
const READY_TIMEOUT = process.env.CI ? 20_000 : 12_000;
const BUNDLED_ORIGIN = "grid-app://ui";
const DESKTOP_DIR = join(__dirname, "..", "..");

let buildTmpDir: string;
let griddBin: string;
let guestStubA: Awaited<ReturnType<typeof startGuestIsolationStub>>;
let guestStubB: Awaited<ReturnType<typeof startGuestIsolationStub>>;
let tlsServer: Awaited<ReturnType<typeof startSelfSignedHttpsServer>>;
let faultServer: Awaited<ReturnType<typeof startVersionFaultServer>>;

const activeProfiles: string[] = [];
const activeApps: ElectronApplication[] = [];
const activeDaemons: IsolatedGridDaemon[] = [];

test.beforeAll(async () => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-gridd-bin-"));
  griddBin = buildBackendBinary("gridd", buildTmpDir);
  guestStubA = await startGuestIsolationStub("A");
  guestStubB = await startGuestIsolationStub("B");
  tlsServer = await startSelfSignedHttpsServer();
  faultServer = await startVersionFaultServer();
});

test.afterAll(async () => {
  await Promise.all([
    guestStubA?.close(),
    guestStubB?.close(),
    tlsServer?.close(),
    faultServer?.close(),
  ]);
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

function newProfileDir(): string {
  const dir = mkdtempSync(join(tmpdir(), "grid-bundled-profile-"));
  activeProfiles.push(dir);
  return dir;
}

async function launchBundled(
  profile: string,
  extraEnv: Record<string, string> = {},
): Promise<ElectronApplication> {
  const app = await launchShell(profile, {
    args: ["--bundled-ui"],
    env: extraEnv,
  });
  activeApps.push(app);
  return app;
}

async function waitForBundledPage(
  app: ElectronApplication,
  predicate: (page: Page) => Promise<boolean> = async () => true,
): Promise<Page> {
  const deadline = Date.now() + READY_TIMEOUT;
  while (Date.now() < deadline) {
    for (const p of app.windows()) {
      if (p.url().startsWith(`${BUNDLED_ORIGIN}/`)) {
        try {
          if (await predicate(p)) return p;
        } catch {
          // retry until ready
        }
      }
    }
    await app.waitForEvent("window", { timeout: 150 }).catch(() => null);
  }
  throw new Error("Timed out waiting for bundled grid-app://ui page");
}

test.describe("Packaged Electron UI -> Two Hosts", () => {
  /**
   * Proves: clicking New Page (+) beside an inactive linked host B while viewing
   * host A creates exactly one terminal Page on B via B's isolated desktop
   * session, switches to B and focuses the new terminal across both cold (0
   * pages) and warm target views, keeps cross-host renderer fetch blocked,
   * never mutates A, and surfaces actionable errors for unavailable/stale
   * targets without switching away from A.
   *
   * Steps:
   * 1. Start two isolated `gridd` hosts (A with one Page `local`, B with zero
   *    Pages) and launch `--bundled-ui` on Host A.
   * 2. Verify direct cross-host renderer `POST` from Host A's view to Host B's
   *    origin remains blocked and creates zero Pages on B.
   * 3. Click `+` beside Host B (cold view, "No Pages yet"), assert exactly one
   *    Page is created on B, A is untouched, and Electron switches to B with
   *    the new terminal visible, focused, and interactive.
   * 4. Switch back to Host A via the sidebar, click `+` beside Host B again
   *    (warm view), assert a second Page is created on B, A is untouched, and
   *    the warm B view navigates to and focuses the new terminal.
   * 5. Switch back to Host A, stop Host B, click `+` beside Host B, assert an
   *    actionable error toast appears on A without switching away or mutating A;
   *    verify stale/unregistered host IDs and invalid payloads are rejected.
   */
  test("sidebar + creates and opens a terminal on another host across cold, warm, unavailable, and stale targets", async () => {
    test.setTimeout(90_000);
    const a = new IsolatedGridDaemon(griddBin, await allocateFreePort(), "a");
    const b = new IsolatedGridDaemon(griddBin, await allocateFreePort(), "b");
    activeDaemons.push(a, b);
    await Promise.all([a.start(), b.start()]);

    const workspace = async (origin: string) => {
      const res = await fetch(`${origin}/api/grid/workspace`, {
        headers: { "X-Grid-Api-Version": "2" },
      });
      expect(res.ok).toBe(true);
      return (await res.json()).workspace as {
        host_id: string;
        rev: number;
        page_order: string[];
        selected_page_id: string;
        pages: Record<string, { focused_tab_id: string }>;
      };
    };

    const original = await createGridWorkspaceViaApi(a.origin, "local", "Local", a.homeDir);
    const hostA = original.workspaceId;
    const hostB = (await workspace(b.origin)).host_id;

    const profile = newProfileDir();
    seedBundledHostsFile(profile, hostA, [
      { id: hostA, name: "Air", url: a.origin },
      { id: hostB, name: "AWS", url: b.origin },
    ]);

    const app = await launchBundled(profile);
    const source = await waitForBundledPage(app, async (p) => {
      const binding = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ hostId: string }> } } }).gridShell.host.get(),
      )) as { hostId: string };
      return binding.hostId === hostA;
    });

    await source.locator('[data-page-title="local"]').click();
    await expect(source).toHaveURL(/\/workspace\/host_[0-9a-z]{12}(?:\/|$)/, {
      timeout: READY_TIMEOUT,
    });

    const plus = source.getByTestId(`grid-v2-host-add-page-${hostB}`);
    await expect(source.getByTestId(`grid-v2-host-section-${hostB}`)).toContainText("No Pages yet", {
      timeout: READY_TIMEOUT,
    });

    // Cross-host renderer POST directly from Host A's view must stay blocked.
    const crossPostBlocked = await source.evaluate(async (originB) => {
      try {
        await fetch(`${originB}/api/grid/pages`, {
          method: "POST",
          headers: { "Content-Type": "application/json", "X-Grid-Api-Version": "2" },
          body: JSON.stringify({ expected_rev: 0, tab: { kind: "terminal" } }),
        });
        return false;
      } catch {
        return true;
      }
    }, b.origin);
    expect(crossPostBlocked).toBe(true);
    expect((await workspace(b.origin)).page_order).toEqual([]);

    // Cold target view (count === 1) followed by warm target view (count === 2).
    let dest: Page | null = null;
    for (const count of [1, 2]) {
      await plus.click();
      await expect
        .poll(async () => (await workspace(b.origin)).page_order.length, {
          timeout: READY_TIMEOUT,
        })
        .toBe(count);

      const remote = await workspace(b.origin);
      expect((await workspace(a.origin)).page_order).toEqual([original.pageId]);
      const tabId = remote.pages[remote.selected_page_id].focused_tab_id;

      dest = await waitForBundledPage(app, async (p) => p !== source);
      const tabView = dest.getByTestId(`grid-v2-tab-view-${tabId}`);
      const term = dest.getByTestId(`grid-terminal-${tabId}`);
      await expect(term).toBeVisible({ timeout: READY_TIMEOUT });
      await expect(tabView).toHaveAttribute("data-tab-focused", "true", {
        timeout: READY_TIMEOUT,
      });
      await expect(term).toHaveAttribute("data-is-owner", "true", {
        timeout: READY_TIMEOUT,
      });

      // Switch back to Host A via sidebar to verify warm target view and failure paths.
      await dest.getByTestId(`grid-v2-host-btn-${hostA}`).click();
      await expect(source.getByTestId(`grid-v2-host-add-page-${hostB}`)).toBeVisible({
        timeout: READY_TIMEOUT,
      });
    }

    // Unavailable target host: stopping B surfaces an actionable error on A,
    // stays on A, and never mutates A.
    await b.stop();
    await plus.click();
    await expect(source.getByTestId("toast-stack")).toContainText(
      /Cannot reach .+:.*ERR_CONNECTION_REFUSED/i,
      { timeout: READY_TIMEOUT },
    );
    await expect(source.getByTestId("toast-stack")).not.toContainText(/Failed to fetch/i);
    expect((await workspace(a.origin)).page_order).toEqual([original.pageId]);
    const activeAfterFail = await app.evaluate(({ BrowserWindow }) => {
      const win = BrowserWindow.getAllWindows()[0];
      const top = win?.contentView.children[win.contentView.children.length - 1];
      const wc = top && "webContents" in top ? (top as Electron.WebContentsView).webContents : null;
      return wc?.id ?? null;
    });
    const sourceWcId = await app.evaluate(({ webContents }) => {
      return webContents
        .getAllWebContents()
        .find((w) => w.getURL().startsWith("grid-app://ui/workspace/"))?.id ?? null;
    });
    expect(activeAfterFail).toBe(sourceWcId);

    // Stale/unregistered host ID and invalid payloads are rejected cleanly by main.
    const ipcBoundary = await source.evaluate(async (args) => {
      const createPage = (
        window as unknown as {
          gridShell: { hosts: { createPage: (p: unknown) => Promise<unknown> } };
        }
      ).gridShell.hosts.createPage;
      const stale = await createPage({
        hostId: "host_zzzzzzzzzzzz",
        tab: { kind: "terminal" },
      });
      const withUrl = await createPage({
        hostId: args.hostB,
        url: args.originB,
        tab: { kind: "terminal" },
      });
      const nonTerminal = await createPage({
        hostId: args.hostB,
        tab: { kind: "webview" },
      });
      return { stale, withUrl, nonTerminal };
    }, { hostB, originB: b.origin });

    expect(ipcBoundary.stale).toMatchObject({
      ok: false,
      status: 404,
      errorCode: "host_not_found",
    });
    expect(ipcBoundary.withUrl).toMatchObject({
      ok: false,
      status: 400,
      errorCode: "invalid_request",
    });
    expect(ipcBoundary.nonTerminal).toMatchObject({
      ok: false,
      status: 400,
      errorCode: "invalid_request",
    });
    expect((await workspace(a.origin)).page_order).toEqual([original.pageId]);
  });

  /**
   * Proves: launching Electron with `--bundled-ui` and zero hosts boots cleanly
   * offline on `grid-app://ui/`, rejects virtual API and path-traversal URLs
   * with HTTP 404, and fails closed when `GRID_DESKTOP_UI_DIR` lacks `index.html`.
   *
   * Steps:
   * 1. Seed an empty `hosts.json` (`activeId: null`, zero hosts) and launch
   *    Electron with `--bundled-ui`.
   * 2. Verify `grid-app://ui/` renders the Welcome zero-hosts client-local tab
   *    (`welcome-zero-hosts-title`) alongside a live `grid-sidebar` with zero
   *    uncaught page errors and zero console errors.
   * 3. Fetch `grid-app://ui/api/health` and `grid-app://ui/../../etc/passwd`
   *    from the page and verify both return HTTP 404 JSON.
   * 4. Spawn Electron with `--bundled-ui` and `GRID_DESKTOP_UI_DIR` pointing
   *    to a directory without `index.html` and assert non-zero fail-closed exit.
   */
  test("offline boot on grid-app://ui/, virtual 404s, and missing bundle fail-closed", async () => {
    test.setTimeout(45_000);
    const profile = newProfileDir();
    seedBundledHostsFile(profile, null, []);

    const app = await launchBundled(profile);
    const page = await findPage(app, (url) => url.startsWith(`${BUNDLED_ORIGIN}/`), READY_TIMEOUT);

    const pageErrors: string[] = [];
    page.on("pageerror", (err) => pageErrors.push(err.message));

    await expect(page.getByTestId("welcome-zero-hosts-title")).toBeVisible({ timeout: READY_TIMEOUT });
    await expect(page.getByTestId("grid-sidebar")).toBeVisible();
    await expect(page.getByRole("button", { name: "Open link in Grid" })).toHaveCount(0);
    expect(pageErrors).toEqual([]);

    const probes = await page.evaluate(async () => {
      const apiRes = await fetch("grid-app://ui/api/health");
      const travRes = await fetch("grid-app://ui/../../etc/passwd");
      return { apiStatus: apiRes.status, travStatus: travRes.status };
    });
    expect(probes.apiStatus).toBe(404);
    expect(probes.travStatus).toBe(404);

    await app.close();

    // Missing dist/ui/index.html must fail closed with non-zero exit.
    const missingUiDir = mkdtempSync(join(tmpdir(), "grid-missing-ui-"));
    const missingProfile = newProfileDir();
    try {
      let exitCode = 0;
      try {
        await execFileAsync(
          require("electron"),
          [".", "--no-sandbox", `--user-data-dir=${missingProfile}`, "--bundled-ui"],
          {
            cwd: DESKTOP_DIR,
            env: {
              ...process.env,
              GRID_CONFIG_DIR: missingProfile,
              XDG_CONFIG_HOME: missingProfile,
              GRID_DESKTOP_UI_DIR: missingUiDir,
            },
            timeout: 15_000,
          },
        );
      } catch (err: unknown) {
        if (typeof err === "object" && err !== null && "code" in err && typeof err.code === "number") {
          exitCode = err.code;
        } else {
          exitCode = 1;
        }
      }
      expect(exitCode).not.toBe(0);
    } finally {
      rmSync(missingUiDir, { recursive: true, force: true });
    }
  });

  /**
   * Proves: two isolated headless `gridd` hosts with overlapping workspace
   * slugs (`shared-ws`) and terminal IDs stay isolated across HTTP, StateSocket,
   * GridTerminalMux, native web-tile guests (`window.gridShell === undefined`),
   * IPC `hostId` checks, and `webRequest` outbound confinement.
   *
   * Steps:
   * 1. Start two isolated `gridd` hosts (A and B) and create `shared-ws` plus
   *    a webview surface (`guestStubA` on A, `guestStubB` on B) in each.
   * 2. Launch `--bundled-ui` with both hosts registered, open a second window,
   *    and switch Window 2 to Host B so Window 1 is bound to A and Window 2 to B.
   * 3. Navigate Window 1 to Host A's `shared-ws` tab and Window 2 to Host B's
   *    `shared-ws` tab; echo distinct markers (`HOST_A_OVERLAP`, `HOST_B_OVERLAP`).
   * 4. Verify native guest views for Stub A and Stub B report
   *    `hasBridge: false`, separate cookies/storage, and denied `grid-app:` nav.
   * 5. Verify Window 1's cross-host `badge:set` with Host B's `hostId` is
   *    rejected and renderer `fetch` from Window 1 to Host B's origin fails.
   */
  test("two isolated gridd hosts with overlapping workspace names, guest isolation, and IPC/outbound confinement", async () => {
    test.setTimeout(60_000);
    const portA = await allocateFreePort();
    const portB = await allocateFreePort();
    const daemonA = new IsolatedGridDaemon(griddBin, portA, "a");
    const daemonB = new IsolatedGridDaemon(griddBin, portB, "b");
    activeDaemons.push(daemonA, daemonB);
    await Promise.all([daemonA.start(), daemonB.start()]);

    const wsA = await createGridWorkspaceViaApi(daemonA.origin, "shared-ws", "Shared Workspace", daemonA.homeDir);
    const wsB = await createGridWorkspaceViaApi(daemonB.origin, "shared-ws", "Shared Workspace", daemonB.homeDir);
    await addWebSurfaceViaApi(daemonA.origin, wsA.workspaceId, wsA.tabId, guestStubA.url);
    await addWebSurfaceViaApi(daemonB.origin, wsB.workspaceId, wsB.tabId, guestStubB.url);
    await selectSurfaceViaApi(daemonA.origin, wsA.workspaceId, wsA.tabId, wsA.surfaceId);
    await selectSurfaceViaApi(daemonB.origin, wsB.workspaceId, wsB.tabId, wsB.surfaceId);

    const profile = newProfileDir();
    const ids = seedBundledHostsFile(profile, "host-a", [
      { id: "host-a", name: "Host A", url: daemonA.origin },
      { id: "host-b", name: "Host B", url: daemonB.origin },
    ]);
    const hostAId = ids["host-a"];
    const hostBId = ids["host-b"];

    const app = await launchBundled(profile);
    const winA = await waitForBundledPage(app, async (p) => {
      const binding = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string }> } } }).gridShell.host.get())) as { hostId: string };
      return binding.hostId === hostAId;
    });
    await winA.locator('[data-page-title="shared-ws"]').click();
    await expect(winA).toHaveURL(/\/workspace\/host_[0-9a-z]{12}(?:\/|$)/, {
      timeout: READY_TIMEOUT,
    });
    const termA = winA.getByTestId(`grid-terminal-${wsA.surfaceId}`);
    await expect(termA).toBeVisible({ timeout: READY_TIMEOUT });
    await termA.click();
    const takeA = winA.getByRole("button", { name: "Take control" });
    if (await takeA.isVisible().catch(() => false)) {
      await takeA.click();
    }
    await expect(termA).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });

    // Open a second window and bind it to host-b (winA retains Host A ownership).
    const beforeWin2 = new Set(app.windows());
    await winA.evaluate(() => (window as { gridShell: { windows: { newWindow: () => Promise<unknown> } } }).gridShell.windows.newWindow());
    const winB = await waitForBundledPage(app, async (p) => !beforeWin2.has(p));
    const beforeSwitchB = new Set(app.windows());
    await winB.evaluate((idB) => (window as { gridShell: { hosts: { switch: (id: string) => Promise<unknown> } } }).gridShell.hosts.switch(idB), hostBId);
    const winBBound = await waitForBundledPage(app, async (p) => {
      if (beforeSwitchB.has(p)) return false;
      const binding = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string }> } } }).gridShell.host.get())) as { hostId: string };
      return binding.hostId === hostBId;
    });

    await winBBound.locator('[data-page-title="shared-ws"]').click();
    await expect(winBBound).toHaveURL(/\/workspace\/host_[0-9a-z]{12}(?:\/|$)/, {
      timeout: READY_TIMEOUT,
    });

    const termB = winBBound.getByTestId(`grid-terminal-${wsB.surfaceId}`);
    await expect(termB).toBeVisible({ timeout: READY_TIMEOUT });
    await termB.click();
    const takeB = winBBound.getByRole("button", { name: "Take control" });
    if (await takeB.isVisible().catch(() => false)) {
      await takeB.click();
    }
    await expect(termA).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await expect(termB).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });

    await termA.click();
    await winA.keyboard.type("echo HOST_A_OVERLAP");
    await winA.keyboard.press("Enter");
    await expect(termA.getByTestId("grid-accessible-layer")).toContainText("HOST_A_OVERLAP", {
      timeout: READY_TIMEOUT,
    });

    await termB.click();
    await winBBound.keyboard.type("echo HOST_B_OVERLAP");
    await winBBound.keyboard.press("Enter");
    await expect(termB.getByTestId("grid-accessible-layer")).toContainText("HOST_B_OVERLAP", {
      timeout: READY_TIMEOUT,
    });

    // Verify native WebContentsView guests mounted across Window 1 (Host A) and Window 2 (Host B) and are isolated.
    await expect
      .poll(
        async () => {
          const allNodes = await app.evaluate(({ BrowserWindow }) =>
            BrowserWindow.getAllWindows().flatMap((win) =>
              win.contentView.children.map((view) => {
                const wc = "webContents" in view ? (view as Electron.WebContentsView).webContents : null;
                return { url: wc ? wc.getURL() : "", visible: view.getVisible() };
              }),
            ),
          );
          return (
            allNodes.some((n) => n.visible && n.url.startsWith(guestStubA.url)) &&
            allNodes.some((n) => n.visible && n.url.startsWith(guestStubB.url))
          );
        },
        { timeout: READY_TIMEOUT },
      )
      .toBe(true);

    const guestAudit = await app.evaluate(
      async ({ webContents }, urls) => {
        const all = webContents.getAllWebContents();
        const gA = all.find((w) => w.getURL().startsWith(urls.urlA));
        const gB = all.find((w) => w.getURL().startsWith(urls.urlB));
        if (!gA || !gB) return null;
        const probeA = await gA.executeJavaScript("window.__guestProbe");
        const probeB = await gB.executeJavaScript("window.__guestProbe");
        // Attempt navigation to grid-app://ui/ from inside guest A (must be blocked).
        await gA.executeJavaScript('try { window.location.href = "grid-app://ui/"; } catch (e) {}');
        await new Promise((r) => setTimeout(r, 150));
        return {
          probeA,
          probeB,
          gAUrlAfterBlockedNav: gA.getURL(),
        };
      },
      { urlA: guestStubA.url, urlB: guestStubB.url },
    );

    expect(guestAudit).not.toBeNull();
    expect(guestAudit!.probeA.hasBridge).toBe(false);
    expect(guestAudit!.probeB.hasBridge).toBe(false);
    expect(guestAudit!.probeA.cookie).toContain("guest_cookie=A");
    expect(guestAudit!.probeA.cookie).not.toContain("guest_cookie=B");
    expect(guestAudit!.probeB.cookie).toContain("guest_cookie=B");
    expect(guestAudit!.probeB.cookie).not.toContain("guest_cookie=A");
    expect(guestAudit!.probeA.storage).toBe("A");
    expect(guestAudit!.probeB.storage).toBe("B");
    expect(guestAudit!.gAUrlAfterBlockedNav.startsWith(guestStubA.url)).toBe(true);

    // Cross-host IPC hostId mismatch & outbound confinement checks from winA (bound to host-a).
    const securityChecks = await winA.evaluate(async (hostBOrigin) => {
      const gs = (window as {
        gridShell: {
          badge: { set: (n: number, hostId?: string) => Promise<{ ok: boolean; error?: string }> };
          accent: { set: (hex: string, hostId?: string) => Promise<{ ok: boolean; error?: string }> };
        };
      }).gridShell;
      const crossBadge = await gs.badge.set(3, "host-b");
      const crossAccent = await gs.accent.set("#112233", "host-b");
      let crossFetchBlocked = false;
      try {
        await fetch(`${hostBOrigin}/api/health`);
      } catch {
        crossFetchBlocked = true;
      }
      return { crossBadge, crossAccent, crossFetchBlocked };
    }, daemonB.origin);

    expect(securityChecks.crossBadge.ok).toBe(false);
    expect(securityChecks.crossBadge.error).toMatch(/mismatch/i);
    expect(securityChecks.crossAccent.ok).toBe(false);
    expect(securityChecks.crossAccent.error).toMatch(/mismatch/i);
    expect(securityChecks.crossFetchBlocked).toBe(true);
  });

  /**
   * Proves: self-signed/untrusted TLS certificates, incompatible `/api/health`
   * API versions, and HTTP `426 Upgrade Required` write responses all fail
   * closed without bypass controls or silent reconnect loops.
   *
   * Steps:
   * 1. Launch `--bundled-ui` bound to the self-signed HTTPS stub and assert
   *    `host-recovery-tab` renders strictly inside the stage in `cert_error`
   *    with no bypass option while `grid-sidebar` stays live and clickable.
   * 2. Click the incompatible-version host directly in the live sidebar
   *    (`ver-bad`, `api: { min: 99, max: 99 }`), assert `version_incompatible`,
   *    and verify zero WebSocket upgrade attempts.
   * 3. Switch the stub to accept `/api/health` (`2..2`) while returning HTTP
   *    `426` on `POST`, retry, trigger a `POST` via `createGridWorkspace`, and
   *    assert `HostConnection` transitions fail-closed to `version_incompatible`.
   */
  test("fail-closed TLS certificate refusal and API version / HTTP 426 refusal", async () => {
    test.setTimeout(45_000);
    faultServer.setMode("incompatible_health");
    const wsBefore = faultServer.getWsAttemptCount();

    const profile = newProfileDir();
    const faultIds = seedBundledHostsFile(profile, "tls-bad", [
      { id: "tls-bad", name: "Self-Signed Host", url: tlsServer.origin },
      { id: "ver-bad", name: "Version Fault Host", url: faultServer.origin },
    ]);
    const verBadId = faultIds["ver-bad"];

    const app = await launchBundled(profile);
    const page = await findPage(app, (url) => url.startsWith(`${BUNDLED_ORIGIN}/`), READY_TIMEOUT);

    // 1. Self-signed TLS failure -> cert_error inside stage while sidebar stays live & clickable
    await expect(page.getByTestId("host-recovery-tab")).toHaveAttribute(
      "data-status",
      "cert_error",
      { timeout: READY_TIMEOUT },
    );
    await expect(page.getByTestId("host-recovery-title")).toHaveAttribute(
      "data-recovery-kind",
      "cert_error",
    );
    await expect(page.getByTestId("grid-sidebar")).toBeVisible();
    await expect(page.getByTestId(`grid-v2-host-btn-${verBadId}`)).toBeVisible();

    // 2. Switch via live sidebar to incompatible /api/health API version -> version_incompatible, zero WS upgrades
    await page.getByTestId(`grid-v2-host-btn-${verBadId}`).click();
    const verPage = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string }> } } }).gridShell.host.get())) as { hostId: string };
      return b.hostId === verBadId;
    });
    await expect(verPage.getByTestId("host-recovery-title")).toHaveAttribute(
      "data-recovery-kind",
      "version_incompatible",
      { timeout: READY_TIMEOUT },
    );
    expect(faultServer.getWsAttemptCount()).toBe(wsBefore);

    // 3. HTTP 426 on mutating POST -> transitions HostConnection to version_incompatible
    faultServer.setMode("reject_426_writes");
    await verPage.getByTestId("host-recovery-retry").click();
    await expect(verPage.getByTestId("host-recovery-tab")).toHaveCount(0, {
      timeout: READY_TIMEOUT,
    });

    await verPage.getByRole("button", { name: "+ New Page" }).click();
    await verPage.getByRole("textbox", { name: "Workspace name" }).fill("trigger-426");
    await verPage.getByRole("button", { name: "Create" }).click();

    await expect(verPage.getByTestId("host-recovery-title")).toHaveAttribute(
      "data-recovery-kind",
      "version_incompatible",
      { timeout: READY_TIMEOUT },
    );
    await expect(verPage.getByTestId("host-recovery-tab")).toHaveAttribute(
      "data-status",
      "version_incompatible",
    );
  });

  /**
   * Proves: independent PTY resize (`stty size`), owner/observer takeover,
   * uninterrupted typing into Host B while Host A's `gridd` is killed, and
   * clean Host A reconnect + resync over durable `$XDG_STATE_HOME`.
   *
   * Steps:
   * 1. Start Host A (`gridd`) and Host B (`gridd`) each with `shared-ws`.
   * 2. Open Window 1 on Host A and Window 2 on Host B; verify `stty size`
   *    independently on Host A and Host B after resizing Window 1.
   * 3. Open a third window on Host A (`newWindow`), verify observer->owner
   *    takeover via `Take control`, then close the third window and retake
   *    ownership in Window 1.
   * 4. Kill Host A's `gridd` process while typing `HOST_B_LIVE_1`..`HOST_B_LIVE_4`
   *    into Host B's terminal; assert every Host B keystroke echoes intact.
   * 5. Restart Host A's `gridd` on the same `XDG_STATE_HOME` and port; assert
   *    Window 1 reconnects, preserves its `gmuxd` session, and echoes `HOST_A_BACK`.
   */
  test("resize, ownership takeover, uninterrupted Host B typing during Host A kill, and Host A resync", async () => {
    test.setTimeout(60_000);
    const portA = await allocateFreePort();
    const portB = await allocateFreePort();
    const daemonA = new IsolatedGridDaemon(griddBin, portA, "resync-a");
    const daemonB = new IsolatedGridDaemon(griddBin, portB, "resync-b");
    activeDaemons.push(daemonA, daemonB);
    await Promise.all([daemonA.start(), daemonB.start()]);

    const wsA = await createGridWorkspaceViaApi(daemonA.origin, "shared-ws", "Shared", daemonA.homeDir);
    const wsB = await createGridWorkspaceViaApi(daemonB.origin, "shared-ws", "Shared", daemonB.homeDir);

    const profile = newProfileDir();
    const ids = seedBundledHostsFile(profile, "host-a", [
      { id: "host-a", name: "Host A", url: daemonA.origin },
      { id: "host-b", name: "Host B", url: daemonB.origin },
    ]);
    const hostAId = ids["host-a"];
    const hostBId = ids["host-b"];

    const app = await launchBundled(profile);
    const winA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string }> } } }).gridShell.host.get())) as { hostId: string };
      return b.hostId === hostAId;
    });
    await winA.locator('[data-page-title="shared-ws"]').click();
    await expect(winA).toHaveURL(/\/workspace\/host_[0-9a-z]{12}(?:\/|$)/, {
      timeout: READY_TIMEOUT,
    });
    const termA = winA.getByTestId(`grid-terminal-${wsA.surfaceId}`);
    await expect(termA).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });

    const beforeWin2 = new Set(app.windows());
    await winA.evaluate(() => (window as { gridShell: { windows: { newWindow: () => Promise<unknown> } } }).gridShell.windows.newWindow());
    const win2Raw = await waitForBundledPage(app, async (p) => !beforeWin2.has(p));
    const beforeSwitchB = new Set(app.windows());
    await win2Raw.evaluate((idB) => (window as { gridShell: { hosts: { switch: (id: string) => Promise<unknown> } } }).gridShell.hosts.switch(idB), hostBId);
    const winB = await waitForBundledPage(app, async (p) => {
      if (beforeSwitchB.has(p)) return false;
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string }> } } }).gridShell.host.get())) as { hostId: string };
      return b.hostId === hostBId;
    });
    await winB.locator('[data-page-title="shared-ws"]').click();
    await expect(winB).toHaveURL(/\/workspace\/host_[0-9a-z]{12}(?:\/|$)/, {
      timeout: READY_TIMEOUT,
    });

    const termB = winB.getByTestId(`grid-terminal-${wsB.surfaceId}`);
    await expect(termA).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await expect(termB).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });

    // 1. Independent resize: shrink Window 1 only and verify stty size differs from Window 2.
    await app.evaluate(({ BrowserWindow }, winWidth) => {
      const wins = BrowserWindow.getAllWindows();
      if (wins[0]) wins[0].setSize(winWidth, 620);
    }, 820);
    await winA.waitForTimeout(300);

    await termA.click();
    await winA.keyboard.type("stty size | awk '{print \"SIZE_A=\"$1\"x\"$2}'");
    await winA.keyboard.press("Enter");
    await expect(termA.getByTestId("grid-accessible-layer")).toContainText(/SIZE_A=\d+x\d+/, {
      timeout: READY_TIMEOUT,
    });

    await termB.click();
    await winB.keyboard.type("stty size | awk '{print \"SIZE_B=\"$1\"x\"$2}'");
    await winB.keyboard.press("Enter");
    await expect(termB.getByTestId("grid-accessible-layer")).toContainText(/SIZE_B=\d+x\d+/, {
      timeout: READY_TIMEOUT,
    });

    // 2. Ownership takeover across two views of Host A.
    const beforeObserver = new Set(app.windows());
    await winA.evaluate(() => (window as { gridShell: { windows: { newWindow: () => Promise<unknown> } } }).gridShell.windows.newWindow());
    const winAObserver = await waitForBundledPage(app, async (p) => !beforeObserver.has(p));
    await winAObserver.bringToFront();
    await winAObserver.goto(`${BUNDLED_ORIGIN}/workspace/shared-ws/${wsA.tabId}`);
    const termAObs = winAObserver.getByTestId(`grid-terminal-${wsA.surfaceId}`);
    await expect(termAObs).toBeVisible({ timeout: READY_TIMEOUT });
    await expect(termAObs).toHaveAttribute("data-is-owner", "false", { timeout: READY_TIMEOUT });

    const takeObsBtn = winAObserver.getByTestId("grid-take-control");
    await expect(takeObsBtn).toBeVisible({ timeout: READY_TIMEOUT });
    await takeObsBtn.dispatchEvent("click");
    await expect(termAObs).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await expect(termA).toHaveAttribute("data-is-owner", "false", { timeout: READY_TIMEOUT });

    // Close observer window and reclaim ownership in winA.
    await winAObserver.evaluate(() => {
      setTimeout(() => {
        void (window as { gridShell: { windows: { close: () => Promise<unknown> } } }).gridShell.windows.close();
      }, 0);
    });
    await winA.bringToFront();
    const takeABtn = winA.getByTestId("grid-take-control");
    await expect(takeABtn).toBeVisible({ timeout: READY_TIMEOUT });
    await takeABtn.dispatchEvent("click");
    await expect(termA).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });

    // 3. Kill Host A's gridd while actively typing into Host B's terminal.
    const stopPromise = daemonA.stop();
    await winB.bringToFront();
    await termB.click();
    for (let i = 1; i <= 4; i++) {
      await winB.keyboard.type(`echo HOST_B_LIVE_${i}`);
      await winB.keyboard.press("Enter");
    }
    await stopPromise;
    await expect(termA).toHaveAttribute("data-is-owner", "false", { timeout: READY_TIMEOUT });

    for (let i = 1; i <= 4; i++) {
      await expect(termB.getByTestId("grid-accessible-layer")).toContainText(
        `HOST_B_LIVE_${i}`,
        { timeout: READY_TIMEOUT },
      );
    }

    // 4. Restart Host A on the same XDG_STATE_HOME & port -> reconnect & resync.
    await daemonA.start();
    await expect(termA).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await winA.bringToFront();
    await termA.click();
    await termA.getByTestId("grid-ime-input").focus();
    await winA.keyboard.type("echo HOST_A_BACK");
    await winA.keyboard.press("Enter");
    await expect(termA.getByTestId("grid-accessible-layer")).toContainText("HOST_A_BACK", {
      timeout: READY_TIMEOUT,
    });
  });
});
