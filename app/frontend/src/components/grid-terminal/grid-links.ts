import type { HyperlinkEntry } from "@/lib/gmux/grid-state";
import type { SelectionSpan } from "@/lib/gmux/renderer/types-renderer";
import { validateSafeTerminalUrl } from "@/lib/gmux/safe-url";
import {
  CellContentKind,
  CellWidth,
  RowFlag,
  type GridCell,
  type GridRow,
} from "@/lib/gmux/types";
import { findFileLinksInLine } from "@/lib/terminal-file-links";
import type {
  HoveredTerminalLink,
  TerminalLinkBufferRange,
  TerminalLinkFileRef,
  TerminalLinkKind,
  TerminalLinkRect,
} from "@/lib/terminal-links";

export interface ParsedBareUrl {
  uri: string;
  /** 0-based inclusive start character offset in the logical line. */
  startIndex: number;
  /** 0-based exclusive end character offset in the logical line. */
  endIndex: number;
}

export interface DetectedGridLink {
  kind: TerminalLinkKind;
  uri: string;
  text: string;
  fileRef?: TerminalLinkFileRef;
  hyperlinkId: number;
  blockedReason: string | null;
  /** 0-based viewport coordinates. */
  startRow: number;
  startCol: number;
  endRow: number;
  endCol: number;
  wrapped: boolean;
  /** 1-based buffer coordinates matching `HoveredTerminalLink.range`. */
  range: TerminalLinkBufferRange;
}

interface GridCharCoord {
  row: number;
  col: number;
  endCol: number;
}

const MAX_WRAP_ROWS = 32;
const MAX_WRAP_CHARS = 4096;

const BARE_URL_RE = /https?:\/\/[^\s"'<>`]+/gi;
const TRAILING_URL_PUNCT_RE = /[.,;:?!'"`\\]$/;

function countChar(s: string, ch: string): number {
  let n = 0;
  for (let i = 0; i < s.length; i++) {
    if (s[i] === ch) n++;
  }
  return n;
}

function trimBareUrlCandidate(raw: string): string {
  let s = raw;
  let changed = true;
  while (changed && s.length > 0) {
    changed = false;
    if (TRAILING_URL_PUNCT_RE.test(s)) {
      s = s.slice(0, -1);
      changed = true;
    } else if (s.endsWith(")") && countChar(s, "(") < countChar(s, ")")) {
      s = s.slice(0, -1);
      changed = true;
    } else if (s.endsWith("]") && countChar(s, "[") < countChar(s, "]")) {
      s = s.slice(0, -1);
      changed = true;
    } else if (s.endsWith("}") && countChar(s, "{") < countChar(s, "}")) {
      s = s.slice(0, -1);
      changed = true;
    }
  }
  return s;
}

function hasValidHttpAuthority(candidate: string): boolean {
  const safety = validateSafeTerminalUrl(candidate);
  if (!safety.safe || (safety.protocol !== "http:" && safety.protocol !== "https:")) {
    return false;
  }
  try {
    const parsed = new URL(candidate);
    if (!parsed.hostname || parsed.hostname === ".") return false;
    const authority = parsed.password && parsed.username
      ? `${parsed.protocol}//${parsed.username}:${parsed.password}@${parsed.hostname}`
      : parsed.username
        ? `${parsed.protocol}//${parsed.username}@${parsed.hostname}`
        : `${parsed.protocol}//${parsed.hostname}`;
    return candidate.toLowerCase().startsWith(authority.toLowerCase());
  } catch {
    return false;
  }
}

/**
 * Scan one logical terminal line for bare `http://` and `https://` URLs.
 * Trims trailing sentence punctuation while preserving balanced parentheses
 * (e.g. Wikipedia URLs) and IPv6 brackets (e.g. `http://[::1]:8080`).
 * Pure and DOM-free.
 */
export function findBareUrlsInLine(line: string): ParsedBareUrl[] {
  if (!line) return [];
  const results: ParsedBareUrl[] = [];
  BARE_URL_RE.lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = BARE_URL_RE.exec(line)) !== null) {
    const trimmed = trimBareUrlCandidate(match[0]);
    if (!trimmed) continue;
    if (!hasValidHttpAuthority(trimmed)) continue;
    results.push({
      uri: trimmed,
      startIndex: match.index,
      endIndex: match.index + trimmed.length,
    });
  }
  return results;
}

