/**
 * Demo: Constant 1:1 terminal rendering, live split resize ownership,
 * resizable left sidebar (drag + keyboard + Cmd+K + reload persistence), and
 * VS Code / Webview / sidebar hover fixes (`just demo grid-ui-craft`).
 *
 * Shared setup:
 * - `beforeEach` and `afterEach` clear all Grid workspaces on the isolated rig
 *   so recordings start cleanly and leave no stray `gmuxd` daemons.
 */
import type { APIRequestContext } from "@playwright/test";
import { beat, expect, test } from "./_demo";

async function cleanGrid(request: APIRequestContext): Promise<void> {
  const hostRes = await request.get("/api/grid/host");
  if (!hostRes.ok()) return;
  const hostBody = (await hostRes.json()) as {
    host?: { rev: number; workspace_order?: string[] };
  };
  let rev = hostBody.host?.rev ?? 0;
  for (const wsId of hostBody.host?.workspace_order ?? []) {
    const del = await request.post(`/api/grid/workspaces/${wsId}/delete`, {
      data: { expected_rev: rev, force: true },
    });
    if (del.ok()) {
      const b = (await del.json()) as { host?: { rev: number } };
      rev = b.host?.rev ?? rev + 1;
    }
  }
}

test.beforeEach(async ({ request }) => {
  await cleanGrid(request);
});

test.afterEach(async ({ request }) => {
  await cleanGrid(request);
});

