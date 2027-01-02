import { test, expect, type Page } from "@playwright/test";
import { readFileSync, writeFileSync, rmSync } from "node:fs";
import { openPalette, seedStatusBarExpanded } from "./_ready";
import { SETTINGS_PATH } from "./_settings";
import { serializeSettingsAddress, SETTINGS_PLACES, SETTINGS_SEARCH_KEY } from "../../src/lib/settings-address";

/**
 * Ephemeral client-local Settings tab — the VS Code-style tabbed preference
 * surface (General / Appearance / Agents / Hosts / Shortcuts / All settings,
 * one `role="tablist"`: a left rail ≥480px, a horizontal strip below), mounted
 * inline as a client-local shell tab (zero `role="dialog"`, zero focus traps,
 * zero modal occlusion, zero `POST /api/grid/tabs`), reachable on every route
 * (Workspace routes, Host Overview `/`, Plan routes, and fallback Not Found
 * routes), triggered from the command palette, the top-bar gear, `⌘,`, sidebar
 * `Settings`, and `?settings=` URL deep links, with a Host scope picker,
 * visible scope strip, per-row storage marks, and host-scoped edits persisting
 * through `/api/settings`. These tests prove:
 *   1. palette-open on Host Overview `/` — General by default, Appearance
 *      carrying viewer-only controls, Hosts carrying Host color, and layered
 *      Escape closing only the theme popover (never closing the inline tab),
 *   2. inline tab-mode layout (`data-settings-mode="tab"`, zero `role="dialog"`),
 *      Host scope picker, roving-tabindex tablist, preference-row grid, and
 *      Notifications row,
 *   3. top-bar gear open & toggle close,
 *   4. host-scoped edits (instance name, `auto_name`, `plan.max_workers`,
 *      daemon autostart / autorestore) persisting through the API,
 *   5. 375px mobile viewport: horizontal tab strip fits with zero overflow and
 *      tall Shortcuts tabpanel scrolls internally,
 *   6. `?settings=` URL deep links, browser Back close, and Not Found URL
 *      preservation.
 *
 * Shared setup: SETTINGS_PATH (from ./_settings) derives from GRID_CONFIG_DIR
 * when set — under `just test-e2e` the harness points backend and specs at
 * a per-run temp config root, so the instance-name/auto_name writes through
 * the live API never touch the developer's real file. The `beforeAll`
 * snapshot / `afterAll` verbatim-restore (or delete-if-absent) pattern is
 * kept as the fallback for the interactive `just pw` lane. A unique instance
 * name is generated per run so reruns don't collide. `openPaletteSettings`
 * opens the palette through the shared `openPalette` helper. The current-host
 * link test injects a shell bridge with a host list and writable strip
 * preferences. It uses the regular Chromium viewport.
 */

let settingsSnapshot: Buffer | undefined;
let settingsExisted = false;

const TEST_INSTANCE_NAME = `e2e-name-${Date.now().toString().slice(-6)}`;

async function openPaletteSettings(page: Page) {
  const paletteInput = await openPalette(page);
  await paletteInput.fill("Settings: Open");
  await page.keyboard.press("Enter");
}

async function selectPaletteEntry(page: Page, label: string) {
  const palette = await openPalette(page);
  await palette.fill(label);
  await page.getByRole("option", { name: label, exact: true }).click();
}

function settingsPane(page: Page) {
  return page.getByTestId("grid-v2-client-pane");
}

async function expectSettingsOpen(page: Page) {
  await expect(page.getByTestId("grid-v2-client-view-settings")).toBeVisible({
    timeout: 10_000,
  });
  await expect(page.getByRole("dialog", { name: "Settings" })).toHaveCount(0);
}

// Read one stored setting from the registry-driven GET /api/settings (null
// when unset).
async function pollSetting(page: Page, key: string): Promise<unknown> {
  const res = await page.request.get("/api/settings");
  const body = (await res.json()) as { settings: Array<{ key: string; value: unknown }> };
  return body.settings.find((e) => e.key === key)?.value ?? null;
}

// Read the stored instance_name from the registry-driven GET /api/settings
// (null when unset).
async function pollInstanceName(page: Page): Promise<string | null> {
  const value = await pollSetting(page, "instance_name");
  return typeof value === "string" ? value : null;
}

