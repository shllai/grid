/**
 * Grid v2 Terminal File Attachments E2E suite — real backend upload, terminal
 * drag-drop/paste, Compose drop, and attachment preview modal.
 *
 * Shared setup:
 * - `beforeAll` warms the Vite `/workspace` lazy bundle so per-test 10s budgets
 *   measure real user interactions rather than cold compilation.
 * - `beforeEach` creates a disposable Page with a live `gmuxd` terminal Tab on
 *   the rig's real `gridd` server via `POST /api/grid/pages` (using `/tmp` as
 *   a non-git cwd — zero `.uploads/` or `.gitignore` mutations). No API routes
 *   are mocked: uploads exercise the real `POST /api/grid/tabs/{tabId}/upload`
 *   endpoint and write real files into the rig's `$XDG_STATE_HOME/grid/uploads/`.
 * - `afterEach` closes the disposable Page with `confirm_active_work: true` so
 *   repeated runs leave the rig clean.
 * - Desktop tests run at 1280×800; mobile tests run at 375×812 with touch.
 */

import { deflateSync } from "node:zlib";
import { expect, test, type APIRequestContext } from "@playwright/test";

const V2_HEADERS = { "X-Grid-Api-Version": "2" };

function crc32(buf: Buffer): number {
  let c = 0xffffffff;
  for (const byte of buf) {
    c ^= byte;
    for (let k = 0; k < 8; k++) {
      c = (c >>> 1) ^ (0xedb88320 & -(c & 1));
    }
  }
  return (c ^ 0xffffffff) >>> 0;
}

function pngChunk(type: string, data: Buffer): Buffer {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length, 0);
  const typeBuf = Buffer.from(type, "ascii");
  const crcBuf = Buffer.alloc(4);
  crcBuf.writeUInt32BE(crc32(Buffer.concat([typeBuf, data])), 0);
  return Buffer.concat([len, typeBuf, data, crcBuf]);
}

/** Generate a valid RGBA PNG buffer with a visible gradient for real image previews. */
function makeTestPng(width = 160, height = 100): Buffer {
  const sig = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 6; // RGBA
  const rows: Buffer[] = [];
  for (let y = 0; y < height; y++) {
    const row = Buffer.alloc(1 + width * 4);
    row[0] = 0;
    for (let x = 0; x < width; x++) {
      const off = 1 + x * 4;
      row[off] = Math.round((x / width) * 180 + 40);
      row[off + 1] = Math.round((y / height) * 160 + 60);
      row[off + 2] = 220;
      row[off + 3] = 255;
    }
    rows.push(row);
  }
  const idat = deflateSync(Buffer.concat(rows));
  return Buffer.concat([
    sig,
    pngChunk("IHDR", ihdr),
    pngChunk("IDAT", idat),
    pngChunk("IEND", Buffer.alloc(0)),
  ]);
}

async function createLiveTerminalPage(request: APIRequestContext, label: string) {
  const wsRes = await request.get("/api/grid/workspace");
  expect(wsRes.ok()).toBe(true);
  const wsBody = (await wsRes.json()) as { workspace: { host_id: string; rev: number } };

  const pgRes = await request.post("/api/grid/pages", {
    headers: V2_HEADERS,
    data: {
      expected_rev: wsBody.workspace.rev,
      title: `${label}-${Date.now()}`,
      tab: {
        kind: "terminal",
        title: "Attach Shell",
        terminal: {
          spawn: {
            cwd: "/tmp",
            cols: 80,
            rows: 24,
            argv: ["/bin/sh"],
          },
        },
      },
    },
  });
  expect(pgRes.ok()).toBe(true);
  const pgBody = (await pgRes.json()) as {
    workspace: { host_id: string; rev: number };
    page: { id: string };
    tab: { id: string };
  };
  return {
    hostId: pgBody.workspace.host_id,
    pageId: pgBody.page.id,
    tabId: pgBody.tab.id,
  };
}

