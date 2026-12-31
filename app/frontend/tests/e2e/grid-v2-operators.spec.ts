/**
 * Grid Pages v2 Role-Based Plan & Host Operators, Atomic Takeover Handoff,
 * and Tab-Close Reconciliation E2E suite.
 *
 * Shared setup: navigates to the dev-only `/__grid-v2` harness with
 * `installGridV2RouteMock` routing API v2 requests into an isolated in-memory
 * `GridV2MockServer` seeded from `configs/fixtures/grid-v2/workspace.json`.
 * Desktop tests run at 1280x800; mobile tests run at 375x812 with touch. A
 * `beforeAll` visit warms the Vite lazy route bundle before timed tests run.
 */

import { expect, test, type Locator, type Page } from "@playwright/test";
import { installGridV2RouteMock } from "./_grid-v2-mock";

async function openCommandPalette(page: Page): Promise<Locator> {
  const input = page.getByPlaceholder(/Type a command/i);
  const chords = ["Meta+k", "Shift+Control+k", "Control+k"];
  for (let round = 0; round < 2; round++) {
    await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
    for (const chord of chords) {
      await page.keyboard.press(chord);
      const opened = await input
        .waitFor({ state: "visible", timeout: 1_500 })
        .then(() => true)
        .catch(() => false);
      if (opened) return input;
    }
  }
  await expect(input).toBeVisible({ timeout: 5_000 });
  return input;
}

test.describe("Grid Pages v2 Role-Based Operators — Desktop (1280x800)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test.beforeAll(async ({ browser }, testInfo) => {
    testInfo.setTimeout(30_000);
    const page = await browser.newPage();
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");
    await page.getByTestId("grid-v2-shell").waitFor({ state: "visible" });
    await page.close();
  });

  /**
   * Proves: Plan Operator and Host Operator roles display distinct badges
   * across Sidebar, Pane Tab Bar, Tab Toolbar, and Plan Tab Toolbar, and
   * assigning/clearing Host Operator from the Tab Toolbar updates all badges
   * immediately without affecting non-terminal Tabs.
   * Steps:
   * 1. Load `/__grid-v2` and verify `tab_7kf3m9x2qp4d` carries `Plan OP` badges in Sidebar, Pane Tab Bar, and Tab Toolbar, while the Plan Tab Toolbar pill shows `OP: Operator`.
   * 2. Switch to Scratch (`tab_9fx2r6m3vw7b`), open its Tab Toolbar Operator menu, and click `Assign as Host Operator`.
   * 3. Assert `tab_9fx2r6m3vw7b` displays `Host OP` in both Tab Toolbar and Sidebar while `tab_7kf3m9x2qp4d` retains `Plan OP`.
   * 4. Open the `Host OP` badge menu and clear the Host Operator role, verifying the badge disappears without closing the Tab.
   */
  test("renders distinct Plan OP and Host OP badges and assigns/clears Host Operator from Tab Toolbar", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await expect(
      page.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d"),
    ).toHaveAttribute("data-operator-role", "plan");
    await expect(
      page.getByTestId("grid-v2-pane-pill-operator-tab_7kf3m9x2qp4d"),
    ).toHaveAttribute("data-operator-role", "plan");
    await expect(
      page.getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d"),
    ).toContainText("Plan OP");
    await expect(
      page.getByTestId("grid-v2-plan-operator-pill-tab_8cj5t3b7hm2e"),
    ).toContainText("OP: Operator");

    // Assign Scratch terminal Tab as Host Operator from Tab Toolbar
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await page.getByTestId("grid-v2-toolbar-operator-btn-tab_9fx2r6m3vw7b").click();
    await page.getByTestId("grid-v2-op-menu-assign-host-tab_9fx2r6m3vw7b").click();

    await expect(
      page.getByTestId("grid-v2-toolbar-operator-tab_9fx2r6m3vw7b"),
    ).toHaveAttribute("data-operator-role", "host");
    await expect(
      page.getByTestId("grid-v2-toolbar-operator-tab_9fx2r6m3vw7b"),
    ).toContainText("Host OP");
    await expect(
      page.getByTestId("grid-v2-operator-badge-tab_9fx2r6m3vw7b"),
    ).toHaveAttribute("data-operator-role", "host");

    // Clear Host Operator role via badge menu while keeping Scratch Tab open
    await page.getByTestId("grid-v2-toolbar-operator-tab_9fx2r6m3vw7b").click();
    await page.getByTestId("grid-v2-op-menu-clear-host-tab_9fx2r6m3vw7b").click();
    await expect(
      page.getByTestId("grid-v2-toolbar-operator-tab_9fx2r6m3vw7b"),
    ).toHaveCount(0);
    await expect(page.getByTestId("grid-v2-tab-view-tab_9fx2r6m3vw7b")).toBeVisible();
  });

  /**
   * Proves: Taking over an active Plan Operator from the Plan Tab Toolbar opens
   * `<GridV2OperatorHandoffDialog>`, states the prior Tab is demoted without
   * being killed, transfers the `Plan OP` badge atomically on confirmation, and
   * keeps the prior Tab alive.
   * Steps:
   * 1. Load `/__grid-v2` on Release and open the Plan Tab Toolbar Operator pill on `tab_8cj5t3b7hm2e`.
   * 2. Choose `tab_9fx2r6m3vw7b` (Scratch) to trigger Plan Operator takeover.
   * 3. Assert `<GridV2OperatorHandoffDialog>` displays the demoted-without-kill notice, enter a handoff note, and click `Confirm Takeover`.
   * 4. Assert the Plan Tab Toolbar pill updates to `OP: Scratch`, `tab_9fx2r6m3vw7b` gains `Plan OP` in the Sidebar, and `tab_7kf3m9x2qp4d` remains open in the workspace without a `Plan OP` badge.
   */
  test("performs atomic Plan Operator takeover via Plan Tab Toolbar and Operator Handoff Dialog without killing prior Tab", async ({
    page,
  }) => {
    const mockServer = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await page.getByTestId("grid-v2-plan-operator-pill-tab_8cj5t3b7hm2e").click();
    await page.getByTestId("grid-v2-plan-operator-option-tab_9fx2r6m3vw7b").click();

    const dialog = page.getByTestId("grid-v2-operator-handoff-dialog");
    await expect(dialog).toBeVisible();
    await expect(page.getByTestId("grid-v2-handoff-demote-notice")).toContainText(
      "demoted without being killed",
    );
    await page
      .getByTestId("grid-v2-handoff-note-input")
      .fill("Handing off shllai:960a9fcf1722");
    await page.getByTestId("grid-v2-handoff-confirm").click();

    await expect(dialog).toHaveCount(0);
    await expect(
      page.getByTestId("grid-v2-plan-operator-pill-tab_8cj5t3b7hm2e"),
    ).toContainText("OP: Scratch");
    await expect(
      page.getByTestId("grid-v2-operator-badge-tab_9fx2r6m3vw7b"),
    ).toHaveAttribute("data-operator-role", "plan");
    // Prior Tab remains alive (visible pill in Pane Tab Bar) and demoted (no badge)
    await expect(page.getByTestId("grid-v2-pane-pill-tab_7kf3m9x2qp4d")).toBeVisible();
    await expect(
      page.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d"),
    ).toHaveCount(0);

    // Scratch is idle -> mock server recorded delivered handoff summary
    expect(
      mockServer.sentTerminals.some(
        (m) =>
          m.tab_id === "tab_9fx2r6m3vw7b" &&
          m.text?.includes("Handing off shllai:960a9fcf1722"),
      ),
    ).toBe(true);
  });

  /**
   * Proves: Command Palette (`Cmd+K`) exposes Operator assignment actions for
   * the focused terminal Tab, and closing an active Host Operator Tab prompts
   * with the Host Operator warning and cleanly clears its badge upon Terminate.
   * Steps:
   * 1. Load `/__grid-v2` with `tab_7kf3m9x2qp4d` focused and open Command Palette.
   * 2. Run `Operator: Assign Focused Tab as Host Operator` and verify `tab_7kf3m9x2qp4d` displays the combined `Host + Plan OP` badge.
   * 3. Click close on `tab_7kf3m9x2qp4d`, verify the close confirmation warning names `Host Operator and Plan Operator`, and confirm Terminate.
   * 4. Verify `tab_7kf3m9x2qp4d` is removed, its Plan Tab Toolbar pill shows `No Operator`, and sibling Tabs stay open.
   */
  test("assigns Host Operator via Cmd+K for combined Host + Plan OP badge and clears bindings cleanly on close", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const paletteInput = await openCommandPalette(page);
    await paletteInput.fill("Assign Focused Tab as Host Operator");
    await page.getByText("Operator: Assign Focused Tab as Host Operator").click();

    await expect(
      page.getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d"),
    ).toHaveAttribute("data-operator-role", "both");
    await expect(
      page.getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d"),
    ).toContainText("Host + Plan OP");
    await expect(
      page.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d"),
    ).toHaveAttribute("data-operator-role", "both");

    await page.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-close-operator-warning")).toContainText(
      "Host Operator and Plan Operator",
    );
    await page.getByTestId("grid-v2-close-confirm-terminate").click();

    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toHaveCount(0);
    await expect(
      page.getByTestId("grid-v2-plan-operator-pill-tab_8cj5t3b7hm2e"),
    ).toContainText("No Operator");
    // Sibling webview Tab on Release stays open (now solo in its Pane)
    await expect(page.getByTestId("grid-v2-tab-view-tab_4vn8p2w6ry9z")).toBeVisible();
  });
});

