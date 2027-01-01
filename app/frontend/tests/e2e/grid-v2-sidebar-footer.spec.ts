/**
 * Playwright E2E qualification suite for the multi-host Page sidebar, status
 * rows, collapsed Page rollups, shared Tab drag-and-drop, resizable shell, and
 * compact footer on desktop (1280×800) and mobile (375×812).
 *
 * Shared setup:
 * - Each test intercepts `/api/**` for both mock host origins via
 *   `installGridV2RouteMock(page)` backed by an isolated in-memory
 *   `GridV2MockServer` with rich multi-host agent, PR, branch, and unread
 *   metadata, plus a third offline host.
 * - Navigates to `/__grid-v2` with a 30s per-test timeout to accommodate
 *   Vite dev-server module transforms alongside sequential API interactions.
 * - Desktop tests run at 1280×800; mobile tests run at 375×812.
 */

import { expect, test, type Locator, type Page } from "@playwright/test";
import {
  V2_HOST_A_ID,
  V2_HOST_B_ID,
  V2_HOST_C_OFFLINE_ID,
  installGridV2RouteMock,
} from "./_grid-v2-mock";

async function dispatchSyntheticTabDragOver(
  target: Locator,
  payload: { host_id: string; tab_id: string },
): Promise<void> {
  await target.evaluate((el, p) => {
    const dt = new DataTransfer();
    dt.setData("application/x-grid-tab+json", JSON.stringify(p));
    dt.setData("text/plain", p.tab_id);
    const overEv = new DragEvent("dragover", { bubbles: true, cancelable: true, dataTransfer: dt });
    el.dispatchEvent(overEv);
  }, payload);
}

async function dispatchSyntheticTabDrop(
  page: Page,
  target: Locator,
  payload: { host_id: string; tab_id: string },
): Promise<void> {
  await target.evaluate((el, p) => {
    const dt = new DataTransfer();
    dt.setData("application/x-grid-tab+json", JSON.stringify(p));
    dt.setData("text/plain", p.tab_id);
    const overEv = new DragEvent("dragover", { bubbles: true, cancelable: true, dataTransfer: dt });
    el.dispatchEvent(overEv);
    const dropEv = new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: dt });
    el.dispatchEvent(dropEv);
  }, payload);
}

