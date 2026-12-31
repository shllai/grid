import { Fragment, useCallback, useEffect, useRef, useState } from "react";
import {
  PAGE_SPLIT_GAP_PX,
  clampPageSplitWeightsDrag,
  equalizePageWeights,
  normalizePageWeights,
  tabKindMeta,
} from "@/lib/grid-v2-layout";
import {
  clearActiveGridTabDrag,
  writeGridTabDragPayload,
} from "@/lib/grid-v2-tab-drag";
import {
  findPaneByTab,
  type LayoutNodeV2,
  type LayoutPaneNode,
  type PageV2,
  type ReconciledTabV2,
  type SplitDir,
  type WorkspaceDocV2,
  type WorkspaceSelection,
} from "@/types/grid-v2";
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
  onCommitSplitWeights: (path: number[], weights: number[]) => void;
  onRespawnTab?: (tabId: string) => void;
  onUpdateWebviewUrl?: (tabId: string, url: string) => void;
  onUpdateSettingsSection?: (tabId: string, section: string) => void;
  onUpdatePlanMode?: (tabId: string, mode: "dag" | "list") => void;
}

function pathKey(path: number[]): string {
  return path.length === 0 ? "root" : path.join(".");
}

function PageSplitSash({
  path,
  dir,
  index,
  weights,
  containerEl,
  onPreviewWeights,
  onCommitWeights,
}: {
  path: number[];
  dir: SplitDir;
  index: number;
  weights: number[];
  containerEl: HTMLDivElement | null;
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

/**
 * Clean-break v2 Page split stage (`LayoutNodeV2`).
 *
 * Renders all visible split Panes simultaneously with live split stream
 * posture, while keeping internal `pane_<ULID>` IDs strictly out of the DOM
 * and public callbacks.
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
  onCommitSplitWeights,
  onRespawnTab,
  onUpdateWebviewUrl,
  onUpdateSettingsSection,
  onUpdatePlanMode,
}: GridV2StageProps) {
  const splitRefs = useRef<Map<string, HTMLDivElement | null>>(new Map());
  const [previewWeightsMap, setPreviewWeightsMap] = useState<Record<string, number[]>>({});

  useEffect(() => {
    setPreviewWeightsMap({});
  }, [page.id, page.layout]);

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

  const renderPane = (pane: LayoutPaneNode, path: number[]) => {
    const activeTabId = pane.active_tab_id;
    const activeTab = workspace.tabs[activeTabId];
    const isFocusedPane = selection.focused_tab_id === activeTabId;
    const isMultiTab = pane.tab_ids.length > 1;

    return (
      <div
        key={`slot-${pathKey(path)}`}
        data-testid={`grid-v2-pane-slot-${activeTabId}`}
        data-focused-pane={String(isFocusedPane)}
        data-pane-tab-count={String(pane.tab_ids.length)}
        className={`flex flex-col h-full min-h-0 min-w-0 rounded border overflow-hidden ${
          isFocusedPane ? "border-accent" : "border-border"
        }`}
      >
        <div
          data-testid={`grid-v2-pane-header-${activeTabId}`}
          className="flex items-center justify-between gap-2 px-2 h-8 border-b border-border bg-bg-card shrink-0"
        >
          <div className="flex items-center gap-1 min-w-0 overflow-x-auto">
            {isMultiTab ? (
              pane.tab_ids.map((tid) => {
                const t = workspace.tabs[tid];
                if (!t) return null;
                const active = tid === activeTabId;
                return (
                  <button
                    key={tid}
                    type="button"
                    data-testid={`grid-v2-pane-pill-${tid}`}
                    aria-pressed={active}
                    draggable={true}
                    onDragStart={(e) => {
                      e.stopPropagation();
                      writeGridTabDragPayload(
                        e.dataTransfer,
                        { host_id: workspace.host_id, tab_id: tid },
                        { hostName: workspace.name ?? workspace.host_id },
                      );
                    }}
                    onDragEnd={() => clearActiveGridTabDrag()}
                    onClick={() => onSelectTab(tid)}
                    className={`inline-flex items-center gap-1 rounded px-2 py-0.5 text-[11px] font-mono truncate cursor-grab ${
                      active
                        ? "bg-accent/20 text-text-primary border border-accent/60"
                        : "text-text-secondary hover:bg-bg-hover border border-transparent"
                    }`}
                  >
                    <span>{tabKindMeta(t.kind).glyph}</span>
                    <span className="truncate">{t.title}</span>
                  </button>
                );
              })
            ) : activeTab ? (
              <span
                data-testid={`grid-v2-pane-solo-title-${activeTab.id}`}
                draggable={true}
                onDragStart={(e) => {
                  e.stopPropagation();
                  writeGridTabDragPayload(
                    e.dataTransfer,
                    { host_id: workspace.host_id, tab_id: activeTab.id },
                    { hostName: workspace.name ?? workspace.host_id },
                  );
                }}
                onDragEnd={() => clearActiveGridTabDrag()}
                title={`Drag ${activeTab.title} to another Page`}
                className="inline-flex items-center gap-1.5 text-xs font-mono truncate cursor-grab"
              >
                <span className="text-text-muted">{tabKindMeta(activeTab.kind).glyph}</span>
                <span className="font-medium truncate">{activeTab.title}</span>
              </span>
            ) : null}
          </div>

          {activeTab && (
            <div className="flex items-center gap-1 shrink-0">
              <button
                type="button"
                data-testid={`grid-v2-split-h-${activeTab.id}`}
                onClick={() => onSplitTab(activeTab.id, "h")}
                className="rounded border border-border px-1.5 py-0.5 text-[10px] font-mono hover:bg-bg-hover"
              >
                Split R
              </button>
              <button
                type="button"
                data-testid={`grid-v2-split-v-${activeTab.id}`}
                onClick={() => onSplitTab(activeTab.id, "v")}
                className="rounded border border-border px-1.5 py-0.5 text-[10px] font-mono hover:bg-bg-hover"
              >
                Split D
              </button>
              <button
                type="button"
                data-testid={`grid-v2-close-tab-${activeTab.id}`}
                onClick={() => onCloseTab(activeTab.id)}
                className="rounded border border-border px-1.5 py-0.5 text-[10px] font-mono text-red-400 hover:bg-bg-hover"
              >
                Close
              </button>
            </div>
          )}
        </div>

        <div className="flex-1 min-h-0">
          {activeTab ? (
            <GridV2TabView
              tab={activeTab}
              reconciled={reconciledTabs[activeTab.id]}
              workspace={workspace}
              selection={selection}
              liveViews={liveViews}
              onFocusTab={onSelectTab}
              onRespawnTab={onRespawnTab}
              onUpdateWebviewUrl={onUpdateWebviewUrl}
              onUpdateSettingsSection={onUpdateSettingsSection}
              onUpdatePlanMode={onUpdatePlanMode}
            />
          ) : (
            <div className="p-3 text-xs text-text-muted font-mono">Empty pane</div>
          )}
        </div>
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

  if (maximizedTabId) {
    const maxPane = findPaneByTab(page.layout, maximizedTabId);
    if (maxPane) {
      return (
        <div data-testid="grid-v2-stage" className="flex-1 min-h-0 min-w-0 p-2">
          {renderPane(maxPane, [])}
        </div>
      );
    }
  }

  return (
    <div data-testid="grid-v2-stage" className="flex-1 min-h-0 min-w-0 p-2">
      {renderNode(page.layout, [])}
    </div>
  );
}
