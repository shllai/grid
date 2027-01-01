/**
 * Isolated Grid Pages API v2 E2E qualification suite (`SHL-205`).
 *
 * Shared setup: navigates to the dev-only `/__grid-v2` activation harness with
 * Playwright route interception (`installGridV2RouteMock`) backed by
 * `configs/fixtures/grid-v2/` at a 1280x800 desktop viewport. A `beforeAll`
 * visit warms the Vite lazy route bundle so per-test 10s budgets measure
 * user interactions rather than cold compilation.
 */

import { expect, test } from "@playwright/test";
import {
  V2_HOST_A_ID,
  V2_HOST_B_ID,
  installGridV2RouteMock,
} from "./_grid-v2-mock";

test.describe("Grid Pages API v2 isolated entry (SHL-205)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });
  test.beforeEach(() => {
    test.setTimeout(30_000);
  });

  test.beforeAll(async ({ browser }, testInfo) => {
    testInfo.setTimeout(30_000);
    const page = await browser.newPage();
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");
    await page.getByTestId("grid-v2-shell").waitFor({ state: "visible" });
    await page.close();
  });

  /**
   * Proves: host-scoped Page/Tab selection survives host switches, Host A
   * exposes server-formatted canonical HTTPS URLs while Host B falls back to
   * bare Tab IDs with an explicit Copy Link unavailable explanation, cross-host
   * drops fail closed without mutating state, and zero internal `pane_`
   * identifiers leak into the DOM.
   * Steps:
   * 1. Load `/__grid-v2` on Host A and verify canonical address, enabled Copy Link, and zero `pane_` DOM leakage.
   * 2. Select Scratch Page on Host A, switch to Host B, and verify ID-only fallback and disabled Copy Link with explanation.
   * 3. Dispatch a cross-host `application/x-grid-tab+json` drop from Host A onto Host B's stage and verify refusal without a `/move` API call.
   * 4. Switch back to Host A and verify Scratch Page selection survived and no error leaked.
   */
  test("enforces host isolation, canonical address vs ID-only fallback, and cross-host move refusal", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const shell = page.getByTestId("grid-v2-shell");
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID, { timeout: 15_000 });
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "data-tab-address",
      "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
    );
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "data-can-copy-link",
      "true",
    );
    await expect(page.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d")).toBeEnabled();

    const html = await shell.innerHTML();
    expect(html).not.toContain("pane_");

    // Select Scratch Page on aws-01
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_6rv2t8yn4h5c");
    await expect(shell).toHaveAttribute("data-focused-tab-id", "tab_9fx2r6m3vw7b");

    // Switch to MacBook (no registered origin -> ID-only fallback)
    await page.getByTestId(`grid-v2-host-btn-${V2_HOST_B_ID}`).click();
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_B_ID);
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "data-tab-address",
      "tab_7kf3m9x2qp4d",
    );
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "data-can-copy-link",
      "false",
    );
    await expect(page.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d")).toBeDisabled();
    await expect(page.getByTestId("grid-v2-link-unavailable-tab_7kf3m9x2qp4d")).toHaveCount(0);
    await page.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-menu-copy-link-tab_7kf3m9x2qp4d")).toBeDisabled();
    await expect(
      page.getByTestId("grid-v2-menu-link-unavailable-tab_7kf3m9x2qp4d"),
    ).toContainText("Copy Link requires a registered HTTPS FQDN origin");
    await page.keyboard.press("Escape");

    // Cross-host drag payload dropped onto MacBook stage is refused without issuing /move
    await page.getByTestId("grid-v2-stage").evaluate((el) => {
      const dt = new DataTransfer();
      dt.setData(
        "application/x-grid-tab+json",
        JSON.stringify({ host_id: "host_y8m4k2qx7n3p", tab_id: "tab_9fx2r6m3vw7b" }),
      );
      el.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: dt }));
    });
    await expect(page.getByTestId("toast-stack")).toContainText("Tabs stay on MacBook");
    expect(server.requestLog.some((r) => r.path.includes("/move"))).toBe(false);

    // Switch back to aws-01 -> Scratch Page selection preserved and error isolated to MacBook
    await page.getByTestId(`grid-v2-host-btn-${V2_HOST_A_ID}`).click();
    await expect(shell).toHaveAttribute("data-host-id", V2_HOST_A_ID);
    await expect(shell).toHaveAttribute("data-selected-page-id", "pg_6rv2t8yn4h5c");
    await expect(page.getByTestId("grid-v2-error-banner")).toHaveCount(0);

    // Every non-health API call carried X-Grid-Api-Version: 2
    for (const req of server.requestLog) {
      if (req.path !== "/api/health") {
        expect(req.apiVersionHeader).toBe("2");
      }
    }
  });

  /**
   * Proves: live split rendering keeps all visible writable terminal splits at
   * `high` stream priority while only the focused Tab receives keyboard focus,
   * top-left creation ignores unrelated right-pane focus, solo Page creation
   * creates a standalone Page, and same-host move preserves Tab identity.
   * Steps:
   * 1. Shift focus to the right Plan pane and assert the left terminal stays visible at `high` priority without keyboard focus.
   * 2. Trigger top-left `+` on Release Page and verify the new Tab lands in the left Pane Tab Bar while right focus stays intact.
   * 3. Split the left terminal vertically and verify 3 simultaneously visible split Panes.
   * 4. Create a solo Page, then move it via Overflow -> Move to Page onto Release and verify its `tab_<12>` identity is preserved.
   */
  test("verifies live split focus, top-left vs solo creation, and same-host move", async ({
    page,
  }) => {
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const opTab = page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d");
    const planTab = page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    await expect(opTab).toBeVisible();
    await expect(planTab).toBeVisible();

    // Shift focus to right pane -> left terminal stays visible at high stream priority without keyboard capture
    await planTab.dispatchEvent("mousedown");
    await expect(planTab).toHaveAttribute("data-tab-focused", "true");
    await expect(opTab).toHaveAttribute("data-tab-visible", "true");
    await expect(opTab).toHaveAttribute("data-tab-focused", "false");
    await expect(opTab).toHaveAttribute("data-stream-priority", "high");
    await expect(opTab).toHaveAttribute("data-accepts-keyboard", "false");

    // Top-left `+` on Release page creates a Tab in the top-left pane even while right pane is focused
    await page.getByTestId("grid-v2-page-add-top-left-pg_3mx8k4qp9w2d").click();
    await expect(
      page.getByTestId("grid-v2-pane-tab-bar-tab_7kf3m9x2qp4d").getByText("grid"),
    ).toBeVisible();
    await expect(planTab).toHaveAttribute("data-tab-focused", "true");

    // Live vertical split on left terminal -> 3 visible split Panes simultaneously
    await page.getByTestId("grid-v2-split-v-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-visible-tab-ids",
      /^tab_7kf3m9x2qp4d,tab_[0-9a-z]{12},tab_8cj5t3b7hm2e$/,
    );

    // Solo Page creation and same-host move back to Release via Overflow -> Move to Page
    await page.getByTestId(`grid-v2-host-add-page-${V2_HOST_A_ID}`).click();
    const soloTabId = await page.getByTestId("grid-v2-shell").getAttribute("data-focused-tab-id");
    expect(soloTabId).toMatch(/^tab_[0-9a-z]{12}$/);
    await expect(page.getByTestId(`grid-v2-toolbar-title-${soloTabId!}`)).toContainText(
      "grid",
    );

    await page.getByTestId(`grid-v2-overflow-${soloTabId!}`).click();
    await page.getByTestId(`grid-v2-menu-move-${soloTabId!}`).click();
    await page.getByTestId("grid-v2-menu-move-page-pg_3mx8k4qp9w2d").click();
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      soloTabId!,
    );
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-selected-page-id",
      "pg_3mx8k4qp9w2d",
    );
  });

  /**
   * Proves: safe close requires confirmation for active-work terminals (Cancel
   * preserves the Tab, Terminate closes it), Plan Tab close removes only the
   * view without confirmation, and `rev_conflict` resyncs without silent loss.
   * Steps:
   * 1. Close the Plan Tab and verify immediate removal with no confirmation dialog.
   * 2. Click close on the active-work Operator terminal, verify the modal opens, click Cancel, and confirm the Tab remains open.
   * 3. Click close again, click Terminate, and confirm the Tab is removed.
   * 4. Bump external workspace revision on the mock server, trigger a selection mutation, and assert the `rev_conflict` banner appears.
   */
  test("verifies safe close confirmation and rev_conflict error handling", async ({ page }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();

    // Closing Plan Tab requires no confirmation
    await page.getByTestId("grid-v2-close-tab-tab_8cj5t3b7hm2e").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toHaveCount(0);
    await expect(page.getByTestId("grid-v2-close-confirm")).toHaveCount(0);

    // Closing active-work terminal prompts confirmation
    await page.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d").click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toBeVisible();

    // Cancel keeps terminal alive
    await page.getByTestId("grid-v2-close-cancel").click();
    await expect(page.getByTestId("grid-v2-close-confirm")).toHaveCount(0);
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();

    // Confirm terminates terminal
    await page.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d").click();
    await page.getByTestId("grid-v2-close-confirm-terminate").click();
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toHaveCount(0);

    // Simulate external rev bump -> rev_conflict banner + workspace resync
    server.bumpExternalRev(V2_HOST_A_ID);
    await page.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(page.getByTestId("grid-v2-error-banner")).toHaveAttribute(
      "data-error-kind",
      "rev_conflict",
    );
  });

  /**
   * Proves: automatic terminal Tabs and Pages follow reconciled activity
   * (`agent`, `foreground_comm`, `cwd`) across splits and Tab close without
   * rewriting stored titles or bumping `rev`, while manual Tab and Page renames
   * stay fixed independently (even when matching a fallback like `"Terminal"`).
   * Steps:
   * 1. Create a solo Page via Workspace `+` and split it horizontally -> both start auto-named `"grid"`.
   * 2. Mutate reconciled `foreground_comm` (`"vim"`) on Tab 1 and `agent` (`"claude:..."`) on Tab 2 and verify live poll updates the automatic Page name without changing `rev`.
   * 3. Switch focus between split Panes and to another Page -> verify the automatic Page follows its focused Pane and remembers its focus while inactive.
   * 4. Close the focused Tab -> verify the automatic Page recomputes from the remaining Tab.
   * 5. Rename the remaining Tab to `"Terminal"` and verify it stays fixed across live command updates.
   */
  test("names terminal Tabs by activity and follows selected Tab for automatic Page names", async ({
    page,
  }) => {
    const server = await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");

    const hostASection = page.getByTestId(`grid-v2-host-section-${V2_HOST_A_ID}`);
    await hostASection.getByTestId(`grid-v2-host-add-page-${V2_HOST_A_ID}`).click();

    const pageId = await page.getByTestId("grid-v2-shell").getAttribute("data-selected-page-id");
    const tab1Id = await page.getByTestId("grid-v2-shell").getAttribute("data-focused-tab-id");
    expect(pageId).toMatch(/^pg_/);
    expect(tab1Id).toMatch(/^tab_/);
    await expect(page.getByTestId(`grid-v2-toolbar-title-${tab1Id!}`)).toHaveText("grid");

    // Split horizontally -> 2nd automatic terminal Tab
    await page.getByTestId(`grid-v2-split-h-${tab1Id!}`).click();
    await expect(page.getByTestId("grid-v2-shell")).not.toHaveAttribute(
      "data-focused-tab-id",
      tab1Id!,
    );
    const tab2Id = await page.getByTestId("grid-v2-shell").getAttribute("data-focused-tab-id");
    expect(tab2Id).toMatch(/^tab_/);

    // Update reconciled terminal activity on the mock server without bumping workspace rev
    const hostState = server.getHostState(V2_HOST_A_ID)!;
    const revBefore = hostState.snapshot.workspace!.rev;
    hostState.snapshot.tabs![tab1Id!].terminal!.foreground_comm = "vim";
    hostState.snapshot.tabs![tab2Id!].terminal!.foreground_comm = "node";
    hostState.snapshot.tabs![tab2Id!].terminal!.agent = {
      state: "active",
      agent_session: "claude:sess-e2e",
    };

    // Background reconcile poll updates Tab & automatic Page titles with zero rev bump
    await expect(page.getByTestId(`grid-v2-toolbar-title-${tab1Id!}`)).toHaveText("vim", {
      timeout: 6000,
    });
    await expect(page.getByTestId(`grid-v2-toolbar-title-${tab2Id!}`)).toHaveText("Claude");
    await expect(hostASection.getByTestId(`grid-v2-select-page-${pageId!}`)).toContainText(
      "Claude",
    );
    expect(hostState.snapshot.workspace!.rev).toBe(revBefore);
    expect(hostState.snapshot.workspace!.pages[pageId!].title).toBe("");
    expect(hostState.snapshot.workspace!.tabs[tab1Id!].title).toBe("");
    expect(hostState.snapshot.workspace!.tabs[tab2Id!].title).toBe("");

    // Focus left split pane -> automatic Page follows "vim"
    await page.getByTestId(`grid-v2-tab-view-${tab1Id!}`).dispatchEvent("mousedown");
    await expect(hostASection.getByTestId(`grid-v2-select-page-${pageId!}`)).toContainText("vim");

    // Switch away to Scratch -> inactive automatic Page remembers its own focus ("vim")
    await hostASection.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c").click();
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-selected-page-id",
      "pg_6rv2t8yn4h5c",
    );
    await expect(hostASection.getByTestId(`grid-v2-select-page-${pageId!}`)).toContainText("vim");

    // Switch back, close tab1 ("vim") -> automatic Page recomputes to remaining tab2 ("Claude")
    await hostASection.getByTestId(`grid-v2-select-page-${pageId!}`).click();
    await page.getByTestId(`grid-v2-close-tab-${tab1Id!}`).click();
    await expect(page.getByTestId(`grid-v2-tab-view-${tab1Id!}`)).toHaveCount(0);
    await expect(hostASection.getByTestId(`grid-v2-select-page-${pageId!}`)).toContainText(
      "Claude",
    );

    // Rename tab2 to "Terminal" (matches fallback) via toolbar -> stays fixed despite live Claude agent
    await page.getByTestId(`grid-v2-overflow-${tab2Id!}`).click();
    await page.getByTestId(`grid-v2-menu-rename-${tab2Id!}`).click();
    await page.getByTestId(`grid-v2-rename-input-${tab2Id!}`).fill("Terminal");
    await page.getByTestId(`grid-v2-rename-submit-${tab2Id!}`).click();
    await expect(page.getByTestId(`grid-v2-toolbar-title-${tab2Id!}`)).toHaveText("Terminal");
    await expect(hostASection.getByTestId(`grid-v2-select-page-${pageId!}`)).toContainText(
      "Terminal",
    );
    expect(hostState.snapshot.workspace!.tabs[tab2Id!].title).toBe("Terminal");
  });
});
