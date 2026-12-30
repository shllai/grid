/**
 * Demo: Electron Desktop Shell 1:1 terminal rendering, live split terminal
 * resize, 160–480px resizable sidebar persisted through `<userData>/prefs.json`,
 * and fixed VS Code/Webview tiles (`just demo grid-ui-craft`).
 *
 * Shared setup:
 * - Cleans all Grid workspaces before and after the run on the isolated rig.
 */
import type { Page } from "@playwright/test";
import { hostOrigins } from "../e2e/_shell";
import { READY_TIMEOUT, beat, expect, openPalette, pace, test } from "./_demo";

async function cleanGridWorkspaces(page: Page): Promise<void> {
  const origin = hostOrigins().a;
  const hostRes = await page.request.get(`${origin}/api/grid/host`);
  if (!hostRes.ok()) return;
  const hostBody = (await hostRes.json()) as {
    host?: { rev: number; workspace_order?: string[] };
  };
  let rev = hostBody.host?.rev ?? 0;
  for (const wsId of hostBody.host?.workspace_order ?? []) {
    const del = await page.request.post(`${origin}/api/grid/workspaces/${wsId}/delete`, {
      data: { expected_rev: rev, force: true },
    });
    if (del.ok()) {
      const b = (await del.json()) as { host?: { rev: number } };
      rev = b.host?.rev ?? rev + 1;
    }
  }
}

test.describe("grid-ui-craft shell demo", () => {
  test("1:1 terminal rendering, split high priority resize, 480px sidebar persistence, and tile fixes in shell", async ({
    hostPage,
  }) => {
    await cleanGridWorkspaces(hostPage);
    try {
      const origin = hostOrigins().a;
      const hostRes = await hostPage.request.get(`${origin}/api/grid/host`);
      const hostBody = (await hostRes.json()) as { host: { rev: number } };
      const wsRes = await hostPage.request.post(`${origin}/api/grid/workspaces`, {
        data: {
          expected_rev: hostBody.host.rev,
          slug: "shell-craft",
          name: "Shell Craft",
          default_cwd: "/tmp",
          ephemeral: true,
        },
      });
      const ws = (
        (await wsRes.json()) as { workspace: { id: string; rev: number; slug: string } }
      ).workspace;

      const t1Res = await hostPage.request.post(`${origin}/api/grid/workspaces/${ws.id}/tabs`, {
        data: {
          expected_rev: ws.rev,
          title: "SplitShell",
          surface: { kind: "terminal", title: "Left", terminal: { cwd: "/tmp" } },
        },
      });
      const t1 = (await t1Res.json()) as {
        workspace: { rev: number };
        tab: { id: string; focused_stack_id: string; layout: { active_surface_id: string } };
      };
      const leftId = t1.tab.layout.active_surface_id;
      const stk1 = t1.tab.focused_stack_id;

      const rightAddRes = await hostPage.request.post(
        `${origin}/api/grid/workspaces/${ws.id}/surfaces/add`,
        {
          data: {
            expected_rev: t1.workspace.rev,
            tab_id: t1.tab.id,
            target_stack_id: stk1,
            split_dir: "h",
            split_after: true,
            surface: { kind: "terminal", title: "Right", terminal: { cwd: "/tmp" } },
          },
        },
      );
      const rightAdd = (await rightAddRes.json()) as {
        workspace: { rev: number };
        surface: { id: string };
      };
      const rightId = rightAdd.surface.id;

      const t2Res = await hostPage.request.post(`${origin}/api/grid/workspaces/${ws.id}/tabs`, {
        data: {
          expected_rev: rightAdd.workspace.rev,
          title: "TileShell",
          surface: { kind: "vscode", title: "Code", vscode: { folder: "/tmp" } },
        },
      });
      const t2 = (await t2Res.json()) as {
        workspace: { rev: number };
        tab: { id: string; focused_stack_id: string };
      };
      await hostPage.request.post(`${origin}/api/grid/workspaces/${ws.id}/surfaces/add`, {
        data: {
          expected_rev: t2.workspace.rev,
          tab_id: t2.tab.id,
          target_stack_id: t2.tab.focused_stack_id,
          split_dir: "v",
          split_after: true,
          surface: { kind: "webview", title: "EmptyWeb", webview: { url: "" } },
        },
      });

      await hostPage.goto(`${origin}/workspace/${ws.slug}/${t1.tab.id}`);
      const termLeft = hostPage.getByTestId(`grid-terminal-${leftId}`);
      const termRight = hostPage.getByTestId(`grid-terminal-${rightId}`);
      await expect(termLeft).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
      await expect(termRight).toHaveAttribute("data-is-owner", "true", { timeout: READY_TIMEOUT });
      await beat(hostPage, 800);

      // Drag split sash -> both visible terminals resize simultaneously
      const splitSash = hostPage.getByTestId("grid-stage").locator('[role="separator"]').first();
      const sashBox = (await splitSash.boundingBox())!;
      await hostPage.mouse.move(sashBox.x + sashBox.width / 2, sashBox.y + sashBox.height / 2);
      await hostPage.mouse.down();
      await hostPage.mouse.move(sashBox.x - 130, sashBox.y + sashBox.height / 2, { steps: 6 });
      await hostPage.mouse.up();
      await pace(hostPage);
      await beat(hostPage, 700);

      // Drag sidebar past legacy 400px cap and reload to prove shell prefs.json persistence
      const sidebarSep = hostPage.getByRole("separator", { name: "Resize sidebar" });
      const sideBox = (await sidebarSep.boundingBox())!;
      await hostPage.mouse.move(sideBox.x + sideBox.width / 2, sideBox.y + sideBox.height / 2);
      await hostPage.mouse.down();
      await hostPage.mouse.move(sideBox.x + sideBox.width / 2 + 230, sideBox.y + sideBox.height / 2, {
        steps: 6,
      });
      await hostPage.mouse.up();
      await pace(hostPage);
      let draggedWidth = 0;
      await expect
        .poll(async () => {
          draggedWidth = Math.round(
            (await hostPage.getByRole("complementary", { name: "Sidebar" }).boundingBox())!.width,
          );
          return draggedWidth;
        })
        .toBeGreaterThan(400);
      expect(draggedWidth).toBeLessThanOrEqual(480);
      await beat(hostPage, 600);

      await hostPage.reload();
      await expect(hostPage.getByRole("complementary", { name: "Sidebar" })).toBeVisible({
        timeout: READY_TIMEOUT,
      });
      await expect
        .poll(async () =>
          Math.round(
            (await hostPage.getByRole("complementary", { name: "Sidebar" }).boundingBox())!.width,
          ),
        )
        .toBe(draggedWidth);
      await beat(hostPage, 600);

      // Cmd+K -> Sidebar: Reset width returns to 220px
      const paletteInput = await openPalette(hostPage);
      await paletteInput.fill("Sidebar: Reset width");
      await hostPage.keyboard.press("Enter");
      await pace(hostPage);
      await expect
        .poll(async () =>
          Math.round(
            (await hostPage.getByRole("complementary", { name: "Sidebar" }).boundingBox())!.width,
          ),
        )
        .toBe(220);
      await beat(hostPage, 600);

      // Switch to Tab 2 showing fixed VS Code + Webview empty state
      await hostPage.getByTestId(`grid-sidebar-tab-${t2.tab.id}`).click();
      await expect(hostPage.getByTestId("grid-webview-empty")).toBeVisible({
        timeout: READY_TIMEOUT,
      });
      await beat(hostPage, 800);
    } finally {
      await cleanGridWorkspaces(hostPage);
    }
  });
});
