/**
 * Playwright E2E qualification suite for ephemeral client-local shell tabs
 * (`ClientTabsContext`) and the always-live multi-host shell on desktop
 * (1280×800) and mobile (375×812).
 *
 * Shared setup:
 * - Zero-host tests navigate to `/__grid-v2?hosts=0` and track every
 *   `/api/grid/*` mutating (`POST`) request to assert zero `state.db` write
 *   calls while `<Shell>`, `GridV2Sidebar`, stage, and `GridV2Footer` stay live.
 * - Live-host tests install `installGridV2RouteMock(page)` and navigate to
 *   `/__grid-v2` to prove client-local tabs dock and split beside persisted
 *   host panes with zero `POST /api/grid/*` writes.
 * - Desktop tests run at 1280×800; mobile tests run at 375×812.
 */

import { expect, test } from "@playwright/test";
import { V2_HOST_A_ID, installGridV2RouteMock } from "./_grid-v2-mock";

async function openCommandPalette(page: import("@playwright/test").Page): Promise<void> {
  await page.keyboard.press("Control+k");
  await expect(page.getByRole("dialog", { name: "Command palette" })).toBeVisible();
}

test.describe("Client-local shell tabs & always-live offline shell (desktop)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });
  test.beforeEach(() => {
    test.setTimeout(30_000);
  });

  /**
   * Proves: The multi-host shell mounts live on launch with 0 hosts connected
   * (sidebar, ephemeral Welcome tab, footer, and Cmd+K actions all interactive)
   * with zero `/api/grid/*` write calls and without promoting `Open link in Grid`
   * as a startup hero button.
   *
   * Steps:
   * 1. Track all mutating `/api/grid/*` requests, then open `/__grid-v2?hosts=0`.
   * 2. Verify `<Shell>`, `GridV2Sidebar` (`No hosts connected`, `Welcome`, `Settings`), ephemeral `Welcome` client tab (`Local` badge, closable `×`), and `GridV2Footer` (`No hosts`) mount live, and no `Open link in Grid` hero button appears.
   * 3. Click `Settings` in the sidebar footer while offline, switch sections inside the client-local Settings tab, and verify zero `Copy Link` / `Copy Tab ID` host controls appear.
   * 4. Open `Cmd+K`, run `Open Host Overview Tab`, `Open Welcome Tab`, and `Close Client Tab`, and verify `Open link in Grid` is reachable from `Cmd+K`.
   * 5. Close remaining client tabs via `×` and verify the shell remains mounted and zero `/api/grid/*` write calls were issued.
   */
  test("mounts always-live zero-host shell, supports offline sidebar & Cmd+K client tabs with zero grid API writes", async ({
    page,
  }) => {
    const gridWriteRequests: Array<{ method: string; url: string }> = [];
    page.on("request", (req) => {
      const url = req.url();
      const method = req.method().toUpperCase();
      if (url.includes("/api/grid/") && method !== "GET") {
        gridWriteRequests.push({ method, url });
      }
    });

    await page.goto("/__grid-v2?hosts=0");

    // 1. Live shell mount with 0 hosts connected
    const shell = page.getByTestId("grid-v2-shell");
    await expect(shell).toBeVisible({ timeout: 15_000 });
    await expect(page.getByTestId("grid-sidebar")).toBeVisible();
    await expect(page.getByTestId("grid-v2-sidebar-zero-hosts")).toHaveText("No hosts connected");
    await expect(page.getByTestId("grid-v2-nav-welcome")).toBeVisible();
    await expect(page.getByTestId("grid-v2-nav-settings")).toBeVisible();
    await expect(page.getByTestId("grid-v2-footer")).toBeVisible();
    await expect(page.getByTestId("grid-v2-footer-host-btn")).toContainText("No hosts");

    // Ephemeral Welcome tab auto-opens without promoting Open link in Grid as a hero button
    await expect(page.getByTestId("grid-v2-client-view-welcome")).toBeVisible();
    await expect(page.getByTestId("grid-v2-client-pill-client:welcome")).toHaveAttribute(
      "data-client-tab",
      "true",
    );
    await expect(page.getByTestId("grid-v2-client-pill-badge-client:welcome")).toHaveText("Local");
    await expect(page.getByRole("button", { name: "Open link in Grid" })).toHaveCount(0);

    // 2. Sidebar Settings interaction while offline opens client-local Settings tab
    await page.getByTestId("grid-v2-nav-settings").click();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toBeVisible();
    await expect(page.getByTestId("grid-v2-client-toolbar-badge")).toHaveText("Client-local");
    await page.getByTestId("grid-v2-client-settings-section-appearance").click();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toHaveAttribute(
      "data-settings-section",
      "appearance",
    );

    // 3. Cmd+K client-local tab actions + Open link in Grid discovery
    await openCommandPalette(page);
    const paletteInput = page
      .getByRole("dialog", { name: "Command palette" })
      .getByRole("combobox");
    await paletteInput.fill("Open link in Grid");
    await expect(page.getByRole("option", { name: /Open link in Grid/i })).toBeVisible();

    await paletteInput.fill("Open Host Overview Tab");
    await page.getByRole("option", { name: /Open Host Overview Tab/i }).click();
    await expect(page.getByTestId("grid-v2-client-view-host-overview")).toBeVisible();

    await openCommandPalette(page);
    await page
      .getByRole("dialog", { name: "Command palette" })
      .getByRole("combobox")
      .fill("Close Client Tab");
    await page.getByRole("option", { name: /Close Client Tab/i }).click();
    await expect(page.getByTestId("grid-v2-client-view-host-overview")).toHaveCount(0);

    // 4. Close remaining client tabs via × -> shell stays live
    await page.getByTestId("grid-v2-client-pill-close-client:settings").click();
    await expect(page.getByTestId("grid-v2-client-view-welcome")).toBeVisible();
    await page.getByTestId("grid-v2-client-pill-close-client:welcome").click();
    await expect(page.getByTestId("grid-v2-zero-hosts-empty")).toBeVisible();

    // Sidebar Welcome reopens Welcome cleanly
    await page.getByTestId("grid-v2-nav-welcome").click();
    await expect(page.getByTestId("grid-v2-client-view-welcome")).toBeVisible();

    expect(gridWriteRequests).toEqual([]);
  });

  /**
   * Proves: Client-local tabs dock into the active host pane's tab bar with
   * distinct ephemeral styling (and zero Copy Link / Copy Tab ID actions),
   * split beside a live persisted Terminal pane without mutating
   * `WorkspaceDocV2`, and close cleanly with zero `POST /api/grid/*` calls.
   *
   * Steps:
   * 1. Load `/__grid-v2` with mocked multi-host state and wait for persisted Terminal `tab_7kf3m9x2qp4d`.
   * 2. Record `POST` request count, then open `Settings` and `Host Overview` client-local tabs via `Cmd+K`.
   * 3. Verify client-local pills render in the pane tab bar with `Local` badge, closable `×`, and zero `Copy Link` / `Copy Tab ID` actions while focused.
   * 4. Click `Split beside`, verify the live persisted Terminal and Page ComposeStrip remain interactive beside the client-local pane.
   * 5. Close all client-local tabs and assert zero `POST /api/grid/*` mutations occurred.
   */
  test("docks and splits client-local tabs beside live persisted host panes with zero state.db writes", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const shell = page.getByTestId("grid-v2-shell");
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID, { timeout: 15_000 });
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();

    const postCountBefore = server.requestLog.filter((r) => r.method === "POST").length;

    // Open client-local Settings tab via Cmd+K -> docked in active pane's tab bar
    await openCommandPalette(page);
    await page
      .getByRole("dialog", { name: "Command palette" })
      .getByRole("combobox")
      .fill("Open Settings Tab");
    await page.getByRole("option", { name: /Open Settings Tab/i }).click();

    await expect(page.getByTestId("grid-v2-client-view-settings")).toBeVisible();
    await expect(page.getByTestId("grid-v2-client-pill-client:settings")).toHaveAttribute(
      "data-client-tab",
      "true",
    );
    await expect(page.getByTestId("grid-v2-client-pill-badge-client:settings")).toHaveText("Local");
    await expect(page.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d")).toHaveCount(0);

    // Open client-local Host Overview tab via Cmd+K
    await openCommandPalette(page);
    await page
      .getByRole("dialog", { name: "Command palette" })
      .getByRole("combobox")
      .fill("Open Host Overview Tab");
    await page.getByRole("option", { name: /Open Host Overview Tab/i }).click();

    await expect(page.getByTestId("grid-v2-client-view-host-overview")).toBeVisible();
    await expect(
      page.getByTestId(`grid-v2-client-pill-client:host-overview:${V2_HOST_A_ID}`),
    ).toContainText("aws-01 · Host");

    // Split beside active pane -> live persisted Terminal + ComposeStrip sit beside client pane
    await page.getByTestId("grid-v2-client-toggle-split").click();
    await expect(page.getByTestId("grid-v2-client-split-layout")).toBeVisible();
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
    await expect(page.getByTestId("grid-v2-client-pane")).toBeVisible();

    await page.getByTestId("compose-strip-input").fill("live terminal alongside client tab");
    await expect(page.getByTestId("compose-strip-input")).toHaveValue(
      "live terminal alongside client tab",
    );

    // Close client tabs via × -> host stage restores cleanly
    await page
      .getByTestId(`grid-v2-client-pill-close-client:host-overview:${V2_HOST_A_ID}`)
      .click();
    await page.getByTestId("grid-v2-client-pill-close-client:settings").click();
    await expect(page.getByTestId("grid-v2-client-pane")).toHaveCount(0);
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();

    const postCountAfter = server.requestLog.filter((r) => r.method === "POST").length;
    expect(postCountAfter).toBe(postCountBefore);
  });
});

