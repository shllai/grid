/**
 * Playwright E2E qualification suite for the ephemeral `<host> · Host`
 * client-local tab, Post-Reboot bulk terminal Restore workflow, sidebar
 * `Restore N` pill, and `/` routing directly into `GridV2ShellEntry`.
 *
 * Shared setup:
 * - Multi-host Restore & Host Overview tests install `installGridV2RouteMock(page)`,
 *   seed lost/exited terminal tabs (resumable agent + fresh shell) via
 *   `server.markTerminalsLost`, stub `/api/hop/repos` + `/api/hop/scan`, and
 *   open `/__grid-v2` (both desktop 1280×800 and mobile 375×812).
 * - Unified `/` home route and live `gmuxd` `SIGKILL` qualification tests run
 *   against the isolated e2e rig's real `gridd` + `gmuxd` with zero API mocks;
 *   disposable Pages and temp directories are always removed in `finally`.
 */

import { mkdtempSync, realpathSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, test, type APIRequestContext, type Page } from "@playwright/test";
import {
  V2_HOST_A_ID,
  V2_HOST_A_ORIGIN,
  installGridV2RouteMock,
} from "./_grid-v2-mock";

const V2_HEADERS = { "X-Grid-Api-Version": "2" };

async function waitForPidDead(pid: number, timeoutMs = 5_000): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      process.kill(pid, 0);
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code === "ESRCH") return;
    }
    await new Promise((r) => setTimeout(r, 50));
  }
  throw new Error(`Timed out waiting for gmuxd PID ${pid} to exit after SIGKILL`);
}

async function closeRigPageIfPresent(
  request: APIRequestContext,
  pageId: string,
): Promise<void> {
  const wsRes = await request.get("/api/grid/workspace");
  if (!wsRes.ok()) return;
  const ws = (await wsRes.json()) as {
    workspace: { rev: number; pages?: Record<string, unknown> };
  };
  if (!ws.workspace.pages || !(pageId in ws.workspace.pages)) return;
  await request.post(`/api/grid/pages/${pageId}/close`, {
    headers: V2_HEADERS,
    data: {
      expected_rev: ws.workspace.rev,
      confirm_active_work: true,
    },
  });
}

async function mockHopForHost(page: Page) {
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
}

