import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { GridTerminalExportHandle } from "@/components/grid-terminal/grid-terminal";
import type { DagZoomCommand } from "@/components/plan/dag-canvas";
import { useOptionalToast } from "@/components/toast";
import { useOptionalClientTabs } from "@/contexts/client-tabs-context";
import { useIsMobile } from "@/hooks/use-is-mobile";
import {
  PAGE_SPLIT_GAP_PX,
  clampPageSplitWeightsDrag,
  computePageGeometry,
  equalizePageWeights,
  normalizePageWeights,
  resolvePageDropTarget,
  type PageDropTarget,
  type PageRect,
} from "@/lib/grid-v2-layout";
import {
  clearActiveGridTabDrag,
  hasGridV2TabDragType,
  readGridV2TabDragData,
  resolveGridV2TabDragMove,
  type GridV2TabDragMoveResolution,
} from "@/lib/grid-v2-tab-drag";
import {
  TileDragContext,
  type TileDragPosture,
} from "@/lib/tile-drag-context";
import {
  findPaneByTab,
  topLeftPane,
  type LayoutNodeV2,
  type LayoutPaneNode,
  type PageV2,
  type PlanTabViewport,
  type ReconciledTabV2,
  type SplitDir,
  type TabKind,
  type TabMoveTarget,
  type WorkspaceDocV2,
  type WorkspaceSelection,
} from "@/types/grid-v2";
import { GridV2PaneTabBar } from "./grid-v2-pane-tab-bar";
import {
  GridV2ClientTabBody,
  GridV2ClientTabPane,
  GridV2ClientTabToolbar,
} from "./grid-v2-client-tab-pane";
import type {
  PlanActionCommand,
  PlanTabSummary,
} from "./grid-v2-plan-tab-view";
import { GridV2TabToolbar } from "./grid-v2-tab-toolbar";
import { GridV2TabView } from "./grid-v2-tab-view";

export interface GridV2StageProps {
  page: PageV2;
  workspace: WorkspaceDocV2;
  reconciledTabs: Record<string, ReconciledTabV2>;
  selection: WorkspaceSelection;
  maximizedTabId: string | null;
  liveViews?: boolean;
  onSelectTab: (tabId: string) => void;
  onSplitTab: (tabId: string, dir: SplitDir) => void;
  onCloseTab: (tabId: string) => void;
  onToggleMaximize: (tabId: string) => void;
  onCreateTabInPane: (anchorTabId: string, kind: TabKind) => void;
  onOpenSettings?: () => void;
  onRenameTab: (tabId: string, title: string) => void;
  onMoveTab: (tabId: string, target: TabMoveTarget) => void;
  onInvalidDrop?: (resolution: Extract<GridV2TabDragMoveResolution, { ok: false }>) => void;
  onCommitSplitWeights: (path: number[], weights: number[]) => void;
  onRespawnTab?: (tabId: string) => void;
  onUpdateWebviewUrl?: (tabId: string, url: string) => void;
  onUpdateSettingsSection?: (tabId: string, section: string) => void;
  onUpdatePlanMode?: (tabId: string, mode: "dag" | "list") => void;
  onUpdatePlanViewport?: (tabId: string, viewport: PlanTabViewport) => void;
  onAssignHostOperator?: (tabId: string) => void;
  onClearHostOperator?: () => void;
  onAssignPlanOperator?: (planKey: string, tabId: string) => void;
  onClearPlanOperator?: (planKey: string) => void;
  findOpenTabId?: string | null;
  onFindOpenChange?: (tabId: string, open: boolean) => void;
  onExportTab?: (tabId: string, format: "txt" | "md") => void;
  onRegisterExportHandle?: (
    tabId: string,
    handle: GridTerminalExportHandle | null,
  ) => void;
  onOpenPlanPicker?: () => void;
}

function pathKey(path: number[]): string {
  return path.length === 0 ? "root" : path.join(".");
}

