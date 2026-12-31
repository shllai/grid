import { test, expect, type APIRequestContext } from "@playwright/test";
import { mkdirSync, rmSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { READY_TIMEOUT } from "./_ready";

/**
 * Grid Pages v2 behavioral contract for creating a Page at a folder from `/`:
 * the "New workspace" dialog's optional folder field spawns the Page's initial
 * terminal Tab with `terminal.spawn.cwd`, and navigates directly to
 * `/workspace/$host_id/$tab_id`.
 */

const FOLDER_BASENAME = `qm52-grid-${process.pid}`;
const FOLDER_GROUP = `qm52_grid_${process.pid}`;
const FOLDER_ABS = join(homedir(), ".cache", "rk-e2e-qm52", FOLDER_BASENAME);
const FOLDER_TILDE = `~/.cache/rk-e2e-qm52/${FOLDER_BASENAME}`;
const WS_AT_FOLDER = `qmf_${process.pid}_${Date.now().toString().slice(-4)}`;
const WS_BLANK = `qmb_${process.pid}_${Date.now().toString().slice(-4)}`;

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

  test("creates a Grid Page rooted at the chosen folder", async ({ page, request }) => {
    test.setTimeout(45_000);
    await page.setViewportSize({ width: 1024, height: 768 });
    await page.goto("/");

    await page.getByRole("button", { name: "+ New Page" }).click();
    const nameInput = page.getByRole("textbox", { name: "Workspace name" });
    const folderInput = page.getByRole("combobox", { name: "Workspace folder" });
    await expect(nameInput).toBeVisible({ timeout: READY_TIMEOUT });

    await folderInput.fill(FOLDER_TILDE);
    await expect(nameInput).toHaveValue(FOLDER_GROUP);
    await nameInput.fill(WS_AT_FOLDER);
    await page.getByRole("button", { name: "Create", exact: true }).click();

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
    const pg = Object.values(wsBody.workspace.pages).find((p) => p.title === WS_AT_FOLDER);
    expect(pg).toBeTruthy();
    const tab = Object.values(wsBody.workspace.tabs).find((t) => t.page_id === pg!.id);
    expect(tab?.terminal?.spawn?.cwd).toBe(FOLDER_TILDE);
  });

  test("blank folder creates Page and duplicate title is blocked", async ({ page }) => {
    test.setTimeout(45_000);
    await page.setViewportSize({ width: 1024, height: 768 });
    await page.goto("/");

    await page.getByRole("button", { name: "+ New Page" }).click();
    const nameInput = page.getByRole("textbox", { name: "Workspace name" });
    await expect(nameInput).toBeVisible({ timeout: READY_TIMEOUT });
    await nameInput.fill(WS_BLANK);
    await page.getByRole("button", { name: "Create", exact: true }).click();

    await expect(page).toHaveURL(/\/workspace\/host_[0-9a-z]{12}\/tab_[0-9a-z]{12}$/, {
      timeout: READY_TIMEOUT,
    });

    await page.goto("/");
    await page.getByRole("button", { name: "+ New Page" }).click();
    await page.getByRole("textbox", { name: "Workspace name" }).fill(WS_BLANK);
    await expect(page.getByText(`A workspace named ${WS_BLANK} already exists`)).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    await expect(page.getByRole("button", { name: "Create", exact: true })).toBeDisabled();
  });
});
