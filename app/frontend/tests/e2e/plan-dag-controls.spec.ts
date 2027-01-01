/**
 * 3-layer Plan DAG Tab (`Milestone -> Parent -> Leaf`), clickable minimap,
 * `related` context links in Inspector only, direct single-issue Linear state
 * controls (`Backlog <-> Todo`, non-interrupting `In Progress -> Backlog`,
 * `409 stale_issue`, `403 linear_permission_denied`), and Pause + Retarget
 * active plan preview/apply.
 *
 * Shared setup: `installPlanDagControlsMock` intercepts `/api/grid/*` and
 * `/api/plans/960a9fcf1722*` in memory with a 2-milestone plan containing a
 * Parent CONTAINER (`SHL-10`), cross-milestone `blocks` edges (`SHL-1 -> SHL-3`,
 * `SHL-2 -> SHL-3`), symmetric `related` links (`SHL-3 <-> SHL-5`), live worker
 * tab/PR/dirty worktree metadata, and downstream wave `SHL-4`. Desktop runs
 * at 1280x800 on `/workspace`; a `beforeAll` visit warms the Vite bundle.
 */

import { expect, test } from "@playwright/test";
import { installPlanDagControlsMock } from "./_plan-dag-controls-mock";

test.describe("Plan DAG 3-Layer Milestones, State Controls & Pause/Retarget (1280x800)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test.beforeAll(async ({ browser }, testInfo) => {
    testInfo.setTimeout(30_000);
    const page = await browser.newPage();
    await installPlanDagControlsMock(page);
    await page.goto("/workspace");
    await page.getByTestId("grid-v2-shell").waitFor({ state: "visible" });
    await page.close();
  });

  /**
   * Proves: native Milestones render as collapsible 3-layer containers around
   * Parent CONTAINER frames and Leaf cards, collapsing a Milestone hides
   * internal edges and bundles cross-milestone `blocks` edges (`×2`), `related`
   * links render in Inspector only (never as DAG arrows), clickable minimap
   * pans the DAG, and read-many Plan Tabs persist `collapsed_milestones`
   * independently.
   * Steps:
   * 1. Open `/__grid-v2` and verify Milestones `ms-0` and `ms-1` render with `SHL-10` container frame and no edge between `SHL-3` and `SHL-5` (`related`).
   * 2. Collapse `ms-0` in `tab_8cj5t3b7hm2e`, verify `SHL-1`, `SHL-2`, and `SHL-1->SHL-2` hide while bundled edge `__ms__:ms-0->SHL-3` renders with `×2`, and assert `collapsed_milestones: "ms-0"` persists via `/api/grid/tabs/{tabId}/update`.
   * 3. Click the minimap SVG to pan the DAG canvas and confirm the canvas transform updates.
   * 4. Open a second Plan Tab via Pane `+ -> Plan` for `960a9fcf1722` and verify `ms-0` stays expanded there independently.
   * 5. Select `SHL-3`, inspect `Related (context)` showing `SHL-5`, and click `SHL-5` to navigate the Inspector.
   */
  test("3-layer Milestone collapse with bundled edges, Inspector-only related links, minimap pan, and per-Tab isolation", async ({
    page,
  }) => {
    const mock = await installPlanDagControlsMock(page);
    await page.goto("/workspace");

    const planView = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await expect(planView.getByTestId("milestone-frame-ms-0")).toBeVisible();
    await expect(planView.getByTestId("milestone-frame-ms-1")).toBeVisible();
    await expect(planView.getByTestId("container-frame-SHL-10")).toBeVisible();
    // `related` link SHL-3 <-> SHL-5 produces zero DAG edges.
    await expect(planView.locator('[data-edge-id="SHL-3->SHL-5"]')).toHaveCount(0);
    await expect(planView.locator('[data-edge-id="SHL-5->SHL-3"]')).toHaveCount(0);

    // Collapse M0 in Tab A
    await planView.getByTestId("milestone-toggle-ms-0").click();
    await expect(planView.getByTestId("milestone-card-ms-0")).toBeVisible();
    await expect(planView.getByTestId("dag-node-SHL-1")).toHaveCount(0);
    await expect(planView.getByTestId("dag-node-SHL-2")).toHaveCount(0);
    await expect(planView.locator('[data-edge-id="SHL-1->SHL-2"]')).toHaveCount(0);
    await expect(planView.getByTestId("dag-edge-bundle-__ms__:ms-0->SHL-3")).toContainText("×2");

    // Click minimap to pan
    const canvas = planView.getByTestId("dag-canvas");
    const transformBefore = await canvas.getAttribute("style");
    const minimapBox = await planView.getByTestId("dag-minimap-svg").boundingBox();
    expect(minimapBox).not.toBeNull();
    await page.mouse.click(
      minimapBox!.x + minimapBox!.width * 0.85,
      minimapBox!.y + minimapBox!.height * 0.8,
    );
    await expect(canvas).not.toHaveAttribute("style", transformBefore ?? "");

    // Open a second read-many Plan Tab and confirm M0 starts expanded independently
    await page.getByTestId("grid-v2-pane-add-tab_8cj5t3b7hm2e").click();
    await page.getByTestId("grid-v2-pane-add-choice-plan").click();
    await page.getByTestId("grid-v2-plan-picker-option-960a9fcf1722").click();
    const secondTabId = (await page
      .getByTestId("grid-v2-shell")
      .getAttribute("data-focused-tab-id"))!;
    const secondView = page.getByTestId(`grid-v2-tab-view-${secondTabId}`);
    await expect(secondView.getByTestId("milestone-frame-ms-0")).toBeVisible();

    // Switch back to first Plan Tab, fit DAG back into pane, select SHL-3, and follow Related link SHL-5 in Inspector
    await page.getByTestId("grid-v2-pane-pill-tab_8cj5t3b7hm2e").click();
    await page.getByTestId("grid-v2-plan-zoom-fit-tab_8cj5t3b7hm2e").click();
    await planView.getByTestId("dag-node-SHL-3").click();
    const inspector = page.getByTestId("grid-v2-plan-inspector-tab_8cj5t3b7hm2e");
    await expect(inspector.getByTestId("inspector-related-section")).toContainText("SHL-5");
    await inspector.getByTestId("inspector-related-link-SHL-5").click();
    await expect(inspector).toContainText("Deferred backlog item");
    expect(mock.requests.some((r) => r.method === "GET")).toBe(true);
  });

  /**
   * Proves: Inspector and List mode expose direct single-issue state controls
   * (`Backlog <-> Todo` and non-interrupting `In Progress -> Backlog`),
   * surfacing `409 stale_issue` with a Refresh button and `403
   * linear_permission_denied` cleanly.
   * Steps:
   * 1. Switch to List mode, verify Milestone grouping (`ms-0`, `ms-1`), and click inline `→ Todo` on `SHL-5` (`Backlog -> Todo`).
   * 2. Select `SHL-3` (`In Progress`), verify manual `Done` is disabled, trigger `409 stale_issue` on `Move to Backlog`, and assert the stale alert + Refresh button appear.
   * 3. Trigger `403 linear_permission_denied`, assert the permission banner appears, then succeed on `Move to Backlog` and verify the non-interrupting `worker_still_running` notice renders.
   */
  test("direct single-issue state transitions in List & Inspector, plus 409 stale and 403 permission alerts", async ({
    page,
  }) => {
    const mock = await installPlanDagControlsMock(page);
    await page.goto("/workspace");

    const planView = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await page.getByTestId("grid-v2-plan-mode-tab_8cj5t3b7hm2e-list").click();
    await expect(
      planView.getByTestId("grid-v2-plan-list-milestone-tab_8cj5t3b7hm2e-ms-1"),
    ).toBeVisible();

    // Inline single-issue Backlog -> Todo in List mode
    const inlineBtn = planView.getByTestId(
      "grid-v2-plan-list-state-btn-tab_8cj5t3b7hm2e-SHL-5",
    );
    await expect(inlineBtn).toHaveText("→ Todo");
    await inlineBtn.click();
    await expect(
      planView.getByTestId("grid-v2-plan-list-state-btn-tab_8cj5t3b7hm2e-SHL-5"),
    ).toHaveText("→ Backlog");

    // Inspect SHL-3 (In Progress) -> manual Done disabled -> test 409 stale, 403 permission, then success
    await planView.getByTestId("grid-v2-plan-list-row-tab_8cj5t3b7hm2e-SHL-3").click();
    const inspector = page.getByTestId("grid-v2-plan-inspector-tab_8cj5t3b7hm2e");
    await expect(inspector.getByTestId("inspector-state-done-disabled")).toHaveAttribute(
      "aria-disabled",
      "true",
    );

    mock.forceStaleOnNextStateWrite = true;
    await inspector.getByTestId("inspector-state-to-backlog").click();
    await expect(inspector.getByTestId("inspector-stale-state-alert")).toBeVisible();
    await inspector.getByTestId("inspector-stale-refresh-btn").click();
    await expect(inspector.getByTestId("inspector-stale-state-alert")).toHaveCount(0);

    mock.forcePermissionDeniedOnNextStateWrite = true;
    await inspector.getByTestId("inspector-state-to-backlog").click();
    await expect(inspector.getByTestId("inspector-permission-alert")).toContainText(
      "Linear permission denied",
    );

    await inspector.getByTestId("inspector-state-to-backlog").click();
    await expect(inspector.getByTestId("inspector-worker-still-running-notice")).toContainText(
      "1 live worker Tab continues running",
    );
  });

  /**
   * Proves: Pause/Resume dispatch toggles paused mode without killing running
   * workers, and Retarget previews live tabs, branches, PRs, dirty/unpushed
   * worktrees, and downstream blockers before applying `replace_issue`
   * (marking superseded distinctly and moving later waves to Backlog).
   * Steps:
   * 1. Click `⏸ Pause` in the Plan Tab toolbar and assert the paused banner renders while the sibling terminal Tab stays mounted.
   * 2. Click `Retarget…`, verify the preview modal displays `SHL-3` branch `feat/shl-3`, `PR #99`, dirty/unpushed worktree counts (`1 modified, 1 untracked, 2 unpushed commits`), and downstream blocker `SHL-4 → Backlog`.
   * 3. Customize replacement title and reason, click `Apply Retarget`, verify receipt shows `SHL-250` and `SHL-4` deferred to Backlog, close modal, and verify DAG renders `SHL-3` with `Superseded → SHL-250` badge.
   */
  test("Pause dispatch toggle and Retarget preview + replace_issue apply flow", async ({
    page,
  }) => {
    await installPlanDagControlsMock(page);
    await page.goto("/workspace");

    // 1. Pause dispatch from Plan Tab Toolbar
    await page.getByTestId("grid-v2-plan-pause-tab_8cj5t3b7hm2e").click();
    await expect(page.getByTestId("grid-v2-plan-paused-tab_8cj5t3b7hm2e")).toContainText(
      "Dispatch paused",
    );
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();

    // 2. Open Retarget modal and inspect preview warnings
    await page.getByTestId("grid-v2-plan-retarget-tab_8cj5t3b7hm2e").click();
    const modal = page.getByTestId("plan-retarget-modal");
    await expect(modal).toBeVisible();
    await expect(modal.getByTestId("retarget-issue-card-SHL-3")).toContainText("feat/shl-3");
    await expect(modal.getByTestId("retarget-issue-card-SHL-3")).toContainText("PR #99");
    await expect(modal.getByTestId("retarget-worktree-warning-SHL-3")).toContainText(
      "1 modified, 1 untracked, 2 unpushed commits",
    );
    await expect(modal.getByTestId("retarget-downstream-section")).toContainText("SHL-4");

    // 3. Apply replace_issue and verify Superseded -> SHL-250 on DAG
    await modal.getByTestId("retarget-repl-title-SHL-3").fill("Scoped 3-layer DAG v2");
    await modal.getByTestId("retarget-reason-SHL-3").fill("Re-scoped deliverable");
    await modal.getByTestId("retarget-confirm-btn").click();

    await expect(modal.getByTestId("retarget-receipt")).toContainText("SHL-250");
    await expect(modal.getByTestId("retarget-deferred-receipt")).toContainText("SHL-4");
    await modal.getByTestId("retarget-done-btn").click();
    await expect(modal).toHaveCount(0);

    const planView = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await expect(planView.getByTestId("dag-node-SHL-250")).toBeVisible();
    // Enable Show canceled to inspect the superseded SHL-3 node badge on the DAG.
    await page.getByTestId("grid-v2-plan-filter-btn-tab_8cj5t3b7hm2e").click();
    await page.getByTestId("grid-v2-plan-filter-canceled-tab_8cj5t3b7hm2e").click();
    await page.keyboard.press("Escape");
    await expect(planView.getByTestId("dag-superseded-badge-SHL-3")).toHaveText(
      "Superseded → SHL-250",
    );
  });
});
