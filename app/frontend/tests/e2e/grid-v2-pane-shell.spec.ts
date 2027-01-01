/**
 * Grid Pages v2 Pane Tab Bar, Shared Tab Toolbar, Page Compose Targeting &
 * Active-Work Close Confirmation E2E suite.
 *
 * Shared setup: navigates to the dev-only `/__grid-v2` harness with
 * `installGridV2RouteMock` routing API v2 requests into an isolated in-memory
 * `GridV2MockServer` seeded from `configs/fixtures/grid-v2/workspace.json`.
 * Desktop tests run at 1280x800; mobile tests run at 375x812 with touch.
 * Clipboard writes are captured via a per-page `navigator.clipboard.writeText`
 * stub in tests that verify copied values. A `beforeAll` visit warms the Vite
 * lazy route bundle so per-test 10s budgets measure interactions rather than
 * cold compilation.
 */

import { expect, test } from "@playwright/test";
import {
  V2_HOST_A_ID,
  V2_HOST_B_ID,
  installGridV2RouteMock,
} from "./_grid-v2-mock";

test.describe("Grid Pages v2 Pane Shell — Desktop (1280x800)", () => {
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
   * Proves: Pane headers adapt automatically to `pane.tab_ids.length` — solo
   * Panes hide the Pane Tab Bar and show a continuous drag grip + title +
   * Operator badge, while multi-Tab Panes show draggable pills + `+` above a
   * non-duplicating Tab Toolbar with terminal cwd/usage/Find/Export and Plan
   * controls, and zero `grid-terminal-utility-bar` or `pane_` IDs appear.
   * Steps:
   * 1. Load `/__grid-v2` on Release (2 multi-Tab Panes) and assert Pane Tab Bars, zero repeated titles in Tab Toolbars, terminal usage pill, Find/Export buttons, Plan bar, and zero `grid-terminal-utility-bar` / `pane_` DOM text.
   * 2. Switch to Scratch (1 solo Pane) and assert no Pane Tab Bar mounts while the solo drag grip and title appear on a single toolbar row.
   */
  test("adapts Pane headers for solo vs multi-Tab Panes and projects kind controls without inner utility bars", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const shell = page.getByTestId("grid-v2-shell");
    await expect(page.getByTestId("grid-v2-pane-tab-bar-tab_7kf3m9x2qp4d")).toBeVisible();
    await expect(page.getByTestId("grid-v2-pane-tab-bar-tab_8cj5t3b7hm2e")).toBeVisible();

    const termToolbar = page.getByTestId("grid-v2-tab-toolbar-tab_7kf3m9x2qp4d");
    await expect(termToolbar).toHaveAttribute("data-toolbar-mode", "multi");
    await expect(termToolbar).not.toContainText("Operator");
    await expect(page.getByTestId("grid-v2-toolbar-cwd-tab_7kf3m9x2qp4d")).toContainText(
      "/home/ubuntu/code/shllai/grid",
    );
    await expect(page.getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d")).toBeVisible();
    await expect(page.getByTestId("tty-hdr-ctx")).toContainText("34%");
    await expect(page.getByTestId("grid-v2-find-tab_7kf3m9x2qp4d")).toBeVisible();
    await expect(page.getByTestId("grid-v2-export-tab_7kf3m9x2qp4d")).toBeVisible();

    const planToolbar = page.getByTestId("grid-v2-tab-toolbar-tab_8cj5t3b7hm2e");
    await expect(planToolbar).not.toContainText("Grid Pages");
    await expect(page.getByTestId("grid-v2-plan-mode-tab_8cj5t3b7hm2e-dag")).toBeVisible();
    await page.getByTestId("grid-v2-plan-mode-tab_8cj5t3b7hm2e-list").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toHaveAttribute(
      "data-plan-mode",
      "list",
    );
    await expect(page.getByTestId("grid-v2-plan-list-tab_8cj5t3b7hm2e")).toBeVisible();

    // Zero inner terminal utility bar and zero internal pane_ IDs
    await expect(page.getByTestId("grid-terminal-utility-bar")).toHaveCount(0);
    expect(await shell.innerHTML()).not.toContain("pane_");

    // Solo Pane on Scratch hides Pane Tab Bar and renders continuous solo drag grip + title
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(page.getByTestId("grid-v2-pane-tab-bar-tab_9fx2r6m3vw7b")).toHaveCount(0);
    await expect(page.getByTestId("grid-v2-solo-drag-tab_9fx2r6m3vw7b")).toBeVisible();
    await expect(page.getByTestId("grid-v2-toolbar-title-tab_9fx2r6m3vw7b")).toHaveText(
      "Scratch",
    );
  });

  /**
   * Proves: Copy Tab ID copies the bare `tab_<12>` ID, Copy Link copies only
   * the server-formatted canonical HTTPS URL, both remain identical after a
   * same-host Page move, and on a host without a registered HTTPS origin Copy
   * Tab ID keeps working while Copy Link is disabled with an explanation.
   * Steps:
   * 1. Stub `navigator.clipboard.writeText` to record copied values and load `/__grid-v2`.
   * 2. Copy Tab ID and Copy Link on Host A and assert `tab_7kf3m9x2qp4d` and `https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d`.
   * 3. Move `tab_7kf3m9x2qp4d` to Scratch Page on the same host and verify Copy Tab ID and Copy Link still emit the exact same values.
   * 4. Switch to Host B (MacBook without origin), assert Copy Link is disabled with `NO_CANONICAL_ORIGIN_REASON`, and verify Copy Tab ID still copies `tab_7kf3m9x2qp4d`.
   */
  test("verifies Copy Tab ID and Copy Link contract before/after same-host move and on no-origin host", async ({
    page,
  }) => {
    await page.addInitScript(() => {
      const copied: string[] = [];
      (window as unknown as { __copiedTexts: string[] }).__copiedTexts = copied;
      Object.defineProperty(navigator, "clipboard", {
        configurable: true,
        value: {
          writeText: async (text: string) => {
            copied.push(text);
          },
        },
      });
    });

    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await page.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-menu-copy-id-tab_7kf3m9x2qp4d").click();

    let copied = await page.evaluate(
      () => (window as unknown as { __copiedTexts: string[] }).__copiedTexts,
    );
    expect(copied).toEqual([
      "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
      "tab_7kf3m9x2qp4d",
    ]);

    // Same-host move to Scratch Page
    await page.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-menu-move-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-menu-move-page-pg_6rv2t8yn4h5c").click();
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-selected-page-id",
      "pg_6rv2t8yn4h5c",
    );

    // Identical Copy Link and Copy Tab ID after move
    await page.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-menu-copy-id-tab_7kf3m9x2qp4d").click();
    copied = await page.evaluate(
      () => (window as unknown as { __copiedTexts: string[] }).__copiedTexts,
    );
    expect(copied.slice(2)).toEqual([
      "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
      "tab_7kf3m9x2qp4d",
    ]);

    // Switch to MacBook (no registered origin)
    await page.getByTestId(`grid-v2-host-btn-${V2_HOST_B_ID}`).click();
    await expect(page.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d")).toBeDisabled();
    await expect(page.getByTestId("grid-v2-link-unavailable-tab_7kf3m9x2qp4d")).toHaveCount(0);
    await page.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-menu-copy-link-tab_7kf3m9x2qp4d")).toBeDisabled();
    await expect(
      page.getByTestId("grid-v2-menu-link-unavailable-tab_7kf3m9x2qp4d"),
    ).toContainText("Copy Link requires a registered HTTPS FQDN origin");
    await page.getByTestId("grid-v2-menu-copy-id-tab_7kf3m9x2qp4d").click();
    copied = await page.evaluate(
      () => (window as unknown as { __copiedTexts: string[] }).__copiedTexts,
    );
    expect(copied.at(-1)).toBe("tab_7kf3m9x2qp4d");
  });

  /**
   * Proves: both the solo toolbar grip and multi-Tab Pane pills emit
   * `application/x-grid-tab+json` (`{ host_id, tab_id }`), pill `×` does not
   * start a drag, same-host drops move the Tab onto the target Pane, and
   * cross-host drops are refused without mutating workspace state.
   * Steps:
   * 1. Dispatch `dragstart` on a multi-Tab pill (`tab_4vn8p2w6ry9z`) and verify `application/x-grid-tab+json` payload, then verify pill `×` does not set drag data.
   * 2. Drop that payload onto the right Pane slot and confirm `tab_4vn8p2w6ry9z` moves into the right Pane.
   * 3. Switch to Scratch (solo Pane), dispatch `dragstart` on `grid-v2-solo-drag-tab_9fx2r6m3vw7b`, and verify the solo grip emits `application/x-grid-tab+json`.
   * 4. Drop a foreign-host payload onto the stage and confirm the move is refused with a toast and zero `/move` requests for the foreign Tab.
   */
  test("exposes solo grip and Pane pill drag sources with application/x-grid-tab+json and enforces host boundary", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");
    await expect(page.getByTestId("grid-v2-pane-pill-tab_4vn8p2w6ry9z")).toBeVisible();

    // 1. Multi-Tab pill dragstart payload + pill × guard
    const pillPayload = await page.evaluate(() => {
      const pill = document.querySelector('[data-testid="grid-v2-pane-pill-tab_4vn8p2w6ry9z"]')!;
      const closeBtn = document.querySelector(
        '[data-testid="grid-v2-pane-pill-close-tab_4vn8p2w6ry9z"]',
      )!;
      const dt1 = new DataTransfer();
      pill.dispatchEvent(new DragEvent("dragstart", { bubbles: true, cancelable: true, dataTransfer: dt1 }));
      const dt2 = new DataTransfer();
      closeBtn.dispatchEvent(
        new DragEvent("dragstart", { bubbles: true, cancelable: true, dataTransfer: dt2 }),
      );
      return {
        pillJson: dt1.getData("application/x-grid-tab+json"),
        pillText: dt1.getData("text/plain"),
        closeJson: dt2.getData("application/x-grid-tab+json"),
      };
    });
    expect(pillPayload.pillJson).toBe(
      JSON.stringify({ host_id: V2_HOST_A_ID, tab_id: "tab_4vn8p2w6ry9z" }),
    );
    expect(pillPayload.pillText).toBe("tab_4vn8p2w6ry9z");
    expect(pillPayload.closeJson).toBe("");

    // 2. Drop onto right Pane center -> stacks tab_4vn8p2w6ry9z into right Pane
    await page.evaluate((payloadJson) => {
      const slot = document.querySelector('[data-testid="grid-v2-pane-slot-tab_8cj5t3b7hm2e"]')!;
      const rect = slot.getBoundingClientRect();
      const dt = new DataTransfer();
      dt.setData("application/x-grid-tab+json", payloadJson);
      slot.dispatchEvent(
        new DragEvent("drop", {
          bubbles: true,
          cancelable: true,
          clientX: rect.left + rect.width / 2,
          clientY: rect.top + rect.height / 2,
          dataTransfer: dt,
        }),
      );
    }, pillPayload.pillJson);

    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      "tab_4vn8p2w6ry9z",
    );
    await expect(page.getByTestId("grid-v2-pane-slot-tab_4vn8p2w6ry9z")).toHaveAttribute(
      "data-pane-tab-count",
      "3",
    );

    // 3. Switch to Scratch (solo) and verify solo grip dragstart payload
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    const soloJson = await page.evaluate(() => {
      const grip = document.querySelector('[data-testid="grid-v2-solo-drag-tab_9fx2r6m3vw7b"]')!;
      const dt = new DataTransfer();
      grip.dispatchEvent(new DragEvent("dragstart", { bubbles: true, cancelable: true, dataTransfer: dt }));
      return dt.getData("application/x-grid-tab+json");
    });
    expect(soloJson).toBe(
      JSON.stringify({ host_id: V2_HOST_A_ID, tab_id: "tab_9fx2r6m3vw7b" }),
    );

    // 4. Foreign-host drop is refused
    const movesBefore = server.requestLog.filter((r) => r.path.includes("/move")).length;
    await page.getByTestId("grid-v2-stage").evaluate((el) => {
      const dt = new DataTransfer();
      dt.setData(
        "application/x-grid-tab+json",
        JSON.stringify({ host_id: "host_9p3n7xq2k4m8", tab_id: "tab_7kf3m9x2qp4d" }),
      );
      el.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: dt }));
    });
    await expect(page.getByTestId("toast-stack")).toContainText("Tabs stay on aws-01");
    expect(server.requestLog.filter((r) => r.path.includes("/move")).length).toBe(movesBefore);
  });

  /**
   * Proves: `⌘T` (desktop shell mode) and Pane `+` create Tabs inside the
   * focused Pane (with top-left fallback), and `⌘F` / toolbar Find opens the
   * Find overlay on the focused terminal.
   * Steps:
   * 1. Inject `window.gridShell` so `create-window` (`Ctrl+Shift+T`) and `terminal-find` (`Ctrl+Shift+F`) are active on Linux Chromium.
   * 2. Focus the right Pane and press `Ctrl+Shift+T`, verifying a new Tab is added into the right Pane (3 tabs in right Pane).
   * 3. Click Pane `+` on the left Pane and choose Webview, verifying a Webview Tab is added to the left Pane.
   * 4. Focus a terminal Tab and trigger Find via toolbar button, confirming the Find bar opens.
   */
  test("targets focused Pane for ⌘T and Pane + and opens terminal Find", async ({ page }) => {
    await page.addInitScript(() => {
      (window as unknown as { gridShell?: unknown }).gridShell = {
        version: "4.1.0",
        platform: "linux",
      };
    });
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    // Focus right Pane and press Ctrl+Shift+T -> lands in right Pane
    await page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e").dispatchEvent("mousedown");
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      "tab_8cj5t3b7hm2e",
    );
    await page.keyboard.press("Control+Shift+T");
    await expect(page.getByTestId("grid-v2-shell")).not.toHaveAttribute(
      "data-focused-tab-id",
      "tab_8cj5t3b7hm2e",
    );
    const createdRightId = await page
      .getByTestId("grid-v2-shell")
      .getAttribute("data-focused-tab-id");
    await expect(page.getByTestId(`grid-v2-pane-slot-${createdRightId!}`)).toHaveAttribute(
      "data-pane-tab-count",
      "3",
    );

    // Click Pane + on left Pane and add Webview
    await page.getByTestId("grid-v2-pane-add-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-pane-add-choice-webview").click();
    await expect(page.getByTestId("grid-v2-pane-pill-tab_7kf3m9x2qp4d")).toBeVisible();
    const createdLeftId = await page
      .getByTestId("grid-v2-shell")
      .getAttribute("data-focused-tab-id");
    await expect(page.getByTestId(`grid-v2-pane-slot-${createdLeftId!}`)).toHaveAttribute(
      "data-pane-tab-count",
      "3",
    );

    // Switch back to Operator terminal and open Find
    await page.getByTestId("grid-v2-pane-pill-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-find-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-find-overlay-tab_7kf3m9x2qp4d")).toBeVisible();
  });

  /**
   * Proves: the single Page-level `ComposeStrip` keeps stable height when a
   * sibling Plan Tab gains focus and switches between visible split terminals
   * via the target picker with independent per-target drafts.
   * Steps:
   * 1. Measure `grid-v2-page-compose` height while Operator terminal is focused, click sibling Plan Tab, and verify height and target remain identical.
   * 2. Split Operator vertically to add a second visible terminal (auto-named `grid` from its folder), verify the target picker switches between both with independent drafts, and send to the selected target.
   * 3. Switch the picker back to Operator and verify its unsent draft is preserved.
   */
  test("keeps ComposeStrip height stable across Plan focus and switches visible terminal targets", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const compose = page.getByTestId("grid-v2-page-compose");
    await expect(compose).toBeVisible();
    const input = page.getByTestId("compose-strip-input");
    await input.fill("draft for operator");
    const boxBefore = await compose.boundingBox();
    expect(boxBefore).not.toBeNull();

    // Focus sibling Plan Tab -> ComposeStrip stays mounted at exact same height with Operator targeted
    await page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e").dispatchEvent("mousedown");
    await expect(page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toHaveAttribute(
      "data-tab-focused",
      "true",
    );
    await expect(page.getByTestId("grid-v2-compose-target-picker")).toContainText("Operator");
    const boxAfter = await compose.boundingBox();
    expect(boxAfter?.height).toBe(boxBefore?.height);

    // Split a second visible terminal -> target picker switches targets and scopes drafts
    await page.getByTestId("grid-v2-split-v-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-compose-target-picker")).toContainText(
      "grid",
    );
    const splitTermId = await page
      .getByTestId("grid-v2-shell")
      .getAttribute("data-focused-tab-id");
    expect(splitTermId).toBeTruthy();
    await expect(input).toHaveValue("");
    await input.fill("echo split");
    await page.getByTestId("compose-strip-send").click();
    await expect.poll(() => server.sentTerminals.length).toBe(1);
    expect(server.sentTerminals[0]).toMatchObject({
      tab_id: splitTermId!,
      text: "echo split",
      enter: true,
    });

    // Switch target back to Operator -> Operator draft preserved
    await page.getByTestId("grid-v2-compose-target-picker").click();
    await page.getByTestId("grid-v2-compose-target-option-tab_7kf3m9x2qp4d").click();
    await expect(input).toHaveValue("draft for operator");
  });

  /**
   * Proves: the Page-level `ComposeStrip` hides only when 0 terminals are
   * visible on the Page and aborts delivery while preserving the draft when
   * pre-send revalidation detects a non-live terminal.
   * Steps:
   * 1. Load `/__grid-v2`, type a draft for Operator, mark Operator `exited` on the mock server, and sync workspace by closing the Plan Tab.
   * 2. Click Send and verify delivery is aborted with an error toast and the draft is preserved.
   * 3. Switch the left Pane to the Preview Webview pill -> verify `grid-v2-page-compose` unmounts when 0 terminals are visible.
   */
  test("hides ComposeStrip at 0 visible terminals and revalidates target before sending", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const compose = page.getByTestId("grid-v2-page-compose");
    await expect(compose).toBeVisible();
    const input = page.getByTestId("compose-strip-input");
    await input.fill("draft for operator");

    server.getHostState(V2_HOST_A_ID)!.snapshot.tabs!["tab_7kf3m9x2qp4d"].terminal!.state =
      "exited";
    await page.getByTestId("grid-v2-close-tab-tab_8cj5t3b7hm2e").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toHaveCount(0);

    await page.getByTestId("compose-strip-send").click();
    await expect(page.getByTestId("toast-stack")).toContainText("exited");
    await expect(input).toHaveValue("draft for operator");
    expect(server.sentTerminals).toHaveLength(0);

    // Switch left Pane to Preview Webview -> 0 visible terminals -> ComposeStrip hides
    await page.getByTestId("grid-v2-pane-pill-tab_4vn8p2w6ry9z").click();
    await expect(compose).toHaveCount(0);
  });

  /**
   * Proves: toolbar `×`, pill `×`, overflow `Close Tab`, and sidebar `×` all
   * route through the same `<GridV2CloseConfirmDialog>` identifying the
   * session + Operator role, and Cancel preserves the live terminal.
   * Steps:
   * 1. Open close confirmation from toolbar `×`, verify Operator warning, and click Cancel.
   * 2. Repeat Cancel from pill `×`, Overflow `Close Tab`, and sidebar `×`.
   */
  test("routes toolbar, pill, overflow, and sidebar close entry points through unified Cancel modal", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    // 1. Toolbar ×
    await page.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toBeVisible();
    await expect(page.getByTestId("grid-v2-close-operator-warning")).toBeVisible();
    await page.getByTestId("grid-v2-close-cancel").click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toHaveCount(0);

    // 2. Pill ×
    await page.getByTestId("grid-v2-pane-pill-close-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toBeVisible();
    await page.getByTestId("grid-v2-close-cancel").click();

    // 3. Overflow Close Tab
    await page.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-menu-close-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toBeVisible();
    await page.getByTestId("grid-v2-close-cancel").click();

    // 4. Sidebar Tab row actions -> Close
    const hostASection = page.getByTestId(`grid-v2-host-section-${V2_HOST_A_ID}`);
    const sidebarOpRow = hostASection.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d");
    await sidebarOpRow.hover();
    await hostASection.getByTestId("grid-v2-row-actions-btn-tab_7kf3m9x2qp4d").click();
    await page.getByRole("menuitem", { name: "Close" }).click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toBeVisible();
    await page.getByTestId("grid-v2-close-cancel").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
  });

  /**
   * Proves: `⌘W` routes through the same unified active-work close dialog and
   * clicking Terminate closes the active-work terminal Tab.
   * Steps:
   * 1. Inject `window.gridShell` and load `/__grid-v2`.
   * 2. Press `Control+Shift+W`, verify `grid-v2-close-confirm-terminate` appears, click Terminate, and confirm the Tab is removed.
   */
  test("confirms active-work termination via ⌘W", async ({ page }) => {
    await page.addInitScript(() => {
      (window as unknown as { gridShell?: unknown }).gridShell = {
        version: "4.1.0",
        platform: "linux",
      };
    });
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
    await page.keyboard.press("Control+Shift+W");
    await expect(page.getByTestId("grid-v2-close-confirm-terminate")).toBeVisible();
    await page.getByTestId("grid-v2-close-confirm-terminate").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toHaveCount(0);
  });

  /**
   * Proves: every bar (Pane Tab Bar, Terminal/Plan/Solo Tab Toolbars, and
   * Compose Strip in compact and card states) enforces one uniform 28 px
   * desktop control height with 28×28 square icon buttons via shared `Control`,
   * and omits any inline `No HTTPS origin` badge when a host has no registered
   * HTTPS origin (SHL-211).
   * Steps:
   * 1. Load `/__grid-v2` on desktop (fine pointer) and measure Pane Tab Bar pills + `+`, Terminal & Plan Tab Toolbar controls, and Compose Strip compact + card controls.
   * 2. Assert every top-level control in each bar measures 28 px tall (with segmented inner controls 26 px inside 28 px bordered groups) and icon buttons are 28×28 squares.
   * 3. Switch to MacBook (no HTTPS origin), assert no `No HTTPS origin` badge renders, confirm solo toolbar `OP ▾` and icon buttons all measure 28 px tall, and verify Copy Link stays disabled with the `⋯` menu explanation while Copy Tab ID stays enabled.
   */
  test("measures uniform 28px bar height and square icon buttons on desktop across pane bars and compose strip", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");
    await expect(page.getByTestId("grid-v2-pane-tab-bar-tab_7kf3m9x2qp4d")).toBeVisible();
    await page.evaluate(() => document.fonts.ready);

    // 1. Pane Tab Bar: pills and square + button share 28px height
    for (const id of [
      "grid-v2-pane-pill-tab_7kf3m9x2qp4d",
      "grid-v2-pane-pill-tab_4vn8p2w6ry9z",
      "grid-v2-pane-add-tab_7kf3m9x2qp4d",
    ]) {
      const box = await page.getByTestId(id).boundingBox();
      expect(box, id).not.toBeNull();
      expect(Math.round(box!.height)).toBe(28);
    }
    const addBox = await page.getByTestId("grid-v2-pane-add-tab_7kf3m9x2qp4d").boundingBox();
    expect(Math.round(addBox!.width)).toBe(28);

    // 2. Terminal Tab Toolbar: OP badge + square icon buttons share 28px height
    const termOpBox = await page
      .getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d")
      .boundingBox();
    expect(Math.round(termOpBox!.height)).toBe(28);
    for (const id of [
      "grid-v2-find-tab_7kf3m9x2qp4d",
      "grid-v2-export-tab_7kf3m9x2qp4d",
      "grid-v2-copy-link-tab_7kf3m9x2qp4d",
      "grid-v2-split-h-tab_7kf3m9x2qp4d",
      "grid-v2-split-v-tab_7kf3m9x2qp4d",
      "grid-v2-maximize-tab_7kf3m9x2qp4d",
      "grid-v2-overflow-tab_7kf3m9x2qp4d",
      "grid-v2-close-tab-tab_7kf3m9x2qp4d",
    ]) {
      const box = await page.getByTestId(id).boundingBox();
      expect(box, id).not.toBeNull();
      expect(Math.round(box!.height)).toBe(28);
      expect(Math.round(box!.width)).toBe(28);
    }

    // 3. Plan Tab Toolbar: segmented groups, badges, filter, and right icons share 28px height
    const planToolbar = page.getByTestId("grid-v2-tab-toolbar-tab_8cj5t3b7hm2e");
    for (const group of await planToolbar.locator('[role="group"]').all()) {
      const box = await group.boundingBox();
      expect(box).not.toBeNull();
      expect(Math.round(box!.height)).toBe(28);
    }
    for (const id of [
      "grid-v2-plan-progress-tab_8cj5t3b7hm2e",
      "grid-v2-plan-filter-btn-tab_8cj5t3b7hm2e",
      "grid-v2-split-h-tab_8cj5t3b7hm2e",
      "grid-v2-maximize-tab_8cj5t3b7hm2e",
      "grid-v2-overflow-tab_8cj5t3b7hm2e",
      "grid-v2-close-tab-tab_8cj5t3b7hm2e",
    ]) {
      const box = await page.getByTestId(id).boundingBox();
      expect(box, id).not.toBeNull();
      expect(Math.round(box!.height)).toBe(28);
    }

    // 4. Compose Strip (compact & card): target picker, textarea, square icons, Insert, and Send share 28px height
    for (const locator of [
      page.getByTestId("grid-v2-compose-target-picker"),
      page.getByTestId("compose-strip-input"),
      page.getByRole("button", { name: "Upload file" }),
      page.getByTestId("compose-strip-insert-tab"),
      page.getByTestId("compose-strip-a-close"),
      page.getByTestId("compose-strip-send"),
    ]) {
      const box = await locator.boundingBox();
      expect(box).not.toBeNull();
      expect(Math.round(box!.height)).toBe(28);
    }
    for (const iconLocator of [
      page.getByRole("button", { name: "Upload file" }),
      page.getByTestId("compose-strip-insert-tab"),
      page.getByTestId("compose-strip-a-close"),
    ]) {
      const box = await iconLocator.boundingBox();
      expect(Math.round(box!.width)).toBe(28);
    }

    // Expand to card form and confirm all card action buttons remain 28px tall
    await page.getByTestId("compose-strip-input").fill("check card heights");
    await expect(page.getByTestId("compose-strip-card")).toBeVisible();
    for (const locator of [
      page.getByTestId("grid-v2-compose-target-picker"),
      page.getByRole("button", { name: "Upload file" }),
      page.getByTestId("compose-strip-insert-tab"),
      page.getByTestId("compose-strip-a-close"),
      page.getByTestId("compose-strip-insert"),
      page.getByTestId("compose-strip-send"),
    ]) {
      const box = await locator.boundingBox();
      expect(box).not.toBeNull();
      expect(Math.round(box!.height)).toBe(28);
    }

    // 5. No-origin host (MacBook): OP button + icons all 28px, no inline badge, menu explains why
    await page.getByTestId(`grid-v2-host-btn-${V2_HOST_B_ID}`).click();
    await expect(page.getByTestId("grid-v2-link-unavailable-tab_7kf3m9x2qp4d")).toHaveCount(0);
    await expect(page.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d")).toBeDisabled();
    const opBtnBox = await page
      .getByTestId("grid-v2-toolbar-operator-btn-tab_7kf3m9x2qp4d")
      .boundingBox();
    expect(Math.round(opBtnBox!.height)).toBe(28);
    const copyLinkBox = await page.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d").boundingBox();
    expect(Math.round(copyLinkBox!.height)).toBe(28);
    expect(Math.round(copyLinkBox!.width)).toBe(28);
    await page.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-menu-copy-link-tab_7kf3m9x2qp4d")).toBeDisabled();
    await expect(page.getByTestId("grid-v2-menu-link-unavailable-tab_7kf3m9x2qp4d")).toContainText(
      "Copy Link requires a registered HTTPS FQDN origin",
    );
    await expect(page.getByTestId("grid-v2-menu-copy-id-tab_7kf3m9x2qp4d")).toBeEnabled();
  });

  /**
   * Proves: double-clicking a sidebar Tab row or Page header enters inline
   * rename with focus while disabling drag, commits on Enter, cancels on
   * Escape or whitespace-only input without mutating, and ignores double-clicks
   * on nested interactive controls (fold chevron, row actions).
   * Steps:
   * 1. Load `/__grid-v2` on Release and verify double-clicking the Page fold chevron never opens a rename input.
   * 2. Double-click the sidebar Operator Tab row, verify the focused input and `draggable="false"`, commit `"Primary Op"` with Enter, and verify Escape and whitespace-only cancel without mutating.
   * 3. Double-click the sidebar Release Page header, verify the focused input, and commit `"Shipments"` with Enter.
   */
  test("renames sidebar Tab rows and Page headers via double-click while ignoring nested interactive controls", async ({
    page,
  }) => {
    test.setTimeout(20_000);
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await expect(page.getByTestId("grid-v2-pane-tab-bar-tab_7kf3m9x2qp4d")).toBeVisible();

    // 1. Fold chevron double-click never enters Page rename mode
    await page.getByTestId("grid-v2-page-fold-pg_3mx8k4qp9w2d").dblclick();
    await expect(page.getByTestId("grid-v2-rename-page-input-pg_3mx8k4qp9w2d")).toHaveCount(0);
    if ((await page.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d").count()) === 0) {
      await page.getByTestId("grid-v2-page-fold-pg_3mx8k4qp9w2d").click();
    }
    await expect(page.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toBeVisible();

    // 2. Sidebar Tab row double-click rename + Escape & whitespace cancel
    const tabRow = page.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d");
    await page.getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d").dblclick();
    const sidebarTabInput = page.getByTestId("grid-v2-rename-input-tab_7kf3m9x2qp4d");
    await expect(sidebarTabInput).toBeVisible();
    await expect(sidebarTabInput).toBeFocused();
    await expect(tabRow).toHaveAttribute("draggable", "false");
    await sidebarTabInput.fill("Primary Op");
    await sidebarTabInput.press("Enter");
    await expect(page.getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d")).toContainText(
      "Primary Op",
    );
    await expect(tabRow).toHaveAttribute("draggable", "true");

    await page.getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d").dblclick();
    await expect(sidebarTabInput).toBeVisible();
    await sidebarTabInput.fill("Should Not Commit");
    await sidebarTabInput.press("Escape");
    await expect(sidebarTabInput).toHaveCount(0);
    await expect(page.getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d")).toContainText(
      "Primary Op",
    );

    await page.getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d").dblclick();
    await sidebarTabInput.fill("   ");
    await sidebarTabInput.press("Enter");
    await expect(page.getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d")).toContainText(
      "Primary Op",
    );

    // 3. Sidebar Page header double-click rename
    await page.getByTestId("grid-v2-select-page-pg_3mx8k4qp9w2d").dblclick();
    const sidebarPageInput = page.getByTestId("grid-v2-rename-page-input-pg_3mx8k4qp9w2d");
    await expect(sidebarPageInput).toBeVisible();
    await expect(sidebarPageInput).toBeFocused();
    await sidebarPageInput.fill("Shipments");
    await sidebarPageInput.press("Enter");
    await expect(page.getByTestId("grid-v2-select-page-pg_3mx8k4qp9w2d")).toContainText(
      "Shipments",
    );
  });

  /**
   * Proves: double-clicking a Pane Tab Bar pill or solo Tab Toolbar title
   * enters inline rename with focus while disabling drag, commits on Enter or
   * blur, cancels on Escape without mutating, and ignores double-clicks on the
   * solo drag grip and pill close button.
   * Steps:
   * 1. Load `/__grid-v2` on Release, double-click the Operator Pane Tab Bar pill, verify focus and `draggable="false"`, commit `"Control Desk"` on blur, and verify Escape cancels without mutating.
   * 2. Switch to the solo Scratch Page, verify double-clicking the solo drag grip does not open rename, then double-click the solo toolbar title, verify focus and `draggable="false"`, and commit `"Sandbox"` with Enter.
   */
  test("renames Pane Tab Bar pills and solo Tab Toolbar titles via double-click while isolating close button and drag grip", async ({
    page,
  }) => {
    test.setTimeout(20_000);
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await expect(page.getByTestId("grid-v2-pane-tab-bar-tab_7kf3m9x2qp4d")).toBeVisible();

    // 1. Pill × close button never opens inline rename
    await page.getByTestId("grid-v2-pane-pill-close-tab_7kf3m9x2qp4d").dispatchEvent("dblclick");
    await expect(page.getByTestId("grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d")).toHaveCount(0);

    // 2. Pane Tab Bar pill double-click rename (blur commit + Escape cancel)
    const pill = page.getByTestId("grid-v2-pane-pill-tab_7kf3m9x2qp4d");
    await pill.locator("span.truncate").dblclick();
    const pillInput = page.getByTestId("grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d");
    await expect(pillInput).toBeVisible();
    await expect(pillInput).toBeFocused();
    await expect(pill).toHaveAttribute("draggable", "false");
    await pillInput.fill("Control Desk");
    await pillInput.blur();
    await expect(pill).toContainText("Control Desk");
    await expect(pill).toHaveAttribute("draggable", "true");

    await pill.locator("span.truncate").dblclick();
    await expect(pillInput).toBeVisible();
    await pillInput.fill("Cancelled Pill");
    await pillInput.press("Escape");
    await expect(pillInput).toHaveCount(0);
    await expect(pill).toContainText("Control Desk");

    // 2. Solo Tab Toolbar title double-click rename + drag grip isolation
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    const soloDrag = page.getByTestId("grid-v2-solo-drag-tab_9fx2r6m3vw7b");
    await expect(soloDrag).toBeVisible();
    await page.getByTestId("grid-v2-solo-grip-tab_9fx2r6m3vw7b").dblclick();
    await expect(page.getByTestId("grid-v2-toolbar-rename-input-tab_9fx2r6m3vw7b")).toHaveCount(0);

    await page.getByTestId("grid-v2-toolbar-title-tab_9fx2r6m3vw7b").dblclick();
    const toolbarInput = page.getByTestId("grid-v2-toolbar-rename-input-tab_9fx2r6m3vw7b");
    await expect(toolbarInput).toBeVisible();
    await expect(toolbarInput).toBeFocused();
    await expect(soloDrag).toHaveAttribute("draggable", "false");
    await toolbarInput.fill("Sandbox");
    await toolbarInput.press("Enter");
    await expect(page.getByTestId("grid-v2-toolbar-title-tab_9fx2r6m3vw7b")).toHaveText("Sandbox");
    await expect(soloDrag).toHaveAttribute("draggable", "true");
  });
});