test.describe("Host Overview client tab & Bulk Restore (desktop 1280×800)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });
  test.beforeEach(() => {
    test.setTimeout(30_000);
  });

  /**
   * Proves: Post-reboot lost terminals surface a compact `Restore N` sidebar
   * pill that opens `<host> · Host` directly to the Post-Reboot Restore card,
   * partial failures report inline per tab without losing successful respawns,
   * retrying clears both the Restore card and the sidebar pill, and Host
   * Health + `hop` Repos render without redundant Pages/Plans grids.
   *
   * Steps:
   * 1. Install `GridV2MockServer` with 2 lost terminals on `aws-01` (one
   *    resumable Claude agent, one fresh shell with an injected first-attempt
   *    error) and mock `/api/hop/repos` + `/api/hop/scan`.
   * 2. Open `/__grid-v2` and assert `grid-v2-host-restore-pill-host_y8m4k2qx7n3p`
   *    reads `Restore 2`.
   * 3. Click `Restore 2` → assert `aws-01 · Host` opens with `host-restore-card`,
   *    grouped Page rows, `Resume claude` and `Fresh shell` badges, and the
   *    agent-resume toggle checked by default, with no Pages/Plans grids.
   * 4. Click `Respawn Selected` → assert partial failure shows inline on
   *    `tab_9fx2r6m3vw7b` while `tab_7kf3m9x2qp4d` succeeds and the sidebar
   *    pill decrements to `Restore 1`.
   * 5. Clear the injected error, click `Respawn Selected` again → assert
   *    `host-restore-card` and `Restore` sidebar pill both clear.
   * 6. Verify Host Health (`system-card-gmux`) and `hop` Repos (`Filter repos…`
   *    + `Preview (-p)` scan + `+ New Page` launch) work inside the live shell.
   */
  test("surfaces Restore N pill, handles partial failure and full bulk respawn, and clears pill", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await mockHopForHost(page);

    server.markTerminalsLost(V2_HOST_A_ID, [
      {
        tabId: "tab_7kf3m9x2qp4d",
        state: "restorable",
        lastCwd: "/home/dev/code/shllai/grid",
        resumableAgent: {
          agent: "claude",
          session_id: "sess_e2e_1",
          session_ref: "claude:sess_e2e_1",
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
      "gmuxd spawn error: permission denied",
    );

    await page.goto("/__grid-v2");
    const shell = page.getByTestId("grid-v2-shell");
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID, {
      timeout: 15_000,
    });

    // Sidebar Restore 2 pill appears on aws-01
    const restorePill = page.getByTestId(
      `grid-v2-host-restore-pill-${V2_HOST_A_ID}`,
    );
    await expect(restorePill).toHaveText("Restore 2");

    // Clicking Restore 2 opens aws-01 · Host directly to the Post-Reboot Restore card
    await restorePill.click();
    await expect(page.getByTestId("grid-v2-client-view-host-overview")).toBeVisible();
    await expect(
      page.getByTestId(`grid-v2-client-pill-client:host-overview:${V2_HOST_A_ID}`),
    ).toContainText("aws-01 · Host");

    const restoreCard = page.getByTestId("host-restore-card");
    await expect(restoreCard).toBeVisible();
    await expect(
      page.getByTestId("host-restore-badge-tab_7kf3m9x2qp4d"),
    ).toHaveText("Resume claude");
    await expect(
      page.getByTestId("host-restore-badge-tab_9fx2r6m3vw7b"),
    ).toHaveText("Fresh shell");
    await expect(page.getByTestId("host-restore-resume-toggle")).toBeChecked();

    // Redundant Pages and Plans grids are dropped
    await expect(page.getByTestId("host-plans-section")).toHaveCount(0);
    await expect(page.locator("[data-testid^='grid-page-card-']")).toHaveCount(0);

    // Partial failure on first bulk respawn: tab_7kf3m9x2qp4d succeeds, tab_9fx2r6m3vw7b reports inline
    await page.getByTestId("host-restore-respawn-btn").click();
    await expect(
      page.getByTestId("host-restore-error-tab_9fx2r6m3vw7b"),
    ).toContainText("gmuxd spawn error: permission denied");
    await expect(
      page.getByTestId("host-restore-tab-row-tab_7kf3m9x2qp4d"),
    ).toHaveCount(0);
    await expect(restorePill).toHaveText("Restore 1");

    // Clear injected error & retry remaining tab -> Restore card & sidebar pill clear
    server.setRespawnTabError(V2_HOST_A_ID, "tab_9fx2r6m3vw7b", null);
    await page.getByTestId("host-restore-respawn-btn").click();
    await expect(restoreCard).toHaveCount(0);
    await expect(restorePill).toHaveCount(0);

    // Host Health & hop Repos work cleanly inside the same tab
    await expect(page.getByTestId("host-overview-health-section")).toBeVisible();
    await expect(page.getByTestId("system-card-gmux")).toContainText("gmuxd");

    await expect(page.getByTestId("host-hop-repo-grid")).toBeVisible();
    await page.getByTestId("host-hop-filter").fill("plan");
    await expect(page.getByTestId("host-hop-repo-grid")).toHaveCount(0);
    await expect(page.getByTestId("host-hop-repo-planner")).toBeVisible();
    await page.getByTestId("host-hop-filter").fill("");

    await page.getByTestId("host-hop-scan-toggle").click();
    await page.getByRole("button", { name: "Preview (-p)" }).click();
    await expect(page.getByTestId("host-hop-scan-bar")).toContainText(
      "+ would add: acme/rocket",
    );

    // + New Page in cloned repo creates a new Page without leaving the workspace shell
    await page.getByTestId("host-hop-launch-grid").click();
    await expect(page.getByTestId("grid-v2-client-view-host-overview")).toHaveCount(
      0,
    );
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible();
  });

  /**
   * Proves: `/` routes directly into `GridV2ShellEntry` (`grid-v2-shell`)
   * without rendering the retired `HostOverviewPage`, and the sidebar host
   * info button opens `<host> · Host` inside the live shell while staying on `/`.
   *
   * Steps:
   * 1. Navigate to `/` against the isolated e2e rig.
   * 2. Assert `grid-v2-shell` and `grid-sidebar` mount directly on `/` with no
   *    `host-plans-section` or `grid-page-card-*` grids.
   * 3. Click the host info button on the connected host row and verify the
   *    ephemeral `<host> · Host` client tab opens in-stage while URL stays `/`.
   */
  test("routes / directly into unified GridV2ShellEntry and opens Host Overview tab in-place", async ({
    page,
  }) => {
    await page.goto("/");

    await expect(page.getByTestId("grid-v2-shell")).toBeVisible({
      timeout: 15_000,
    });
    await expect(page.getByTestId("grid-sidebar")).toBeVisible();
    await expect(page.getByTestId("host-plans-section")).toHaveCount(0);

    const hostInfoBtn = page
      .locator("[data-testid^='grid-v2-host-info-btn-']")
      .first();
    await expect(hostInfoBtn).toBeVisible({ timeout: 10_000 });
    await hostInfoBtn.click();

    await expect(
      page.getByTestId("grid-v2-client-view-host-overview"),
    ).toBeVisible();
    await expect(page.getByTestId("host-overview-health-section")).toBeVisible();
    await expect(page.getByTestId("host-overview-services-section")).toBeVisible();
    expect(new URL(page.url()).pathname).toBe("/");
  });

  /**
   * Proves: After a genuine `gmuxd` `SIGKILL` on a live host with 3 terminal
   * tabs across a split Page and a solo Page (distinct cwds + Host Operator
   * binding), the sidebar surfaces the `Restore N` badge, opening `<host> · Host`
   * selectively bulk-respawns terminals via real `POST /api/grid/tabs/respawn-batch`,
   * and preserves every `tab_<12>` ID, split layout, cwd, and Host Operator binding.
   *
   * Steps:
   * 1. Create 3 live terminal tabs on the isolated rig: Page 1 (`Restore Split`)
   *    with `tabA` (`cwdA`) split horizontally beside `tabB` (`cwdB`), assign
   *    `tabA` as Host Operator, and Page 2 (`Restore Solo`) with `tabC` (`cwdC`).
   * 2. Read the isolated rig's live `engine.pid` from `GET /api/grid/workspace`,
   *    send genuine `SIGKILL`, and wait until `gmuxd` exits and reconciliation
   *    reports `lost_terminal_count >= 3`.
   * 3. Navigate to `/`, assert the sidebar displays `Restore N` (`N >= 3`),
   *    and click the pill to open `<host> · Host` directly to `host-restore-card`.
   * 4. Uncheck `tabC` and click `Respawn Selected` to verify selective bulk
   *    respawn restores `tabA` and `tabB` while `tabC` remains restorable.
   * 5. Click `Respawn Selected` again for `tabC`, assert `host-restore-card`
   *    and the sidebar `Restore` pill clear, and verify via `GET /api/grid/workspace`
   *    that `tabA`, `tabB`, and `tabC` keep identical `tab_<12>` IDs, split
   *    layout, cwds, live state, and `host_operator_tab_id === tabA`.
   */
  test("survives genuine gmuxd SIGKILL with 3+ tabs and bulk-respawns preserving IDs, layouts, cwds, and Operator binding", async ({
    page,
    request,
  }) => {
    test.setTimeout(60_000);
    const rootTmp = realpathSync(mkdtempSync(join(tmpdir(), "grid-sigkill-restore-")));
    const cwdA = realpathSync(mkdtempSync(join(rootTmp, "alpha-")));
    const cwdB = realpathSync(mkdtempSync(join(rootTmp, "beta-")));
    const cwdC = realpathSync(mkdtempSync(join(rootTmp, "gamma-")));
    const createdPageIds: string[] = [];

    try {
      // 1. Create Page 1 (split: tabA + tabB), assign Host Operator to tabA, and create Page 2 (tabC)
      const ws0Res = await request.get("/api/grid/workspace");
      expect(ws0Res.ok()).toBe(true);
      const ws0 = (await ws0Res.json()) as {
        workspace: { rev: number };
      };
      let rev = ws0.workspace.rev;

      const pg1Res = await request.post("/api/grid/pages", {
        headers: V2_HEADERS,
        data: {
          expected_rev: rev,
          title: "Restore Split",
          tab: {
            kind: "terminal",
            title: "Alpha",
            terminal: { spawn: { cwd: cwdA, argv: ["/bin/sh"] } },
          },
        },
      });
      expect(pg1Res.ok()).toBe(true);
      const pg1 = (await pg1Res.json()) as {
        workspace: { rev: number };
        page: { id: string };
        tab: { id: string };
      };
      const page1Id = pg1.page.id;
      const tabAId = pg1.tab.id;
      createdPageIds.push(page1Id);
      rev = pg1.workspace.rev;

      const splitRes = await request.post(`/api/grid/tabs/${tabAId}/split`, {
        headers: V2_HEADERS,
        data: {
          expected_rev: rev,
          dir: "h",
          side: "after",
          tab: {
            kind: "terminal",
            title: "Beta",
            terminal: { spawn: { cwd: cwdB, argv: ["/bin/sh"] } },
          },
        },
      });
      expect(splitRes.ok()).toBe(true);
      const splitBody = (await splitRes.json()) as {
        workspace: { rev: number };
        tab: { id: string };
      };
      const tabBId = splitBody.tab.id;
      rev = splitBody.workspace.rev;

      const opRes = await request.post("/api/grid/workspace/operator", {
        headers: V2_HEADERS,
        data: {
          expected_rev: rev,
          operator_tab_id: tabAId,
        },
      });
      expect(opRes.ok()).toBe(true);
      const opBody = (await opRes.json()) as { workspace: { rev: number } };
      rev = opBody.workspace.rev;

      const pg2Res = await request.post("/api/grid/pages", {
        headers: V2_HEADERS,
        data: {
          expected_rev: rev,
          title: "Restore Solo",
          tab: {
            kind: "terminal",
            title: "Gamma",
            terminal: { spawn: { cwd: cwdC, argv: ["/bin/sh"] } },
          },
        },
      });
      expect(pg2Res.ok()).toBe(true);
      const pg2 = (await pg2Res.json()) as {
        workspace: { rev: number };
        page: { id: string };
        tab: { id: string };
      };
      const page2Id = pg2.page.id;
      const tabCId = pg2.tab.id;
      createdPageIds.push(page2Id);

      // 2. Verify live gmuxd PID and send genuine SIGKILL
      const liveRes = await request.get("/api/grid/workspace");
      expect(liveRes.ok()).toBe(true);
      const liveWs = (await liveRes.json()) as {
        engine?: { pid?: number; status?: string };
        lost_terminal_count?: number;
        workspace: { host_operator_tab_id?: string };
      };
      const enginePid = liveWs.engine?.pid ?? 0;
      expect(enginePid).toBeGreaterThan(1);
      expect(enginePid).not.toBe(process.pid);
      expect(liveWs.workspace.host_operator_tab_id).toBe(tabAId);

      process.kill(enginePid, "SIGKILL");
      await waitForPidDead(enginePid);

      let lostCountAfterKill = 0;
      await expect
        .poll(
          async () => {
            const r = await request.get("/api/grid/workspace");
            if (!r.ok()) return 0;
            const body = (await r.json()) as { lost_terminal_count?: number };
            lostCountAfterKill = body.lost_terminal_count ?? 0;
            return lostCountAfterKill;
          },
          { timeout: 10_000 },
        )
        .toBeGreaterThanOrEqual(3);

      // 3. Navigate to unified `/` shell -> sidebar shows Restore N pill -> open <host> · Host
      await page.goto("/");
      await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: 15_000 });
      const restorePill = page
        .locator("[data-testid^='grid-v2-host-restore-pill-']")
        .first();
      await expect(restorePill).toHaveText(`Restore ${lostCountAfterKill}`, {
        timeout: 15_000,
      });

      await restorePill.click();
      const restoreCard = page.getByTestId("host-restore-card");
      await expect(restoreCard).toBeVisible();
      await expect(page.getByTestId(`host-restore-tab-row-${tabAId}`)).toContainText(cwdA);
      await expect(page.getByTestId(`host-restore-tab-row-${tabBId}`)).toContainText(cwdB);
      await expect(page.getByTestId(`host-restore-tab-row-${tabCId}`)).toContainText(cwdC);

      // 4. Selective bulk respawn: uncheck tabC, respawn tabA + tabB first
      await page
        .getByTestId(`host-restore-tab-row-${tabCId}`)
        .locator('input[type="checkbox"]')
        .uncheck();
      await page.getByTestId("host-restore-respawn-btn").click();

      await expect(page.getByTestId(`host-restore-tab-row-${tabAId}`)).toHaveCount(0, {
        timeout: 15_000,
      });
      await expect(page.getByTestId(`host-restore-tab-row-${tabBId}`)).toHaveCount(0);
      await expect(page.getByTestId(`host-restore-tab-row-${tabCId}`)).toBeVisible();

      // 5. Respawn remaining tabC -> Restore card & pill clear
      await page
        .getByTestId(`host-restore-tab-row-${tabCId}`)
        .locator('input[type="checkbox"]')
        .check();
      await page.getByTestId("host-restore-respawn-btn").click();
      await expect(restoreCard).toHaveCount(0, { timeout: 15_000 });
      await expect(restorePill).toHaveCount(0);

      // Verify preserved tab_<12> IDs, Page layouts, cwds, running state, and Host Operator binding
      const restoredRes = await request.get("/api/grid/workspace");
      expect(restoredRes.ok()).toBe(true);
      const restored = (await restoredRes.json()) as {
        lost_terminal_count?: number;
        engine?: { status?: string; pid?: number };
        workspace: {
          host_operator_tab_id?: string;
          pages: Record<
            string,
            {
              id: string;
              layout: {
                type: string;
                dir?: string;
                children?: Array<{ type: string; tab_ids?: string[] }>;
                tab_ids?: string[];
              };
            }
          >;
        };
        tabs: Record<
          string,
          {
            id: string;
            terminal?: { state?: string; cwd?: string; last_cwd?: string };
          }
        >;
      };

      expect(restored.lost_terminal_count ?? 0).toBe(0);
      expect(restored.engine?.status).toBe("running");
      expect(restored.engine?.pid).not.toBe(enginePid);
      expect(restored.workspace.host_operator_tab_id).toBe(tabAId);

      // Page 1 split layout preserved (tabA + tabB in split children)
      const p1Layout = restored.workspace.pages[page1Id]?.layout;
      expect(p1Layout?.type).toBe("split");
      expect(p1Layout?.dir).toBe("h");
      const p1TabIds = (p1Layout?.children ?? []).flatMap((c) => c.tab_ids ?? []);
      expect(p1TabIds).toContain(tabAId);
      expect(p1TabIds).toContain(tabBId);

      // Page 2 layout preserved (tabC)
      const p2Layout = restored.workspace.pages[page2Id]?.layout;
      expect(p2Layout?.tab_ids).toContain(tabCId);

      // All 3 tabs are live with preserved cwds
      for (const [id, expectedCwd] of [
        [tabAId, cwdA],
        [tabBId, cwdB],
        [tabCId, cwdC],
      ] as const) {
        const term = restored.tabs[id]?.terminal;
        expect(term?.state).toBe("live");
        expect(term?.cwd || term?.last_cwd).toBe(expectedCwd);
      }
    } finally {
      for (const pageId of createdPageIds) {
        await closeRigPageIfPresent(request, pageId).catch(() => {});
      }
      rmSync(rootTmp, { recursive: true, force: true });
    }
  });
});