function countLayoutPanes(node: LayoutNodeV2 | null): number {
  if (!node) return 0;
  if (node.type === "pane") return 1;
  return node.children.reduce((acc, ch) => acc + countLayoutPanes(ch), 0);
}

function PageSplitSash({
  path,
  dir,
  index,
  weights,
  containerEl,
  onResizeDragChange,
  onPreviewWeights,
  onCommitWeights,
}: {
  path: number[];
  dir: SplitDir;
  index: number;
  weights: number[];
  containerEl: HTMLDivElement | null;
  onResizeDragChange: (dragging: boolean) => void;
  onPreviewWeights: (path: number[], weights: number[]) => void;
  onCommitWeights: (path: number[], weights: number[]) => void;
}) {
  const [dragging, setDragging] = useState(false);
  const weightsRef = useRef(weights);
  weightsRef.current = weights;
  const isHorizontal = dir === "h";

  const onPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0 || !containerEl) return;
    e.preventDefault();
    e.stopPropagation();

    const rect = containerEl.getBoundingClientRect();
    const totalGap = Math.max(0, weightsRef.current.length - 1) * PAGE_SPLIT_GAP_PX;
    const axisPx = Math.max(1, (isHorizontal ? rect.width : rect.height) - totalGap);
    const start = isHorizontal ? e.clientX : e.clientY;
    const baseWeights = [...weightsRef.current];
    let latest = baseWeights;
    let moved = false;
    setDragging(true);
    onResizeDragChange(true);

    const onMove = (ev: PointerEvent) => {
      const cur = isHorizontal ? ev.clientX : ev.clientY;
      const delta = cur - start;
      if (Math.abs(delta) < 2 && !moved) return;
      moved = true;
      latest = clampPageSplitWeightsDrag(baseWeights, index, delta, axisPx, dir);
      onPreviewWeights(path, latest);
    };
    const onUp = () => {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
      window.removeEventListener("pointercancel", onUp);
      setDragging(false);
      onResizeDragChange(false);
      if (moved) onCommitWeights(path, latest);
    };
    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
    window.addEventListener("pointercancel", onUp);
  };

  return (
    <div
      role="separator"
      aria-orientation={isHorizontal ? "vertical" : "horizontal"}
      data-testid={`grid-v2-sash-${pathKey(path)}-${index}`}
      onPointerDown={onPointerDown}
      onDoubleClick={(e) => {
        e.preventDefault();
        e.stopPropagation();
        onCommitWeights(path, equalizePageWeights(weights.length));
      }}
      className={`shrink-0 select-none ${
        isHorizontal ? "w-[6px] cursor-col-resize" : "h-[6px] cursor-row-resize"
      } ${dragging ? "bg-accent" : "bg-border/60 hover:bg-accent/60"}`}
    />
  );
}

function ClientSplitSash({
  dir,
  ratio,
  containerEl,
  onResizeDragChange,
  onRatioChange,
}: {
  dir: SplitDir;
  ratio: number;
  containerEl: HTMLDivElement | null;
  onResizeDragChange: (dragging: boolean) => void;
  onRatioChange: (nextRatio: number) => void;
}) {
  const [dragging, setDragging] = useState(false);
  const ratioRef = useRef(ratio);
  ratioRef.current = ratio;
  const isHorizontal = dir === "h";

  const onPointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0 || !containerEl) return;
    e.preventDefault();
    e.stopPropagation();

    const rect = containerEl.getBoundingClientRect();
    const axisPx = Math.max(1, (isHorizontal ? rect.width : rect.height) - PAGE_SPLIT_GAP_PX);
    const start = isHorizontal ? e.clientX : e.clientY;
    const baseRatio = ratioRef.current;
    setDragging(true);
    onResizeDragChange(true);

    const onMove = (ev: PointerEvent) => {
      const cur = isHorizontal ? ev.clientX : ev.clientY;
      const delta = cur - start;
      onRatioChange(baseRatio + delta / axisPx);
    };
    const onUp = () => {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
      window.removeEventListener("pointercancel", onUp);
      setDragging(false);
      onResizeDragChange(false);
    };
    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
    window.addEventListener("pointercancel", onUp);
  };

  return (
    <div
      role="separator"
      aria-orientation={isHorizontal ? "vertical" : "horizontal"}
      aria-label="Resize client-local pane"
      data-testid="grid-v2-client-split-sash"
      onPointerDown={onPointerDown}
      onDoubleClick={(e) => {
        e.preventDefault();
        e.stopPropagation();
        onRatioChange(0.5);
      }}
      className={`shrink-0 select-none ${
        isHorizontal ? "w-[6px] cursor-col-resize" : "h-[6px] cursor-row-resize"
      } ${dragging ? "bg-accent" : "bg-border/60 hover:bg-accent/60"}`}
    />
  );
}

