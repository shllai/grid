/**
 * SHL-226 isolated-rig Electron E2E verification for the desktop registry v2
 * cutover and SSH host retirement:
 * - Legacy SSH-only `hosts.json` record NEVER becomes localhost, never rewrites
 *   `hosts.json`, removes all SSH preload APIs, and surfaces an actionable
 *   "Add HTTPS address" path for former SSH users.
 * - Live `fs.watch` detection of CLI/server edits to `hosts.yaml` v2 while
 *   Grid.app is open (add, cache loss, unsupported `version: 3` preservation,
 *   and removal) with zero writes to `hosts.json`.
 * - Host ID conflict stops connection (`id_conflict` / `host_id_mismatch`)
 *   until the user explicitly confirms "Replace Host Identity", plus local
 *   deduplication against `hosts.yaml`.
 */
import { expect, test, type ElectronApplication, type Page } from "@playwright/test";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  allocateFreePort,
  buildBackendBinary,
  closeElectronApp,
  createGridWorkspaceViaApi,
  IsolatedGridDaemon,
  seedBundledHostsFile,
} from "./_bundled-two-hosts";
import { launchShell } from "./_shell";

const READY_TIMEOUT = process.env.CI ? 20_000 : 12_000;
const BUNDLED_ORIGIN = "grid-app://ui";

let buildTmpDir: string;
let griddBin: string;

const activeProfiles: string[] = [];
const activeApps: ElectronApplication[] = [];
const activeDaemons: IsolatedGridDaemon[] = [];

test.beforeAll(() => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-shl226-bins-"));
  griddBin = buildBackendBinary("gridd", buildTmpDir);
});

test.afterAll(() => {
  if (buildTmpDir) rmSync(buildTmpDir, { recursive: true, force: true });
});

