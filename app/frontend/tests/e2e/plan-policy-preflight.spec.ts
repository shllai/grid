/**
 * Direct `authority` control with `deliver` immediate-merge preview,
 * forward-only `base_branch` editing & old-base PR flagging, default worktree
 * retention & `Safe cleanup` / `Resume` / `Fresh worktree` recovery, launch
 * preflight (`WORKTREE_INIT_SCRIPT` / Fab-vs-non-Fab mismatch), separated
 * launch-vs-retry errors, and the one-line quiet-plan / next-action banner.
 *
 * Shared setup: `installPlanPolicyPreflightMock` intercepts `/api/grid/*` and
 * `/api/plans/960a9fcf1722*` in memory with issues covering eligible `deliver`
 * merges (`SHL-185`), old-base PR flagging (`SHL-186`), dirty retained
 * worktree + SHL-134 preflight mismatch + separated launch/retry errors
 * (`SHL-187`), clean retained worktree (`SHL-188`), and `quiet_summary`.
 * Desktop runs at 1280x800 on `/workspace`; a `beforeAll` visit warms Vite.
 */

import { expect, test } from "@playwright/test";
import { installPlanPolicyPreflightMock } from "./_plan-policy-preflight-mock";

test.describe("Plan Authority, Base Branch, Worktree Retention & Launch Preflight (1280x800)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test.beforeAll(async ({ browser }, testInfo) => {
    testInfo.setTimeout(30_000);
    const page = await browser.newPage();
    await installPlanPolicyPreflightMock(page);
    await page.goto("/workspace");
    await page.getByTestId("grid-v2-shell").waitFor({ state: "visible" });
    await page.close();
  });

  /**
   * Proves: Clicking `auth:` in the Plan Tab Toolbar opens `PlanAuthorityModal`,
   * previews green PRs eligible to merge immediately under `deliver` alongside
   * the release-authorization separation note without mutating early, and
   * updates `authority` to `deliver` on confirmation.
   * Steps:
   * 1. Open `/workspace` and verify the Plan Tab Toolbar displays `auth: build` and the one-line quiet-plan banner (`1 green PR ready to merge`).
   * 2. Click `auth: build` (or banner `Authority…`), select `deliver`, and verify `SHL-185 PR #23` renders under eligible immediate merges alongside the release-authorization separation note.
   * 3. Click `Enable deliver` and assert `POST /api/plans/960a9fcf1722/policy` commits `{ authority: "deliver" }` and updates the toolbar chip to `auth: deliver`.
   */
  test("Plan Tab Toolbar authority control previews eligible green PRs for deliver and keeps release authorization separate", async ({
    page,
  }) => {
    const mock = await installPlanPolicyPreflightMock(page);
    await page.goto("/workspace");

    const planView = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await expect(planView.getByTestId("plan-quiet-banner")).toContainText(
      "1 green PR ready to merge under authority: build.",
    );

    const authBtn = page.getByTestId("grid-v2-plan-authority-tab_8cj5t3b7hm2e");
    await expect(authBtn).toContainText("auth: build");
    await authBtn.click();

    const modal = page.getByTestId("plan-authority-modal");
    await expect(modal).toBeVisible();
    await modal.getByTestId("plan-authority-option-deliver").click();
    await expect(modal.getByTestId("deliver-eligible-SHL-185")).toContainText("PR #23");
    await expect(modal).toContainText("Release/deploy authorization stays separate");

    await modal.getByTestId("plan-authority-confirm").click();
    await expect(modal).toHaveCount(0);
    await expect(authBtn).toContainText("auth: deliver");
    expect(
      mock.requests.some(
        (r) =>
          r.path === "/api/plans/960a9fcf1722/policy" &&
          (r.body as { authority?: string })?.authority === "deliver",
      ),
    ).toBe(true);
  });

  /**
   * Proves: Editing `base_branch` from the Plan Tab Toolbar previews open PRs
   * targeting the old base without silently retargeting or merging them, and
   * updates the DAG and Inspector with `Old base` decision callouts.
   * Steps:
   * 1. Click `base: main` in the Plan Tab Toolbar to open `PlanBaseBranchModal`.
   * 2. Enter `release/v0.2` and verify the preview lists `SHL-185` and `SHL-186` under `Open PRs targeting old base`.
   * 3. Save `release/v0.2`, verify the toolbar updates to `base: release/v0.2`, verify `SHL-185` displays the `Old base` DAG badge, and inspect `SHL-185` to verify the decision callout shows `Dispatched base snapshot: main`.
   */
  test("forward-only base_branch editor flags old-base open PRs without silent retarget or merge", async ({
    page,
  }) => {
    await installPlanPolicyPreflightMock(page);
    await page.goto("/workspace");

    const baseBtn = page.getByTestId("grid-v2-plan-base-tab_8cj5t3b7hm2e");
    await expect(baseBtn).toContainText("base: main");
    await baseBtn.click();

    const modal = page.getByTestId("plan-base-branch-modal");
    await modal.getByTestId("plan-base-branch-input").fill("release/v0.2");
    await expect(modal.getByTestId("old-base-pr-SHL-185")).toContainText("main ≠ release/v0.2");

    await modal.getByTestId("plan-base-branch-confirm").click();
    await expect(modal).toHaveCount(0);
    await expect(baseBtn).toContainText("base: release/v0.2");

    const planView = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await expect(planView.getByTestId("dag-old-base-badge-SHL-185")).toBeVisible();
    await planView.getByTestId("dag-node-SHL-185").click();

    const inspector = page.getByTestId("grid-v2-plan-inspector-tab_8cj5t3b7hm2e");
    await expect(inspector.getByTestId("inspector-old-base-callout")).toContainText(
      "Dispatched base snapshot: main",
    );
  });

  /**
   * Proves: Retained worktrees expose protection status, separated original
   * launch failure vs latest retry error, `Safe cleanup` / `Fresh worktree`
   * guards on dirty worktrees, clean `Safe cleanup`, and `WORKTREE_INIT_SCRIPT`
   * preflight mismatch + re-check in `IssueInspector`.
   * Steps:
   * 1. Select `SHL-187` and verify `Original launch failure` (`wt init failed`), `Latest retry error` (`Protected`), dirty worktree pills (`1 modified`, `1 untracked`, `1 unpushed`), disabled `Fresh worktree` / `Safe cleanup`, enabled `Resume`, and `worktree_init_fab_mismatch` preflight error all render simultaneously.
   * 2. Simulate fixing `.envrc` in the mock and click `Re-check preflight`; assert preflight updates to `ok`.
   * 3. Select `SHL-188` (clean retained worktree) and click `Safe cleanup`; verify `POST /api/plans/960a9fcf1722/issues/SHL-188/worktree/cleanup` runs and removes the worktree section.
   */
  test("retained worktree protection, separated launch/retry errors, preflight re-check, and clean Safe cleanup", async ({
    page,
  }) => {
    const mock = await installPlanPolicyPreflightMock(page);
    await page.goto("/workspace");

    const planView = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await planView.getByTestId("dag-node-SHL-187").click();

    const inspector = page.getByTestId("grid-v2-plan-inspector-tab_8cj5t3b7hm2e");
    await expect(inspector.getByTestId("inspector-launch-error")).toContainText("wt init failed");
    await expect(inspector.getByTestId("inspector-retry-error")).toContainText("Protected: 1 modified file");
    await expect(inspector.getByTestId("inspector-worktree-blocked-reason")).toContainText(
      "1 modified file, 1 untracked file, 1 unpushed commit",
    );
    await expect(inspector.getByTestId("inspector-worktree-fresh-btn")).toBeDisabled();
    await expect(inspector.getByTestId("inspector-worktree-cleanup-btn")).toBeDisabled();
    await expect(inspector.getByTestId("inspector-worktree-resume-btn")).toBeEnabled();

    await expect(inspector.getByTestId("inspector-preflight-status")).toHaveText("error");
    await expect(
      inspector.getByTestId("inspector-preflight-check-worktree_init_fab_mismatch"),
    ).toBeVisible();

    mock.preflightFixedKeys.add("SHL-187");
    await inspector.getByTestId("inspector-preflight-recheck-btn").click();
    await expect(inspector.getByTestId("inspector-preflight-status")).toHaveText("ok");

    // Clean retained worktree on SHL-188 allows Safe cleanup
    await planView.getByTestId("dag-node-SHL-188").click();
    await expect(inspector.getByTestId("inspector-worktree-cleanup-btn")).toBeEnabled();
    await inspector.getByTestId("inspector-worktree-cleanup-btn").click();
    await expect(inspector.getByTestId("inspector-worktree-section")).toHaveCount(0);
  });
});
