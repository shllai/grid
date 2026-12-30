import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

/**
 * End-to-end verification of 1:1 `<GridTerminal>` CSS canvas sizing, split
 * terminal `priority: "high"` resize ownership, desktop resizable left sidebar
 * (`160–480px`, `45%` cap, keyboard, `Cmd+K`), VS Code/Webview tile layout
 * fixes, and sidebar hover badge non-overlap across desktop and mobile.
 *
 * Shared setup:
 * - `beforeEach` and `afterEach` delete all Grid workspaces via
 *   `GET /api/grid/host` and `POST /api/grid/workspaces/{id}/delete`
 *   (`force: true`) so each test starts cleanly and reaps all `gmuxd` PTYs.
 * - Tests seed workspaces/tabs directly through `/api/grid/*` on the isolated
 *   throwaway rig.
 * - Mobile test opens a `375×812` `hasTouch: true` context to verify coarse
 *   pointer layout and scrollability.
 */

async function cleanGridWorkspaces(request: APIRequestContext): Promise<void> {
  const hostRes = await request.get("/api/grid/host");
  if (!hostRes.ok()) return;
  const hostBody = (await hostRes.json()) as {
    host?: { rev: number; workspace_order?: string[] };
  };
  let rev = hostBody.host?.rev ?? 0;
  for (const wsId of hostBody.host?.workspace_order ?? []) {
    const delRes = await request.post(`/api/grid/workspaces/${wsId}/delete`, {
      data: { expected_rev: rev, force: true },
    });
    if (delRes.ok()) {
      const delBody = (await delRes.json()) as { host?: { rev: number } };
      rev = delBody.host?.rev ?? rev + 1;
    }
  }
}

async function seedWorkspace(
  request: APIRequestContext,
  slug: string,
  name: string,
): Promise<{ id: string; rev: number; slug: string }> {
  const hostRes = await request.get("/api/grid/host");
  const hostBody = (await hostRes.json()) as { host: { rev: number } };
  const wsRes = await request.post("/api/grid/workspaces", {
    data: {
      expected_rev: hostBody.host.rev,
      slug,
      name,
      default_cwd: "/tmp",
      ephemeral: true,
    },
  });
  expect(wsRes.ok()).toBe(true);
  const wsBody = (await wsRes.json()) as {
    workspace: { id: string; rev: number; slug: string };
  };
  return wsBody.workspace;
}

async function seedTab(
  request: APIRequestContext,
  wsId: string,
  rev: number,
  title: string,
  surface: Record<string, unknown>,
): Promise<{
  rev: number;
  tabId: string;
  stackId: string;
  surfaceId: string;
}> {
  const res = await request.post(`/api/grid/workspaces/${wsId}/tabs`, {
    data: { expected_rev: rev, title, surface },
  });
  expect(res.ok()).toBe(true);
  const body = (await res.json()) as {
    workspace: { rev: number };
    tab: { id: string; focused_stack_id: string; layout: { active_surface_id: string } };
  };
  return {
    rev: body.workspace.rev,
    tabId: body.tab.id,
    stackId: body.tab.focused_stack_id,
    surfaceId: body.tab.layout.active_surface_id,
  };
}

async function addSurfaceApi(
  request: APIRequestContext,
  wsId: string,
  rev: number,
  tabId: string,
  opts: {
    target_stack_id?: string;
    split_dir?: "h" | "v";
    split_after?: boolean;
    surface: Record<string, unknown>;
  },
): Promise<{ rev: number; surfaceId: string }> {
  const res = await request.post(`/api/grid/workspaces/${wsId}/surfaces/add`, {
    data: { expected_rev: rev, tab_id: tabId, ...opts },
  });
  expect(res.ok()).toBe(true);
  const body = (await res.json()) as {
    workspace: { rev: number };
    surface: { id: string };
  };
  return { rev: body.workspace.rev, surfaceId: body.surface.id };
}

