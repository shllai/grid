/**
 * End-to-end verification of `<GridTerminal>` terminal-link opening inside
 * Grid workspaces (`/workspace/$workspace/$tab`) backed by real `gridstore`
 * state and real isolated `gmuxd` processes.
 *
 * Shared setup:
 * - `beforeEach` and `afterEach` clear all Grid workspaces via
 *   `GET /api/grid/host` and `POST /api/grid/workspaces/{id}/delete`
 *   (`force: true`) so every test runs in isolation and reaps `gmuxd`.
 * - Each test stubs `window.open` to assert zero unintended browser tabs,
 *   stubs `https://other.example.test/**` and `https://example.test/**` for
 *   deterministic webview tiles, and stubs `GET /api/plans/70174c527c42*` so
 *   navigating to `/plan/70174c527c42` renders cleanly without live Linear.
 */
import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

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
    target_stack_id: string;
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

async function stubWindowOpen(page: Page): Promise<void> {
  await page.addInitScript(() => {
    (window as unknown as { __openedUrls?: string[] }).__openedUrls = [];
    window.open = ((url?: string | URL) => {
      if (url) {
        (window as unknown as { __openedUrls: string[] }).__openedUrls.push(String(url));
      }
      return null;
    }) as typeof window.open;
  });
}

async function openedUrls(page: Page): Promise<string[]> {
  return page.evaluate(
    () => (window as unknown as { __openedUrls?: string[] }).__openedUrls ?? [],
  );
}

async function stubSyntheticPlanRoute(page: Page): Promise<void> {
  await page.route("**/api/plans/70174c527c42*", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        project: {
          id: "proj-1",
          slug_id: "70174c527c42",
          name: "Synthetic Plan Architecture",
          url: "https://linear.app/shllai/project/synthetic-plan-70174c527c42",
          content: "## Goal\nSynthetic fixture plan.",
          policy: { authority: "build", merge_mode: "merge-auto", review_cap: 3 },
        },
        workspaces: [],
        issues: [],
        clear_queue: [],
        hitl_quiescent: false,
        plan_complete: false,
      }),
    }),
  );
}

async function findLinkPointInGridTerminal(
  page: Page,
  surfaceId: string,
  needle: string,
): Promise<{ x: number; y: number }> {
  const term = page.getByTestId(`grid-terminal-${surfaceId}`);
  const layer = term.getByTestId("grid-accessible-layer");
  await expect(layer).toContainText(needle, { timeout: 10_000 });

  const vp = term.getByTestId("grid-terminal-viewport");
  const vpBox = await vp.boundingBox();
  expect(vpBox).not.toBeNull();

  const hit = await layer.evaluate(
    (el, target) => {
      const rows = Array.from(el.children);
      for (let i = 0; i < rows.length; i++) {
        const text = rows[i].textContent ?? "";
        const col = text.indexOf(target);
        if (col >= 0) {
          return { row: i, col, totalRows: rows.length };
        }
      }
      return null;
    },
    needle,
  );
  expect(hit).not.toBeNull();

  const rowH = hit!.totalRows > 0 ? vpBox!.height / hit!.totalRows : 17;
  return {
    x: vpBox!.x + hit!.col * 8 + 20,
    y: vpBox!.y + hit!.row * rowH + rowH / 2,
  };
}

