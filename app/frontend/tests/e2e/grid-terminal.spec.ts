import { expect, test, type Page } from "@playwright/test";
import { createHarnessTerminalRig, type HarnessTerminalRig } from "./_gmux";

/**
 * End-to-end verification of the `<GridTerminal>` renderer, HMXP v1 client,
 * shared GPU glyph-atlas engine, and full interaction inventory wired directly
 * to the single host `gmuxd` engine via `/ws/grid/terminals`.
 *
 * Shared setup:
 * - `beforeEach` creates a disposable Grid workspace on the rig's live `gridd`
 *   which lazily manages the single host `gmuxd` under `$XDG_STATE_HOME/grid/mux`.
 * - `afterEach` deletes the workspace (`force: true`) and cleans temp scripts.
 * - Tests navigate to the dev-only `/__grid-terminal` harness route with
 *   public surface targets (`t=sfc_...`), collecting any uncaught `pageerror`
 *   exceptions to guarantee zero runtime errors.
 */

let rig: HarnessTerminalRig;

test.beforeEach(async ({ request }) => {
  rig = await createHarnessTerminalRig(request, "e2e-term");
});

test.afterEach(async () => {
  await rig?.cleanup();
});

async function gotoHarness(
  page: Page,
  query: Record<string, string>,
): Promise<string[]> {
  const errors: string[] = [];
  page.on("pageerror", (err) => errors.push(err.message));
  page.on("console", (msg) => {
    if (msg.type() === "error") errors.push(msg.text());
  });
  const params = new URLSearchParams(query);
  await page.goto(`/__grid-terminal?${params.toString()}`);
  await expect(page.getByTestId("grid-terminal-harness")).toBeVisible();
  return errors;
}