test.describe("Grid Pages v2 Role-Based Operators — Mobile (375x812)", () => {
  test.use({ viewport: { width: 375, height: 812 }, hasTouch: true });

  /**
   * Proves: On mobile viewports, Operator roles are assignable from the Tab
   * Toolbar Overflow menu and combined role-aware badges (`Host + Plan OP`)
   * render cleanly inside the mobile sidebar drawer without horizontal page overflow.
   * Steps:
   * 1. Load `/__grid-v2` at 375x812 with `tab_7kf3m9x2qp4d` focused (already Plan Operator).
   * 2. Open Tab Toolbar Overflow (`…`) on `tab_7kf3m9x2qp4d` and click `Assign as Host Operator`.
   * 3. Verify the Tab Toolbar badge transitions to `data-operator-role="both"` (`Host + Plan OP`).
   * 4. Open the mobile sidebar drawer (`Toggle navigation`), verify `data-operator-role="both"` on `tab_7kf3m9x2qp4d`, and confirm `scrollWidth <= innerWidth`.
   */
  test("assigns Host Operator via Overflow menu and renders Host + Plan OP badge cleanly on mobile", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await page.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-menu-assign-host-op-tab_7kf3m9x2qp4d").click();

    await expect(
      page.getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d"),
    ).toHaveAttribute("data-operator-role", "both");

    await page.getByRole("button", { name: "Toggle navigation" }).click();
    await expect(
      page.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d"),
    ).toHaveAttribute("data-operator-role", "both");

    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth > window.innerWidth,
    );
    expect(overflow).toBe(false);
  });
});
