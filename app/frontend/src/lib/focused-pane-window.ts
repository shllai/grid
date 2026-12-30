import type { ProjectSession, WindowInfo } from "@/types";

/**
 * Find a window by its stable tmux window ID across every session of one
 * server's streamed snapshot.
 */
export function resolveFocusedWindow(
  sessions: readonly ProjectSession[],
  windowId: string,
): WindowInfo | null {
  for (const session of sessions) {
    for (const win of session.windows) {
      if (win.windowId === windowId) return win;
    }
  }
  return null;
}
