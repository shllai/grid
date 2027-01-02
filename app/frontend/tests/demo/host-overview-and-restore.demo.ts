/**
 * Demo: Ephemeral `<host> · Host` client-local tab, Post-Reboot Bulk Restore,
 * sidebar `Restore N` pill, and unified `/` shell route
 * (`just demo host-overview-and-restore`).
 *
 * Covers both desktop (1280×800) and mobile (375×812) viewports:
 * - `/` routes directly into `GridV2ShellEntry` (no separate HostOverviewPage)
 * - Post-reboot lost terminals surface `Restore 2` pill in `GridV2Sidebar`
 * - Clicking `Restore 2` opens `<host> · Host` directly to the Post-Reboot
 *   Restore card (grouped by Page, `Resume claude` + `Fresh shell` badges,
 *   agent-resume toggle)
 * - Bulk respawn with partial failure inline reporting -> retry -> pill clears
 * - Host Health + `hop` Repos (filter, Scan preview, `+ New Page` launch)
 */

import {
  V2_HOST_A_ID,
  V2_HOST_A_ORIGIN,
  installGridV2RouteMock,
} from "../e2e/_grid-v2-mock";
import { beat, expect, test } from "./_demo";

test("ephemeral Host Overview client tab, Post-Reboot bulk Restore, and unified / shell", async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === "mobile";

  // 1. Unified `/` route mounts GridV2ShellEntry directly (no separate HostOverviewPage)
  await page.goto("/");
  await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: 15_000 });
  await beat(page, 500);

  // 2. Post-reboot multi-host Restore workflow on /__grid-v2
  const server = await installGridV2RouteMock(page);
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

  server.markTerminalsLost(V2_HOST_A_ID, [
    {
      tabId: "tab_7kf3m9x2qp4d",
      state: "restorable",
      lastCwd: "/home/dev/code/shllai/grid",
      resumableAgent: {
        agent: "claude",
        session_id: "sess_demo_1",
        session_ref: "claude:sess_demo_1",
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
    "gmuxd spawn error: cwd temporarily busy",
  );

  await page.goto("/__grid-v2");
  await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
    "data-host-id",
    V2_HOST_A_ID,
    { timeout: 15_000 },
  );
  await beat(page, 400);

  if (isMobile) {
    await page.getByLabel("Toggle navigation").click();
    await beat(page, 400);
  }

  // Click Restore 2 pill in GridV2Sidebar -> opens aws-01 · Host directly to Restore card
  const restorePill = page.getByTestId(
    `grid-v2-host-restore-pill-${V2_HOST_A_ID}`,
  );
  await expect(restorePill).toHaveText("Restore 2");
  await beat(page, 400);
  await restorePill.click();

  await expect(page.getByTestId("host-restore-card")).toBeVisible();
  await beat(page, 600);

  // First respawn: partial failure inline on tab_9fx2r6m3vw7b while tab_7kf3m9x2qp4d succeeds
  await page.getByTestId("host-restore-respawn-btn").click();
  await expect(
    page.getByTestId("host-restore-error-tab_9fx2r6m3vw7b"),
  ).toBeVisible();
  await beat(page, 700);

  // Retry remaining tab -> Restore card & Restore pill clear
  server.setRespawnTabError(V2_HOST_A_ID, "tab_9fx2r6m3vw7b", null);
  await page.getByTestId("host-restore-respawn-btn").click();
  await expect(page.getByTestId("host-restore-card")).toHaveCount(0);
  await beat(page, 500);

  if (!isMobile) {
    // Showcase hop repo filter + preview scan inside <host> · Host
    await expect(page.getByTestId("host-hop-repo-grid")).toBeVisible();
    await page.getByTestId("host-hop-filter").fill("grid");
    await beat(page, 400);
    await page.getByTestId("host-hop-filter").fill("");
    await page.getByTestId("host-hop-scan-toggle").click();
    await page.getByRole("button", { name: "Preview (-p)" }).click();
    await expect(page.getByTestId("host-hop-scan-bar")).toContainText(
      "+ would add: acme/rocket",
    );
    await beat(page, 600);

    // Launch + New Page in repo without leaving the workspace shell
    await page.getByTestId("host-hop-launch-grid").click();
    await expect(
      page.getByTestId("grid-v2-client-view-host-overview"),
    ).toHaveCount(0);
    await beat(page, 500);
  }
});