test("1:1 terminal line height, live split resize, resizable sidebar persistence, and tile layout fixes", async ({
  page,
  request,
}, testInfo) => {
  const isMobileProject = testInfo.project.name === "mobile";

  const hostRes = await request.get("/api/grid/host");
  const hostBody = (await hostRes.json()) as { host: { rev: number } };
  const wsRes = await request.post("/api/grid/workspaces", {
    data: {
      expected_rev: hostBody.host.rev,
      slug: isMobileProject ? "craft-mob" : "craft-desk",
      name: isMobileProject ? "Craft Mobile" : "Craft Desktop",
      default_cwd: "/tmp",
      ephemeral: true,
    },
  });
  const ws = ((await wsRes.json()) as { workspace: { id: string; rev: number; slug: string } })
    .workspace;

  // Tab 1: Two live side-by-side terminal splits (+ an extra stacked surface for badge count)
  const t1Res = await request.post(`/api/grid/workspaces/${ws.id}/tabs`, {
    data: {
      expected_rev: ws.rev,
      title: "SplitCraft",
      surface: { kind: "terminal", title: "Left", terminal: { cwd: "/tmp" } },
    },
  });
  const t1 = (await t1Res.json()) as {
    workspace: { rev: number };
    tab: { id: string; focused_stack_id: string; layout: { active_surface_id: string } };
  };
  const leftId = t1.tab.layout.active_surface_id;
  const stk1 = t1.tab.focused_stack_id;

  const rightAddRes = await request.post(`/api/grid/workspaces/${ws.id}/surfaces/add`, {
    data: {
      expected_rev: t1.workspace.rev,
      tab_id: t1.tab.id,
      target_stack_id: stk1,
      split_dir: "h",
      split_after: true,
      surface: { kind: "terminal", title: "Right", terminal: { cwd: "/tmp" } },
    },
  });
  const rightAdd = (await rightAddRes.json()) as {
    workspace: { rev: number };
    surface: { id: string };
  };
  const rightId = rightAdd.surface.id;

  // Tab 2: Vertical split with VS Code + Empty Webview
  const t2Res = await request.post(`/api/grid/workspaces/${ws.id}/tabs`, {
    data: {
      expected_rev: rightAdd.workspace.rev,
      title: "TileCraft",
      surface: { kind: "vscode", title: "Code", vscode: { folder: "/tmp" } },
    },
  });
  const t2 = (await t2Res.json()) as {
    workspace: { rev: number };
    tab: { id: string; focused_stack_id: string };
  };
  await request.post(`/api/grid/workspaces/${ws.id}/surfaces/add`, {
    data: {
      expected_rev: t2.workspace.rev,
      tab_id: t2.tab.id,
      target_stack_id: t2.tab.focused_stack_id,
      split_dir: "v",
      split_after: true,
      surface: { kind: "webview", title: "EmptyWeb", webview: { url: "" } },
    },
  });

  if (!isMobileProject) {
    await page.goto(`/workspace/${ws.slug}/${t1.tab.id}`);
    const termLeft = page.getByTestId(`grid-terminal-${leftId}`);
    const termRight = page.getByTestId(`grid-terminal-${rightId}`);
    await expect(termLeft).toHaveAttribute("data-is-owner", "true", { timeout: 10_000 });
    await expect(termRight).toHaveAttribute("data-is-owner", "true", { timeout: 10_000 });

    // Print clear columns/rows indicator in both splits while focusing Right
    await termLeft.click();
    await page.keyboard.type("printf 'LEFT %s\\n' \"$(stty size)\"");
    await page.keyboard.press("Enter");
    await termRight.click();
    await page.keyboard.type("printf 'RIGHT %s\\n' \"$(stty size)\"");
    await page.keyboard.press("Enter");
    await beat(page, 800);

    // Drag split sash left: both unfocused Left and focused Right resize immediately
    const splitSash = page.getByTestId("grid-stage").locator('[role="separator"]').first();
    const sashBox = (await splitSash.boundingBox())!;
    await page.mouse.move(sashBox.x + sashBox.width / 2, sashBox.y + sashBox.height / 2);
    await page.mouse.down();
    await page.mouse.move(sashBox.x - 140, sashBox.y + sashBox.height / 2, { steps: 6 });
    await page.mouse.up();
    await beat(page, 700);

    // Drag sidebar wider -> terminals resize live, reload confirms persistence
    const sidebarSep = page.getByRole("separator", { name: "Resize sidebar" });
    const sideBox = (await sidebarSep.boundingBox())!;
    await page.mouse.move(sideBox.x + sideBox.width / 2, sideBox.y + sideBox.height / 2);
    await page.mouse.down();
    await page.mouse.move(sideBox.x + 120, sideBox.y + sideBox.height / 2, { steps: 6 });
    await page.mouse.up();
    await beat(page, 600);

    await page.reload();
    await expect(page.getByRole("complementary", { name: "Sidebar" })).toBeVisible();
    await beat(page, 700);

    // Hover sidebar tab row (showing clean hover padding) then double-click separator to reset
    await page.getByTestId(`grid-sidebar-tab-${t2.tab.id}`).hover();
    await beat(page, 600);
    await sidebarSep.dblclick();
    await beat(page, 600);

    // Switch to Tab 2: show full-height VS Code + scroll-safe Webview empty state
    await page.getByTestId(`grid-sidebar-tab-${t2.tab.id}`).click();
    await expect(page.getByTestId("grid-webview-empty")).toBeVisible();
    await beat(page, 700);
    await page
      .getByTestId("grid-webview-empty")
      .getByRole("button", { name: "Focus address bar" })
      .scrollIntoViewIfNeeded();
    await beat(page, 800);
    return;
  }

  // Mobile (375x812): live 1:1 terminal + unclipped Webview empty state
  await page.goto(`/workspace/${ws.slug}/${t1.tab.id}`);
  await page.getByTestId("grid-mobile-stack-pill-0").click();
  const term = page.getByTestId(`grid-terminal-${leftId}`);
  await expect(term).toHaveAttribute("data-is-owner", "true", { timeout: 10_000 });
  await beat(page, 800);

  await page.getByTestId(`grid-sidebar-tab-${t2.tab.id}`).isVisible().catch(() => false);
  await page.goto(`/workspace/${ws.slug}/${t2.tab.id}`);
  await page.getByTestId("grid-mobile-stack-pill-1").click();
  await expect(page.getByTestId("grid-webview-empty")).toBeVisible();
  await beat(page, 800);
});
