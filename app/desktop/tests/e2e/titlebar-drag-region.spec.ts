/**
 * Desktop title rows e2e: empty space in the titlebar strip (Row 1) and the
 * top bar (Row 2) moves the window, and nothing clickable is covered by the
 * drag region.
 *
 * Shared setup: `beforeEach` launches a fresh shell over a `mkdtemp` config
 * home seeded with the two-host hosts.json, on the real SPA served by the
 * rig; `afterEach` closes the app and removes the directory. The region is
 * read with `_drag-region.ts`, because Playwright's input bypasses the native
 * hit test that swallows clicks. The window keeps its default 1280px width,
 * so the tool slot is wider than its controls. The Tab test adds one Page to
 * the rig's throwaway store.
 */
import { test, expect, type ElectronApplication, type Page } from "@playwright/test";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { sweepTitleRows, type ProbePoint } from "./_drag-region";
import { allocateFreePort, createGridWorkspaceViaApi, seedBundledHostsFile } from "./_bundled-two-hosts";
import { findPage, hostOrigins, launchShell, pageByOrigin, seedHosts } from "./_shell";

const READY_TIMEOUT = process.env.CI ? 20_000 : 10_000;

let app: ElectronApplication;
let configHome: string;
let page: Page;

const describePoints = (points: ProbePoint[]) => points.slice(0, 5).map((p) => `${p.x},${p.y} ${p.hit} ${p.target}`);

/** Every empty point drags, every control, island and overlay point does not,
 *  and no drag box reaches the stage below. */
async function expectRestingRegion(): Promise<ProbePoint[]> {
  const { points, dragBottom, headerBottom } = await sweepTitleRows(page);
  expect(describePoints(points.filter((p) => p.hit !== "empty" && p.drags))).toEqual([]);
  expect(describePoints(points.filter((p) => p.hit === "empty" && !p.drags))).toEqual([]);
  expect(dragBottom).toBeLessThanOrEqual(headerBottom);
  return points;
}

/** With an overlay open, Row 2 and the tool slot take clicks everywhere, and
 *  the overlay itself is never covered. */
async function expectOverlayRegion(): Promise<void> {
  await expect(async () => {
    const { points } = await sweepTitleRows(page);
    const covered = points.filter((p) => p.drags && (p.row === 2 || p.inToolSlot));
    expect(describePoints(covered)).toEqual([]);
  }).toPass({ timeout: READY_TIMEOUT });
}

test.beforeEach(async () => {
  configHome = mkdtempSync(join(tmpdir(), "grid-desktop-drag-"));
  seedHosts(configHome);
  app = await launchShell(configHome);
  page = await pageByOrigin(app, hostOrigins().a, READY_TIMEOUT);
  await page.waitForLoadState("load");
  await page.goto(new URL("/workspace", hostOrigins().a).href);
  await expect(page.getByTestId("shell-host-square")).toHaveCount(2, { timeout: READY_TIMEOUT });
});

test.afterEach(async () => {
  await app.close();
  rmSync(configHome, { recursive: true, force: true });
});

/**
 * Proves: at rest, all empty space in both title rows moves the window, while
 * every control, the host squares and the stage below stay clickable.
 *
 * Steps:
 * 1. Sweep both rows; assert empty points drag, all others do not, and no drag
 *    box extends below the header.
 * 2. Assert the sweep covered controls and empty space in the tool slot and
 *    in Row 2, so the first step cannot pass on an empty sample.
 */
test("empty title-row space drags and controls stay clickable", async () => {
  const points = await expectRestingRegion();
  const slot = points.filter((p) => p.inToolSlot);
  expect(slot.some((p) => p.hit === "control")).toBe(true);
  expect(slot.some((p) => p.hit === "empty" && p.drags)).toBe(true);
  const row2 = points.filter((p) => p.row === 2);
  expect(row2.some((p) => p.hit !== "empty")).toBe(true);
  expect(row2.filter((p) => p.drags).length).toBeGreaterThan(row2.length / 2);
});

