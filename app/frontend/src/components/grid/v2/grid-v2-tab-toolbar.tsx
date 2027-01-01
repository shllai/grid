import { useCallback, useEffect, useRef, useState } from "react";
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
import { Control, controlClass } from "@/components/control";
import { Dialog } from "@/components/dialog";
import { TtyUsagePopover } from "@/components/minimal-terminal";
import {
  BUCKET_META,
  FRONTIER_FILTER_GROUPS,
} from "@/components/plan/plan-buckets";
import { SETTINGS_TAB_LABELS } from "@/components/settings-surface";
import { HeadsetIcon } from "@/components/sidebar/icons";
import { useOptionalToast } from "@/components/toast";
import {
  ExportGlyph,
  FindGlyph,
  LinkGlyph,
  MoreGlyph,
  SplitHorizontalGlyph,
  SplitVerticalGlyph,
  TileCloseGlyph,
  ZoomGlyph,
} from "@/components/top-bar-icons";
import { FolderGlyph } from "@/components/tty-header-telemetry";
import { useOccludes } from "@/hooks/use-occludes";
import { pinDragImage } from "@/lib/drag-image";
import {
  hasCustomTabTitle,
  resolvePageDisplayTitle,
  resolveTabDisplayTitle,
} from "@/lib/grid-v2-display-name";
import { tabKindMeta } from "@/lib/grid-v2-layout";
import { copyGridV2TabId, copyGridV2TabLink } from "@/lib/grid-v2-tab-actions";
import {
  clearActiveGridTabDrag,
  writeGridV2TabDragData,
} from "@/lib/grid-v2-tab-drag";
import {
  adaptGridV2PlanView,
  adaptGridV2SettingsView,
  adaptGridV2TerminalView,
  adaptGridV2WebviewView,
  gridV2TabAddressView,
  serializePlanViewportFilters,
} from "@/lib/grid-v2-view-adapters";
import { SETTINGS_TABS } from "@/lib/settings-address";
import type {
  PlanTabViewport,
  ReconciledTabV2,
  SplitDir,
  TabKind,
  TabV2,
  WorkspaceDocV2,
  WorkspaceSelection,
} from "@/types/grid-v2";
import { getOperatorBadgeMeta } from "./grid-v2-pane-tab-bar";
import type { PlanTabSummary } from "./grid-v2-plan-tab-view";

const PLAN_TOOLBAR_BUCKETS = [
  ...FRONTIER_FILTER_GROUPS.flatMap((g) => g.buckets),
  "CONTAINER" as const,
];

export interface GridV2TabToolbarProps {
  tab: TabV2;
  reconciled?: ReconciledTabV2;
  reconciledTabs?: Record<string, ReconciledTabV2>;
  workspace: WorkspaceDocV2;
  selection: WorkspaceSelection;
  isSolo: boolean;
  paneCount: number;
  paneWidth?: number;
  isMaximized: boolean;
  readOnly?: boolean;
  onSelectTab?: (tabId: string) => void;
  onSplitTab: (tabId: string, dir: SplitDir) => void;
  onCloseTab: (tabId: string) => void;
  onToggleMaximize: (tabId: string) => void;
  onCreateTabInPane: (anchorTabId: string, kind: TabKind) => void;
  onRenameTab: (tabId: string, title: string) => void;
  onMoveTabToPage: (tabId: string, targetPageId: string) => void;
  onMoveTabToNewPage: (tabId: string) => void;
  onAssignHostOperator?: (tabId: string) => void;
  onClearHostOperator?: () => void;
  onAssignPlanOperator?: (planKey: string, tabId: string) => void;
  onClearPlanOperator?: (planKey: string) => void;
  onFindTab?: (tabId: string) => void;
  onExportTab?: (tabId: string, format: "txt" | "md") => void;
  onRespawnTab?: (tabId: string) => void;
  onUpdateWebviewUrl?: (tabId: string, url: string) => void;
  onUpdateSettingsSection?: (tabId: string, section: string) => void;
  onUpdatePlanMode?: (tabId: string, mode: "dag" | "list") => void;
  onUpdatePlanViewport?: (tabId: string, viewport: PlanTabViewport) => void;
  onPlanZoomAction?: (cmd: { delta?: number; fit?: boolean }) => void;
  onPlanPauseToggle?: () => void;
  onPlanRetarget?: () => void;
  onPlanEditAuthority?: () => void;
  onPlanEditBaseBranch?: () => void;
  planSummary?: PlanTabSummary | null;
  onDragStartTab?: (tabId: string) => void;
  onDragEndTab?: () => void;
}

function GripDotsGlyph() {
  return (
    <svg
      width="12"
      height="12"
      viewBox="0 0 24 24"
      aria-hidden="true"
      className="shrink-0 text-text-muted"
      fill="currentColor"
    >
      <circle cx="9" cy="6" r="1.7" />
      <circle cx="9" cy="12" r="1.7" />
      <circle cx="9" cy="18" r="1.7" />
      <circle cx="15" cy="6" r="1.7" />
      <circle cx="15" cy="12" r="1.7" />
      <circle cx="15" cy="18" r="1.7" />
    </svg>
  );
}

/**
 * Shared shell-owned Tab Toolbar rendered at uniform height on every Pane.
 *
 * - Solo Pane (`isSolo === true`): carries the continuous draggable grip (`⋮⋮`),
 *   kind glyph, Tab title, Operator badge (when bound), kind controls, and
 *   shell-owned common actions.
 * - Multi-Tab Pane (`isSolo === false`): never repeats the active Tab's title;
 *   shows terminal `cwd` + Operator badge, full-width Plan bar, Webview URL
 *   form, or Settings section switcher alongside common actions.
 */
