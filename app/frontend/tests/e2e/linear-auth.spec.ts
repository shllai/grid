/**
 * Settings → Linear Auth Card & Multi-Org Plan Badges E2E suite.
 *
 * Shared setup: each test uses `mockLinearAuth` (`./_linear-auth-mock.ts`),
 * which intercepts `/api/linear/auth/*`, `/api/plans`, and `linear.oauth_client_id`
 * writes to `/api/settings` on top of `mockPlanDag`, and stubs `window.open`
 * so no real Linear credentials, external browser tabs, or host settings files
 * are touched. Viewports explicitly exercise desktop (1280x800) and mobile
 * (375x812) layouts.
 */
import { test, expect } from "@playwright/test";
import { openPalette } from "./_ready";
import {
  ACME_PLAN_ID,
  mockLinearAuth,
  PLAN_ID,
  PLAN_SERVER,
  sampleAcmeAccount,
  sampleShllAccount,
} from "./_linear-auth-mock";

const READY_TIMEOUT = 15_000;

test.describe("Linear Auth & Multi-Org Badges — Desktop (1280x800)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  /**
   * Proves: The Linear auth card is reachable via the `Cmd+K` Command Palette
   * (`Settings: Linear`) and `?settings=hosts/linear`, starts OAuth immediately
   * with zero setup using the built-in public PKCE app
   * (`https://shll.ai/oauth/linear/callback/`), supports cancel + error +
   * paste-callback completion + collapsed Custom OAuth app overrides, saves
   * write-only Personal API keys (clearing immediately and never persisting in
   * storage), shows per-org rate-limit headroom, and requires inline
   * confirmation before disconnecting one org.
   *
   * Steps:
   * 1. Open `/workspace/default` with zero connected Linear accounts and launch
   *    Settings → Linear through the `Cmd+K` Command Palette (`Settings: Linear`).
   * 2. Verify Custom OAuth app overrides are collapsed by default; start OAuth
   *    directly, cancel, restart, verify error handling, and complete via pasted
   *    `shll.ai` callback URL (`shllai` connected).
   * 3. Expand Custom OAuth app, save a custom Client ID and Redirect URI,
   *    verify the Custom app badge appears, then clear both fields back to null
   *    and verify the badge disappears (reset to built-in Grid app).
   * 4. Expand "Add Personal API Key", submit a write-only key to connect `acme`,
   *    and verify the password input clears immediately and the secret never
   *    appears in page text.
   * 5. Verify both accounts render in the list with their auth badges and
   *    rate-limit headroom readouts (`1,380 / 1,500` and `240 / 1,500`).
   * 6. Click Disconnect on `acme`, verify Cancel aborts cleanly, then confirm
   *    Disconnect and verify `acme` is removed and count drops to `1 connected`.
   */
  test("OAuth zero-config start/cancel/error/paste, custom app toggle, write-only API key save, rate-limit headroom, and inline-confirmed disconnect", async ({
    page,
  }) => {
    await page.addInitScript(() => {
      window.localStorage.setItem("grid-sidebar-open", "true");
    });
    const stub = await mockLinearAuth(page, { initialAccounts: [] });

    await page.goto(`/workspace/${PLAN_SERVER}`);
    await expect(page.getByTestId("grid-sidebar")).toBeVisible({ timeout: READY_TIMEOUT });

    // 1. Open Settings → Linear via Cmd+K Command Palette (Constitution §V).
    const paletteInput = await openPalette(page);
    await paletteInput.fill("Settings: Linear");
    await page.keyboard.press("Enter");

    const dialog = page.getByRole("dialog", { name: "Settings" });
    await expect(dialog).toBeVisible({ timeout: READY_TIMEOUT });
    const card = dialog.getByTestId("settings-linear-auth-card");
    await expect(card).toBeVisible();
    await expect(card.getByTestId("linear-accounts-empty")).toBeVisible();

    // 2. Zero-config OAuth start -> cancel -> restart -> error -> complete via shll.ai URL.
    await expect(card.getByTestId("linear-oauth-custom-panel")).toHaveCount(0);
    await card.getByTestId("linear-oauth-connect-btn").click();

    await expect(card.getByTestId("linear-oauth-pending")).toBeVisible();
    expect(stub.oauthStartCalls).toHaveLength(1);
    expect(stub.oauthStartCalls[0]).toEqual({});

    // Cancellation dismisses pending panel cleanly.
    await card.getByTestId("linear-oauth-cancel-btn").click();
    await expect(card.getByTestId("linear-oauth-pending")).toBeHidden();

    // Restart and test OAuth error callback handling.
    await card.getByTestId("linear-oauth-connect-btn").click();
    await expect(card.getByTestId("linear-oauth-pending")).toBeVisible();
    await card
      .getByTestId("linear-oauth-callback-input")
      .fill("https://shll.ai/oauth/linear/callback/?error=access_denied&state=st_e2e_2");
    await card.getByTestId("linear-oauth-complete-btn").click();
    await expect(card.getByRole("alert")).toContainText("access_denied");

    // 3. Complete OAuth via pasted shll.ai callback URL.
    await card
      .getByTestId("linear-oauth-callback-input")
      .fill("https://shll.ai/oauth/linear/callback/?code=auth_code_1&state=st_e2e_2");
    await card.getByTestId("linear-oauth-complete-btn").click();

    await expect(card.getByTestId("linear-oauth-pending")).toBeHidden();
    const shllRow = card.getByTestId("linear-account-row-shllai");
    await expect(shllRow).toBeVisible();
    await expect(shllRow.getByTestId("linear-account-auth-badge-shllai")).toHaveText("OAuth");
    await expect(shllRow.getByTestId("linear-account-viewer-shllai")).toHaveText("dev@shll.ai");
    await expect(shllRow.getByTestId("linear-account-expiry-shllai")).toContainText("Expires in");
    await expect(shllRow.getByTestId("linear-account-ratelimit-shllai")).toContainText("1,380 / 1,500");

    // Collapsed Custom OAuth app override saves Client ID + Redirect URI, then clears back to built-in defaults.
    await card.getByTestId("linear-oauth-custom-toggle").click();
    await expect(card.getByTestId("linear-oauth-custom-panel")).toBeVisible();
    await card.getByTestId("linear-oauth-client-id-input").fill("lin_oauth_client_demo");
    await card.getByTestId("linear-oauth-redirect-uri-input").fill("https://auth.corp.example/linear/cb");
    await card.getByTestId("linear-oauth-custom-save").click();
    await expect(card.getByTestId("linear-oauth-custom-panel")).toHaveCount(0);
    await expect(card.getByTestId("linear-custom-oauth-badge")).toHaveText("Custom app");

    await card.getByTestId("linear-oauth-custom-toggle").click();
    await expect(card.getByTestId("linear-oauth-custom-panel")).toBeVisible();
    await card.getByTestId("linear-oauth-client-id-input").fill("");
    await card.getByTestId("linear-oauth-redirect-uri-input").fill("");
    await card.getByTestId("linear-oauth-custom-save").click();
    await expect(card.getByTestId("linear-oauth-custom-panel")).toHaveCount(0);
    await expect(card.getByTestId("linear-custom-oauth-badge")).toHaveCount(0);
    await expect(card.getByTestId("linear-auth-notice")).toContainText(
      "Reset Linear OAuth to built-in Grid app.",
    );

    // 4. Secondary collapsible write-only Personal API key.
    const secret = "lin_api_e2e_secret_0123456789abcdef";
    await card.getByTestId("linear-api-key-toggle").click();
    const keyInput = card.getByTestId("linear-api-key-input");
    await expect(keyInput).toHaveAttribute("type", "password");
    await keyInput.fill(secret);
    await card.getByTestId("linear-api-key-submit").click();

    await expect(keyInput).toHaveValue("");
    const acmeRow = card.getByTestId("linear-account-row-acme");
    await expect(acmeRow).toBeVisible();
    await expect(acmeRow.getByTestId("linear-account-auth-badge-acme")).toHaveText("API key");
    await expect(acmeRow.getByTestId("linear-account-ratelimit-acme")).toContainText("240 / 1,500");
    await expect(card.getByTestId("linear-auth-count")).toHaveText("2 connected");
    expect(await card.innerText()).not.toContain(secret);

    // 5. Disconnect with inline confirm (Cancel then Confirm).
    await acmeRow.getByTestId("linear-account-disconnect-acme").click();
    await expect(acmeRow.getByTestId("linear-account-confirm-box-acme")).toBeVisible();
    await acmeRow.getByTestId("linear-account-cancel-disconnect-acme").click();
    await expect(acmeRow.getByTestId("linear-account-confirm-box-acme")).toBeHidden();
    expect(stub.removeCalls).toHaveLength(0);

    await acmeRow.getByTestId("linear-account-disconnect-acme").click();
    await acmeRow.getByTestId("linear-account-confirm-disconnect-acme").click();
    await expect(acmeRow).toBeHidden();
    await expect(card.getByTestId("linear-auth-count")).toHaveText("1 connected");
    expect(stub.removeCalls).toEqual([{ org_slug: "acme" }]);
  });

  /**
   * Proves: When >1 Linear account is connected, subtle `org_slug` pills appear
   * on desktop `PlansSection` sidebar rows, row hover flyouts, and the Plan DAG
   * header — and disappear immediately if the second account is disconnected.
   *
   * Steps:
   * 1. Open `/workspace/default` with two connected accounts (`shllai` + `acme`).
   * 2. Verify `sidebar-plan-org-<slug>` pills render for both `shllai` and
   *    `acme` rows, and hovering a row shows `plan-flyout-org-badge` on the
   *    flyout card.
   * 3. Navigate into `/plan/573761b6c268` and verify `plan-org-badge` displays
   *    `shllai` in the desktop Plan DAG header.
   * 4. Open `?settings=connections` (the backend OAuth redirect alias),
   *    disconnect `acme`, close Settings, and verify the single-org Plan DAG
   *    header and sidebar no longer show org pills.
   */
  test("multi-org badges on sidebar rows, hover flyout, and desktop Plan DAG header", async ({
    page,
  }) => {
    test.setTimeout(30_000);
    await page.addInitScript(() => {
      window.localStorage.setItem("grid-sidebar-open", "true");
    });
    await mockLinearAuth(page, {
      initialAccounts: [sampleShllAccount(), sampleAcmeAccount()],
      oauthClientIDConfigured: true,
    });

    await page.goto(`/workspace/${PLAN_SERVER}`);
    const sidebar = page.getByTestId("grid-sidebar");
    await expect(sidebar.getByTestId(`sidebar-plan-item-${PLAN_ID}`)).toBeVisible({
      timeout: READY_TIMEOUT,
    });

    // Multi-org pills on both sidebar rows.
    await expect(sidebar.getByTestId(`sidebar-plan-org-${PLAN_ID}`)).toHaveText("shllai");
    await expect(sidebar.getByTestId(`sidebar-plan-org-${ACME_PLAN_ID}`)).toHaveText("acme");

    // Hover flyout shows org pill.
    await sidebar.getByTestId(`sidebar-plan-item-${PLAN_ID}`).hover();
    await expect(page.getByTestId("plan-flyout-org-badge")).toHaveText("shllai");

    // Plan DAG header displays org pill on desktop.
    await sidebar.getByTestId(`sidebar-plan-item-${PLAN_ID}`).getByRole("link").click();
    await expect(page).toHaveURL(new RegExp(`/plan/${PLAN_ID}$`));
    await expect(page.getByTestId("plan-org-badge")).toHaveText("shllai");

    // Deep-link alias ?settings=connections lands directly on the Linear Auth Card.
    await page.goto(`/plan/${PLAN_ID}?settings=connections`);
    const dialog = page.getByRole("dialog", { name: "Settings" });
    await expect(dialog.getByTestId("settings-linear-auth-card")).toBeVisible({
      timeout: READY_TIMEOUT,
    });

    // Disconnect second account -> drops back to 1 account -> org badges disappear.
    await dialog.getByTestId("linear-account-disconnect-acme").click();
    await dialog.getByTestId("linear-account-confirm-disconnect-acme").click();
    await expect(dialog.getByTestId("linear-auth-count")).toHaveText("1 connected");

    await dialog.getByRole("button", { name: "Close settings" }).click();
    await expect(page.getByTestId("plan-org-badge")).toBeHidden();
    await expect(sidebar.getByTestId(`sidebar-plan-org-${PLAN_ID}`)).toBeHidden();
  });
});

