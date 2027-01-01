/**
 * Playwright route interceptor for Grid Pages API v2 E2E & demo specs.
 * Routes both mock host origins (`https://hk-aws-01.bat-ordinal.ts.net` and
 * `http://127.0.0.1:6133`) into an isolated in-memory `GridV2MockServer`
 * seeded from `configs/fixtures/grid-v2/workspace.json`.
 */

import type { Page, Route } from "@playwright/test";
import { GridV2MockServer } from "../../src/test-utils/grid-v2-mock-server";

export const V2_HOST_A_ID = "host_y8m4k2qx7n3p";
export const V2_HOST_B_ID = "host_9p3n7xq2k4m8";
export const V2_HOST_C_OFFLINE_ID = "host_3ab5cd7ef9gh";
export const V2_HOST_A_ORIGIN = "https://hk-aws-01.bat-ordinal.ts.net";
export const V2_HOST_B_ORIGIN = "http://127.0.0.1:6133";

function corsHeaders(reqOrigin: string | undefined): Record<string, string> {
  return {
    "Access-Control-Allow-Origin": reqOrigin || "*",
    "Access-Control-Allow-Methods": "GET, POST, OPTIONS",
    "Access-Control-Allow-Headers": "Content-Type, Authorization, X-Grid-Api-Version",
  };
}

export async function installGridV2RouteMock(
  page: Page,
  opts?: { richHarness?: boolean },
): Promise<GridV2MockServer> {
  const server = new GridV2MockServer({ richHarness: opts?.richHarness ?? true });

  const handleRoute = async (route: Route) => {
    const req = route.request();
    const reqOrigin = req.headers()["origin"];
    const method = req.method().toUpperCase();

    if (method === "OPTIONS") {
      await route.fulfill({
        status: 204,
        headers: corsHeaders(reqOrigin),
      });
      return;
    }

    const url = new URL(req.url());
    const hostId = server.resolveHostIdForUrl(req.url());
    const headers = new Headers();
    for (const [k, v] of Object.entries(req.headers())) {
      headers.set(k, v);
    }

    let body: unknown;
    const contentType = req.headers()["content-type"] ?? "";
    const rawPost = req.postData();
    if (contentType.includes("multipart/form-data")) {
      const buf = req.postDataBuffer();
      const textHead = buf ? buf.subarray(0, 4096).toString("utf8") : (rawPost ?? "");
      const match = textHead.match(/filename="([^"]+)"/);
      body = {
        filename: match?.[1] ?? "upload",
        size: buf?.length ?? rawPost?.length ?? 0,
      };
    } else if (rawPost) {
      try {
        body = JSON.parse(rawPost);
      } catch {
        await route.fulfill({
          status: 400,
          contentType: "application/json",
          headers: corsHeaders(reqOrigin),
          body: JSON.stringify({ code: "invalid_request", error: "malformed JSON" }),
        });
        return;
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
      headers: corsHeaders(reqOrigin),
      body: JSON.stringify(res.body),
    });
  };

  await page.route(`${V2_HOST_A_ORIGIN}/api/**`, handleRoute);
  await page.route(`${V2_HOST_B_ORIGIN}/api/**`, handleRoute);
  await page.route("**/api/settings*", handleRoute);
  await page.route("**/api/plans*", handleRoute);
  await page.route("**/api/plans/**", handleRoute);
  await page.route("**/api/daemon/autostart", handleRoute);
  await page.route("**/api/hosts", handleRoute);
  await page.route("**/api/hosts/**", handleRoute);
  await page.route("**/api/linear/auth/status", handleRoute);
  await page.route("**/api/tailscale/status", handleRoute);
  await page.route("**/api/gig/**", handleRoute);
  await page.route("**/api/fab-config", handleRoute);
  return server;
}
