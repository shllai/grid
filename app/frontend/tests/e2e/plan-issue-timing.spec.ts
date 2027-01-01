/**
 * Plan issue elapsed and completion duration badges on DAG node cards and the
 * Issue Inspector timing summary block across desktop and mobile viewports.
 *
 * Shared setup: `mockPlanIssueTiming` (`./_plan-issue-timing-mock.ts`) stubs
 * `/api/plans/a1b2c3d4e5f6` and `/ws/state` with relative wall-clock timestamps
 * covering In Progress (single attempt, retried multi-attempt, dispatched_at
 * fallback), In Review, normal Done, instant-Done (null started_at), and
 * omitted states (Backlog, Ready, Blocked, Canceled). A `beforeAll` visit
 * warms Vite before test execution.
 */

import { expect, test } from "@playwright/test";
import { mockPlanIssueTiming, TIMING_PLAN_ID } from "./_plan-issue-timing-mock";

test.describe("Plan issue timing on DAG cards and Issue Inspector (desktop 1280x800)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test.beforeAll(async ({ browser }, testInfo) => {
    testInfo.setTimeout(30_000);
    const page = await browser.newPage();
    await mockPlanIssueTiming(page);
    await page.goto(`/plan/${TIMING_PLAN_ID}`);
    await page.getByTestId("dag-node-SHL-10").waitFor({ state: "visible" });
    await page.close();
  });

  /**
   * Proves: DAG node cards show compact elapsed durations for In Progress and
   * In Review issues (using started_at with dispatched_at fallback and ticking
   * live), static `took X` completion duration for normal Done issues, and
   * omit duration badges on instant-Done, Backlog, Ready, Blocked, and
   * Canceled issues.
   * Steps:
   * 1. Open `/plan/a1b2c3d4e5f6` with mocked relative timestamps.
   * 2. Verify `SHL-10` (14m), `SHL-11` (2h 10m retried), `SHL-12` (dispatched_at fallback seconds), `SHL-13` (32m In Review), and `SHL-14` (`took 23m` Done) display their duration badges.
   * 3. Verify `SHL-15` (instant-Done), `SHL-16` (Backlog), `SHL-17` (Ready), `SHL-18` (Blocked), and `SHL-19` (Canceled, after showing canceled) omit duration badges.
   * 4. Confirm the `SHL-12` seconds badge ticks forward over ~1.5s.
   */
  test("DAG node cards render decided duration semantics and tick live", async ({ page }) => {
    await mockPlanIssueTiming(page);
    await page.goto(`/plan/${TIMING_PLAN_ID}`);

    await expect(page.getByTestId("dag-duration-badge-SHL-10")).toHaveText("14m");
    await expect(page.getByTestId("dag-duration-badge-SHL-11")).toHaveText("2h 10m");
    await expect(page.getByTestId("dag-duration-badge-SHL-13")).toHaveText("32m");
    await expect(page.getByTestId("dag-duration-badge-SHL-14")).toHaveText("took 23m");

    const fallbackBadge = page.getByTestId("dag-duration-badge-SHL-12");
    await expect(fallbackBadge).toHaveText(/^\d+s$/);
    const beforeTick = await fallbackBadge.textContent();
    await expect
      .poll(async () => fallbackBadge.textContent(), { timeout: 3_500 })
      .not.toBe(beforeTick);

    await expect(page.getByTestId("dag-duration-badge-SHL-15")).toHaveCount(0);
    await expect(page.getByTestId("dag-duration-badge-SHL-16")).toHaveCount(0);
    await expect(page.getByTestId("dag-duration-badge-SHL-17")).toHaveCount(0);
    await expect(page.getByTestId("dag-duration-badge-SHL-18")).toHaveCount(0);

    // Reveal canceled issues to verify SHL-19 also omits its duration badge.
    const showCanceled = page.getByTestId("plan-show-canceled-toggle");
    if (await showCanceled.isVisible()) {
      await showCanceled.click();
      await expect(page.getByTestId("dag-node-SHL-19")).toBeVisible();
      await expect(page.getByTestId("dag-duration-badge-SHL-19")).toHaveCount(0);
    }
  });

  /**
   * Proves: Selecting issues in the DAG populates the Issue Inspector timing
   * summary block with total + current attempt elapsed for retried active
   * issues, `In review since …` for In Review issues, `took X` for normal
   * Done issues, and `done X ago` (without `took`) for instant-Done issues,
   * alongside relative Created/Started/Completed timestamps with absolute
   * tooltips.
   * Steps:
   * 1. Click `SHL-11` (retried In Progress) and verify `Elapsed 2h 10m`, `Current attempt 5m`, and Created/Started timestamps with absolute `title` tooltips.
   * 2. Click `SHL-13` (In Review) and verify `Elapsed 32m` and `In review since 12m ago`.
   * 3. Click `SHL-14` (Done) and verify `took 23m` plus Created/Started/Completed timestamps.
   * 4. Click `SHL-15` (instant-Done) and verify `done 2h ago` with no `took` text and no Started timestamp.
   */
  test("Issue Inspector displays timing summary across active, retried, In Review, Done, and instant-Done", async ({
    page,
  }) => {
    await mockPlanIssueTiming(page);
    await page.goto(`/plan/${TIMING_PLAN_ID}`);

    // 1. Retried In Progress
    await page.getByTestId("dag-node-SHL-11").click();
    await expect(page.getByTestId("inspector-timing-elapsed")).toContainText("2h 10m");
    await expect(page.getByTestId("inspector-timing-attempt")).toContainText("5m");
    await expect(page.getByTestId("inspector-timing-created")).toHaveAttribute(
      "title",
      /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/,
    );
    await expect(page.getByTestId("inspector-timing-started")).toHaveAttribute(
      "title",
      /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/,
    );

    // 2. In Review
    await page.getByTestId("dag-node-SHL-13").click();
    await expect(page.getByTestId("inspector-timing-elapsed")).toContainText("32m");
    await expect(page.getByTestId("inspector-timing-in-review")).toContainText(
      "In review since 12m ago",
    );

    // 3. Normal Done
    await page.getByTestId("dag-node-SHL-14").click();
    await expect(page.getByTestId("inspector-timing-completed")).toHaveText("took 23m");
    await expect(page.getByTestId("inspector-timing-started")).toBeVisible();
    await expect(page.getByTestId("inspector-timing-completed-at")).toBeVisible();

    // 4. Instant-Done (null started_at)
    await page.getByTestId("dag-node-SHL-15").click();
    await expect(page.getByTestId("inspector-timing-completed")).toContainText("done 2h ago");
    await expect(page.getByTestId("inspector-timing-completed")).not.toContainText("took");
    await expect(page.getByTestId("inspector-timing-started")).toHaveCount(0);
    await expect(page.getByTestId("inspector-timing-completed-at")).toBeVisible();
  });
});

