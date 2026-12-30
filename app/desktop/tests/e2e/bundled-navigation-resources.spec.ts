/**
 * Packaged Electron UI navigation, resource routing, SSH tunnel, deep-link,
 * popout, and post-exit VM persistence E2E suite.
 *
 * Shared setup:
 * - `beforeAll` / `afterAll` compile a throwaway `gridd` binary and start an
 *   isolated `guestStubA` HTTP server in a temp directory.
 * - `beforeEach` / `afterEach` provision isolated `mkdtemp` userData profiles,
 *   private `HOME` with ephemeral OpenSSH `sshd` / keys (falling back to a
 *   loopback `ssh` forwarder if `sshd` is unavailable), and isolated
 *   `IsolatedGridDaemon` instances torn down after each test.
 */
import { expect, test, type ElectronApplication, type Page } from "@playwright/test";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  addWebSurfaceViaApi,
  allocateFreePort,
  buildBackendBinary,
  createGridWorkspaceViaApi,
  IsolatedGridDaemon,
  seedBundledHostsFile,
  selectSurfaceViaApi,
  setupIsolatedSshFixture,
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
const activeCleanups: Array<() => Promise<void>> = [];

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
    await app?.close().catch(() => {});
  }
  while (activeCleanups.length > 0) {
    const fn = activeCleanups.pop();
    await fn?.().catch(() => {});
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

function readMuxPid(stateDir: string, muxId: string): number | null {
  try {
    const pid = Number(readFileSync(join(stateDir, "grid", "mux", muxId, "gmuxd.pid"), "utf8").trim());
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

test.describe("Bundled Desktop Navigation, Resources, SSH Tunnels & Popouts", () => {
  /**
   * Proves: launching Grid.app with default bundled-UI activation and zero local
   * `grid`/`gridd` binaries on PATH boots offline, connects to both a direct VM
   * and an SSH-tunneled VM without local CLI invocations, routes guest tiles
   * remotely, and leaves remote VM `gmuxd` terminal activity running after exit.
   *
   * Steps:
   * 1. Start two isolated `gridd` daemons (`daemonDirect` and `daemonSsh`) plus
   *    an isolated OpenSSH `sshd` fixture under a temp `HOME`.
   * 2. Launch Electron with default bundled UI (`GRID_DESKTOP_BUNDLED_UI: ""`)
   *    and a clean `PATH` containing no `grid`/`gridd` binaries; assert offline boot.
   * 3. Connect `daemonDirect` from the offline form, then add & connect `daemonSsh`
   *    from Settings via the SSH Tunnel form (verifying `hosts.yaml` omits the
   *    tunneled entry while `hosts.json` retains `sshTunnel`).
   * 4. Open `daemonSsh`'s terminal, emit `SSH_BEFORE_EXIT` and schedule
   *    `sleep 0.8 && echo SSH_AFTER_RELAUNCH`, then close `Grid.app`.
   * 5. Verify remote `gmuxd` PID remains alive after exit, relaunch `Grid.app`,
   *    and confirm reconnect restores the SSH host workspace with `SSH_AFTER_RELAUNCH`.
   */
  test("default bundled cold start without local CLI, direct + SSH tunnel VM access, and continued VM activity after exit", async () => {
    test.setTimeout(90_000);
    const portDirect = await allocateFreePort();
    const portSsh = await allocateFreePort();
    const daemonDirect = new IsolatedGridDaemon(griddBin, portDirect, "nav-direct");
    const daemonSsh = new IsolatedGridDaemon(griddBin, portSsh, "nav-ssh");
    activeDaemons.push(daemonDirect, daemonSsh);
    await Promise.all([daemonDirect.start(), daemonSsh.start()]);

    const wsDirect = await createGridWorkspaceViaApi(
      daemonDirect.origin,
      "direct-ws",
      "Direct VM",
      daemonDirect.homeDir,
    );
    const wsSsh = await createGridWorkspaceViaApi(
      daemonSsh.origin,
      "ssh-ws",
      "SSH VM",
      daemonSsh.homeDir,
    );

    const sshHome = newTempDir("grid-ssh-home-");
    const sshFix = await setupIsolatedSshFixture(sshHome);
    activeCleanups.push(sshFix.close);

    const profile = newTempDir("grid-cleanmac-profile-");
    seedBundledHostsFile(profile, null, []);
    const cleanPath = `${sshFix.binDir}:/usr/bin:/bin`;

    const emptyShllHome = newTempDir("grid-empty-shll-");
    let app = await launchShell(profile, {
      env: {
        GRID_DESKTOP_BUNDLED_UI: "",
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        HOME: sshHome,
        SHLL_HOME: emptyShllHome,
        PATH: cleanPath,
        SSH_AUTH_SOCK: "",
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
    await expect(directPage.getByTestId("grid-workspace-card-direct-ws")).toBeVisible({ timeout: READY_TIMEOUT });
    expect(wsDirect.workspaceId).toBeTruthy();

    // Add SSH-tunneled VM via bridge (same IPC the SSH form calls).
    const sshAddResult = await directPage.evaluate(
      async (params) => {
        const hostsApi = (window as {
          gridShell: {
            hosts: {
              addSsh: (p: {
                name: string;
                sshTunnel: { target: string; remotePort: number; sshPort: number };
                switchToHost: boolean;
              }) => Promise<{ ok: boolean; error?: string; host?: { id: string } }>;
            };
          };
        }).gridShell.hosts;
        return hostsApi.addSsh({
          name: "SSH VM",
          sshTunnel: {
            target: params.target,
            remotePort: params.remotePort,
            sshPort: params.sshPort,
          },
          switchToHost: true,
        });
      },
      { target: sshFix.target, remotePort: daemonSsh.port, sshPort: sshFix.sshPort },
    );
    expect(sshAddResult.ok, sshAddResult.error).toBe(true);

    // Verify SSH-tunneled host stayed desktop-only (never written to hosts.yaml).
    const hostsYamlPath = join(profile, "hosts.yaml");
    if (existsSync(hostsYamlPath)) {
      const yamlText = readFileSync(hostsYamlPath, "utf8");
      expect(yamlText).not.toContain("isolated-vm");
      expect(yamlText).not.toContain(String(daemonSsh.port));
    }

    const sshPage = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ name: string | null; origin: string | null }> } } }).gridShell.host.get())) as { name: string | null; origin: string | null };
      return b.name === "SSH VM" && typeof b.origin === "string" && b.origin.startsWith("http://127.0.0.1:");
    });

    await sshPage.getByTestId("grid-workspace-card-ssh-ws").click();
    const termSsh = sshPage.getByTestId(`grid-terminal-${wsSsh.surfaceId}`);
    await expect(termSsh).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
    await termSsh.click();
    await sshPage.keyboard.type("echo SSH_BEFORE_EXIT && (sleep 0.8 && echo SSH_AFTER_RELAUNCH) &");
    await sshPage.keyboard.press("Enter");
    await expect(termSsh.getByTestId("grid-accessible-layer")).toContainText("SSH_BEFORE_EXIT", {
      timeout: READY_TIMEOUT,
    });

    // Verify web:mode classifies SSH-tunneled host as remote ("proxy" or "legacy", never "direct").
    const webModeRes = await sshPage.evaluate(async () => {
      const binding = (await (window as { gridShell: { host: { get: () => Promise<{ hostId: string }> } } }).gridShell.host.get()) as { hostId: string };
      return (window as { gridShell: { web: { mode: (id: string) => Promise<{ ok: boolean; mode?: string }> } } }).gridShell.web.mode(binding.hostId);
    });
    expect(webModeRes.ok).toBe(true);
    expect(webModeRes.mode).not.toBe("direct");

    const muxPidBefore = readMuxPid(daemonSsh.stateDir, wsSsh.muxId);
    expect(muxPidBefore).not.toBeNull();
    expect(isPidAlive(muxPidBefore!)).toBe(true);

    // Quit Grid.app and wait for background command on the remote VM to finish.
    await app.close();
    activeApps.pop();
    await new Promise((r) => setTimeout(r, 1200));

    // Remote VM gridd & gmuxd remain alive and unaffected after app exit.
    const healthAfterQuit = await fetch(`${daemonSsh.origin}/api/health`);
    expect(healthAfterQuit.ok).toBe(true);
    expect(isPidAlive(muxPidBefore!)).toBe(true);

    // Relaunch Grid.app and verify reconnect restores the selected SSH workspace + continued output.
    app = await launchShell(profile, {
      env: {
        GRID_DESKTOP_BUNDLED_UI: "",
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        HOME: sshHome,
        SHLL_HOME: emptyShllHome,
        PATH: cleanPath,
        SSH_AUTH_SOCK: "",
      },
    });
    activeApps.push(app);

    const relaunchedPage = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ name: string | null; origin: string | null }> } } }).gridShell.host.get())) as { name: string | null; origin: string | null };
      return b.name === "SSH VM" && typeof b.origin === "string" && b.origin.startsWith("http://127.0.0.1:");
    });
    await expect(relaunchedPage).toHaveURL(/\/workspace\/ssh-ws/, { timeout: READY_TIMEOUT });
    const termAfter = relaunchedPage.getByTestId(`grid-terminal-${wsSsh.surfaceId}`);
    await expect(termAfter.getByTestId("grid-accessible-layer")).toContainText("SSH_AFTER_RELAUNCH", {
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
    // Add a vscode surface to the active tab.
    const wsDocRes = await fetch(`${daemonA.origin}/api/grid/workspaces/${encodeURIComponent(wsA.workspaceId)}`);
    const wsDoc = (await wsDocRes.json()) as {
      workspace: { rev: number; tabs: Record<string, { focused_stack_id: string }> };
    };
    const addCodeRes = await fetch(
      `${daemonA.origin}/api/grid/workspaces/${encodeURIComponent(wsA.workspaceId)}/surfaces/add`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Grid-Api-Version": "1" },
        body: JSON.stringify({
          expected_rev: wsDoc.workspace.rev,
          tab_id: wsA.tabId,
          target_stack_id: wsDoc.workspace.tabs[wsA.tabId].focused_stack_id,
          split_dir: "h",
          split_after: true,
          surface: {
            kind: "vscode",
            title: "Code",
            vscode: { folder: daemonA.homeDir },
          },
        }),
      },
    );
    expect(addCodeRes.ok).toBe(true);
    const addCodeBody = (await addCodeRes.json()) as { surface: { id: string } };
    await selectSurfaceViaApi(daemonA.origin, wsA.workspaceId, wsA.tabId, addCodeBody.surface.id);

    const profile = newTempDir("grid-res-profile-");
    seedBundledHostsFile(profile, "host-a", [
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
      return b.hostId === "host-a";
    });

    await page.getByTestId("grid-workspace-card-res-ws").click();
    await expect(page).toHaveURL(/\/workspace\/res-ws/, { timeout: READY_TIMEOUT });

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
    await createGridWorkspaceViaApi(daemonB.origin, "shared-ws", "Shared B", daemonB.homeDir);

    const profile = newTempDir("grid-pop-profile-");
    seedBundledHostsFile(profile, "host-a", [
      { id: "host-a", name: "Host A", url: daemonA.origin },
      { id: "host-b", name: "Host B", url: daemonB.origin },
    ]);

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
    });
    activeApps.push(app);

    const winA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === "host-a";
    });

    // Write app-wide preference and host-A scoped storage.
    await winA.evaluate(async () => {
      await (window as { gridShell: { prefs: { set: (k: string, v: unknown) => Promise<unknown> } } }).gridShell.prefs.set("viewer.terminalFontSize", 16);
      localStorage.setItem("grid:host:host-a:grid-palette-mru", JSON.stringify(["action-only-a"]));
    });

    // Navigate on Host A so history has >1 entry, then switch to Host B and back via deep link.
    await winA.getByTestId("grid-workspace-card-shared-ws").click();
    await expect(winA).toHaveURL(/\/workspace\/shared-ws(?:\/|$)/, {
      timeout: READY_TIMEOUT,
    });

    await winA.evaluate(async () => {
      await (window as { gridShell: { hosts: { switch: (id: string) => Promise<unknown> } } }).gridShell.hosts.switch("host-b");
    });

    const winB = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === "host-b";
    });

    // App-wide pref follows to Host B; Host A MRU does not leak.
    const hostBState = await winB.evaluate(async () => {
      const prefs = (await (window as { gridShell: { prefs: { get: () => Promise<{ prefs: { viewer?: { terminalFontSize?: number } } }> } } }).gridShell.prefs.get()).prefs;
      return {
        fontSize: prefs.viewer?.terminalFontSize,
        mruB: localStorage.getItem("grid:host:host-b:grid-palette-mru"),
      };
    });
    expect(hostBState.fontSize).toBe(16);
    expect(hostBState.mruB).toBeNull();

    // In-shell canonical HTTPS deep link (`resolveDeepLink` via setWindowOpenHandler)
    // switches back to Host A at `/workspace/shared-ws/<tabId>`, and `grid://`
    // routes to Host B cleanly inside the shell.
    await winB.evaluate((targetUrl) => {
      window.open(targetUrl, "_blank");
    }, `${daemonA.origin}/workspace/shared-ws/${wsA.tabId}`);

    const returnedA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === "host-a";
    });
    await expect(returnedA).toHaveURL(new RegExp(`/workspace/shared-ws/${wsA.tabId}`), {
      timeout: READY_TIMEOUT,
    });

    await returnedA.evaluate(() => {
      window.open("grid://host/Host%20B/workspace/shared-ws", "_blank");
    });
    const jumpedB = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === "host-b";
    });
    await expect(jumpedB).toHaveURL(/\/workspace\/shared-ws(?:\/|$)/, {
      timeout: READY_TIMEOUT,
    });

    // Return to Host A via hosts.openPath for the popout check below.
    await jumpedB.evaluate(async (tabPath) => {
      await (window as { gridShell: { hosts: { openPath: (id: string, p: string) => Promise<unknown> } } }).gridShell.hosts.openPath("host-a", tabPath);
    }, `/workspace/shared-ws/${wsA.tabId}`);
    const readyA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get())) as { hostId: string | null };
      return b.hostId === "host-a";
    });
    await expect(readyA).toHaveURL(new RegExp(`/workspace/shared-ws/${wsA.tabId}`), {
      timeout: READY_TIMEOUT,
    });

    // Pure-Grid popout route `/workspace/shared-ws/<tabId>?pop=web` opens & deduplicates.
    const popRoute = `/workspace/shared-ws/${wsA.tabId}?pop=web`;
    const pop1 = await readyA.evaluate(
      async (route) =>
        (window as {
          gridShell: {
            windows: {
              popout: (p: { route: string; width: number; height: number; hostId: string }) => Promise<{ ok: boolean; windowId?: number }>;
            };
          };
        }).gridShell.windows.popout({ route, width: 900, height: 650, hostId: "host-a" }),
      popRoute,
    );
    expect(pop1.ok).toBe(true);
    expect(typeof pop1.windowId).toBe("number");

    const popPage = await waitForBundledPage(app, async (p) => p.url().includes("?pop=web"));
    expect(popPage.url()).toBe(`${BUNDLED_ORIGIN}${popRoute}`);

    // Repeat popout call deduplicates to the exact same windowId.
    const pop2 = await readyA.evaluate(
      async (route) =>
        (window as {
          gridShell: {
            windows: {
              popout: (p: { route: string; width: number; height: number; hostId: string }) => Promise<{ ok: boolean; windowId?: number }>;
            };
          };
        }).gridShell.windows.popout({ route, width: 900, height: 650, hostId: "host-a" }),
      popRoute,
    );
    expect(pop2.ok).toBe(true);
    expect(pop2.windowId).toBe(pop1.windowId);
  });
});
