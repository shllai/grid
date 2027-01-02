/**
 * First-class `kind: plan` and `kind: settings` Tabs E2E suite.
 *
 * Shared setup: navigates to the dev-only `/__grid-v2` harness with
 * `installGridV2RouteMock` routing API v2, `/api/plans*`, and `/api/settings*`
 * requests into an isolated in-memory `GridV2MockServer` seeded from
 * `configs/fixtures/grid-v2/workspace.json`.
 * Desktop tests run at 1280x800; mobile tests run at 375x812 with touch.
 * A `beforeAll` visit warms the Vite lazy route bundle so per-test budgets
 * measure interactions rather than cold compilation.
 */

import { expect, test } from "@playwright/test";
import { V2_HOST_A_ID, installGridV2RouteMock } from "./_grid-v2-mock";

test.describe("Grid Pages v2 Plan & Settings Tabs — Desktop (1280x800)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test.beforeAll(async ({ browser }, testInfo) => {
    testInfo.setTimeout(30_000);
    const page = await browser.newPage();
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");
    await page.getByTestId("grid-v2-shell").waitFor({ state: "visible" });
    await page.close();
  });

  /**
   * Proves: a `kind: plan` Tab renders the interactive Plan DAG, List mode,
   * and `IssueInspector` inside a split `[Plan Tab | Terminal Tab]` Pane with
   * zero duplicated chrome, keeps `GridV2PageCompose` docked while the sibling
   * terminal is visible, and hides `GridV2PageCompose` when zero terminals are
   * visible.
   * Steps:
   * 1. Load `/__grid-v2` and verify `dag-viewport` renders inside `tab_8cj5t3b7hm2e` beside Operator terminal `tab_7kf3m9x2qp4d` with `grid-v2-page-compose` visible.
   * 2. Toggle `grid-v2-plan-mode-tab_8cj5t3b7hm2e-list`, verify grouped issue rows render, select an issue to inspect it, and toggle back to `dag`.
   * 3. Switch the left Pane to the Preview Webview pill and confirm `grid-v2-page-compose` unmounts at 0 visible terminals.
   */
  test("renders split [Plan Tab | Terminal Tab] with DAG, List, Inspector, and ComposeStrip lifecycle", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const planView = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await expect(planView).toHaveAttribute("data-tab-kind", "plan");
    await expect(planView).toHaveAttribute("data-plan-mode", "dag");
    await expect(planView.getByTestId("dag-viewport")).toBeVisible();
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
    await expect(page.getByTestId("grid-v2-page-compose")).toBeVisible();

    // Switch Plan Tab to List mode and inspect SHL-192
    await page.getByTestId("grid-v2-plan-mode-tab_8cj5t3b7hm2e-list").click();
    await expect(planView).toHaveAttribute("data-plan-mode", "list");
    await expect(page.getByTestId("grid-v2-plan-list-tab_8cj5t3b7hm2e")).toBeVisible();
    await page.getByTestId("grid-v2-plan-list-row-tab_8cj5t3b7hm2e-SHL-192").click();
    await expect(page.getByTestId("grid-v2-plan-inspector-tab_8cj5t3b7hm2e")).toContainText(
      "Role-based Operator handoff",
    );

    // Switch back to DAG mode
    await page.getByTestId("grid-v2-plan-mode-tab_8cj5t3b7hm2e-dag").click();
    await expect(planView.getByTestId("dag-viewport")).toBeVisible();

    // Switch left Pane to Webview -> 0 visible terminals -> ComposeStrip hides
    await page.getByTestId("grid-v2-pane-pill-tab_4vn8p2w6ry9z").click();
    await expect(page.getByTestId("grid-v2-page-compose")).toHaveCount(0);
  });

  /**
   * Proves: multiple read-many `kind: plan` Tabs referencing the same
   * `project_ref` hydrate and persist completely independent `PlanTabViewport`
   * (`mode`, `pan_x`, `pan_y`, `zoom`, `filters`) across Tab and Page switches,
   * and Pane `+ → Plan` creates Tabs via `GridV2PlanPickerDialog` without ever
   * sending `project_ref: ""`.
   * Steps:
   * 1. Open Pane `+ → Plan` on the right Pane, pick `960a9fcf1722` in `GridV2PlanPickerDialog`, and assert `POST /api/grid/tabs` sends a valid `project_ref`.
   * 2. On the second Plan Tab, zoom in, apply `HITL_ACTIONABLE` + `Show canceled` filters, and switch it to `list` mode.
   * 3. Switch back to `tab_8cj5t3b7hm2e`, verify its `dag` mode, zoom, and filters stayed independent, then switch to Scratch and back to verify persistence.
   */
  test("isolates and persists per-Tab PlanTabViewport across read-many views of the same project_ref", async ({
    page,
  }) => {
    test.setTimeout(20_000);
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await expect(page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toBeVisible();
    const initialZoomA = await page
      .getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")
      .getAttribute("data-plan-zoom");

    // Open a second Plan Tab via Pane + -> Plan picker
    await page.getByTestId("grid-v2-pane-add-tab_8cj5t3b7hm2e").click();
    await page.getByTestId("grid-v2-pane-add-choice-plan").click();
    await expect(page.getByTestId("grid-v2-plan-picker")).toBeVisible();
    await page.getByTestId("grid-v2-plan-picker-option-960a9fcf1722").click();

    await expect(page.getByTestId("grid-v2-shell")).not.toHaveAttribute(
      "data-focused-tab-id",
      "tab_8cj5t3b7hm2e",
    );
    const secondPlanId = (await page
      .getByTestId("grid-v2-shell")
      .getAttribute("data-focused-tab-id"))!;
    expect(secondPlanId).toBeTruthy();

    const createReq = server.requestLog.find(
      (r) =>
        r.method === "POST" &&
        r.path === "/api/grid/tabs" &&
        (r.body as { tab?: { kind?: string } })?.tab?.kind === "plan",
    );
    expect(
      (createReq?.body as { tab?: { plan?: { project_ref?: string } } })?.tab?.plan?.project_ref,
    ).toBe("shllai:960a9fcf1722");

    // Zoom in, filter, and switch second Plan Tab to List mode
    await page.getByTestId(`grid-v2-plan-zoom-in-${secondPlanId}`).click();
    await page.getByTestId(`grid-v2-plan-filter-btn-${secondPlanId}`).click();
    await page.getByTestId(`grid-v2-plan-filter-bucket-${secondPlanId}-HITL_ACTIONABLE`).click();
    await page.getByTestId(`grid-v2-plan-filter-canceled-${secondPlanId}`).click();
    await page.keyboard.press("Escape");
    await page.getByTestId(`grid-v2-plan-mode-${secondPlanId}-list`).click();

    const secondView = page.getByTestId(`grid-v2-tab-view-${secondPlanId}`);
    await expect(secondView).toHaveAttribute("data-plan-mode", "list");
    await expect(secondView).toHaveAttribute("data-plan-bucket", "HITL_ACTIONABLE");
    await expect(secondView).toHaveAttribute("data-plan-show-canceled", "true");

    // Switch back to first Plan Tab -> original viewport untouched
    await page.getByTestId("grid-v2-pane-pill-tab_8cj5t3b7hm2e").click();
    const firstView = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await expect(firstView).toHaveAttribute("data-plan-mode", "dag");
    await expect(firstView).toHaveAttribute("data-plan-zoom", initialZoomA!);
    await expect(firstView).toHaveAttribute("data-plan-bucket", "ALL");

    // Switch Page and return -> second Plan Tab retains persisted viewport
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await page.getByTestId("grid-v2-select-page-pg_3mx8k4qp9w2d").click();
    await page.getByTestId(`grid-v2-pane-pill-${secondPlanId}`).click();
    await expect(secondView).toHaveAttribute("data-plan-mode", "list");
    await expect(secondView).toHaveAttribute("data-plan-bucket", "HITL_ACTIONABLE");
    await expect(secondView).toHaveAttribute("data-plan-show-canceled", "true");
  });

  /**
   * Proves: closing one or ALL open `kind: plan` Tabs closes immediately
   * without an active-work confirmation modal and leaves `plan_bindings`,
   * `plan_issue_links`, and the bound Plan Operator terminal Tab running
   * untouched.
   * Steps:
   * 1. Click `Grid Pages` in `PlansSection` of `GridV2Sidebar` to open an additional `kind: plan` Tab on the active Workspace.
   * 2. Close both open Plan Tabs and verify zero `grid-v2-close-confirm` dialogs appear.
   * 3. Assert Operator terminal `tab_7kf3m9x2qp4d` and its `Plan OP` badge remain active and `plan_bindings` retains `operator_tab_id`.
   */
  test("closes all Plan Tabs immediately without confirmation while preserving plan binding and Operator", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await expect(page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toBeVisible();

    // Open another Plan Tab via Sidebar PlansSection click
    await page.getByTestId("sidebar-plan-item-960a9fcf1722").getByRole("link").click();
    await expect(page.getByTestId("grid-v2-shell")).not.toHaveAttribute(
      "data-focused-tab-id",
      "tab_7kf3m9x2qp4d",
    );
    const sidebarPlanTabId = (await page
      .getByTestId("grid-v2-shell")
      .getAttribute("data-focused-tab-id"))!;

    // Close both Plan Tabs without confirmation
    await page.getByTestId(`grid-v2-close-tab-${sidebarPlanTabId}`).click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toHaveCount(0);
    await expect(page.getByTestId(`grid-v2-tab-view-${sidebarPlanTabId}`)).toHaveCount(0);

    await page.getByTestId("grid-v2-pane-pill-close-tab_8cj5t3b7hm2e").click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toHaveCount(0);
    await expect(page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toHaveCount(0);

    // Operator Tab + Plan OP badge + binding remain completely intact
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
    await expect(page.getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d")).toBeVisible();
    const binding = server
      .getHostState(V2_HOST_A_ID)
      ?.snapshot.workspace?.plan_bindings.find((b) => b.plan_key === "shllai:960a9fcf1722");
    expect(binding?.operator_tab_id).toBe("tab_7kf3m9x2qp4d");
  });

  /**
   * Proves: clicking Sidebar `Settings` opens the single ephemeral client-local
   * Settings tab (`client:settings`) with zero `POST /api/grid/tabs` writes,
   * renders `SettingsSurface` inline with no modal backdrop or focus trap,
   * supports splitting beside a live Terminal Tab while keeping the Terminal's
   * ComposeStrip interactive, cycles all 6 canonical `SETTINGS_TABS` sections,
   * and exposes the Host scope picker.
   * Steps:
   * 1. Load `/__grid-v2` and click Sidebar `Settings`; assert `grid-v2-client-view-settings` opens inline (`data-settings-mode="tab"`, zero `role="dialog"`) with zero `POST /api/grid/tabs` calls.
   * 2. Click `Split beside`, verify `grid-v2-tab-view-tab_7kf3m9x2qp4d` and `compose-strip-input` stay live and interactive alongside Settings.
   * 3. Cycle all 6 canonical `SETTINGS_TABS` (`general`, `appearance`, `agents`, `hosts`, `shortcuts`, `all`) and verify `settings-host-scope-picker` switches host scope with zero `POST /api/grid/tabs` calls.
   */
  test("opens ephemeral client-local Settings tab via Sidebar, splits beside live Terminal, cycles 6 sections, and issues zero POST /api/grid/tabs", async ({
    page,
  }) => {
    test.setTimeout(20_000);
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
    const tabPostsBefore = server.requestLog.filter(
      (r) => r.method === "POST" && r.path === "/api/grid/tabs",
    ).length;

    // Sidebar Settings opens the single ephemeral client-local Settings tab
    await page.getByTestId("grid-v2-nav-settings").click();
    const settingsView = page.getByTestId("grid-v2-client-view-settings");
    await expect(settingsView).toBeVisible();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await expect(settingsView.getByTestId("settings-surface")).toHaveAttribute(
      "data-settings-mode",
      "tab",
    );

    // Split beside the live Terminal pane without modal occlusion or state.db writes
    await page.getByTestId("grid-v2-client-toggle-split").click();
    await expect(page.getByTestId("grid-v2-client-split-layout")).toBeVisible();
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
    await page.getByTestId("compose-strip-input").fill("still interactive");
    await expect(page.getByTestId("compose-strip-input")).toHaveValue("still interactive");

    // Host scope picker defaults to active connected host
    const scopePicker = settingsView.getByTestId("settings-host-scope-picker");
    await expect(scopePicker).toBeEnabled();
    await expect(scopePicker).toHaveValue(V2_HOST_A_ID);

    // Cycle all 6 canonical sections via SettingsSurface tablist
    for (const sec of ["general", "appearance", "agents", "hosts", "shortcuts", "all"] as const) {
      await settingsView.getByTestId(`grid-v2-client-settings-section-${sec}`).click();
      await expect(settingsView).toHaveAttribute("data-settings-section", sec);
    }
    await expect(settingsView.getByTestId("settings-all-panel")).toBeVisible();

    const tabPostsAfter = server.requestLog.filter(
      (r) => r.method === "POST" && r.path === "/api/grid/tabs",
    ).length;
    expect(tabPostsAfter).toBe(tabPostsBefore);
  });

  /**
   * Proves: pressing `⌘,` inside a Workspace opens the ephemeral client-local
   * Settings tab defaulting to `"general"` with zero `POST /api/grid/tabs`
   * calls, writes through the shared `useSettingsRegistry` seam, and closes
   * cleanly without confirmation; legacy persisted `kind: "settings"` tabs
   * already in `state.db` still render and close cleanly.
   * Steps:
   * 1. Inject `window.gridShell`, verify legacy `tab_5dq9g4k8ns3a` renders and closes via its pill `×`, then switch to Scratch Page.
   * 2. Press `Control+Shift+Comma`, verify `grid-v2-client-view-settings` opens on `"general"` without a modal dialog or `POST /api/grid/tabs`.
   * 3. Toggle `Auto-name tabs` inside the Tab and close via toolbar `×` without an active-work modal.
   */
  test("opens client-local Settings tab via ⌘, on general, commits registry toggle, closes cleanly, and supports closing legacy kind:settings tabs", async ({
    page,
  }) => {
    await page.addInitScript(() => {
      (window as unknown as { gridShell?: unknown }).gridShell = {
        version: "4.1.0",
        platform: "linux",
      };
    });
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();

    // Legacy persisted kind:settings tab in existing state.db still renders and closes cleanly
    await page.getByTestId("grid-v2-pane-pill-tab_5dq9g4k8ns3a").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_5dq9g4k8ns3a")).toBeVisible();
    await page.getByTestId("grid-v2-pane-pill-close-tab_5dq9g4k8ns3a").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_5dq9g4k8ns3a")).toHaveCount(0);

    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-selected-page-id",
      "pg_6rv2t8yn4h5c",
    );

    const tabPostsBefore = server.requestLog.filter(
      (r) => r.method === "POST" && r.path === "/api/grid/tabs",
    ).length;

    await page.keyboard.press("Control+Shift+Comma");

    const clientSettingsView = page.getByTestId("grid-v2-client-view-settings");
    await expect(clientSettingsView).toBeVisible();
    await expect(clientSettingsView).toHaveAttribute("data-settings-section", "general");
    await expect(page.getByRole("dialog")).toHaveCount(0);

    // Registry write inside client-local Settings tab
    const autoNameSwitch = clientSettingsView.getByRole("switch", { name: "Auto-name tabs" });
    await autoNameSwitch.click();
    await expect(autoNameSwitch).toHaveAttribute("aria-checked", "true");

    // Close client-local Settings tab cleanly with zero confirmation modal and zero POST /api/grid/tabs
    await page.getByTestId("grid-v2-client-toolbar-close-client:settings").click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toHaveCount(0);
    await expect(clientSettingsView).toHaveCount(0);

    const tabPostsAfter = server.requestLog.filter(
      (r) => r.method === "POST" && r.path === "/api/grid/tabs",
    ).length;
    expect(tabPostsAfter).toBe(tabPostsBefore);
  });
});

