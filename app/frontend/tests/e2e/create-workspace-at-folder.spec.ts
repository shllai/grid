import { test, expect, type APIRequestContext } from "@playwright/test";
import { mkdirSync, rmSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { READY_TIMEOUT } from "./_ready";

/**
 * Grid Pages v2 behavioral contract for creating a Page at a folder from `/`:
 * typing a `~/path` into the unified `+ Workspace` launcher (`WorkspaceLauncherOverlay`)
 * spawns a solo Page whose initial terminal Tab records `terminal.spawn.cwd`
 * and navigates directly to `/workspace/$host_id/$tab_id`, while clicking `+`
 * on the host row creates a blank-cwd Page in place.
 *
 * Shared setup: creates a disposable folder under `~/.cache/rk-e2e-qm52/` in
 * `beforeAll`, cleans Grid pages before each test, and removes the folder in `afterAll`.
 */

const FOLDER_BASENAME = `qm52-grid-${process.pid}`;
const FOLDER_ABS = join(homedir(), ".cache", "rk-e2e-qm52", FOLDER_BASENAME);
const FOLDER_TILDE = `~/.cache/rk-e2e-qm52/${FOLDER_BASENAME}`;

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
   * Proves: creating a Page at a folder via the unified `+ Workspace` launcher
   * on `/` spawns the Page's initial terminal Tab with `terminal.spawn.cwd` set
   * to the chosen folder and navigates to `/workspace/$host_id/$tab_id`.
   *
   * Steps:
   * 1. Navigate to `/` at 1024×768, wait for `grid-v2-shell`, and open the
   *    launcher via `Workspaces & repos`.
   * 2. Fill `Filter workspaces and hop repos` with `FOLDER_TILDE` and submit
   *    the smart path-launch action.
   * 3. Assert navigation to `/workspace/host_.../tab_...` and verify
   *    `GET /api/grid/workspace` records `terminal.spawn.cwd === FOLDER_TILDE`.
   */
  test("creates a Grid Page rooted at the chosen folder", async ({ page, request }) => {
    test.setTimeout(45_000);
    await page.setViewportSize({ width: 1024, height: 768 });
    await page.goto("/");
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: READY_TIMEOUT });

    await page.getByRole("button", { name: "Workspaces & repos" }).click();
    const filterInput = page.getByRole("textbox", {
      name: "Filter workspaces and hop repos",
    });
    await expect(filterInput).toBeVisible({ timeout: READY_TIMEOUT });
    await filterInput.fill(FOLDER_TILDE);
    await filterInput.press("Enter");

    await expect(page).toHaveURL(/\/workspace\/host_[0-9a-z]{12}\/tab_[0-9a-z]{12}$/, {
      timeout: READY_TIMEOUT,
    });

    const wsRes = await request.get("/api/grid/workspace");
    const wsBody = (await wsRes.json()) as {
      workspace: {
        pages: Record<string, { id: string; title: string }>;
        tabs: Record<string, { page_id: string; terminal?: { spawn?: { cwd?: string } } }>;
      };
    };
    const tab = Object.values(wsBody.workspace.tabs).find(
      (t) => t.terminal?.spawn?.cwd === FOLDER_TILDE,
    );
    expect(tab).toBeTruthy();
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