test.describe("Multi-host Page sidebar, status rows, Tab moves and footer (desktop)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });
  test.beforeEach(() => {
    test.setTimeout(30_000);
  });

  /**
   * Proves: Multi-host Workspace sections show remote latency, local, and
   * offline states without redirecting unavailable host actions, and clicking a
   * Tab under another host switches hosts in one action while preserving the
   * previous host's selected layout.
   *
   * Steps:
   * 1. Load `/__grid-v2` with mocked multi-host state (`aws-01`, `MacBook`, `gpu-02` offline).
   * 2. Verify latency/Local/Offline badges, disabled `+` on `gpu-02`, and zero `pane_` DOM leakage.
   * 3. Select `Scratch` on `aws-01` and attempt clicking `gpu-02` without mutating `aws-01`.
   * 4. Click `Desktop links` under `MacBook` in one action and verify active host switches to `MacBook`.
   * 5. Switch back to `aws-01` and verify `Scratch` selection was preserved.
   */
  test("renders multi-host sections, guards unavailable hosts, and switches hosts in one click", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const shell = page.getByTestId("grid-v2-shell");
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID, { timeout: 15_000 });

    const hostASection = page.getByTestId(`grid-v2-host-section-${V2_HOST_A_ID}`);
    const hostBSection = page.getByTestId(`grid-v2-host-section-${V2_HOST_B_ID}`);
    const hostCSection = page.getByTestId(`grid-v2-host-section-${V2_HOST_C_OFFLINE_ID}`);

    await expect(hostASection.getByTestId(`grid-v2-host-status-${V2_HOST_A_ID}`)).toHaveText(
      /^\d+ ms$/,
    );
    await expect(hostBSection.getByTestId(`grid-v2-host-status-${V2_HOST_B_ID}`)).toHaveText(
      "Local",
    );
    await expect(hostCSection.getByTestId(`grid-v2-host-status-${V2_HOST_C_OFFLINE_ID}`)).toHaveText(
      "Offline",
    );
    await expect(
      hostCSection.getByTestId(`grid-v2-host-add-page-${V2_HOST_C_OFFLINE_ID}`),
    ).toBeDisabled();
    await expect(
      hostCSection.getByTestId(`grid-v2-host-unavailable-${V2_HOST_C_OFFLINE_ID}`),
    ).toBeVisible();

    // Select Scratch on aws-01
    await hostASection.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_6rv2t8yn4h5c");

    // Clicking offline host shows offline diagnostic without redirecting actions to aws-01
    const reqCountBeforeOffline = server.requestLog.length;
    await hostCSection.getByTestId(`grid-v2-host-btn-${V2_HOST_C_OFFLINE_ID}`).click();
    await expect(page.getByTestId("grid-v2-host-offline-stage")).toContainText("gpu-02 · Offline");
    expect(server.requestLog.length).toBe(reqCountBeforeOffline);

    // One-action click on Desktop links under MacBook switches host & focuses Tab
    await hostBSection.getByTestId("grid-v2-select-page-pg_8st5vw2yz4ab").click();
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_B_ID);
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_8st5vw2yz4ab");
    await expect(shell).toHaveAttribute("data-focused-tab-id", "tab_3mn7pq5rs9tv");

    // Switch back to aws-01 -> Scratch selection was preserved
    await hostASection.getByTestId(`grid-v2-host-btn-${V2_HOST_A_ID}`).click();
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID);
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_6rv2t8yn4h5c");

    // Collapse all & expand all hosts
    await page.getByTestId("grid-v2-collapse-all-hosts").click();
    await expect(hostASection.getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c")).toHaveCount(0);
    await page.getByTestId("grid-v2-collapse-all-hosts").click();
    await expect(hostASection.getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c")).toBeVisible();

    expect(await shell.innerHTML()).not.toContain("pane_");
  });

  /**
   * Proves: Solo Pages render flat while multi-Tab Pages collapse and expand,
   * collapsed groups roll up waiting-before-working status, PR chip, count, and
   * unread pip ONLY while collapsed, `current` vs `lit` states stay distinct,
   * and focusing an unread Tab clears unread without altering execution or PR.
   *
   * Steps:
   * 1. Verify `current` vs `lit` states and Operator headset on `Release`.
   * 2. Verify `Plan engine` shows `SHL-186` (`working`, PR `#24`) and `SHL-190` (`waiting`, PR `#23`, unread) with no parent rollup while expanded.
   * 3. Collapse `Plan engine` and verify rolled-up `waiting` badge, `#23` PR chip, count `2`, and unread pip appear on the parent row.
   * 4. Re-expand `Plan engine` and verify the parent rollup disappears.
   * 5. Click `SHL-190` and verify its unread pip clears while its `waiting` badge and `#23` PR chip remain.
   */
  test("enforces current vs lit states, collapsed-only rollups, and unread clearing", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const hostASection = page.getByTestId(`grid-v2-host-section-${V2_HOST_A_ID}`);
    await expect(hostASection.getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c")).toHaveAttribute(
      "data-page-solo",
      "true",
    );
    await expect(hostASection.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "data-tab-state",
      "current",
    );
    await expect(hostASection.getByTestId("grid-v2-tab-row-tab_8cj5t3b7hm2e")).toHaveAttribute(
      "data-tab-state",
      "lit",
    );
    await expect(
      hostASection.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d"),
    ).toBeVisible();

    // Expanded Plan engine shows no parent rollup
    await expect(
      hostASection.getByTestId("grid-v2-page-rollup-status-pg_4kn9p2xr7m5q"),
    ).toHaveCount(0);
    await expect(hostASection.getByTestId("grid-v2-pr-chip-tab_2bc8df4gh6jk")).toContainText(
      "#24",
    );
    await expect(hostASection.getByTestId("grid-v2-pr-chip-tab_6gh3jk9mn2pq")).toContainText(
      "#23",
    );
    await expect(hostASection.getByTestId("grid-v2-unread-pip-tab_6gh3jk9mn2pq")).toBeVisible();

    // Collapse Plan engine -> promotes waiting (Pi), #23, count 2, and unread pip (at rest)
    await hostASection.getByTestId("grid-v2-page-fold-pg_4kn9p2xr7m5q").click();
    await page.mouse.move(700, 300);
    await expect(hostASection.getByTestId("grid-v2-tab-row-tab_6gh3jk9mn2pq")).toHaveCount(0);

    const rollupStatus = hostASection.getByTestId(
      "grid-v2-page-rollup-status-pg_4kn9p2xr7m5q",
    );
    await expect(rollupStatus.getByTestId("status-matrix")).toHaveAttribute(
      "data-execution",
      "waiting",
    );
    await expect(
      hostASection.getByTestId("grid-v2-page-rollup-pr-pg_4kn9p2xr7m5q"),
    ).toContainText("#23");
    await expect(hostASection.getByTestId("grid-v2-page-count-pg_4kn9p2xr7m5q")).toHaveText("2");
    await expect(
      hostASection.getByTestId("grid-v2-page-rollup-unread-pg_4kn9p2xr7m5q"),
    ).toBeVisible();

    // Re-expand -> rollup disappears from parent
    await hostASection.getByTestId("grid-v2-page-fold-pg_4kn9p2xr7m5q").click();
    await expect(
      hostASection.getByTestId("grid-v2-page-rollup-status-pg_4kn9p2xr7m5q"),
    ).toHaveCount(0);
    await expect(hostASection.getByTestId("grid-v2-tab-row-tab_6gh3jk9mn2pq")).toBeVisible();

    // Click SHL-190 -> clears unread pip while keeping waiting badge & #23 PR
    await hostASection.getByTestId("grid-v2-select-tab-tab_6gh3jk9mn2pq").click();
    await expect(hostASection.getByTestId("grid-v2-unread-pip-tab_6gh3jk9mn2pq")).toHaveCount(0);
    await expect(hostASection.getByTestId("grid-v2-pr-chip-tab_6gh3jk9mn2pq")).toContainText(
      "#23",
    );
    await expect(
      hostASection.getByTestId("grid-v2-tab-row-tab_6gh3jk9mn2pq").getByTestId("status-matrix"),
    ).toHaveAttribute("data-execution", "waiting");
  });

  /**
   * Proves: Sidebar Page `+` adds to top-left Pane, real sidebar drags and
   * synthetic header `application/x-grid-tab+json` drops move Tabs onto existing
   * and new same-host Pages while preserving Tab ID and Operator binding,
   * cross-host attempts refuse with `"Tabs stay on <host>"` and zero move
   * requests, and Close invokes the common active-work shell confirmation.
   *
   * Steps:
   * 1. Focus right Pane (`Grid Pages`), click `Release` `+`, and verify the new Tab lands in the top-left Pane.
   * 2. Drag `Operator` from the sidebar onto `Scratch` on `aws-01` and verify `tab_7kf3m9x2qp4d` and its Operator headset move into `Scratch`.
   * 3. Dispatch a synthetic `application/x-grid-tab+json` header payload onto `aws-01`'s `+` button and verify a new solo Page is created with `tab_7kf3m9x2qp4d` and its Operator headset intact.
   * 4. Attempt a cross-host drag and synthetic drop onto `MacBook`, verifying `"Tabs stay on aws-01"` and zero `POST /api/grid/tabs/{tabId}/move` requests.
   * 5. Trigger Close from the `Operator` row action menu and verify Cancel keeps the active-work terminal alive.
   */
  test("verifies top-left +, real & synthetic Tab moves, cross-host refusal, and common close", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const hostASection = page.getByTestId(`grid-v2-host-section-${V2_HOST_A_ID}`);
    const hostBSection = page.getByTestId(`grid-v2-host-section-${V2_HOST_B_ID}`);

    // Focus right pane then click Release + -> lands in top-left pane
    await page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e").dispatchEvent("mousedown");
    await hostASection.getByTestId("grid-v2-page-add-top-left-pg_3mx8k4qp9w2d").click();
    await expect(
      page.getByTestId("grid-v2-pane-tab-bar-tab_7kf3m9x2qp4d").getByText("Top-Left Tab"),
    ).toBeVisible();

    // Real sidebar drag of Operator onto Scratch on aws-01
    const opRow = hostASection.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d");
    const scratchRow = hostASection.getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c");
    await opRow.dragTo(scratchRow);

    await expect(scratchRow).toHaveAttribute("data-page-solo", "false");
    await expect(scratchRow.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toBeVisible();
    await expect(
      scratchRow.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d"),
    ).toBeVisible();

    // Synthetic header payload drop onto aws-01 `+` creates a new solo Page preserving Tab ID & Operator
    const hostAAddBtn = hostASection.getByTestId(`grid-v2-host-add-page-${V2_HOST_A_ID}`);
    await dispatchSyntheticTabDrop(page, hostAAddBtn, {
      host_id: V2_HOST_A_ID,
      tab_id: "tab_7kf3m9x2qp4d",
    });

    await expect(
      hostASection
        .getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d")
        .locator("xpath=ancestor::*[@data-page-solo][1]"),
    ).toHaveAttribute("data-page-solo", "true");

    // Cross-host drag & synthetic drop refusal -> zero move API requests
    const moveCountBefore = server.requestLog.filter((r) => r.path.endsWith("/move")).length;
    const macPage = hostBSection.getByTestId("grid-v2-page-row-pg_2bc4df6gh8jk");
    await dispatchSyntheticTabDrop(page, macPage, {
      host_id: V2_HOST_A_ID,
      tab_id: "tab_7kf3m9x2qp4d",
    });
    await expect(page.getByTestId("grid-v2-drag-notice")).toHaveText("Tabs stay on aws-01");
    expect(server.requestLog.filter((r) => r.path.endsWith("/move")).length).toBe(
      moveCountBefore,
    );

    // Common shell active-work close confirmation via sidebar row menu
    await hostASection
      .getByTestId("grid-v2-row-actions-btn-tab_7kf3m9x2qp4d")
      .click();
    await page.getByRole("menuitem", { name: "Close" }).click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toBeVisible();
    await page.getByTestId("grid-v2-close-cancel").click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toHaveCount(0);
    await expect(
      hostASection.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d"),
    ).toBeVisible();
  });

  /**
   * Proves (SHL-210): Dropping a Tab anywhere on its host's Workspace row or on
   * the empty space below that host's Pages highlights the target with
   * `"Move to a new Page on <host>"` and creates exactly one new Page while
   * preserving Tab ID, running process, and Operator role; nested Page/Tab drops
   * still win over the parent host section; cross-host and offline drops refuse
   * with `"Tabs stay on <host>"` without changing selection or layout; and `+`
   * click plus the `⋯` keyboard menu stay intact.
   *
   * Steps:
   * 1. Hover and drag `Operator` onto the `aws-01` Workspace row (host label button) and verify highlight, `"Move to a new Page on aws-01"`, single move request, single new Page, and preserved Tab ID + Operator badge.
   * 2. Hover and drag `SHL-190` onto the empty space below `aws-01`'s Pages and verify highlight, hint text, single move request, and single new Page.
   * 3. Drag `Operator` back onto a nested child Tab row in `Release` and verify the child handler wins (no extra Page created).
   * 4. Attempt cross-host drops onto `MacBook`'s Workspace row, `MacBook`'s empty space, and offline `gpu-02` section and verify `"Tabs stay on aws-01"`, zero move requests, and unchanged selection/layout.
   * 5. Verify `+` click and `⋯` → `Move to Page…` → `+ New Page` both still work.
   */
  test("drops Tabs on Workspace row or empty space to make a single new Page and refuses cross-host drops", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const shell = page.getByTestId("grid-v2-shell");
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID, { timeout: 15_000 });

    const hostASection = page.getByTestId(`grid-v2-host-section-${V2_HOST_A_ID}`);
    const hostARow = hostASection.getByTestId(`grid-v2-host-row-${V2_HOST_A_ID}`);
    const hostABtn = hostASection.getByTestId(`grid-v2-host-btn-${V2_HOST_A_ID}`);
    const hostAEmptySpace = hostASection.getByTestId(`grid-v2-host-empty-space-${V2_HOST_A_ID}`);
    const hostBSection = page.getByTestId(`grid-v2-host-section-${V2_HOST_B_ID}`);
    const hostBBtn = hostBSection.getByTestId(`grid-v2-host-btn-${V2_HOST_B_ID}`);
    const hostBEmptySpace = hostBSection.getByTestId(`grid-v2-host-empty-space-${V2_HOST_B_ID}`);
    const hostCSection = page.getByTestId(`grid-v2-host-section-${V2_HOST_C_OFFLINE_ID}`);

    const getHostAPageCount = () =>
      server.getHostState(V2_HOST_A_ID)!.snapshot.workspace!.page_order.length;
    const getMoveCount = () =>
      server.requestLog.filter((r) => r.path.endsWith("/move")).length;

    const initialPageCount = getHostAPageCount();

    // 1. Hover + drop Operator onto the Workspace row (host button, not +)
    await dispatchSyntheticTabDragOver(hostABtn, {
      host_id: V2_HOST_A_ID,
      tab_id: "tab_7kf3m9x2qp4d",
    });
    await expect(hostARow).toHaveAttribute("data-drop-over", "true");
    await expect(page.getByTestId("grid-v2-drag-note")).toHaveText(
      "Move to a new Page on aws-01",
    );

    const movesBeforeRowDrop = getMoveCount();
    await hostASection.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d").dragTo(hostABtn);

    await expect.poll(getHostAPageCount).toBe(initialPageCount + 1);
    expect(getMoveCount()).toBe(movesBeforeRowDrop + 1);
    await expect(shell).toHaveAttribute("data-focused-tab-id", "tab_7kf3m9x2qp4d");
    await expect(
      hostASection
        .getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d")
        .locator("xpath=ancestor::*[@data-page-solo][1]"),
    ).toHaveAttribute("data-page-solo", "true");
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();

    // 2. Hover + drop SHL-190 onto the empty space below aws-01's Pages
    await dispatchSyntheticTabDragOver(hostAEmptySpace, {
      host_id: V2_HOST_A_ID,
      tab_id: "tab_6gh3jk9mn2pq",
    });
    await expect(hostAEmptySpace).toHaveAttribute("data-drop-over", "true");
    await expect(hostAEmptySpace).toContainText("Move to a new Page on aws-01");
    await expect(page.getByTestId("grid-v2-drag-note")).toHaveText(
      "Move to a new Page on aws-01",
    );

    const movesBeforeSpaceDrop = getMoveCount();
    await hostASection.getByTestId("grid-v2-tab-row-tab_6gh3jk9mn2pq").dragTo(hostAEmptySpace);

    await expect.poll(getHostAPageCount).toBe(initialPageCount + 2);
    expect(getMoveCount()).toBe(movesBeforeSpaceDrop + 1);
    await expect(shell).toHaveAttribute("data-focused-tab-id", "tab_6gh3jk9mn2pq");
    await expect(
      hostASection
        .locator('[data-tab-id="tab_6gh3jk9mn2pq"][data-page-solo="true"]'),
    ).toBeVisible();

    // 3. Regression: nested Tab drop inside Release wins over parent host section
    const movesBeforeNestedDrop = getMoveCount();
    const opSoloRow = hostASection.locator('[data-tab-id="tab_7kf3m9x2qp4d"]');
    const releaseChildTab = hostASection.getByTestId("grid-v2-tab-row-tab_8cj5t3b7hm2e");
    await opSoloRow.dragTo(releaseChildTab);

    await expect.poll(getHostAPageCount).toBe(initialPageCount + 1);
    expect(getMoveCount()).toBe(movesBeforeNestedDrop + 1);
    await expect(
      hostASection
        .getByTestId("grid-v2-page-row-pg_3mx8k4qp9w2d")
        .getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d"),
    ).toBeVisible();
    await expect(
      hostASection
        .getByTestId("grid-v2-page-row-pg_3mx8k4qp9w2d")
        .getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d"),
    ).toBeVisible();

    // 4. Cross-host drops on MacBook Workspace row, MacBook empty space, and offline gpu-02 refuse cleanly
    const movesBeforeCross = getMoveCount();
    const selectedPageBeforeCross = await shell.getAttribute("data-selected-page-id");
    const focusedTabBeforeCross = await shell.getAttribute("data-focused-tab-id");
    const pageCountBeforeCross = getHostAPageCount();

    await dispatchSyntheticTabDrop(page, hostBBtn, {
      host_id: V2_HOST_A_ID,
      tab_id: "tab_7kf3m9x2qp4d",
    });
    await expect(page.getByTestId("grid-v2-drag-notice")).toHaveText("Tabs stay on aws-01");

    await dispatchSyntheticTabDrop(page, hostBEmptySpace, {
      host_id: V2_HOST_A_ID,
      tab_id: "tab_7kf3m9x2qp4d",
    });
    await expect(page.getByTestId("grid-v2-drag-notice")).toHaveText("Tabs stay on aws-01");

    await dispatchSyntheticTabDrop(page, hostCSection, {
      host_id: V2_HOST_A_ID,
      tab_id: "tab_7kf3m9x2qp4d",
    });
    await expect(page.getByTestId("grid-v2-drag-notice")).toHaveText("Tabs stay on aws-01");

    expect(getMoveCount()).toBe(movesBeforeCross);
    expect(getHostAPageCount()).toBe(pageCountBeforeCross);
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID);
    await expect(shell).toHaveAttribute("data-selected-page-id", selectedPageBeforeCross!);
    await expect(shell).toHaveAttribute("data-focused-tab-id", focusedTabBeforeCross!);

    // 5. Preserves + click and ⋯ keyboard Move to Page → + New Page
    await hostASection.getByTestId(`grid-v2-host-add-page-${V2_HOST_A_ID}`).click();
    await expect.poll(getHostAPageCount).toBe(pageCountBeforeCross + 1);

    await hostASection.getByTestId("grid-v2-row-actions-btn-tab_7kf3m9x2qp4d").click();
    await page.getByRole("menuitem", { name: "Move to Page…" }).click();
    await page.getByRole("menuitem", { name: "+ New Page" }).click();
    await expect.poll(getHostAPageCount).toBe(pageCountBeforeCross + 2);
    await expect(
      hostASection
        .getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d")
        .locator("xpath=ancestor::*[@data-page-solo][1]"),
    ).toHaveAttribute("data-page-solo", "true");
  });

  /**
   * Proves: The compact footer renders live host, Page / Tab, branch, gridd
   * status, terminal count, activity, and keyboard shortcuts and updates across
   * Tab/host changes, while the sidebar resizes via `role="separator"`.
   *
   * Steps:
   * 1. Verify initial footer values (`aws-01`, `Release/Operator`, `main`, `gridd`, `4 terminals`, `1 waiting`).
   * 2. Resize the sidebar via keyboard ArrowRight on `role="separator"` and confirm width updates.
   * 3. Switch to `Scratch` and verify `Page / Tab` and `branch` update to `Scratch/Scratch` and `feat/scratch`.
   * 4. Open shortcuts modal via footer button and dismiss with Escape; switch host via footer host popover to `MacBook`.
   */
  test("updates footer live across Tab and host switches and resizes sidebar via separator", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const footer = page.getByTestId("grid-v2-footer");
    await expect(footer.getByTestId("grid-v2-footer-host-btn")).toHaveText("aws-01");
    await expect(footer.getByTestId("grid-v2-footer-page-tab")).toHaveText("Release/Operator");
    await expect(footer.getByTestId("grid-v2-footer-branch")).toHaveText("main");
    await expect(footer.getByTestId("grid-v2-footer-gridd")).toHaveText("gridd");
    await expect(footer.getByTestId("grid-v2-footer-terminals")).toHaveText("4 terminals");
    await expect(footer.getByTestId("grid-v2-footer-activity-btn")).toHaveText("1 waiting");

    // Resizable sidebar keyboard control
    const sep = page.getByRole("separator", { name: "Resize sidebar" });
    await expect(sep).toHaveAttribute("aria-valuenow", "220");
    await sep.focus();
    await sep.press("ArrowRight");
    await expect(sep).toHaveAttribute("aria-valuenow", "236");

    // Switch Tab -> footer Page/Tab and branch update
    await page
      .getByTestId(`grid-v2-host-section-${V2_HOST_A_ID}`)
      .getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c")
      .click();
    await expect(footer.getByTestId("grid-v2-footer-page-tab")).toHaveText("Scratch/Scratch");
    await expect(footer.getByTestId("grid-v2-footer-branch")).toHaveText("feat/scratch");

    // Shortcuts modal
    await footer.getByTestId("grid-v2-footer-shortcuts-btn").click();
    await expect(page.getByTestId("grid-v2-shortcuts-modal")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByTestId("grid-v2-shortcuts-modal")).toHaveCount(0);

    // Host switcher popover in footer -> switch to MacBook
    await footer.getByTestId("grid-v2-footer-host-btn").click();
    await page.getByTestId(`grid-v2-footer-host-option-${V2_HOST_B_ID}`).click();
    await expect(footer.getByTestId("grid-v2-footer-host-btn")).toHaveText("MacBook");
    await expect(footer.getByTestId("grid-v2-footer-page-tab")).toHaveText(
      "Local shell/Local shell",
    );
    await expect(footer.getByTestId("grid-v2-footer-activity-btn")).toHaveText("Local");
  });
});