test.describe("Grid Terminal plan links — Desktop (1280x800)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test.beforeEach(async ({ page, request }) => {
    await cleanGridWorkspaces(request);
    await stubWindowOpen(page);
    await stubSyntheticPlanRoute(page);
    await page.route("https://example.test/**", (route) =>
      route.fulfill({
        status: 200,
        contentType: "text/html",
        body: "<!doctype html><title>Example</title><h1>Local Preview Ready</h1>",
      }),
    );
    await page.route("https://other.example.test/**", (route) =>
      route.fulfill({
        status: 200,
        contentType: "text/html",
        body: "<!doctype html><title>Other Host</title><h1>Other Host</h1>",
      }),
    );
  });

  test.afterEach(async ({ request }) => {
    await cleanGridWorkspaces(request);
  });

  /**
   * Proves: on a solo `<GridTerminal>` workspace, hovering a same-host
   * `/plan/$id` OSC 8 link shows the `plan` chip and `Open plan` primary
   * button, clicking navigates the main app directly to `/plan/$id`
   * (preserving `#SHL-181`) without adding any webview surface, `goBack()`
   * restores the live terminal intact, and an unrelated host with `/plan/$id`
   * opens in a webview.
   *
   * Steps:
   * 1. Seed a single-terminal workspace (`links-ws`) and open `/workspace/links-ws/<tabId>`.
   * 2. Type a printf command emitting a same-host plan URL (`#SHL-181`) OSC 8 link.
   * 3. Hover the same-host plan link; verify `terminal-link-card` shows `plan` +
   *    `Open plan`; click it and assert `/plan/70174c527c42#SHL-181` loads with
   *    zero webview surfaces added and zero `window.open` calls.
   * 4. Call `page.goBack()` and verify `/workspace/links-ws/<tabId>` and the
   *    live `<GridTerminal>` return intact.
   * 5. Negative control: emit an unrelated host URL
   *    (`https://other.example.test/plan/70174c527c42`) OSC 8 link in the
   *    restored terminal, hover it to verify `Web tile`, click it, and assert a
   *    webview surface opens while the URL stays on `/workspace/links-ws/<tabId>`.
   */
  test("same-host bare plan link navigates main app to /plan/$id, Back restores, and unrelated host opens Web tile", async ({
    page,
    request,
  }) => {
    test.setTimeout(30_000);
    const ws = await seedWorkspace(request, "links-ws", "Links WS");
    const t1 = await seedTab(request, ws.id, ws.rev, "Shell", {
      kind: "terminal",
      title: "Shell",
      terminal: { cwd: "/tmp" },
    });

    await page.goto(`/workspace/${ws.slug}/${t1.tabId}`);
    const term = page.getByTestId(`grid-terminal-${t1.surfaceId}`);
    await expect(term).toHaveAttribute("data-is-owner", "true", { timeout: 15_000 });

    const terminalUrlRe = new RegExp(`/workspace/${ws.slug}/${t1.tabId}$`);
    const origin = new URL(page.url()).origin;
    const barePlanUrl = `${origin}/plan/70174c527c42#SHL-181`;
    const unrelatedPlanUrl = "https://other.example.test/plan/70174c527c42";

    await term.click();
    await page.keyboard.type(
      `printf '\\033[2J\\033[H\\033]8;;${barePlanUrl}\\007BPLAN ${barePlanUrl}\\033]8;;\\007\\n'`,
    );
    await page.keyboard.press("Enter");

    const barePt = await findLinkPointInGridTerminal(page, t1.surfaceId, `BPLAN ${barePlanUrl}`);
    await page.mouse.move(barePt.x, barePt.y);
    const card = term.getByTestId("terminal-link-card");
    await expect(card).toBeVisible({ timeout: 5_000 });
    await expect(card.getByTestId("terminal-link-card-uri")).toContainText("plan");
    await expect(card.getByTestId("terminal-link-open-internal")).toHaveText("Open plan");
    await expect(card.getByTestId("terminal-link-open-external")).toBeVisible();
    await expect(card.getByTestId("terminal-link-copy")).toHaveText("Copy");

    await page.mouse.click(barePt.x, barePt.y);
    await expect(page).toHaveURL(new RegExp(`/plan/70174c527c42#SHL-181$`), {
      timeout: 10_000,
    });
    expect(await openedUrls(page)).toEqual([]);

    const wsAfterPlan = (await (await request.get(`/api/grid/workspaces/${ws.id}`)).json()) as {
      workspace: { surfaces: Record<string, unknown> };
    };
    expect(Object.keys(wsAfterPlan.workspace.surfaces)).toHaveLength(1);

    await page.goBack();
    await expect(page).toHaveURL(terminalUrlRe, { timeout: 10_000 });
    await expect(term).toHaveAttribute("data-is-owner", "true", { timeout: 10_000 });

    await term.click();
    await page.keyboard.type(
      `printf '\\033[2J\\033[H\\033]8;;${unrelatedPlanUrl}\\007UPLAN ${unrelatedPlanUrl}\\033]8;;\\007\\n'`,
    );
    await page.keyboard.press("Enter");

    await page.mouse.move(0, 0);
    const unrelatedPt = await findLinkPointInGridTerminal(page, t1.surfaceId, `UPLAN ${unrelatedPlanUrl}`);
    await page.mouse.move(unrelatedPt.x, unrelatedPt.y);
    await expect(term.getByTestId("terminal-link-card")).toBeVisible({ timeout: 5_000 });
    await expect(term.getByTestId("terminal-link-open-internal")).toHaveText("Web tile");
    await page.mouse.click(unrelatedPt.x, unrelatedPt.y);

    await expect(page.locator("[data-testid^='grid-webview-surface-']")).toBeVisible({
      timeout: 10_000,
    });
    await expect(page).toHaveURL(terminalUrlRe);
    expect(await openedUrls(page)).toEqual([]);
  });

  /**
   * Proves: with an existing right-hand WebView surface open in a split
   * workspace, clicking an OSC 8 labeled `Open live plan DAG` hyperlink
   * targeting `${origin}/plan/70174c527c42?plan=queue#SHL-181` navigates the
   * main app once without adding or altering webview surfaces, and `goBack()`
   * restores the split workspace with the existing WebView intact.
   *
   * Steps:
   * 1. Seed a workspace (`links-split`) with a `<GridTerminal>` surface split
   *    horizontally beside a WebView surface pointing at `https://example.test/docs`.
   * 2. Emit an OSC 8 `Open live plan DAG` link targeting
   *    `${origin}/plan/70174c527c42?plan=queue#SHL-181`.
   * 3. Hover & click `Open live plan DAG`; verify `plan` + `Open plan`,
   *    navigation to `/plan/70174c527c42?plan=queue#SHL-181`, zero `window.open`
   *    calls, and exactly 2 surfaces preserved in the workspace.
   * 4. Call `page.goBack()` and verify the terminal and right-hand WebView
   *    return intact.
   */
  test("OSC 8 labeled plan link navigates main app without disturbing an existing right-hand webview surface and Back restores it", async ({
    page,
    request,
  }) => {
    test.setTimeout(30_000);
    const ws = await seedWorkspace(request, "links-split", "Links Split");
    const t1 = await seedTab(request, ws.id, ws.rev, "Split", {
      kind: "terminal",
      title: "Shell",
      terminal: { cwd: "/tmp" },
    });
    const web = await addSurfaceApi(request, ws.id, t1.rev, t1.tabId, {
      target_stack_id: t1.stackId,
      split_dir: "h",
      split_after: true,
      surface: {
        kind: "webview",
        title: "Docs",
        webview: { url: "https://example.test/docs" },
      },
    });

    await page.goto(`/workspace/${ws.slug}/${t1.tabId}`);
    const term = page.getByTestId(`grid-terminal-${t1.surfaceId}`);
    await expect(page.getByTestId(`grid-webview-surface-${web.surfaceId}`)).toBeVisible({
      timeout: 15_000,
    });
    await term.click();
    await expect(term).toHaveAttribute("data-is-owner", "true", { timeout: 15_000 });

    const origin = new URL(page.url()).origin;
    const oscPlanUrl = `${origin}/plan/70174c527c42\\077plan=queue#SHL-181`;
    await page.keyboard.type(
      `printf '\\033[2J\\033[H\\033]8;;${oscPlanUrl}\\007Open live plan DAG\\033]8;;\\007\\n'`,
    );
    await page.keyboard.press("Enter");

    const oscPt = await findLinkPointInGridTerminal(page, t1.surfaceId, "Open live plan DAG");
    await page.mouse.move(oscPt.x, oscPt.y);
    const card = term.getByTestId("terminal-link-card");
    await expect(card).toBeVisible({ timeout: 5_000 });
    await expect(card.getByTestId("terminal-link-card-uri")).toContainText("plan");
    await expect(card.getByTestId("terminal-link-open-internal")).toHaveText("Open plan");

    await page.mouse.click(oscPt.x, oscPt.y);
    await expect(page).toHaveURL(new RegExp(`/plan/70174c527c42\\?plan=queue#SHL-181$`), {
      timeout: 10_000,
    });
    expect(await openedUrls(page)).toEqual([]);

    const wsAfter = (await (await request.get(`/api/grid/workspaces/${ws.id}`)).json()) as {
      workspace: { surfaces: Record<string, { kind: string }> };
    };
    expect(Object.keys(wsAfter.workspace.surfaces)).toHaveLength(2);

    await page.goBack();
    await expect(page).toHaveURL(new RegExp(`/workspace/${ws.slug}/${t1.tabId}$`), {
      timeout: 10_000,
    });
    await expect(term).toHaveAttribute("data-is-owner", "true", { timeout: 10_000 });
    await expect(page.getByTestId(`grid-webview-surface-${web.surfaceId}`)).toBeVisible();
  });
});