function cellToString(cell: GridCell | undefined): string {
  if (!cell) return "";
  if (cell.width === CellWidth.SpacerTail || cell.width === CellWidth.SpacerHead) {
    return "";
  }
  switch (cell.contentKind) {
    case CellContentKind.Empty:
      return " ";
    case CellContentKind.ASCII:
    case CellContentKind.Rune:
      return String.fromCodePoint(cell.charCode);
    case CellContentKind.Grapheme:
      return cell.grapheme;
  }
}

function cellHyperlinkId(row: GridRow | undefined, col: number): number {
  if (!row || col < 0 || col >= row.cells.length) return 0;
  const cell = row.cells[col];
  if (!cell) return 0;
  if (cell.style.hyperlinkId > 0) return cell.style.hyperlinkId;
  if (cell.width === CellWidth.SpacerTail && col > 0) {
    return row.cells[col - 1]?.style.hyperlinkId ?? 0;
  }
  return 0;
}

function detectOsc8LinkAt(
  rows: readonly GridRow[],
  viewportRow: number,
  viewportCol: number,
  getHyperlink: (id: number) => HyperlinkEntry | undefined,
): DetectedGridLink | null {
  const linkId = cellHyperlinkId(rows[viewportRow], viewportCol);
  if (linkId <= 0) return null;
  const entry = getHyperlink(linkId);
  if (!entry) return null;

  let startRow = viewportRow;
  let startCol = viewportCol;
  if (
    rows[startRow]?.cells[startCol]?.width === CellWidth.SpacerTail &&
    startCol > 0
  ) {
    startCol -= 1;
  }

  // Walk backwards across contiguous cells sharing linkId (crossing soft-wrapped row boundaries).
  while (true) {
    if (startCol > 0) {
      if (cellHyperlinkId(rows[startRow], startCol - 1) === linkId) {
        startCol -= 1;
        continue;
      }
      break;
    }
    if (startRow > 0 && (rows[startRow - 1].flags & RowFlag.Wrapped) !== 0) {
      const prevRow = rows[startRow - 1];
      let prevCol = prevRow.cells.length - 1;
      if (prevCol >= 0 && prevRow.cells[prevCol]?.width === CellWidth.SpacerHead) {
        prevCol -= 1;
      }
      if (prevCol >= 0 && cellHyperlinkId(prevRow, prevCol) === linkId) {
        startRow -= 1;
        startCol = prevCol;
        continue;
      }
    }
    break;
  }

  let endRow = viewportRow;
  let endCol = viewportCol;
  if (
    rows[endRow]?.cells[endCol]?.width === CellWidth.Wide &&
    endCol + 1 < rows[endRow].cells.length
  ) {
    endCol += 1;
  }

  // Walk forwards across contiguous cells sharing linkId (crossing soft-wrapped row boundaries).
  while (true) {
    const curRow = rows[endRow];
    if (endCol + 1 < curRow.cells.length) {
      if (cellHyperlinkId(curRow, endCol + 1) === linkId) {
        endCol += 1;
        continue;
      }
      // Skip SpacerHead padding cell at the very end of a wrapped row if next row continues linkId.
      if (
        endCol + 1 === curRow.cells.length - 1 &&
        curRow.cells[endCol + 1]?.width === CellWidth.SpacerHead &&
        endRow + 1 < rows.length &&
        (curRow.flags & RowFlag.Wrapped) !== 0 &&
        cellHyperlinkId(rows[endRow + 1], 0) === linkId
      ) {
        endRow += 1;
        endCol = 0;
        continue;
      }
      break;
    }
    if (
      endRow + 1 < rows.length &&
      (curRow.flags & RowFlag.Wrapped) !== 0 &&
      cellHyperlinkId(rows[endRow + 1], 0) === linkId
    ) {
      endRow += 1;
      endCol = 0;
      continue;
    }
    break;
  }

  const safety = validateSafeTerminalUrl(entry.uri);
  return {
    kind: "osc8",
    uri: entry.uri,
    text: entry.uri,
    hyperlinkId: linkId,
    blockedReason: safety.safe ? null : safety.reason,
    startRow,
    startCol,
    endRow,
    endCol,
    wrapped: startRow !== endRow,
    range: {
      start: { x: startCol + 1, y: startRow + 1 },
      end: { x: endCol + 1, y: endRow + 1 },
    },
  };
}

