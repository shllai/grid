/**
 * Demo: Self-hosted canonical HTTPS Tab links, headless `gridd` launch HTML
 * (Open in Grid + Download Grid remaining usable when launch is blocked),
 * SPA `/tab_<12>` focus, cross-host switching, missing Tab non-fallback error,
 * and Not Found invalid routes (`just demo grid-v2-tab-links`).
 */

import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { Page, Route } from "@playwright/test";
import {
  allocateFreePort,
  buildBackendBinary,
  IsolatedGridDaemon,
} from "../../../desktop/tests/e2e/_bundled-two-hosts";
import { GridV2MockServer } from "../../src/test-utils/grid-v2-mock-server";
import {
  V2_HOST_A_ID,
  V2_HOST_A_ORIGIN,
  V2_HOST_B_ID,
  V2_HOST_B_ORIGIN,
} from "../e2e/_grid-v2-mock";
import { beat, expect, test } from "./_demo";

async function installMock(page: Page): Promise<GridV2MockServer> {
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
    const res = server.handleRequest(hostId, method, `${url.pathname}${url.search}`, headers, body);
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

test("canonical HTTPS tab links, headless handoff HTML, SPA /tab_<12> focus, and non-fallback errors", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const buildDir = mkdtempSync(join(tmpdir(), "grid-demo-tab-links-bin-"));
  let gridd: IsolatedGridDaemon | null = null;

  try {
    const binPath = buildBackendBinary("gridd", buildDir);
    const port = await allocateFreePort();
    gridd = new IsolatedGridDaemon(binPath, port, "demo-fe-tab-links", [], {
      GRID_CODE_SERVER_PORT: String(port + 2),
    });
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

    // 1. Headless gridd GET /tab_<12> launch page (Open in Grid + Download Grid intact)
    await page.goto(`${gridd.origin}/tab_7kf3m9x2qp4d`);
    await expect(page.getByTestId("tab-handoff-page")).toBeVisible();
    await expect(page.getByTestId("tab-handoff-open")).toBeVisible();
    await expect(page.getByTestId("tab-handoff-download")).toBeVisible();
    await beat(page, 900);

    // 2. SPA /tab_<12> focus
    await installMock(page);
    await page.goto("/tab_9fx2r6m3vw7b");
    const shell = page.getByTestId("grid-v2-shell");
    await expect(shell).toHaveAttribute("data-focused-tab-id", "tab_9fx2r6m3vw7b", {
      timeout: 15_000,
    });
    await beat(page, 900);

    // 3. Missing Tab non-fallback error
    await page.goto("/tab_000000000000");
    await expect(page.getByTestId("grid-v2-tab-resolve-error")).toHaveAttribute(
      "data-error-reason",
      "missing_tab",
      { timeout: 15_000 },
    );
    await beat(page, 900);

    // 4. Invalid /_grid/ prefix -> Not Found
    await page.goto("/_grid/tab_7kf3m9x2qp4d");
    await expect(page.getByRole("heading", { name: "Page not found" })).toBeVisible({
      timeout: 10_000,
    });
    await beat(page, 800);
  } finally {
    await gridd?.destroy().catch(() => {});
    rmSync(buildDir, { recursive: true, force: true });
  }
});
