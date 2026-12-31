/**
 * End-to-end Playwright qualification suite for self-hosted canonical HTTPS Tab
 * links (`https://<fqdn>[:port]/tab_<12>`), headless `gridd` browser-to-desktop
 * handoff HTML, SPA `/tab_<12>` routing & focus, cross-host navigation with
 * layout preservation, move/restart URL survival, and non-fallback error states.
 *
 * Shared setup:
 * - `beforeAll` builds a throwaway headless `gridd` binary into an ephemeral
 *   temp directory, seeds an isolated `state.db` with `canonical_origin`
 *   `https://grid.example.org:8443`, and runs `gridd` on a private loopback
 *   port with isolated `HOME`, `XDG_STATE_HOME`, `GRID_CONFIG_DIR`, and
 *   `TMUX_TMPDIR`.
 * - SPA routing and multi-host tests intercept `/api/**` (and `/api/grid/**`
 *   on the rig origin) through an isolated in-memory `GridV2MockServer` so
 *   no live daemon or user state is touched.
 * - `afterAll` tears down the spawned `gridd` child process and temp dirs.
 */

import { expect, test, type Page, type Route } from "@playwright/test";
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import net from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { GridV2MockServer } from "../../src/test-utils/grid-v2-mock-server";
import { openPalette } from "./_ready";
import {
  V2_HOST_A_ID,
  V2_HOST_A_ORIGIN,
  V2_HOST_B_ID,
  V2_HOST_B_ORIGIN,
} from "./_grid-v2-mock";

const REPO_ROOT = join(import.meta.dirname, "..", "..", "..", "..");
const BACKEND_DIR = join(REPO_ROOT, "app", "backend");
const V2_HEADERS = { "X-Grid-Api-Version": "2" };

async function allocateFreePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      if (!addr || typeof addr === "string") {
        srv.close(() => reject(new Error("failed to allocate loopback port")));
        return;
      }
      const { port } = addr;
      srv.close((err) => {
        if (err) reject(err);
        else resolve(port);
      });
    });
  });
}

class IsolatedHeadlessGridd {
  readonly port: number;
  readonly origin: string;
  readonly rootDir: string;
  readonly stateDir: string;
  readonly configDir: string;
  readonly homeDir: string;
  readonly tmuxDir: string;
  private proc: ChildProcess | null = null;

  constructor(
    private readonly binPath: string,
    port: number,
  ) {
    this.port = port;
    this.origin = `http://127.0.0.1:${port}`;
    this.rootDir = mkdtempSync(join(tmpdir(), "grid-e2e-gridd-"));
    this.stateDir = join(this.rootDir, "state");
    this.configDir = join(this.rootDir, "config");
    this.homeDir = join(this.rootDir, "home");
    this.tmuxDir = join(this.rootDir, "tmux");
    mkdirSync(this.stateDir, { recursive: true });
    mkdirSync(this.configDir, { recursive: true });
    mkdirSync(this.homeDir, { recursive: true });
    mkdirSync(this.tmuxDir, { recursive: true });
    writeFileSync(join(this.homeDir, ".zshrc"), "PS1='$ '\n", "utf8");
  }

