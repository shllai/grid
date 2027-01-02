import { test, expect } from "@playwright/test";

/**
 * The unified Grid shell home (`/`) and ephemeral `<host> · Host` client-local
 * tab: `/` routes directly into `GridV2ShellEntry`, and opening Host Overview
 * from the sidebar renders live host-global metrics from `useHostMetrics()`
 * alongside `gmuxd`-primary health and optional `tmux` status inside the live
 * workspace shell.
 *
 * Shared setup: none — relies on the isolated e2e dev rig.
 */
test.describe("HOST HEALTH inside ephemeral Host Overview tab", () => {
  /**
   * Proves: `/` mounts the unified `GridV2ShellEntry` shell (`grid-v2-shell`),
   * and clicking `Host overview` in the sidebar opens the ephemeral `<host> · Host`
   * client-local tab containing the `Host health` region with `gmuxd` primary
   * status, `tmux (optional)` row, and live `cpu`/`mem` host metrics (with no
   * redundant Pages or Plans grids).
   *
   * Steps:
   * 1. Navigate to `/` and verify `grid-v2-shell` mounts directly on `/`.
   * 2. Click `grid-v2-nav-host-overview` in the sidebar to open `<host> · Host`.
   * 3. Assert `grid-v2-client-view-host-overview` and the `Host health` region
   *    (`Host Health` heading, `system-card-gmux`, `system-card-tmux`) are visible.
   * 4. Wait for live `cpu` and `mem` metric labels to arrive from the metrics stream.
   * 5. Assert redundant `host-plans-section` and `grid-page-card-*` grids are absent.
   */
  test("routes / into GridV2ShellEntry and renders live host metrics and gmuxd-primary health in the Host Overview client tab", async ({ page }) => {
    await page.goto("/");

    await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: 10_000 });
    await page.getByTestId("grid-v2-nav-host-overview").click();

    await expect(page.getByTestId("grid-v2-client-view-host-overview")).toBeVisible();
    const zone = page.getByRole("region", { name: "Host health" });
    await expect(zone).toBeVisible();
    await expect(zone.getByRole("heading", { name: "Host Health" })).toBeVisible();
    await expect(zone.getByTestId("system-card-gmux")).toContainText("gmuxd");
    await expect(zone.getByTestId("system-card-tmux")).toContainText("tmux (optional)");

    await expect(zone.getByText("cpu")).toBeVisible({ timeout: 10_000 });
    await expect(zone.getByText("mem")).toBeVisible();

    await expect(page.getByTestId("host-plans-section")).toHaveCount(0);
    await expect(page.locator("[data-testid^='grid-page-card-']")).toHaveCount(0);
  });
});