function collectWrappedLogicalLine(
  rows: readonly GridRow[],
  viewportRow: number,
): { text: string; coords: GridCharCoord[] } | null {
  const target = rows[viewportRow];
  if (!target || target.cells.length === 0) return null;

  let startRow = viewportRow;
  let rowCount = 1;
  let charBudget = target.cells.length;
  while (
    startRow > 0 &&
    rowCount < MAX_WRAP_ROWS &&
    charBudget < MAX_WRAP_CHARS &&
    (rows[startRow - 1].flags & RowFlag.Wrapped) !== 0
  ) {
    startRow -= 1;
    rowCount += 1;
    charBudget += rows[startRow].cells.length;
  }

  let endRow = viewportRow;
  while (
    endRow + 1 < rows.length &&
    rowCount < MAX_WRAP_ROWS &&
    charBudget < MAX_WRAP_CHARS &&
    (rows[endRow].flags & RowFlag.Wrapped) !== 0
  ) {
    endRow += 1;
    rowCount += 1;
    charBudget += rows[endRow].cells.length;
  }

  let text = "";
  const coords: GridCharCoord[] = [];

  for (let r = startRow; r <= endRow; r++) {
    const row = rows[r];
    if (!row) break;
    const isLast = r === endRow;

    let maxCol = row.cells.length - 1;
    if (isLast) {
      maxCol = -1;
      for (let i = row.cells.length - 1; i >= 0; i--) {
        const c = row.cells[i];
        if (c.width === CellWidth.SpacerTail || c.width === CellWidth.SpacerHead) continue;
        if (c.contentKind !== CellContentKind.Empty) {
          maxCol = i;
          break;
        }
      }
    }

    for (let col = 0; col <= maxCol; col++) {
      const cell = row.cells[col];
      if (!cell) continue;
      if (cell.width === CellWidth.SpacerTail || cell.width === CellWidth.SpacerHead) {
        continue;
      }
      const piece = cellToString(cell);
      if (!piece) continue;
      const endCol =
        cell.width === CellWidth.Wide
          ? Math.min(row.cells.length - 1, col + 1)
          : col;
      text += piece;
      for (let k = 0; k < piece.length; k++) {
        coords.push({ row: r, col, endCol });
      }
    }
  }

  return { text, coords };
}

function findCharIndexAtCell(
  coords: readonly GridCharCoord[],
  viewportRow: number,
  viewportCol: number,
): number {
  for (let i = 0; i < coords.length; i++) {
    const c = coords[i];
    if (c.row === viewportRow && viewportCol >= c.col && viewportCol <= c.endCol) {
      return i;
    }
  }
  return -1;
}

/**
 * Detect the clickable link at 0-based viewport cell `(viewportRow, viewportCol)`
 * over rendered `GridRow`s with strict priority:
 *   1. OSC 8 explicit hyperlink (`cell.style.hyperlinkId`)
 *   2. Bare `http(s)://` URL (including soft-wrapped logical lines)
 *   3. File path (`path:line[:col]`, `(line[,col])`, sharing `findFileLinksInLine`)
 */
