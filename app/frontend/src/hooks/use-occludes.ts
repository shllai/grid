import { useEffect, useSyncExternalStore } from "react";
import { acquire, isOccludingOpen, subscribe, type OverlayKind } from "@/lib/overlay-presence";

/**
 * Holds an overlay-presence registration of `kind` while `open` is true;
 * releases when `open` turns false and on unmount. Call it above any early
 * `return null` — it is a hook. A component that only mounts while open
 * passes `true`.
 */
export function useOccludes(kind: OverlayKind, open: boolean): void {
  useEffect(() => {
    if (!open) return;
    return acquire(kind);
  }, [kind, open]);
}

/** True while any registered overlay (modal or transient) is open. */
export function useOccludingOpen(): boolean {
  return useSyncExternalStore(subscribe, isOccludingOpen, () => false);
}
