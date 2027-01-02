/**
 * Shell demo: Desktop navigation, resources, SSH tunnels, 401 login recovery,
 * and pure-Grid popout (`just demo desktop-nav-resources-recovery`).
 *
 * Shared setup:
 * - `beforeAll` / `afterAll` compile a throwaway `gridd` binary and start an
 *   isolated OpenSSH fixture + code-server stub.
 * - Teardown stops the ffmpeg x11grab `DisplayRecorder`, closes Electron, and
 *   destroys all isolated `gridd`/`gmuxd` processes and temp directories.
 */
import { test as base, expect, type ElectronApplication, type Page } from "@playwright/test";
import { mkdtempSync, rmSync } from "node:fs";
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
  setupIsolatedSshFixture,
  startCodeServerStubOnPort,
  startGuestIsolationStub,
} from "../e2e/_bundled-two-hosts";
import { findPage, launchShell } from "../e2e/_shell";
import { beat, DisplayRecorder, pace, READY_TIMEOUT, recordingPath } from "./_demo";

const BUNDLED_ORIGIN = "grid-app://ui";

let buildTmpDir: string;
let griddBin: string;

base.beforeAll(() => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-demo-shl175-"));
  griddBin = buildBackendBinary("gridd", buildTmpDir);
});

base.afterAll(() => {
  if (buildTmpDir) rmSync(buildTmpDir, { recursive: true, force: true });
});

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
          // retry
        }
      }
    }
    await app.waitForEvent("window", { timeout: 150 }).catch(() => null);
  }
  throw new Error("Timed out waiting for bundled page");
}

