import { describe, expect, it } from "vitest";
import type { HyperlinkEntry } from "@/lib/gmux/grid-state";
import {
  CellContentKind,
  CellWidth,
  DEFAULT_CELL_STYLE,
  DEFAULT_COLOR,
  RowFlag,
  type GridCell,
  type GridRow,
} from "@/lib/gmux/types";
import {
  computeGridLinkAnchor,
  detectGridLinkAt,
  findBareUrlsInLine,
  hoveredLinkSpanForRow,
} from "./grid-links";

function makeRow(
  text: string,
  cols = 40,
  opts?: {
    wrapped?: boolean;
    hyperlinkRange?: { start: number; end: number; id: number };
  },
): GridRow {
  const cells: GridCell[] = [];
  for (let i = 0; i < cols; i++) {
    const ch = i < text.length ? text.charCodeAt(i) : 0;
    const hr = opts?.hyperlinkRange;
    const hyperlinkId = hr && i >= hr.start && i <= hr.end ? hr.id : 0;
    cells.push({
      contentKind: ch ? CellContentKind.ASCII : CellContentKind.Empty,
      charCode: ch,
      grapheme: "",
      width: CellWidth.Normal,
      style: hyperlinkId
        ? { ...DEFAULT_CELL_STYLE, fg: DEFAULT_COLOR, hyperlinkId }
        : DEFAULT_CELL_STYLE,
    });
  }
  return {
    flags: opts?.wrapped ? RowFlag.Wrapped : RowFlag.None,
    cells,
  };
}

function makeWidePrefixRow(wideCount: number, asciiSuffix: string, cols = 40): GridRow {
  const cells: GridCell[] = [];
  for (let i = 0; i < wideCount; i++) {
    cells.push({
      contentKind: CellContentKind.Rune,
      charCode: 0x4e2d, // '中'
      grapheme: "",
      width: CellWidth.Wide,
      style: DEFAULT_CELL_STYLE,
    });
    cells.push({
      contentKind: CellContentKind.Empty,
      charCode: 0,
      grapheme: "",
      width: CellWidth.SpacerTail,
      style: DEFAULT_CELL_STYLE,
    });
  }
  for (let i = 0; i < asciiSuffix.length && cells.length < cols; i++) {
    cells.push({
      contentKind: CellContentKind.ASCII,
      charCode: asciiSuffix.charCodeAt(i),
      grapheme: "",
      width: CellWidth.Normal,
      style: DEFAULT_CELL_STYLE,
    });
  }
  while (cells.length < cols) {
    cells.push({
      contentKind: CellContentKind.Empty,
      charCode: 0,
      grapheme: "",
      width: CellWidth.Normal,
      style: DEFAULT_CELL_STYLE,
    });
  }
  return { flags: RowFlag.None, cells };
}

describe("findBareUrlsInLine", () => {
  it("finds single and multiple http/https URLs and strips trailing punctuation", () => {
    const line = "Visit https://example.com/docs, or (http://localhost:3000/api?x=1#top).";
    expect(findBareUrlsInLine(line)).toEqual([
      { uri: "https://example.com/docs", startIndex: 6, endIndex: 30 },
      { uri: "http://localhost:3000/api?x=1#top", startIndex: 36, endIndex: 69 },
    ]);
  });

  it("preserves balanced parentheses and IPv6 brackets while stripping outer delimiters", () => {
    const wiki = "(see https://en.wikipedia.org/wiki/Rust_(lang)) and [http://[::1]:8080/health]";
    expect(findBareUrlsInLine(wiki)).toEqual([
      {
        uri: "https://en.wikipedia.org/wiki/Rust_(lang)",
        startIndex: 5,
        endIndex: 46,
      },
      {
        uri: "http://[::1]:8080/health",
        startIndex: 53,
        endIndex: 77,
      },
    ]);
  });

  it("ignores non-http(s) schemes and malformed URLs", () => {
    expect(findBareUrlsInLine("javascript:alert(1) file:///etc/passwd data:text/html,hi")).toEqual([]);
    expect(findBareUrlsInLine("http:// https:// http://.")).toEqual([]);
  });
});

