/**
 * Demo: Isolated Grid Pages API v2 entry (`/__grid-v2`, `SHL-205`) backed by
 * shared `configs/fixtures/grid-v2/` fixtures — demonstrating host isolation
 * (`aws-01` with canonical HTTPS origin vs `MacBook` ID-only fallback), live
 * split focus & stream posture, top-left and solo Tab creation, cross-host
 * move refusal, and active-work safe close confirmation (`just demo grid-v2-pages`).
 */

import {
  V2_HOST_A_ID,
  V2_HOST_B_ID,
  installGridV2RouteMock,
} from "../e2e/_grid-v2-mock";
import { beat, expect, test } from "./_demo";

test("grid pages v2 isolated host switching, live split, top-left creation, and safe close", async ({
  page,
}) => {
  await installGridV2RouteMock(page);
  await page.goto("/__grid-v2");

  const shell = page.getByTestId("grid-v2-shell");
  await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID);
  await expect(page.getByTestId("grid-v2-focused-address")).toContainText(
    "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
  );
  await beat(page, 600);

  // Live split on aws-01
  await page.getByTestId("grid-v2-split-v-tab_7kf3m9x2qp4d").click();
  await beat(page, 600);

  // Top-left creation on Release page
  await page.getByTestId("grid-v2-page-add-top-left-pg_3mx8k4qp9w2d").click();
  await beat(page, 600);

  // Switch to MacBook (no registered origin -> bare Tab ID fallback) & demonstrate cross-host refusal
  await page.getByTestId(`grid-v2-host-btn-${V2_HOST_B_ID}`).click();
  await expect(page.getByTestId("grid-v2-focused-address")).toHaveText("tab_7kf3m9x2qp4d");
  await beat(page, 500);
  await page.getByTestId("grid-v2-attempt-cross-host-move").click();
  await expect(page.getByTestId("grid-v2-error-banner")).toBeVisible();
  await beat(page, 700);

  // Switch back to aws-01 and demonstrate safe close confirmation
  await page.getByTestId(`grid-v2-host-btn-${V2_HOST_A_ID}`).click();
  await page.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d").click();
  await expect(page.getByTestId("grid-v2-close-confirm")).toBeVisible();
  await beat(page, 600);
  await page.getByTestId("grid-v2-close-confirm-terminate").click();
  await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toHaveCount(0);
  await beat(page, 500);
});