async function closePageBestEffort(request: APIRequestContext, pageId: string) {
  const wsRes = await request.get("/api/grid/workspace").catch(() => null);
  if (!wsRes || !wsRes.ok()) return;
  const wsBody = (await wsRes.json()) as { workspace?: { rev?: number } };
  if (typeof wsBody.workspace?.rev !== "number") return;
  await request
    .post(`/api/grid/pages/${encodeURIComponent(pageId)}/close`, {
      headers: V2_HEADERS,
      data: { expected_rev: wsBody.workspace.rev, confirm_active_work: true },
    })
    .catch(() => {});
}

test.describe("Grid v2 File Attachments — Desktop (1280x800)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  let createdPageId = "";
  let createdTabId = "";
  let createdHostId = "";

  test.beforeAll(async ({ browser }, testInfo) => {
    testInfo.setTimeout(30_000);
    const page = await browser.newPage();
    await page.goto("/workspace");
    await page.getByTestId("grid-v2-shell").waitFor({ state: "visible", timeout: 20_000 });
    await page.close();
  });

  test.beforeEach(async ({ request }) => {
    test.setTimeout(30_000);
    const seeded = await createLiveTerminalPage(request, "attach-desk");
    createdHostId = seeded.hostId;
    createdPageId = seeded.pageId;
    createdTabId = seeded.tabId;
  });

  test.afterEach(async ({ request }) => {
    if (createdPageId) {
      await closePageBestEffort(request, createdPageId);
      createdPageId = "";
    }
  });

  /**
   * Proves: Files can be uploaded to a live Grid v2 terminal via the Compose
   * strip file picker, dragged and dropped onto `<GridTerminal>` (with drop
   * highlight and non-interference with `application/x-grid-tab+json` drags),
   * pasted via `clipboardData.files` on the focused terminal, and dropped
   * directly onto `ComposeStrip`, persisting into `$XDG_STATE_HOME/grid/uploads/`.
   * Steps:
   * 1. Navigate to the seeded live terminal Tab on `/workspace` and confirm the Compose upload button is enabled.
   * 2. Verify an `application/x-grid-tab+json` dragover does not trigger `<GridTerminal>`'s file drop overlay.
   * 3. Drag-over and drop a Markdown file onto `<GridTerminal>`, assert the drop highlight toggles, and verify the real `/grid/uploads/` path appears in Compose.
   * 4. Paste a screenshot PNG onto the focused terminal's IME textarea and verify it uploads and attaches.
   * 5. Drop a log file directly onto `ComposeStrip` and verify it uploads and attaches.
   */
  test("attaches files via terminal drag-drop (ignoring pane drags), terminal paste, and direct Compose drop", async ({
    page,
  }) => {
    await page.goto(`/workspace/${createdHostId}/${createdTabId}`);
    const terminal = page.getByTestId(`grid-terminal-${createdTabId}`);
    await expect(terminal).toBeVisible();
    await expect(page.getByTestId("grid-v2-page-compose")).toBeVisible();
    await expect(page.getByRole("button", { name: "Upload file" })).toBeEnabled();

    const composeInput = page.getByTestId("compose-strip-input");

    // 1. application/x-grid-tab+json drag must NOT activate file drop highlight
    await terminal.evaluate((el) => {
      const dt = new DataTransfer();
      dt.setData(
        "application/x-grid-tab+json",
        JSON.stringify({ host_id: "host_111111111111", tab_id: "tab_111111111111" }),
      );
      el.dispatchEvent(new DragEvent("dragover", { bubbles: true, cancelable: true, dataTransfer: dt }));
    });
    await expect(terminal).not.toHaveAttribute("data-file-drag-over", "true");

    // 2. Drag-over & drop Markdown onto <GridTerminal>
    await terminal.evaluate((el) => {
      const dt = new DataTransfer();
      dt.items.add(new File(["# Plan\nBody"], "notes.md", { type: "text/markdown" }));
      el.dispatchEvent(new DragEvent("dragover", { bubbles: true, cancelable: true, dataTransfer: dt }));
    });
    await expect(terminal).toHaveAttribute("data-file-drag-over", "true");
    await expect(terminal.getByTestId("grid-terminal-drop-overlay")).toBeVisible();

    await terminal.evaluate((el) => {
      const dt = new DataTransfer();
      dt.items.add(new File(["# Plan\nBody"], "notes.md", { type: "text/markdown" }));
      el.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: dt }));
    });
    await expect(terminal).not.toHaveAttribute("data-file-drag-over", "true");
    await expect(composeInput).toHaveValue(/\/grid\/uploads\/\d{12}-notes\.md/);

    // 3. Paste a PNG file onto the focused terminal's IME textarea
    const pngBase64 = makeTestPng(64, 48).toString("base64");
    await terminal.getByTestId("grid-ime-input").evaluate((el, b64) => {
      const raw = atob(b64);
      const bytes = new Uint8Array(raw.length);
      for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i);
      const dt = new DataTransfer();
      dt.items.add(new File([bytes], "shot.png", { type: "image/png" }));
      el.dispatchEvent(new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData: dt }));
    }, pngBase64);
    await expect(composeInput).toHaveValue(/\/grid\/uploads\/\d{12}-shot\.png/);

    // 4. Direct Files drop onto ComposeStrip card
    await page.getByTestId("compose-strip-card").evaluate((el) => {
      const dt = new DataTransfer();
      dt.items.add(new File(["line 1\nline 2\n"], "run.log", { type: "text/plain" }));
      el.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: dt }));
    });
    await expect(composeInput).toHaveValue(/\/grid\/uploads\/\d{12}-run\.log/);
    await expect(page.getByRole("button", { name: "Preview notes.md" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Preview shot.png" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Preview run.log" })).toBeVisible();
  });

  /**
   * Proves: Clicking uploaded attachment chips in `ComposeStrip` opens the
   * preview modal for image (fit/zoom + dimensions), Markdown (Rendered/Raw
   * toggle), and binary/unknown (metadata card + Copy Path) files, while
   * clicking the hover `×` remove button removes the attachment without opening
   * the preview modal.
   * Steps:
   * 1. Upload PNG, Markdown, and binary files through the Compose file input.
   * 2. Open the PNG preview modal, verify natural dimensions (`160 × 100`) and Fit/100% zoom toggle, then close.
   * 3. Open the Markdown preview modal, verify Rendered HTML, toggle to Raw monospace text, then dismiss with Escape.
   * 4. Open the binary preview modal, verify MIME/path metadata, click Copy Path and assert clipboard write, then close.
   * 5. Hover and click `×` on the Markdown chip and assert the chip and path are removed without opening the modal.
   */
  test("previews image, Markdown (rendered/raw), and binary attachments in modal and removes via × without opening preview", async ({
    page,
  }) => {
    await page.addInitScript(() => {
      Object.defineProperty(navigator, "clipboard", {
        configurable: true,
        value: {
          writeText: async (text: string) => {
            (window as unknown as { __copiedText?: string }).__copiedText = text;
          },
        },
      });
    });

    await page.goto(`/workspace/${createdHostId}/${createdTabId}`);
    await expect(page.getByTestId("grid-v2-page-compose")).toBeVisible();

    const fileInput = page.locator('[data-testid="grid-v2-page-compose"] input[type="file"]');
    await fileInput.setInputFiles([
      {
        name: "diagram.png",
        mimeType: "image/png",
        buffer: makeTestPng(160, 100),
      },
      {
        name: "notes.md",
        mimeType: "text/markdown",
        buffer: Buffer.from("# Architecture\n\n- End-to-end **attachments**\n"),
      },
      {
        name: "artifact.bin",
        mimeType: "application/octet-stream",
        buffer: Buffer.from([0x50, 0x4b, 0x03, 0x04]),
      },
    ]);

    const composeInput = page.getByTestId("compose-strip-input");
    await expect(composeInput).toHaveValue(/artifact\.bin/);

    const modal = page.getByTestId("attachment-preview-modal");

    // Image preview: dimensions + Fit/100% zoom toggle
    await page.getByRole("button", { name: "Preview diagram.png" }).click();
    await expect(modal).toHaveAttribute("data-preview-kind", "image");
    await expect(page.getByTestId("attachment-preview-dimensions")).toContainText("160 × 100");
    await page.getByTestId("attachment-preview-zoom-toggle").click();
    await expect(page.getByTestId("attachment-preview-zoom-toggle")).toHaveText("100%");
    await page.getByRole("button", { name: "Close preview" }).click();
    await expect(modal).toHaveCount(0);

    // Markdown preview: Rendered -> Raw -> Escape dismiss
    await page.getByRole("button", { name: "Preview notes.md" }).click();
    await expect(modal).toHaveAttribute("data-preview-kind", "markdown");
    await expect(page.getByTestId("attachment-preview-markdown-rendered")).toContainText(
      "Architecture",
    );
    await page.getByTestId("attachment-preview-md-raw").click();
    await expect(page.getByTestId("attachment-preview-text")).toContainText("# Architecture");
    await page.keyboard.press("Escape");
    await expect(modal).toHaveCount(0);

    // Binary preview: metadata card + Copy Path
    await page.getByRole("button", { name: "Preview artifact.bin" }).click();
    await expect(modal).toHaveAttribute("data-preview-kind", "binary");
    await expect(page.getByTestId("attachment-preview-binary-mime")).toContainText(
      "application/octet-stream",
    );
    const uploadedBinPath = await page.getByTestId("attachment-preview-binary-path").textContent();
    expect(uploadedBinPath).toMatch(/\/grid\/uploads\/\d{12}-artifact\.bin$/);
    await page.getByTestId("attachment-preview-binary-copy-path").click();
    await expect
      .poll(() => page.evaluate(() => (window as unknown as { __copiedText?: string }).__copiedText))
      .toBe(uploadedBinPath);
    await page.getByRole("button", { name: "Close preview" }).click();
    await expect(modal).toHaveCount(0);

    // Hover × remove button removes chip & path WITHOUT opening preview modal
    await page.getByRole("button", { name: "Preview notes.md" }).hover();
    await page.getByRole("button", { name: "Remove notes.md" }).click();
    await expect(modal).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Preview notes.md" })).toHaveCount(0);
    await expect(composeInput).not.toHaveValue(/notes\.md/);
  });
});