/**
 * Proves: with a Tab focused, its rename target and pane actions in Row 2 stay
 * clickable, and so does the rename input, while the rest of the row drags.
 *
 * Steps:
 * 1. Create a Page with one terminal Tab through the host API and open it from
 *    the Host Overview.
 * 2. Sweep the rows; assert the resting region.
 * 3. Click the heading to rename; sweep again with the input mounted.
 */
test("the Tab heading's rename target and input stay clickable", async () => {
  await createGridWorkspaceViaApi(hostOrigins().a, "drag-region", "Drag region", tmpdir());
  await page.goto(hostOrigins().a);
  await page.locator('[data-page-title="drag-region"]').first().click();
  const heading = page.getByTestId("workspace-tab-heading");
  await expect(heading).toBeVisible({ timeout: READY_TIMEOUT });
  await expectRestingRegion();

  await heading.getByRole("button", { name: /^Rename tab/ }).click();
  await expect(heading.getByRole("textbox", { name: "Tab name" })).toBeVisible();
  await expectRestingRegion();
});

/**
 * Proves: menus, the command palette and popovers that open over the title rows
 * receive clicks, and dragging returns when they close.
 *
 * Steps:
 * 1. Open the strip's overflow menu, which hangs over Row 2; assert the tool
 *    slot and Row 2 stop dragging. Close it and assert the resting region.
 * 2. Repeat with the command palette and its full-window backdrop.
 * 3. Repeat with the host details popover, which drops from the strip over
 *    Row 2.
 */
test("overlays over the title rows take clicks until they close", async () => {
  const overflow = page.locator(".rk-terminal-tools").getByRole("button", { name: /more controls/i });
  await overflow.click();
  await expect(page.getByRole("menu").first()).toBeVisible();
  await expectOverlayRegion();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);
  await expectRestingRegion();

  await page.evaluate(() => document.dispatchEvent(new CustomEvent("palette:open")));
  await expect(page.getByRole("dialog")).toBeVisible();
  await expectOverlayRegion();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expectRestingRegion();

  const nameplate = page.getByTestId("shell-nameplate").getByRole("button").first();
  await nameplate.click();
  const details = page.locator("[data-floating-ui-portal] .rk-shell-no-drag");
  await expect(details).toBeVisible();
  await expectOverlayRegion();
  await page.keyboard.press("Escape");
  await expect(details).toHaveCount(0);
  await expectRestingRegion();
});

/**
 * Proves: the packaged UI's disconnected screen renders a single draggable
 * titlebar strip (no duplicate Row 2 `<header>` chrome) that drags from all
 * its empty space while keeping its controls clickable.
 *
 * Steps:
 * 1. Replace the shell with one running the bundled UI against a loopback port
 *    nothing listens on.
 * 2. Wait for the disconnected screen; assert single-bar chrome (`data-single-bar="true"`,
 *    zero `<header>` rows) and assert the resting drag region on Row 1.
 */
test("the disconnected screen's title rows drag", async () => {
  await app.close();
  seedBundledHostsFile(configHome, "dead", [
    { id: "dead", name: "Dead host", url: `http://127.0.0.1:${await allocateFreePort()}` },
  ]);
  app = await launchShell(configHome, {
    args: ["--bundled-ui"],
    env: { GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1" },
  });
  page = await findPage(app, (url) => url.startsWith("grid-app://ui"), READY_TIMEOUT);
  await expect(page.getByTestId("host-recovery-title")).toHaveAttribute(
    "data-recovery-kind",
    "disconnected",
    { timeout: READY_TIMEOUT },
  );
  await expect(page.getByTestId("shell-titlebar-strip")).toHaveAttribute("data-single-bar", "true");
  await expect(page.locator("header")).toHaveCount(0);
  const points = await expectRestingRegion();
  expect(points.some((p) => p.row === 1 && p.drags)).toBe(true);
});
