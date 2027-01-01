import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  FloatingPortal,
  autoUpdate,
  flip,
  offset,
  shift,
  useClick,
  useDismiss,
  useFloating,
  useInteractions,
  useRole,
} from "@floating-ui/react";
import { sendGridV2Terminal, uploadGridV2TabFile } from "@/api/grid-v2-client";
import { ComposeStrip, type ComposeTerminalAdapter } from "@/components/compose-strip";
import { Control } from "@/components/control";
import { useOptionalToast } from "@/components/toast";
import {
  useGridV2Workspace,
  type GridV2LiveSnapshot,
} from "@/contexts/grid-v2-workspace-context";
import { useIsMobile } from "@/hooks/use-is-mobile";
import { useOccludes } from "@/hooks/use-occludes";
import type { ComposeAttachment } from "@/lib/compose-draft-store";
import {
  COMPOSE_STRIP_ATTACH_EVENT,
  type ComposeStripAttachDetail,
} from "@/lib/compose-strip-events";
import { resolveTabDisplayTitle } from "@/lib/grid-v2-display-name";
import { focusedTabIdForPage } from "@/lib/grid-v2-layout";
import { findPaneByTab, type TabV2 } from "@/types/grid-v2";
import { getGridV2Terminal } from "./grid-v2-terminal-registry";

export type GridV2ComposeRevalidationResult =
  | { ok: true; tab: TabV2 }
  | { ok: false; reason: string };

/**
 * Atomically revalidate a Page compose target against the latest live workspace
 * snapshot immediately before sending any bytes (`SHL-199`, `docs/specs/compose.md`).
 */
export function revalidateGridV2ComposeTarget(
  snapshot: GridV2LiveSnapshot,
  expectedHostId: string,
  expectedPageId: string,
  targetTabId: string,
): GridV2ComposeRevalidationResult {
  if (!snapshot.workspace || snapshot.hostId !== expectedHostId) {
    return {
      ok: false,
      reason: "Active host changed — send aborted and draft preserved.",
    };
  }
  if (snapshot.selection.selected_page_id !== expectedPageId) {
    return {
      ok: false,
      reason: "Selected Page changed — send aborted and draft preserved.",
    };
  }
  const tab = snapshot.workspace.tabs[targetTabId];
  if (!tab || tab.page_id !== expectedPageId || tab.kind !== "terminal") {
    return {
      ok: false,
      reason: "Target terminal was moved or closed — send aborted and draft preserved.",
    };
  }
  if (!snapshot.selection.visible_tab_ids.includes(targetTabId)) {
    return {
      ok: false,
      reason: "Target terminal is no longer visible — send aborted and draft preserved.",
    };
  }
  const rec = snapshot.reconciledTabs[targetTabId];
  if (rec?.terminal?.state !== "live") {
    return {
      ok: false,
      reason: `Target terminal is ${rec?.terminal?.state ?? "not live"} — send aborted and draft preserved.`,
    };
  }
  return { ok: true, tab };
}

/**
 * Single Page-level docked `ComposeStrip` controller (`SHL-199`).
 *
 * - Derives visible terminal Tabs on the active Page.
 * - Defaults to the last focused visible terminal on that Page.
 * - Stays mounted at a stable height when focus moves to a sibling Plan,
 *   Webview, or Settings Pane while any terminal remains visible.
 * - Hides (`return null`) ONLY when zero terminal Tabs are visible on the Page.
 * - Revalidates host, Page, target existence, visibility, and liveness
 *   immediately before delivery.
 */