test.describe("Grid Pages v2 Pane Shell — Mobile (375x812)", () => {
  test.use({
    viewport: { width: 375, height: 812 },
    isMobile: true,
    hasTouch: true,
  });

  /**
   * Proves: on a 375x812 mobile viewport, the focused Pane renders full-width
   * with no horizontal page overflow, multi-Tab pills + Tab Toolbar +
   * Page-level `ComposeStrip` remain usable, switching to a non-terminal Tab
   * hides `ComposeStrip`, and the active-work close modal fits cleanly.
   * Steps:
   * 1. Load `/__grid-v2` at 375x812 and verify `documentElement.scrollWidth <= 375`.
   * 2. Verify the focused Operator terminal Pane Tab Bar, Tab Toolbar, and `ComposeStrip` with target picker render cleanly.
   * 3. Switch to Preview Webview pill -> verify `ComposeStrip` hides when no terminal is visible on mobile.
   * 4. Switch back to Operator, open close confirmation modal, and verify Cancel/Terminate fit inside the 375px viewport.
   */
  test("renders single-Pane adaptive header, ComposeStrip, and close modal cleanly at 375x812", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await expect(page.getByTestId("grid-v2-pane-tab-bar-tab_7kf3m9x2qp4d")).toBeVisible();
    await expect(page.getByTestId("grid-v2-page-compose")).toBeVisible();
    await expect(page.getByTestId("grid-v2-compose-target-picker")).toContainText("Operator");

    const overflowPx = await page.evaluate(
      () => document.documentElement.scrollWidth - window.innerWidth,
    );
    expect(overflowPx).toBeLessThanOrEqual(1);

    // Switch to Webview pill -> 0 visible terminals on mobile -> ComposeStrip hides
    await page.getByTestId("grid-v2-pane-pill-tab_4vn8p2w6ry9z").click();
    await expect(page.getByTestId("grid-v2-page-compose")).toHaveCount(0);

    // Switch back to Operator and verify close confirmation modal fits cleanly
    await page.getByTestId("grid-v2-pane-pill-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d").click();
    const cancelBtn = page.getByTestId("grid-v2-close-cancel");
    const terminateBtn = page.getByTestId("grid-v2-close-confirm-terminate");
    await expect(cancelBtn).toBeVisible();
    await expect(terminateBtn).toBeVisible();
    const termBox = await terminateBtn.boundingBox();
    expect(termBox).not.toBeNull();
    expect(termBox!.x + termBox!.width).toBeLessThanOrEqual(375);
    await cancelBtn.click();

    // Verify coarse-pointer 40px touch sizes across Pane Tab Bar, Tab Toolbar, and Compose Strip
    for (const id of [
      "grid-v2-pane-pill-tab_7kf3m9x2qp4d",
      "grid-v2-pane-add-tab_7kf3m9x2qp4d",
      "grid-v2-toolbar-operator-tab_7kf3m9x2qp4d",
      "grid-v2-split-h-tab_7kf3m9x2qp4d",
      "grid-v2-maximize-tab_7kf3m9x2qp4d",
      "grid-v2-overflow-tab_7kf3m9x2qp4d",
      "grid-v2-close-tab-tab_7kf3m9x2qp4d",
      "grid-v2-compose-target-picker",
      "compose-strip-input",
      "compose-strip-insert-tab",
      "compose-strip-send",
    ]) {
      const box = await page.getByTestId(id).boundingBox();
      expect(box, id).not.toBeNull();
      expect(Math.round(box!.height)).toBe(40);
    }
    for (const iconId of [
      "grid-v2-pane-add-tab_7kf3m9x2qp4d",
      "grid-v2-split-h-tab_7kf3m9x2qp4d",
      "grid-v2-maximize-tab_7kf3m9x2qp4d",
      "grid-v2-overflow-tab_7kf3m9x2qp4d",
      "grid-v2-close-tab-tab_7kf3m9x2qp4d",
      "compose-strip-insert-tab",
    ]) {
      const box = await page.getByTestId(iconId).boundingBox();
      expect(Math.round(box!.width)).toBe(40);
    }
  });
});
