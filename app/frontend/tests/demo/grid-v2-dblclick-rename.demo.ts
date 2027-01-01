/**
 * Demo: Rename Grid Tabs and Pages by double-clicking (`just demo grid-v2-dblclick-rename --before`).
 *
 * Covers both desktop (1280x800) and mobile (375x812) viewports:
 * - Before (`DEMO_VARIANT=before`): double-clicking sidebar Tab rows, sidebar
 *   Page headers, Pane Tab Bar pills, and solo Tab Toolbar titles does not open
 *   inline rename.
 * - After: double-clicking each surface enters inline rename with focused,
 *   selected text and commits via Enter/blur (while ignoring interactive child
 *   controls).
 */

import { V2_HOST_A_ID, installGridV2RouteMock } from "../e2e/_grid-v2-mock";
import { beat, expect, test } from "./_demo";

const IS_BEFORE = process.env.DEMO_VARIANT === "before";

test("double-click inline rename across sidebar, Pane Tab Bar, and solo Tab Toolbar", async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === "mobile";

  await installGridV2RouteMock(page);
  await page.goto("/__grid-v2");

  const shell = page.getByTestId("grid-v2-shell");
  await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID);
  await expect(page.getByTestId("grid-v2-pane-tab-bar-tab_7kf3m9x2qp4d")).toBeVisible();
  await beat(page, 600);

  if (!isMobile) {
    // 1. Sidebar Tab row double-click rename
    await page.getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d").dblclick();
    if (IS_BEFORE) {
      await expect(page.getByTestId("grid-v2-rename-input-tab_7kf3m9x2qp4d")).toHaveCount(0);
      await beat(page, 500);
    } else {
      const tabInput = page.getByTestId("grid-v2-rename-input-tab_7kf3m9x2qp4d");
      await expect(tabInput).toBeVisible();
      await beat(page, 350);
      await tabInput.fill("Primary Op");
      await tabInput.press("Enter");
      await expect(page.getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d")).toContainText(
        "Primary Op",
      );
      await beat(page, 500);
    }

    // 2. Sidebar Page header double-click rename
    await page.getByTestId("grid-v2-select-page-pg_3mx8k4qp9w2d").dblclick();
    if (IS_BEFORE) {
      await expect(page.getByTestId("grid-v2-rename-page-input-pg_3mx8k4qp9w2d")).toHaveCount(0);
      await beat(page, 500);
    } else {
      const pageInput = page.getByTestId("grid-v2-rename-page-input-pg_3mx8k4qp9w2d");
      await expect(pageInput).toBeVisible();
      await beat(page, 350);
      await pageInput.fill("Shipments");
      await pageInput.press("Enter");
      await expect(page.getByTestId("grid-v2-select-page-pg_3mx8k4qp9w2d")).toContainText(
        "Shipments",
      );
      await beat(page, 500);
    }

    // 3. Pane Tab Bar pill double-click rename
    const pill = page.getByTestId("grid-v2-pane-pill-tab_7kf3m9x2qp4d");
    await pill.locator("span.truncate").dblclick();
    if (IS_BEFORE) {
      await expect(page.getByTestId("grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d")).toHaveCount(
        0,
      );
      await beat(page, 500);
    } else {
      const pillInput = page.getByTestId("grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d");
      await expect(pillInput).toBeVisible();
      await beat(page, 350);
      await pillInput.fill("Control Desk");
      await pillInput.press("Enter");
      await expect(pill).toContainText("Control Desk");
      await beat(page, 500);
    }

    // 4. Solo Tab Toolbar title double-click rename
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(page.getByTestId("grid-v2-toolbar-title-tab_9fx2r6m3vw7b")).toBeVisible();
    await beat(page, 400);
    await page.getByTestId("grid-v2-toolbar-title-tab_9fx2r6m3vw7b").dblclick();
    if (IS_BEFORE) {
      await expect(page.getByTestId("grid-v2-toolbar-rename-input-tab_9fx2r6m3vw7b")).toHaveCount(
        0,
      );
      await beat(page, 600);
    } else {
      const soloInput = page.getByTestId("grid-v2-toolbar-rename-input-tab_9fx2r6m3vw7b");
      await expect(soloInput).toBeVisible();
      await beat(page, 350);
      await soloInput.fill("Sandbox");
      await soloInput.press("Enter");
      await expect(page.getByTestId("grid-v2-toolbar-title-tab_9fx2r6m3vw7b")).toHaveText(
        "Sandbox",
      );
      await beat(page, 600);
    }
  } else {
    // Mobile: Pane Tab Bar pill double-click rename
    const pill = page.getByTestId("grid-v2-pane-pill-tab_7kf3m9x2qp4d");
    await pill.locator("span.truncate").dblclick();
    if (IS_BEFORE) {
      await expect(page.getByTestId("grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d")).toHaveCount(
        0,
      );
      await beat(page, 500);
    } else {
      const pillInput = page.getByTestId("grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d");
      await expect(pillInput).toBeVisible();
      await beat(page, 350);
      await pillInput.fill("Mobile Op");
      await pillInput.press("Enter");
      await expect(pill).toContainText("Mobile Op");
      await beat(page, 500);
    }

    // Mobile: switch to Scratch solo Page via sidebar drawer and double-click solo toolbar title
    await page.getByLabel("Toggle navigation").click();
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(page.getByTestId("grid-v2-toolbar-title-tab_9fx2r6m3vw7b")).toBeVisible();
    await beat(page, 400);
    await page.getByTestId("grid-v2-toolbar-title-tab_9fx2r6m3vw7b").dblclick();
    if (IS_BEFORE) {
      await expect(page.getByTestId("grid-v2-toolbar-rename-input-tab_9fx2r6m3vw7b")).toHaveCount(
        0,
      );
      await beat(page, 600);
    } else {
      const soloInput = page.getByTestId("grid-v2-toolbar-rename-input-tab_9fx2r6m3vw7b");
      await expect(soloInput).toBeVisible();
      await beat(page, 350);
      await soloInput.fill("Mobile Solo");
      await soloInput.press("Enter");
      await expect(page.getByTestId("grid-v2-toolbar-title-tab_9fx2r6m3vw7b")).toHaveText(
        "Mobile Solo",
      );
      await beat(page, 600);
    }
  }
});