export function GridV2PageCompose() {
  const ctx = useGridV2Workspace();
  const isMobile = useIsMobile();
  const toast = useOptionalToast();
  const {
    hostKey,
    workspace,
    selectedPage,
    selection,
    reconciledTabs,
    maximizedTabId,
    getLiveSnapshot,
  } = ctx;

  const [targetByPage, setTargetByPage] = useState<Record<string, string>>({});
  const [pickerOpen, setPickerOpen] = useState(false);

  const visibleTerminalTabs = useMemo<TabV2[]>(() => {
    if (!workspace || !selectedPage?.layout) return [];

    let renderedIds: string[];
    if (maximizedTabId && findPaneByTab(selectedPage.layout, maximizedTabId)) {
      renderedIds = [maximizedTabId];
    } else if (isMobile) {
      const focusedId = focusedTabIdForPage(selectedPage);
      renderedIds = focusedId ? [focusedId] : [];
    } else {
      renderedIds = selection.visible_tab_ids;
    }

    return renderedIds
      .map((id) => workspace.tabs[id])
      .filter((t): t is TabV2 => Boolean(t) && t.kind === "terminal");
  }, [workspace, selectedPage, maximizedTabId, isMobile, selection.visible_tab_ids]);

  const pageScopeKey =
    workspace && selectedPage ? `${hostKey}:${selectedPage.id}` : null;

  // Track the last focused visible terminal on each Page.
  useEffect(() => {
    if (!pageScopeKey || !selection.focused_tab_id) return;
    const focusedIsVisibleTerminal = visibleTerminalTabs.some(
      (t) => t.id === selection.focused_tab_id,
    );
    if (!focusedIsVisibleTerminal) return;
    setTargetByPage((prev) => {
      if (prev[pageScopeKey] === selection.focused_tab_id) return prev;
      return { ...prev, [pageScopeKey]: selection.focused_tab_id! };
    });
  }, [pageScopeKey, selection.focused_tab_id, visibleTerminalTabs]);

  // Close target picker popover when Page or visibility changes away.
  useEffect(() => {
    setPickerOpen(false);
  }, [pageScopeKey]);

  // Switch target immediately when a file drop/paste targets a visible terminal
  // Tab on this Page so ComposeStrip drains the handoff queue into that Tab.
  useEffect(() => {
    if (!pageScopeKey) return;
    const scopeKey = pageScopeKey;
    function onAttachEvent(ev: Event) {
      const targetId = (ev as CustomEvent<ComposeStripAttachDetail | undefined>).detail?.targetId;
      if (!targetId) return;
      if (!visibleTerminalTabs.some((t) => t.id === targetId)) return;
      setTargetByPage((prev) =>
        prev[scopeKey] === targetId ? prev : { ...prev, [scopeKey]: targetId },
      );
    }
    document.addEventListener(COMPOSE_STRIP_ATTACH_EVENT, onAttachEvent);
    return () => document.removeEventListener(COMPOSE_STRIP_ATTACH_EVENT, onAttachEvent);
  }, [pageScopeKey, visibleTerminalTabs]);

  const selectedTargetTab = useMemo<TabV2 | null>(() => {
    if (visibleTerminalTabs.length === 0) return null;
    if (pageScopeKey) {
      const preferredId = targetByPage[pageScopeKey];
      if (preferredId) {
        const found = visibleTerminalTabs.find((t) => t.id === preferredId);
        if (found) return found;
      }
    }
    return visibleTerminalTabs[0];
  }, [visibleTerminalTabs, pageScopeKey, targetByPage]);

  const targetMetaRef = useRef<{
    hostId: string;
    pageId: string;
    tabId: string;
    hostKey: string;
  } | null>(null);

  targetMetaRef.current =
    workspace && selectedPage && selectedTargetTab
      ? {
          hostId: workspace.host_id,
          pageId: selectedPage.id,
          tabId: selectedTargetTab.id,
          hostKey,
        }
      : null;

  const { refs, floatingStyles, context } = useFloating({
    open: pickerOpen,
    onOpenChange: setPickerOpen,
    placement: "top-start",
    whileElementsMounted: autoUpdate,
    middleware: [offset(6), flip(), shift({ padding: 8 })],
  });
  const click = useClick(context);
  const dismiss = useDismiss(context);
  const role = useRole(context, { role: "listbox" });
  const { getReferenceProps, getFloatingProps } = useInteractions([
    click,
    dismiss,
    role,
  ]);
  useOccludes("transient", pickerOpen);

  const handleSend = useCallback(
    async (text: string, mode: "submit" | "insert" | "enter") => {
      const captured = targetMetaRef.current;
      if (!captured) {
        throw new Error("No visible terminal target — draft preserved.");
      }

      const snap = getLiveSnapshot();
      const check = revalidateGridV2ComposeTarget(
        snap,
        captured.hostId,
        captured.pageId,
        captured.tabId,
      );
      if (!check.ok) {
        throw new Error(check.reason);
      }

      const liveEntry = getGridV2Terminal(snap.hostKey, captured.tabId);
      if (liveEntry) {
        if (!liveEntry.canWrite()) {
          throw new Error(
            "Terminal stream is read-only or disconnected — draft preserved.",
          );
        }
        const ok =
          mode === "enter"
            ? liveEntry.sendEnter()
            : mode === "insert"
              ? liveEntry.sendInsert(text)
              : liveEntry.sendSubmit(text);
        if (!ok) {
          throw new Error("Terminal stream failed to transmit — draft preserved.");
        }
        return;
      }

      await sendGridV2Terminal(
        {
          tab_id: captured.tabId,
          ...(mode === "enter" ? {} : { text }),
          enter: mode !== "insert",
        },
        snap.connection,
      );
    },
    [getLiveSnapshot],
  );

  const handleUpload = useCallback(
    async (files: File[]): Promise<ComposeAttachment[]> => {
      const captured = targetMetaRef.current;
      if (!captured) {
        throw new Error("No visible terminal target — upload aborted.");
      }

      const snap = getLiveSnapshot();
      const tab = snap.workspace?.tabs[captured.tabId];
      if (!snap.workspace || snap.hostId !== captured.hostId || !tab || tab.kind !== "terminal") {
        throw new Error("Target terminal is no longer available — upload aborted.");
      }

      const uploaded: ComposeAttachment[] = [];
      let lastError: string | null = null;
      for (const file of files) {
        try {
          const resp = await uploadGridV2TabFile(captured.tabId, file, snap.connection);
          if (resp.ok && resp.path) {
            uploaded.push({ path: resp.path, file });
          }
        } catch (err: unknown) {
          const message =
            err instanceof Error && err.message
              ? err.message
              : `Failed to upload ${file.name}`;
          lastError = message;
          toast?.addToast(message, "error");
        }
      }
      if (uploaded.length === 0 && lastError && !toast) {
        throw new Error(lastError);
      }
      return uploaded;
    },
    [getLiveSnapshot, toast],
  );

  const handleEscapeToTerminal = useCallback(() => {
    const captured = targetMetaRef.current;
    if (!captured) return;
    getGridV2Terminal(captured.hostKey, captured.tabId)?.focusTerminal?.();
  }, []);

  const selectedTargetTitle = selectedTargetTab
    ? resolveTabDisplayTitle(selectedTargetTab, reconciledTabs[selectedTargetTab.id])
    : "";

  const terminalAdapter = useMemo<ComposeTerminalAdapter | null>(() => {
    if (!workspace || !selectedTargetTab) return null;
    return {
      draftKey: `grid-v2:${workspace.host_id}:${selectedTargetTab.id}`,
      targetId: selectedTargetTab.id,
      label: selectedTargetTitle,
      canUpload: true,
      onUpload: handleUpload,
      onSend: handleSend,
    };
  }, [workspace, selectedTargetTab, selectedTargetTitle, handleUpload, handleSend]);

  if (!workspace || !selectedPage || !selectedTargetTab || !terminalAdapter) {
    return null;
  }

  const targetPicker = (
    <>
      <Control
        ref={refs.setReference}
        variant="icon"
        box="auto"
        open={pickerOpen}
        data-testid="grid-v2-compose-target-picker"
        data-target-tab-id={selectedTargetTab.id}
        aria-label={`Compose target: ${selectedTargetTitle}`}
        aria-expanded={pickerOpen}
        aria-haspopup="listbox"
        {...getReferenceProps({
          onMouseDown: (e) => e.preventDefault(),
        })}
        rest="border-border bg-bg-card text-text-primary hover:border-text-secondary"
        className="gap-1.5 px-2 text-[11px] font-mono max-w-[180px]"
      >
        <span aria-hidden="true" className="text-text-muted shrink-0">
          &gt;_
        </span>
        <span className="truncate">{selectedTargetTitle}</span>
        <span aria-hidden="true" className="text-text-muted shrink-0">
          ▾
        </span>
      </Control>

      {pickerOpen && (
        <FloatingPortal>
          <div
            ref={refs.setFloating}
            style={floatingStyles}
            data-testid="grid-v2-compose-target-menu"
            className="z-50 min-w-[220px] max-w-[300px] rounded border border-border bg-bg-card p-1 shadow-xl font-mono text-xs"
            {...getFloatingProps()}
          >
            <div className="px-2 py-1 text-[10px] uppercase tracking-wider text-text-muted">
              Send to terminal
            </div>
            {visibleTerminalTabs.map((t) => {
              const selected = t.id === selectedTargetTab.id;
              const cwd =
                reconciledTabs[t.id]?.terminal?.cwd ??
                t.terminal?.spawn?.cwd ??
                "";
              return (
                <button
                  key={t.id}
                  type="button"
                  role="option"
                  aria-selected={selected}
                  data-testid={`grid-v2-compose-target-option-${t.id}`}
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() => {
                    if (pageScopeKey) {
                      setTargetByPage((prev) => ({
                        ...prev,
                        [pageScopeKey]: t.id,
                      }));
                    }
                    setPickerOpen(false);
                  }}
                  className={`flex w-full items-center justify-between gap-2 rounded px-2 py-1.5 text-left hover:bg-bg-hover ${
                    selected ? "bg-accent/15 text-text-primary" : "text-text-secondary"
                  }`}
                >
                  <span className="flex items-center gap-1.5 min-w-0">
                    <span aria-hidden="true" className="text-text-muted shrink-0">
                      &gt;_
                    </span>
                    <span className="min-w-0">
                      <span className="block truncate font-medium text-text-primary">
                        {resolveTabDisplayTitle(t, reconciledTabs[t.id])}
                      </span>
                      {cwd && (
                        <span className="block truncate text-[10px] text-text-muted">
                          {cwd}
                        </span>
                      )}
                    </span>
                  </span>
                  {selected && (
                    <span aria-hidden="true" className="text-accent shrink-0">
                      ✓
                    </span>
                  )}
                </button>
              );
            })}
          </div>
        </FloatingPortal>
      )}
    </>
  );

  return (
    <div
      data-testid="grid-v2-page-compose"
      data-target-tab-id={selectedTargetTab.id}
      className="shrink-0"
    >
      <ComposeStrip
        dockedInTile
        terminalAdapter={terminalAdapter}
        targetPicker={targetPicker}
        onEscapeToTerminal={handleEscapeToTerminal}
      />
    </div>
  );
}