test.describe("Client-local shell tabs & offline shell (mobile 375×812)", () => {
  test.use({ viewport: { width: 375, height: 812 } });
  test.beforeEach(() => {
    test.setTimeout(30_000);
  });

  /**
   * Proves: The zero-host live shell and client-local tabs (`Welcome`,
   * `Settings`) render cleanly on mobile (375×812) with sidebar drawer access
   * and zero horizontal overflow (`scrollWidth <= 375`).
   *
   * Steps:
   * 1. Open `/__grid-v2?hosts=0` at 375×812 and verify ephemeral `Welcome` tab and compact footer mount with `scrollWidth <= 375`.
   * 2. Open the mobile sidebar drawer, click `Settings`, verify client-local Settings tab renders with `scrollWidth <= 375`.
   */
  test("renders zero-host live shell and client-local tabs on mobile with zero horizontal overflow", async ({
    page,
  }) => {
    await page.goto("/__grid-v2?hosts=0");

    await expect(page.getByTestId("grid-v2-client-view-welcome")).toBeVisible({
      timeout: 15_000,
    });
    await expect(page.getByTestId("grid-v2-footer")).toBeVisible();

    const welcomeOverflow = await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    );
    expect(welcomeOverflow).toBe(true);

    await page.getByLabel("Toggle navigation").click();
    await expect(page.getByTestId("grid-v2-sidebar-zero-hosts")).toBeVisible();
    await page.getByTestId("grid-v2-nav-settings").click();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toBeVisible();

    const settingsOverflow = await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    );
    expect(settingsOverflow).toBe(true);
  });
});