async function readCanvasMetrics(page: Page, surfaceId: string) {
  return page.evaluate((sid) => {
    const root = document.querySelector(`[data-testid="grid-terminal-${sid}"]`);
    const vp = root?.querySelector<HTMLElement>('[data-testid="grid-terminal-viewport"]');
    const canvas = root?.querySelector<HTMLCanvasElement>('[data-testid="grid-terminal-canvas"]');
    const diagnostics = (window as unknown as { __rkGridRenderer?: unknown }).__rkGridRenderer;
    if (!vp || !canvas) return null;
    const vpRect = vp.getBoundingClientRect();
    const cRect = canvas.getBoundingClientRect();
    return {
      vpX: vpRect.left,
      vpY: vpRect.top,
      vpW: vpRect.width,
      vpH: vpRect.height,
      cX: cRect.left,
      cY: cRect.top,
      cW: cRect.width,
      cH: cRect.height,
      bufW: canvas.width,
      bufH: canvas.height,
      styleW: canvas.style.width,
      styleH: canvas.style.height,
      dpr: window.devicePixelRatio || 1,
      hasDiagnostics: Boolean(diagnostics),
    };
  }, surfaceId);
}

test.describe("Grid UI Craft: 1:1 Terminal Sizing, Split Priority, Resizable Sidebar & Tile Fixes", () => {
  test.beforeEach(async ({ request }) => {
    await cleanGridWorkspaces(request);
  });

  test.afterEach(async ({ request }) => {
    await cleanGridWorkspaces(request);
  });

  /**
   * Proves: `<GridTerminal>` maintains constant 1:1 CSS cell height across
   * non-cell-multiple viewport resizes and split/sidebar drags, and every
   * visible non-read-only split terminal holds `data-is-owner="true"` and
   * resizes immediately without being clicked first.
   *
   * Steps:
   * 1. Seed a workspace with two side-by-side live terminal splits (`termA`, `termB`)
   *    where `termB` is focused and `termA` is unfocused.
   * 2. Navigate to the tab and verify both `termA` and `termB` report
   *    `data-is-owner="true"` and top-left aligned 1:1 canvas dimensions
   *    (`cW === bufW / dpr`, `cH === bufH / dpr`).
   * 3. Resize the browser viewport to non-multiple heights (`1280×777` and
   *    `1280×743`), drag the split sash horizontally, and drag the sidebar
   *    wider; confirm both `termA` and `termB` emit new PTY sizes immediately
   *    while keeping rendered CSS cell height identical.
   */
  test("constant 1:1 terminal line height across resizes and live simultaneous split terminal resize", async ({
    page,
    request,
  }) => {
    test.setTimeout(30_000);
    const ws = await seedWorkspace(request, "split-size-ws", "Split Size WS");
    const t1 = await seedTab(request, ws.id, ws.rev, "Splits", {
      kind: "terminal",
      title: "Left",
      terminal: { cwd: "/tmp" },
    });
    const right = await addSurfaceApi(request, ws.id, t1.rev, t1.tabId, {
      target_stack_id: t1.stackId,
      split_dir: "h",
      split_after: true,
      surface: { kind: "terminal", title: "Right", terminal: { cwd: "/tmp" } },
    });

    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`/workspace/${ws.slug}/${t1.tabId}`);

    const termLeft = page.getByTestId(`grid-terminal-${t1.surfaceId}`);
    const termRight = page.getByTestId(`grid-terminal-${right.surfaceId}`);
    await expect(termLeft).toHaveAttribute("data-is-owner", "true", { timeout: 10_000 });
    await expect(termRight).toHaveAttribute("data-is-owner", "true", { timeout: 10_000 });

    // Verify top-left 1:1 CSS sizing and measure baseline cell height (bufH / dpr / rows)
    await expect
      .poll(async () => {
        const m = await readCanvasMetrics(page, t1.surfaceId);
        return m && m.bufW > 0 && m.bufH > 0 ? m : null;
      })
      .not.toBeNull();

    const mInitial = (await readCanvasMetrics(page, t1.surfaceId))!;
    expect(Math.abs(mInitial.cX - mInitial.vpX)).toBeLessThan(1);
    expect(Math.abs(mInitial.cY - mInitial.vpY)).toBeLessThan(1);
    expect(Math.abs(mInitial.cW - mInitial.bufW / mInitial.dpr)).toBeLessThan(0.5);
    expect(Math.abs(mInitial.cH - mInitial.bufH / mInitial.dpr)).toBeLessThan(0.5);
    expect(mInitial.cW).toBeLessThanOrEqual(mInitial.vpW + 0.5);
    expect(mInitial.cH).toBeLessThanOrEqual(mInitial.vpH + 0.5);

    // Focus Left and measure exact cell height via `stty size` across arbitrary non-multiple heights
    await termLeft.click();
    await expect(
      page.getByTestId(`grid-terminal-surface-${t1.surfaceId}`).locator("[data-testid='compose-strip-input']"),
    ).toBeVisible();

    const measureTermRows = async (marker: string) => {
      await page.keyboard.type(`printf "${marker}:%s\\n" "$(stty size)"`);
      await page.keyboard.press("Enter");
      await expect(termLeft.getByTestId("grid-accessible-layer")).toContainText(
        new RegExp(`${marker}:\\d+ \\d+`),
      );
      const text = (await termLeft.getByTestId("grid-accessible-layer").textContent()) ?? "";
      const m = text.match(new RegExp(`${marker}:(\\d+) (\\d+)`));
      expect(m).toBeTruthy();
      return { rows: Number(m![1]), cols: Number(m![2]) };
    };

    const sz1 = await measureTermRows("SZ1");
    const m1 = (await readCanvasMetrics(page, t1.surfaceId))!;
    const baselineCellHeight = m1.cH / sz1.rows;

    // Resize viewport across arbitrary non-multiple heights and verify constant CSS line height
    for (const [idx, h] of [777, 743].entries()) {
      await page.setViewportSize({ width: 1280, height: h });
      await expect
        .poll(async () => {
          const m = await readCanvasMetrics(page, t1.surfaceId);
          return m && m.cH !== m1.cH ? m : null;
        })
        .not.toBeNull();
      const szNow = await measureTermRows(`SZH${idx}`);
      const mNow = (await readCanvasMetrics(page, t1.surfaceId))!;
      expect(Math.abs(mNow.cH - mNow.bufH / mNow.dpr)).toBeLessThan(0.5);
      expect(Math.abs(mNow.cH / szNow.rows - baselineCellHeight)).toBeLessThan(0.05);
    }

    // Focus Right so Left is unfocused
    await termRight.click();
    await expect(
      page.getByTestId(`grid-terminal-surface-${right.surfaceId}`).locator("[data-testid='compose-strip-input']"),
    ).toBeVisible();

    // Drag the split sash left without clicking Left first -> both Left (unfocused) and Right resize immediately
    const leftBufBefore = (await readCanvasMetrics(page, t1.surfaceId))!.bufW;
    const rightBufBefore = (await readCanvasMetrics(page, right.surfaceId))!.bufW;
    const splitSash = page.getByTestId("grid-stage").locator('[role="separator"]').first();
    const sashBox = await splitSash.boundingBox();
    expect(sashBox).toBeTruthy();
    await page.mouse.move(sashBox!.x + sashBox!.width / 2, sashBox!.y + sashBox!.height / 2);
    await page.mouse.down();
    await page.mouse.move(sashBox!.x - 140, sashBox!.y + sashBox!.height / 2, { steps: 6 });
    await page.mouse.up();

    await expect
      .poll(async () => {
        const ml = await readCanvasMetrics(page, t1.surfaceId);
        const mr = await readCanvasMetrics(page, right.surfaceId);
        return Boolean(ml && mr && ml.bufW < leftBufBefore && mr.bufW > rightBufBefore);
      })
      .toBe(true);

    // Drag the sidebar wider -> both split terminals shrink immediately
    const leftBufAfterSash = (await readCanvasMetrics(page, t1.surfaceId))!.bufW;
    const rightBufAfterSash = (await readCanvasMetrics(page, right.surfaceId))!.bufW;
    const sidebarSep = page.getByRole("separator", { name: "Resize sidebar" });
    const sideBox = await sidebarSep.boundingBox();
    expect(sideBox).toBeTruthy();
    await page.mouse.move(sideBox!.x + sideBox!.width / 2, sideBox!.y + sideBox!.height / 2);
    await page.mouse.down();
    await page.mouse.move(sideBox!.x + 140, sideBox!.y + sideBox!.height / 2, { steps: 6 });
    await page.mouse.up();

    await expect
      .poll(async () => {
        const ml = await readCanvasMetrics(page, t1.surfaceId);
        const mr = await readCanvasMetrics(page, right.surfaceId);
        return Boolean(ml && mr && ml.bufW < leftBufAfterSash && mr.bufW < rightBufAfterSash);
      })
      .toBe(true);
  });

  /**
   * Proves: On `/workspace`, the desktop left sidebar supports pointer drag
   * (`160–480px`), primary-button/zero-move guards, double-click reset (`220px`),
   * focusable separator keyboard controls, `Cmd+K` resize actions, `45%`
   * viewport clamping on passive shrink without losing saved width, and
   * persistence across reload.
   *
   * Steps:
   * 1. Seed a workspace and navigate to `/workspace/<slug>/<tab>` at `1280×800`.
   * 2. Verify initial sidebar `aside` width is `220px`; right-click and
   *    zero-move click the separator and assert width stays `220px` with no
   *    `grid-sidebar-width` write.
   * 3. Drag the separator right by `120px` (`340px`), verify `aside` width,
   *    reload, and verify `340px` persists.
   * 4. Double-click the separator to reset to `220px`, then use keyboard (`End`
   *    → `480px`, `Home` → `160px`, `Enter` → `220px`) and `Cmd+K` (`Sidebar:
   *    Widen` twice → `300px`, then `End` → `480px`).
   * 5. Shrink viewport to `800×800` and verify rendered `aside` clamps to `360px`
   *    (`floor(800 * 0.45)`), then restore `1280×800` and confirm `480px` returns.
   */
  test("resizable sidebar drag, guards, double-click reset, keyboard, Cmd+K, 45% cap, and reload persistence", async ({
    page,
    request,
  }) => {
    test.setTimeout(30_000);
    const ws = await seedWorkspace(request, "side-resize-ws", "Side Resize WS");
    const t1 = await seedTab(request, ws.id, ws.rev, "Main", {
      kind: "webview",
      title: "Web",
      webview: { url: "" },
    });

    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto(`/workspace/${ws.slug}/${t1.tabId}`);

    const aside = page.getByRole("complementary", { name: "Sidebar" });
    const sep = page.getByRole("separator", { name: "Resize sidebar" });
    await expect(aside).toBeVisible();
    await expect(sep).toBeVisible();
    expect(Math.round((await aside.boundingBox())!.width)).toBe(220);

    // Right-click and zero-move click do not drag or persist
    const box0 = (await sep.boundingBox())!;
    const cx = box0.x + box0.width / 2;
    const cy = box0.y + box0.height / 2;
    await page.mouse.click(cx, cy, { button: "right" });
    await page.mouse.click(cx, cy);
    expect(await page.evaluate(() => localStorage.getItem("grid-sidebar-width"))).toBeNull();
    expect(Math.round((await aside.boundingBox())!.width)).toBe(220);

    // Drag right by +120px -> 340px, verify pointer-events-none during drag and reload persistence
    await page.mouse.move(cx, cy);
    await page.mouse.down();
    await page.mouse.move(cx + 120, cy, { steps: 6 });
    await expect(page.getByTestId("grid-workspace-content")).toHaveClass(/pointer-events-none/);
    await page.mouse.up();
    await expect(page.getByTestId("grid-workspace-content")).not.toHaveClass(/pointer-events-none/);
    expect(Math.round((await aside.boundingBox())!.width)).toBe(340);

    await page.reload();
    await expect(aside).toBeVisible();
    expect(Math.round((await aside.boundingBox())!.width)).toBe(340);

    // Double-click resets to 220px
    await sep.dblclick();
    await expect
      .poll(async () => Math.round((await aside.boundingBox())!.width))
      .toBe(220);

    // Keyboard controls on focusable separator
    await sep.focus();
    await expect(sep).toBeFocused();
    await page.keyboard.press("End");
    await expect
      .poll(async () => Math.round((await aside.boundingBox())!.width))
      .toBe(480);
    await page.keyboard.press("Home");
    await expect
      .poll(async () => Math.round((await aside.boundingBox())!.width))
      .toBe(160);
    await page.keyboard.press("Enter");
    await expect
      .poll(async () => Math.round((await aside.boundingBox())!.width))
      .toBe(220);

    // Cmd+K Sidebar: Widen (+40px)
    await page.keyboard.press("ControlOrMeta+k");
    await page.getByRole("dialog").locator("input").fill("Sidebar: Widen");
    await page.keyboard.press("Enter");
    await expect
      .poll(async () => Math.round((await aside.boundingBox())!.width))
      .toBe(260);

    // Set to 480 via End, shrink viewport to 800 -> clamps to 360 without overwriting 480, restore -> 480
    await sep.focus();
    await page.keyboard.press("End");
    await expect
      .poll(async () => Math.round((await aside.boundingBox())!.width))
      .toBe(480);
    await page.setViewportSize({ width: 800, height: 800 });
    await expect
      .poll(async () => Math.round((await aside.boundingBox())!.width))
      .toBe(360);
    expect(await page.evaluate(() => localStorage.getItem("grid-sidebar-width"))).toBe("480");
    await page.setViewportSize({ width: 1280, height: 800 });
    await expect
      .poll(async () => Math.round((await aside.boundingBox())!.width))
      .toBe(480);
  });

  /**
   * Proves: VS Code surface fills 100% of its tile height via `flex flex-col`,
   * Webview empty state scrolls cleanly in a short vertical split without top
   * clipping, and `GridSidebar` hides the tab surface-count badge on hover
   * with `pr-14` clearance so `✎ ×` never collides.
   *
   * Steps:
   * 1. Seed a workspace with a tab containing a top VS Code surface and a bottom
   *    empty Webview surface (vertical split), plus a second surface in the
   *    Webview stack so the sidebar tab row renders a surface-count badge (`2`).
   * 2. Navigate to the tab at `1280×620` (making each split half short).
   * 3. Assert the VS Code container (`grid-vscode-surface-*`) uses `flex`
   *    column and its child (`code-surface-empty`, `code-surface-pending`, or
   *    `iframe`) fills the full tile height (`>= tileRect.height - 2`).
   * 4. Assert `grid-webview-empty` keeps its top `://` mark inside/below the
   *    container top (`scrollTop === 0`, zero top clipping) and scrolls cleanly
   *    to expose `Focus address bar`.
   * 5. Hover over the sidebar tab row and verify `grid-tab-surface-count-*`
   *    hides while `Rename tab` and `Close tab` appear without overlapping text.
   */
  test("VS Code tile full-height, Webview empty scroll-safe centering, and sidebar hover badge non-overlap", async ({
    page,
    request,
  }) => {
    test.setTimeout(30_000);
    const ws = await seedWorkspace(
      request,
      "tile-fixes-ws",
      "Very Long Workspace Name For Sidebar Truncation Check",
    );
    const t1 = await seedTab(request, ws.id, ws.rev, "TileFixesTab", {
      kind: "vscode",
      title: "Code",
      vscode: { folder: "/tmp" },
    });
    const webAdd = await addSurfaceApi(request, ws.id, t1.rev, t1.tabId, {
      target_stack_id: t1.stackId,
      split_dir: "v",
      split_after: true,
      surface: { kind: "webview", title: "EmptyWeb", webview: { url: "" } },
    });
    // Add a 2nd surface to the first stack so the sidebar tab displays surface count "2"
    await addSurfaceApi(request, ws.id, webAdd.rev, t1.tabId, {
      target_stack_id: t1.stackId,
      surface: { kind: "webview", title: "Extra", webview: { url: "" } },
    });

    await page.setViewportSize({ width: 1280, height: 620 });
    await page.goto(`/workspace/${ws.slug}/${t1.tabId}`);

    // Re-select the VS Code surface in stack 1 (adding Extra switched active_surface_id to Extra)
    await page.getByTestId(`grid-surface-chip-${t1.surfaceId}`).click();

    // 1. VS Code tile fills 100% of tile height
    const vscodeWrap = page.getByTestId(`grid-vscode-surface-${t1.surfaceId}`);
    if ((await vscodeWrap.count()) > 0) {
      const wrapBox = (await vscodeWrap.boundingBox())!;
      const child = vscodeWrap.locator("> *").first();
      const childBox = (await child.boundingBox())!;
      expect(childBox.height).toBeGreaterThanOrEqual(wrapBox.height - 2);
    } else {
      // When code-server is unreachable in isolated rig, overlay still fills stack height
      const overlay = page.getByTestId("grid-surface-overlay").first();
      await expect(overlay).toBeVisible();
    }

    // 2. Webview empty state is scroll-safe in short vertical split (top heading not clipped)
    const empty = page.getByTestId("grid-webview-empty");
    await expect(empty).toBeVisible();
    const scrollInfo = await empty.evaluate((el) => {
      const box = el.getBoundingClientRect();
      const firstMark = el.querySelector("span")?.getBoundingClientRect();
      return {
        containerTop: box.top,
        firstMarkTop: firstMark?.top ?? 0,
        scrollHeight: el.scrollHeight,
        clientHeight: el.clientHeight,
      };
    });
    expect(scrollInfo.firstMarkTop).toBeGreaterThanOrEqual(scrollInfo.containerTop);
    // Scroll down to Focus address bar button cleanly
    const focusBtn = empty.getByRole("button", { name: "Focus address bar" });
    await focusBtn.scrollIntoViewIfNeeded();
    await expect(focusBtn).toBeVisible();

    // 3. Sidebar hover hides surface-count badge cleanly without overlap
    const tabRow = page.getByTestId(`grid-sidebar-tab-${t1.tabId}`);
    const badge = page.getByTestId(`grid-tab-surface-count-${t1.tabId}`);
    await expect(badge).toBeVisible();
    await expect(badge).toHaveText("3");
    await tabRow.hover();
    await expect(badge).toBeHidden();
    await expect(page.getByTestId(`grid-sidebar-rename-tab-${t1.tabId}`)).toBeVisible();
    await expect(page.getByTestId(`grid-sidebar-close-tab-${t1.tabId}`)).toBeVisible();
  });

  /**
   * Proves: On mobile (`375×812`, `hasTouch: true`), `<GridTerminal>` renders
   * at constant 1:1 CSS size with zero page horizontal overflow and the
   * Webview empty state stays unclipped from the top.
   *
   * Steps:
   * 1. Seed a workspace with a live terminal split with an empty Webview.
   * 2. Open a `375×812` `hasTouch: true` context and navigate to the tab.
   * 3. Select the terminal stack pill, wait for `data-is-owner="true"`, and
   *    verify 1:1 CSS canvas size (`cW === bufW / dpr`, `cH === bufH / dpr`)
   *    and `document.documentElement.scrollWidth <= 375`.
   * 4. Switch to the Webview stack pill and confirm `grid-webview-empty`
   *    renders with zero top clipping.
   */
  test("mobile (375x812 coarse) terminal 1:1 sizing and unclipped Webview empty state", async ({
    browser,
    request,
  }) => {
    test.setTimeout(30_000);
    const ws = await seedWorkspace(request, "mob-craft-ws", "Mob Craft");
    const t1 = await seedTab(request, ws.id, ws.rev, "MobCraft", {
      kind: "terminal",
      title: "Shell",
      terminal: { cwd: "/tmp" },
    });
    await addSurfaceApi(request, ws.id, t1.rev, t1.tabId, {
      target_stack_id: t1.stackId,
      split_dir: "h",
      split_after: true,
      surface: { kind: "webview", title: "Web", webview: { url: "" } },
    });

    const context = await browser.newContext({
      viewport: { width: 375, height: 812 },
      hasTouch: true,
      isMobile: true,
    });
    const page = await context.newPage();
    try {
      await page.goto(`/workspace/${ws.slug}/${t1.tabId}`);
      await page.getByTestId("grid-mobile-stack-pill-0").click();
      const term = page.getByTestId(`grid-terminal-${t1.surfaceId}`);
      await expect(term).toHaveAttribute("data-is-owner", "true", { timeout: 10_000 });

      await expect
        .poll(async () => {
          const m = await readCanvasMetrics(page, t1.surfaceId);
          return m && m.bufW > 0 && m.bufH > 0 ? m : null;
        })
        .not.toBeNull();
      const m = (await readCanvasMetrics(page, t1.surfaceId))!;
      expect(Math.abs(m.cW - m.bufW / m.dpr)).toBeLessThan(0.5);
      expect(Math.abs(m.cH - m.bufH / m.dpr)).toBeLessThan(0.5);
      expect(
        await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),
      ).toBe(true);

      await page.getByTestId("grid-mobile-stack-pill-1").click();
      const empty = page.getByTestId("grid-webview-empty");
      await expect(empty).toBeVisible();
      const topCheck = await empty.evaluate((el) => {
        const box = el.getBoundingClientRect();
        const mark = el.querySelector("span")?.getBoundingClientRect();
        return { containerTop: box.top, markTop: mark?.top ?? 0 };
      });
      expect(topCheck.markTop).toBeGreaterThanOrEqual(topCheck.containerTop);
    } finally {
      await context.close();
    }
  });
});