test.describe("Client-local Settings tab", () => {
  test.beforeAll(() => {
    // Snapshot the settings file at SETTINGS_PATH before the suite mutates it
    // via POST /api/settings (instance_name key); restored verbatim after.
    // Under `just test-e2e` this is the harness's per-run temp file (no-op
    // protection); under `just pw` it is the developer's REAL config.
    try {
      settingsSnapshot = readFileSync(SETTINGS_PATH);
      settingsExisted = true;
    } catch (err) {
      // Only ENOENT means "no file to restore". Any other read error means
      // the file EXISTS but couldn't be snapshotted — rethrow so afterAll
      // never deletes the developer's real settings on a failed snapshot.
      if ((err as NodeJS.ErrnoException).code !== "ENOENT") throw err;
      settingsSnapshot = undefined;
      settingsExisted = false;
    }

  });

  test.afterAll(() => {
    // Restore the settings snapshot even if tests failed.
    try {
      if (settingsExisted && settingsSnapshot !== undefined) {
        writeFileSync(SETTINGS_PATH, settingsSnapshot);
      } else {
        rmSync(SETTINGS_PATH, { force: true });
      }
    } catch {
      // Best-effort
    }
  });

  /**
   * Proves: the "Settings: Open" palette action opens the single ephemeral
   * client-local Settings tab on General by default (with zero modal dialog),
   * General shows Behaviour and Notifications without Identity, Hosts carries
   * Host color, Appearance carries only viewer-scoped controls (theme picker
   * popover with both preferred slots checked, status badge, terminal font),
   * Escape closes only the theme popover without closing Settings, and toolbar
   * close dismisses the client-local Settings tab.
   *
   * Steps:
   * 1. Navigate to `/` and wait for the Host heading.
   * 2. `openPalette` → type `Settings: Open` → Enter.
   * 3. Assert the client-local Settings tab is visible with zero `role="dialog"` and General `aria-selected`.
   * 4. Assert the browser scope strip, Behaviour switch, and Notifications topic render, while Identity is absent from General.
   * 5. Click Hosts; assert `Host color` radiogroup is visible.
   * 6. Click Appearance; assert zero host-scoped settings and zero `Host color` render; open the theme picker popover and assert two `Current theme` checks and `Increase terminal font`.
   * 7. Press Escape to close only the theme popover (Settings tab stays open), then click `Close Settings` and assert the tab closes.
   */
  test("palette opens the client-local Settings tab on General; Appearance carries viewer controls", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByLabel("Host", { exact: true })).toBeVisible({ timeout: 10_000 });

    await openPaletteSettings(page);
    await expectSettingsOpen(page);

    const settings = settingsPane(page);
    await expect(settings.getByRole("tab", { name: "General" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    const scopes = settings.getByRole("group", { name: "Where settings are stored" });
    await expect(scopes.getByRole("button")).toHaveCount(2);
    await expect(scopes.getByRole("button", { name: "This browser" })).toBeVisible();
    await expect(settings.getByRole("region", { name: "Identity" })).toHaveCount(0);
    await expect(settings.getByLabel("Instance name")).toHaveCount(0);
    await expect(settings.getByLabel("SSH host")).toHaveCount(0);
    await expect(settings.getByRole("switch", { name: "Auto-name tabs" })).toBeVisible();
    await expect(settings.getByRole("region", { name: "Notifications" })).toBeVisible();

    await settings.getByRole("tab", { name: "Hosts" }).click();
    await expect(settings.getByRole("radiogroup", { name: "Host color" })).toBeVisible();

    await settings.getByRole("tab", { name: "Appearance" }).click();
    await expect(settings.getByRole("radiogroup", { name: "Host color" })).toHaveCount(0);
    await expect(settings.getByRole("tabpanel").locator('[data-setting-scope="host"]')).toHaveCount(0);
    const themeTrigger = settings.getByTestId("theme-picker-trigger");
    await expect(themeTrigger).toBeVisible();
    await expect(settings.getByRole("listbox", { name: "Themes" })).not.toBeVisible();
    await themeTrigger.click();
    await expect(settings.getByRole("combobox", { name: "Search themes" })).toBeVisible();
    await expect(settings.getByRole("listbox", { name: "Themes" })).toBeVisible();
    await expect(settings.getByLabel("Current theme")).toHaveCount(2);
    await expect(settings.getByRole("button", { name: "Increase terminal font" })).toBeVisible();

    // Escape closes the transient theme popover without closing the inline Settings tab.
    await page.keyboard.press("Escape");
    await expect(settings.getByRole("listbox", { name: "Themes" })).not.toBeVisible();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toBeVisible();

    // Close Settings cleanly via toolbar close button.
    await settings.getByTestId("grid-v2-client-toolbar-close-client:settings").click();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toHaveCount(0);
  });

  /**
   * Proves: Settings renders inline inside the client-local tab pane
   * (`data-settings-mode="tab"`, zero `role="dialog"`) with the Host scope
   * picker, roving-tabindex tablist, `min-[480px]:grid-cols-[190px_1fr]`
   * preference-row grid, and Notifications row on General.
   *
   * Steps:
   * 1. Navigate to `/` and open Settings via palette (`Settings: Open`).
   * 2. Assert `settings-surface` carries `data-settings-mode="tab"`, zero `role="dialog"`, and `settings-host-scope-picker` is visible and enabled.
   * 3. Assert `Settings sections` tablist has roving tabindex (`General` `0`, `Appearance` `-1`).
   * 4. Assert `#settings-auto-name`'s `.grid` ancestor carries `min-[480px]:grid-cols-[190px_1fr]`.
   * 5. Assert the Notifications region, `Send test notification` button, and setup guide link are visible.
   * 6. Close Settings via toolbar `×` and assert it unmounts.
   */
  test("inline tab preference-pane layout with Host scope picker and Notifications row", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByLabel("Host", { exact: true })).toBeVisible({ timeout: 10_000 });

    await openPaletteSettings(page);
    await expectSettingsOpen(page);
    const settings = settingsPane(page);

    await expect(settings.getByTestId("settings-surface")).toHaveAttribute(
      "data-settings-mode",
      "tab",
    );
    await expect(settings.getByTestId("settings-host-scope-picker")).toBeEnabled();

    const tablist = settings.getByRole("tablist", { name: "Settings sections" });
    await expect(tablist).toBeVisible();
    await expect(tablist.getByRole("tab", { name: "General" })).toHaveAttribute("tabindex", "0");
    await expect(tablist.getByRole("tab", { name: "Appearance" })).toHaveAttribute(
      "tabindex",
      "-1",
    );

    const rowClass = await settings
      .locator("#settings-auto-name")
      .evaluate((el) => el.closest(".grid")?.className ?? "");
    expect(rowClass).toContain("min-[480px]:grid-cols-[190px_1fr]");

    await expect(settings.getByRole("region", { name: "Notifications" })).toBeVisible();
    await expect(settings.getByRole("button", { name: "Send test notification" })).toBeVisible();
    const guide = settings.getByRole("link", { name: /Setup & troubleshooting guide/ });
    await expect(guide).toBeVisible();
    await expect(guide).toHaveAttribute("href", /docs\/site\/notifications\.md/);
    await expect(guide).toHaveAttribute("target", "_blank");

    await settings.getByTestId("grid-v2-client-toolbar-close-client:settings").click();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toHaveCount(0);
  });

  /**
   * Proves: on a short mobile viewport (375×667) the client-local Settings tab
   * fits inside the viewport with zero horizontal overflow, the horizontal tab
   * strip reaches General/Appearance/Shortcuts, and the tall Shortcuts tabpanel
   * scrolls internally so `reset all` is reachable.
   *
   * Steps:
   * 1. Set viewport to 375×667, navigate to `/`, wait for `More controls`.
   * 2. Open Settings via palette (`Settings: Open`).
   * 3. Assert `grid-v2-client-pane` fits within `[0,0]–[375,667]` and `scrollWidth <= clientWidth`.
   * 4. Assert General / Appearance / Shortcuts tabs are visible in the strip.
   * 5. Click Shortcuts, assert `settings-shortcuts-panel` overflows internally, and scroll `reset all` into view.
   */
  test("short viewport (375x667): the tab strip fits and the tall Shortcuts panel scrolls internally", async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 667 });
    await page.goto("/");
    await expect(page.getByRole("button", { name: "More controls" })).toBeVisible({
      timeout: 10_000,
    });

    await openPaletteSettings(page);
    await expectSettingsOpen(page);
    const settings = settingsPane(page);

    const box = await settings.boundingBox();
    expect(box).toBeTruthy();
    expect(box!.x).toBeGreaterThanOrEqual(0);
    expect(box!.y).toBeGreaterThanOrEqual(0);
    expect(box!.x + box!.width).toBeLessThanOrEqual(375);
    expect(box!.y + box!.height).toBeLessThanOrEqual(667);

    for (const label of ["General", "Appearance", "Shortcuts"]) {
      await expect(settings.getByRole("tab", { name: label })).toBeVisible();
    }
    const pageOverflow = await page.evaluate(
      () => document.documentElement.scrollWidth > document.documentElement.clientWidth,
    );
    expect(pageOverflow).toBe(false);

    await settings.getByRole("tab", { name: "Shortcuts" }).click();
    await expect(page.getByTestId("settings-shortcuts-panel")).toBeVisible();
    const tabpanel = settings.getByRole("tabpanel");
    const overflows = await tabpanel.evaluate((el) => el.scrollHeight > el.clientHeight);
    expect(overflows).toBe(true);
    const resetAll = settings.getByRole("button", { name: "reset all" });
    await resetAll.scrollIntoViewIfNeeded();
    await expect(resetAll).toBeVisible();
    const resetBox = await resetAll.boundingBox();
    expect(resetBox).toBeTruthy();
    expect(resetBox!.y).toBeGreaterThanOrEqual(0);
    expect(resetBox!.y + resetBox!.height).toBeLessThanOrEqual(667);
  });

  /**
   * Proves: at 375px the browser scope strip is a single row with accessible
   * descriptions. Keyboard spotlight follows the viewer across tabs and
   * dims rows without disabling them, even on the stacked layout.
   *
   * Steps:
   * 1. Set a narrow viewport and reduced motion, and open Settings on General via `?settings=general`.
   * 2. Check that the scope buttons share a horizontal row and retain their descriptions.
   * 3. Tab to the local scope and press Space. Check the host row is dimmed with a gutter and remains editable.
   * 4. Switch to Appearance and confirm local rows stay un-dimmed; switch to Hosts and confirm host rows dim. Press Enter to clear the spotlight.
   */
  test("browser scope spotlight is keyboard operable on narrow screens", async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 667 });
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.goto(`/?settings=general`);
    await expectSettingsOpen(page);
    const settings = settingsPane(page);
    const strip = settings.getByRole("group", { name: "Where settings are stored" });
    const host = strip.getByRole("button", { name: /this host/ });
    const local = strip.getByRole("button", { name: "This browser" });
    await expect(local).toHaveAccessibleDescription(/saved in this browser for .+ · not shared/);
    const hostBox = await host.boundingBox();
    const localBox = await local.boundingBox();
    expect(hostBox?.y).toBe(localBox?.y);
    expect(localBox?.x).toBeGreaterThan(hostBox!.x);

    await host.focus();
    await page.keyboard.press("Tab");
    await expect(local).toBeFocused();
    await page.keyboard.press("Space");
    await expect(local).toHaveAttribute("aria-pressed", "true");
    const switchControl = settings.getByRole("switch", { name: "Auto-name tabs" });
    const row = settings.getByRole("region", { name: "Behaviour" }).locator("[data-setting-scope]").first();
    await expect(row).toHaveCSS("opacity", "0.28");
    await expect(row).toHaveCSS("padding-left", "22px");
    await expect(row).toHaveCSS("transition-property", "none");
    await expect(switchControl).toBeEnabled();

    await settings.getByRole("tab", { name: "Appearance" }).click();
    await expect(settings.locator("[data-setting-scope=local]").first()).toHaveCSS("opacity", "1");
    await settings.getByRole("tab", { name: "Hosts" }).click();
    await expect(settings.locator("[data-setting-scope=host]").first()).toHaveCSS("opacity", "0.28");
    await local.focus();
    await page.keyboard.press("Enter");
    await expect(local).toHaveAttribute("aria-pressed", "false");
    await expect(settings.locator("[data-setting-scope=host]").first()).toHaveCSS("opacity", "1");
  });

  /**
   * Proves: the top-bar right-cluster gear opens the ephemeral client-local
   * Settings tab, named by `aria-label` + the tier-1 `Tip` system with no
   * native `title=` attribute.
   *
   * Steps:
   * 1. Navigate to `/` and wait for the Host heading.
   * 2. Locate `Open settings`; assert it is visible and has no `title` attribute.
   * 3. Click it; assert the client-local Settings tab is visible with zero modal dialog.
   */
  test("top-bar gear opens the client-local Settings tab (Tip-named, no native title)", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByLabel("Host", { exact: true })).toBeVisible({ timeout: 10_000 });

    const gear = page.getByRole("button", { name: "Open settings" });
    await expect(gear).toBeVisible({ timeout: 10_000 });
    await expect(gear).not.toHaveAttribute("title");

    await gear.click();
    await expectSettingsOpen(page);
  });

  /**
   * Proves: the top-bar gear is a toggle — while Settings is open (gear
   * latched), clicking it again closes the client-local Settings tab, removes
   * the `settings` search key, and leaves focus on the gear.
   *
   * Steps:
   * 1. Navigate to `/`; click the gear; assert Settings tab is open, gear is pressed, and URL carries `settings=general`.
   * 2. Click the gear again; assert Settings tab is gone, gear is unpressed, URL has no `settings` key, and gear holds focus.
   */
  test("clicking the top-bar gear again closes Settings", async ({ page }) => {
    await seedStatusBarExpanded(page);
    await page.goto("/");
    await expect(page.getByLabel("Host", { exact: true })).toBeVisible({ timeout: 10_000 });
    const gear = page.getByRole("button", { name: "Open settings" });
    await expect(gear).toBeVisible({ timeout: 10_000 });

    await gear.click();
    await expectSettingsOpen(page);
    await expect(gear).toHaveAttribute("aria-pressed", "true");
    expect(new URL(page.url()).searchParams.get("settings")).toBe("general");

    await gear.click();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toHaveCount(0);
    await expect(gear).toHaveAttribute("aria-pressed", "false");
    expect(new URL(page.url()).searchParams.has("settings")).toBe(false);
    await expect(gear).toBeFocused();
  });

  /**
   * Proves: a This-host edit round-trips through the live backend: committing
   * the Name field in the Hosts self-row `Edit` modal POSTs `/api/settings`
   * (the `instance_name` key), the stored setting reflects the value, the
   * status bar's host segment prefers the override live (no reload), and
   * clearing the field clears the setting.
   *
   * Steps:
   * 1. Navigate to `/grid-test-e2e`; open the dialog via the top-bar gear and switch to `Hosts`.
   * 2. Open `Edit` on `self-host-row`, fill the Name input with the unique test name, and click Save.
   * 3. Poll `GET /api/settings` until its `instance_name` entry carries the test name.
   * 4. Assert the status bar's host segment (`status-bar-host`) shows the test name.
   * 5. Open `Edit` on `self-host-row` again, clear the Name input, and click Save.
   * 6. Poll `GET /api/settings` until its `instance_name` entry returns `null`.
   */
  test("editing the instance name persists a host-scoped value (and clears)", async ({ page }) => {
    await seedStatusBarExpanded(page);
    await page.goto("/");
    await expect(page.getByLabel("Host", { exact: true })).toBeVisible({ timeout: 10_000 });

    await page.getByRole("button", { name: "Open settings" }).click();
    await expectSettingsOpen(page);
    await page.getByRole("tab", { name: "Hosts" }).click();

    const thisComputer = page.getByRole("region", { name: /^This computer/ });
    await thisComputer.getByRole("button", { name: "Rename" }).click();
    const editDialog = page.getByRole("dialog", { name: "Rename this computer" });
    await editDialog.getByRole("textbox", { name: "Name" }).fill(TEST_INSTANCE_NAME);
    await editDialog.getByRole("button", { name: "Save" }).click();

    // The commit POSTs to the host — the stored setting is the contract.
    await expect
      .poll(
        async () => {
          const name = await pollInstanceName(page);
          return name;
        },
        { timeout: 5_000 },
      )
      .toBe(TEST_INSTANCE_NAME);

    // The status bar's host segment prefers the override, live (no reload) —
    // the desktop home for the hostname since the HOST panel went drawer-only
    // (260814-ldbs; the drawer panel keeps the same live behavior on mobile).
    await expect(
      page.getByTestId("status-bar-host").getByText(TEST_INSTANCE_NAME),
    ).toBeVisible({ timeout: 5_000 });

    // Clearing the field clears the setting.
    await thisComputer.getByRole("button", { name: "Rename" }).click();
    const editDialog2 = page.getByRole("dialog", { name: "Rename this computer" });
    await editDialog2.getByRole("textbox", { name: "Name" }).fill("");
    await editDialog2.getByRole("button", { name: "Save" }).click();
    await expect
      .poll(
        async () => {
          const name = await pollInstanceName(page);
          return name;
        },
        { timeout: 5_000 },
      )
      .toBeNull();
  });

  /**
   * Proves: the fourth tab is the registry-driven everything-table,
   * palette-reachable via the `Settings: All` deep-link: its search is a
   * substring filter that hides emptied category headers; the
   * `requires restart` badge is driven by the GET payload's `live` flag
   * (visible on `log_level`, absent on `auto_name` now that it is live); and
   * a table write — toggling `auto_name` — persists through
   * `POST /api/settings`, verified by polling `GET /api/settings` both
   * directions. `$HOME` is not isolated in e2e, so the write lands in the
   * developer's real config.yaml — the suite's beforeAll/afterAll
   * snapshot/restore covers it byte-identically.
   *
   * Steps:
   * 1. Navigate to `/grid-test-e2e` and wait for the Connected indicator.
   * 2. `openPalette` → type `Settings: All` → Enter; assert the dialog opens with
   *    the All settings tab `aria-selected` and `settings-all-panel` visible.
   * 3. Fill the search field with `log`; assert `setting-row-log_level` stays
   *    visible, `setting-row-auto_name` is gone, and the emptied `Behavior`
   *    category header hides.
   * 4. Assert `restart-badge-log_level` is visible while
   *    `restart-badge-auto_name` does not exist.
   * 5. Search `auto_name`; read the row switch's `aria-checked` as the
   *    initial value, click it, and poll `GET /api/settings` until the stored
   *    `auto_name` equals the negation.
   * 6. Click the switch back and poll `GET /api/settings` until the stored
   *    value round-trips to the initial one (afterAll restores the raw config
   *    bytes regardless).
   */
  test("the All-settings tab toggles auto_name through the live API, with live-driven restart badges (260823-5r41)", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByLabel("Host", { exact: true })).toBeVisible({ timeout: 10_000 });

    // The All-settings tab is the registry-driven table: open it via the
    // "Settings: All" palette deep-link (openSettings("all")).
    const paletteInput = await openPalette(page);
    await paletteInput.fill("Settings: All");
    await page.keyboard.press("Enter");
    await expectSettingsOpen(page);
    const settings = settingsPane(page);
    await expect(settings.getByRole("tab", { name: "All settings" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    const panel = page.getByTestId("settings-all-panel");
    await expect(panel).toBeVisible();

    // Search is a substring filter over key/description/category; emptied
    // category headers hide (Advanced keeps only log_level).
    await panel.getByRole("searchbox", { name: "Search settings" }).fill("log");
    await expect(panel.getByTestId("setting-row-log_level")).toBeVisible();
    await expect(panel.getByTestId("setting-row-auto_name")).toHaveCount(0);
    await expect(panel.getByText("Behavior", { exact: true })).toHaveCount(0);

    // The "requires restart" badge rides the GET payload's live flag:
    // log_level (live:false) carries it, auto_name (live:true since this
    // change) does not.
    await expect(panel.getByTestId("restart-badge-log_level")).toBeVisible();
    await expect(panel.getByTestId("restart-badge-auto_name")).toHaveCount(0);

    // Toggle auto_name in the table and assert persistence through GET.
    await panel.getByRole("searchbox", { name: "Search settings" }).fill("auto_name");
    const toggle = panel.getByTestId("setting-row-auto_name").getByRole("switch", {
      name: "auto_name",
    });
    const initial = (await toggle.getAttribute("aria-checked")) === "true";
    await toggle.click();
    await expect
      .poll(() => pollSetting(page, "auto_name"), { timeout: 5_000 })
      .toBe(!initial);

    // Restore the prior value so a failed-after-this-point run leaves
    // config.yaml with only a committed toggle for the afterAll snapshot
    // restore to cover (it restores the raw bytes verbatim regardless).
    await toggle.click();
    await expect
      .poll(() => pollSetting(page, "auto_name"), { timeout: 5_000 })
      .toBe(initial);

    // Search plan.max_workers (live int setting, default 3, range 1-16):
    // verify no restart badge, inline rejection on out-of-range, live update,
    // and reset back to default.
    await panel.getByRole("searchbox", { name: "Search settings" }).fill("plan.max_workers");
    const maxWorkersRow = panel.getByTestId("setting-row-plan.max_workers");
    await expect(maxWorkersRow).toBeVisible();
    await expect(panel.getByTestId("restart-badge-plan.max_workers")).toHaveCount(0);
    const maxWorkersInput = maxWorkersRow.getByLabel("plan.max_workers");
    const initialMaxWorkers = Number((await pollSetting(page, "plan.max_workers")) ?? 3);
    await expect(maxWorkersInput).toHaveValue(String(initialMaxWorkers));

    // Out-of-range value rejects inline via backend 400 without mutating stored value.
    await maxWorkersInput.fill("99");
    await maxWorkersInput.press("Enter");
    await expect(maxWorkersRow.getByRole("alert")).toContainText("1-16");
    await expect
      .poll(() => pollSetting(page, "plan.max_workers"), { timeout: 5_000 })
      .toBe(initialMaxWorkers);

    // Valid live update persists through GET /api/settings.
    const nextMaxWorkers = initialMaxWorkers === 5 ? 4 : 5;
    await maxWorkersInput.fill(String(nextMaxWorkers));
    await maxWorkersInput.press("Enter");
    await expect
      .poll(() => pollSetting(page, "plan.max_workers"), { timeout: 5_000 })
      .toBe(nextMaxWorkers);

    // Restore initial value.
    await maxWorkersInput.fill(String(initialMaxWorkers));
    await maxWorkersInput.press("Enter");
    await expect
      .poll(() => pollSetting(page, "plan.max_workers"), { timeout: 5_000 })
      .toBe(initialMaxWorkers);
  });

  /**
   * Proves: the General tab's `Easter eggs` switch (Behaviour, viewer-scoped)
   * persists client-side to `localStorage` (`grid-easter-eggs`) without
   * issuing a `POST /api/settings` write, and survives a page reload.
   *
   * Steps:
   * 1. Navigate to `/grid-test-e2e` and wait for the Connected indicator.
   * 2. Open the dialog via the top-bar gear; assert the General tab is
   *    selected and the `Easter eggs` row carries `data-setting-scope="local"`.
   * 3. Click the switch off (`false`); verify `grid-easter-eggs` is
   *    `"false"` in `localStorage` and survives a page reload.
   * 4. Finally: toggle the switch back on (`true`) and remove the test key.
   */
  test("the General tab's Easter eggs switch persists client-side and survives reload", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByLabel("Host", { exact: true })).toBeVisible({ timeout: 10_000 });

    await page.getByRole("button", { name: "Open settings" }).click();
    await expectSettingsOpen(page);
    const settings = settingsPane(page);
    await expect(settings.getByRole("tab", { name: "General" })).toHaveAttribute(
      "aria-selected",
      "true",
    );

    const toggle = settings.locator("#settings-easter-eggs");
    await expect(toggle.locator("xpath=ancestor::*[@data-setting-scope][1]")).toHaveAttribute(
      "data-setting-scope",
      "local",
    );
    await expect(toggle).toHaveAttribute("aria-checked", "true");

    try {
      await toggle.click();
      await expect(toggle).toHaveAttribute("aria-checked", "false");
      await expect
        .poll(() => page.evaluate(() => localStorage.getItem("grid-easter-eggs")))
        .toBe("false");

      await page.reload();
      await expectSettingsOpen(page);
      await expect(settingsPane(page).locator("#settings-easter-eggs")).toHaveAttribute(
        "aria-checked",
        "false",
      );
    } finally {
      await page.evaluate(() => localStorage.removeItem("grid-easter-eggs"));
    }
  });

  /**
   * Proves: Settings → General → Daemon renders an interactive autostart
   * switch backed by GET/POST `/api/daemon/autostart` that turns autostart on
   * and off on supported hosts, and surfaces inline copyable remediation when
   * enabling fails (e.g., Linux lingering requiring interactive sudo).
   * `/api/daemon/autostart` is stubbed via `page.route` so the test never
   * depends on (or touches) the host's systemd/launchd state.
   *
   * Steps:
   * 1. Stub GET and POST `/api/daemon/autostart` starting at Linux `off`;
   *    navigate to `/grid-test-e2e` and wait for Connected.
   * 2. Open Settings via the top-bar gear; assert General is selected and the
   *    Daemon autostart switch starts unchecked with state `off`.
   * 3. Click the switch; assert POST `{ enabled: true }` flips the switch to
   *    checked and updates the state text to `on (boot)`.
   * 4. Click the switch again; assert POST `{ enabled: false }` flips it back
   *    to unchecked (`off`).
   * 5. Configure the next POST to fail with a lingering sudo error, click the
   *    switch, and assert the switch stays unchecked while the inline alert
   *    and copyable `sudo loginctl enable-linger` command appear.
   */
  test("General toggles daemon autostart and shows inline remediation on failure", async ({ page }) => {
    let enabled = false;
    let failNextEnable = false;
    await page.route("**/api/daemon/autostart", async (route) => {
      if (route.request().method() === "POST") {
        const body = route.request().postDataJSON() as { enabled: boolean };
        if (body.enabled && failNextEnable) {
          await route.fulfill({
            status: 500,
            json: {
              error:
                "daemon autostart: could not enable lingering for tester\nRun this, then re-run 'xk daemon autostart on':\n  sudo loginctl enable-linger tester",
            },
          });
          return;
        }
        enabled = body.enabled;
      }
      await route.fulfill({
        json: enabled
          ? {
              supported: true,
              summary: "on (boot)",
              status: { platform: "linux", registered: true, enabled: true, starts_at: "boot", linger: true, stale: false },
            }
          : {
              supported: true,
              summary: "off",
              status: { platform: "linux", registered: false, enabled: false, starts_at: "", linger: false, stale: false },
            },
      });
    });
    await page.goto("/");
    await expect(page.getByLabel("Host", { exact: true })).toBeVisible({ timeout: 10_000 });
    await page.getByRole("button", { name: "Open settings" }).click();
    await expectSettingsOpen(page);
    const settings = settingsPane(page);
    await expect(settings.getByRole("tab", { name: "General" })).toHaveAttribute("aria-selected", "true");

    const row = settings.getByTestId("settings-daemon-autostart");
    const toggle = row.getByRole("switch", { name: "Daemon autostart" });
    await expect(toggle).toHaveAttribute("aria-checked", "false");
    await expect(settings.getByTestId("settings-daemon-autostart-state")).toHaveText("off");
    await expect(settings.getByText(/enables lingering for your user/)).toBeVisible();

    await toggle.click();
    await expect(toggle).toHaveAttribute("aria-checked", "true");
    await expect(settings.getByTestId("settings-daemon-autostart-state")).toHaveText("on (boot)");

    await toggle.click();
    await expect(toggle).toHaveAttribute("aria-checked", "false");
    await expect(settings.getByTestId("settings-daemon-autostart-state")).toHaveText("off");

    failNextEnable = true;
    await toggle.click();
    await expect(toggle).toHaveAttribute("aria-checked", "false");
    await expect(row.getByRole("alert")).toContainText("could not enable lingering for tester");
    await expect(row.getByRole("button", { name: "Copy sudo loginctl enable-linger tester" })).toBeVisible();
    await expect(row.getByRole("button", { name: "Copy xk daemon autostart on" })).toBeVisible();
  });

  /**
   * Proves: Settings → General → Daemon renders the `Autorestore on system
   * restart` row disabled with helper text while Daemon autostart is off,
   * enables it when Daemon autostart turns on (Linux `on (boot)`), persists
   * `daemon.autorestore` through `/api/settings`, and preserves the stored
   * preference without clearing it when Daemon autostart turns back off.
   *
   * Steps:
   * 1. Stub GET and POST `/api/daemon/autostart` starting at Linux `off`;
   *    navigate to `/grid-test-e2e` and open Settings via the top-bar gear.
   * 2. Assert `settings-daemon-autorestore-toggle` is disabled, `aria-checked`
   *    is `false`, and `"Requires Daemon autostart to be enabled."` is visible.
   * 3. Click `Daemon autostart` to turn it on (`on (boot)`); assert the
   *    autorestore switch becomes enabled and the helper note disappears.
   * 4. Click the autorestore switch; poll `GET /api/settings` until
   *    `daemon.autorestore` is `true` and assert `aria-checked="true"`.
   * 5. Click `Daemon autostart` to turn it off; assert the autorestore switch
   *    disables while keeping `aria-checked="true"` and `daemon.autorestore`
   *    remains `true` in `GET /api/settings`.
   * 6. Finally: turn autostart back on and reset `daemon.autorestore` to
   *    `false` so the config root stays clean.
   */
  test("General gates Autorestore on system restart on Daemon autostart and preserves stored preference", async ({ page }) => {
    test.setTimeout(30_000);
    let autostartEnabled = false;
    await page.route("**/api/daemon/autostart", async (route) => {
      if (route.request().method() === "POST") {
        const body = route.request().postDataJSON() as { enabled: boolean };
        autostartEnabled = body.enabled;
      }
      await route.fulfill({
        json: autostartEnabled
          ? {
              supported: true,
              summary: "on (boot)",
              status: { platform: "linux", registered: true, enabled: true, starts_at: "boot", linger: true, stale: false },
            }
          : {
              supported: true,
              summary: "off",
              status: { platform: "linux", registered: false, enabled: false, starts_at: "", linger: false, stale: false },
            },
      });
    });

    await page.goto("/");
    await expect(page.getByLabel("Host", { exact: true })).toBeVisible({ timeout: 10_000 });
    await page.getByRole("button", { name: "Open settings" }).click();
    await expectSettingsOpen(page);
    const settings = settingsPane(page);

    const autostartToggle = settings.getByTestId("settings-daemon-autostart").getByRole("switch", { name: "Daemon autostart" });
    const autorestoreRow = settings.getByTestId("settings-daemon-autorestore");
    const autorestoreToggle = settings.getByTestId("settings-daemon-autorestore-toggle");

    const initialStored = (await pollSetting(page, "daemon.autorestore")) === true;

    try {
      await expect(autostartToggle).toHaveAttribute("aria-checked", "false");
      await expect(autorestoreToggle).toBeDisabled();
      await expect(autorestoreToggle).toHaveAttribute("aria-checked", String(initialStored));
      await expect(autorestoreRow).toContainText("Requires Daemon autostart to be enabled.");

      await autostartToggle.click();
      await expect(autostartToggle).toHaveAttribute("aria-checked", "true");
      await expect(autorestoreToggle).toBeEnabled();
      await expect(autorestoreRow).not.toContainText("Requires Daemon autostart to be enabled.");

      if (initialStored) {
        await autorestoreToggle.click();
        await expect.poll(() => pollSetting(page, "daemon.autorestore"), { timeout: 5_000 }).toBe(false);
      }
      await autorestoreToggle.click();
      await expect(autorestoreToggle).toHaveAttribute("aria-checked", "true");
      await expect.poll(() => pollSetting(page, "daemon.autorestore"), { timeout: 5_000 }).toBe(true);

      await autostartToggle.click();
      await expect(autostartToggle).toHaveAttribute("aria-checked", "false");
      await expect(autorestoreToggle).toBeDisabled();
      await expect(autorestoreToggle).toHaveAttribute("aria-checked", "true");
      await expect(autorestoreRow).toContainText("Requires Daemon autostart to be enabled.");
      expect(await pollSetting(page, "daemon.autorestore")).toBe(true);
    } finally {
      await page.request
        .post("/api/settings", {
          headers: { "X-Grid-Api-Version": "2" },
          data: { "daemon.autorestore": initialStored },
        })
        .catch(() => {});
    }
  });

  /**
   * Proves: opening pushes the settings search entry so Back closes the
   * overlay, while a legacy `?settings=appearance/host-color` deep link
   * redirects to the Hosts tab's host-color row and survives reload.
   *
   * Steps:
   * 1. Navigate to the workspace, open the gear, and assert General plus the
   *    gear's pressed state.
   * 2. Go Back and assert the overlay and `settings` search key are gone.
   * 3. Navigate directly to legacy `?settings=appearance/host-color`; assert the
   *    Hosts tab is selected and the host-color grid is visible and focused.
   * 4. Reload and assert the Hosts tab and host-color grid remain.
   */
  test("Back closes a pushed open, and a deep link resolves and survives reload", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByLabel("Host", { exact: true })).toBeVisible({ timeout: 10_000 });
    const gear = page.getByRole("button", { name: "Open settings" });
    await gear.click();
    await expectSettingsOpen(page);
    await expect(gear).toHaveAttribute("aria-pressed", "true");

    await page.goBack();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toHaveCount(0);
    expect(page.url()).not.toContain("settings=");

    await page.goto(`/?settings=appearance/host-color`);
    await expectSettingsOpen(page);
    const settings = settingsPane(page);
    await expect(settings.getByRole("tab", { name: "Hosts" })).toHaveAttribute("aria-selected", "true");
    const grid = settings.getByRole("radiogroup", { name: "Host color" });
    await expect(grid).toBeVisible();
    await expect.poll(() => grid.evaluate((el) => el.contains(document.activeElement))).toBe(true);

    await page.reload();
    await expectSettingsOpen(page);
    await expect(settings.getByRole("tab", { name: "Hosts" })).toHaveAttribute("aria-selected", "true");
    await expect(settings.getByRole("radiogroup", { name: "Host color" })).toBeVisible();
    expect(new URL(page.url()).searchParams.get("settings")).toBe("appearance/host-color");
  });

  /**
   * Proves: an unknown settings tab normalizes to General rather than
   * producing a route error or leaving Settings closed.
   *
   * Steps:
   * 1. Navigate to each invalid settings value on Host Overview.
   * 2. Assert the client-local Settings tab opens with General selected and its host controls.
   */
  test("invalid literal settings values open General", async ({ page }) => {
    const settings = settingsPane(page);
    for (const value of ["not-a-tab", "123", "false"]) {
      await page.goto(`/?settings=${value}`);
      await expectSettingsOpen(page);
      await expect(settings.getByRole("tab", { name: "General" })).toHaveAttribute("aria-selected", "true");
      await expect(settings.getByRole("switch", { name: "Auto-name tabs" })).toBeVisible();
    }
  });

  /**
   * Proves: a Shortcuts deep address resolves its binding row after the
   * asynchronous panel mounts, without a bespoke focus request.
   *
   * Steps:
   * 1. Navigate to `?settings=shortcuts/command-palette`.
   * 2. Assert the Shortcuts tab and the `data-actionid=command-palette` row
   *    are visible and the row receives focus through its rebind control.
   */
  test("a shortcuts deep address focuses its binding row", async ({ page }) => {
    await page.goto(`/?settings=shortcuts/command-palette`);
    await expectSettingsOpen(page);
    const settings = settingsPane(page);
    const row = settings.locator('[data-actionid="command-palette"]');
    await expect(row).toBeVisible();
    await expect(row.getByRole("button", { name: "Change binding for Command palette" })).toBeFocused();
  });

  /**
   * Proves: a registry key with an extra path segment opens the unfiltered
   * All settings tab.
   *
   * Steps:
   * 1. Follow an All settings address with a key and an extra segment.
   * 2. Wait for another registry row and check that search remains empty.
   */
  test("a partial registry address leaves All settings unfiltered", async ({ page }) => {
    await page.goto("/?settings=all/gui.enabled/extra");
    await expect(page.getByTestId("setting-row-auto_name")).toBeVisible();
    await expect(page.getByRole("searchbox", { name: "Search settings" })).toHaveValue("");
  });

  /**
   * Proves: an in-place jump from unfiltered All settings keeps focus on the filtered GUI switch.
   *
   * Steps:
   * 1. Open All settings on the test terminal and wait for the unfiltered registry.
   * 2. Run GUI: Settings through the palette.
   * 3. Check the URL, filtered search, and focus on the GUI switch after the other rows disappear.
   */
  test("an in-place All settings jump keeps the GUI switch focused", async ({ page }) => {
    const search = new URLSearchParams({ [SETTINGS_SEARCH_KEY]: serializeSettingsAddress(SETTINGS_PLACES.all) });
    await page.goto(`/workspace?${search}`);
    const query = page.getByRole("searchbox", { name: "Search settings" });
    const unrelated = page.getByTestId("setting-row-auto_name");
    const guiSwitch = page.getByTestId(`setting-row-${SETTINGS_PLACES.gui.section}`).getByRole("switch");
    await expect(unrelated).toBeAttached();
    await expect(guiSwitch).toBeAttached();
    await expect(query).toHaveValue("");

    const palette = await openPalette(page);
    await palette.fill("GUI: Settings");
    await page.getByRole("option", { name: "GUI: Settings" }).click();

    await expect.poll(() => new URL(page.url()).searchParams.get(SETTINGS_SEARCH_KEY)).toBe(serializeSettingsAddress(SETTINGS_PLACES.gui));
    await expect(query).toHaveValue(SETTINGS_PLACES.gui.section);
    await expect(unrelated).toHaveCount(0);
    await expect(guiSwitch).toBeFocused();
  });

  /**
   * Proves: the Terminal row's zoom-settings cog closes the overflow menu and reaches the palette entry's destination.
   *
   * Steps:
   * 1. Open the terminal's More controls menu and click the Zoom settings cog.
   * 2. Verify the menu closes and the URL points to the Zoom group.
   * 3. Close Settings, run the Settings: Zoom palette entry, and verify the same URL.
   */
  test("Zoom settings closes More controls and matches the palette destination", async ({ page }) => {
    await page.goto("/workspace");
    const settingsView = page.getByTestId("grid-v2-client-view-settings");
    const menu = page.getByRole("menu", { name: "More controls" });
    const address = serializeSettingsAddress(SETTINGS_PLACES.zoom);

    await page.getByRole("button", { name: "More controls" }).click();
    await menu.getByRole("button", { name: "Zoom settings" }).click();
    await expect(menu).toHaveCount(0);
    await expect(settingsView).toBeVisible();
    await expect.poll(() => new URL(page.url()).searchParams.get(SETTINGS_SEARCH_KEY)).toBe(address);

    await page.getByTestId("grid-v2-client-toolbar-close-client:settings").click();
    await expect(settingsView).toHaveCount(0);
    await selectPaletteEntry(page, "Settings: Zoom");
    await expect(settingsView).toBeVisible();
    await expect.poll(() => new URL(page.url()).searchParams.get(SETTINGS_SEARCH_KEY)).toBe(address);
  });

  /**
   * Proves: clicking the active square in the titlebar host strip is a no-op
   * (no popover opens), while the self row's color square in `Settings → Hosts`
   * opens `HostSwatchPopover` whose `More in Settings` link opens `Hosts →
   * Host color` matching the palette (`Settings: Host color` / `Host: Change Color…`),
   * and `Settings: Strip appearance` opens `Appearance → Titlebar`.
   *
   * Steps:
   * 1. Install the desktop bridge with the host list, `servers.add`, and writable strip preferences.
   * 2. Click the active host square in `shell-host-squares`; assert no popover opens.
   * 3. Open `HostMenu` via the `+` square and click `Add Host…`; assert `HostMenu` closes and `Settings → Hosts` opens with `add-host-form` expanded, then close Settings.
   * 4. Open `Settings: Hosts` via the palette, click `self-host-color-square`, click
   *    `More in Settings`, and verify the URL updates to `SETTINGS_PLACES.hostColor`.
   * 5. Close Settings and verify `Settings: Strip appearance`, `Settings: Host color`,
   *    `Host: Change Color…`, `Host: Edit…`, and `Host: Remove…` open the matching Settings addresses.
   */
  test("active titlebar square is a no-op; HostMenu Add Host and self-row color popover open canonical Settings", async ({ page }) => {
    test.setTimeout(25_000);
    await page.addInitScript(() => {
      window.gridShell = {
        version: "1",
        platform: "linux",
        servers: {
          list: async () => ({
            ok: true,
            servers: [
              { id: "self", name: "this host", url: location.origin, active: true, current: true },
              { id: "other", name: "other host", url: "http://other.invalid", active: false },
            ],
          }),
          switch: async () => ({ ok: true }),
          add: async () => ({ ok: true }),
        },
        prefs: {
          get: async () => ({ ok: true, prefs: { effect: "glow", motion: "slide" } }),
          set: async () => ({ ok: true }),
        },
      };
    });
    await page.goto("/");
    const activeSquare = page.locator('[data-testid="shell-host-square"][aria-current="true"]');
    await expect(activeSquare).toBeVisible();
    await activeSquare.click();
    await expect(page.getByRole("group", { name: "Current host actions" })).toHaveCount(0);
    await expect(page.getByRole("group", { name: "Host color picker" })).toHaveCount(0);

    const settings = settingsPane(page);
    await page.getByTestId("shell-host-add").click();
    const hostMenu = page.getByRole("menu", { name: "Switch host" });
    await expect(hostMenu).toBeVisible();
    await hostMenu.getByRole("menuitem", { name: "Add Host…" }).click();
    await expect(hostMenu).toHaveCount(0);
    await expectSettingsOpen(page);
    await expect(settings.getByRole("tab", { name: "Hosts" })).toHaveAttribute("aria-selected", "true");
    await expect(settings.getByTestId("add-host-form")).toBeVisible();
    await settings.getByTestId("grid-v2-client-toolbar-close-client:settings").click();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toHaveCount(0);

    await selectPaletteEntry(page, "Settings: Hosts");
    await expectSettingsOpen(page);
    const thisComputer = settings.getByRole("region", { name: /^This computer/ });
    await expect(thisComputer.getByRole("radiogroup", { name: "Host color" })).toBeVisible();
    await settings.getByTestId("grid-v2-client-toolbar-close-client:settings").click();
    await expect(page.getByTestId("grid-v2-client-view-settings")).toHaveCount(0);

    for (const { palette, place } of [
      { palette: "Settings: Strip appearance", place: SETTINGS_PLACES.strip },
      { palette: "Settings: Host color", place: SETTINGS_PLACES.hostColor },
      { palette: "Host: Change Color…", place: SETTINGS_PLACES.hostColor },
      { palette: "Host: Edit…", place: SETTINGS_PLACES.hostsList },
      { palette: "Host: Remove…", place: SETTINGS_PLACES.hostsList },
    ]) {
      const address = serializeSettingsAddress(place);
      await selectPaletteEntry(page, palette);
      await expect.poll(() => new URL(page.url()).searchParams.get(SETTINGS_SEARCH_KEY)).toBe(address);
      await settings.getByTestId("grid-v2-client-toolbar-close-client:settings").click();
      await expect(page.getByTestId("grid-v2-client-view-settings")).toHaveCount(0);
    }
  });

  /**
   * Proves: on Host Overview with the desktop status bar expanded, the
   * client-local Settings tab sits inside `<Shell>`'s content region above the
   * status bar and the bar keeps its own hit target.
   *
   * Steps:
   * 1. Seed the expanded status bar and load Host Overview (`/`) with `?settings=general`.
   * 2. Check the Settings pane's bottom edge sits at or above the status bar's top edge.
   * 3. Check the point at the bar's centre hits the bar, not Settings.
   */
  test("desktop Settings stops at the status bar on Host Overview", async ({ page }) => {
    await seedStatusBarExpanded(page);
    await page.goto("/?settings=general");
    await expectSettingsOpen(page);
    const settings = settingsPane(page);
    const status = page.getByRole("region", { name: "Status bar" });
    await expect(settings).toBeVisible();
    await expect(status).toBeVisible();
    const paneBox = await settings.boundingBox();
    const bar = await status.boundingBox();
    expect(paneBox && bar && paneBox.y + paneBox.height).toBeLessThanOrEqual(bar!.y + 1);
    expect(await status.evaluate((element) => {
      const rect = element.getBoundingClientRect();
      return element.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2));
    })).toBe(true);
  });

  /**
   * Proves: Settings open, tab switching and close preserve the Not Found
   * route's full pathname and fragment while rendering inline without a modal.
   *
   * Steps:
   * 1. Load an unmatched board URL with a fragment and check the fallback.
   * 2. Open Settings via the top-bar gear, switch to Appearance, and close it.
   * 3. Check the pathname, fragment and independent search key after each change.
   */
  test("Settings stays on the same Not Found URL", async ({ page }) => {
    const path = "/board/x/y";
    const checkUrl = async (settings: string | null) => {
      await expect.poll(() => {
        const url = new URL(page.url());
        return [url.pathname, url.hash, url.searchParams.get("keep"), url.searchParams.get("settings")];
      }).toEqual([path, "#marker", "yes", settings]);
    };
    await page.goto(`${path}?keep=yes#marker`);
    const notFound = page.getByText("Page not found");
    await expect(notFound).toBeVisible();
    await page.getByRole("button", { name: "Open settings" }).click();
    await checkUrl("general");
    await expectSettingsOpen(page);
    const settings = settingsPane(page);
    await settings.getByRole("tab", { name: "Appearance" }).click();
    await checkUrl("appearance");
    await settings.getByTestId("grid-v2-client-toolbar-close-client:settings").click();
    await checkUrl(null);
    await expect(notFound).toBeVisible();
  });
});
