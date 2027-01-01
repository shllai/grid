/**
 * Demo: 3-layer Plan DAG Tab (`Milestone -> Parent -> Leaf`), single-issue
 * Linear state controls (`Backlog <-> Todo`, `In Progress -> Backlog`), and
 * Pause & Retarget active plan preview/apply across desktop and mobile.
 *
 * Shared setup: `installPlanDagControlsMock` (`../e2e/_plan-dag-controls-mock.ts`)
 * intercepts `/api/grid/*` and `/api/plans/960a9fcf1722*` in memory against the
 * throwaway rig without touching any live Linear API key or user workspace.
 */

import {
  CONTROLS_PLAN_SLUG,
  installPlanDagControlsMock,
} from "../e2e/_plan-dag-controls-mock";
import { beat, expect, test } from "./_demo";

test("3-layer Milestones, single-issue state controls, and Pause/Retarget preview", async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === "mobile";
  await installPlanDagControlsMock(page);

  if (!isMobile) {
    await page.goto("/workspace");
    const planView = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await expect(planView.getByTestId("milestone-frame-ms-0")).toBeVisible();
    await expect(planView.getByTestId("container-frame-SHL-10")).toBeVisible();
    await beat(page, 900);

    // 1. Collapse M0 -> bundled x2 cross-milestone edge
    await planView.getByTestId("milestone-toggle-ms-0").click();
    await expect(planView.getByTestId("milestone-card-ms-0")).toBeVisible();
    await expect(planView.getByTestId("dag-edge-bundle-__ms__:ms-0->SHL-3")).toContainText("×2");
    await beat(page, 900);

    // 2. Switch to List mode, toggle Backlog -> Todo, inspect Related link & In Progress -> Backlog
    await page.getByTestId("grid-v2-plan-mode-tab_8cj5t3b7hm2e-list").click();
    await expect(
      planView.getByTestId("grid-v2-plan-list-milestone-tab_8cj5t3b7hm2e-ms-1"),
    ).toBeVisible();
    await beat(page, 700);

    await planView.getByTestId("grid-v2-plan-list-state-btn-tab_8cj5t3b7hm2e-SHL-5").click();
    await expect(
      planView.getByTestId("grid-v2-plan-list-state-btn-tab_8cj5t3b7hm2e-SHL-5"),
    ).toHaveText("→ Backlog");
    await beat(page, 600);

    await planView.getByTestId("grid-v2-plan-list-row-tab_8cj5t3b7hm2e-SHL-3").click();
    const inspector = page.getByTestId("grid-v2-plan-inspector-tab_8cj5t3b7hm2e");
    await expect(inspector.getByTestId("inspector-related-section")).toContainText("SHL-5");
    await inspector.getByTestId("inspector-state-to-backlog").click();
    await expect(inspector.getByTestId("inspector-worker-still-running-notice")).toBeVisible();
    await beat(page, 900);

    // 3. Switch back to DAG, Pause dispatch, open Retarget modal preview & apply replace_issue
    await page.getByTestId("grid-v2-plan-mode-tab_8cj5t3b7hm2e-dag").click();
    await page.getByTestId("grid-v2-plan-pause-tab_8cj5t3b7hm2e").click();
    await expect(page.getByTestId("grid-v2-plan-paused-tab_8cj5t3b7hm2e")).toBeVisible();
    await beat(page, 700);

    await page.getByTestId("grid-v2-plan-retarget-tab_8cj5t3b7hm2e").click();
    const modal = page.getByTestId("plan-retarget-modal");
    await expect(modal.getByTestId("retarget-worktree-warning-SHL-3")).toBeVisible();
    await beat(page, 1_100);

    await modal.getByTestId("retarget-repl-title-SHL-3").fill("Scoped 3-layer DAG v2");
    await modal.getByTestId("retarget-reason-SHL-3").fill("Split deliverable");
    await modal.getByTestId("retarget-confirm-btn").click();
    await expect(modal.getByTestId("retarget-receipt")).toContainText("SHL-250");
    await beat(page, 900);

    await modal.getByTestId("retarget-done-btn").click();
    await page.getByTestId("grid-v2-plan-filter-btn-tab_8cj5t3b7hm2e").click();
    await page.getByTestId("grid-v2-plan-filter-canceled-tab_8cj5t3b7hm2e").click();
    await page.keyboard.press("Escape");
    await expect(planView.getByTestId("dag-superseded-badge-SHL-3")).toHaveText(
      "Superseded → SHL-250",
    );
    await beat(page, 1_000);
    return;
  }

  // Mobile (375x812): showcase Milestone grouping + state toggle + Pause & Retarget preview on /plan/$id
  await page.goto(`/plan/${CONTROLS_PLAN_SLUG}`);
  const mobileView = page.getByTestId("mobile-plan-view");
  await expect(mobileView).toBeVisible();
  await expect(mobileView.getByTestId("mobile-milestone-group-ms-0")).toBeVisible();
  await beat(page, 800);

  await mobileView.getByTestId("mobile-milestone-toggle-ms-0").click();
  await beat(page, 600);

  await mobileView.getByTestId("mobile-list-state-btn-SHL-5").click();
  await expect(mobileView.getByTestId("mobile-list-state-btn-SHL-5")).toHaveText("→ Backlog");
  await beat(page, 700);

  await mobileView.getByTestId("mobile-plan-pause").click();
  await expect(mobileView.getByTestId("mobile-plan-paused-banner")).toBeVisible();
  await beat(page, 700);

  await mobileView.getByTestId("mobile-plan-retarget").click();
  const modal = page.getByTestId("plan-retarget-modal");
  await expect(modal.getByTestId("retarget-worktree-warning-SHL-3")).toBeVisible();
  await beat(page, 1_100);
});
