/**
 * Desktop shell Playwright E2E suite for canonical HTTPS Tab URLs and
 * `grid://open?url=...` handoff revalidation, cross-host switching with
 * outgoing layout preservation, normal 401 auth retention, arbitrary redirect
 * rejection, and visible unregistered-origin diagnostics without active-host
 * fallback.
 *
 * Shared setup:
 * - `beforeAll` / `afterAll` build an isolated headless `gridd` binary in a
 *   throwaway temp directory.
 * - `beforeEach` / `afterEach` provision fresh `mkdtemp` userData profiles
 *   and isolated `IsolatedGridDaemon` instances (including a token-protected
 *   `daemonB` with `GRID_API_TOKEN`) and clean up all processes on exit.
 */
import { expect, test, type ElectronApplication, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import http from "node:http";
import https from "node:https";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  allocateFreePort,
  buildBackendBinary,
  closeElectronApp,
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

test.beforeAll(async () => {
  buildTmpDir = mkdtempSync(join(tmpdir(), "grid-tab-handoff-gridd-"));
  griddBin = buildBackendBinary("gridd", buildTmpDir);
});

test.afterAll(async () => {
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

function newTempDir(prefix: string): string {
  const dir = mkdtempSync(join(tmpdir(), prefix));
  activeProfiles.push(dir);
  return dir;
}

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
  if (!wsRes.ok) {
    throw new Error(`GET /api/grid/workspace failed: ${wsRes.status}`);
  }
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
  if (!pageRes.ok) {
    throw new Error(`POST /api/grid/pages failed: ${pageRes.status} ${await pageRes.text()}`);
  }
  const created = (await pageRes.json()) as {
    page: { id: string };
    tab: { id: string };
  };
  return { pageId: created.page.id, tabId: created.tab.id };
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

async function emitOpenUrl(app: ElectronApplication, deepLinkUrl: string): Promise<void> {
  await app.evaluate(({ app: electronApp }, rawUrl) => {
    electronApp.emit("open-url", { preventDefault: () => {} }, rawUrl);
  }, deepLinkUrl);
}

function writeDaemonCanonicalOriginConfig(daemon: IsolatedGridDaemon, origin: string): void {
  writeFileSync(join(daemon.configDir, "config.yaml"), `canonical_origin: "${origin}"\n`, "utf8");
}

async function startLocalHttpsProxyFixture(
  targetOrigin: string,
  certDir: string,
): Promise<{ port: number; close: () => Promise<void> }> {
  const keyPath = join(certDir, "fixture-key.pem");
  const certPath = join(certDir, "fixture-cert.pem");
  execFileSync(
    "openssl",
    [
      "req",
      "-x509",
      "-newkey",
      "rsa:2048",
      "-nodes",
      "-keyout",
      keyPath,
      "-out",
      certPath,
      "-days",
      "1",
      "-subj",
      "/CN=grid-fixture.test",
    ],
    { stdio: "pipe", timeout: 10_000 },
  );

  const target = new URL(targetOrigin);
  const server = https.createServer(
    {
      key: readFileSync(keyPath),
      cert: readFileSync(certPath),
    },
    (req, res) => {
      const upstream = http.request(
        {
          hostname: target.hostname,
          port: Number(target.port),
          path: req.url,
          method: req.method,
          headers: req.headers,
        },
        (upRes) => {
          res.writeHead(upRes.statusCode ?? 502, upRes.headers);
          upRes.pipe(res);
        },
      );
      upstream.on("error", (err) => {
        res.writeHead(502, { "Content-Type": "text/plain" });
        res.end(`proxy error: ${err.message}`);
      });
      req.pipe(upstream);
    },
  );

  await new Promise<void>((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => resolve());
  });
  const addr = server.address();
  if (!addr || typeof addr === "string") {
    server.close();
    throw new Error("failed to bind local HTTPS fixture port");
  }
  return {
    port: addr.port,
    close: () =>
      new Promise<void>((resolve) => {
        server.close(() => resolve());
      }),
  };
}

function httpsGetText(
  port: number,
  path: string,
  headers: Record<string, string> = {},
): Promise<{ status: number; body: string }> {
  return new Promise((resolve, reject) => {
    const req = https.request(
      {
        hostname: "127.0.0.1",
        port,
        path,
        method: "GET",
        headers,
        rejectUnauthorized: false,
      },
      (res) => {
        const chunks: Buffer[] = [];
        res.on("data", (c: Buffer) => chunks.push(c));
        res.on("end", () =>
          resolve({
            status: res.statusCode ?? 0,
            body: Buffer.concat(chunks).toString("utf8"),
          }),
        );
      },
    );
    req.on("error", reject);
    req.end();
  });
}

test.describe("Desktop shell canonical Tab link & grid://open handoff", () => {
  /**
   * Proves: `grid://open?url=<encoded-canonical-HTTPS-URL>` switches to the
   * matched registered host, preserves the previous host's layout and Tab
   * selection, and retains normal `401` bearer-token authentication on the
   * target host before focusing the target Tab.
   *
   * Steps:
   * 1. Start `daemonA` (unauthenticated, 2 Pages) and `daemonB` (`GRID_API_TOKEN=secret-token-b`).
   * 2. Seed `hosts.json` with `host-a` (`https://host-a.example.org`, active) and `host-b` (`https://host-b.example.org`).
   * 3. Launch bundled Electron, navigate `host-a` to `tabA2` (`pageA2`), and confirm `tabA2` is focused.
   * 4. Emit `grid://open?url=https%3A%2F%2Fhost-b.example.org%2F<tabB>` via `open-url`.
   * 5. Verify `host-b` presents the normal `401` auth prompt (`host-recovery-auth-form`), submit `secret-token-b`, and verify `host-b` focuses `tabB`.
   * 6. Switch back to `host-a` and verify `host-a` preserved `pageA2` and `tabA2`.
   */
  test("grid://open switches cross-host, retains 401 auth, and preserves previous host layout", async () => {
    test.setTimeout(60_000);
    const portA = await allocateFreePort();
    const portB = await allocateFreePort();
    const daemonA = new IsolatedGridDaemon(griddBin, portA, "handoff-a");
    const daemonB = new IsolatedGridDaemon(griddBin, portB, "handoff-b", [], {
      GRID_API_TOKEN: "secret-token-b",
    });
    writeDaemonCanonicalOriginConfig(daemonA, "https://host-a.example.org");
    writeDaemonCanonicalOriginConfig(daemonB, "https://host-b.example.org");
    activeDaemons.push(daemonA, daemonB);
    await Promise.all([daemonA.start(), daemonB.start()]);

    await createWebviewPage(daemonA.origin, "AlphaOne");
    const pageA2 = await createWebviewPage(daemonA.origin, "AlphaTwo");
    const pageB = await createWebviewPage(daemonB.origin, "BetaOne", "secret-token-b");

    const profile = newTempDir("grid-handoff-profile-");
    const ids = seedBundledHostsFile(profile, "host-a", [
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
    const hostAId = ids["host-a"];
    const hostBId = ids["host-b"];

    const app = await launchShell(profile, {
      args: ["--bundled-ui"],
      env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
    });
    activeApps.push(app);

    const winA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get(),
      )) as { hostId: string | null };
      return b.hostId === hostAId;
    });

    // Navigate Host A to pageA2 / tabA2 so outgoing layout differs from initial selection.
    await winA.evaluate(async ([idA, tabPath]) => {
      await (window as { gridShell: { hosts: { openPath: (id: string, p: string) => Promise<unknown> } } }).gridShell.hosts.openPath(idA, tabPath);
    }, [hostAId, `/${pageA2.tabId}`] as const);
    await expect(winA.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      pageA2.tabId,
      { timeout: READY_TIMEOUT },
    );

    // Emit grid://open targeting token-protected Host B.
    const deepLink = `grid://open?url=${encodeURIComponent(`https://host-b.example.org/${pageB.tabId}`)}`;
    await emitOpenUrl(app, deepLink);

    const winB = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get(),
      )) as { hostId: string | null };
      return b.hostId === hostBId;
    });

    // Normal 401 auth prompt must be retained (no auth bypass).
    await expect(winB.getByTestId("host-recovery-auth-form")).toBeVisible({ timeout: READY_TIMEOUT });
    await winB.getByTestId("host-recovery-auth-token-input").fill("secret-token-b");
    await winB.getByTestId("host-recovery-auth-submit").click();

    await expect(winB.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      pageB.tabId,
      { timeout: READY_TIMEOUT },
    );

    // Switch back to Host A and verify its outgoing layout/selection stayed intact.
    await winB.evaluate(async (idA) => {
      await (window as { gridShell: { hosts: { switch: (id: string) => Promise<unknown> } } }).gridShell.hosts.switch(idA);
    }, hostAId);
    const returnedA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get(),
      )) as { hostId: string | null };
      return b.hostId === hostAId;
    });
    await expect(returnedA.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-selected-page-id",
      pageA2.pageId,
    );
    await expect(returnedA.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      pageA2.tabId,
    );
  });

  /**
   * Proves: cold-start `grid://open?url=...` argv handoff focuses the target
   * Tab, while arbitrary redirect targets and unregistered origins surface
   * visible `deeplink:error` diagnostics in Grid.app without ever falling back
   * to the active host.
   *
   * Steps:
   * 1. Start `daemonA` with two Pages (`page1`/`tab1`, `page2`/`tab2`).
   * 2. Cold-launch Electron with `--bundled-ui` and argv `grid://open?url=https%3A%2F%2Fhost-a.example.org%2F<tab2>`.
   * 3. Verify `winA` boots directly onto `/${tab2}` and focuses `tab2`.
   * 4. Emit `grid://open?url=javascript%3Aalert(1)` and `grid://open?url=...&redirect=https://evil.example.com`, asserting visible `invalid_url` diagnostic and zero navigation away from `tab2`.
   * 5. Emit `grid://open?url=https%3A%2F%2Funregistered.example.org%2F<tab1>`, asserting visible `unregistered_origin` diagnostic naming `https://unregistered.example.org` without falling back to `tab1` on `host-a`.
   */
  test("handles cold-start grid://open argv and surfaces visible errors on arbitrary redirects and unregistered origins", async () => {
    test.setTimeout(60_000);
    const portA = await allocateFreePort();
    const daemonA = new IsolatedGridDaemon(griddBin, portA, "handoff-reject");
    writeDaemonCanonicalOriginConfig(daemonA, "https://host-a.example.org");
    activeDaemons.push(daemonA);
    await daemonA.start();

    const p1 = await createWebviewPage(daemonA.origin, "One");
    const p2 = await createWebviewPage(daemonA.origin, "Two");

    const profile = newTempDir("grid-handoff-reject-profile-");
    const rejectIds = seedBundledHostsFile(profile, "host-a", [
      {
        id: "host-a",
        name: "Host A",
        url: daemonA.origin,
        canonicalUrl: "https://host-a.example.org",
      },
    ]);
    const rejectHostA = rejectIds["host-a"];

    const coldLink = `grid://open?url=${encodeURIComponent(`https://host-a.example.org/${p2.tabId}`)}`;
    const app = await launchShell(profile, {
      args: ["--bundled-ui", coldLink],
      env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
    });
    activeApps.push(app);

    const winA = await waitForBundledPage(app, async (p) => {
      const b = (await p.evaluate(() =>
        (window as { gridShell: { host: { get: () => Promise<{ hostId: string | null }> } } }).gridShell.host.get(),
      )) as { hostId: string | null };
      return b.hostId === rejectHostA;
    });
    await expect(winA.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      p2.tabId,
      { timeout: READY_TIMEOUT },
    );

    // Reject arbitrary redirect / non-canonical target.
    await emitOpenUrl(app, "grid://open?url=javascript%3Aalert(1)");
    await expect(winA.getByTestId("grid-v2-deeplink-error")).toHaveAttribute(
      "data-error-reason",
      "invalid_url",
      { timeout: READY_TIMEOUT },
    );
    await winA.getByTestId("grid-v2-dismiss-deeplink-error").click();

    await emitOpenUrl(
      app,
      `grid://open?url=${encodeURIComponent(`https://host-a.example.org/${p1.tabId}`)}&redirect=https%3A%2F%2Fevil.example.com`,
    );
    await expect(winA.getByTestId("grid-v2-deeplink-error")).toHaveAttribute(
      "data-error-reason",
      "invalid_url",
      { timeout: READY_TIMEOUT },
    );
    await expect(winA.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      p2.tabId,
    );
    await winA.getByTestId("grid-v2-dismiss-deeplink-error").click();

    // Reject unregistered origin visibly without falling back to Host A's p1.tabId.
    await emitOpenUrl(
      app,
      `grid://open?url=${encodeURIComponent(`https://unregistered.example.org/${p1.tabId}`)}`,
    );
    const errBanner = winA.getByTestId("grid-v2-deeplink-error");
    await expect(errBanner).toHaveAttribute("data-error-reason", "unregistered_origin", {
      timeout: READY_TIMEOUT,
    });
    await expect(errBanner).toContainText("https://unregistered.example.org");
    await expect(winA.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      p2.tabId,
    );
  });

  /**
   * Proves: a fresh host starts ID-only (Copy Link disabled, HTTPS handoff 404),
   * configuring `canonical_origin` live enables Copy Link on the already-connected
   * Grid.app without restart, the real local HTTPS fixture handoff HTML produces
   * a trusted `grid://open?url=...` link ignoring spoofed headers that focuses
   * the Tab before and after a Page move + `gridd` restart, and reconfiguring or
   * clearing `canonical_origin` refreshes Grid.app live and rejects the old origin.
   *
   * Steps:
   * 1. Start a fresh isolated `gridd` (no `canonical_origin`), create two Pages (`p1`, `p2`), start a local HTTPS reverse-proxy fixture in front of `gridd`, and launch bundled Grid.app connected to the host.
   * 2. Verify Copy Link is disabled on `p1.tabId` and `GET /<p2.tabId>` over the local HTTPS fixture returns 404.
   * 3. Apply `POST /api/settings {"canonical_origin":"https://grid-fixture.test:<httpsPort>"}` without restarting `gridd` or Grid.app, and assert Copy Link enables automatically with the exact configured HTTPS URL.
   * 4. Fetch `GET /<p2.tabId>` over the local HTTPS fixture with spoofed `Host` / `X-Forwarded-Host` headers, extract the trusted `grid://open?url=...` href, emit it via `open-url`, and assert Grid.app focuses `p2.tabId`.
   * 5. Move `p2.tabId` to a new Page, restart `gridd`, switch Grid.app to `p1.tabId`, re-emit the exact same HTTPS handoff link, and assert Grid.app focuses `p2.tabId` on its moved Page.
   * 6. Reconfigure `canonical_origin` to `https://grid-renamed.test:<httpsPort>`, assert Copy Link updates without restart and the old origin is rejected with `unregistered_origin`, then clear (`null`) and assert Copy Link disables again without restart.
   */
  test("fresh host enables Copy Link without restart, completes real local HTTPS handoff across move and restart, and rejects old origin on change", async () => {
    test.setTimeout(90_000);
    const port = await allocateFreePort();
    const daemon = new IsolatedGridDaemon(griddBin, port, "handoff-live-https");
    activeDaemons.push(daemon);
    await daemon.start();

    const p1 = await createWebviewPage(daemon.origin, "LiveOne");
    const p2 = await createWebviewPage(daemon.origin, "LiveTwo");

    const certDir = newTempDir("grid-https-fixture-");
    const httpsFixture = await startLocalHttpsProxyFixture(daemon.origin, certDir);
    const origin1 = `https://grid-fixture.test:${httpsFixture.port}`;
    const origin2 = `https://grid-renamed.test:${httpsFixture.port}`;

    try {
      const profile = newTempDir("grid-live-https-profile-");
      const liveIds = seedBundledHostsFile(profile, "host-live", [
        {
          id: "host-live",
          name: "Live Host",
          url: daemon.origin,
        },
      ]);
      const hostLiveId = liveIds["host-live"];

      const app = await launchShell(profile, {
        args: ["--bundled-ui"],
        env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
      });
      activeApps.push(app);

      const win = await waitForBundledPage(app, async (p) => {
        const b = (await p.evaluate(() =>
          (
            window as {
              gridShell: { host: { get: () => Promise<{ hostId: string | null }> } };
            }
          ).gridShell.host.get(),
        )) as { hostId: string | null };
        return b.hostId === hostLiveId;
      });

      // Focus p1 and verify fresh host is ID-only (Copy Link disabled) and HTTPS handoff fails closed (404).
      await win.evaluate(async ([idLive, tabPath]) => {
        await (
          window as {
            gridShell: { hosts: { openPath: (id: string, p: string) => Promise<unknown> } };
          }
        ).gridShell.hosts.openPath(idLive, tabPath);
      }, [hostLiveId, `/${p1.tabId}`] as const);
      await expect(win.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        p1.tabId,
        { timeout: READY_TIMEOUT },
      );
      const copyLinkP1 = win.getByTestId(`grid-v2-copy-link-${p1.tabId}`);
      await expect(copyLinkP1).toBeDisabled({ timeout: READY_TIMEOUT });

      const preHandoff = await httpsGetText(httpsFixture.port, `/${p2.tabId}`, {
        Host: "evil.example.com",
        "X-Forwarded-Host": "evil.example.com",
      });
      expect(preHandoff.status).toBe(404);

      // Configure canonical_origin live WITHOUT restarting gridd or Grid.app.
      const setRes = await fetch(`${daemon.origin}/api/settings`, {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Grid-Api-Version": "2" },
        body: JSON.stringify({ canonical_origin: origin1 }),
      });
      expect(setRes.status).toBe(200);

      // Connected Grid.app refreshes automatically and enables Copy Link with the exact HTTPS URL.
      await expect(copyLinkP1).toBeEnabled({ timeout: READY_TIMEOUT });
      await expect(copyLinkP1).toHaveAttribute(
        "title",
        `Copy Link (${origin1}/${p1.tabId})`,
        { timeout: READY_TIMEOUT },
      );

      // Real local HTTPS handoff fetch with spoofed headers -> trusted grid://open link.
      const handoff = await httpsGetText(httpsFixture.port, `/${p2.tabId}`, {
        Host: "evil.example.com",
        "X-Forwarded-Host": "evil.example.com",
      });
      expect(handoff.status).toBe(200);
      expect(handoff.body).not.toContain("evil.example.com");
      const hrefMatch = handoff.body.match(/id="open-in-grid"[^>]*href="([^"]+)"/);
      expect(hrefMatch).not.toBeNull();
      const extractedDeepLink = hrefMatch![1];
      expect(extractedDeepLink).toBe(
        `grid://open?url=${encodeURIComponent(`${origin1}/${p2.tabId}`)}`,
      );

      // Wait briefly for ShellCanonicalUrlReporter to persist canonicalUrl in prefs.json, then hand off.
      await expect
        .poll(
          async () => {
            const res = (await win.evaluate(() =>
              (
                window as {
                  gridShell: {
                    hosts: {
                      list: () => Promise<{ hosts?: Array<{ id: string; canonicalUrl?: string }> }>;
                    };
                  };
                }
              ).gridShell.hosts.list(),
            )) as { hosts?: Array<{ id: string; canonicalUrl?: string }> };
            return res.hosts?.find((s) => s.id === hostLiveId)?.canonicalUrl ?? "";
          },
          { timeout: READY_TIMEOUT },
        )
        .toBe(origin1);

      await emitOpenUrl(app, extractedDeepLink);
      await expect(win.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        p2.tabId,
        { timeout: READY_TIMEOUT },
      );

      // Move p2.tabId to a new Page, restart gridd, switch back to p1, and verify exact HTTPS URL still resolves onto moved Page.
      const wsRes = await fetch(`${daemon.origin}/api/grid/workspace`, {
        headers: { "X-Grid-Api-Version": "2" },
      });
      const wsBody = (await wsRes.json()) as { workspace: { rev: number } };
      const mvRes = await fetch(`${daemon.origin}/api/grid/tabs/${p2.tabId}/move`, {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Grid-Api-Version": "2" },
        body: JSON.stringify({
          expected_rev: wsBody.workspace.rev,
          target: { mode: "new_page", page_title: "MovedLivePage" },
        }),
      });
      expect(mvRes.status).toBe(200);
      const moved = (await mvRes.json()) as { target_page_id: string };
      expect(moved.target_page_id).not.toBe(p2.pageId);

      await daemon.stop();
      await daemon.start();

      await win.evaluate(async ([idLive, tabPath]) => {
        await (
          window as {
            gridShell: { hosts: { openPath: (id: string, p: string) => Promise<unknown> } };
          }
        ).gridShell.hosts.openPath(idLive, tabPath);
      }, [hostLiveId, `/${p1.tabId}`] as const);
      await expect(win.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        p1.tabId,
        { timeout: READY_TIMEOUT },
      );

      await emitOpenUrl(app, extractedDeepLink);
      await expect(win.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        moved.target_page_id,
        { timeout: READY_TIMEOUT },
      );
      await expect(win.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        p2.tabId,
        { timeout: READY_TIMEOUT },
      );

      // Reconfigure canonical_origin to origin2 -> Copy Link updates live, old origin1 rejected visibly.
      const renameRes = await fetch(`${daemon.origin}/api/settings`, {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Grid-Api-Version": "2" },
        body: JSON.stringify({ canonical_origin: origin2 }),
      });
      expect(renameRes.status).toBe(200);

      const copyLinkP2 = win.getByTestId(`grid-v2-copy-link-${p2.tabId}`);
      await expect(copyLinkP2).toHaveAttribute(
        "title",
        `Copy Link (${origin2}/${p2.tabId})`,
        { timeout: READY_TIMEOUT },
      );
      await expect
        .poll(
          async () => {
            const res = (await win.evaluate(() =>
              (
                window as {
                  gridShell: {
                    hosts: {
                      list: () => Promise<{ hosts?: Array<{ id: string; canonicalUrl?: string }> }>;
                    };
                  };
                }
              ).gridShell.hosts.list(),
            )) as { hosts?: Array<{ id: string; canonicalUrl?: string }> };
            return res.hosts?.find((s) => s.id === hostLiveId)?.canonicalUrl ?? "";
          },
          { timeout: READY_TIMEOUT },
        )
        .toBe(origin2);

      // Old origin1 link must now be rejected visibly as unregistered_origin!
      await emitOpenUrl(app, extractedDeepLink);
      await expect(win.getByTestId("grid-v2-deeplink-error")).toHaveAttribute(
        "data-error-reason",
        "unregistered_origin",
        { timeout: READY_TIMEOUT },
      );
      await win.getByTestId("grid-v2-dismiss-deeplink-error").click();

      // Clear canonical_origin -> Copy Link disables live without restart!
      const clearRes = await fetch(`${daemon.origin}/api/settings`, {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Grid-Api-Version": "2" },
        body: JSON.stringify({ canonical_origin: null }),
      });
      expect(clearRes.status).toBe(200);
      await expect(copyLinkP2).toBeDisabled({ timeout: READY_TIMEOUT });
    } finally {
      await httpsFixture.close();
    }
  });
});
