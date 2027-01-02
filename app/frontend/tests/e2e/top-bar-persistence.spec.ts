import { test, expect, type Page } from "@playwright/test";
import { mockStateSocket } from "./_state-socket-mock";

/**
 * Persistence of the root-mounted TopBar across pure Grid routes (`/`,
 * `/workspace/$workspace`, `/workspace/$workspace/$tab`) and NotFound fallbacks
 * for retired tmux (`/legacy-server`, `/legacy-server/0`) and board
 * (`/board/work`) URLs.
 *
 * Shared setup: `beforeEach` stubs `/api/grid/host`, `/api/grid/workspaces/*`,
 * `/api/servers`, `/ws/grid/terminals`, and `/ws/state` so navigation transitions
 * run deterministically without spawning gmuxd.
 */

const HOST_ID = "host_y8m4k2qx7n3p";
const PAGE_ID = "pg_3mx8k4qp9w2d";
const TAB_ID = "tab_7kf3m9x2qp4d";

async function mockBackend(page: Page): Promise<void> {
  await page.routeWebSocket(/\/ws\/grid\/terminals/, () => {});
  await page.route("**/api/servers", (route) =>
    route.fulfill({ status: 200, contentType: "application/json", body: "[]" }),
  );
  await page.route("**/api/grid/workspace", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        store_state: "ok",
        workspace: {
          schema_version: 3,
          host_id: HOST_ID,
          rev: 1,
          updated_at: "2026-12-29T00:00:00Z",
          name: "Alpha",
          selected_page_id: PAGE_ID,
          page_order: [PAGE_ID],
          pages: {
            [PAGE_ID]: {
              id: PAGE_ID,
              title: "Alpha",
              focused_pane_id: "pane_01",
              focused_tab_id: TAB_ID,
              layout: {
                type: "pane",
                id: "pane_01",
                active_tab_id: TAB_ID,
                tab_ids: [TAB_ID],
              },
              created_at: "2026-12-29T00:00:00Z",
              updated_at: "2026-12-29T00:00:00Z",
            },
          },
          tabs: {
            [TAB_ID]: {
              id: TAB_ID,
              page_id: PAGE_ID,
              kind: "webview",
              title: "Webview",
              webview: { url: "about:blank" },
              created_at: "2026-12-29T00:00:00Z",
              updated_at: "2026-12-29T00:00:00Z",
            },
          },
          plan_bindings: [],
        },
        selection: {
          selected_page_id: PAGE_ID,
          focused_tab_id: TAB_ID,
          visible_tab_ids: [TAB_ID],
        },
        tabs: {
          [TAB_ID]: { id: TAB_ID, kind: "webview", state: "ready" },
        },
        engine: { reachable: false, status: "stopped" },
      }),
    }),
  );
  await mockStateSocket(page, { sessions: "[]" });
}

const brand = (page: Page) => page.getByLabel("Grid home");

test.describe("TopBar persistence across pure Grid routes", () => {
  test.beforeEach(async ({ page }) => {
    await mockBackend(page);
  });

  /**
   * Proves: across home (`/`) → Grid workspace (`/workspace/$host_id`) →
   * home (`/`) navigation, the persistent TopBar remains mounted and its
   * route-derived heading updates cleanly.
   *
   * Steps:
   * 1. Navigate to `/` and assert `grid-v2-shell`, `Host` heading, and `Grid home` link are visible.
   * 2. Navigate to `/workspace/${HOST_ID}` and assert `grid-v2-shell` and `Grid home`
   *    stay visible while the `Host` heading clears.
   * 3. Click `Grid home` and assert URL `/` and `Host` heading return.
   */
  test("the persistent bar stays present and updates across / → /workspace/$slug → /", async ({
    page,
  }) => {
    await page.goto("/");
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: 10_000 });
    await expect(page.getByLabel("Host", { exact: true })).toBeVisible({ timeout: 10_000 });
    await expect(brand(page)).toBeVisible();

    await page.goto(`/workspace/${HOST_ID}`);
    await expect(page).toHaveURL(new RegExp(`/workspace/${HOST_ID}$`));
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: 10_000 });
    await expect(brand(page)).toBeVisible();
    await expect(page.getByLabel("Host", { exact: true })).toHaveCount(0);

    await brand(page).click();
    await expect(page).toHaveURL(/\/$/);
    await expect(page.getByLabel("Host", { exact: true })).toBeVisible();
    await expect(brand(page)).toBeVisible();
  });

  /**
   * Proves: retired legacy tmux URLs (`/legacy-server`, `/legacy-server/0`)
   * and retired board URLs (`/board/work`) render `NotFoundPage` below the
   * persistent TopBar with the `Host` fallback heading and zero redirect loops.
   *
   * Steps:
   * 1. Visit `/legacy-server`, `/legacy-server/0`, and `/board/work`.
   * 2. Assert `Page not found`, `Host` heading, and `Grid home` link render on each.
   */
  test("legacy tmux and board URLs render NotFoundPage below persistent TopBar", async ({
    page,
  }) => {
    for (const legacyPath of ["/legacy-server", "/legacy-server/0", "/board/work"]) {
      await page.goto(legacyPath);
      await expect(page.getByText("Page not found")).toBeVisible({ timeout: 10_000 });
      await expect(page.getByLabel("Host", { exact: true })).toBeVisible();
      await expect(brand(page)).toBeVisible();
    }
  });
});
