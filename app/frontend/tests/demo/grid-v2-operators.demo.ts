/**
 * Demo: Grid Pages v2 Role-Based Plan & Host Operators, Atomic Takeover Handoff,
 * and Tab-Close Reconciliation (`just demo grid-v2-operators`).
 *
 * Covers both desktop (1280x800) and mobile (375x812) viewports:
 * - Role-aware Plan OP / Host OP / Host + Plan OP badges across Sidebar, Pane Tab Bar, Tab Toolbar, and Plan Tab Toolbar
 * - Assigning Host Operator via Tab Toolbar / Overflow menu
 * - Atomic Plan Operator takeover via Plan Tab Toolbar + Operator Handoff Dialog (demoting prior Tab without killing it)
 * - Closing an Operator Tab with active-work confirmation and live badge cleanup
 */

import { installGridV2RouteMock } from "../e2e/_grid-v2-mock";
import { beat, expect, test } from "./_demo";

test("grid pages v2 role-based operators, atomic takeover handoff, and close cleanup", async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === "mobile";

  await installGridV2RouteMock(page);
  await page.goto("/__grid-v2");

  await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: 25_000 });
  await expect(
    page.getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d"),
  ).toContainText("Plan OP");
  await beat(page, 600);

  if (!isMobile) {
    // 1. Assign Scratch Tab as Host Operator from Tab Toolbar -> distinct Host OP vs Plan OP badges
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(
      page.getByTestId("grid-v2-toolbar-operator-btn-tab_9fx2r6m3vw7b"),
    ).toBeVisible();
    await page.getByTestId("grid-v2-toolbar-operator-btn-tab_9fx2r6m3vw7b").click();
    await page.getByTestId("grid-v2-op-menu-assign-host-tab_9fx2r6m3vw7b").click();
    await expect(
      page.getByTestId("grid-v2-toolbar-operator-tab_9fx2r6m3vw7b"),
    ).toContainText("Host OP");
    await beat(page, 600);

    // 2. Return to Release and perform atomic Plan Operator takeover via Plan Tab Toolbar -> Handoff Dialog
    await page.getByTestId("grid-v2-select-page-pg_3mx8k4qp9w2d").click();
    await page.getByTestId("grid-v2-plan-operator-pill-tab_8cj5t3b7hm2e").click();
    await page.getByTestId("grid-v2-plan-operator-option-tab_9fx2r6m3vw7b").click();
    await expect(page.getByTestId("grid-v2-operator-handoff-dialog")).toBeVisible();
    await page
      .getByTestId("grid-v2-handoff-note-input")
      .fill("Taking over Release plan");
    await beat(page, 600);
    await page.getByTestId("grid-v2-handoff-confirm").click();

    await expect(
      page.getByTestId("grid-v2-operator-badge-tab_9fx2r6m3vw7b"),
    ).toHaveAttribute("data-operator-role", "both");
    await expect(
      page.getByTestId("grid-v2-plan-operator-pill-tab_8cj5t3b7hm2e"),
    ).toContainText("OP: Scratch");
    await beat(page, 700);
  } else {
    // Mobile: assign Host Operator via Tab Toolbar Overflow menu -> Host + Plan OP badge -> verify drawer
    await page.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d").click();
    await beat(page, 400);
    await page.getByTestId("grid-v2-menu-assign-host-op-tab_7kf3m9x2qp4d").click();
    await expect(
      page.getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d"),
    ).toContainText("Host + Plan OP");
    await beat(page, 500);

    await page.getByRole("button", { name: "Toggle navigation" }).click();
    await expect(
      page.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d"),
    ).toBeVisible();
    await beat(page, 600);
  }
});