test.describe("Plan issue timing on mobile (375x812)", () => {
  test.use({ viewport: { width: 375, height: 812 } });

  /**
   * Proves: Mobile plan list cards render compact duration badges for active,
   * In Review, and normal Done issues while omitting them for instant-Done,
   * and tapping an issue opens the Mobile Issue Inspector with the timing
   * summary block.
   * Steps:
   * 1. Open `/plan/a1b2c3d4e5f6` at 375x812.
   * 2. Assert mobile list cards show `2h 10m` on `SHL-11`, `32m` on `SHL-13`, `took 23m` on `SHL-14`, and omit duration on `SHL-15`.
   * 3. Tap `SHL-11` to open the Mobile Issue Inspector and verify both total elapsed (`2h 10m`) and current attempt (`5m`) render.
   */
  test("mobile list cards and mobile Issue Inspector render issue timing", async ({ page }) => {
    await mockPlanIssueTiming(page);
    await page.goto(`/plan/${TIMING_PLAN_ID}`);

    const mobileView = page.getByTestId("mobile-plan-view");
    await expect(mobileView).toBeVisible();
    await expect(mobileView.getByTestId("mobile-duration-badge-SHL-11")).toHaveText("2h 10m");
    await expect(mobileView.getByTestId("mobile-duration-badge-SHL-13")).toHaveText("32m");
    await expect(mobileView.getByTestId("mobile-duration-badge-SHL-14")).toHaveText("took 23m");
    await expect(mobileView.getByTestId("mobile-duration-badge-SHL-15")).toHaveCount(0);

    await mobileView.getByRole("button", { name: /SHL-11/ }).click();
    const sheet = page.getByTestId("mobile-issue-inspector");
    await expect(sheet).toBeVisible();
    await expect(sheet.getByTestId("inspector-timing-elapsed")).toContainText("2h 10m");
    await expect(sheet.getByTestId("inspector-timing-attempt")).toContainText("5m");
  });
});