test.describe("Grid Terminal Renderer (real gmuxd)", () => {
  /**
   * Proves: Multiple mounted `<GridTerminal>` panes share at most one GPU
   * context while faithfully rendering truecolor ANSI, wide CJK, color emoji,
   * cursor shapes, ?2026 synchronized output, and reactive theme switching.
   *
   * Steps:
   * 1. Create two scripted terminals and mount them on `/__grid-terminal`.
   * 2. Wait for both panes to connect as interactive owners.
   * 3. Emit ANSI truecolor, wide CJK, ZWJ emoji, cursor-shape DECSCUSR, and
   *    ?2026 synchronized output into terminal 1 and marker text into terminal 2.
   * 4. Assert the accessible layers show the rendered text, diagnostics report
   *    at most 1 WebGL context across 2 panes, and switching dark/light theme
   *    changes the terminal background style immediately with zero page errors.
   */
  test("renders truecolor, wide CJK, emoji, ?2026 sync output, and shares 1 GPU context", async ({
    page,
  }) => {
    const s1 = await rig.createScriptedTerminal({ cols: 80, rows: 24 });
    const s2 = await rig.createScriptedTerminal({ cols: 80, rows: 24 });
    const t1 = s1.target;
    const t2 = s2.target;

    const errors = await gotoHarness(page, { t: `${t1},${t2}` });

    const term0 = page.getByTestId("grid-terminal-0");
    const term1 = page.getByTestId("grid-terminal-1");
    await expect(term0).toHaveAttribute("data-is-owner", "true");
    await expect(term1).toHaveAttribute("data-is-owner", "true");

    s1.runScript(
      `printf '\\033[38;2;255;120;40mTRUECOLOR\\033[0m 中文 🚀 \\033[6 q\\033[?2026hSYNC_OK\\033[?2026l\\r\\n'`,
    );
    s2.runScript(`printf 'PANE_TWO_ALIVE\\r\\n'`);

    await expect(term0.getByTestId("grid-accessible-layer")).toContainText("SYNC_OK");
    await expect(term0.getByTestId("grid-accessible-layer")).toContainText("中文");
    await expect(term1.getByTestId("grid-accessible-layer")).toContainText("PANE_TWO_ALIVE");

    const diag = await page.evaluate(() => window.__rkGridRenderer);
    expect(diag).toBeTruthy();
    expect(diag!.paneCount).toBe(2);
    expect(diag!.webglContextCount).toBeLessThanOrEqual(1);

    // Switch theme dark <-> light and verify container background updates
    await page.getByTestId("harness-theme-select").selectOption("default-dark");
    const bgDark = await term0.evaluate((el) => getComputedStyle(el).backgroundColor);
    await page.getByTestId("harness-theme-select").selectOption("default-light");
    const bgLight = await term0.evaluate((el) => getComputedStyle(el).backgroundColor);
    expect(bgLight).not.toBe(bgDark);

    await page.getByTestId("harness-theme-select").selectOption("default-dark");
    expect(errors).toEqual([]);
  });

  /**
   * Proves: Ordered terminal events (bell, OSC 9;4 progress, OSC 52 clipboard
   * consent, OSC 8 hyperlinks) execute safely without silent clipboard writes,
   * block unsafe `javascript:` URLs, and never duplicate across resync/replay.
   *
   * Steps:
   * 1. Create a fresh scripted terminal and mount it in `/__grid-terminal`.
   * 2. Emit bell, OSC 9;4 progress (65%), OSC 52 clipboard write, and an unsafe
   *    `javascript:alert(1)` OSC 8 link.
   * 3. Assert bell count is 1, progress bar reads 65%, and OSC 52 prompts for
   *    explicit consent without silently touching the clipboard.
   * 4. Click `Allow once` to verify controlled clipboard write; hover/click the
   *    unsafe link to verify it is blocked without calling `window.open`.
   */
  test("enforces OSC 52 consent, blocks unsafe OSC 8 URLs, and tracks OSC 9;4 progress", async ({
    page,
    context,
  }) => {
    await context.grantPermissions(["clipboard-read", "clipboard-write"]);
    const s = await rig.createScriptedTerminal({ cols: 80, rows: 24 });
    const tid = s.target;
    const errors = await gotoHarness(page, { t: tid });

    const term = page.getByTestId("grid-terminal-0");
    await expect(term).toHaveAttribute("data-is-owner", "true");

    await page.evaluate(() => {
      (window as unknown as { __openedUrls?: string[] }).__openedUrls = [];
      window.open = ((url?: string | URL) => {
        (window as unknown as { __openedUrls: string[] }).__openedUrls.push(String(url));
        return null;
      }) as typeof window.open;
    });

    const b64Payload = Buffer.from("safe-copy-token").toString("base64");
    s.runScript(
      `printf '\\007\\033]9;4;1;65\\007\\033]52;c;${b64Payload}\\007\\033]8;;https://example.com/docs\\007SAFE_LINK\\033]8;;\\007 \\033]8;;javascript:alert(1)\\007EVIL_LINK\\033]8;;\\007\\r\\n'`,
    );

    await expect(page.getByTestId("harness-diagnostics")).toHaveAttribute("data-bell-count", "1");
    await expect(term.getByTestId("grid-terminal-progress")).toHaveAttribute(
      "data-progress-value",
      "65",
    );

    // OSC 52 consent prompt appears; allow once writes clipboard
    const consentBar = term.getByTestId("grid-clipboard-consent-bar");
    await expect(consentBar).toBeVisible();
    await term.getByTestId("grid-clipboard-allow-once").click();
    await expect(consentBar).toBeHidden();
    const clipText = await page.evaluate(() => navigator.clipboard.readText());
    expect(clipText).toBe("safe-copy-token");

    // Hover and click SAFE_LINK -> opens safely via window.open; EVIL_LINK -> blocked
    await expect(term.getByTestId("grid-accessible-layer")).toContainText("EVIL_LINK");
    const vp = term.getByTestId("grid-terminal-viewport");
    const box = await vp.boundingBox();
    expect(box).not.toBeNull();
    const linkRow = await term.getByTestId("grid-accessible-layer").evaluate((el) => {
      const children = Array.from(el.children);
      return children.findIndex((c) => c.textContent?.includes("EVIL_LINK"));
    });
    expect(linkRow).toBeGreaterThanOrEqual(0);
    // Click SAFE_LINK at col ~1
    await page.mouse.move(box!.x + 12, box!.y + linkRow * 17 + 8);
    await expect(term.getByTestId("terminal-link-card")).toBeVisible();
    await page.mouse.click(box!.x + 12, box!.y + linkRow * 17 + 8);
    const openedAfterSafe = await page.evaluate(
      () => (window as unknown as { __openedUrls: string[] }).__openedUrls,
    );
    expect(openedAfterSafe).toEqual(["https://example.com/docs"]);

    // Hover and click EVIL_LINK at col ~12 (after "SAFE_LINK ") -> blocked, no new window.open
    await page.mouse.move(box!.x + 100, box!.y + linkRow * 17 + 8);
    await expect(term.getByTestId("grid-blocked-link-badge")).toBeVisible();
    await page.mouse.click(box!.x + 100, box!.y + linkRow * 17 + 8);
    await expect(term.getByTestId("grid-blocked-link-toast")).toBeVisible();
    const openedAfterEvil = await page.evaluate(
      () => (window as unknown as { __openedUrls: string[] }).__openedUrls,
    );
    expect(openedAfterEvil).toEqual(["https://example.com/docs"]);

    // Verify re-mounting / resyncing the same terminal does NOT replay historical bell or OSC 52
    await page.reload();
    await expect(page.getByTestId("grid-terminal-0")).toHaveAttribute("data-is-owner", "true");
    await expect(page.getByTestId("harness-diagnostics")).toHaveAttribute("data-bell-count", "0");
    await expect(
      page.getByTestId("grid-terminal-0").getByTestId("grid-clipboard-consent-bar"),
    ).toBeHidden();
    expect(errors).toEqual([]);
  });

  /**
   * Proves: Multi-pane target switching isolates sibling panes, observers never
   * send resize or input frames, and clicking `Take control` transfers
   * authoritative ownership cleanly across two live browser viewers.
   *
   * Steps:
   * 1. Create 3 terminals and open Page A with two panes (`t1,t2`); switch pane 0
   *    to `t3` while asserting pane 1 continues rendering `t2` undisturbed.
   * 2. Open Page B in a second browser context observing `t3` (`readOnly=1`).
   * 3. Assert Page B displays `Observing · Read-only` and typing in Page B does
   *    not alter `t3` output.
   * 4. Click `Take control` in Page B; assert Page B becomes owner and Page A
   *    transitions to `Observing · Read-only`, then type from Page B and verify
   *    the text appears in both viewers.
   */
  test("switches multi-pane targets independently and hands off owner/observer control", async ({
    page,
    browser,
  }) => {
    const s1 = await rig.createScriptedTerminal({ cols: 80, rows: 24 });
    const s2 = await rig.createScriptedTerminal({ cols: 80, rows: 24 });
    const i3 = await rig.createTerminal({ cols: 80, rows: 24, argv: ["/bin/sh"] });
    const t1 = s1.target;
    const t2 = s2.target;
    const t3 = i3.target;

    const errors = await gotoHarness(page, { t: `${t1},${t2}` });

    const term0 = page.getByTestId("grid-terminal-0");
    const term1 = page.getByTestId("grid-terminal-1");
    await expect(term0).toHaveAttribute("data-is-owner", "true");
    await expect(term1).toHaveAttribute("data-is-owner", "true");

    // Switch pane 0 -> t3
    await page.getByTestId("harness-pane-0-term-input").fill(t3);
    await page.getByTestId("harness-pane-0-switch").click();
    await expect(term0).toHaveAttribute("data-target", t3);
    await expect(term0).toHaveAttribute("data-is-owner", "true");

    s2.runScript(`printf 'STILL_ON_TWO\\r\\n'`);
    await expect(term1.getByTestId("grid-accessible-layer")).toContainText("STILL_ON_TWO");

    // Second viewer opens t3 as read-only observer
    const ctxB = await browser.newContext();
    const pageB = await ctxB.newPage();
    try {
      await gotoHarness(pageB, { t: t3, readOnly: "1" });
      const termB = pageB.getByTestId("grid-terminal-0");
      await expect(termB.getByTestId("grid-observer-pill")).toBeVisible();
      await expect(termB).toHaveAttribute("data-is-owner", "false");

      // Typing as observer does not transmit
      await termB.getByTestId("grid-terminal-viewport").click();
      await pageB.keyboard.type("echo OBSERVER_BLOCKED\n");
      await pageB.waitForTimeout(200);
      await expect(term0.getByTestId("grid-accessible-layer")).not.toContainText(
        "OBSERVER_BLOCKED",
      );

      // Explicit Take control transfers ownership to Page B and demotes Page A
      await termB.getByTestId("grid-take-control").click();
      await expect(termB).toHaveAttribute("data-is-owner", "true");
      await expect(term0).toHaveAttribute("data-is-owner", "false");
      await expect(term0.getByTestId("grid-observer-pill")).toBeVisible();

      await termB.getByTestId("grid-terminal-viewport").click();
      await pageB.keyboard.type("echo OWNER_B_WINS\n");
      await expect(term0.getByTestId("grid-accessible-layer")).toContainText("OWNER_B_WINS");
    } finally {
      await ctxB.close();
    }
    expect(errors).toEqual([]);
  });

  /**
   * Proves: Full interaction stack (keyboard typing, IME composition, paged
   * scrollback + FindBar across history + `.txt` export, default software-GL
   * Canvas2D selection under `auto`, and explicit WebGL2 context loss ->
   * Canvas2D fallback -> restore) operates end-to-end against `gmuxd`.
   *
   * Steps:
   * 1. Create a fresh interactive terminal and open it in `/__grid-terminal`
   *    with default `auto` backend; assert headless SwiftShader selects
   *    `canvas2d` with `webglContextCount === 0`.
   * 2. Type a command via keyboard and compose a CJK string via IME events.
   * 3. Generate 120 lines of output so scrollback populates, wheel-scroll up,
   *    open FindBar, search for `HIST_010`, and trigger `.txt` export download.
   * 4. Switch backend explicitly to `webgl2`, trigger `Lose WebGL` -> assert
   *    backend falls back to `canvas2d` and `contextLossCount` increments ->
   *    trigger `Restore WebGL` -> verify clean recovery with zero uncaught page errors.
   */
  test("handles keyboard, IME, paged scrollback + FindBar + export, and WebGL context loss", async ({
    page,
  }) => {
    const fresh = await rig.createTerminal({ cols: 80, rows: 24, argv: ["/bin/sh"] });
    const tid = fresh.target;
    const errors = await gotoHarness(page, { t: tid });

    const term = page.getByTestId("grid-terminal-0");
    await expect(term).toHaveAttribute("data-is-owner", "true");

    // Default "auto" skips software WebGL2 (SwiftShader) -> selects canvas2d with 0 WebGL contexts
    const diag = page.getByTestId("harness-diagnostics");
    await expect(diag).toHaveAttribute("data-backend", "canvas2d");
    await expect(diag).toHaveAttribute("data-webgl-contexts", "0");

    // Keyboard input
    await term.getByTestId("grid-terminal-viewport").click();
    await page.keyboard.type("echo KBD_OK\n");
    await expect(term.getByTestId("grid-accessible-layer")).toContainText("KBD_OK");

    // IME composition commit (bubbles: true for React root delegation)
    await page.keyboard.type("echo ");
    const ime = term.getByTestId("grid-ime-input");
    await ime.evaluate((el) => {
      el.dispatchEvent(new CompositionEvent("compositionstart", { data: "", bubbles: true }));
      el.dispatchEvent(new CompositionEvent("compositionupdate", { data: "日本語", bubbles: true }));
      el.dispatchEvent(new CompositionEvent("compositionend", { data: "日本語", bubbles: true }));
    });
    await page.keyboard.press("Enter");
    await expect(term.getByTestId("grid-accessible-layer")).toContainText("日本語");

    // Generate 120 scrollback lines directly from the shell
    await page.keyboard.type(
      `i=1; while [ "$i" -le 120 ]; do printf "HIST_%03d\\n" "$i"; i=$((i+1)); done\n`,
    );
    await expect(term.getByTestId("grid-accessible-layer")).toContainText("HIST_120");

    // Scroll up into paged scrollback
    const vp = term.getByTestId("grid-terminal-viewport");
    const box = await vp.boundingBox();
    await page.mouse.move(box!.x + 40, box!.y + 40);
    await page.mouse.wheel(0, -300);
    await expect(term.getByTestId("grid-jump-to-bottom")).toBeVisible();

    // Open FindBar and search into older scrollback
    await page.getByTestId("harness-pane-0-find").click();
    const findBar = term.getByTestId("grid-find-bar");
    await expect(findBar).toBeVisible();
    await findBar.getByLabel("Find query").fill("HIST_010");
    await expect(findBar.getByLabel("Match count")).toContainText("1/");

    // Trigger .txt transcript download
    const downloadPromise = page.waitForEvent("download");
    await term.getByTestId("grid-export-txt").click();
    const download = await downloadPromise;
    expect(download.suggestedFilename()).toMatch(/\.txt$/);

    // Explicit WebGL2 override -> context loss -> Canvas2D fallback -> Restore
    await page.getByTestId("harness-backend-select").selectOption("webgl2");
    await expect(diag).toHaveAttribute("data-backend", "webgl2");
    await page.getByTestId("harness-lose-webgl").click();
    await expect(diag).toHaveAttribute("data-backend", "canvas2d");
    await expect(diag).toHaveAttribute("data-context-losses", "1");
    await page.getByTestId("harness-restore-webgl").click();
    await expect(diag).toHaveAttribute("data-backend", "webgl2");
    await expect(diag).toHaveAttribute("data-context-losses", "1");

    expect(errors).toEqual([]);
  });

  /**
   * Proves: On a mobile viewport (375x812), the grid terminal harness renders
   * without horizontal page overflow and accepts interactive input cleanly.
   *
   * Steps:
   * 1. Create a fresh interactive terminal and resize viewport to 375x812.
   * 2. Verify document `scrollWidth <= clientWidth` (no horizontal overflow).
   * 3. Tap the terminal viewport, type a shell marker, and assert the marker
   *    renders in the accessible text layer with zero uncaught errors.
   */
  test("renders cleanly without overflow at mobile 375x812 viewport", async ({ page }) => {
    const fresh = await rig.createTerminal({ cols: 80, rows: 24, argv: ["/bin/sh"] });
    const tid = fresh.target;
    await page.setViewportSize({ width: 375, height: 812 });
    const errors = await gotoHarness(page, { t: tid });

    const term = page.getByTestId("grid-terminal-0");
    await expect(term).toHaveAttribute("data-is-owner", "true");

    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth > document.documentElement.clientWidth,
    );
    expect(overflow).toBe(false);

    await term.getByTestId("grid-terminal-viewport").click();
    await page.keyboard.type("echo MOBILE_GRID_OK\n");
    await expect(term.getByTestId("grid-accessible-layer")).toContainText("MOBILE_GRID_OK");
    expect(errors).toEqual([]);
  });

  /**
   * Proves: `<GridTerminal>` detects single-line bare URLs, soft-wrapped bare
   * URLs, and file paths (`path:line:col`), routes clicks through
   * `rk:terminal-link`, cancels activation on drag-selection over a link, and
   * steps global `terminalFontSize` on Ctrl+wheel.
   *
   * Steps:
   * 1. Create a scripted terminal and open `/__grid-terminal` with a window
   *    listener recording cancelable `rk:terminal-link` events.
   * 2. Emit a single-line bare URL, a long bare URL that wraps onto a second
   *    row, and a `src/app.tsx:42:10` file path.
   * 3. Hover the single-line bare URL -> assert `TerminalLinkCard` opens with
   *    `Web tile`; drag > 5px across it -> assert zero link events; click it ->
   *    assert internal URL event dispatched.
   * 4. Hover and click the continuation row of the wrapped URL -> assert full
   *    unwrapped URI appears in the card header and dispatches on click.
   * 5. Hover and click `src/app.tsx:42:10` -> assert `Open in Code` card and
   *    `kind: "file"` dispatch with line 42 and col 10.
   * 6. Dispatch Ctrl+wheel up/down over the viewport -> assert global font size
   *    steps up and back down with zero uncaught errors.
   */
  test("detects bare URLs (single & wrapped), file links, drag-cancels selection, and steps font on Ctrl+wheel", async ({
    page,
  }) => {
    const s = await rig.createScriptedTerminal({ cols: 60, rows: 24 });
    const errors = await gotoHarness(page, { t: s.target });

    const term = page.getByTestId("grid-terminal-0");
    await expect(term).toHaveAttribute("data-is-owner", "true");

    await page.evaluate(() => {
      (window as unknown as { __linkEvents?: unknown[] }).__linkEvents = [];
      window.addEventListener("rk:terminal-link", (ev) => {
        if (ev instanceof CustomEvent) {
          (window as unknown as { __linkEvents: unknown[] }).__linkEvents.push(ev.detail);
          ev.preventDefault();
        }
      });
    });

    const longWrappedUrl =
      "https://example.com/very/long/wrapped/path/segment/alpha/beta/gamma/delta/epsilon/zeta/eta/theta/iota/kappa/lambda/mu/nu/xi/omicron/pi/rho/sigma/tau/upsilon/phi/chi/psi/omega/wrapped-end-token";
    s.runScript(
      `printf 'BARE https://example.com/single-link\\r\\n'` +
        ` && printf 'WRAP ${longWrappedUrl}\\r\\n'` +
        ` && printf 'FILE src/app.tsx:42:10\\r\\n'`,
    );

    const acc = term.getByTestId("grid-accessible-layer");
    await expect(acc).toContainText("src/app.tsx:42:10");

    const canvas = term.getByTestId("grid-terminal-canvas");
    const canvasBox = await canvas.boundingBox();
    expect(canvasBox).not.toBeNull();

    const rowInfo = await acc.evaluate((el) => {
      const texts = Array.from(el.children).map((c) => c.textContent ?? "");
      const wrapRowStart = texts.findIndex((t) => t.includes("WRAP https://example.com/"));
      return {
        totalRows: texts.length,
        measuredCols: wrapRowStart >= 0 ? texts[wrapRowStart].length : 80,
        bareRow: texts.findIndex((t) => t.includes("https://example.com/single-link")),
        wrapRowStart,
        wrapRowCont: texts.findIndex((t) => t.includes("wrapped-end-token")),
        fileRow: texts.findIndex((t) => t.includes("src/app.tsx:42:10")),
      };
    });
    expect(rowInfo.bareRow).toBeGreaterThanOrEqual(0);
    expect(rowInfo.wrapRowStart).toBeGreaterThanOrEqual(0);
    expect(rowInfo.wrapRowCont).toBeGreaterThan(rowInfo.wrapRowStart);
    expect(rowInfo.fileRow).toBeGreaterThanOrEqual(0);

    const rowH = canvasBox!.height / Math.max(1, rowInfo.totalRows);
    const colW = canvasBox!.width / Math.max(1, rowInfo.measuredCols);
    const cellPoint = (row: number, col: number) => ({
      x: canvasBox!.x + (col + 0.5) * colW,
      y: canvasBox!.y + (row + 0.5) * rowH,
    });

    // 1. Hover single-line bare URL -> TerminalLinkCard appears
    const barePt = cellPoint(rowInfo.bareRow, 12);
    await page.mouse.move(barePt.x, barePt.y);
    await expect(term.getByTestId("terminal-link-card")).toBeVisible();
    await expect(term.getByTestId("terminal-link-open-internal")).toHaveText("Web tile");

    // Drag > 5px over the bare URL -> drag-cancel prevents link dispatch
    await page.mouse.move(barePt.x, barePt.y);
    await page.mouse.down();
    await page.mouse.move(barePt.x + 60, barePt.y, { steps: 4 });
    await page.mouse.up();
    const afterDrag = await page.evaluate(
      () => (window as unknown as { __linkEvents: unknown[] }).__linkEvents,
    );
    expect(afterDrag).toEqual([]);

    // Plain click on bare URL -> dispatches internal URL event
    await page.mouse.click(barePt.x, barePt.y);
    const afterBare = await page.evaluate(
      () => (window as unknown as { __linkEvents: unknown[] }).__linkEvents,
    );
    expect(afterBare).toHaveLength(1);
    expect(afterBare[0]).toMatchObject({
      kind: "url",
      uri: "https://example.com/single-link",
      mode: "internal",
    });

    // 2. Hover & click continuation row of wrapped bare URL -> full unwrapped URI
    const wrapPt = cellPoint(rowInfo.wrapRowCont, 4);
    await page.mouse.move(wrapPt.x, wrapPt.y);
    await expect(term.getByTestId("terminal-link-card-uri")).toContainText(longWrappedUrl);
    await page.mouse.click(wrapPt.x, wrapPt.y);
    const afterWrap = await page.evaluate(
      () => (window as unknown as { __linkEvents: unknown[] }).__linkEvents,
    );
    expect(afterWrap).toHaveLength(2);
    expect(afterWrap[1]).toMatchObject({
      kind: "url",
      uri: longWrappedUrl,
      mode: "internal",
    });

    // 3. Hover & click file-path link -> Open in Code + kind: "file"
    const filePt = cellPoint(rowInfo.fileRow, 8);
    await page.mouse.move(filePt.x, filePt.y);
    await expect(term.getByTestId("terminal-link-open-internal")).toHaveText("Open in Code");
    await expect(term.getByTestId("terminal-link-open-external")).toHaveCount(0);
    await page.mouse.click(filePt.x, filePt.y);
    const afterFile = await page.evaluate(
      () => (window as unknown as { __linkEvents: unknown[] }).__linkEvents,
    );
    expect(afterFile).toHaveLength(3);
    expect(afterFile[2]).toMatchObject({
      kind: "file",
      uri: "src/app.tsx:42:10",
      path: "src/app.tsx",
      line: 42,
      col: 10,
    });

    // 4. Ctrl+wheel steps global terminalFontSize up and back down
    const fontEl = page.getByTestId("harness-font-size");
    const fontBefore = Number.parseInt((await fontEl.textContent()) ?? "13", 10);
    const vp = term.getByTestId("grid-terminal-viewport");
    await vp.evaluate((el) => {
      el.dispatchEvent(
        new WheelEvent("wheel", { deltaY: -80, ctrlKey: true, bubbles: true, cancelable: true }),
      );
    });
    await expect(fontEl).toHaveText(`${fontBefore + 1}px`);
    await vp.evaluate((el) => {
      el.dispatchEvent(
        new WheelEvent("wheel", { deltaY: 80, ctrlKey: true, bubbles: true, cancelable: true }),
      );
    });
    await expect(fontEl).toHaveText(`${fontBefore}px`);

    expect(errors).toEqual([]);
  });

  /**
   * Proves: On a mobile coarse-pointer viewport, tapping a link in
   * `<GridTerminal>` opens the docked `TerminalLinkBar` instead of navigating
   * immediately or showing the desktop hover card, and routes the chosen action
   * through `rk:terminal-link`.
   *
   * Steps:
   * 1. Create a scripted terminal and open a touch-enabled 390x844 mobile
   *    browser context on `/__grid-terminal` with a `rk:terminal-link` listener.
   * 2. Emit a bare HTTPS URL and a `src/mobile.ts:12` file path.
   * 3. Tap the bare URL -> assert `terminal-link-bar` opens (and no immediate
   *    link dispatch occurs), then tap `Web tile` -> assert dispatch and dismiss.
   * 4. Tap the file path -> assert `terminal-link-bar-internal` reads
   *    `Open in Code` with no external button, then tap it -> assert file event.
   */
  test("opens docked TerminalLinkBar on mobile coarse-pointer tap for bare URL and file links", async ({
    browser,
  }) => {
    const s = await rig.createScriptedTerminal({ cols: 48, rows: 24 });
    const ctx = await browser.newContext({
      viewport: { width: 390, height: 844 },
      hasTouch: true,
      isMobile: true,
    });
    const page = await ctx.newPage();
    try {
      const errors = await gotoHarness(page, { t: s.target });
      const term = page.getByTestId("grid-terminal-0");
      await expect(term).toHaveAttribute("data-is-owner", "true");

      await page.evaluate(() => {
        (window as unknown as { __linkEvents?: unknown[] }).__linkEvents = [];
        window.addEventListener("rk:terminal-link", (ev) => {
          if (ev instanceof CustomEvent) {
            (window as unknown as { __linkEvents: unknown[] }).__linkEvents.push(ev.detail);
            ev.preventDefault();
          }
        });
      });

      s.runScript(
        `printf 'https://example.com/mobile\\r\\nsrc/mobile.ts:12\\r\\n'`,
      );
      const acc = term.getByTestId("grid-accessible-layer");
      await expect(acc).toContainText("src/mobile.ts:12");

      const canvas = term.getByTestId("grid-terminal-canvas");
      const canvasBox = await canvas.boundingBox();
      expect(canvasBox).not.toBeNull();
      const rowInfo = await acc.evaluate((el) => {
        const texts = Array.from(el.children).map((c) => c.textContent ?? "");
        return {
          totalRows: texts.length,
          urlRow: texts.findIndex((t) => t.includes("https://example.com/mobile")),
          fileRow: texts.findIndex((t) => t.includes("src/mobile.ts:12")),
        };
      });
      const rowH = canvasBox!.height / Math.max(1, rowInfo.totalRows);
      const colW = canvasBox!.width / 48;

      // Tap bare URL -> TerminalLinkBar opens, no immediate dispatch
      await page.touchscreen.tap(
        canvasBox!.x + 6 * colW,
        canvasBox!.y + (rowInfo.urlRow + 0.5) * rowH,
      );
      await expect(term.getByTestId("terminal-link-card")).toHaveCount(0);
      await expect(term.getByTestId("terminal-link-bar")).toBeVisible();
      await expect(term.getByTestId("terminal-link-bar-uri")).toHaveText(
        "https://example.com/mobile",
      );
      const beforeAction = await page.evaluate(
        () => (window as unknown as { __linkEvents: unknown[] }).__linkEvents,
      );
      expect(beforeAction).toEqual([]);

      await term.getByTestId("terminal-link-bar-internal").tap();
      await expect(term.getByTestId("terminal-link-bar")).toBeHidden();
      const afterUrl = await page.evaluate(
        () => (window as unknown as { __linkEvents: unknown[] }).__linkEvents,
      );
      expect(afterUrl).toHaveLength(1);
      expect(afterUrl[0]).toMatchObject({
        kind: "url",
        uri: "https://example.com/mobile",
        mode: "internal",
      });

      // Tap file path -> TerminalLinkBar shows "Open in Code" without external button
      await page.touchscreen.tap(
        canvasBox!.x + 4 * colW,
        canvasBox!.y + (rowInfo.fileRow + 0.5) * rowH,
      );
      await expect(term.getByTestId("terminal-link-bar-internal")).toHaveText("Open in Code");
      await expect(term.getByTestId("terminal-link-bar-external")).toHaveCount(0);
      await term.getByTestId("terminal-link-bar-internal").tap();
      const afterFile = await page.evaluate(
        () => (window as unknown as { __linkEvents: unknown[] }).__linkEvents,
      );
      expect(afterFile).toHaveLength(2);
      expect(afterFile[1]).toMatchObject({
        kind: "file",
        uri: "src/mobile.ts:12",
        path: "src/mobile.ts",
        line: 12,
      });

      expect(errors).toEqual([]);
    } finally {
      await ctx.close();
    }
  });
});
