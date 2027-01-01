/**
 * End-to-end Playwright qualification suite for self-hosted canonical HTTPS Tab
 * links (`https://<fqdn>[:port]/tab_<12>`), headless `gridd` browser-to-desktop
 * handoff HTML, SPA `/tab_<12>` routing & focus, cross-host navigation with
 * layout preservation, move/restart URL survival, and non-fallback error states.
 *
 * Shared setup:
 * - `beforeAll` builds a throwaway headless `gridd` binary into an ephemeral
 *   temp directory, configures `canonical_origin` (`https://grid.example.org:8443`)
 *   via `POST /api/settings` (no direct database edits), and runs `gridd` on a
 *   private loopback port with isolated `HOME`, `XDG_STATE_HOME`,
 *   `GRID_CONFIG_DIR`, and `TMUX_TMPDIR`.
 * - SPA routing and multi-host tests intercept `/api/**` (and `/api/grid/**`
 *   on the rig origin) through an isolated in-memory `GridV2MockServer` so
 *   no live daemon or user state is touched.
 * - `afterAll` tears down the spawned `gridd` child process and temp dirs.
 */

import { expect, test, type Page, type Route } from "@playwright/test";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  allocateFreePort,
  buildBackendBinary,
  IsolatedGridDaemon,
} from "../../../desktop/tests/e2e/_bundled-two-hosts";
import { GridV2MockServer } from "../../src/test-utils/grid-v2-mock-server";
import { openPalette } from "./_ready";
import {
  V2_HOST_A_ID,
  V2_HOST_A_ORIGIN,
  V2_HOST_B_ID,
  V2_HOST_B_ORIGIN,
} from "./_grid-v2-mock";

const V2_HEADERS = { "X-Grid-Api-Version": "2" };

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
let gridd: IsolatedGridDaemon | null = null;

