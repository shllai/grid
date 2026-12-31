/**
 * Demo: Grid Pages v2 Pane Tab Bar, shared Tab Toolbar, Page Compose Targeting,
 * and Unified Active-Work Close Confirmation (`just demo grid-v2-pane-shell`).
 *
 * Covers both desktop (1280x800) and mobile (375x812) viewports:
 * - Solo vs multi-Tab adaptive headers (no title duplication, usage/Find/Export, Plan bar)
 * - Both drag sources (multi-Tab pill and solo grip) with `application/x-grid-tab+json`
 * - Split focus + stable Page-level `ComposeStrip` height + visible-terminal target picker
 * - Copy Tab ID & Copy Link (registered HTTPS origin vs unavailable origin on MacBook)
 * - Unified Cancel/Terminate active-work close modal
 */

import {
  V2_HOST_A_ID,
  V2_HOST_B_ID,
  installGridV2RouteMock,
} from "../e2e/_grid-v2-mock";
import { beat, expect, test } from "./_demo";

test("grid pages v2 pane headers, drag sources, compose target picker, and Cancel/Terminate close", async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === "mobile";

  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: async () => {} },
    });
  });

  await installGridV2RouteMock(page);
  await page.goto("/__grid-v2");

  const shell = page.getByTestId("grid-v2-shell");
  await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID);
  await expect(page.getByTestId("grid-v2-pane-tab-bar-tab_7kf3m9x2qp4d")).toBeVisible();
  await expect(page.getByTestId("grid-v2-page-compose")).toBeVisible();
  await beat(page, 600);

  if (!isMobile) {
    // 1. Demonstrate multi-Tab header + split focus keeping ComposeStrip height stable
    const compose = page.getByTestId("grid-v2-page-compose");
    const input = page.getByTestId("compose-strip-input");
    await input.fill("check worker status");
    await beat(page, 400);

    // Focus sibling Plan Tab -> ComposeStrip stays mounted with Operator targeted
    await page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e").dispatchEvent("mousedown");
    await expect(page.getByTestId("grid-v2-compose-target-picker")).toContainText("Operator");
    await beat(page, 500);

    // 2. Split a second visible terminal and switch ComposeStrip target picker between visible terminals
    await page.getByTestId("grid-v2-split-v-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-compose-target-picker")).toContainText(
      "Split Terminal",
    );
    await beat(page, 500);

    await page.getByTestId("grid-v2-compose-target-picker").click();
    await page.getByTestId("grid-v2-compose-target-option-tab_7kf3m9x2qp4d").click();
    await expect(input).toHaveValue("check worker status");
    await page.getByTestId("compose-strip-send").click();
    await beat(page, 500);

    // 3. Demonstrate pill drag source onto right Pane
    await page.evaluate(() => {
      const pill = document.querySelector('[data-testid="grid-v2-pane-pill-tab_4vn8p2w6ry9z"]')!;
      const slot = document.querySelector('[data-testid="grid-v2-pane-slot-tab_8cj5t3b7hm2e"]')!;
      const rect = slot.getBoundingClientRect();
      const dt = new DataTransfer();
      pill.dispatchEvent(new DragEvent("dragstart", { bubbles: true, cancelable: true, dataTransfer: dt }));
      slot.dispatchEvent(
        new DragEvent("drop", {
          bubbles: true,
          cancelable: true,
          clientX: rect.left + rect.width / 2,
          clientY: rect.top + rect.height / 2,
          dataTransfer: dt,
        }),
      );
    });
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      "tab_4vn8p2w6ry9z",
    );
    await beat(page, 600);

    // 4. Switch to solo Scratch Page -> solo grip drag source & hidden Pane Tab Bar
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(page.getByTestId("grid-v2-solo-drag-tab_9fx2r6m3vw7b")).toBeVisible();
    await beat(page, 500);

    // 5. Switch to MacBook -> Copy Link unavailable explanation + Copy Tab ID works
    await page.getByTestId(`grid-v2-host-btn-${V2_HOST_B_ID}`).click();
    await expect(page.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d")).toBeDisabled();
    await page.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d").click();
    await expect(
      page.getByTestId("grid-v2-menu-link-unavailable-tab_7kf3m9x2qp4d"),
    ).toBeVisible();
    await page.getByTestId("grid-v2-menu-copy-id-tab_7kf3m9x2qp4d").click();
    await beat(page, 600);

    // Switch back to Release on aws-01 for unified Cancel/Terminate demo
    await page.getByTestId(`grid-v2-host-btn-${V2_HOST_A_ID}`).click();
    await page.getByTestId("grid-v2-select-page-pg_3mx8k4qp9w2d").click();
    await expect(compose).toBeVisible();
  } else {
    // Mobile: exercise pill switch -> ComposeStrip hides -> switch back
    await page.getByTestId("compose-strip-input").fill("mobile check");
    await beat(page, 400);
    await page.getByTestId("grid-v2-pane-pill-tab_4vn8p2w6ry9z").click();
    await expect(page.getByTestId("grid-v2-page-compose")).toHaveCount(0);
    await beat(page, 400);
    await page.getByTestId("grid-v2-pane-pill-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-page-compose")).toBeVisible();
    await beat(page, 400);
  }

  // 6. Active-work close modal: Cancel preserves terminal, Terminate closes it
  await page.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d").click();
  await expect(page.getByTestId("grid-v2-close-confirm")).toBeVisible();
  await beat(page, 500);
  await page.getByTestId("grid-v2-close-cancel").click();
  await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
  await beat(page, 400);

  await page.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d").click();
  await expect(page.getByTestId("grid-v2-close-confirm-terminate")).toBeVisible();
  await beat(page, 400);
  await page.getByTestId("grid-v2-close-confirm-terminate").click();
  await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toHaveCount(0);
  await beat(page, 500);
});