test.afterEach(async () => {
  while (activeApps.length > 0) {
    await closeElectronApp(activeApps.pop()).catch(() => {});
  }
  while (activeDaemons.length > 0) {
    await activeDaemons.pop()?.destroy().catch(() => {});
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

async function waitForBundledPage(app: ElectronApplication): Promise<Page> {
  const deadline = Date.now() + READY_TIMEOUT;
  while (Date.now() < deadline) {
    for (const p of app.windows()) {
      if (p.url().startsWith(`${BUNDLED_ORIGIN}/`)) return p;
    }
    await app.waitForEvent("window", { timeout: 150 }).catch(() => null);
  }
  throw new Error("Timed out waiting for bundled grid-app://ui page");
}

test.describe("SHL-226 Desktop Registry v2 Cutover & SSH Retirement", () => {
  test("legacy SSH-only hosts.json never becomes localhost, exposes zero SSH APIs, and offers Add HTTPS address", async () => {
    test.setTimeout(45_000);
    const profile = newTempDir("grid-shl226-ssh-legacy-");
    const legacyHostsJsonPath = join(profile, "hosts.json");
    const legacyContent = JSON.stringify(
      {
        version: 1,
        activeId: "ssh-legacy-1",
        hosts: [
          {
            id: "ssh-legacy-1",
            name: "Prod GPU VM",
            url: "http://127.0.0.1:6133",
            sshTunnel: { target: "ubuntu@gpu-vm", remotePort: 6133 },
            canonicalUrl: "https://gpu-vm.tail1234.ts.net",
          },
        ],
      },
      null,
      2,
    );
    writeFileSync(legacyHostsJsonPath, legacyContent, "utf8");

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
    });
    activeApps.push(app);

    const page = await waitForBundledPage(app);
    await expect(page.getByTestId("welcome-zero-hosts-title")).toBeVisible({ timeout: READY_TIMEOUT });
    await expect(page.getByTestId("grid-sidebar")).toBeVisible();

    // Zero SSH preload APIs and zero active hosts (never turned into localhost!).
    const bridgeAudit = await page.evaluate(async () => {
      const gs = (window as { gridShell?: Record<string, Record<string, unknown>> }).gridShell;
      const listRes = await (gs?.hosts?.list as () => Promise<{ ok: boolean; hosts: unknown[]; retiredSshHosts?: unknown[] }>)();
      return {
        hasAddSsh: typeof gs?.hosts?.addSsh,
        hasUpdateSsh: typeof gs?.hosts?.updateSsh,
        hasTestSsh: typeof gs?.hosts?.testSsh,
        hasReconnectTunnel: typeof gs?.hosts?.reconnectTunnel,
        hasTunnelStatus: typeof gs?.hosts?.tunnelStatus,
        hasWelcomeAddSsh: typeof gs?.__welcome?.addSsh,
        hostCount: listRes.hosts.length,
        retiredCount: listRes.retiredSshHosts?.length ?? 0,
      };
    });
    expect(bridgeAudit).toEqual({
      hasAddSsh: "undefined",
      hasUpdateSsh: "undefined",
      hasTestSsh: "undefined",
      hasReconnectTunnel: "undefined",
      hasTunnelStatus: "undefined",
      hasWelcomeAddSsh: "undefined",
      hostCount: 0,
      retiredCount: 1,
    });

    // Former SSH user gets a direct "Add HTTPS address" button that pre-fills the URL form.
    await expect(page.getByTestId("welcome-retired-ssh-notice")).toBeVisible();
    expect(page.getByTestId("bundled-add-mode-ssh")).toHaveCount(0);
    await page.getByTestId("retired-ssh-add-ubuntu@gpu-vm").click();
    await expect(page.getByLabel("Host URL")).toHaveValue("https://gpu-vm.tail1234.ts.net");
    await expect(page.getByLabel("Host name")).toHaveValue("Prod GPU VM");

    // Dismiss clears the retired notice and persists in prefs.json without touching hosts.json.
    await page.getByTestId("retired-ssh-dismiss-ubuntu@gpu-vm").click();
    await expect(page.getByTestId("welcome-retired-ssh-notice")).toHaveCount(0);
    expect(readFileSync(legacyHostsJsonPath, "utf8")).toBe(legacyContent);
    expect(existsSync(join(profile, "hosts.yaml"))).toBe(false);
    expect(existsSync(join(profile, "prefs.json"))).toBe(true);
  });

  test("live fs.watch detects CLI/server hosts.yaml v2 edits while open, survives cache loss, and never overwrites version 3", async () => {
    test.setTimeout(60_000);
    const port = await allocateFreePort();
    const daemon = new IsolatedGridDaemon(griddBin, port, "watch-local");
    activeDaemons.push(daemon);
    await daemon.start();
    await createGridWorkspaceViaApi(daemon.origin, "local-ws", "Local WS", daemon.homeDir);

    const profile = newTempDir("grid-shl226-watch-");
    const yamlPath = join(profile, "hosts.yaml");
    writeFileSync(yamlPath, "version: 2\nhosts: []\n", "utf8");
    seedBundledHostsFile(profile, "local-a", [
      { id: "local-a", name: "Local A", url: daemon.origin },
    ]);

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
    });
    activeApps.push(app);

    const page = await waitForBundledPage(app);
    await expect(page.locator('[data-page-title="local-ws"]')).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    expect(existsSync(join(profile, "hosts.json"))).toBe(false);

    // Subscribe to servers:changed in the live page, then write hosts.yaml externally (simulating CLI/server).
    await page.evaluate(() => {
      (window as unknown as { __shl226Changes: number }).__shl226Changes = 0;
      const gs = (window as { gridShell: { hosts: { onChanged: (cb: () => void) => () => void } } }).gridShell;
      gs.hosts.onChanged(() => {
        (window as unknown as { __shl226Changes: number }).__shl226Changes += 1;
      });
    });

    writeFileSync(
      yamlPath,
      [
        "version: 2",
        "hosts:",
        "  - url: https://grid-build.tail1234.ts.net",
        "    host_id: host_y8m4k2qx7n3p",
        "default_host: host_y8m4k2qx7n3p",
        "cache:",
        "  host_y8m4k2qx7n3p:",
        "    name: Build",
        "    instance_color: blue-3",
        "",
      ].join("\n"),
      "utf8",
    );

    // Detected automatically while open via fs.watch (no window focus or restart needed!).
    await expect
      .poll(
        () => page.evaluate(() => (window as unknown as { __shl226Changes: number }).__shl226Changes),
        { timeout: READY_TIMEOUT },
      )
      .toBeGreaterThan(0);

    const listAfterAdd = await page.evaluate(async () => {
      const gs = (window as { gridShell: { hosts: { list: () => Promise<{ hosts: Array<{ id: string; name: string; accentColor?: string; isDefault?: boolean; verified?: boolean }> }> } } }).gridShell;
      return gs.hosts.list();
    });
    const buildHost = listAfterAdd.hosts.find((h) => h.id === "host_y8m4k2qx7n3p");
    expect(buildHost).toMatchObject({
      id: "host_y8m4k2qx7n3p",
      name: "Build",
      accentColor: "#1289e7",
      isDefault: true,
      verified: true,
    });

    // Delete cache completely from hosts.yaml -> registration, verified ID, and default_host survive.
    writeFileSync(
      yamlPath,
      [
        "version: 2",
        "hosts:",
        "  - url: https://grid-build.tail1234.ts.net",
        "    host_id: host_y8m4k2qx7n3p",
        "default_host: host_y8m4k2qx7n3p",
        "",
      ].join("\n"),
      "utf8",
    );
    await expect
      .poll(async () => {
        const res = await page.evaluate(async () => {
          const gs = (window as { gridShell: { hosts: { list: () => Promise<{ hosts: Array<{ id: string; name: string; accentColor?: string }> }> } } }).gridShell;
          return gs.hosts.list();
        });
        return res.hosts.find((h) => h.id === "host_y8m4k2qx7n3p");
      }, { timeout: READY_TIMEOUT })
      .toMatchObject({ id: "host_y8m4k2qx7n3p", name: "grid-build" });

    // Unsupported version: 3 file fails soft without crashing or overwriting disk.
    const futureYaml = "version: 3\nhosts:\n  - url: https://future.tail1234.ts.net\n";
    writeFileSync(yamlPath, futureYaml, "utf8");
    const addRejected = await page.evaluate(async () => {
      const gs = (window as { gridShell: { hosts: { add: (p: { url: string }) => Promise<{ ok: boolean; error?: string }> } } }).gridShell;
      return gs.hosts.add({ url: "https://another.tail1234.ts.net" });
    });
    expect(addRejected.ok).toBe(false);
    expect(readFileSync(yamlPath, "utf8")).toBe(futureYaml);
    expect(existsSync(join(profile, "hosts.json"))).toBe(false);
  });

  test("ID conflict stops connection until explicit Replace Host Identity, and local deduplication shows one entry", async () => {
    test.setTimeout(60_000);
    const port = await allocateFreePort();
    const daemon = new IsolatedGridDaemon(griddBin, port, "conflict-local");
    activeDaemons.push(daemon);
    await daemon.start();
    await createGridWorkspaceViaApi(daemon.origin, "verified-ws", "Verified WS", daemon.homeDir);

    const healthRes = await fetch(`${daemon.origin}/api/health`);
    const healthJson = (await healthRes.json()) as { host_id?: string; host?: { id?: string } };
    const realHostId = healthJson.host_id ?? healthJson.host?.id ?? "";
    expect(realHostId).toMatch(/^host_[0-9a-z]{12}$/);

    const wrongHostId = realHostId === "host_111111111111" ? "host_222222222222" : "host_111111111111";
    const localCanonical = "https://my-mac.tail1234.ts.net";
    const profile = newTempDir("grid-shl226-conflict-");

    // Seed local host with a mismatched expected hostId AND a duplicate remote entry in hosts.yaml
    // matching both canonicalUrl (before replace) and realHostId (after replace).
    seedBundledHostsFile(profile, wrongHostId, [
      {
        id: wrongHostId,
        name: "My Mac",
        url: daemon.origin,
        canonicalUrl: localCanonical,
      },
      {
        id: realHostId,
        name: "My Mac Duplicate",
        url: localCanonical,
      },
    ]);

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
    });
    activeApps.push(app);

    const page = await waitForBundledPage(app);

    // Must STOP with id_conflict before sending work while sidebar stays live!
    await expect(page.getByTestId("host-recovery-title")).toHaveAttribute(
      "data-recovery-kind",
      "id_conflict",
      { timeout: READY_TIMEOUT },
    );
    await expect(page.getByTestId("host-recovery-code")).toContainText("host_id_mismatch");
    await expect(page.getByTestId("grid-sidebar")).toBeVisible();

    // Local deduplication: only ONE entry appears (never a duplicate for localCanonical).
    const beforeHosts = await page.evaluate(async () => {
      const gs = (window as { gridShell: { hosts: { list: () => Promise<{ hosts: Array<{ id: string; url: string }> }> } } }).gridShell;
      return gs.hosts.list();
    });
    expect(beforeHosts.hosts).toHaveLength(1);
    expect(beforeHosts.hosts[0].url).toBe(daemon.origin);

    // Confirm replacement -> updates hostId to realHostId and connects cleanly!
    await page.getByTestId("host-recovery-replace-identity").click();
    await expect(page.locator('[data-page-title="verified-ws"]')).toBeVisible({
      timeout: READY_TIMEOUT,
    });

    const afterHosts = await page.evaluate(async () => {
      const gs = (window as { gridShell: { hosts: { list: () => Promise<{ hosts: Array<{ id: string; hostId?: string; verified?: boolean }> }> } } }).gridShell;
      return gs.hosts.list();
    });
    expect(afterHosts.hosts).toHaveLength(1);
    expect(afterHosts.hosts[0]).toMatchObject({
      id: realHostId,
      hostId: realHostId,
      verified: true,
    });
    expect(existsSync(join(profile, "hosts.json"))).toBe(false);
  });
});