describe("detectGridLinkAt", () => {
  const noHyperlinks = () => undefined;

  it("detects single-line bare http(s) URLs with accurate 1-based range", () => {
    const rows = [makeRow("see https://example.com/docs here", 40)];
    const hit = detectGridLinkAt(rows, 0, 10, noHyperlinks);
    expect(hit).toEqual({
      kind: "bare",
      uri: "https://example.com/docs",
      text: "https://example.com/docs",
      hyperlinkId: 0,
      blockedReason: null,
      startRow: 0,
      startCol: 4,
      endRow: 0,
      endCol: 27,
      wrapped: false,
      range: { start: { x: 5, y: 1 }, end: { x: 28, y: 1 } },
    });
    // Non-link cells return null
    expect(detectGridLinkAt(rows, 0, 1, noHyperlinks)).toBeNull();
    expect(detectGridLinkAt(rows, 0, 30, noHyperlinks)).toBeNull();
  });

  it("detects soft-wrapped bare URLs across multiple GridRows from any wrapped row", () => {
    const part1 = "Open https://example.com/very/long/path/"; // 40 cols exact
    const part2 = "wrapped/segment?a=1&b=2 done";
    const rows = [
      makeRow(part1, 40, { wrapped: true }),
      makeRow(part2, 40),
    ];

    const fromRow0 = detectGridLinkAt(rows, 0, 12, noHyperlinks);
    const fromRow1 = detectGridLinkAt(rows, 1, 5, noHyperlinks);
    expect(fromRow0).toEqual(fromRow1);
    expect(fromRow0).toMatchObject({
      kind: "bare",
      uri: "https://example.com/very/long/path/wrapped/segment?a=1&b=2",
      wrapped: true,
      startRow: 0,
      startCol: 5,
      endRow: 1,
      endCol: 22,
      range: { start: { x: 6, y: 1 }, end: { x: 23, y: 2 } },
    });
    expect(detectGridLinkAt(rows, 1, 25, noHyperlinks)).toBeNull();
  });

  it("detects file-path links with :line, :line:col, and wrapped paths", () => {
    const rows = [
      makeRow("error in src/foo.ts:42:10 failed", 40),
      makeRow("app/frontend/src/components/grid-termina", 40, { wrapped: true }),
      makeRow("l/grid-terminal.tsx:108 ok", 40),
    ];

    const single = detectGridLinkAt(rows, 0, 14, noHyperlinks);
    expect(single).toMatchObject({
      kind: "file",
      uri: "src/foo.ts:42:10",
      fileRef: { path: "src/foo.ts", line: 42, col: 10 },
      wrapped: false,
      startRow: 0,
      startCol: 9,
      endRow: 0,
      endCol: 24,
    });

    const wrapped = detectGridLinkAt(rows, 2, 4, noHyperlinks);
    expect(wrapped).toMatchObject({
      kind: "file",
      uri: "app/frontend/src/components/grid-terminal/grid-terminal.tsx:108",
      fileRef: {
        path: "app/frontend/src/components/grid-terminal/grid-terminal.tsx",
        line: 108,
      },
      wrapped: true,
      startRow: 1,
      startCol: 0,
      endRow: 2,
      endCol: 22,
    });
  });

  it("maps columns accurately after wide CJK cells", () => {
    // 2 wide chars occupy cols 0..3; space at col 4; URL starts at col 5
    const rows = [makeWidePrefixRow(2, " https://example.com/a", 40)];
    const hit = detectGridLinkAt(rows, 0, 10, noHyperlinks);
    expect(hit).toMatchObject({
      kind: "bare",
      uri: "https://example.com/a",
      startCol: 5,
      endCol: 25,
    });
  });

  it("enforces strict priority: OSC 8 > bare URL > file path", () => {
    const hyperlinks = new Map<number, HyperlinkEntry>([
      [11, { uri: "https://osc8.example.com/target" }],
      [77, { uri: "javascript:alert(1)" }],
    ]);
    const getHyperlink = (id: number) => hyperlinks.get(id);

    // OSC 8 wrapping text that itself looks like a bare URL -> OSC 8 wins
    const rowOscOverBare = makeRow("https://bare.example.com/x", 40, {
      hyperlinkRange: { start: 0, end: 25, id: 11 },
    });
    const hit1 = detectGridLinkAt([rowOscOverBare], 0, 5, getHyperlink);
    expect(hit1).toMatchObject({
      kind: "osc8",
      uri: "https://osc8.example.com/target",
      hyperlinkId: 11,
      blockedReason: null,
      startCol: 0,
      endCol: 25,
    });

    // Unsafe OSC 8 wrapping text that looks like a safe file path -> unsafe OSC 8 wins (blocked!)
    const rowUnsafeOsc = makeRow("src/safe.ts:10", 40, {
      hyperlinkRange: { start: 0, end: 13, id: 77 },
    });
    const hit2 = detectGridLinkAt([rowUnsafeOsc], 0, 3, getHyperlink);
    expect(hit2).toMatchObject({
      kind: "osc8",
      uri: "javascript:alert(1)",
      hyperlinkId: 77,
    });
    expect(hit2?.blockedReason).toBeTruthy();

    // Bare URL containing a file-path-like suffix -> bare URL wins over file path
    const rowBareOverFile = makeRow("https://example.com/src/foo.ts:42:10", 40);
    const hit3 = detectGridLinkAt([rowBareOverFile], 0, 24, getHyperlink);
    expect(hit3).toMatchObject({
      kind: "bare",
      uri: "https://example.com/src/foo.ts:42:10",
    });
  });

  it("computes full wrapped OSC 8 span across soft-wrapped rows", () => {
    const hyperlinks = new Map<number, HyperlinkEntry>([
      [5, { uri: "https://wrapped-osc8.example.com" }],
    ]);
    const rows = [
      makeRow("prefix CLICK_ME_WRAPPED_LINK_PART_ONE___", 40, {
        wrapped: true,
        hyperlinkRange: { start: 7, end: 39, id: 5 },
      }),
      makeRow("PART_TWO rest", 40, {
        hyperlinkRange: { start: 0, end: 7, id: 5 },
      }),
    ];
    const hit = detectGridLinkAt(rows, 1, 3, (id) => hyperlinks.get(id));
    expect(hit).toMatchObject({
      kind: "osc8",
      uri: "https://wrapped-osc8.example.com",
      hyperlinkId: 5,
      wrapped: true,
      startRow: 0,
      startCol: 7,
      endRow: 1,
      endCol: 7,
    });
  });
});

describe("computeGridLinkAnchor & hoveredLinkSpanForRow", () => {
  it("computes anchor geometry and per-row hover spans for single-line and wrapped links", () => {
    const wrapped = { startRow: 1, startCol: 10, endRow: 2, endCol: 6 };
    expect(computeGridLinkAnchor(wrapped, 8, 16, 40, 2, 4)).toEqual({
      left: 82,
      top: 20,
      width: 240,
      height: 32,
    });
    expect(hoveredLinkSpanForRow(wrapped, 0, 40)).toBeNull();
    expect(hoveredLinkSpanForRow(wrapped, 1, 40)).toEqual({ startCol: 10, endCol: 39 });
    expect(hoveredLinkSpanForRow(wrapped, 2, 40)).toEqual({ startCol: 0, endCol: 6 });
    expect(hoveredLinkSpanForRow(wrapped, 3, 40)).toBeNull();
  });
});
