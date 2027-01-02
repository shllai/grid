/**
 * Demo: Ephemeral client-local Settings tab (`just demo client-settings-tab`).
 *
 * Covers both desktop (1280×800) and mobile (375×812) viewports:
 * - Offline `?settings=general` deep link on `/__grid-v2?hosts=0`: disabled &
 *   explained Host scope picker, offline notice on host-scoped sections, and
 *   fully functional App-scoped sections (`Appearance`, `Shortcuts`, `Hosts`).
 * - Online multi-host `/__grid-v2`: opening Settings inline (zero modal dialog),
 *   splitting beside a live Terminal pane with interactive ComposeStrip, and
 *   switching the Host scope picker between connected hosts.
 */

import { V2_HOST_A_ID, V2_HOST_B_ID, installGridV2RouteMock } from "../e2e/_grid-v2-mock";
import { beat, expect, test } from "./_demo";

test("ephemeral client-local Settings tab — offline, online Host scope picker, and split-beside Terminal", async ({
  page,
}, testInfo) => {
  const isMobile = testInfo.project.name === "mobile";

  // 1. Offline zero-host shell -> open client-local Settings tab
  await page.goto("/__grid-v2?hosts=0");
  await expect(page.getByTestId("grid-v2-client-view-welcome")).toBeVisible({
    timeout: 15_000,
  });
  await beat(page, 400);
  if (isMobile) {
    await page.getByLabel("Toggle navigation").click();
    await expect(page.getByTestId("grid-v2-sidebar-zero-hosts")).toBeVisible();
    await beat(page, 300);
  }
  await page.getByTestId("grid-v2-nav-settings").click();
  const settingsView = page.getByTestId("grid-v2-client-view-settings");
  await expect(settingsView).toBeVisible({ timeout: 15_000 });
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(settingsView.getByTestId("settings-host-scope-picker")).toBeDisabled();
  await expect(settingsView.getByTestId("settings-host-offline-notice")).toBeVisible();
  await beat(page, 700);

  // App-scoped Appearance works offline
  await settingsView.getByRole("tab", { name: "Appearance" }).click();
  await settingsView.getByTestId("theme-picker-trigger").click();
  await beat(page, 400);
  await settingsView.getByRole("option", { name: /Dracula/i }).click();
  await beat(page, 500);

  // App-scoped Hosts works offline
  await settingsView.getByRole("tab", { name: "Hosts" }).click();
  await expect(settingsView.getByTestId("settings-remote-panel")).toBeVisible();
  await beat(page, 500);

  if (!isMobile) {
    // 2. Online multi-host stage: split Settings beside live Terminal + switch Host scope
    await installGridV2RouteMock(page);
    await page.goto("/__grid-v2");
    await expect(page.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-host-id",
      V2_HOST_A_ID,
      { timeout: 15_000 },
    );
    await expect(page.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeVisible();
    await beat(page, 400);

    // Open client-local Settings tab via sidebar
    await page.getByTestId("grid-v2-nav-settings").click();
    await expect(settingsView).toBeVisible();
    await beat(page, 400);

    // Split Settings side-by-side with live Terminal pane
    await page.getByTestId("grid-v2-client-toggle-split").click();
    await expect(page.getByTestId("grid-v2-client-split-layout")).toBeVisible();
    await page.getByTestId("compose-strip-input").fill("live terminal beside client-local Settings");
    await beat(page, 600);

    // Switch Host scope picker from Host A to Host B
    const scopePicker = settingsView.getByTestId("settings-host-scope-picker");
    await expect(scopePicker).toBeEnabled();
    await scopePicker.selectOption(V2_HOST_B_ID);
    await expect(scopePicker).toHaveValue(V2_HOST_B_ID);
    await beat(page, 700);

    // Close Settings tab cleanly -> full host stage restored
    await page.getByTestId("grid-v2-client-toolbar-close-client:settings").click();
    await expect(settingsView).toHaveCount(0);
    await beat(page, 500);
  } else {
    // Mobile: verify Shortcuts tab scrolls cleanly and close Settings
    await settingsView.getByRole("tab", { name: "Shortcuts" }).click();
    await expect(settingsView.getByTestId("settings-shortcuts-panel")).toBeVisible();
    await beat(page, 600);
    await page.getByTestId("grid-v2-client-toolbar-close-client:settings").click();
    await expect(settingsView).toHaveCount(0);
    await beat(page, 400);
  }
});
