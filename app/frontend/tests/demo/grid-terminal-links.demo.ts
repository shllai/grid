/**
 * Demo: `<GridTerminal>` clickable links (OSC 8, single-line & wrapped bare
 * `http(s)://` URLs, `path:line[:col]` file paths), `TerminalLinkCard` hover
 * hysteresis, drag-cancel text selection, `Ctrl`+wheel font zoom on desktop,
 * and docked `TerminalLinkBar` on mobile (`just demo grid-terminal-links --before`).
 *
 * Shared setup:
 * - `beforeEach` creates a disposable Grid workspace on the rig's live `gridd`
 *   which lazily starts the single host `gmuxd` under `$XDG_STATE_HOME/grid/mux`.
 * - `afterEach` cleans up the workspace and scripted files.
 */
import { beat, expect, test } from "./_demo";
import { createHarnessTerminalRig, type HarnessTerminalRig } from "../e2e/_gmux";

let rig: HarnessTerminalRig;

test.beforeEach(async ({ request }) => {
  rig = await createHarnessTerminalRig(request, "demo-links");
});

test.afterEach(async () => {
  await rig?.cleanup();
});

test("grid terminal clickable links, drag-cancel, font zoom, and mobile link bar", async ({
  page,
}, testInfo) => {
  const isBefore = process.env.DEMO_VARIANT === "before";
  const isMobile = testInfo.project.name === "mobile";
  const s = await rig.createScriptedTerminal({ cols: isMobile ? 44 : 80, rows: 24 });

  await page.goto(`/__grid-terminal?t=${encodeURIComponent(s.target)}`);
  const term = page.getByTestId("grid-terminal-0");
  await expect(term).toHaveAttribute("data-is-owner", "true");

  // Intercept rk:terminal-link so demo clicks show an on-screen status banner
  // instead of navigating away from the recording.
  await page.evaluate(() => {
    const banner = document.createElement("div");
    banner.id = "demo-link-banner";
    banner.style.cssText =
      "position:fixed;top:48px;right:12px;z-index:9999;pointer-events:none;max-width:calc(100vw - 24px);" +
      "overflow:hidden;text-overflow:ellipsis;white-space:nowrap;padding:6px 10px;border-radius:6px;" +
      "background:#111827;color:#4ade80;border:1px solid #22c55e;font:12px monospace;display:none;";
    document.body.appendChild(banner);
    window.addEventListener("rk:terminal-link", (ev) => {
      if (!(ev instanceof CustomEvent)) return;
      ev.preventDefault();
      const d = ev.detail as { kind?: string; uri?: string; mode?: string };
      banner.textContent = `rk:terminal-link -> ${d.kind ?? "url"} (${d.mode ?? "file"}): ${d.uri ?? ""}`;
      banner.style.display = "block";
    });
  });

  const longWrappedUrl =
    "https://example.com/very/long/wrapped/path/segment/alpha/beta/gamma/delta/epsilon/zeta/eta/theta/iota/kappa/lambda/mu/nu/xi/omicron/pi/rho/sigma/tau/upsilon/phi/chi/psi/omega/wrapped-end";
  s.runScript(
    `printf '\\033[1;32mGridTerminal Link Parity Demo\\033[0m\\r\\n'` +
      ` && printf 'Bare URL:  https://example.com/grid-docs\\r\\n'` +
      ` && printf 'Wrapped:   ${longWrappedUrl}\\r\\n'` +
      ` && printf 'File link: src/app.tsx:42:10\\r\\n'` +
      ` && printf 'OSC 8:     \\033]8;;https://example.com/osc8-target\\007Open OSC 8 Docs\\033]8;;\\007\\r\\n'`,
  );

  const acc = term.getByTestId("grid-accessible-layer");
  await expect(acc).toContainText("Open OSC 8 Docs");
  await beat(page, 600);

  const canvas = term.getByTestId("grid-terminal-canvas");
  const canvasBox = await canvas.boundingBox();
  expect(canvasBox).not.toBeNull();

  const rowInfo = await acc.evaluate((el) => {
    const texts = Array.from(el.children).map((c) => c.textContent ?? "");
    const wrapRowStart = texts.findIndex((t) => t.includes("Wrapped:   https://"));
    return {
      totalRows: texts.length,
      measuredCols: wrapRowStart >= 0 ? texts[wrapRowStart].length : 80,
      bareRow: texts.findIndex((t) => t.includes("https://example.com/grid-docs")),
      wrapRowStart,
      wrapRowCont: texts.findIndex((t) => t.includes("wrapped-end")),
      fileRow: texts.findIndex((t) => t.includes("src/app.tsx:42:10")),
      osc8Row: texts.findIndex((t) => t.includes("Open OSC 8 Docs")),
    };
  });

  const rowH = canvasBox!.height / Math.max(1, rowInfo.totalRows);
  const colW = canvasBox!.width / Math.max(1, rowInfo.measuredCols);
  const cellPoint = (row: number, col: number) => ({
    x: canvasBox!.x + (col + 0.5) * colW,
    y: canvasBox!.y + (row + 0.5) * rowH,
  });

  if (isMobile) {
    // Mobile: tap bare URL -> docked TerminalLinkBar
    const barePt = cellPoint(rowInfo.bareRow, 14);
    await page.touchscreen.tap(barePt.x, barePt.y);
    await beat(page, 900);
    if (!isBefore) {
      await expect(term.getByTestId("terminal-link-bar")).toBeVisible();
      await term.getByTestId("terminal-link-bar-internal").tap();
      await expect(term.getByTestId("terminal-link-bar")).toBeHidden();
      await beat(page, 700);
    }

    // Mobile: tap file link -> docked TerminalLinkBar ("Open in Code")
    const filePt = cellPoint(rowInfo.fileRow, 14);
    await page.touchscreen.tap(filePt.x, filePt.y);
    await beat(page, 900);
    if (!isBefore) {
      await expect(term.getByTestId("terminal-link-bar-internal")).toHaveText("Open in Code");
      await term.getByTestId("terminal-link-bar-internal").tap();
      await beat(page, 700);
    }
    return;
  }

  // Desktop 1: Hover single-line bare URL -> TerminalLinkCard
  const barePt = cellPoint(rowInfo.bareRow, 16);
  await page.mouse.move(barePt.x, barePt.y);
  await beat(page, 800);
  if (!isBefore) {
    await expect(term.getByTestId("terminal-link-card")).toBeVisible();
  }

  // Desktop 2: Drag-select across bare URL -> drag-cancel prevents open
  await page.mouse.down();
  await page.mouse.move(barePt.x + 80, barePt.y, { steps: 5 });
  await page.mouse.up();
  await beat(page, 600);

  // Desktop 3: Click bare URL -> dispatches rk:terminal-link
  await page.mouse.click(barePt.x, barePt.y);
  await beat(page, 700);

  // Desktop 4: Hover & click wrapped bare URL on continuation row -> full unwrapped URI card
  const wrapPt = cellPoint(rowInfo.wrapRowCont, 4);
  await page.mouse.move(wrapPt.x, wrapPt.y);
  await beat(page, 900);
  if (!isBefore) {
    await expect(term.getByTestId("terminal-link-card-uri")).toContainText(longWrappedUrl);
  }
  await page.mouse.click(wrapPt.x, wrapPt.y);
  await beat(page, 700);

  // Desktop 5: Hover & click file-path link -> Open in Code
  const filePt = cellPoint(rowInfo.fileRow, 14);
  await page.mouse.move(filePt.x, filePt.y);
  await beat(page, 900);
  if (!isBefore) {
    await expect(term.getByTestId("terminal-link-open-internal")).toHaveText("Open in Code");
    await page.mouse.click(filePt.x, filePt.y);
    await beat(page, 700);
  }

  // Desktop 6: Hover & click OSC 8 hyperlink
  const oscPt = cellPoint(rowInfo.osc8Row, 14);
  await page.mouse.move(oscPt.x, oscPt.y);
  await beat(page, 800);
  if (!isBefore) {
    await expect(term.getByTestId("terminal-link-card-uri")).toContainText(
      "https://example.com/osc8-target",
    );
    await page.mouse.click(oscPt.x, oscPt.y);
    await beat(page, 700);
  }

  // Desktop 7: Ctrl+wheel font zoom up and back down
  const vp = term.getByTestId("grid-terminal-viewport");
  const fontEl = page.getByTestId("harness-font-size");
  const fontBefore = Number.parseInt((await fontEl.textContent()) ?? "13", 10);
  for (let i = 0; i < 3; i++) {
    await vp.evaluate((el) => {
      el.dispatchEvent(
        new WheelEvent("wheel", { deltaY: -50, ctrlKey: true, bubbles: true, cancelable: true }),
      );
    });
    await beat(page, 250);
  }
  if (!isBefore) {
    await expect(fontEl).toHaveText(`${fontBefore + 3}px`);
  }
  await beat(page, 600);
  for (let i = 0; i < 3; i++) {
    await vp.evaluate((el) => {
      el.dispatchEvent(
        new WheelEvent("wheel", { deltaY: 50, ctrlKey: true, bubbles: true, cancelable: true }),
      );
    });
    await beat(page, 250);
  }
  if (!isBefore) {
    await expect(fontEl).toHaveText(`${fontBefore}px`);
  }
  await beat(page, 600);
});
