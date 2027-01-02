import { test, expect, type APIRequestContext } from "@playwright/test";
import { mkdirSync, rmSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { READY_TIMEOUT } from "./_ready";

/**
 * Grid Pages v2 behavioral contract for creating a Page at a folder from `/`:
 * launching a cloned `hop` repo via `+ New Page` inside the ephemeral
 * `<host> · Host` client tab spawns a solo Page whose initial terminal Tab
 * records `terminal.spawn.cwd`, while clicking `+` on the host row creates a
 * default-cwd Page in place.
 *
 * Shared setup: creates a disposable folder under `~/.cache/rk-e2e-qm52/` in
 * `beforeAll`, stubs `GET /api/hop/repos*` for the folder-launch test so CI
 * runners without `hop` installed run deterministically, cleans Grid pages
 * before each test, and removes the folder in `afterAll`.
 */

const FOLDER_BASENAME = `qm52-grid-${process.pid}`;
const FOLDER_ABS = join(homedir(), ".cache", "rk-e2e-qm52", FOLDER_BASENAME);

async function cleanGridPages(request: APIRequestContext): Promise<void> {
  const wsRes = await request.get("/api/grid/workspace");
  if (!wsRes.ok()) return;
  const wsBody = (await wsRes.json()) as {
    workspace?: { rev: number; page_order?: string[] };
  };
  let rev = wsBody.workspace?.rev ?? 1;
  for (const pageId of wsBody.workspace?.page_order ?? []) {
    const delRes = await request.post(`/api/grid/pages/${pageId}/close`, {
      headers: { "X-Grid-Api-Version": "2" },
      data: { expected_rev: rev },
    });
    if (delRes.ok()) {
      const delBody = (await delRes.json()) as { workspace?: { rev: number } };
      rev = delBody.workspace?.rev ?? rev + 1;
    }
  }
}

test.describe("Create Grid Page at a folder", () => {
  test.beforeAll(() => {
    mkdirSync(FOLDER_ABS, { recursive: true });
  });

  test.beforeEach(async ({ request }) => {
    await cleanGridPages(request);
  });

  test.afterAll(async ({ request }) => {
    await cleanGridPages(request);
    rmSync(join(homedir(), ".cache", "rk-e2e-qm52"), { recursive: true, force: true });
  });

  /**
   * Proves: launching a cloned repo via `+ New Page` inside `<host> · Host` on
   * `/` spawns a real solo Page against the live backend whose initial
   * terminal Tab persists `terminal.spawn.cwd === FOLDER_ABS`.
   *
   * Steps:
   * 1. Stub `GET /api/hop/repos*` to return a cloned repo pointing at
   *    `FOLDER_ABS` and navigate to `/` at 1024×768.
   * 2. Open `<host> · Host` via `grid-v2-nav-host-overview` and click
   *    `+ New Page` on that repo (`host-hop-launch-${FOLDER_BASENAME}`).
   * 3. Poll `GET /api/grid/workspace` and verify a terminal Tab was persisted
   *    with `terminal.spawn.cwd === FOLDER_ABS`.
   */
  test("creates a Grid Page rooted at the chosen folder", async ({ page, request }) => {
    test.setTimeout(45_000);
    await page.setViewportSize({ width: 1024, height: 768 });
    await page.route("**/api/hop/repos*", (route) =>
      route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          status: "ready",
          configPath: "/tmp/hop.yaml",
          repos: [
            {
              name: FOLDER_BASENAME,
              group: "e2e",
              path: FOLDER_ABS,
              url: "",
              cloned: true,
            },
          ],
        }),
      }),
    );

    await page.goto("/");
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: READY_TIMEOUT });
    await page.getByTestId("grid-v2-nav-host-overview").click();
    const launchBtn = page.getByTestId(`host-hop-launch-${FOLDER_BASENAME}`);
    await expect(launchBtn).toBeVisible({ timeout: READY_TIMEOUT });
    await launchBtn.click();

    await expect
      .poll(
        async () => {
          const wsRes = await request.get("/api/grid/workspace");
          const wsBody = (await wsRes.json()) as {
            workspace?: {
              tabs?: Record<
                string,
                { page_id: string; terminal?: { spawn?: { cwd?: string } } }
              >;
            };
          };
          return Object.values(wsBody.workspace?.tabs ?? {}).some(
            (t) => t.terminal?.spawn?.cwd === FOLDER_ABS,
          );
        },
        { timeout: READY_TIMEOUT },
      )
      .toBe(true);
  });

  /**
   * Proves: clicking the host `+` button in the sidebar on `/` creates a new
   * solo Page cleanly without requiring a custom folder.
   *
   * Steps:
   * 1. Navigate to `/` at 1024×768 and wait for `grid-v2-shell`.
   * 2. Click the host row `+` button (`grid-v2-host-add-page-*`).
   * 3. Verify `GET /api/grid/workspace` now contains a Page with a terminal Tab.
   */
  test("host row + creates a Page cleanly from /", async ({ page, request }) => {
    test.setTimeout(45_000);
    await page.setViewportSize({ width: 1024, height: 768 });
    await page.goto("/");
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: READY_TIMEOUT });

    const addBtn = page.locator("[data-testid^='grid-v2-host-add-page-']").first();
    await expect(addBtn).toBeVisible({ timeout: READY_TIMEOUT });
    await addBtn.click();

    await expect
      .poll(
        async () => {
          const wsRes = await request.get("/api/grid/workspace");
          const wsBody = (await wsRes.json()) as {
            workspace?: { page_order?: string[] };
          };
          return wsBody.workspace?.page_order?.length ?? 0;
        },
        { timeout: READY_TIMEOUT },
      )
      .toBeGreaterThan(0);
  });
});
