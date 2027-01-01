import { WINDOW_DRAG_MIME } from "@/lib/drag-image";
import { GRID_V2_TAB_DRAG_MIME } from "@/lib/grid-v2-tab-drag";

/**
 * Strictly checks whether a drag event carries external OS files (`"Files"`),
 * explicitly rejecting internal pane/tab drags (`application/x-grid-tab+json`
 * and `WINDOW_DRAG_MIME`) so file-drop handlers never collide with pane
 * rearrangement or tab-link drops.
 */
export function hasFileDragPayload(
  dataTransfer: Pick<DataTransfer, "types"> | null | undefined,
): boolean {
  if (!dataTransfer?.types) return false;
  const types = Array.from(dataTransfer.types);
  if (types.includes(GRID_V2_TAB_DRAG_MIME) || types.includes(WINDOW_DRAG_MIME)) {
    return false;
  }
  return types.includes("Files");
}

/**
 * Extract dropped `File` objects from a drag event's `DataTransfer`, returning
 * an empty array if the drag is an internal tab drag or carries no files.
 */
export function extractDroppedFiles(
  dataTransfer: Pick<DataTransfer, "types" | "files"> | null | undefined,
): File[] {
  if (!dataTransfer) return [];
  const types = dataTransfer.types ? Array.from(dataTransfer.types) : [];
  if (types.includes(GRID_V2_TAB_DRAG_MIME) || types.includes(WINDOW_DRAG_MIME)) {
    return [];
  }
  if (!types.includes("Files")) return [];
  return dataTransfer.files ? Array.from(dataTransfer.files) : [];
}

/**
 * Extract pasted files (e.g. screenshots or copied files) from `clipboardData`.
 * Inspects `files` first and falls back to `items` (`kind === "file"`).
 */
export function extractClipboardFiles(
  clipboardData: Pick<DataTransfer, "files" | "items"> | null | undefined,
): File[] {
  if (!clipboardData) return [];
  if (clipboardData.files && clipboardData.files.length > 0) {
    return Array.from(clipboardData.files);
  }
  if (clipboardData.items && clipboardData.items.length > 0) {
    const out: File[] = [];
    for (const item of Array.from(clipboardData.items)) {
      if (item.kind === "file") {
        const f = item.getAsFile();
        if (f) out.push(f);
      }
    }
    return out;
  }
  return [];
}
