/**
 * Demo: Direct `authority` (`deliver` immediate-merge preview), forward-only
 * `base_branch` editing & old-base PR flagging, retained worktree protection
 * + `Safe cleanup`, launch preflight (`WORKTREE_INIT_SCRIPT` / SHL-134),
 * separated launch-vs-retry errors, and the one-line quiet-plan banner across
 * desktop and mobile.
 *
 * Shared setup: `installPlanPolicyPreflightMock` (`../e2e/_plan-policy-preflight-mock.ts`)
 * intercepts `/api/grid/*` and `/api/plans/960a9fcf1722*` in memory on the
 * throwaway rig.
 */

import {
  POLICY_PLAN_SLUG,
  installPlanPolicyPreflightMock,
} from "../e2e/_plan-policy-preflight-mock";
import { beat, expect, test } from "./_demo";

test("Authority deliver preview, forward-only base_branch, retained worktrees & launch preflight", async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === "mobile";
  const mock = await installPlanPolicyPreflightMock(page);

  if (!isMobile) {
    await page.goto("/workspace");
    const planView = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await expect(planView.getByTestId("plan-quiet-banner")).toBeVisible();
    await beat(page, 900);

    // 1. Open authority modal from quiet banner -> preview deliver -> confirm
    await planView.getByTestId("plan-quiet-banner-action").click();
    const authModal = page.getByTestId("plan-authority-modal");
    await authModal.getByTestId("plan-authority-option-deliver").click();
    await expect(authModal.getByTestId("deliver-eligible-SHL-185")).toBeVisible();
    await beat(page, 1_100);
    await authModal.getByTestId("plan-authority-confirm").click();
    await expect(page.getByTestId("grid-v2-plan-authority-tab_8cj5t3b7hm2e")).toContainText("deliver");
    await beat(page, 800);

    // 2. Edit forward-only base_branch -> preview old-base PRs -> save
    await page.getByTestId("grid-v2-plan-base-tab_8cj5t3b7hm2e").click();
    const baseModal = page.getByTestId("plan-base-branch-modal");
    await baseModal.getByTestId("plan-base-branch-input").fill("release/v0.2");
    await expect(baseModal.getByTestId("old-base-pr-SHL-185")).toBeVisible();
    await beat(page, 1_000);
    await baseModal.getByTestId("plan-base-branch-confirm").click();
    await expect(planView.getByTestId("dag-old-base-badge-SHL-185")).toBeVisible();
    await beat(page, 800);

    // 3. Inspect dirty worktree + preflight mismatch + separated errors on SHL-187, re-check, then Safe cleanup on SHL-188
    await planView.getByTestId("dag-node-SHL-187").click();
    const inspector = page.getByTestId("grid-v2-plan-inspector-tab_8cj5t3b7hm2e");
    await expect(inspector.getByTestId("inspector-launch-error")).toBeVisible();
    await expect(inspector.getByTestId("inspector-retry-error")).toBeVisible();
    await beat(page, 1_000);

    mock.preflightFixedKeys.add("SHL-187");
    await inspector.getByTestId("inspector-preflight-recheck-btn").click();
    await expect(inspector.getByTestId("inspector-preflight-status")).toHaveText("ok");
    await beat(page, 800);

    await planView.getByTestId("dag-node-SHL-188").click();
    await inspector.getByTestId("inspector-worktree-cleanup-btn").click();
    await expect(inspector.getByTestId("inspector-worktree-section")).toHaveCount(0);
    await beat(page, 900);
    return;
  }

  // Mobile (375x812): showcase quiet banner + authority/base triggers on /plan/$id
  await page.goto(`/plan/${POLICY_PLAN_SLUG}`);
  const mobileView = page.getByTestId("mobile-plan-view");
  await expect(mobileView).toBeVisible();
  await expect(mobileView.getByTestId("plan-quiet-banner")).toBeVisible();
  await beat(page, 800);

  await mobileView.getByTestId("mobile-plan-authority-trigger").click();
  const authModal = page.getByTestId("plan-authority-modal");
  await authModal.getByTestId("plan-authority-option-deliver").click();
  await expect(authModal.getByTestId("deliver-eligible-SHL-185")).toBeVisible();
  await beat(page, 900);
  await authModal.getByTestId("plan-authority-confirm").click();
  await beat(page, 800);
});
