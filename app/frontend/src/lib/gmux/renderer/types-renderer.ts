import type { CursorState, GridRow } from "../types";
import type { GlyphAtlas } from "./glyph-atlas";
import type { ResolvedPalette } from "./palette";

export type RendererBackendKind = "webgpu" | "webgl2" | "canvas2d";
export type PreferredBackend = "auto" | RendererBackendKind;

export interface SelectionSpan {
  startCol: number;
  endCol: number;
}

export interface SearchMatchSpan {
  startCol: number;
  endCol: number;
  isActive: boolean;
}

export interface PaneRenderFrame {
  canvas: HTMLCanvasElement;
  cols: number;
  rows: number;
  modes: number;
  cursor: CursorState;
  cursorVisibleNow: boolean;
  focused: boolean;
  blinkVisible: boolean;
  rowsData: readonly GridRow[];
  palette: ResolvedPalette;
  hoveredHyperlinkId: number;
  getHoveredLinkForRow?: (viewportRow: number) => SelectionSpan | null;
  getSelectionForRow?: (viewportRow: number) => SelectionSpan | null;
  getMatchesForRow?: (viewportRow: number) => readonly SearchMatchSpan[];
}

export interface RendererBackend {
  readonly kind: RendererBackendKind;
  renderPane(frame: PaneRenderFrame, atlas: GlyphAtlas): boolean;
  dispose(): void;
}

/**
 * Synchronize both the canvas backing store (`width`/`height` in device pixels)
 * and its CSS box (`style.width`/`style.height` in CSS pixels = `target / dpr`)
 * so every rendered cell row keeps a constant 1:1 height without stretching.
 */
export function syncPaneCanvasSize(
  canvas: HTMLCanvasElement,
  targetW: number,
  targetH: number,
  dpr: number,
): void {
  const safeW = Math.max(1, targetW);
  const safeH = Math.max(1, targetH);
  const safeDpr = Number.isFinite(dpr) && dpr > 0 ? dpr : 1;
  if (canvas.width !== safeW || canvas.height !== safeH) {
    canvas.width = safeW;
    canvas.height = safeH;
  }
  const cssW = `${safeW / safeDpr}px`;
  const cssH = `${safeH / safeDpr}px`;
  if (canvas.style.width !== cssW) {
    canvas.style.width = cssW;
  }
  if (canvas.style.height !== cssH) {
    canvas.style.height = cssH;
  }
}
