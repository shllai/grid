/**
 * Demo: Ephemeral client-local shell tabs (`ClientTabsContext`) & always-live
 * zero-host shell (`just demo client-tabs-and-offline-shell`).
 *
 * Covers both desktop (1280×800) and mobile (375×812) viewports:
 * - Zero-host live shell mount (`/__grid-v2?hosts=0`) with sidebar, Welcome,
 *   Settings (⌘,), and compact footer
 * - `Cmd+K` client-local tab actions (`Open Settings Tab`, `Open Host Overview Tab`)
 * - Docked & split-beside-active-pane posture alongside a live persisted
 *   Terminal on `/__grid-v2` with zero `state.db` writes
 */

import { V2_HOST_A_ID, installGridV2RouteMock } from "../e2e/_grid-v2-mock";
import { beat, expect, test } from "./_demo";

test("ephemeral client-local shell tabs and always-live zero-host shell", async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === "mobile";

  // 1. Always-live zero-host shell mount (0 hosts connected)
  await page.goto("/__grid-v2?hosts=0");
  await expect(page.getByTestId("grid-v2-client-view-welcome")).toBeVisible({
    timeout: 15_000,
  });
  await expect(page.getByTestId("grid-v2-footer")).toBeVisible();
  await beat(page, 600);

  if (!isMobile) {
    // Open Settings via sidebar footer while offline
    await page.getByTestId("grid-v2-nav-settings").click();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toBeVisible();
    await beat(page, 400);
    await page.getByTestId("grid-v2-client-settings-section-appearance").click();
    await beat(page, 400);

    // 2. Live multi-host stage: dock & split client-local tabs beside a live persisted Terminal
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-host-id",
      V2_HOST_A_ID,
      { timeout: 15_000 },
    );
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
    await beat(page, 500);

    // Open Host Overview client tab via Cmd+K
    await page.keyboard.press("Control+k");
    await expect(page.getByRole("dialog", { name: "Command palette" })).toBeVisible();
    await page
      .getByRole("dialog", { name: "Command palette" })
      .getByRole("combobox")
      .fill("Open Host Overview Tab");
    await beat(page, 400);
    await page.getByRole("option", { name: /Open Host Overview Tab/i }).click();
    await expect(page.getByTestId("grid-v2-client-view-host-overview")).toBeVisible();
    await beat(page, 500);

    // Split beside active pane so live Terminal + ComposeStrip stay interactive beside client tab
    await page.getByTestId("grid-v2-client-toggle-split").click();
    await expect(page.getByTestId("grid-v2-client-split-layout")).toBeVisible();
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
    await page.getByTestId("compose-strip-input").fill("live terminal beside client-local tab");
    await beat(page, 600);

    // Open Settings client tab inside the split pane
    await page.keyboard.press("Control+k");
    await page
      .getByRole("dialog", { name: "Command palette" })
      .getByRole("combobox")
      .fill("Open Settings Tab");
    await page.getByRole("option", { name: /Open Settings Tab/i }).click();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toBeVisible();
    await beat(page, 500);

    // Close client-local tabs via × to restore full host stage
    await page.getByTestId("grid-v2-client-pill-close-client:settings").click();
    await page
      .getByTestId(`grid-v2-client-pill-close-client:host-overview:${V2_HOST_A_ID}`)
      .click();
    await expect(page.getByTestId("grid-v2-client-pane")).toHaveCount(0);
    await beat(page, 500);
  } else {
    // Mobile: open sidebar drawer while offline -> open client-local Settings -> switch back to Welcome
    await page.getByLabel("Toggle navigation").click();
    await expect(page.getByTestId("grid-v2-sidebar-zero-hosts")).toBeVisible();
    await beat(page, 400);
    await page.getByTestId("grid-v2-nav-settings").click();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toBeVisible();
    await beat(page, 500);
    await page.getByTestId("grid-v2-client-pill-client:welcome").click();
    await expect(page.getByTestId("grid-v2-client-view-welcome")).toBeVisible();
    await beat(page, 500);
  }
});