  async start(timeoutMs = 15_000): Promise<void> {
    if (this.proc) return;
    const child = spawn(this.binPath, [], {
      cwd: this.homeDir,
      stdio: ["ignore", "pipe", "pipe"],
      env: {
        ...process.env,
        HOME: this.homeDir,
        XDG_STATE_HOME: this.stateDir,
        XDG_CONFIG_HOME: this.configDir,
        GRID_CONFIG_DIR: this.configDir,
        GRID_HOST: "127.0.0.1",
        GRID_PORT: String(this.port),
        GRID_CODE_SERVER_PORT: String(this.port + 2),
        TMUX_TMPDIR: this.tmuxDir,
      },
    });
    this.proc = child;
    let stderrTail = "";
    let stdoutTail = "";
    child.stderr?.on("data", (chunk: Buffer) => {
      stderrTail = (stderrTail + chunk.toString("utf8")).slice(-2000);
    });
    child.stdout?.on("data", (chunk: Buffer) => {
      stdoutTail = (stdoutTail + chunk.toString("utf8")).slice(-2000);
    });
    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      if (child.exitCode !== null) {
        throw new Error(`gridd exited early (${child.exitCode}): stdout=${stdoutTail} stderr=${stderrTail}`);
      }
      try {
        const res = await fetch(`${this.origin}/api/health`);
        if (res.ok) return;
      } catch {
        // retry until listening
      }
      await new Promise((r) => setTimeout(r, 100));
    }
    throw new Error(`gridd did not become healthy on ${this.origin}`);
  }

  async stop(): Promise<void> {
    const child = this.proc;
    this.proc = null;
    if (!child || child.exitCode !== null) return;
    child.kill("SIGTERM");
    await new Promise<void>((resolve) => {
      const timer = setTimeout(() => {
        try {
          child.kill("SIGKILL");
        } catch {
          // ignore
        }
        resolve();
      }, 3_000);
      child.once("exit", () => {
        clearTimeout(timer);
        resolve();
      });
    });
  }

  async destroy(): Promise<void> {
    await this.stop();
    rmSync(this.rootDir, { recursive: true, force: true });
  }
}

async function installSameAndMultiHostMock(page: Page): Promise<GridV2MockServer> {
  const server = new GridV2MockServer({ richHarness: true });
  const handle = async (route: Route) => {
    const req = route.request();
    const reqOrigin = req.headers()["origin"];
    const method = req.method().toUpperCase();
    if (method === "OPTIONS") {
      await route.fulfill({
        status: 204,
        headers: {
          "Access-Control-Allow-Origin": reqOrigin || "*",
          "Access-Control-Allow-Methods": "GET, POST, OPTIONS",
          "Access-Control-Allow-Headers": "Content-Type, Authorization, X-Grid-Api-Version",
        },
      });
      return;
    }
    const url = new URL(req.url());
    const hostId = url.origin === V2_HOST_B_ORIGIN ? V2_HOST_B_ID : V2_HOST_A_ID;
    const headers = new Headers();
    for (const [k, v] of Object.entries(req.headers())) headers.set(k, v);
    let body: unknown;
    const rawPost = req.postData();
    if (rawPost) {
      try {
        body = JSON.parse(rawPost);
      } catch {
        body = undefined;
      }
    }
    const res = server.handleRequest(
      hostId,
      method,
      `${url.pathname}${url.search}`,
      headers,
      body,
    );
    await route.fulfill({
      status: res.status,
      contentType: "application/json",
      headers: {
        "Access-Control-Allow-Origin": reqOrigin || "*",
        "Access-Control-Allow-Methods": "GET, POST, OPTIONS",
        "Access-Control-Allow-Headers": "Content-Type, Authorization, X-Grid-Api-Version",
      },
      body: JSON.stringify(res.body),
    });
  };

  await page.route("**/api/grid/**", handle);
  await page.route(`${V2_HOST_A_ORIGIN}/api/**`, handle);
  await page.route(`${V2_HOST_B_ORIGIN}/api/**`, handle);
  return server;
}

let buildDir = "";
let gridd: IsolatedHeadlessGridd | null = null;