base("desktop bundled navigation, SSH tunnel, 401 login recovery, /code/ routing, and popout", async () => {
  base.setTimeout(90_000);
  const demoToken = "demo-secret-token";
  const portAuth = await allocateFreePort();
  const portSsh = await allocateFreePort();
  const daemonAuth = new IsolatedGridDaemon(griddBin, portAuth, "demo-auth", [], {
    GRID_API_TOKEN: demoToken,
  });
  const daemonSsh = new IsolatedGridDaemon(griddBin, portSsh, "demo-ssh");
  const sshHome = mkdtempSync(join(tmpdir(), "grid-demo-ssh-home-"));
  const emptyShllHome = mkdtempSync(join(tmpdir(), "grid-demo-empty-shll-"));
  const profile = mkdtempSync(join(tmpdir(), "grid-demo-shl175-prof-"));

  let codeStub: Awaited<ReturnType<typeof startCodeServerStubOnPort>> | null = null;
  let guestStub: Awaited<ReturnType<typeof startGuestIsolationStub>> | null = null;
  let sshFix: Awaited<ReturnType<typeof setupIsolatedSshFixture>> | null = null;
  let app: ElectronApplication | null = null;
  let recorder: DisplayRecorder | null = null;

  try {
    codeStub = await startCodeServerStubOnPort(portSsh + 100);
    guestStub = await startGuestIsolationStub("DemoGuest");
    sshFix = await setupIsolatedSshFixture(sshHome);
    await Promise.all([daemonAuth.start(), daemonSsh.start()]);

    // Seed Page on token-protected host.
    const wsAuthRes = await fetch(`${daemonAuth.origin}/api/grid/workspace`, {
      headers: { Authorization: `Bearer ${demoToken}` },
    });
    const wsAuthDoc = (await wsAuthRes.json()) as { workspace: { rev: number } };
    await fetch(`${daemonAuth.origin}/api/grid/pages`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Grid-Api-Version": "2",
        Authorization: `Bearer ${demoToken}`,
      },
      body: JSON.stringify({
        expected_rev: wsAuthDoc.workspace.rev,
        title: "auth-ws",
        tab: {
          kind: "terminal",
          title: "dev",
          terminal: { spawn: { cwd: daemonAuth.homeDir } },
        },
      }),
    });

    // Seed workspace with terminal + /code/ + webview on SSH VM.
    const wsSsh = await createGridWorkspaceViaApi(daemonSsh.origin, "ssh-ws", "SSH VM", daemonSsh.homeDir);
    const webId = await addWebSurfaceViaApi(daemonSsh.origin, wsSsh.workspaceId, wsSsh.tabId, guestStub.url);
    await selectSurfaceViaApi(daemonSsh.origin, wsSsh.workspaceId, wsSsh.tabId, webId);

    seedBundledHostsFile(profile, "auth-vm", [
      { id: "auth-vm", name: "Protected VM", url: daemonAuth.origin },
    ]);

    app = await launchShell(profile, {
      env: {
        GRID_DESKTOP_BUNDLED_UI: "",
        GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        HOME: sshHome,
        SHLL_HOME: emptyShllHome,
        PATH: `${sshFix.binDir}:/usr/bin:/bin`,
        SSH_AUTH_SOCK: "",
      },
    });

    const authPage = await findPage(app, (u) => u.startsWith(`${BUNDLED_ORIGIN}/`), READY_TIMEOUT);
    await expect(authPage.getByTestId("host-recovery-title")).toHaveAttribute(
      "data-recovery-kind",
      "auth_required",
      { timeout: READY_TIMEOUT },
    );

    const outFile = recordingPath();
    if (outFile) {
      recorder = new DisplayRecorder(outFile);
    }
    await beat(authPage, 800);

    // 1. Login recovery on 401 host.
    await authPage.getByTestId("host-recovery-auth-token-input").fill(demoToken);
    await pace(authPage);
    await authPage.getByTestId("host-recovery-auth-submit").click();
    await expect(authPage.locator('[data-page-title="auth-ws"]')).toBeVisible({ timeout: READY_TIMEOUT });
    await beat(authPage, 700);

    // 2. Add and switch to SSH-tunneled host.
    await authPage.evaluate(
      async (p) => {
        await (window as {
          gridShell: {
            hosts: {
              addSsh: (payload: {
                name: string;
                sshTunnel: { target: string; remotePort: number; sshPort: number };
                switchToHost: boolean;
              }) => Promise<unknown>;
            };
          };
        }).gridShell.hosts.addSsh({
          name: "SSH VM",
          sshTunnel: { target: p.target, remotePort: p.remotePort, sshPort: p.sshPort },
          switchToHost: true,
        });
      },
      { target: sshFix.target, remotePort: daemonSsh.port, sshPort: sshFix.sshPort },
    );

    const sshPage = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() => (window as { gridShell: { host: { get: () => Promise<{ name: string | null; origin: string | null }> } } }).gridShell.host.get())) as { name: string | null; origin: string | null };
      return b.name === "SSH VM" && typeof b.origin === "string" && b.origin.startsWith("http://127.0.0.1:");
    });
    await sshPage.locator('[data-page-title="ssh-ws"]').click();
    await expect(sshPage).toHaveURL(/\/workspace\/host_[0-9a-z]{12}/, { timeout: READY_TIMEOUT });
    await beat(sshPage, 900);

    // 3. Pop out the pure-Grid web tab side-by-side.
    await sshPage.evaluate(
      async (route) => {
        const b = (await (window as { gridShell: { host: { get: () => Promise<{ hostId: string }> } } }).gridShell.host.get()) as { hostId: string };
        await (window as {
          gridShell: {
            windows: { popout: (p: { route: string; width: number; height: number; hostId: string }) => Promise<unknown> };
          };
        }).gridShell.windows.popout({ route, width: 620, height: 760, hostId: b.hostId });
      },
      `/workspace/${wsSsh.workspaceId}/${wsSsh.tabId}?pop=web`,
    );
    const popPage = await waitForBundledPage(app, async (p) => p.url().includes("?pop=web"));
    await expect(popPage.getByTestId("grid-v2-shell")).toBeVisible({ timeout: READY_TIMEOUT });
    await app.evaluate(({ BrowserWindow }) => {
      const wins = BrowserWindow.getAllWindows();
      if (wins[0]) wins[0].setBounds({ x: 0, y: 0, width: 640, height: 800 });
      if (wins[1]) wins[1].setBounds({ x: 640, y: 0, width: 640, height: 800 });
    });
    await beat(popPage, 1500);
  } finally {
    let recorderErr: unknown;
    try {
      await recorder?.stop();
    } catch (err) {
      recorderErr = err;
    }
    await closeElectronApp(app).catch(() => {});
    await Promise.all([
      sshFix?.close().catch(() => {}),
      codeStub?.close().catch(() => {}),
      guestStub?.close().catch(() => {}),
      daemonAuth.destroy().catch(() => {}),
      daemonSsh.destroy().catch(() => {}),
    ]);
    rmSync(sshHome, { recursive: true, force: true });
    rmSync(emptyShllHome, { recursive: true, force: true });
    rmSync(profile, { recursive: true, force: true });
    if (recorderErr) throw recorderErr;
  }
});