test.describe("Canonical HTTPS Tab links, headless gridd handoff, and SPA routing", () => {
  test.beforeAll(async ({}, testInfo) => {
    testInfo.setTimeout(60_000);
    buildDir = mkdtempSync(join(tmpdir(), "grid-e2e-tab-links-bin-"));
    const binPath = buildBackendBinary("gridd", buildDir);
    const port = await allocateFreePort();
    gridd = new IsolatedGridDaemon(binPath, port, "fe-tab-links", [], {
      GRID_CODE_SERVER_PORT: String(port + 2),
    });
    await gridd.start();
    const setRes = await fetch(`${gridd.origin}/api/settings`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        ...V2_HEADERS,
      },
      body: JSON.stringify({ canonical_origin: "https://grid.example.org:8443" }),
    });
    if (!setRes.ok) {
      throw new Error(`POST /api/settings canonical_origin failed: ${setRes.status}`);
    }
  });

  test.afterAll(async () => {
    await gridd?.destroy().catch(() => {});
    gridd = null;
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

  /**
   * Proves: a fresh `gridd` host exposes bare Tab IDs only until configured,
   * rejects invalid explicit `canonical_origin` visibly, enables HTTPS Tab
   * links, health, handoff, and resolution live without restart when valid,
   * and immediately rejects old origins after reconfiguration or removal.
   *
   * Steps:
   * 1. Start a fresh isolated `gridd` with no `canonical_origin`, create a Tab, and verify `health` omits `canonicalUrl`, `workspace` omits `canonical_origin`/`canonical_url`, and `GET /tab_<12>` fails closed (404).
   * 2. Submit invalid `canonical_origin` (`http://bad.example.org` and `https://127.0.0.1:8443`) to `POST /api/settings` and assert HTTP 400 while host stays ID-only.
   * 3. Submit valid `canonical_origin` (`https://fresh.example.org:8443`) without restarting `gridd` and assert `health`, `workspace`, `resolve`, and `GET /tab_<12>` immediately agree.
   * 4. Reconfigure to `https://renamed.example.org`, assert the old origin returns 404 while the new origin resolves, then clear (`null`) and assert the host returns to ID-only with handoff returning 404.
   */
  test("fresh host stays ID-only until configured, applies canonical_origin live without restart, and rejects old or invalid origins", async ({
    request,
  }) => {
    test.setTimeout(45_000);
    const binPath = join(buildDir, "gridd");
    const freshPort = await allocateFreePort();
    const fresh = new IsolatedGridDaemon(binPath, freshPort, "fe-tab-links-fresh", [], {
      GRID_CODE_SERVER_PORT: String(freshPort + 2),
    });
    try {
      await fresh.start();

      const h0 = (await (await request.get(`${fresh.origin}/api/health`)).json()) as {
        canonicalUrl?: string;
      };
      expect(h0.canonicalUrl).toBeUndefined();

      const ws0 = (await (
        await request.get(`${fresh.origin}/api/grid/workspace`, { headers: V2_HEADERS })
      ).json()) as { workspace: { rev: number; canonical_origin?: string } };
      expect(ws0.workspace.canonical_origin).toBeUndefined();

      const createdRes = await request.post(`${fresh.origin}/api/grid/pages`, {
        headers: V2_HEADERS,
        data: {
          expected_rev: ws0.workspace.rev,
          title: "FreshPage",
          tab: { kind: "webview", title: "FreshTab", webview: { url: "https://example.org" } },
        },
      });
      expect(createdRes.ok()).toBe(true);
      const created = (await createdRes.json()) as {
        tab: { id: string; canonical_url?: string };
      };
      const tabId = created.tab.id;
      expect(created.tab.canonical_url).toBeUndefined();
      expect((await request.get(`${fresh.origin}/${tabId}`)).status()).toBe(404);

      // Invalid explicit canonical_origin fails visibly with 400.
      for (const bad of ["http://bad.example.org", "https://127.0.0.1:8443", "https://short"]) {
        const badRes = await request.post(`${fresh.origin}/api/settings`, {
          headers: V2_HEADERS,
          data: { canonical_origin: bad },
        });
        expect(badRes.status(), bad).toBe(400);
      }

      // Live configure without restart enables health, workspace, resolve, and handoff.
      const setRes = await request.post(`${fresh.origin}/api/settings`, {
        headers: V2_HEADERS,
        data: { canonical_origin: "https://fresh.example.org:8443" },
      });
      expect(setRes.status()).toBe(200);

      const url1 = `https://fresh.example.org:8443/${tabId}`;
      const h1 = (await (await request.get(`${fresh.origin}/api/health`)).json()) as {
        canonicalUrl?: string;
        canonicalOriginSource?: string;
      };
      expect(h1.canonicalUrl).toBe("https://fresh.example.org:8443");
      expect(h1.canonicalOriginSource).toBe("configured");

      const ws1 = (await (
        await request.get(`${fresh.origin}/api/grid/workspace`, { headers: V2_HEADERS })
      ).json()) as {
        workspace: { canonical_origin?: string; tabs: Record<string, { canonical_url?: string }> };
      };
      expect(ws1.workspace.canonical_origin).toBe("https://fresh.example.org:8443");
      expect(ws1.workspace.tabs[tabId].canonical_url).toBe(url1);

      const res1 = await request.get(
        `${fresh.origin}/api/grid/resolve?target=${encodeURIComponent(url1)}`,
        { headers: V2_HEADERS },
      );
      expect(res1.status()).toBe(200);
      const ho1 = await request.get(`${fresh.origin}/${tabId}`);
      expect(ho1.status()).toBe(200);
      expect(await ho1.text()).toContain(encodeURIComponent(url1));

      // Reconfigure to a new origin -> old origin rejected immediately, new origin resolves.
      const renameRes = await request.post(`${fresh.origin}/api/settings`, {
        headers: V2_HEADERS,
        data: { canonical_origin: "https://renamed.example.org" },
      });
      expect(renameRes.status()).toBe(200);
      const url2 = `https://renamed.example.org/${tabId}`;
      expect(
        (
          await request.get(
            `${fresh.origin}/api/grid/resolve?target=${encodeURIComponent(url1)}`,
            { headers: V2_HEADERS },
          )
        ).status(),
      ).toBe(404);
      expect(
        (
          await request.get(
            `${fresh.origin}/api/grid/resolve?target=${encodeURIComponent(url2)}`,
            { headers: V2_HEADERS },
          )
        ).status(),
      ).toBe(200);

      // Clear canonical_origin -> returns to ID-only and rejects previous origin.
      const clearRes = await request.post(`${fresh.origin}/api/settings`, {
        headers: V2_HEADERS,
        data: { canonical_origin: null },
      });
      expect(clearRes.status()).toBe(200);
      expect(
        (
          await request.get(
            `${fresh.origin}/api/grid/resolve?target=${encodeURIComponent(url2)}`,
            { headers: V2_HEADERS },
          )
        ).status(),
      ).toBe(404);
      expect((await request.get(`${fresh.origin}/${tabId}`)).status()).toBe(404);
    } finally {
      await fresh.destroy().catch(() => {});
    }
  });
});