test.describe("Linear Auth & Multi-Org Badges — Mobile (375x812)", () => {
  test.use({ viewport: { width: 375, height: 812 } });

  /**
   * Proves: On a 375x812 mobile viewport, the Settings → Linear Auth Card
   * supports multi-account viewing, write-only API key addition, and disconnect
   * without horizontal overflow, and both the mobile navigation drawer's
   * `PlansSection` and the mobile Plan DAG header render `org_slug` pills when
   * >1 Linear account is connected.
   *
   * Steps:
   * 1. Open `/workspace/default?settings=hosts/linear` at 375x812 with one
   *    connected account (`shllai`), verify no horizontal overflow, and add a
   *    second account (`acme`) via the collapsible write-only API key form.
   * 2. Close Settings, open the mobile navigation drawer, and verify both
   *    `sidebar-plan-org-<slug>` pills render cleanly inside the 375px drawer.
   * 3. Tap the `Grid Cutover` plan to open `/plan/573761b6c268` and verify
   *    `mobile-plan-org-badge` displays `shllai` with no horizontal overflow.
   */
  test("mobile Settings Linear card, drawer multi-org badges, and mobile Plan header badge without overflow", async ({
    page,
  }) => {
    await page.addInitScript(() => {
      window.localStorage.setItem("grid-sidebar-open", "false");
    });
    await mockLinearAuth(page, {
      initialAccounts: [sampleShllAccount()],
      oauthClientIDConfigured: true,
    });

    await page.goto(`/workspace/${PLAN_SERVER}?settings=hosts/linear`);
    const dialog = page.getByRole("dialog", { name: "Settings" });
    const card = dialog.getByTestId("settings-linear-auth-card");
    await expect(card).toBeVisible({ timeout: READY_TIMEOUT });
    await expect(card.getByTestId("linear-account-row-shllai")).toBeVisible();

    // Add second account via Personal API Key on mobile.
    await card.getByTestId("linear-api-key-toggle").click();
    const keyInput = card.getByTestId("linear-api-key-input");
    await keyInput.fill("lin_api_mobile_secret_1234567890");
    await card.getByTestId("linear-api-key-submit").click();
    await expect(keyInput).toHaveValue("");
    await expect(card.getByTestId("linear-account-row-acme")).toBeVisible();

    // Check zero horizontal overflow on mobile Settings dialog.
    const settingsOverflow = await page.evaluate(
      () => document.documentElement.scrollWidth > window.innerWidth,
    );
    expect(settingsOverflow).toBe(false);

    // Close Settings, open mobile drawer, verify multi-org badges.
    await dialog.getByRole("button", { name: "Close settings" }).click();
    await page.getByRole("button", { name: "Toggle navigation" }).click();
    const drawer = page.getByTestId("grid-sidebar");
    await expect(drawer.getByTestId(`sidebar-plan-org-${PLAN_ID}`)).toHaveText("shllai");
    await expect(drawer.getByTestId(`sidebar-plan-org-${ACME_PLAN_ID}`)).toHaveText("acme");

    // Navigate to Plan DAG on mobile and verify mobile org pill.
    await drawer.getByTestId(`sidebar-plan-item-${PLAN_ID}`).getByRole("link").click();
    await expect(page).toHaveURL(new RegExp(`/plan/${PLAN_ID}$`));
    await expect(page.getByTestId("mobile-plan-org-badge")).toHaveText("shllai");

    const planOverflow = await page.evaluate(
      () => document.documentElement.scrollWidth > window.innerWidth,
    );
    expect(planOverflow).toBe(false);
  });
});