test.describe("Host Overview client tab & Bulk Restore (mobile 375×812)", () => {
  test.use({ viewport: { width: 375, height: 812 } });
  test.beforeEach(() => {
    test.setTimeout(30_000);
  });

  /**
   * Proves: On mobile (375×812), the sidebar drawer exposes the `Restore N`
   * pill, tapping it opens `<host> · Host` directly to the Post-Reboot Restore
   * card with zero horizontal overflow (`scrollWidth <= 375`), and bulk
   * respawn clears the pill cleanly.
   *
   * Steps:
   * 1. Install `GridV2MockServer` with 1 lost resumable terminal on `aws-01`
   *    and load `/__grid-v2` at 375×812.
   * 2. Open the mobile sidebar drawer, verify `Restore 1` pill is visible, and
   *    tap it to open `<host> · Host`.
   * 3. Assert `host-restore-card` is visible and `documentElement.scrollWidth <= window.innerWidth`.
   * 4. Tap `Respawn Selected` and verify the Restore card clears cleanly.
   */
  test("opens Host Overview Restore card from mobile sidebar drawer with zero overflow and clears on respawn", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await mockHopForHost(page);

    server.markTerminalsLost(V2_HOST_A_ID, [
      {
        tabId: "tab_7kf3m9x2qp4d",
        state: "restorable",
        lastCwd: "/home/dev/code/shllai/grid",
        resumableAgent: {
          agent: "claude",
          session_id: "sess_mobile_1",
          session_ref: "claude:sess_mobile_1",
        },
      },
    ]);

    await page.goto("/__grid-v2");
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-host-id",
      V2_HOST_A_ID,
      { timeout: 15_000 },
    );

    await page.getByLabel("Toggle navigation").click();
    const restorePill = page.getByTestId(
      `grid-v2-host-restore-pill-${V2_HOST_A_ID}`,
    );
    await expect(restorePill).toHaveText("Restore 1");
    await restorePill.click();

    await expect(page.getByTestId("host-restore-card")).toBeVisible();
    const noOverflow = await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    );
    expect(noOverflow).toBe(true);

    await page.getByTestId("host-restore-respawn-btn").click();
    await expect(page.getByTestId("host-restore-card")).toHaveCount(0);
  });
});