/**
 * Clean-break v2 Page split stage (`LayoutNodeV2`).
 *
 * Renders adaptive per-Pane headers (`GridV2PaneTabBar` when `tab_ids.length >= 2`
 * + shared `GridV2TabToolbar`), `GridV2TabView` bodies, live `ResizeObserver`
 * pane width measurement for progressive toolbar folding, `TileDragContext`
 * posture, and `application/x-grid-tab+json` stage drop handling.
 * Internal `pane_<ULID>` IDs never appear in the DOM or public callbacks.
 */
export function GridV2Stage({
  page,
  workspace,
  reconciledTabs,
  selection,
  maximizedTabId,
  liveViews = false,
  onSelectTab,
  onSplitTab,
  onCloseTab,
  onToggleMaximize,
  onCreateTabInPane,
  onOpenSettings,
  onRenameTab,
  onMoveTab,
  onInvalidDrop,
  onCommitSplitWeights,
  onRespawnTab,
  onUpdateWebviewUrl,
  onUpdateSettingsSection,
  onUpdatePlanMode,
  onUpdatePlanViewport,
  onAssignHostOperator,
  onClearHostOperator,
  onAssignPlanOperator,
  onClearPlanOperator,
  findOpenTabId,
  onFindOpenChange,
  onExportTab,
  onRegisterExportHandle,
  onOpenPlanPicker,
}: GridV2StageProps) {
  const toast = useOptionalToast();
  const clientTabs = useOptionalClientTabs();
  const isMobile = useIsMobile();
  const stageRef = useRef<HTMLDivElement | null>(null);
  const clientSplitContainerRef = useRef<HTMLDivElement | null>(null);
  const splitRefs = useRef<Map<string, HTMLDivElement | null>>(new Map());
  const paneRefs = useRef<Map<string, HTMLDivElement | null>>(new Map());

  const [previewWeightsMap, setPreviewWeightsMap] = useState<Record<string, number[]>>({});
  const [paneWidths, setPaneWidths] = useState<Record<string, number>>({});
  const [resizingSash, setResizingSash] = useState(false);
  const [draggingTabId, setDraggingTabId] = useState<string | null>(null);
  const [dropTarget, setDropTarget] = useState<PageDropTarget | null>(null);
  const [stageRectForPreview, setStageRectForPreview] = useState<PageRect | null>(null);
  const [planSummaries, setPlanSummaries] = useState<Record<string, PlanTabSummary>>({});
  const [planZoomCommands, setPlanZoomCommands] = useState<Record<string, DagZoomCommand>>({});
  const [planActionCommands, setPlanActionCommands] = useState<Record<string, PlanActionCommand>>({});
  const zoomSeqRef = useRef(0);
  const actionSeqRef = useRef(0);

  const handlePlanSummaryChange = useCallback(
    (tabId: string, summary: PlanTabSummary | null) => {
      setPlanSummaries((prev) => {
        if (summary === null) {
          if (!(tabId in prev)) return prev;
          const next = { ...prev };
          delete next[tabId];
          return next;
        }
        const cur = prev[tabId];
        if (
          cur &&
          cur.done === summary.done &&
          cur.total === summary.total &&
          cur.zoom === summary.zoom &&
          cur.paused === summary.paused &&
          cur.authority === summary.authority &&
          cur.baseBranch === summary.baseBranch
        ) {
          return prev;
        }
        return { ...prev, [tabId]: summary };
      });
    },
    [],
  );

  const handlePlanZoomAction = useCallback(
    (tabId: string, cmd: { delta?: number; fit?: boolean }) => {
      const id = ++zoomSeqRef.current;
      setPlanZoomCommands((prev) => ({
        ...prev,
        [tabId]: { id, ...cmd },
      }));
    },
    [],
  );

  const handlePlanAction = useCallback(
    (tabId: string, type: "toggle_pause" | "retarget" | "edit_authority" | "edit_base_branch") => {
      const id = ++actionSeqRef.current;
      setPlanActionCommands((prev) => ({
        ...prev,
        [tabId]: { id, type },
      }));
    },
    [],
  );

  useEffect(() => {
    setPreviewWeightsMap({});
  }, [page.id, page.layout]);

  // Measure each Pane slot's width for progressive toolbar folding.
  useEffect(() => {
    if (typeof ResizeObserver === "undefined") return;
    const observers: ResizeObserver[] = [];
    for (const [key, el] of paneRefs.current.entries()) {
      if (!el) continue;
      const measure = () => {
        const w = Math.round(el.getBoundingClientRect().width || el.clientWidth);
        if (w > 0) {
          setPaneWidths((prev) => (prev[key] === w ? prev : { ...prev, [key]: w }));
        }
      };
      measure();
      const ro = new ResizeObserver(measure);
      ro.observe(el);
      observers.push(ro);
    }
    return () => {
      for (const ro of observers) ro.disconnect();
    };
  }, [page.id, page.layout, maximizedTabId, isMobile]);

  const handlePreviewWeights = useCallback((path: number[], weights: number[]) => {
    setPreviewWeightsMap((prev) => ({ ...prev, [pathKey(path)]: weights }));
  }, []);

  const handleCommitWeights = useCallback(
    (path: number[], weights: number[]) => {
      setPreviewWeightsMap((prev) => {
        const next = { ...prev };
        delete next[pathKey(path)];
        return next;
      });
      onCommitSplitWeights(path, weights);
    },
    [onCommitSplitWeights],
  );

  const paneCount = useMemo(() => countLayoutPanes(page.layout), [page.layout]);

  const dragPosture: TileDragPosture = resizingSash
    ? "resize"
    : draggingTabId !== null
      ? "move"
      : "idle";

  const computeDropAtPoint = useCallback(
    (clientX: number, clientY: number, sourceTabId: string): {
      stageRect: PageRect;
      target: PageDropTarget | null;
    } => {
      const el = stageRef.current;
      if (!el || !page.layout) {
        return { stageRect: { x: 0, y: 0, w: 0, h: 0 }, target: null };
      }
      const r = el.getBoundingClientRect();
      const stageRect: PageRect = {
        x: r.left,
        y: r.top,
        w: r.width,
        h: r.height,
      };
      if (stageRect.w <= 0 || stageRect.h <= 0) {
        return { stageRect, target: null };
      }
      const geom = computePageGeometry(page.layout, stageRect, PAGE_SPLIT_GAP_PX);
      const target = resolvePageDropTarget(
        stageRect,
        geom.panes,
        { x: clientX, y: clientY },
        sourceTabId,
        PAGE_SPLIT_GAP_PX,
      );
      return { stageRect, target };
    },
    [page.layout],
  );

  const handleStageDragOver = useCallback(
    (e: React.DragEvent<HTMLDivElement>) => {
      if (!hasGridV2TabDragType(e.dataTransfer)) return;
      e.preventDefault();
      try {
        e.dataTransfer.dropEffect = "move";
      } catch {
        // Ignore read-only synthetic DataTransfer mocks.
      }
      const sourceId = draggingTabId ?? "";
      const { stageRect, target } = computeDropAtPoint(e.clientX, e.clientY, sourceId);
      setStageRectForPreview(stageRect);
      setDropTarget(target);
    },
    [computeDropAtPoint, draggingTabId],
  );

  const handleStageDragLeave = useCallback((e: React.DragEvent<HTMLDivElement>) => {
    if (e.currentTarget.contains(e.relatedTarget as Node | null)) return;
    setDropTarget(null);
  }, []);

  const handleDropOnPaneOrStage = useCallback(
    (e: React.DragEvent<HTMLDivElement>, fallbackPaneTabId?: string) => {
      if (!hasGridV2TabDragType(e.dataTransfer)) return;
      e.preventDefault();
      e.stopPropagation();

      const payload = readGridV2TabDragData(e.dataTransfer);
      setDropTarget(null);
      setDraggingTabId(null);
      if (!payload) return;

      const resolution = resolveGridV2TabDragMove(workspace, payload);
      if (!resolution.ok) {
        toast?.addToast(resolution.message, "error");
        onInvalidDrop?.(resolution);
        return;
      }

      const { stageRect, target } = computeDropAtPoint(
        e.clientX,
        e.clientY,
        resolution.tabId,
      );

      let resolved = target;
      if (!resolved && fallbackPaneTabId && fallbackPaneTabId !== resolution.tabId) {
        const samePane = findPaneByTab(page.layout, fallbackPaneTabId)?.tab_ids.includes(
          resolution.tabId,
        );
        if (!samePane) {
          resolved = {
            mode: "tab_pane",
            targetTabId: fallbackPaneTabId,
            previewRect: stageRect,
            label: "Stack into pane",
            valid: true,
          };
        }
      }
      if (!resolved) return;

      if (!resolved.valid) {
        toast?.addToast(resolved.invalidReason ?? resolved.label, "info");
        return;
      }

      if (resolved.mode === "tab_pane") {
        onMoveTab(resolution.tabId, {
          mode: "tab_pane",
          target_tab_id: resolved.targetTabId,
        });
      } else {
        onMoveTab(resolution.tabId, {
          mode: "split_tab",
          target_tab_id: resolved.targetTabId,
          dir: resolved.dir,
          side: resolved.splitSide,
          ratio: resolved.ratio,
        });
      }
    },
    [
      computeDropAtPoint,
      onInvalidDrop,
      onMoveTab,
      page.layout,
      toast,
      workspace,
    ],
  );

  const handleFindTab = useCallback(
    (tabId: string) => {
      onSelectTab(tabId);
      onFindOpenChange?.(tabId, true);
    },
    [onFindOpenChange, onSelectTab],
  );

  const handleMoveTabToPage = useCallback(
    (tabId: string, targetPageId: string) => {
      onMoveTab(tabId, {
        mode: "page_top_left",
        target_page_id: targetPageId,
      });
    },
    [onMoveTab],
  );

  const handleMoveTabToNewPage = useCallback(
    (tabId: string) => {
      onMoveTab(tabId, {
        mode: "new_page",
      });
    },
    [onMoveTab],
  );

  const hasClientTabs = Boolean(clientTabs && clientTabs.tabs.length > 0);
  const showClientSplitBeside = Boolean(
    hasClientTabs && clientTabs?.splitBeside && !isMobile,
  );
  const dockedClientTabs =
    hasClientTabs && clientTabs && !clientTabs.splitBeside ? clientTabs.tabs : [];

  const dockedHostActiveTabId = useMemo(() => {
    if (dockedClientTabs.length === 0 || !page.layout) return null;
    if (selection.focused_tab_id) {
      const focusedPane = findPaneByTab(page.layout, selection.focused_tab_id);
      if (focusedPane) return focusedPane.active_tab_id;
    }
    return topLeftPane(page.layout)?.active_tab_id ?? null;
  }, [dockedClientTabs.length, page.layout, selection.focused_tab_id]);

  const handleSelectHostTabFromPane = useCallback(
    (tabId: string) => {
      if (clientTabs && !clientTabs.splitBeside && clientTabs.activeClientTabId !== null) {
        clientTabs.focusClientTab(null);
      }
      onSelectTab(tabId);
    },
    [clientTabs, onSelectTab],
  );

  const renderPane = (pane: LayoutPaneNode, path: number[]) => {
    const activeTabId = pane.active_tab_id;
    const activeTab = workspace.tabs[activeTabId];
    const isDockedPane =
      dockedClientTabs.length > 0 && activeTabId === dockedHostActiveTabId;
    const paneClientTabs = isDockedPane ? dockedClientTabs : [];
    const activeDockedClientTab =
      isDockedPane && clientTabs?.activeClientTab ? clientTabs.activeClientTab : null;
    const isFocusedPane =
      selection.focused_tab_id === activeTabId || Boolean(activeDockedClientTab);
    const isSolo = pane.tab_ids.length + paneClientTabs.length <= 1;
    const slotKey = pathKey(path);
    const measuredWidth = paneWidths[slotKey];

    return (
      <div
        key={`slot-${slotKey}`}
        ref={(el) => {
          if (el) paneRefs.current.set(slotKey, el);
          else paneRefs.current.delete(slotKey);
        }}
        data-testid={`grid-v2-pane-slot-${activeTabId}`}
        data-focused-pane={String(isFocusedPane)}
        data-pane-tab-count={String(pane.tab_ids.length)}
        data-active-client-tab-id={activeDockedClientTab?.id ?? ""}
        onDrop={(e) => handleDropOnPaneOrStage(e, activeTabId)}
        className={`flex flex-col h-full min-h-0 min-w-0 rounded border overflow-hidden ${
          activeDockedClientTab
            ? "border-dashed border-accent/70"
            : isFocusedPane
              ? "border-accent"
              : "border-border"
        }`}
      >
        {!isSolo && (
          <GridV2PaneTabBar
            pane={pane}
            workspace={workspace}
            reconciledTabs={reconciledTabs}
            clientTabs={paneClientTabs}
            activeClientTabId={activeDockedClientTab?.id ?? null}
            onSelectTab={handleSelectHostTabFromPane}
            onCloseTab={onCloseTab}
            onCreateTabInPane={onCreateTabInPane}
            onOpenSettings={onOpenSettings}
            onRenameTab={onRenameTab}
            onFocusClientTab={(cid) => clientTabs?.focusClientTab(cid)}
            onCloseClientTab={(cid) => clientTabs?.closeClientTab(cid)}
            onDragStartTab={(tid) => setDraggingTabId(tid)}
            onDragEndTab={() => {
              clearActiveGridTabDrag();
              setDraggingTabId(null);
              setDropTarget(null);
            }}
          />
        )}

        {activeDockedClientTab ? (
          <div
            data-testid="grid-v2-client-pane"
            data-client-tab-id={activeDockedClientTab.id}
            data-client-tab-kind={activeDockedClientTab.kind}
            data-client-split-beside="false"
            className="flex flex-1 flex-col min-h-0 min-w-0 overflow-hidden"
          >
            <GridV2ClientTabToolbar
              tab={activeDockedClientTab}
              canSplitBeside={!isMobile}
              splitBeside={false}
              splitDir={clientTabs?.splitDir ?? "h"}
              onToggleSplitBeside={() => clientTabs?.setSplitBeside(true)}
              onClose={() => clientTabs?.closeClientTab(activeDockedClientTab.id)}
            />
            <div className="flex-1 min-h-0 min-w-0">
              <GridV2ClientTabBody
                tab={activeDockedClientTab}
                onOpenPlanPicker={onOpenPlanPicker}
              />
            </div>
          </div>
        ) : (
          <>
            {activeTab && (
              <GridV2TabToolbar
                tab={activeTab}
                reconciled={reconciledTabs[activeTab.id]}
                reconciledTabs={reconciledTabs}
                workspace={workspace}
                selection={selection}
                isSolo={isSolo}
                paneCount={paneCount}
                paneWidth={measuredWidth}
                isMaximized={maximizedTabId === activeTab.id}
                onSelectTab={handleSelectHostTabFromPane}
                onSplitTab={onSplitTab}
                onCloseTab={onCloseTab}
                onToggleMaximize={onToggleMaximize}
                onCreateTabInPane={onCreateTabInPane}
                onRenameTab={onRenameTab}
                onMoveTabToPage={handleMoveTabToPage}
                onMoveTabToNewPage={handleMoveTabToNewPage}
                onAssignHostOperator={onAssignHostOperator}
                onClearHostOperator={onClearHostOperator}
                onAssignPlanOperator={onAssignPlanOperator}
                onClearPlanOperator={onClearPlanOperator}
                onFindTab={handleFindTab}
                onExportTab={onExportTab}
                onRespawnTab={onRespawnTab}
                onUpdateWebviewUrl={onUpdateWebviewUrl}
                onUpdateSettingsSection={onUpdateSettingsSection}
                onUpdatePlanMode={onUpdatePlanMode}
                onUpdatePlanViewport={onUpdatePlanViewport}
                onPlanZoomAction={(cmd) => handlePlanZoomAction(activeTab.id, cmd)}
                onPlanPauseToggle={() => handlePlanAction(activeTab.id, "toggle_pause")}
                onPlanRetarget={() => handlePlanAction(activeTab.id, "retarget")}
                onPlanEditAuthority={() => handlePlanAction(activeTab.id, "edit_authority")}
                onPlanEditBaseBranch={() => handlePlanAction(activeTab.id, "edit_base_branch")}
                planSummary={planSummaries[activeTab.id] ?? null}
                onDragStartTab={(tid) => setDraggingTabId(tid)}
                onDragEndTab={() => {
                  clearActiveGridTabDrag();
                  setDraggingTabId(null);
                  setDropTarget(null);
                }}
              />
            )}

            <div className="flex-1 min-h-0 min-w-0">
              {activeTab ? (
                <GridV2TabView
                  tab={activeTab}
                  reconciled={reconciledTabs[activeTab.id]}
                  workspace={workspace}
                  selection={selection}
                  liveViews={liveViews}
                  findOpen={findOpenTabId === activeTab.id}
                  planZoomCommand={planZoomCommands[activeTab.id] ?? null}
                  planActionCommand={planActionCommands[activeTab.id] ?? null}
                  onFindOpenChange={onFindOpenChange}
                  onRegisterExportHandle={onRegisterExportHandle}
                  onFocusTab={handleSelectHostTabFromPane}
                  onSelectTab={handleSelectHostTabFromPane}
                  onRespawnTab={onRespawnTab}
                  onUpdatePlanViewport={onUpdatePlanViewport}
                  onPlanSummaryChange={handlePlanSummaryChange}
                  onUpdateSettingsSection={onUpdateSettingsSection}
                />
              ) : (
                <div className="p-3 text-xs text-text-muted font-mono">Empty pane</div>
              )}
            </div>
          </>
        )}
      </div>
    );
  };

  const renderNode = (node: LayoutNodeV2, path: number[]): React.ReactNode => {
    if (node.type === "pane") {
      return renderPane(node, path);
    }
    const key = pathKey(path);
    const weights = normalizePageWeights(
      previewWeightsMap[key] ?? node.weights,
      node.children.length,
    );
    const isHorizontal = node.dir === "h";

    return (
      <div
        key={`split-${key}`}
        ref={(el) => {
          if (el) splitRefs.current.set(key, el);
          else splitRefs.current.delete(key);
        }}
        data-testid={`grid-v2-split-${key}`}
        data-split-dir={node.dir}
        className={`flex h-full w-full min-h-0 min-w-0 ${isHorizontal ? "flex-row" : "flex-col"}`}
      >
        {node.children.map((child, idx) => (
          <Fragment key={`branch-${key}-${idx}`}>
            <div
              style={{ flex: `${weights[idx]} 1 0%` }}
              className="min-h-0 min-w-0 flex flex-col"
            >
              {renderNode(child, [...path, idx])}
            </div>
            {idx < node.children.length - 1 && (
              <PageSplitSash
                path={path}
                dir={node.dir}
                index={idx}
                weights={weights}
                containerEl={splitRefs.current.get(key) ?? null}
                onResizeDragChange={setResizingSash}
                onPreviewWeights={handlePreviewWeights}
                onCommitWeights={handleCommitWeights}
              />
            )}
          </Fragment>
        ))}
      </div>
    );
  };

  if (!page.layout) {
    return (
      <div
        data-testid="grid-v2-stage-empty"
        className="flex-1 flex items-center justify-center text-xs font-mono text-text-muted"
      >
        Empty Page
      </div>
    );
  }

  let content: React.ReactNode = null;
  if (maximizedTabId) {
    const maxPane = findPaneByTab(page.layout, maximizedTabId);
    if (maxPane) {
      content = renderPane(maxPane, []);
    }
  }
  if (!content && isMobile && paneCount > 1) {
    const focusedPane =
      (selection.focused_tab_id
        ? findPaneByTab(page.layout, selection.focused_tab_id)
        : null) ?? topLeftPane(page.layout);
    if (focusedPane) {
      content = renderPane(focusedPane, []);
    }
  }
  if (!content) {
    content = renderNode(page.layout, []);
  }

  const stageBody =
    isMobile && clientTabs?.splitBeside && clientTabs.activeClientTab ? (
      <GridV2ClientTabPane
        canSplitBeside={false}
        onOpenPlanPicker={onOpenPlanPicker}
      />
    ) : showClientSplitBeside && clientTabs ? (
      <div
        ref={clientSplitContainerRef}
        data-testid="grid-v2-client-split-layout"
        data-split-dir={clientTabs.splitDir}
        className={`flex h-full w-full min-h-0 min-w-0 ${
          clientTabs.splitDir === "h" ? "flex-row" : "flex-col"
        }`}
      >
        <div
          style={{ flex: `${clientTabs.splitRatio} 1 0%` }}
          className="min-h-0 min-w-0 flex flex-col"
        >
          {content}
        </div>
        <ClientSplitSash
          dir={clientTabs.splitDir}
          ratio={clientTabs.splitRatio}
          containerEl={clientSplitContainerRef.current}
          onResizeDragChange={setResizingSash}
          onRatioChange={clientTabs.setSplitRatio}
        />
        <div
          style={{ flex: `${1 - clientTabs.splitRatio} 1 0%` }}
          className="min-h-0 min-w-0 flex flex-col"
        >
          <GridV2ClientTabPane
            canSplitBeside={true}
            onOpenPlanPicker={onOpenPlanPicker}
          />
        </div>
      </div>
    ) : (
      content
    );

  return (
    <TileDragContext.Provider value={dragPosture}>
      <div
        ref={stageRef}
        data-testid="grid-v2-stage"
        data-drag-posture={dragPosture}
        onDragOver={handleStageDragOver}
        onDragLeave={handleStageDragLeave}
        onDrop={(e) => handleDropOnPaneOrStage(e)}
        className="relative flex-1 min-h-0 min-w-0 p-2"
      >
        {stageBody}

        {dropTarget && stageRectForPreview && (
          <div
            data-testid="grid-v2-drop-preview"
            data-drop-valid={String(dropTarget.valid)}
            aria-hidden="true"
            className={`pointer-events-none fixed z-40 rounded border-2 flex items-center justify-center font-mono text-xs ${
              dropTarget.valid
                ? "border-accent bg-accent/15 text-text-primary"
                : "border-signal-red bg-signal-red/15 text-signal-red"
            }`}
            style={{
              left: `${dropTarget.previewRect.x}px`,
              top: `${dropTarget.previewRect.y}px`,
              width: `${dropTarget.previewRect.w}px`,
              height: `${dropTarget.previewRect.h}px`,
            }}
          >
            <span className="rounded bg-bg-card/90 px-2 py-0.5 border border-border">
              {dropTarget.label}
            </span>
          </div>
        )}
      </div>
    </TileDragContext.Provider>
  );
}