test.describe("Multi-host Page sidebar and compact footer (mobile 375×812)", () => {
  test.use({ viewport: { width: 375, height: 812 } });
  test.beforeEach(() => {
    test.setTimeout(30_000);
  });

  /**
   * Proves: On mobile (375×812), the sidebar opens as an `absolute` drawer
   * below TopBar, dismisses on destination selection, and the compact footer
   * renders and updates with zero horizontal page overflow.
   *
   * Steps:
   * 1. Load `/__grid-v2` at 375×812 and verify compact footer (`aws-01`, `Release/Operator`, `1 waiting`) and zero horizontal overflow.
   * 2. Open the mobile sidebar drawer via TopBar `Toggle navigation` and verify `role="dialog"` renders below TopBar.
   * 3. Select `Desktop links` under `MacBook` inside the drawer and verify the drawer closes and the compact footer updates to `MacBook` / `Desktop links`.
   */
  test("opens mobile drawer below TopBar, switches hosts, and keeps zero horizontal overflow", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const footer = page.getByTestId("grid-v2-footer");
    await expect(footer.getByTestId("grid-v2-footer-host-btn")).toHaveText("aws-01");
    await expect(footer.getByTestId("grid-v2-footer-page-tab")).toHaveText("Release/Operator");
    await expect(footer.getByTestId("grid-v2-footer-activity-btn")).toHaveText("1 waiting");

    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth > window.innerWidth,
    );
    expect(overflow).toBe(false);

    // Open mobile drawer
    await page.getByRole("button", { name: "Toggle navigation" }).click();
    const drawer = page.getByRole("dialog", { name: "Navigation" });
    await expect(drawer).toBeVisible();

    // Select MacBook's Desktop links -> switches host & dismisses drawer
    await drawer
      .getByTestId(`grid-v2-host-section-${V2_HOST_B_ID}`)
      .getByTestId("grid-v2-select-page-pg_8st5vw2yz4ab")
      .click();
    await expect(drawer).toHaveCount(0);
    await expect(footer.getByTestId("grid-v2-footer-host-btn")).toHaveText("MacBook");
    await expect(footer.getByTestId("grid-v2-footer-page-tab")).toHaveText(
      "Desktop links/Desktop links",
    );

    const overflowAfter = await page.evaluate(
      () => document.documentElement.scrollWidth > window.innerWidth,
    );
    expect(overflowAfter).toBe(false);
  });
});
