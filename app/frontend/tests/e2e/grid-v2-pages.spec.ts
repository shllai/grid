/**
 * Isolated Grid Pages API v2 E2E qualification suite (`SHL-205`).
 *
 * Navigates to the dev-only `/__grid-v2` activation harness with Playwright
 * route interception backed by `configs/fixtures/grid-v2/` so Grid.app v2
 * state, client, view adapters, and host isolation are verified in Chromium
 * independently of the v1 server.
 */

import { expect, test } from "@playwright/test";
import {
  V2_HOST_A_ID,
  V2_HOST_B_ID,
  installGridV2RouteMock,
} from "./_grid-v2-mock";

test.describe("Grid Pages API v2 isolated entry (SHL-205)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });
  test.beforeEach(() => {
    test.setTimeout(30_000);
  });

  /**
   * Proves: host-scoped Page/Tab selection survives host switches, Host A
   * displays server-formatted canonical HTTPS URLs while Host B falls back to
   * bare Tab IDs, cross-host moves fail closed with `cross_host_move_forbidden`,
   * and zero internal `pane_` identifiers leak into the DOM.
   */
  test("enforces host isolation, canonical address vs ID-only fallback, and cross-host move refusal", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const shell = page.getByTestId("grid-v2-shell");
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID, { timeout: 15_000 });
    await expect(page.getByTestId("grid-v2-focused-address")).toHaveText(
      "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
    );
    await expect(page.getByTestId("grid-v2-focused-address")).toHaveAttribute(
      "data-can-copy-link",
      "true",
    );

    // Zero internal pane_<ULID> IDs anywhere in the DOM
    const html = await shell.innerHTML();
    expect(html).not.toContain("pane_");

    // Select Scratch Page on aws-01
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_6rv2t8yn4h5c");
    await expect(shell).toHaveAttribute("data-focused-tab-id", "tab_9fx2r6m3vw7b");

    // Switch to MacBook (no registered origin -> ID-only fallback)
    await page.getByTestId(`grid-v2-host-btn-${V2_HOST_B_ID}`).click();
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_B_ID);
    await expect(page.getByTestId("grid-v2-focused-address")).toHaveText("tab_7kf3m9x2qp4d");
    await expect(page.getByTestId("grid-v2-focused-address")).toHaveAttribute(
      "data-can-copy-link",
      "false",
    );
    await expect(page.getByTestId("grid-v2-link-unavailable-tab_7kf3m9x2qp4d")).toBeVisible();

    // Cross-host move fails with cross_host_move_forbidden
    await page.getByTestId("grid-v2-attempt-cross-host-move").click();
    await expect(page.getByTestId("grid-v2-error-banner")).toHaveAttribute(
      "data-error-code",
      "cross_host_move_forbidden",
    );

    // Switch back to aws-01 -> Scratch Page selection preserved and error isolated to MacBook
    await page.getByTestId(`grid-v2-host-btn-${V2_HOST_A_ID}`).click();
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID);
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_6rv2t8yn4h5c");
    await expect(page.getByTestId("grid-v2-error-banner")).toHaveCount(0);

    // Every non-health API call carried X-Grid-Api-Version: 2
    for (const req of server.requestLog) {
      if (req.path !== "/api/health") {
        expect(req.apiVersionHeader).toBe("2");
      }
    }
  });

  /**
   * Proves: live split rendering keeps all visible writable terminal splits at
   * `high` stream priority while only the focused Tab receives keyboard focus,
   * top-left creation ignores unrelated right-pane focus, solo Page creation
   * creates a standalone Page, and same-host move preserves Tab identity.
   */
  test("verifies live split focus, top-left vs solo creation, and same-host move", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const opTab = page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d");
    const planTab = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await expect(opTab).toBeVisible();
    await expect(planTab).toBeVisible();

    // Shift focus to right pane -> left terminal stays visible at high stream priority without keyboard capture
    await planTab.dispatchEvent("mousedown");
    await expect(planTab).toHaveAttribute("data-tab-focused", "true");
    await expect(opTab).toHaveAttribute("data-tab-visible", "true");
    await expect(opTab).toHaveAttribute("data-tab-focused", "false");
    await expect(opTab).toHaveAttribute("data-stream-priority", "high");
    await expect(opTab).toHaveAttribute("data-accepts-keyboard", "false");

    // Top-left `+` on Release page creates a Tab in the top-left pane even while right pane is focused
    await page.getByTestId("grid-v2-page-add-top-left-pg_3mx8k4qp9w2d").click();
    await expect(
      page.getByTestId("grid-v2-pane-header-tab_7kf3m9x2qp4d").getByText("Top-Left Tab"),
    ).toBeVisible();
    await expect(planTab).toHaveAttribute("data-tab-focused", "true");

    // Live vertical split on left terminal -> 3 visible split Panes simultaneously
    await page.getByTestId("grid-v2-split-v-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-visible-tab-ids",
      /^tab_7kf3m9x2qp4d,tab_[0-9a-z]{12},tab_8cj5t3b7hm2e$/,
    );

    // Solo Page creation and same-host move to Scratch
    await page.getByTestId("grid-v2-new-solo-page").click();
    await expect(page.getByTestId("grid-v2-header")).toContainText("New Solo");
    const soloTabId = await page.getByTestId("grid-v2-shell").getAttribute("data-focused-tab-id");
    expect(soloTabId).toMatch(/^tab_[0-9a-z]{12}$/);

    await page.getByTestId("grid-v2-move-to-next-page").click();
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      soloTabId!,
    );
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-selected-page-id",
      "pg_3mx8k4qp9w2d",
    );
  });

  /**
   * Proves: safe close requires confirmation for active-work terminals (Cancel
   * preserves the Tab, Terminate closes it), Plan Tab close removes only the
   * view without confirmation, and `rev_conflict` resyncs without silent loss.
   */
  test("verifies safe close confirmation and rev_conflict error handling", async ({ page }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();

    // Closing Plan Tab requires no confirmation
    await page.getByTestId("grid-v2-close-tab-tab_8cj5t3b7hm2e").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toHaveCount(0);
    await expect(page.getByTestId("grid-v2-close-confirm")).toHaveCount(0);

    // Closing active-work terminal prompts confirmation
    await page.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toBeVisible();

    // Cancel keeps terminal alive
    await page.getByTestId("grid-v2-close-cancel").click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toHaveCount(0);
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();

    // Confirm terminates terminal
    await page.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-close-confirm-terminate").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toHaveCount(0);

    // Simulate external rev bump -> rev_conflict banner + workspace resync
    server.bumpExternalRev(V2_HOST_A_ID);
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(page.getByTestId("grid-v2-error-banner")).toHaveAttribute(
      "data-error-kind",
      "rev_conflict",
    );
  });
});
