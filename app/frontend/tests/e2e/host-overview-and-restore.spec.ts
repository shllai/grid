/**
 * Playwright E2E qualification suite for the ephemeral `<host> · Host`
 * client-local tab, Post-Reboot bulk terminal Restore workflow, sidebar
 * `Restore N` pill, and `/` routing directly into `GridV2ShellEntry`.
 *
 * Shared setup:
 * - Multi-host Restore & Host Overview tests install `installGridV2RouteMock(page)`,
 *   seed lost/exited terminal tabs (resumable agent + fresh shell) via
 *   `server.markTerminalsLost`, stub `/api/hop/repos` + `/api/hop/scan`, and
 *   open `/__grid-v2` (both desktop 1280×800 and mobile 375×812).
 * - Unified `/` home route test navigates to `/` against the isolated e2e rig
 *   and asserts `GridV2ShellEntry` (`grid-v2-shell`) mounts directly with no
 *   separate `HostOverviewPage` route.
 */

import { expect, test, type Page } from "@playwright/test";
import {
  V2_HOST_A_ID,
  V2_HOST_A_ORIGIN,
  installGridV2RouteMock,
} from "./_grid-v2-mock";

async function mockHopForHost(page: Page) {
  await page.route(`${V2_HOST_A_ORIGIN}/api/hop/repos*`, (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      headers: { "Access-Control-Allow-Origin": "*" },
      body: JSON.stringify({
        status: "ready",
        configPath: "/home/dev/.config/hop/hop.yaml",
        repos: [
          {
            name: "grid",
            group: "shllai",
            path: "/home/dev/code/shllai/grid",
            cloned: true,
          },
          {
            name: "planner",
            group: "acme",
            path: "/home/dev/code/acme/planner",
            cloned: false,
          },
        ],
      }),
    }),
  );

  await page.route(`${V2_HOST_A_ORIGIN}/api/hop/scan`, (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      headers: { "Access-Control-Allow-Origin": "*" },
      body: JSON.stringify({
        status: "ready",
        output: "+ would add: acme/rocket",
        repos: [
          {
            name: "grid",
            group: "shllai",
            path: "/home/dev/code/shllai/grid",
            cloned: true,
          },
          {
            name: "planner",
            group: "acme",
            path: "/home/dev/code/acme/planner",
            cloned: false,
          },
        ],
      }),
    }),
  );
}