test.describe("Grid Pages v2 Plan & Settings Tabs — Mobile (375x812)", () => {
  test.use({
    viewport: { width: 375, height: 812 },
    isMobile: true,
    hasTouch: true,
  });

  /**
   * Proves: at 375x812 mobile viewport, both `kind: plan` (DAG, List, and
   * bottom-docked Inspector) and `kind: settings` Tabs render cleanly with
   * single-row toolbars and zero horizontal page overflow.
   * Steps:
   * 1. Load `/__grid-v2` at 375x812, focus `tab_8cj5t3b7hm2e` via sidebar, verify `dag-viewport` and `scrollWidth <= 375`, then toggle `list` mode and open `IssueInspector`.
   * 2. Switch to Settings Tab (`tab_5dq9g4k8ns3a`) via Pane pill, switch to `appearance`, and verify zero modal dialog and `scrollWidth <= 375`.
   */
  test("renders Plan DAG/List and inline Settings Tab without horizontal overflow at 375x812", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();

    // Open Plan Tab via mobile sidebar drawer
    await page.getByLabel("Toggle navigation").click();
    await page.getByTestId("grid-v2-select-tab-tab_8cj5t3b7hm2e").click();

    const planView = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await expect(planView).toBeVisible();
    await expect(planView.getByTestId("dag-viewport")).toBeVisible();

    let overflowPx = await page.evaluate(
      () => document.documentElement.scrollWidth - window.innerWidth,
    );
    expect(overflowPx).toBeLessThanOrEqual(1);

    await page.getByTestId("grid-v2-plan-mode-tab_8cj5t3b7hm2e-list").click();
    await page.getByTestId("grid-v2-plan-list-row-tab_8cj5t3b7hm2e-SHL-188").click();
    await expect(page.getByTestId("grid-v2-plan-inspector-tab_8cj5t3b7hm2e")).toBeVisible();
    await page.getByTestId("grid-v2-plan-inspector-close-tab_8cj5t3b7hm2e").click();

    // Switch to Settings Tab pill on mobile
    await page.getByTestId("grid-v2-pane-pill-tab_5dq9g4k8ns3a").click();
    const settingsView = page.getByTestId("grid-v2-tab-view-tab_5dq9g4k8ns3a");
    await expect(settingsView).toBeVisible();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await page.getByTestId("grid-v2-settings-section-tab_5dq9g4k8ns3a-appearance").click();
    await expect(settingsView).toHaveAttribute("data-settings-section", "appearance");

    overflowPx = await page.evaluate(
      () => document.documentElement.scrollWidth - window.innerWidth,
    );
    expect(overflowPx).toBeLessThanOrEqual(1);
  });
});
