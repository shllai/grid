/**
 * Demo: Plan DAG card elapsed and completion duration badges alongside the
 * Issue Inspector timing summary block across desktop (1280x800) and mobile
 * (375x812).
 *
 * Shared setup: `mockPlanIssueTiming` (`../e2e/_plan-issue-timing-mock.ts`)
 * intercepts `/api/plans/a1b2c3d4e5f6` and `/ws/state` with relative timestamps
 * for In Progress, retried multi-attempt, dispatched_at fallback, In Review,
 * normal Done, instant-Done (null started_at), and omitted states.
 */

import { mockPlanIssueTiming, TIMING_PLAN_ID } from "../e2e/_plan-issue-timing-mock";
import { beat, expect, test } from "./_demo";

test("Plan issue elapsed and completion durations on DAG cards and Issue Inspector", async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === "mobile";
  await mockPlanIssueTiming(page);
  await page.goto(`/plan/${TIMING_PLAN_ID}`);

  if (!isMobile) {
    await expect(page.getByTestId("dag-node-SHL-11")).toBeVisible();
    await beat(page, 1_500);

    // 1. Inspect retried In Progress issue (total elapsed vs current attempt)
    await page.getByTestId("dag-node-SHL-11").click();
    await beat(page, 1_400);

    // 2. Inspect In Review issue (elapsed + In review since ...)
    await page.getByTestId("dag-node-SHL-13").click();
    await beat(page, 1_400);

    // 3. Inspect normal Done issue (took 23m + Created/Started/Completed)
    await page.getByTestId("dag-node-SHL-14").click();
    await beat(page, 1_400);

    // 4. Inspect instant-Done issue (done 2h ago, no misleading took duration)
    await page.getByTestId("dag-node-SHL-15").click();
    await beat(page, 1_400);
    return;
  }

  // Mobile (375x812): show list cards with duration badges, then inspect retried & Done issues
  const mobileView = page.getByTestId("mobile-plan-view");
  await expect(mobileView).toBeVisible();
  await beat(page, 1_300);

  await mobileView.getByRole("button", { name: /SHL-11/ }).click();
  await expect(page.getByTestId("mobile-issue-inspector")).toBeVisible();
  await beat(page, 1_400);
  await page.getByRole("button", { name: "Close inspector" }).click();
  await beat(page, 700);

  await mobileView.getByRole("button", { name: /SHL-14/ }).click();
  await expect(page.getByTestId("mobile-issue-inspector")).toBeVisible();
  await beat(page, 1_400);
});
