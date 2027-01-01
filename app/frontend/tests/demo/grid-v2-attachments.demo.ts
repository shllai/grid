/**
 * Demo: Grid v2 Terminal File Attachments (`SHL-237`) on the isolated rig's live
 * `gridd` + `gmuxd` server — attaching a PNG via Compose, dragging and dropping
 * Markdown onto a live `<GridTerminal>` (showing the drop-target highlight),
 * pasting a binary file onto the focused terminal, previewing image (fit/zoom +
 * dimensions), Markdown (Rendered/Raw toggle), and binary metadata (+ Copy Path)
 * in the attachment preview modal, and removing a chip via `×` without opening
 * preview (`just demo grid-v2-attachments`).
 */

import { deflateSync } from "node:zlib";
import type { APIRequestContext } from "@playwright/test";
import { beat, expect, test } from "./_demo";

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

function makeDemoPng(width = 320, height = 200): Buffer {
  const sig = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8;
  ihdr[9] = 6;
  const rows: Buffer[] = [];
  for (let y = 0; y < height; y++) {
    const row = Buffer.alloc(1 + width * 4);
    row[0] = 0;
    for (let x = 0; x < width; x++) {
      const off = 1 + x * 4;
      row[off] = Math.round((x / width) * 180 + 30);
      row[off + 1] = Math.round((y / height) * 170 + 50);
      row[off + 2] = 225;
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

async function createDemoTerminalPage(request: APIRequestContext) {
  const wsRes = await request.get("/api/grid/workspace");
  expect(wsRes.ok()).toBe(true);
  const wsBody = (await wsRes.json()) as { workspace: { host_id: string; rev: number } };

  const pgRes = await request.post("/api/grid/pages", {
    headers: V2_HEADERS,
    data: {
      expected_rev: wsBody.workspace.rev,
      title: `Demo Attachments ${Date.now()}`,
      tab: {
        kind: "terminal",
        title: "Shell",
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

let createdPageId = "";

test.afterEach(async ({ request }) => {
  if (!createdPageId) return;
  const pageId = createdPageId;
  createdPageId = "";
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
});

test("grid v2 compose uploads, terminal drag-drop & paste, and attachment preview modal", async ({
  page,
  request,
}) => {
  const seeded = await createDemoTerminalPage(request);
  createdPageId = seeded.pageId;

  await page.goto(`/workspace/${seeded.hostId}/${seeded.tabId}`);
  const terminal = page.getByTestId(`grid-terminal-${seeded.tabId}`);
  await expect(terminal).toBeVisible({ timeout: 15_000 });
  await expect(page.getByTestId("grid-v2-page-compose")).toBeVisible();
  await beat(page, 700);
  await expect(page.getByRole("button", { name: "Upload file" })).toBeEnabled({ timeout: 3_000 });
  await beat(page, 500);

  // 1. Upload PNG image via Compose strip
  const fileInput = page.locator('[data-testid="grid-v2-page-compose"] input[type="file"]');
  await fileInput.setInputFiles({
    name: "screenshot.png",
    mimeType: "image/png",
    buffer: makeDemoPng(320, 200),
  });
  const composeInput = page.getByTestId("compose-strip-input");
  await expect(composeInput).toHaveValue(/\/grid\/uploads\/\d{12}-screenshot\.png/, {
    timeout: 10_000,
  });
  await beat(page, 600);

  // 2. Drag & drop Markdown onto live GridTerminal (showing drop highlight)
  await terminal.evaluate((el) => {
    const dt = new DataTransfer();
    dt.items.add(
      new File(
        [
          "# Release Checklist\n\n- Verified `$XDG_STATE_HOME/grid/uploads/` storage\n- Verified **terminal drag-drop** & paste\n- Verified attachment previews\n",
        ],
        "checklist.md",
        { type: "text/markdown" },
      ),
    );
    el.dispatchEvent(new DragEvent("dragover", { bubbles: true, cancelable: true, dataTransfer: dt }));
  });
  await expect(terminal.getByTestId("grid-terminal-drop-overlay")).toBeVisible();
  await beat(page, 600);

  await terminal.evaluate((el) => {
    const dt = new DataTransfer();
    dt.items.add(
      new File(
        [
          "# Release Checklist\n\n- Verified `$XDG_STATE_HOME/grid/uploads/` storage\n- Verified **terminal drag-drop** & paste\n- Verified attachment previews\n",
        ],
        "checklist.md",
        { type: "text/markdown" },
      ),
    );
    el.dispatchEvent(new DragEvent("drop", { bubbles: true, cancelable: true, dataTransfer: dt }));
  });
  await expect(composeInput).toHaveValue(/checklist\.md/, { timeout: 10_000 });
  await beat(page, 500);

  // 3. Paste binary archive onto focused terminal
  await terminal.getByTestId("grid-ime-input").evaluate((el) => {
    const dt = new DataTransfer();
    dt.items.add(
      new File([new Uint8Array([0x50, 0x4b, 0x03, 0x04, 0x14, 0x00])], "bundle.tar.zst", {
        type: "application/zstd",
      }),
    );
    el.dispatchEvent(new ClipboardEvent("paste", { bubbles: true, cancelable: true, clipboardData: dt }));
  });
  await expect(composeInput).toHaveValue(/bundle\.tar\.zst/, { timeout: 10_000 });
  await beat(page, 600);

  // 4. Open Image preview modal (fit -> 100% zoom)
  await page.getByRole("button", { name: "Preview screenshot.png" }).click();
  await expect(page.getByTestId("attachment-preview-dimensions")).toContainText("320 × 200");
  await beat(page, 700);
  await page.getByTestId("attachment-preview-zoom-toggle").click();
  await expect(page.getByTestId("attachment-preview-zoom-toggle")).toHaveText("100%");
  await beat(page, 600);
  await page.getByRole("button", { name: "Close preview" }).click();

  // 5. Open Markdown preview modal (Rendered -> Raw)
  await page.getByRole("button", { name: "Preview checklist.md" }).click();
  await expect(page.getByTestId("attachment-preview-markdown-rendered")).toContainText(
    "Release Checklist",
  );
  await beat(page, 700);
  await page.getByTestId("attachment-preview-md-raw").click();
  await expect(page.getByTestId("attachment-preview-text")).toContainText("# Release Checklist");
  await beat(page, 600);
  await page.getByRole("button", { name: "Close preview" }).click();

  // 6. Open Binary preview modal (metadata card + Copy Path)
  await page.getByRole("button", { name: "Preview bundle.tar.zst" }).click();
  await expect(page.getByTestId("attachment-preview-binary")).toBeVisible();
  await beat(page, 700);
  await page.getByRole("button", { name: "Close preview" }).click();
  await beat(page, 500);
});
