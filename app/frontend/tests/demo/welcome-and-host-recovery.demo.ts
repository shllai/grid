/**
 * Web demo: Welcome / Get Started (States B & C) and non-blocking Per-Host
 * Recovery client-local tabs (`just demo welcome-and-host-recovery`).
 *
 * Covers both desktop (1280×800) and mobile (375×812) viewports:
 * - State B (zero hosts): balanced *Work on this computer* + *Connect a remote host* cards
 * - State C (connected host): action-oriented Get Started cards & essential shortcuts
 * - Non-blocking Per-Host Recovery strictly inside the stage while `GridV2Sidebar` stays live
 */

import {
  V2_HOST_A_ID,
  V2_HOST_C_OFFLINE_ID,
  installGridV2RouteMock,
} from "../e2e/_grid-v2-mock";
import { beat, expect, test } from "./_demo";

test("welcome states and non-blocking per-host recovery client-local tabs", async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === "mobile";

  // 1. State B — Zero hosts / client-only desktop
  await page.goto("/__grid-v2?hosts=0");
  await expect(page.getByTestId("welcome-zero-hosts-title")).toBeVisible({
    timeout: 15_000,
  });
  await expect(page.getByTestId("welcome-card-this-computer")).toBeVisible();
  await expect(page.getByTestId("welcome-card-remote-host")).toBeVisible();
  await expect(page.getByRole("button", { name: "Open link in Grid" })).toHaveCount(0);
  await beat(page, 900);

  // 2. Connected multi-host shell -> Welcome State C + Per-Host Recovery
  await installGridV2RouteMock(page);
  await page.goto("/__grid-v2");
  await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
    "data-host-id",
    V2_HOST_A_ID,
    { timeout: 15_000 },
  );
  await beat(page, 500);

  if (isMobile) {
    await page.getByLabel("Toggle navigation").click();
    await expect(page.getByTestId("grid-v2-nav-welcome")).toBeVisible();
  }
  await page.getByTestId("grid-v2-nav-welcome").click();
  await expect(page.getByTestId("welcome-get-started-title")).toBeVisible();
  await expect(page.getByTestId("welcome-action-new-terminal")).toBeVisible();
  await expect(page.getByTestId("welcome-action-open-repo")).toBeVisible();
  await expect(page.getByTestId("welcome-action-open-plan")).toBeVisible();
  await expect(page.getByTestId("welcome-action-link-machine")).toBeVisible();
  await expect(page.getByTestId("welcome-shortcuts-grid")).toBeVisible();
  await beat(page, 900);

  // 3. Select unavailable host -> non-blocking Per-Host Recovery strictly inside stage
  if (isMobile) {
    await page.getByLabel("Toggle navigation").click();
  }
  await page.getByTestId(`grid-v2-host-btn-${V2_HOST_C_OFFLINE_ID}`).click();
  await expect(page.getByTestId("host-recovery-tab")).toBeVisible();
  await expect(page.getByTestId("host-recovery-title")).toContainText("gpu-02");
  await beat(page, 900);

  // 4. Sidebar stays live -> click healthy aws-01 to jump straight back
  if (isMobile) {
    await page.getByLabel("Toggle navigation").click();
  }
  await page.getByTestId(`grid-v2-host-btn-${V2_HOST_A_ID}`).click();
  await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
  await beat(page, 700);
});