test.describe("Grid v2 File Attachments — Mobile (375x812)", () => {
  test.use({ viewport: { width: 375, height: 812 }, hasTouch: true });

  let createdPageId = "";
  let createdTabId = "";
  let createdHostId = "";

  test.beforeEach(async ({ request }) => {
    test.setTimeout(30_000);
    const seeded = await createLiveTerminalPage(request, "attach-mob");
    createdHostId = seeded.hostId;
    createdPageId = seeded.pageId;
    createdTabId = seeded.tabId;
  });

  test.afterEach(async ({ request }) => {
    if (createdPageId) {
      await closePageBestEffort(request, createdPageId);
      createdPageId = "";
    }
  });

  /**
   * Proves: On mobile viewports, attaching a file in Grid v2 Compose uploads to
   * the real backend and opens the full-screen attachment preview modal cleanly.
   * Steps:
   * 1. Navigate to the seeded live terminal Tab on mobile (375×812).
   * 2. Upload a text file through the Compose file input and verify the path and chip appear.
   * 3. Tap the attachment chip to open the preview modal, assert monospace content renders, and dismiss it.
   */
  test("uploads and previews attachments cleanly on mobile viewport", async ({ page }) => {
    await page.goto(`/workspace/${createdHostId}/${createdTabId}`);
    await expect(page.getByTestId("grid-v2-page-compose")).toBeVisible();

    const fileInput = page.locator('[data-testid="grid-v2-page-compose"] input[type="file"]');
    await fileInput.setInputFiles({
      name: "debug.log",
      mimeType: "text/plain",
      buffer: Buffer.from("INFO server ready\nWARN cache miss\n"),
    });

    await expect(page.getByTestId("compose-strip-input")).toHaveValue(
      /\/grid\/uploads\/\d{12}-debug\.log/,
    );

    await page.getByRole("button", { name: "Preview debug.log" }).click();
    const modal = page.getByTestId("attachment-preview-modal");
    await expect(modal).toBeVisible();
    await expect(page.getByTestId("attachment-preview-text")).toContainText("INFO server ready");
    await page.getByRole("button", { name: "Close preview" }).click();
    await expect(modal).toHaveCount(0);
  });
});