export function detectGridLinkAt(
  rows: readonly GridRow[],
  viewportRow: number,
  viewportCol: number,
  getHyperlink: (id: number) => HyperlinkEntry | undefined,
): DetectedGridLink | null {
  if (viewportRow < 0 || viewportRow >= rows.length) return null;
  const row = rows[viewportRow];
  if (!row || viewportCol < 0 || viewportCol >= row.cells.length) return null;

  // Priority 1: OSC 8 hyperlink
  const osc8 = detectOsc8LinkAt(rows, viewportRow, viewportCol, getHyperlink);
  if (osc8) return osc8;

  // Collect soft-wrapped logical line for bare URL & file path detection
  const logical = collectWrappedLogicalLine(rows, viewportRow);
  if (!logical || logical.coords.length === 0) return null;

  const charIdx = findCharIndexAtCell(logical.coords, viewportRow, viewportCol);
  if (charIdx < 0) return null;

  // Priority 2: Bare http(s):// URL
  const bareUrls = findBareUrlsInLine(logical.text);
  for (const match of bareUrls) {
    if (charIdx >= match.startIndex && charIdx < match.endIndex) {
      const startCoord = logical.coords[match.startIndex];
      const endCoord = logical.coords[match.endIndex - 1];
      if (!startCoord || !endCoord) continue;
      return {
        kind: "bare",
        uri: match.uri,
        text: match.uri,
        hyperlinkId: 0,
        blockedReason: null,
        startRow: startCoord.row,
        startCol: startCoord.col,
        endRow: endCoord.row,
        endCol: endCoord.endCol,
        wrapped: startCoord.row !== endCoord.row,
        range: {
          start: { x: startCoord.col + 1, y: startCoord.row + 1 },
          end: { x: endCoord.endCol + 1, y: endCoord.row + 1 },
        },
      };
    }
  }

  // Priority 3: File path (`path:line[:col]` / `(line[,col])`)
  const fileLinks = findFileLinksInLine(logical.text);
  for (const match of fileLinks) {
    if (charIdx >= match.startIndex && charIdx < match.endIndex) {
      const startCoord = logical.coords[match.startIndex];
      const endCoord = logical.coords[match.endIndex - 1];
      if (!startCoord || !endCoord) continue;
      return {
        kind: "file",
        uri: match.text,
        text: match.text,
        fileRef: {
          path: match.path,
          ...(match.line !== undefined ? { line: match.line } : {}),
          ...(match.col !== undefined ? { col: match.col } : {}),
        },
        hyperlinkId: 0,
        blockedReason: null,
        startRow: startCoord.row,
        startCol: startCoord.col,
        endRow: endCoord.row,
        endCol: endCoord.endCol,
        wrapped: startCoord.row !== endCoord.row,
        range: {
          start: { x: startCoord.col + 1, y: startCoord.row + 1 },
          end: { x: endCoord.endCol + 1, y: endCoord.row + 1 },
        },
      };
    }
  }

  return null;
}

/**
 * Compute container-local CSS anchor rect for `TerminalLinkCard`.
 */
export function computeGridLinkAnchor(
  detected: Pick<DetectedGridLink, "startRow" | "startCol" | "endRow" | "endCol">,
  cellWidthCss: number,
  cellHeightCss: number,
  cols: number,
  offsetLeft = 0,
  offsetTop = 0,
): TerminalLinkRect {
  const spanCols =
    detected.startRow === detected.endRow
      ? Math.max(1, detected.endCol - detected.startCol + 1)
      : Math.max(1, cols - detected.startCol);
  const spanRows = Math.max(1, detected.endRow - detected.startRow + 1);
  return {
    left: offsetLeft + detected.startCol * cellWidthCss,
    top: offsetTop + detected.startRow * cellHeightCss,
    width: spanCols * cellWidthCss,
    height: spanRows * cellHeightCss,
  };
}

/**
 * Return the 0-based inclusive column span on `viewportRow` for hover
 * underline rendering across single-line and soft-wrapped links.
 */
export function hoveredLinkSpanForRow(
  detected: Pick<DetectedGridLink, "startRow" | "startCol" | "endRow" | "endCol"> | null,
  viewportRow: number,
  cols: number,
): SelectionSpan | null {
  if (!detected || cols <= 0) return null;
  if (viewportRow < detected.startRow || viewportRow > detected.endRow) return null;
  const startCol = viewportRow === detected.startRow ? detected.startCol : 0;
  const endCol = viewportRow === detected.endRow ? detected.endCol : cols - 1;
  if (endCol < startCol) return null;
  return {
    startCol: Math.max(0, startCol),
    endCol: Math.min(cols - 1, endCol),
  };
}

/**
 * Convert a `DetectedGridLink` and anchor rect into a `HoveredTerminalLink`
 * compatible with `TerminalLinkCard` and `classifyTerminalLink`.
 */
export function toHoveredTerminalLink(
  detected: DetectedGridLink,
  anchor: TerminalLinkRect,
  pointerX?: number,
): HoveredTerminalLink {
  return {
    uri: detected.uri,
    text: detected.text,
    kind: detected.kind,
    ...(detected.fileRef ? { fileRef: detected.fileRef } : {}),
    wrapped: detected.wrapped,
    range: detected.range,
    anchor,
    pointerX,
  };
}