export function GridV2TabToolbar({
  tab,
  reconciled,
  reconciledTabs,
  workspace,
  selection,
  isSolo,
  paneCount,
  paneWidth,
  isMaximized,
  readOnly = false,
  onSelectTab,
  onSplitTab,
  onCloseTab,
  onToggleMaximize,
  onCreateTabInPane,
  onRenameTab,
  onMoveTabToPage,
  onMoveTabToNewPage,
  onAssignHostOperator,
  onClearHostOperator,
  onAssignPlanOperator,
  onClearPlanOperator,
  onFindTab,
  onExportTab,
  onRespawnTab,
  onUpdateWebviewUrl,
  onUpdateSettingsSection,
  onUpdatePlanMode,
  onUpdatePlanViewport,
  onPlanZoomAction,
  onPlanPauseToggle,
  onPlanRetarget,
  onPlanEditAuthority,
  onPlanEditBaseBranch,
  planSummary,
  onDragStartTab,
  onDragEndTab,
}: GridV2TabToolbarProps) {
  const toast = useOptionalToast();
  const address = gridV2TabAddressView(tab);
  const kindMeta = tabKindMeta(tab.kind);
  const opMeta = getOperatorBadgeMeta(tab, workspace);
  const operator = opMeta.isOperator;

  const [urlDraft, setUrlDraft] = useState(tab.webview?.url ?? "");
  useEffect(() => {
    setUrlDraft(tab.webview?.url ?? "");
  }, [tab.id, tab.webview?.url]);

  const [exportOpen, setExportOpen] = useState(false);
  const [overflowOpen, setOverflowOpen] = useState(false);
  const [opMenuOpen, setOpMenuOpen] = useState(false);
  const [planOpMenuOpen, setPlanOpMenuOpen] = useState(false);
  const [planFilterOpen, setPlanFilterOpen] = useState(false);
  const [moveMenuExpanded, setMoveMenuExpanded] = useState(false);
  const tabDisplayTitle = resolveTabDisplayTitle(tab, reconciled ?? reconciledTabs?.[tab.id]);
  const [renameOpen, setRenameOpen] = useState(false);
  const [renameDraft, setRenameDraft] = useState(tabDisplayTitle);
  const [inlineRenaming, setInlineRenaming] = useState(false);
  const [inlineDraft, setInlineDraft] = useState(tabDisplayTitle);
  const inlineInputRef = useRef<HTMLInputElement>(null);
  const inlineEditDoneRef = useRef(false);

  useEffect(() => {
    setInlineRenaming(false);
  }, [tab.id, isSolo]);

  useEffect(() => {
    if (!inlineRenaming) {
      setInlineDraft(tabDisplayTitle);
    }
  }, [inlineRenaming, tabDisplayTitle]);

  useEffect(() => {
    if (!inlineRenaming) return;
    inlineEditDoneRef.current = false;
    inlineInputRef.current?.focus();
    inlineInputRef.current?.select();
  }, [inlineRenaming]);

  const commitInlineRename = useCallback(
    (source: "enter" | "blur") => {
      if (inlineEditDoneRef.current) return;
      inlineEditDoneRef.current = true;
      const trimmed = inlineDraft.trim();
      setInlineRenaming(false);
      if (
        !trimmed ||
        (source === "blur" && trimmed === tabDisplayTitle) ||
        (hasCustomTabTitle(tab) && trimmed === tabDisplayTitle)
      ) {
        setInlineDraft(tabDisplayTitle);
        return;
      }
      onRenameTab(tab.id, trimmed);
    },
    [inlineDraft, onRenameTab, tab, tabDisplayTitle],
  );

  const cancelInlineRename = useCallback(() => {
    inlineEditDoneRef.current = true;
    setInlineDraft(tabDisplayTitle);
    setInlineRenaming(false);
  }, [tabDisplayTitle]);

  useEffect(() => {
    if (!overflowOpen) setMoveMenuExpanded(false);
  }, [overflowOpen]);

  const opMenuFloating = useFloating({
    open: opMenuOpen,
    onOpenChange: setOpMenuOpen,
    placement: "bottom-start",
    whileElementsMounted: autoUpdate,
    middleware: [offset(4), flip(), shift({ padding: 8 })],
  });
  const opMenuClick = useClick(opMenuFloating.context);
  const opMenuDismiss = useDismiss(opMenuFloating.context);
  const opMenuRole = useRole(opMenuFloating.context, { role: "menu" });
  const opMenuInteractions = useInteractions([opMenuClick, opMenuDismiss, opMenuRole]);
  useOccludes("transient", opMenuOpen);

  const planOpFloating = useFloating({
    open: planOpMenuOpen,
    onOpenChange: setPlanOpMenuOpen,
    placement: "bottom-start",
    whileElementsMounted: autoUpdate,
    middleware: [offset(4), flip(), shift({ padding: 8 })],
  });
  const planOpClick = useClick(planOpFloating.context);
  const planOpDismiss = useDismiss(planOpFloating.context);
  const planOpRole = useRole(planOpFloating.context, { role: "menu" });
  const planOpInteractions = useInteractions([planOpClick, planOpDismiss, planOpRole]);
  useOccludes("transient", planOpMenuOpen);

  const planFilterFloating = useFloating({
    open: planFilterOpen,
    onOpenChange: setPlanFilterOpen,
    placement: "bottom-start",
    whileElementsMounted: autoUpdate,
    middleware: [offset(4), flip(), shift({ padding: 8 })],
  });
  const planFilterClick = useClick(planFilterFloating.context);
  const planFilterDismiss = useDismiss(planFilterFloating.context);
  const planFilterRole = useRole(planFilterFloating.context, { role: "menu" });
  const planFilterInteractions = useInteractions([
    planFilterClick,
    planFilterDismiss,
    planFilterRole,
  ]);
  useOccludes("transient", planFilterOpen);

  const exportFloating = useFloating({
    open: exportOpen,
    onOpenChange: setExportOpen,
    placement: "bottom-end",
    whileElementsMounted: autoUpdate,
    middleware: [offset(4), flip(), shift({ padding: 8 })],
  });
  const exportClick = useClick(exportFloating.context);
  const exportDismiss = useDismiss(exportFloating.context);
  const exportRole = useRole(exportFloating.context, { role: "menu" });
  const exportInteractions = useInteractions([exportClick, exportDismiss, exportRole]);
  useOccludes("transient", exportOpen);

  const overflowFloating = useFloating({
    open: overflowOpen,
    onOpenChange: setOverflowOpen,
    placement: "bottom-end",
    whileElementsMounted: autoUpdate,
    middleware: [offset(4), flip(), shift({ padding: 8 })],
  });
  const overflowClick = useClick(overflowFloating.context);
  const overflowDismiss = useDismiss(overflowFloating.context);
  const overflowRole = useRole(overflowFloating.context, { role: "menu" });
  const overflowInteractions = useInteractions([
    overflowClick,
    overflowDismiss,
    overflowRole,
  ]);
  useOccludes("transient", overflowOpen);

  const width =
    paneWidth !== undefined && paneWidth > 0 ? paneWidth : Number.POSITIVE_INFINITY;
  const showFindBtn = width >= 360;
  const showSplitBelowBtn = width >= 420;
  const showExportBtn = width >= 460;
  const showCopyLinkBtn = width >= 520;
  const showPlanProgress = width >= 380;
  const showPlanZoomInline = width >= 430;
  const showPlanProjectRef = width >= 720;

  const terminalView =
    tab.kind === "terminal"
      ? adaptGridV2TerminalView(tab, reconciled, workspace, selection, readOnly)
      : null;
  const webviewView =
    tab.kind === "webview"
      ? adaptGridV2WebviewView(tab, reconciled, workspace.host_id, selection)
      : null;
  const planView =
    tab.kind === "plan" ? adaptGridV2PlanView(tab, workspace, selection) : null;
  const settingsView =
    tab.kind === "settings" ? adaptGridV2SettingsView(tab, selection) : null;

  const otherPages = workspace.page_order
    .map((pid) => workspace.pages[pid])
    .filter((p): p is NonNullable<typeof p> => Boolean(p) && p.id !== tab.page_id);

  const terminalTabs = Object.values(workspace.tabs).filter((t) => t.kind === "terminal");
  const canManageOperator =
    tab.kind === "terminal" && Boolean(onAssignHostOperator || onAssignPlanOperator);
  const planBinding = planView?.binding ?? null;
  const planOperatorTab = planBinding?.operator_tab_id
    ? workspace.tabs[planBinding.operator_tab_id]
    : undefined;

  const handleCopyTabId = () => copyGridV2TabId(tab.id, toast);

  const handleCopyLink = () => copyGridV2TabLink(address, toast);

  const handleMaximizeClick = () => {
    if (!isMaximized && paneCount < 2) {
      toast?.addToast("This pane already fills the Page", "info");
      return;
    }
    onToggleMaximize(tab.id);
  };

  return (
    <>
      <div
        data-testid={`grid-v2-tab-toolbar-${tab.id}`}
        data-toolbar-mode={isSolo ? "solo" : "multi"}
        className="flex items-center justify-between gap-2 px-2 h-9 coarse:h-12 border-b border-border bg-bg-card shrink-0 min-w-0 font-mono text-xs select-none"
      >
        {/* Left identity / multi-Tab non-duplicate context */}
        <div className="flex items-center gap-1.5 min-w-0 flex-1">
          {isSolo ? (
            <div
              data-testid={`grid-v2-solo-drag-${tab.id}`}
              data-drag-source="solo-grip"
              draggable={!inlineRenaming}
              onDragStart={(e) => {
                if (inlineRenaming) {
                  e.preventDefault();
                  return;
                }
                pinDragImage(e);
                writeGridV2TabDragData(
                  e.dataTransfer,
                  {
                    host_id: workspace.host_id,
                    tab_id: tab.id,
                  },
                  { hostName: workspace.name ?? workspace.host_id },
                );
                onDragStartTab?.(tab.id);
              }}
              onDragEnd={() => {
                clearActiveGridTabDrag();
                onDragEndTab?.();
              }}
              title={inlineRenaming ? undefined : `Drag ${tabDisplayTitle} to another Page`}
              className={`inline-flex items-center gap-1.5 min-w-0 max-w-[260px] rounded px-1.5 ${
                inlineRenaming
                  ? ""
                  : "cursor-grab active:cursor-grabbing hover:bg-bg-hover"
              } ${controlClass({
                variant: "icon",
                box: "height",
                glint: false,
              })}`}
            >
              <span
                data-testid={`grid-v2-solo-grip-${tab.id}`}
                data-solo-grip="true"
                className="inline-flex items-center shrink-0"
              >
                <GripDotsGlyph />
              </span>
              <span aria-hidden="true" className="text-text-muted shrink-0">
                {kindMeta.glyph}
              </span>
              {inlineRenaming ? (
                <input
                  ref={inlineInputRef}
                  type="text"
                  aria-label={`Rename ${tabDisplayTitle}`}
                  data-testid={`grid-v2-toolbar-rename-input-${tab.id}`}
                  value={inlineDraft}
                  maxLength={60}
                  onChange={(e) => setInlineDraft(e.target.value)}
                  onMouseDown={(e) => e.stopPropagation()}
                  onClick={(e) => e.stopPropagation()}
                  onDoubleClick={(e) => e.stopPropagation()}
                  onKeyDown={(e) => {
                    e.stopPropagation();
                    if (e.key === "Enter") {
                      e.preventDefault();
                      commitInlineRename("enter");
                    } else if (e.key === "Escape") {
                      e.preventDefault();
                      cancelInlineRename();
                    }
                  }}
                  onBlur={() => commitInlineRename("blur")}
                  className="min-w-[80px] w-36 max-w-[200px] rounded border border-accent bg-bg-inset px-1.5 py-0.5 text-xs font-mono font-medium text-text-primary outline-none"
                />
              ) : (
                <span
                  data-testid={`grid-v2-toolbar-title-${tab.id}`}
                  onDoubleClick={(e) => {
                    if (readOnly) return;
                    e.preventDefault();
                    e.stopPropagation();
                    inlineEditDoneRef.current = false;
                    setInlineDraft(tabDisplayTitle);
                    setInlineRenaming(true);
                  }}
                  className="font-medium truncate text-text-primary"
                >
                  {tabDisplayTitle}
                </span>
              )}
            </div>
          ) : (
            <>
              {terminalView && (
                <div className="flex items-center gap-1.5 min-w-0">
                  <FolderGlyph cwdMissing={false} />
                  <span
                    data-testid={`grid-v2-toolbar-cwd-${tab.id}`}
                    title={terminalView.cwd || "—"}
                    className="truncate text-[11px] text-text-secondary"
                  >
                    {terminalView.cwd || "—"}
                  </span>
                </div>
              )}
            </>
          )}

          {operator && (isSolo || Boolean(terminalView)) && (
            <Control
              ref={canManageOperator ? opMenuFloating.refs.setReference : undefined}
              variant="icon"
              box="auto"
              open={canManageOperator && opMenuOpen}
              data-testid={`grid-v2-toolbar-operator-${tab.id}`}
              data-operator-role={opMeta.roleKind}
              title={opMeta.label}
              aria-label={opMeta.label}
              {...(canManageOperator
                ? opMenuInteractions.getReferenceProps({
                    onClick: (e) => e.stopPropagation(),
                    onMouseDown: (e) => e.stopPropagation(),
                  })
                : {})}
              rest={
                opMeta.roleKind === "host"
                  ? "border-accent-green/40 bg-accent-green/15 text-accent-green hover:border-accent-green"
                  : "border-accent/40 bg-accent/15 text-accent hover:border-accent"
              }
              className="gap-1 px-1.5 text-[11px]"
            >
              <HeadsetIcon />
              <span>{opMeta.shortLabel}</span>
            </Control>
          )}

          {canManageOperator && !operator && (
            <Control
              ref={opMenuFloating.refs.setReference}
              variant="icon"
              box="auto"
              open={opMenuOpen}
              data-testid={`grid-v2-toolbar-operator-btn-${tab.id}`}
              aria-label="Assign Operator Role"
              title="Assign as Plan or Host Operator"
              aria-expanded={opMenuOpen}
              {...opMenuInteractions.getReferenceProps({
                onMouseDown: (e) => e.stopPropagation(),
              })}
              className="gap-1 px-1.5 text-[11px] min-w-[28px] coarse:min-w-[40px] hover:text-text-primary"
            >
              <HeadsetIcon />
              <span className="hidden sm:inline">OP ▾</span>
            </Control>
          )}

          {canManageOperator && opMenuOpen && (
            <FloatingPortal>
              <div
                ref={opMenuFloating.refs.setFloating}
                style={opMenuFloating.floatingStyles}
                data-testid={`grid-v2-toolbar-operator-menu-${tab.id}`}
                className="z-50 w-64 rounded border border-border bg-bg-card p-1 shadow-xl font-mono text-xs"
                {...opMenuInteractions.getFloatingProps()}
              >
                <div className="px-2 py-1 text-[10px] uppercase tracking-wider text-text-muted">
                  Operator Role
                </div>
                {onAssignHostOperator && !opMeta.isHostOperator && (
                  <button
                    type="button"
                    role="menuitem"
                    data-testid={`grid-v2-op-menu-assign-host-${tab.id}`}
                    onClick={() => {
                      setOpMenuOpen(false);
                      onAssignHostOperator(tab.id);
                    }}
                    className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                  >
                    <span>Assign as Host Operator</span>
                    {workspace.host_operator_tab_id && (
                      <span className="text-[10px] text-amber-300">Takeover</span>
                    )}
                  </button>
                )}
                {onClearHostOperator && opMeta.isHostOperator && (
                  <button
                    type="button"
                    role="menuitem"
                    data-testid={`grid-v2-op-menu-clear-host-${tab.id}`}
                    onClick={() => {
                      setOpMenuOpen(false);
                      onClearHostOperator();
                    }}
                    className="flex w-full items-center rounded px-2 py-1.5 text-left text-signal-red hover:bg-bg-hover"
                  >
                    Clear Host Operator Role
                  </button>
                )}
                {workspace.plan_bindings.length > 0 && (
                  <div className="my-1 border-t border-border" />
                )}
                {workspace.plan_bindings.map((b) => {
                  const isPlanOp = b.operator_tab_id === tab.id;
                  if (isPlanOp && onClearPlanOperator) {
                    return (
                      <button
                        key={b.plan_key}
                        type="button"
                        role="menuitem"
                        data-testid={`grid-v2-op-menu-clear-plan-${tab.id}-${b.plan_key}`}
                        onClick={() => {
                          setOpMenuOpen(false);
                          onClearPlanOperator(b.plan_key);
                        }}
                        className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-signal-red hover:bg-bg-hover"
                      >
                        <span className="truncate">Clear Plan OP ({b.plan_key})</span>
                      </button>
                    );
                  }
                  if (!isPlanOp && onAssignPlanOperator) {
                    return (
                      <button
                        key={b.plan_key}
                        type="button"
                        role="menuitem"
                        data-testid={`grid-v2-op-menu-assign-plan-${tab.id}-${b.plan_key}`}
                        onClick={() => {
                          setOpMenuOpen(false);
                          onAssignPlanOperator(b.plan_key, tab.id);
                        }}
                        className="flex w-full items-center justify-between gap-2 rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                      >
                        <span className="truncate">Plan OP: {b.plan_key}</span>
                        {b.operator_tab_id && (
                          <span className="text-[10px] text-amber-300 shrink-0">
                            Takeover
                          </span>
                        )}
                      </button>
                    );
                  }
                  return null;
                })}
              </div>
            </FloatingPortal>
          )}

          {/* Kind-projected controls */}
          {webviewView && onUpdateWebviewUrl && (
            <form
              className="flex items-center gap-1 min-w-0 flex-1 max-w-[360px]"
              onSubmit={(e) => {
                e.preventDefault();
                onUpdateWebviewUrl(tab.id, urlDraft);
              }}
            >
              <input
                aria-label="Webview URL"
                data-testid={`grid-v2-toolbar-webview-url-${tab.id}`}
                value={urlDraft}
                onChange={(e) => setUrlDraft(e.target.value)}
                placeholder="https://…"
                className={`min-w-0 flex-1 rounded border border-border bg-bg-primary px-2 text-[11px] text-text-primary outline-none focus:border-accent ${controlClass({
                  variant: "icon",
                  box: "height",
                  glint: false,
                })}`}
              />
              <Control
                type="submit"
                variant="icon"
                box="auto"
                className="px-2 text-[11px] hover:text-text-primary"
              >
                Go
              </Control>
            </form>
          )}

          {planView && (
            <div
              data-testid={`grid-v2-toolbar-plan-bar-${tab.id}`}
              className="flex items-center gap-1 min-w-0 overflow-hidden"
            >
              {(onUpdatePlanViewport || onUpdatePlanMode) && (
                <div
                  role="group"
                  aria-label="Plan view mode"
                  className={`inline-flex items-center overflow-hidden rounded border border-border bg-bg-primary shrink-0 ${controlClass({
                    variant: "icon",
                    box: "height",
                    glint: false,
                  })}`}
                >
                  {(["dag", "list"] as const).map((mode) => {
                    const active = (planView.viewport.mode ?? "dag") === mode;
                    return (
                      <Control
                        key={mode}
                        variant="segment"
                        flush
                        pressed={active}
                        data-testid={`grid-v2-plan-mode-${tab.id}-${mode}`}
                        onClick={() => {
                          if (onUpdatePlanMode) {
                            onUpdatePlanMode(tab.id, mode);
                          } else if (onUpdatePlanViewport) {
                            onUpdatePlanViewport(tab.id, { ...planView.viewport, mode });
                          }
                        }}
                        className="inline-flex items-center justify-center px-2 text-[10px] uppercase font-semibold"
                      >
                        {mode}
                      </Control>
                    );
                  })}
                </div>
              )}

              {showPlanProgress && planSummary && (
                <span
                  data-testid={`grid-v2-plan-progress-${tab.id}`}
                  title={`${planSummary.done} of ${planSummary.total} issues done`}
                  className={`inline-flex items-center rounded border border-border bg-bg-primary px-2 text-[10px] text-text-secondary tabular-nums shrink-0 ${controlClass({
                    variant: "icon",
                    box: "height",
                    glint: false,
                  })}`}
                >
                  {planSummary.done}/{planSummary.total}
                </span>
              )}

              {showPlanProjectRef && planView.projectRef && (
                <span className="truncate text-[11px] text-text-secondary max-w-[140px]">
                  {planView.projectRef}
                </span>
              )}

              {(planView.viewport.mode ?? "dag") === "dag" &&
                showPlanZoomInline &&
                onPlanZoomAction && (
                  <div
                    role="group"
                    aria-label="DAG zoom controls"
                    className={`inline-flex items-center overflow-hidden rounded border border-border bg-bg-primary shrink-0 ${controlClass({
                      variant: "icon",
                      box: "height",
                      glint: false,
                    })}`}
                  >
                    <Control
                      variant="segment"
                      flush
                      data-testid={`grid-v2-plan-zoom-out-${tab.id}`}
                      aria-label="Zoom DAG out"
                      title="Zoom out"
                      onClick={() => onPlanZoomAction({ delta: -0.1 })}
                      className="inline-flex items-center justify-center px-1.5 text-[11px] hover:bg-bg-hover"
                    >
                      −
                    </Control>
                    <span
                      data-testid={`grid-v2-plan-zoom-pct-${tab.id}`}
                      className="min-w-[3.2ch] px-1 text-center text-[10px] text-text-muted tabular-nums"
                    >
                      {Math.round((planSummary?.zoom ?? planView.viewport.zoom ?? 1) * 100)}%
                    </span>
                    <Control
                      variant="segment"
                      flush
                      data-testid={`grid-v2-plan-zoom-in-${tab.id}`}
                      aria-label="Zoom DAG in"
                      title="Zoom in"
                      onClick={() => onPlanZoomAction({ delta: 0.1 })}
                      className="inline-flex items-center justify-center px-1.5 text-[11px] hover:bg-bg-hover"
                    >
                      +
                    </Control>
                    <Control
                      variant="segment"
                      flush
                      data-testid={`grid-v2-plan-zoom-fit-${tab.id}`}
                      aria-label="Fit DAG"
                      title="Fit DAG"
                      onClick={() => onPlanZoomAction({ fit: true })}
                      className="inline-flex items-center justify-center px-1.5 text-[10px] hover:bg-bg-hover"
                    >
                      Fit
                    </Control>
                  </div>
                )}

              {(planView.viewport.mode ?? "dag") === "dag" && !onPlanZoomAction && (
                <span className="text-[10px] text-text-muted tabular-nums shrink-0 hidden md:inline">
                  {Math.round((planView.viewport.zoom ?? 1) * 100)}%
                </span>
              )}

              {onUpdatePlanViewport && (
                <>
                  <Control
                    ref={planFilterFloating.refs.setReference}
                    variant="icon"
                    box="auto"
                    open={planFilterOpen}
                    data-testid={`grid-v2-plan-filter-btn-${tab.id}`}
                    aria-expanded={planFilterOpen}
                    title="Filter plan issues"
                    {...planFilterInteractions.getReferenceProps()}
                    rest={
                      planView.filters.bucket !== "ALL" || planView.filters.showCanceled
                        ? "border-accent/60 bg-accent/15 text-accent hover:border-accent"
                        : "border-border bg-bg-primary text-text-secondary hover:border-text-secondary hover:text-text-primary"
                    }
                    className="gap-1 px-2 text-[10px]"
                  >
                    <span>
                      {planView.filters.bucket !== "ALL"
                        ? BUCKET_META[planView.filters.bucket].short
                        : "Filter"}
                    </span>
                    {planView.filters.showCanceled && (
                      <span aria-hidden="true" className="text-[9px]">
                        +Can
                      </span>
                    )}
                    <span aria-hidden="true">▾</span>
                  </Control>
                  {planFilterOpen && (
                    <FloatingPortal>
                      <div
                        ref={planFilterFloating.refs.setFloating}
                        style={planFilterFloating.floatingStyles}
                        data-testid={`grid-v2-plan-filter-menu-${tab.id}`}
                        className="z-50 w-56 rounded border border-border bg-bg-card p-1.5 shadow-xl font-mono text-xs space-y-1"
                        {...planFilterInteractions.getFloatingProps()}
                      >
                        <div className="px-1.5 py-0.5 text-[10px] uppercase tracking-wider text-text-muted">
                          Bucket filter
                        </div>
                        <div className="flex flex-wrap gap-1 px-1">
                          <button
                            type="button"
                            role="menuitem"
                            data-testid={`grid-v2-plan-filter-bucket-${tab.id}-ALL`}
                            aria-pressed={planView.filters.bucket === "ALL"}
                            onClick={() => {
                              onUpdatePlanViewport(tab.id, {
                                ...planView.viewport,
                                filters: serializePlanViewportFilters(
                                  { ...planView.filters, bucket: "ALL" },
                                  planView.viewport.filters,
                                ),
                              });
                            }}
                            className={`rounded border px-1.5 py-0.5 text-[10px] ${
                              planView.filters.bucket === "ALL"
                                ? "border-accent bg-accent/15 text-accent font-semibold"
                                : "border-border text-text-secondary hover:text-text-primary"
                            }`}
                          >
                            All
                          </button>
                          {PLAN_TOOLBAR_BUCKETS.map((bk) => {
                            const active = planView.filters.bucket === bk;
                            const meta = BUCKET_META[bk];
                            return (
                              <button
                                key={bk}
                                type="button"
                                role="menuitem"
                                data-testid={`grid-v2-plan-filter-bucket-${tab.id}-${bk}`}
                                aria-pressed={active}
                                onClick={() => {
                                  const nextShowCanceled =
                                    bk === "CANCELED" ? true : planView.filters.showCanceled;
                                  onUpdatePlanViewport(tab.id, {
                                    ...planView.viewport,
                                    filters: serializePlanViewportFilters(
                                      {
                                        ...planView.filters,
                                        bucket: active ? "ALL" : bk,
                                        showCanceled: nextShowCanceled,
                                      },
                                      planView.viewport.filters,
                                    ),
                                  });
                                }}
                                className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[10px] ${
                                  active
                                    ? "border-accent bg-accent/15 text-accent font-semibold"
                                    : "border-border text-text-secondary hover:text-text-primary"
                                }`}
                              >
                                <span
                                  className="h-1.5 w-1.5 rounded-full shrink-0"
                                  style={{ background: meta.color }}
                                />
                                {meta.short}
                              </button>
                            );
                          })}
                        </div>
                        <div className="border-t border-border pt-1 px-1">
                          <button
                            type="button"
                            role="menuitemcheckbox"
                            aria-checked={planView.filters.showCanceled}
                            data-testid={`grid-v2-plan-filter-canceled-${tab.id}`}
                            onClick={() => {
                              const nextCanceled = !planView.filters.showCanceled;
                              const nextBucket =
                                !nextCanceled && planView.filters.bucket === "CANCELED"
                                  ? "ALL"
                                  : planView.filters.bucket;
                              onUpdatePlanViewport(tab.id, {
                                ...planView.viewport,
                                filters: serializePlanViewportFilters(
                                  {
                                    ...planView.filters,
                                    bucket: nextBucket,
                                    showCanceled: nextCanceled,
                                  },
                                  planView.viewport.filters,
                                ),
                              });
                            }}
                            className="flex w-full items-center justify-between rounded px-1.5 py-1 text-left text-[11px] text-text-primary hover:bg-bg-hover"
                          >
                            <span>Show canceled</span>
                            <span
                              className={`text-[10px] ${
                                planView.filters.showCanceled
                                  ? "text-accent font-semibold"
                                  : "text-text-muted"
                              }`}
                            >
                              {planView.filters.showCanceled ? "ON" : "OFF"}
                            </span>
                          </button>
                        </div>
                      </div>
                    </FloatingPortal>
                  )}
                </>
              )}

              {planView && (
                <div className="flex items-center gap-1 shrink-0">
                  {onPlanEditAuthority && (
                    <Control
                      variant="icon"
                      box="auto"
                      data-testid={`grid-v2-plan-authority-${tab.id}`}
                      title="Change plan authority (explore / build / deliver)"
                      onClick={onPlanEditAuthority}
                      rest={
                        planSummary?.authority === "deliver"
                          ? "border-signal-green/50 bg-signal-green/10 text-signal-green hover:border-signal-green"
                          : planSummary?.authority === "explore"
                            ? "border-signal-yellow/50 bg-signal-yellow/10 text-signal-yellow hover:border-signal-yellow"
                            : "border-border bg-bg-primary text-text-secondary hover:border-accent hover:text-text-primary"
                      }
                      className="px-2 font-mono text-[10px] font-semibold"
                    >
                      auth: {planSummary?.authority ?? "build"} ▾
                    </Control>
                  )}
                  {onPlanEditBaseBranch && (
                    <Control
                      variant="icon"
                      box="auto"
                      data-testid={`grid-v2-plan-base-${tab.id}`}
                      title="Edit forward-only base_branch"
                      onClick={onPlanEditBaseBranch}
                      rest="border-border bg-bg-primary text-text-secondary hover:border-accent hover:text-text-primary"
                      className="px-2 font-mono text-[10px] font-semibold max-w-[140px] truncate"
                    >
                      base: {planSummary?.baseBranch || "default"} ▾
                    </Control>
                  )}
                  {onPlanPauseToggle && (
                    <Control
                      variant="icon"
                      box="auto"
                      data-testid={`grid-v2-plan-pause-${tab.id}`}
                      aria-pressed={Boolean(planSummary?.paused)}
                      title={
                        planSummary?.paused
                          ? "Resume new plan dispatch"
                          : "Pause new dispatch (running workers continue)"
                      }
                      onClick={onPlanPauseToggle}
                      rest={
                        planSummary?.paused
                          ? "border-signal-yellow bg-signal-yellow/15 text-signal-yellow hover:border-signal-yellow"
                          : "border-border bg-bg-primary text-text-secondary hover:border-text-secondary hover:text-text-primary"
                      }
                      className="px-2 text-[10px] font-semibold"
                    >
                      {planSummary?.paused ? "▶ Resume" : "⏸ Pause"}
                    </Control>
                  )}
                  {onPlanRetarget && (
                    <Control
                      variant="icon"
                      box="auto"
                      data-testid={`grid-v2-plan-retarget-${tab.id}`}
                      title="Preview and retarget active plan"
                      onClick={onPlanRetarget}
                      rest="border-border bg-bg-primary text-text-secondary hover:border-signal-yellow/60 hover:text-signal-yellow"
                      className="px-2 text-[10px] font-semibold"
                    >
                      Retarget…
                    </Control>
                  )}
                </div>
              )}

              {planBinding && (onAssignPlanOperator || onClearPlanOperator) && (
                <>
                  <Control
                    ref={planOpFloating.refs.setReference}
                    variant="icon"
                    box="auto"
                    open={planOpMenuOpen}
                    data-testid={`grid-v2-plan-operator-pill-${tab.id}`}
                    aria-expanded={planOpMenuOpen}
                    title={
                      planOperatorTab
                        ? `Plan Operator: ${resolveTabDisplayTitle(planOperatorTab, reconciledTabs?.[planOperatorTab.id])} (${planOperatorTab.id})`
                        : "Assign Plan Operator Tab"
                    }
                    {...planOpInteractions.getReferenceProps()}
                    rest={
                      planOperatorTab
                        ? "border-accent/50 bg-accent/15 text-accent hover:border-accent"
                        : "border-border bg-bg-primary text-text-secondary hover:border-text-secondary hover:text-text-primary"
                    }
                    className="gap-1 px-2 text-[10px] max-w-[150px]"
                  >
                    <HeadsetIcon />
                    <span className="truncate">
                      {planOperatorTab
                        ? `OP: ${resolveTabDisplayTitle(planOperatorTab, reconciledTabs?.[planOperatorTab.id])}`
                        : "No Operator"}
                    </span>
                    <span aria-hidden="true">▾</span>
                  </Control>
                  {planOpMenuOpen && (
                    <FloatingPortal>
                      <div
                        ref={planOpFloating.refs.setFloating}
                        style={planOpFloating.floatingStyles}
                        data-testid={`grid-v2-plan-operator-menu-${tab.id}`}
                        className="z-50 w-64 rounded border border-border bg-bg-card p-1 shadow-xl font-mono text-xs"
                        {...planOpInteractions.getFloatingProps()}
                      >
                        <div className="px-2 py-1 text-[10px] uppercase tracking-wider text-text-muted">
                          Plan Operator ({planBinding.plan_key})
                        </div>
                        {planOperatorTab && onSelectTab && (
                          <button
                            type="button"
                            role="menuitem"
                            data-testid={`grid-v2-plan-operator-focus-${tab.id}`}
                            onClick={() => {
                              setPlanOpMenuOpen(false);
                              onSelectTab(planOperatorTab.id);
                            }}
                            className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-accent hover:bg-bg-hover"
                          >
                            <span className="truncate">
                              Focus{" "}
                              {resolveTabDisplayTitle(
                                planOperatorTab,
                                reconciledTabs?.[planOperatorTab.id],
                              )}
                            </span>
                            <span className="text-[10px] text-text-muted shrink-0">
                              {planOperatorTab.id}
                            </span>
                          </button>
                        )}
                        {terminalTabs.length === 0 ? (
                          <div className="px-2 py-1.5 text-[11px] text-text-muted">
                            No terminal Tabs on host
                          </div>
                        ) : (
                          terminalTabs.map((t) => {
                            const isCurrent = planBinding.operator_tab_id === t.id;
                            const tTitle = resolveTabDisplayTitle(t, reconciledTabs?.[t.id]);
                            return (
                              <button
                                key={t.id}
                                type="button"
                                role="menuitem"
                                disabled={isCurrent}
                                data-testid={`grid-v2-plan-operator-option-${t.id}`}
                                onClick={() => {
                                  if (isCurrent || !onAssignPlanOperator) return;
                                  setPlanOpMenuOpen(false);
                                  onAssignPlanOperator(planBinding.plan_key, t.id);
                                }}
                                className="flex w-full items-center justify-between gap-2 rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover disabled:opacity-50 disabled:cursor-default"
                              >
                                <span className="truncate">
                                  {isCurrent ? `✓ ${tTitle}` : tTitle}
                                </span>
                                <span className="text-[10px] text-text-muted shrink-0">
                                  {isCurrent
                                    ? "active"
                                    : planBinding.operator_tab_id
                                      ? "Takeover"
                                      : t.id}
                                </span>
                              </button>
                            );
                          })
                        )}
                        {planBinding.operator_tab_id && onClearPlanOperator && (
                          <>
                            <div className="my-1 border-t border-border" />
                            <button
                              type="button"
                              role="menuitem"
                              data-testid={`grid-v2-plan-operator-clear-${tab.id}`}
                              onClick={() => {
                                setPlanOpMenuOpen(false);
                                onClearPlanOperator(planBinding.plan_key);
                              }}
                              className="flex w-full items-center rounded px-2 py-1.5 text-left text-signal-red hover:bg-bg-hover"
                            >
                              Clear Operator Role
                            </button>
                          </>
                        )}
                      </div>
                    </FloatingPortal>
                  )}
                </>
              )}
            </div>
          )}

          {settingsView && onUpdateSettingsSection && (
            <div
              role="group"
              aria-label="Settings section"
              data-testid={`grid-v2-toolbar-settings-sections-${tab.id}`}
              className="inline-flex items-center gap-1 min-w-0 overflow-x-auto"
            >
              {SETTINGS_TABS.map((sec) => {
                const active = settingsView.section === sec;
                const label =
                  sec === "all" && width < 520 ? "All" : SETTINGS_TAB_LABELS[sec];
                return (
                  <Control
                    key={sec}
                    variant="icon"
                    box="auto"
                    pressed={active}
                    data-testid={`grid-v2-settings-section-${tab.id}-${sec}`}
                    onClick={() => onUpdateSettingsSection(tab.id, sec)}
                    className="px-2 text-[10px] hover:text-text-primary"
                  >
                    {label}
                  </Control>
                );
              })}
            </div>
          )}
        </div>

        {/* Right: Terminal projected controls + shell-owned common actions */}
        <div className="flex items-center gap-1 shrink-0">
          {terminalView && (
            <>
              <TtyUsagePopover
                win={terminalView.windowInfo}
                tileWidth={paneWidth}
                compact
                hasRightActions
              />

              {showFindBtn && onFindTab && (
                <Control
                  variant="icon"
                  data-testid={`grid-v2-find-${tab.id}`}
                  aria-label="Find in terminal"
                  title="Find in terminal (⌘F)"
                  onClick={() => onFindTab(tab.id)}
                  className="hover:text-text-primary"
                >
                  <FindGlyph />
                </Control>
              )}

              {showExportBtn && onExportTab && (
                <>
                  <Control
                    ref={exportFloating.refs.setReference}
                    variant="icon"
                    open={exportOpen}
                    data-testid={`grid-v2-export-${tab.id}`}
                    aria-label="Export terminal text"
                    title="Export terminal text"
                    aria-expanded={exportOpen}
                    {...exportInteractions.getReferenceProps()}
                    className="hover:text-text-primary"
                  >
                    <ExportGlyph />
                  </Control>
                  {exportOpen && (
                    <FloatingPortal>
                      <div
                        ref={exportFloating.refs.setFloating}
                        style={exportFloating.floatingStyles}
                        data-testid={`grid-v2-export-menu-${tab.id}`}
                        className="z-50 min-w-[150px] rounded border border-border bg-bg-card p-1 shadow-xl font-mono text-xs"
                        {...exportInteractions.getFloatingProps()}
                      >
                        <button
                          type="button"
                          role="menuitem"
                          data-testid={`grid-v2-export-txt-${tab.id}`}
                          onClick={() => {
                            setExportOpen(false);
                            onExportTab(tab.id, "txt");
                          }}
                          className="flex w-full items-center justify-between rounded px-2 py-1 text-left text-text-primary hover:bg-bg-hover"
                        >
                          <span>Export .txt</span>
                        </button>
                        <button
                          type="button"
                          role="menuitem"
                          data-testid={`grid-v2-export-md-${tab.id}`}
                          onClick={() => {
                            setExportOpen(false);
                            onExportTab(tab.id, "md");
                          }}
                          className="flex w-full items-center justify-between rounded px-2 py-1 text-left text-text-primary hover:bg-bg-hover"
                        >
                          <span>Export .md</span>
                        </button>
                      </div>
                    </FloatingPortal>
                  )}
                </>
              )}
            </>
          )}

          {showCopyLinkBtn && (
            <Control
              variant="icon"
              data-testid={`grid-v2-copy-link-${tab.id}`}
              aria-label="Copy Link"
              aria-disabled={!address.canCopyLink}
              disabled={!address.canCopyLink}
              title={
                address.canCopyLink
                  ? `Copy Link (${address.canonicalUrl})`
                  : address.linkUnavailableReason
              }
              onClick={handleCopyLink}
              className="hover:text-text-primary"
            >
              <LinkGlyph />
            </Control>
          )}

          <Control
            variant="icon"
            data-testid={`grid-v2-split-h-${tab.id}`}
            aria-label="Split right"
            title="Split right"
            onClick={() => onSplitTab(tab.id, "h")}
            className="hover:text-text-primary"
          >
            <SplitHorizontalGlyph />
          </Control>

          {showSplitBelowBtn && (
            <Control
              variant="icon"
              data-testid={`grid-v2-split-v-${tab.id}`}
              aria-label="Split below"
              title="Split below"
              onClick={() => onSplitTab(tab.id, "v")}
              className="hover:text-text-primary"
            >
              <SplitVerticalGlyph />
            </Control>
          )}

          <Control
            variant="icon"
            pressed={isMaximized}
            data-testid={`grid-v2-maximize-${tab.id}`}
            aria-label={isMaximized ? "Restore panes" : "Maximize pane"}
            title={isMaximized ? "Restore panes (Esc)" : "Maximize pane"}
            onClick={handleMaximizeClick}
            className="hover:text-text-primary"
          >
            <ZoomGlyph />
          </Control>

          <Control
            ref={overflowFloating.refs.setReference}
            variant="icon"
            open={overflowOpen}
            data-testid={`grid-v2-overflow-${tab.id}`}
            aria-label="More Tab actions"
            title="More Tab actions"
            aria-expanded={overflowOpen}
            {...overflowInteractions.getReferenceProps()}
            className="hover:text-text-primary"
          >
            <MoreGlyph />
          </Control>

          {overflowOpen && (
            <FloatingPortal>
              <div
                ref={overflowFloating.refs.setFloating}
                style={overflowFloating.floatingStyles}
                data-testid={`grid-v2-overflow-menu-${tab.id}`}
                className="z-50 w-64 rounded border border-border bg-bg-card p-1 shadow-xl font-mono text-xs"
                {...overflowInteractions.getFloatingProps()}
              >
                <div className="px-2 py-1 text-[10px] uppercase tracking-wider text-text-muted">
                  Tab actions
                </div>

                <button
                  type="button"
                  role="menuitem"
                  data-testid={`grid-v2-menu-new-tab-${tab.id}`}
                  onClick={() => {
                    setOverflowOpen(false);
                    onCreateTabInPane(tab.id, "terminal");
                  }}
                  className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                >
                  <span>New Tab</span>
                  <kbd className="text-[10px] text-text-muted">⌘T</kbd>
                </button>

                <button
                  type="button"
                  role="menuitem"
                  data-testid={`grid-v2-menu-rename-${tab.id}`}
                  onClick={() => {
                    setOverflowOpen(false);
                    setRenameDraft(tabDisplayTitle);
                    setRenameOpen(true);
                  }}
                  className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                >
                  <span>Rename Tab…</span>
                </button>

                <button
                  type="button"
                  role="menuitem"
                  aria-expanded={moveMenuExpanded}
                  data-testid={`grid-v2-menu-move-${tab.id}`}
                  onClick={() => setMoveMenuExpanded((v) => !v)}
                  className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                >
                  <span>Move to Page</span>
                  <span className="text-text-muted">{moveMenuExpanded ? "▾" : "▸"}</span>
                </button>

                {moveMenuExpanded && (
                  <div
                    role="group"
                    aria-label="Destination pages"
                    className="ml-2 border-l border-border pl-1 my-0.5 space-y-0.5"
                  >
                    {otherPages.map((pg) => (
                      <button
                        key={pg.id}
                        type="button"
                        role="menuitem"
                        data-testid={`grid-v2-menu-move-page-${pg.id}`}
                        onClick={() => {
                          setOverflowOpen(false);
                          onMoveTabToPage(tab.id, pg.id);
                        }}
                        className="flex w-full items-center rounded px-2 py-1 text-left text-[11px] text-text-secondary hover:text-text-primary hover:bg-bg-hover truncate"
                      >
                        {resolvePageDisplayTitle(pg, workspace, reconciledTabs)}
                      </button>
                    ))}
                    <button
                      type="button"
                      role="menuitem"
                      data-testid={`grid-v2-menu-move-new-page-${tab.id}`}
                      onClick={() => {
                        setOverflowOpen(false);
                        onMoveTabToNewPage(tab.id);
                      }}
                      className="flex w-full items-center rounded px-2 py-1 text-left text-[11px] text-accent hover:bg-bg-hover"
                    >
                      + New Page
                    </button>
                  </div>
                )}

                <div className="my-1 border-t border-border" />

                <button
                  type="button"
                  role="menuitem"
                  data-testid={`grid-v2-menu-copy-id-${tab.id}`}
                  onClick={() => {
                    setOverflowOpen(false);
                    handleCopyTabId();
                  }}
                  className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                >
                  <span>Copy Tab ID</span>
                  <span className="text-[10px] text-text-muted">{tab.id}</span>
                </button>

                <button
                  type="button"
                  role="menuitem"
                  data-testid={`grid-v2-menu-copy-link-${tab.id}`}
                  disabled={!address.canCopyLink}
                  aria-disabled={!address.canCopyLink}
                  onClick={() => {
                    if (!address.canCopyLink) return;
                    setOverflowOpen(false);
                    handleCopyLink();
                  }}
                  className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover disabled:opacity-45 disabled:cursor-not-allowed"
                >
                  <span>Copy Link</span>
                </button>
                {!address.canCopyLink && address.linkUnavailableReason && (
                  <div
                    data-testid={`grid-v2-menu-link-unavailable-${tab.id}`}
                    className="px-2 pb-1 text-[10px] leading-snug text-signal-yellow"
                  >
                    {address.linkUnavailableReason}
                  </div>
                )}

                {terminalView && (
                  <>
                    <div className="my-1 border-t border-border" />
                    {onFindTab && (
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`grid-v2-menu-find-${tab.id}`}
                        onClick={() => {
                          setOverflowOpen(false);
                          onFindTab(tab.id);
                        }}
                        className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                      >
                        <span>Find in terminal</span>
                        <kbd className="text-[10px] text-text-muted">⌘F</kbd>
                      </button>
                    )}
                    {onExportTab && (
                      <>
                        <button
                          type="button"
                          role="menuitem"
                          data-testid={`grid-v2-menu-export-txt-${tab.id}`}
                          onClick={() => {
                            setOverflowOpen(false);
                            onExportTab(tab.id, "txt");
                          }}
                          className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                        >
                          Export transcript (.txt)
                        </button>
                        <button
                          type="button"
                          role="menuitem"
                          data-testid={`grid-v2-menu-export-md-${tab.id}`}
                          onClick={() => {
                            setOverflowOpen(false);
                            onExportTab(tab.id, "md");
                          }}
                          className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                        >
                          Export transcript (.md)
                        </button>
                      </>
                    )}
                    {terminalView.liveState !== "live" && onRespawnTab && (
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`grid-v2-menu-respawn-${tab.id}`}
                        onClick={() => {
                          setOverflowOpen(false);
                          onRespawnTab(tab.id);
                        }}
                        className="flex w-full items-center rounded px-2 py-1.5 text-left text-accent hover:bg-bg-hover"
                      >
                        Respawn Terminal
                      </button>
                    )}
                  </>
                )}

                {planView && (onPlanPauseToggle || onPlanRetarget || onPlanEditAuthority || onPlanEditBaseBranch || ((planView.viewport.mode ?? "dag") === "dag" && onPlanZoomAction)) && (
                  <>
                    <div className="my-1 border-t border-border" />
                    {onPlanEditAuthority && (
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`grid-v2-menu-plan-authority-${tab.id}`}
                        onClick={() => {
                          setOverflowOpen(false);
                          onPlanEditAuthority();
                        }}
                        className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                      >
                        <span>Change Plan Authority…</span>
                      </button>
                    )}
                    {onPlanEditBaseBranch && (
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`grid-v2-menu-plan-base-${tab.id}`}
                        onClick={() => {
                          setOverflowOpen(false);
                          onPlanEditBaseBranch();
                        }}
                        className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                      >
                        <span>Edit Plan Base Branch…</span>
                      </button>
                    )}
                    {onPlanPauseToggle && (
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`grid-v2-menu-plan-pause-${tab.id}`}
                        onClick={() => {
                          setOverflowOpen(false);
                          onPlanPauseToggle();
                        }}
                        className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                      >
                        <span>
                          {planSummary?.paused ? "Resume Plan Dispatch" : "Pause Plan Dispatch"}
                        </span>
                      </button>
                    )}
                    {onPlanRetarget && (
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`grid-v2-menu-plan-retarget-${tab.id}`}
                        onClick={() => {
                          setOverflowOpen(false);
                          onPlanRetarget();
                        }}
                        className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                      >
                        <span>Retarget Active Plan…</span>
                      </button>
                    )}
                    {(planView.viewport.mode ?? "dag") === "dag" && onPlanZoomAction && (
                      <>
                        <button
                          type="button"
                          role="menuitem"
                          data-testid={`grid-v2-menu-plan-zoom-in-${tab.id}`}
                          onClick={() => {
                            setOverflowOpen(false);
                            onPlanZoomAction({ delta: 0.1 });
                          }}
                          className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                        >
                          <span>Zoom DAG in</span>
                        </button>
                        <button
                          type="button"
                          role="menuitem"
                          data-testid={`grid-v2-menu-plan-zoom-out-${tab.id}`}
                          onClick={() => {
                            setOverflowOpen(false);
                            onPlanZoomAction({ delta: -0.1 });
                          }}
                          className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                        >
                          <span>Zoom DAG out</span>
                        </button>
                        <button
                          type="button"
                          role="menuitem"
                          data-testid={`grid-v2-menu-plan-zoom-fit-${tab.id}`}
                          onClick={() => {
                            setOverflowOpen(false);
                            onPlanZoomAction({ fit: true });
                          }}
                          className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                        >
                          <span>Fit DAG</span>
                        </button>
                      </>
                    )}
                  </>
                )}

                {canManageOperator && (
                  <>
                    <div className="my-1 border-t border-border" />
                    <div className="px-2 py-0.5 text-[10px] uppercase tracking-wider text-text-muted">
                      Operator Role
                    </div>
                    {onAssignHostOperator && !opMeta.isHostOperator && (
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`grid-v2-menu-assign-host-op-${tab.id}`}
                        onClick={() => {
                          setOverflowOpen(false);
                          onAssignHostOperator(tab.id);
                        }}
                        className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                      >
                        <span>Assign as Host Operator</span>
                      </button>
                    )}
                    {onClearHostOperator && opMeta.isHostOperator && (
                      <button
                        type="button"
                        role="menuitem"
                        data-testid={`grid-v2-menu-clear-host-op-${tab.id}`}
                        onClick={() => {
                          setOverflowOpen(false);
                          onClearHostOperator();
                        }}
                        className="flex w-full items-center rounded px-2 py-1.5 text-left text-signal-red hover:bg-bg-hover"
                      >
                        <span>Clear Host Operator</span>
                      </button>
                    )}
                    {workspace.plan_bindings.map((b) =>
                      b.operator_tab_id === tab.id ? (
                        onClearPlanOperator && (
                          <button
                            key={b.plan_key}
                            type="button"
                            role="menuitem"
                            data-testid={`grid-v2-menu-clear-plan-op-${tab.id}-${b.plan_key}`}
                            onClick={() => {
                              setOverflowOpen(false);
                              onClearPlanOperator(b.plan_key);
                            }}
                            className="flex w-full items-center rounded px-2 py-1.5 text-left text-signal-red hover:bg-bg-hover truncate"
                          >
                            <span>Clear Plan OP ({b.plan_key})</span>
                          </button>
                        )
                      ) : (
                        onAssignPlanOperator && (
                          <button
                            key={b.plan_key}
                            type="button"
                            role="menuitem"
                            data-testid={`grid-v2-menu-assign-plan-op-${tab.id}-${b.plan_key}`}
                            onClick={() => {
                              setOverflowOpen(false);
                              onAssignPlanOperator(b.plan_key, tab.id);
                            }}
                            className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover truncate"
                          >
                            <span>Assign Plan OP ({b.plan_key})</span>
                          </button>
                        )
                      ),
                    )}
                  </>
                )}

                <div className="my-1 border-t border-border" />

                <button
                  type="button"
                  role="menuitem"
                  data-testid={`grid-v2-menu-split-h-${tab.id}`}
                  onClick={() => {
                    setOverflowOpen(false);
                    onSplitTab(tab.id, "h");
                  }}
                  className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                >
                  Split Right
                </button>
                <button
                  type="button"
                  role="menuitem"
                  data-testid={`grid-v2-menu-split-v-${tab.id}`}
                  onClick={() => {
                    setOverflowOpen(false);
                    onSplitTab(tab.id, "v");
                  }}
                  className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                >
                  Split Below
                </button>
                <button
                  type="button"
                  role="menuitem"
                  data-testid={`grid-v2-menu-maximize-${tab.id}`}
                  onClick={() => {
                    setOverflowOpen(false);
                    handleMaximizeClick();
                  }}
                  className="flex w-full items-center rounded px-2 py-1.5 text-left text-text-primary hover:bg-bg-hover"
                >
                  {isMaximized ? "Restore Panes" : "Maximize Pane"}
                </button>

                <div className="my-1 border-t border-border" />

                <button
                  type="button"
                  role="menuitem"
                  data-testid={`grid-v2-menu-close-${tab.id}`}
                  onClick={() => {
                    setOverflowOpen(false);
                    onCloseTab(tab.id);
                  }}
                  className="flex w-full items-center justify-between rounded px-2 py-1.5 text-left text-signal-red hover:bg-bg-hover"
                >
                  <span>Close Tab</span>
                  <kbd className="text-[10px] text-text-muted">⌘W</kbd>
                </button>
              </div>
            </FloatingPortal>
          )}

          <Control
            variant="icon"
            data-testid={`grid-v2-close-tab-${tab.id}`}
            aria-label={`Close ${tabDisplayTitle}`}
            title={`Close ${tabDisplayTitle}`}
            onClick={() => onCloseTab(tab.id)}
            rest="border-border text-signal-red hover:border-signal-red hover:bg-bg-hover"
          >
            <TileCloseGlyph />
          </Control>
        </div>
      </div>

      {renameOpen && (
        <Dialog title="Rename Tab" onClose={() => setRenameOpen(false)}>
          <form
            className="space-y-3"
            onSubmit={(e) => {
              e.preventDefault();
              const trimmed = renameDraft.trim();
              if (!trimmed) return;
              onRenameTab(tab.id, trimmed);
              setRenameOpen(false);
            }}
          >
            <input
              aria-label="Tab title"
              data-testid={`grid-v2-rename-input-${tab.id}`}
              value={renameDraft}
              onChange={(e) => setRenameDraft(e.target.value)}
              maxLength={60}
              className="w-full rounded border border-border bg-bg-card px-2 py-1.5 text-xs font-mono text-text-primary outline-none focus:border-accent"
            />
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setRenameOpen(false)}
                className="rounded border border-border px-2.5 py-1 text-xs hover:bg-bg-hover"
              >
                Cancel
              </button>
              <button
                type="submit"
                data-testid={`grid-v2-rename-submit-${tab.id}`}
                className="rounded border border-accent bg-accent/15 px-2.5 py-1 text-xs text-accent hover:bg-accent/25"
              >
                Rename
              </button>
            </div>
          </form>
        </Dialog>
      )}
    </>
  );
}
