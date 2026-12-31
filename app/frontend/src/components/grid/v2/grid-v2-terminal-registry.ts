/**
 * Per-Tab live HMXP owner stream registry for Grid Pages API v2 (`SHL-199`).
 *
 * Keyed by `${hostKey}:${tabId}` so the single Page-level `ComposeStrip` can
 * write directly to any selected visible terminal Tab via the already-mounted
 * owner `GridStreamHandle` without opening duplicate observer subscriptions.
 */

import { chunkPastePayloads } from "@/components/grid-terminal/input-keyboard";
import type {
  GridStreamCallbacks,
  GridStreamHandle,
  GridTerminalMux,
  SubscribeStreamOpts,
} from "@/lib/gmux/grid-mux";
import { MAX_PASTE_LEN } from "@/lib/gmux/types";

export interface GridV2TerminalEntry {
  hostKey: string;
  tabId: string;
  canWrite: () => boolean;
  sendSubmit: (text: string) => boolean;
  sendInsert: (text: string) => boolean;
  sendEnter: () => boolean;
  focusTerminal?: () => void;
}

const registry = new Map<string, GridV2TerminalEntry>();

export function gridV2TerminalRegistryKey(hostKey: string, tabId: string): string {
  return `${hostKey}:${tabId}`;
}

export function registerGridV2Terminal(entry: GridV2TerminalEntry): () => void {
  const key = gridV2TerminalRegistryKey(entry.hostKey, entry.tabId);
  registry.set(key, entry);
  return () => {
    if (registry.get(key) === entry) {
      registry.delete(key);
    }
  };
}

export function getGridV2Terminal(
  hostKey: string,
  tabId: string,
): GridV2TerminalEntry | null {
  return registry.get(gridV2TerminalRegistryKey(hostKey, tabId)) ?? null;
}

export function clearGridV2TerminalRegistryForTests(): void {
  registry.clear();
}

function sendPasteChunks(handle: GridStreamHandle, text: string): boolean {
  const chunks = chunkPastePayloads(text, MAX_PASTE_LEN);
  for (const chunk of chunks) {
    if (!handle.inputPaste(chunk.data, chunk.encoding)) {
      return false;
    }
  }
  return true;
}

/**
 * Create a `Proxy` around `baseMux` that captures the `GridStreamHandle`
 * returned by `subscribe(...)` and registers it in `grid-v2-terminal-registry`
 * under `${hostKey}:${tabId}` without modifying `GridTerminal` or `GridTerminalMux`.
 */
export function createGridV2TerminalCaptureMux(
  baseMux: GridTerminalMux,
  opts: {
    hostKey: string;
    tabId: string;
    readOnly?: boolean;
    focusTerminal?: () => void;
  },
): { mux: GridTerminalMux; dispose: () => void } {
  let unregister: (() => void) | null = null;
  let disposed = false;

  const clearEntry = () => {
    unregister?.();
    unregister = null;
  };

  const mux = new Proxy(baseMux, {
    get(target, prop, receiver) {
      if (prop === "subscribe") {
        return (subOpts: SubscribeStreamOpts, callbacks: GridStreamCallbacks = {}) => {
          let activeHandle: GridStreamHandle | null = null;
          let streamIsOwner = false;
          let streamSubscribed = false;

          const syncRegistration = () => {
            if (disposed || !activeHandle || !streamSubscribed) {
              clearEntry();
              return;
            }
            const entry: GridV2TerminalEntry = {
              hostKey: opts.hostKey,
              tabId: opts.tabId,
              canWrite: () =>
                Boolean(
                  activeHandle &&
                    activeHandle.subscribed &&
                    activeHandle.isOwner &&
                    !activeHandle.readOnly &&
                    !opts.readOnly,
                ),
              sendSubmit: (text: string) => {
                if (!activeHandle) return false;
                if (text.length > 0 && !sendPasteChunks(activeHandle, text)) {
                  return false;
                }
                return activeHandle.inputKey("Enter");
              },
              sendInsert: (text: string) => {
                if (!activeHandle) return false;
                if (text.length === 0) return true;
                return sendPasteChunks(activeHandle, text);
              },
              sendEnter: () => {
                if (!activeHandle) return false;
                return activeHandle.inputKey("Enter");
              },
              focusTerminal: opts.focusTerminal,
            };
            clearEntry();
            unregister = registerGridV2Terminal(entry);
          };

          const wrappedCallbacks: GridStreamCallbacks = {
            ...callbacks,
            onSubscribed: (msg) => {
              streamSubscribed = true;
              streamIsOwner = msg.isOwner;
              syncRegistration();
              callbacks.onSubscribed?.(msg);
            },
            onUnsubscribed: (msg) => {
              streamSubscribed = false;
              streamIsOwner = false;
              clearEntry();
              callbacks.onUnsubscribed?.(msg);
            },
            onTerminalEvent: (ev) => {
              if (ev.event.type === "ownershipChanged") {
                streamIsOwner = ev.event.isOwner;
                syncRegistration();
              }
              callbacks.onTerminalEvent?.(ev);
            },
          };

          const handle = target.subscribe(subOpts, wrappedCallbacks);
          activeHandle = handle;
          // If already marked subscribed synchronously in tests, register immediately.
          if (handle.subscribed && !streamSubscribed && !streamIsOwner) {
            streamSubscribed = handle.subscribed;
            streamIsOwner = handle.isOwner;
            syncRegistration();
          }

          return new Proxy(handle, {
            get(hTarget, hProp, hReceiver) {
              if (hProp === "unsubscribe") {
                return () => {
                  streamSubscribed = false;
                  clearEntry();
                  return hTarget.unsubscribe();
                };
              }
              const val = Reflect.get(hTarget, hProp, hReceiver);
              return typeof val === "function" ? val.bind(hTarget) : val;
            },
          });
        };
      }
      const val = Reflect.get(target, prop, receiver);
      return typeof val === "function" ? val.bind(target) : val;
    },
  });

  return {
    mux,
    dispose: () => {
      disposed = true;
      clearEntry();
    },
  };
}