test.describe("Host Overview client tab & Bulk Restore (desktop 1280×800)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });
  test.beforeEach(() => {
    test.setTimeout(30_000);
  });

  /**
   * Proves: Post-reboot lost terminals surface a compact `Restore N` sidebar
   * pill that opens `<host> · Host` directly to the Post-Reboot Restore card,
   * partial failures report inline per tab without losing successful respawns,
   * retrying clears both the Restore card and the sidebar pill, and Host
   * Health + `hop` Repos render without redundant Pages/Plans grids.
   *
   * Steps:
   * 1. Install `GridV2MockServer` with 2 lost terminals on `aws-01` (one
   *    resumable Claude agent, one fresh shell with an injected first-attempt
   *    error) and mock `/api/hop/repos` + `/api/hop/scan`.
   * 2. Open `/__grid-v2` and assert `grid-v2-host-restore-pill-host_y8m4k2qx7n3p`
   *    reads `Restore 2`.
   * 3. Click `Restore 2` → assert `aws-01 · Host` opens with `host-restore-card`,
   *    grouped Page rows, `Resume claude` and `Fresh shell` badges, and the
   *    agent-resume toggle checked by default, with no Pages/Plans grids.
   * 4. Click `Respawn Selected` → assert partial failure shows inline on
   *    `tab_9fx2r6m3vw7b` while `tab_7kf3m9x2qp4d` succeeds and the sidebar
   *    pill decrements to `Restore 1`.
   * 5. Clear the injected error, click `Respawn Selected` again → assert
   *    `host-restore-card` and `Restore` sidebar pill both clear.
   * 6. Verify Host Health (`system-card-gmux`) and `hop` Repos (`Filter repos…`
   *    + `Preview (-p)` scan + `+ New Page` launch) work inside the live shell.
   */
  test("surfaces Restore N pill, handles partial failure and full bulk respawn, and clears pill", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await mockHopForHost(page);

    server.markTerminalsLost(V2_HOST_A_ID, [
      {
        tabId: "tab_7kf3m9x2qp4d",
        state: "restorable",
        lastCwd: "/home/dev/code/shllai/grid",
        resumableAgent: {
          agent: "claude",
          session_id: "sess_e2e_1",
          session_ref: "claude:sess_e2e_1",
        },
      },
      {
        tabId: "tab_9fx2r6m3vw7b",
        state: "exited",
        lastCwd: "/home/dev/scratch",
      },
    ]);
    server.setRespawnTabError(
      V2_HOST_A_ID,
      "tab_9fx2r6m3vw7b",
      "gmuxd spawn error: permission denied",
    );

    await page.goto("/__grid-v2");
    const shell = page.getByTestId("grid-v2-shell");
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID, {
      timeout: 15_000,
    });

    // Sidebar Restore 2 pill appears on aws-01
    const restorePill = page.getByTestId(
      `grid-v2-host-restore-pill-${V2_HOST_A_ID}`,
    );
    await expect(restorePill).toHaveText("Restore 2");

    // Clicking Restore 2 opens aws-01 · Host directly to the Post-Reboot Restore card
    await restorePill.click();
    await expect(page.getByTestId("grid-v2-client-view-host-overview")).toBeVisible();
    await expect(
      page.getByTestId(`grid-v2-client-pill-client:host-overview:${V2_HOST_A_ID}`),
    ).toContainText("aws-01 · Host");

    const restoreCard = page.getByTestId("host-restore-card");
    await expect(restoreCard).toBeVisible();
    await expect(
      page.getByTestId("host-restore-badge-tab_7kf3m9x2qp4d"),
    ).toHaveText("Resume claude");
    await expect(
      page.getByTestId("host-restore-badge-tab_9fx2r6m3vw7b"),
    ).toHaveText("Fresh shell");
    await expect(page.getByTestId("host-restore-resume-toggle")).toBeChecked();

    // Redundant Pages and Plans grids are dropped
    await expect(page.getByTestId("host-plans-section")).toHaveCount(0);
    await expect(page.locator("[data-testid^='grid-page-card-']")).toHaveCount(0);

    // Partial failure on first bulk respawn: tab_7kf3m9x2qp4d succeeds, tab_9fx2r6m3vw7b reports inline
    await page.getByTestId("host-restore-respawn-btn").click();
    await expect(
      page.getByTestId("host-restore-error-tab_9fx2r6m3vw7b"),
    ).toContainText("gmuxd spawn error: permission denied");
    await expect(
      page.getByTestId("host-restore-tab-row-tab_7kf3m9x2qp4d"),
    ).toHaveCount(0);
    await expect(restorePill).toHaveText("Restore 1");

    // Clear injected error & retry remaining tab -> Restore card & sidebar pill clear
    server.setRespawnTabError(V2_HOST_A_ID, "tab_9fx2r6m3vw7b", null);
    await page.getByTestId("host-restore-respawn-btn").click();
    await expect(restoreCard).toHaveCount(0);
    await expect(restorePill).toHaveCount(0);

    // Host Health & hop Repos work cleanly inside the same tab
    await expect(page.getByTestId("host-overview-health-section")).toBeVisible();
    await expect(page.getByTestId("system-card-gmux")).toContainText("gmuxd");

    await expect(page.getByTestId("host-hop-repo-grid")).toBeVisible();
    await page.getByTestId("host-hop-filter").fill("plan");
    await expect(page.getByTestId("host-hop-repo-grid")).toHaveCount(0);
    await expect(page.getByTestId("host-hop-repo-planner")).toBeVisible();
    await page.getByTestId("host-hop-filter").fill("");

    await page.getByTestId("host-hop-scan-toggle").click();
    await page.getByRole("button", { name: "Preview (-p)" }).click();
    await expect(page.getByTestId("host-hop-scan-bar")).toContainText(
      "+ would add: acme/rocket",
    );

    // + New Page in cloned repo creates a new Page without leaving the workspace shell
    await page.getByTestId("host-hop-launch-grid").click();
    await expect(page.getByTestId("grid-v2-client-view-host-overview")).toHaveCount(
      0,
    );
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible();
  });

  /**
   * Proves: `/` routes directly into `GridV2ShellEntry` (`grid-v2-shell`)
   * without rendering the retired `HostOverviewPage`, and the sidebar host
   * info button opens `<host> · Host` inside the live shell while staying on `/`.
   *
   * Steps:
   * 1. Navigate to `/` against the isolated e2e rig.
   * 2. Assert `grid-v2-shell` and `grid-sidebar` mount directly on `/` with no
   *    `host-plans-section` or `grid-page-card-*` grids.
   * 3. Click the host info button on the connected host row and verify the
   *    ephemeral `<host> · Host` client tab opens in-stage while URL stays `/`.
   */
  test("routes / directly into unified GridV2ShellEntry and opens Host Overview tab in-place", async ({
    page,
  }) => {
    await page.goto("/");

    await expect(page.getByTestId("grid-v2-shell")).toBeVisible({
      timeout: 15_000,
    });
    await expect(page.getByTestId("grid-sidebar")).toBeVisible();
    await expect(page.getByTestId("host-plans-section")).toHaveCount(0);

    const hostInfoBtn = page
      .locator("[data-testid^='grid-v2-host-info-btn-']")
      .first();
    await expect(hostInfoBtn).toBeVisible({ timeout: 10_000 });
    await hostInfoBtn.click();

    await expect(
      page.getByTestId("grid-v2-client-view-host-overview"),
    ).toBeVisible();
    await expect(page.getByTestId("host-overview-health-section")).toBeVisible();
    await expect(page.getByTestId("host-overview-services-section")).toBeVisible();
    expect(new URL(page.url()).pathname).toBe("/");
  });
});