test.describe("Canonical HTTPS Tab links, headless gridd handoff, and SPA routing", () => {
  test.beforeAll(async ({}, testInfo) => {
    testInfo.setTimeout(60_000);
    buildDir = mkdtempSync(join(tmpdir(), "grid-e2e-tab-links-bin-"));
    const tmuxConfSrc = join(REPO_ROOT, "configs", "tmux", "default.conf");
    const tmuxConfDst = join(BACKEND_DIR, "build", "tmux.conf");
    if (!existsSync(tmuxConfDst)) {
      mkdirSync(join(BACKEND_DIR, "build"), { recursive: true });
      copyFileSync(tmuxConfSrc, tmuxConfDst);
    }
    const binPath = join(buildDir, "gridd");
    execFileSync("go", ["build", "-o", binPath, "./cmd/gridd"], {
      cwd: BACKEND_DIR,
      timeout: 90_000,
      stdio: "pipe",
    });
    const port = await allocateFreePort();
    gridd = new IsolatedHeadlessGridd(binPath, port);
    await gridd.start();
    await gridd.stop();
    execFileSync(
      "sqlite3",
      [
        join(gridd.stateDir, "grid", "grid", "state.db"),
        "UPDATE workspace SET canonical_origin = 'https://grid.example.org:8443' WHERE id = 1;",
      ],
      { stdio: "pipe", timeout: 5_000 },
    );
    await gridd.start();
  });

  test.afterAll(async () => {
    await gridd?.destroy().catch(() => {});
    if (buildDir) rmSync(buildDir, { recursive: true, force: true });
  });

  /**
   * Proves: headless `gridd` serves minimal browser-to-desktop launch HTML on
   * exact `GET /tab_<12>` with **Open in Grid** (`grid://open?url=...` built
   * from trusted `CanonicalOrigin`) and **Download Grid**, keeps both buttons
   * visible and clickable when auto-launch is blocked/declined or Grid.app is
   * absent, rejects query/redirect parameters, and returns 404 on invalid paths.
   *
   * Steps:
   * 1. Navigate browser to `${gridd.origin}/tab_7kf3m9x2qp4d` (where custom-protocol auto-launch is blocked/absent in headless Chromium).
   * 2. Verify the launch page stays intact with canonical URL text, **Open in Grid** (`grid://open?url=...`), and **Download Grid** (`releases/latest`) visible and clickable.
   * 3. Click **Open in Grid** with protocol navigation blocked/missing and verify both actions remain intact.
   * 4. Verify `GET /tab_7kf3m9x2qp4d?redirect=https://evil.example.com` returns 400 and invalid paths (`/_grid/tab_7kf3m9x2qp4d`, `/tab_bad`, `/tab_7kf3m9x2qp4d/extra`, `/board/conductors`) return 404 (`headless_server`).
   */
  test("headless gridd serves minimal launch HTML and keeps Open in Grid + Download Grid usable when launch is blocked", async ({
    page,
    request,
  }) => {
    test.setTimeout(30_000);
    if (!gridd) throw new Error("gridd not started");

    await page.goto(`${gridd.origin}/tab_7kf3m9x2qp4d`);

    await expect(page.getByTestId("tab-handoff-page")).toBeVisible();
    await expect(page.getByTestId("tab-handoff-canonical-url")).toHaveText(
      "https://grid.example.org:8443/tab_7kf3m9x2qp4d",
    );

    const openBtn = page.getByTestId("tab-handoff-open");
    const downloadBtn = page.getByTestId("tab-handoff-download");
    await expect(openBtn).toBeVisible();
    await expect(openBtn).toHaveAttribute(
      "href",
      "grid://open?url=https%3A%2F%2Fgrid.example.org%3A8443%2Ftab_7kf3m9x2qp4d",
    );
    await expect(downloadBtn).toBeVisible();
    await expect(downloadBtn).toHaveAttribute(
      "href",
      "https://github.com/shllai/grid/releases/latest",
    );

    // Clicking Open in Grid when Grid.app is missing / blocked must leave both controls visible.
    await openBtn.click();
    await expect(openBtn).toBeVisible();
    await expect(downloadBtn).toBeVisible();

    const redirectRes = await request.get(
      `${gridd.origin}/tab_7kf3m9x2qp4d?redirect=https://evil.example.com`,
    );
    expect(redirectRes.status()).toBe(400);

    for (const badPath of [
      "/_grid/tab_7kf3m9x2qp4d",
      "/tab_bad",
      "/tab_7kf3m9x2qp4d/extra",
      "/board/conductors",
    ]) {
      const res = await request.get(`${gridd.origin}${badPath}`);
      expect(res.status(), badPath).toBe(404);
      const body = (await res.json()) as { code?: string };
      expect(body.code).toBe("headless_server");
    }
  });

  /**
   * Proves: the exact same canonical Tab URL survives a same-host Tab move
   * across Pages AND a `gridd` daemon restart, resolving to the Tab's updated
   * Page and focusing it cleanly in the SPA.
   *
   * Steps:
   * 1. Create a Page and webview Tab on real headless `gridd`, then move the Tab to a second Page and restart `gridd` on the same `state.db`.
   * 2. Verify `GET /api/grid/resolve?target=https://grid.example.org:8443/<tab_id>` returns the moved Page ID after restart.
   * 3. Load `/tab_9fx2r6m3vw7b` in the SPA, move `tab_9fx2r6m3vw7b` onto `pg_3mx8k4qp9w2d`, reload `/tab_9fx2r6m3vw7b`, and verify the SPA focuses `pg_3mx8k4qp9w2d` and `tab_9fx2r6m3vw7b`.
   */
  test("canonical Tab URL resolves to the updated Page after move and gridd restart", async ({
    page,
    request,
  }) => {
    test.setTimeout(30_000);
    if (!gridd) throw new Error("gridd not started");

    const wsRes = await request.get(`${gridd.origin}/api/grid/workspace`, { headers: V2_HEADERS });
    const ws = (await wsRes.json()) as { workspace: { rev: number } };
    const p1Res = await request.post(`${gridd.origin}/api/grid/pages`, {
      headers: V2_HEADERS,
      data: {
        expected_rev: ws.workspace.rev,
        title: "OriginPage",
        tab: { kind: "webview", title: "Docs", webview: { url: "https://example.org/docs" } },
      },
    });
    expect(p1Res.ok()).toBe(true);
    const p1 = (await p1Res.json()) as {
      workspace: { rev: number };
      page: { id: string };
      tab: { id: string; canonical_url: string };
    };
    const tabId = p1.tab.id;
    const canonicalUrl = `https://grid.example.org:8443/${tabId}`;
    expect(p1.tab.canonical_url).toBe(canonicalUrl);

    const mvRes = await request.post(`${gridd.origin}/api/grid/tabs/${tabId}/move`, {
      headers: V2_HEADERS,
      data: {
        expected_rev: p1.workspace.rev,
        target: { mode: "new_page", page_title: "MovedPage" },
      },
    });
    expect(mvRes.ok()).toBe(true);
    const moved = (await mvRes.json()) as { tab: { page_id: string } };
    const movedPageId = moved.tab.page_id;
    expect(movedPageId).not.toBe(p1.page.id);

    // Restart gridd on the same state.db and verify the exact same canonical URL resolves to MovedPage.
    await gridd.stop();
    await gridd.start();

    const afterRes = await request.get(
      `${gridd.origin}/api/grid/resolve?target=${encodeURIComponent(canonicalUrl)}`,
      { headers: V2_HEADERS },
    );
    expect(afterRes.ok()).toBe(true);
    const resolved = (await afterRes.json()) as { page_id: string; canonical_url: string };
    expect(resolved.page_id).toBe(movedPageId);
    expect(resolved.canonical_url).toBe(canonicalUrl);

    // Verify SPA /tab_<12> focus & post-move reload survival.
    await installSameAndMultiHostMock(page);
    await page.goto("/tab_9fx2r6m3vw7b");
    const shell = page.getByTestId("grid-v2-shell");
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_6rv2t8yn4h5c", {
      timeout: 15_000,
    });
    await expect(shell).toHaveAttribute("data-focused-tab-id", "tab_9fx2r6m3vw7b");

    await page.getByTestId("grid-v2-overflow-tab_9fx2r6m3vw7b").click();
    await page.getByTestId("grid-v2-menu-move-tab_9fx2r6m3vw7b").click();
    await page.getByTestId("grid-v2-menu-move-page-pg_3mx8k4qp9w2d").click();
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_3mx8k4qp9w2d");

    await page.goto("/tab_9fx2r6m3vw7b");
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_3mx8k4qp9w2d", {
      timeout: 15_000,
    });
    await expect(shell).toHaveAttribute("data-focused-tab-id", "tab_9fx2r6m3vw7b");
  });

  /**
   * Proves: missing/retired Tabs fail visibly without falling back to another
   * Tab or Page, and invalid routes render `NotFoundPage`.
   *
   * Steps:
   * 1. Navigate to `/tab_000000000000` (missing Tab) and assert `grid-v2-tab-resolve-error` appears with `missing_tab` without focusing another Tab.
   * 2. Load `/tab_9fx2r6m3vw7b`, close/retire it, revisit `/tab_9fx2r6m3vw7b`, and assert `data-error-reason="retired_tab"`.
   * 3. Navigate to invalid routes (`/_grid/tab_7kf3m9x2qp4d`, `/tab_bad`, `/tab_7kf3m9x2qp4d/extra`, `/hexokit/12`, `/board/conductors`) and assert `Page not found`.
   */
  test("missing/retired Tabs fail visibly and invalid routes render NotFoundPage", async ({
    page,
  }) => {
    test.setTimeout(60_000);
    await installSameAndMultiHostMock(page);

    await page.goto("/tab_000000000000");
    await expect(page.getByTestId("grid-v2-tab-resolve-error")).toHaveAttribute(
      "data-error-reason",
      "missing_tab",
      { timeout: 15_000 },
    );

    // Retire tab_9fx2r6m3vw7b then revisit /tab_9fx2r6m3vw7b
    await page.goto("/tab_9fx2r6m3vw7b");
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      "tab_9fx2r6m3vw7b",
      { timeout: 15_000 },
    );
    await page.getByTestId("grid-v2-overflow-tab_9fx2r6m3vw7b").click();
    await page.getByTestId("grid-v2-menu-close-tab_9fx2r6m3vw7b").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_9fx2r6m3vw7b")).toHaveCount(0);

    await page.goto("/tab_9fx2r6m3vw7b");
    await expect(page.getByTestId("grid-v2-tab-resolve-error")).toHaveAttribute(
      "data-error-reason",
      "retired_tab",
      { timeout: 15_000 },
    );

    for (const badPath of [
      "/_grid/tab_7kf3m9x2qp4d",
      "/tab_bad",
      "/tab_7kf3m9x2qp4d/extra",
      "/hexokit/12",
      "/board/conductors",
    ]) {
      await page.goto(badPath);
      await expect(page.getByRole("heading", { name: "Page not found" }), badPath).toBeVisible({
        timeout: 10_000,
      });
    }
  });

  /**
   * Proves: cross-host Tab selection preserves the outgoing host's layout,
   * offline hosts fail visibly, and unregistered canonical origins pasted into
   * Command Palette fail visibly without falling back to the active host.
   *
   * Steps:
   * 1. Open `/__grid-v2` on desktop (1280×800) and select Scratch on Host A.
   * 2. Click Host B's Tab to switch hosts, then click Host C (Offline) to verify the offline diagnostic.
   * 3. Switch back to Host A and verify Scratch remained selected.
   * 4. Open Command Palette, paste an unregistered canonical HTTPS Tab URL, and verify the disabled unregistered-origin diagnostic leaves Host A untouched.
   */
  test("cross-host navigation preserves previous host layout and unregistered origins / offline hosts fail visibly", async ({
    page,
  }) => {
    test.setTimeout(30_000);
    await installSameAndMultiHostMock(page);

    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto("/__grid-v2");
    const shell = page.getByTestId("grid-v2-shell");
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID, { timeout: 15_000 });
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_6rv2t8yn4h5c");

    // Switch to Host B's Tab
    await page.getByTestId("grid-v2-select-page-pg_8st5vw2yz4ab").click();
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_B_ID);
    await expect(shell).toHaveAttribute("data-focused-tab-id", "tab_3mn7pq5rs9tv");

    // Offline host shows offline diagnostic
    await page.getByTestId("grid-v2-host-btn-host_3ab5cd7ef9gh").click();
    await expect(page.getByTestId("grid-v2-host-offline-stage")).toContainText("gpu-02 · Offline");

    // Switch back to Host A -> Scratch selection preserved
    await page.getByTestId(`grid-v2-host-btn-${V2_HOST_A_ID}`).click();
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID);
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_6rv2t8yn4h5c");

    // Unregistered origin pasted into Command Palette fails visibly without falling back to Host A
    const paletteInput = await openPalette(page);
    await paletteInput.fill("https://unregistered.example.org/tab_7kf3m9x2qp4d");
    await expect(page.getByRole("option")).toContainText(
      "Unregistered Grid host origin: https://unregistered.example.org",
    );
    await page.keyboard.press("Escape");
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID);
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_6rv2t8yn4h5c");
  });
});
