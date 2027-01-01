/**
 * Demo: First-class `kind: plan` and `kind: settings` Tabs (`just demo grid-v2-plan-settings-tabs`).
 *
 * Covers both desktop (1280x800) and mobile (375x812) viewports:
 * - Split `[Plan Tab | Terminal Tab]` with live DAG, List mode, IssueInspector, and docked ComposeStrip
 * - Read-many Plan Tabs for the same `project_ref` with isolated pan/zoom/mode/filters
 * - Closing all Plan Tabs immediately without confirmation while preserving plan binding & Operator
 * - First-class inline `kind: settings` Tab via Sidebar / `⌘,` with all 6 canonical sections
 */

import { V2_HOST_A_ID, installGridV2RouteMock } from "../e2e/_grid-v2-mock";
import { beat, expect, test } from "./_demo";

test("first-class Plan and Settings Tabs: split DAG/List, read-many viewport isolation, close-without-stopping-plan, and inline SettingsSurface", async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === "mobile";

  if (!isMobile) {
    await page.addInitScript(() => {
      (window as unknown as { gridShell?: unknown }).gridShell = {
        version: "4.1.0",
        platform: "linux",
      };
    });
  }

  await installGridV2RouteMock(page);
  await page.goto("/__grid-v2");

  const shell = page.getByTestId("grid-v2-shell");
  await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID);
  await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
  await beat(page, 600);

  if (!isMobile) {
    // 1. Split [Plan Tab | Terminal Tab] -> toggle List mode & inspect issue -> back to DAG
    await page.getByTestId("grid-v2-plan-mode-tab_8cj5t3b7hm2e-list").click();
    await expect(page.getByTestId("grid-v2-plan-list-tab_8cj5t3b7hm2e")).toBeVisible();
    await page.getByTestId("grid-v2-plan-list-row-tab_8cj5t3b7hm2e-SHL-192").click();
    await expect(page.getByTestId("grid-v2-plan-inspector-tab_8cj5t3b7hm2e")).toBeVisible();
    await beat(page, 500);

    await page.getByTestId("grid-v2-plan-mode-tab_8cj5t3b7hm2e-dag").click();
    await beat(page, 500);

    // 2. Open second read-many Plan Tab via Pane + -> Plan Picker & customize its viewport
    await page.getByTestId("grid-v2-pane-add-tab_8cj5t3b7hm2e").click();
    await page.getByTestId("grid-v2-pane-add-choice-plan").click();
    await expect(page.getByTestId("grid-v2-plan-picker")).toBeVisible();
    await beat(page, 400);
    await page.getByTestId("grid-v2-plan-picker-option-960a9fcf1722").click();

    const secondPlanId = (await shell.getAttribute("data-focused-tab-id"))!;
    await page.getByTestId(`grid-v2-plan-zoom-in-${secondPlanId}`).click();
    await page.getByTestId(`grid-v2-plan-filter-btn-${secondPlanId}`).click();
    await page.getByTestId(`grid-v2-plan-filter-bucket-${secondPlanId}-HITL_ACTIONABLE`).click();
    await page.keyboard.press("Escape");
    await page.getByTestId(`grid-v2-plan-mode-${secondPlanId}-list`).click();
    await beat(page, 500);

    // Verify first Plan Tab stayed in DAG mode independently
    await page.getByTestId("grid-v2-pane-pill-tab_8cj5t3b7hm2e").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toHaveAttribute(
      "data-plan-mode",
      "dag",
    );
    await beat(page, 400);

    // 3. Close all Plan Tabs immediately -> Operator + binding remain intact
    await page.getByTestId(`grid-v2-pane-pill-close-${secondPlanId}`).click();
    await page.getByTestId("grid-v2-pane-pill-close-tab_8cj5t3b7hm2e").click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toHaveCount(0);
    await expect(page.getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d")).toBeVisible();
    await beat(page, 500);

    // 4. Inline Settings Tab via Sidebar -> switch canonical sections -> sibling Terminal stays interactive
    await page.getByTestId("grid-v2-nav-settings").click();
    const settingsView = page.getByTestId("grid-v2-tab-view-tab_5dq9g4k8ns3a");
    await expect(settingsView).toBeVisible();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    for (const sec of ["general", "appearance", "agents", "hosts", "shortcuts", "all"] as const) {
      await page.getByTestId(`grid-v2-settings-section-tab_5dq9g4k8ns3a-${sec}`).click();
      await beat(page, 250);
    }
    await page.getByTestId("compose-strip-input").fill("settings tab active alongside terminal");
    await beat(page, 500);
  } else {
    // Mobile: open Plan Tab via drawer -> inspect -> switch to Settings Tab pill
    await page.getByLabel("Toggle navigation").click();
    await page.getByTestId("grid-v2-select-tab-tab_8cj5t3b7hm2e").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toBeVisible();
    await beat(page, 500);

    await page.getByTestId("grid-v2-plan-mode-tab_8cj5t3b7hm2e-list").click();
    await page.getByTestId("grid-v2-plan-list-row-tab_8cj5t3b7hm2e-SHL-188").click();
    await expect(page.getByTestId("grid-v2-plan-inspector-tab_8cj5t3b7hm2e")).toBeVisible();
    await beat(page, 500);
    await page.getByTestId("grid-v2-plan-inspector-close-tab_8cj5t3b7hm2e").click();

    await page.getByTestId("grid-v2-pane-pill-tab_5dq9g4k8ns3a").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_5dq9g4k8ns3a")).toBeVisible();
    await page.getByTestId("grid-v2-settings-section-tab_5dq9g4k8ns3a-appearance").click();
    await beat(page, 500);
  }
});