test.describe("Host Overview client tab & Bulk Restore (mobile 375×812)", () => {
  test.use({ viewport: { width: 375, height: 812 } });
  test.beforeEach(() => {
    test.setTimeout(30_000);
  });

  /**
   * Proves: On mobile (375×812), the sidebar drawer exposes the `Restore N`
   * pill, tapping it opens `<host> · Host` directly to the Post-Reboot Restore
   * card with zero horizontal overflow (`scrollWidth <= 375`), and bulk
   * respawn clears the pill cleanly.
   *
   * Steps:
   * 1. Install `GridV2MockServer` with 1 lost resumable terminal on `aws-01`
   *    and load `/__grid-v2` at 375×812.
   * 2. Open the mobile sidebar drawer, verify `Restore 1` pill is visible, and
   *    tap it to open `<host> · Host`.
   * 3. Assert `host-restore-card` is visible and `documentElement.scrollWidth <= window.innerWidth`.
   * 4. Tap `Respawn Selected` and verify the Restore card clears cleanly.
   */
  test("opens Host Overview Restore card from mobile sidebar drawer with zero overflow and clears on respawn", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await mockHopForHost(page);

    server.markTerminalsLost(V2_HOST_A_ID, [
      {
        tabId: "tab_7kf3m9x2qp4d",
        state: "restorable",
        lastCwd: "/home/dev/code/shllai/grid",
        resumableAgent: {
          agent: "claude",
          session_id: "sess_mobile_1",
          session_ref: "claude:sess_mobile_1",
        },
      },
    ]);

    await page.goto("/__grid-v2");
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-host-id",
      V2_HOST_A_ID,
      { timeout: 15_000 },
    );

    await page.getByLabel("Toggle navigation").click();
    const restorePill = page.getByTestId(
      `grid-v2-host-restore-pill-${V2_HOST_A_ID}`,
    );
    await expect(restorePill).toHaveText("Restore 1");
    await restorePill.click();

    await expect(page.getByTestId("host-restore-card")).toBeVisible();
    const noOverflow = await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    );
    expect(noOverflow).toBe(true);

    await page.getByTestId("host-restore-respawn-btn").click();
    await expect(page.getByTestId("host-restore-card")).toHaveCount(0);
  });
});
