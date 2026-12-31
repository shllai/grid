import { useEffect, useState } from "react";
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
import { Dialog } from "@/components/dialog";
import { TtyUsagePopover } from "@/components/minimal-terminal";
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
import { copyToClipboard } from "@/lib/clipboard";
import { pinDragImage } from "@/lib/drag-image";
import { tabKindMeta } from "@/lib/grid-v2-layout";
import { writeGridV2TabDragData } from "@/lib/grid-v2-tab-drag";
import {
  adaptGridV2PlanView,
  adaptGridV2SettingsView,
  adaptGridV2TerminalView,
  adaptGridV2WebviewView,
  gridV2TabAddressView,
} from "@/lib/grid-v2-view-adapters";
import type {
  ReconciledTabV2,
  SplitDir,
  TabKind,
  TabV2,
  WorkspaceDocV2,
  WorkspaceSelection,
} from "@/types/grid-v2";
import { isOperatorTab } from "./grid-v2-pane-tab-bar";

export interface GridV2TabToolbarProps {
  tab: TabV2;
  reconciled?: ReconciledTabV2;
  workspace: WorkspaceDocV2;
  selection: WorkspaceSelection;
  isSolo: boolean;
  paneCount: number;
  paneWidth?: number;
  isMaximized: boolean;
  readOnly?: boolean;
  onSplitTab: (tabId: string, dir: SplitDir) => void;
  onCloseTab: (tabId: string) => void;
  onToggleMaximize: (tabId: string) => void;
  onCreateTabInPane: (anchorTabId: string, kind: TabKind) => void;
  onRenameTab: (tabId: string, title: string) => void;
  onMoveTabToPage: (tabId: string, targetPageId: string) => void;
  onMoveTabToNewPage: (tabId: string) => void;
  onFindTab?: (tabId: string) => void;
  onExportTab?: (tabId: string, format: "txt" | "md") => void;
  onRespawnTab?: (tabId: string) => void;
  onUpdateWebviewUrl?: (tabId: string, url: string) => void;
  onUpdateSettingsSection?: (tabId: string, section: string) => void;
  onUpdatePlanMode?: (tabId: string, mode: "dag" | "list") => void;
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
  workspace,
  selection,
  isSolo,
  paneCount,
  paneWidth,
  isMaximized,
  readOnly = false,
  onSplitTab,
  onCloseTab,
  onToggleMaximize,
  onCreateTabInPane,
  onRenameTab,
  onMoveTabToPage,
  onMoveTabToNewPage,
  onFindTab,
  onExportTab,
  onRespawnTab,
  onUpdateWebviewUrl,
  onUpdateSettingsSection,
  onUpdatePlanMode,
  onDragStartTab,
  onDragEndTab,
}: GridV2TabToolbarProps) {
  const toast = useOptionalToast();
  const address = gridV2TabAddressView(tab);
  const kindMeta = tabKindMeta(tab.kind);
  const operator = isOperatorTab(tab, workspace);

  const [urlDraft, setUrlDraft] = useState(tab.webview?.url ?? "");
  useEffect(() => {
    setUrlDraft(tab.webview?.url ?? "");
  }, [tab.id, tab.webview?.url]);

  const [exportOpen, setExportOpen] = useState(false);
  const [overflowOpen, setOverflowOpen] = useState(false);
  const [moveMenuExpanded, setMoveMenuExpanded] = useState(false);
  const [renameOpen, setRenameOpen] = useState(false);
  const [renameDraft, setRenameDraft] = useState(tab.title);

  useEffect(() => {
    if (!overflowOpen) setMoveMenuExpanded(false);
  }, [overflowOpen]);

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

  const handleCopyTabId = () => {
    void copyToClipboard(tab.id).then((ok) => {
      toast?.addToast(
        ok ? `Copied Tab ID: ${tab.id}` : `Tab ID: ${tab.id}`,
        "info",
      );
    });
  };

  const handleCopyLink = () => {
    if (!address.canCopyLink || !address.canonicalUrl) {
      toast?.addToast(
        address.linkUnavailableReason ?? "Canonical HTTPS origin unavailable",
        "info",
      );
      return;
    }
    const url = address.canonicalUrl;
    void copyToClipboard(url).then((ok) => {
      toast?.addToast(ok ? `Copied link: ${url}` : `Tab link: ${url}`, "info");
    });
  };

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
        className="flex items-center justify-between gap-2 px-2 h-9 border-b border-border bg-bg-card shrink-0 min-w-0 font-mono text-xs select-none"
      >
        {/* Left identity / multi-Tab non-duplicate context */}
        <div className="flex items-center gap-1.5 min-w-0 flex-1">
          {isSolo ? (
            <div
              data-testid={`grid-v2-solo-drag-${tab.id}`}
              data-drag-source="solo-grip"
              draggable
              onDragStart={(e) => {
                pinDragImage(e);
                writeGridV2TabDragData(e.dataTransfer, {
                  host_id: workspace.host_id,
                  tab_id: tab.id,
                });
                onDragStartTab?.(tab.id);
              }}
              onDragEnd={() => {
                onDragEndTab?.();
              }}
              title={`Drag ${tab.title} to another Page`}
              className="inline-flex items-center gap-1.5 min-w-0 max-w-[260px] rounded px-1 py-0.5 cursor-grab active:cursor-grabbing hover:bg-bg-hover"
            >
              <GripDotsGlyph />
              <span aria-hidden="true" className="text-text-muted shrink-0">
                {kindMeta.glyph}
              </span>
              <span
                data-testid={`grid-v2-toolbar-title-${tab.id}`}
                className="font-medium truncate text-text-primary"
              >
                {tab.title}
              </span>
              {operator && (
                <span
                  data-testid={`grid-v2-toolbar-operator-${tab.id}`}
                  title="Plan Operator"
                  aria-label="Plan Operator"
                  className="inline-flex items-center gap-0.5 rounded px-1 py-0.5 text-[10px] bg-accent/15 text-accent shrink-0"
                >
                  <HeadsetIcon />
                  <span>OP</span>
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
                  {operator && (
                    <span
                      data-testid={`grid-v2-toolbar-operator-${tab.id}`}
                      title="Plan Operator"
                      aria-label="Plan Operator"
                      className="inline-flex items-center gap-0.5 rounded px-1 py-0.5 text-[10px] bg-accent/15 text-accent shrink-0"
                    >
                      <HeadsetIcon />
                      <span>OP</span>
                    </span>
                  )}
                </div>
              )}
            </>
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
                className="min-w-0 flex-1 rounded border border-border bg-bg-primary px-2 py-0.5 text-[11px] text-text-primary outline-none focus:border-accent"
              />
              <button
                type="submit"
                className="rounded border border-border px-1.5 py-0.5 text-[10px] text-text-secondary hover:text-text-primary hover:bg-bg-hover shrink-0"
              >
                Go
              </button>
            </form>
          )}

          {planView && (
            <div
              data-testid={`grid-v2-toolbar-plan-bar-${tab.id}`}
              className="flex items-center gap-1.5 min-w-0 overflow-hidden"
            >
              {onUpdatePlanMode && (
                <div
                  role="group"
                  aria-label="Plan view mode"
                  className="inline-flex rounded border border-border bg-bg-primary p-0.5 shrink-0"
                >
                  {(["dag", "list"] as const).map((mode) => {
                    const active = (planView.viewport.mode ?? "dag") === mode;
                    return (
                      <button
                        key={mode}
                        type="button"
                        data-testid={`grid-v2-plan-mode-${tab.id}-${mode}`}
                        aria-pressed={active}
                        onClick={() => onUpdatePlanMode(tab.id, mode)}
                        className={`rounded px-1.5 py-0.5 text-[10px] uppercase ${
                          active
                            ? "bg-accent/20 text-accent font-semibold"
                            : "text-text-secondary hover:text-text-primary"
                        }`}
                      >
                        {mode}
                      </button>
                    );
                  })}
                </div>
              )}
              {planView.projectRef && (
                <span className="truncate text-[11px] text-text-secondary hidden sm:inline">
                  {planView.projectRef}
                </span>
              )}
              <span className="text-[10px] text-text-muted tabular-nums shrink-0 hidden md:inline">
                {Math.round((planView.viewport.zoom ?? 1) * 100)}%
              </span>
            </div>
          )}

          {settingsView && onUpdateSettingsSection && (
            <div
              role="group"
              aria-label="Settings section"
              data-testid={`grid-v2-toolbar-settings-sections-${tab.id}`}
              className="inline-flex items-center gap-1 min-w-0 overflow-x-auto"
            >
              {["hosts", "connections", "appearance"].map((sec) => {
                const active = settingsView.section === sec;
                return (
                  <button
                    key={sec}
                    type="button"
                    data-testid={`grid-v2-settings-section-${tab.id}-${sec}`}
                    aria-pressed={active}
                    onClick={() => onUpdateSettingsSection(tab.id, sec)}
                    className={`rounded border px-1.5 py-0.5 text-[10px] shrink-0 ${
                      active
                        ? "border-accent text-accent bg-accent/10"
                        : "border-border text-text-secondary hover:text-text-primary"
                    }`}
                  >
                    {sec}
                  </button>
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
                <button
                  type="button"
                  data-testid={`grid-v2-find-${tab.id}`}
                  aria-label="Find in terminal"
                  title="Find in terminal (⌘F)"
                  onClick={() => onFindTab(tab.id)}
                  className="inline-flex items-center justify-center rounded border border-border p-1 text-text-secondary hover:text-text-primary hover:bg-bg-hover"
                >
                  <FindGlyph />
                </button>
              )}

              {showExportBtn && onExportTab && (
                <>
                  <button
                    ref={exportFloating.refs.setReference}
                    type="button"
                    data-testid={`grid-v2-export-${tab.id}`}
                    aria-label="Export terminal text"
                    title="Export terminal text"
                    aria-expanded={exportOpen}
                    {...exportInteractions.getReferenceProps()}
                    className="inline-flex items-center justify-center rounded border border-border p-1 text-text-secondary hover:text-text-primary hover:bg-bg-hover"
                  >
                    <ExportGlyph />
                  </button>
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

          {!address.canCopyLink && address.linkUnavailableReason && (
            <span
              data-testid={`grid-v2-link-unavailable-${tab.id}`}
              title={address.linkUnavailableReason}
              className="hidden sm:inline-flex items-center rounded border border-amber-500/40 bg-amber-500/10 px-1.5 py-0.5 text-[10px] text-amber-300/90 shrink-0"
            >
              No HTTPS origin
            </span>
          )}

          {showCopyLinkBtn && (
            <button
              type="button"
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
              className="inline-flex items-center justify-center rounded border border-border p-1 text-text-secondary hover:text-text-primary hover:bg-bg-hover disabled:opacity-40 disabled:cursor-not-allowed"
            >
              <LinkGlyph />
            </button>
          )}

          <button
            type="button"
            data-testid={`grid-v2-split-h-${tab.id}`}
            aria-label="Split right"
            title="Split right"
            onClick={() => onSplitTab(tab.id, "h")}
            className="inline-flex items-center justify-center rounded border border-border p-1 text-text-secondary hover:text-text-primary hover:bg-bg-hover"
          >
            <SplitHorizontalGlyph />
          </button>

          {showSplitBelowBtn && (
            <button
              type="button"
              data-testid={`grid-v2-split-v-${tab.id}`}
              aria-label="Split below"
              title="Split below"
              onClick={() => onSplitTab(tab.id, "v")}
              className="inline-flex items-center justify-center rounded border border-border p-1 text-text-secondary hover:text-text-primary hover:bg-bg-hover"
            >
              <SplitVerticalGlyph />
            </button>
          )}

          <button
            type="button"
            data-testid={`grid-v2-maximize-${tab.id}`}
            aria-label={isMaximized ? "Restore panes" : "Maximize pane"}
            aria-pressed={isMaximized}
            title={isMaximized ? "Restore panes (Esc)" : "Maximize pane"}
            onClick={handleMaximizeClick}
            className={`inline-flex items-center justify-center rounded border p-1 transition-colors ${
              isMaximized
                ? "border-accent text-accent bg-accent/15"
                : "border-border text-text-secondary hover:text-text-primary hover:bg-bg-hover"
            }`}
          >
            <ZoomGlyph />
          </button>

          <button
            ref={overflowFloating.refs.setReference}
            type="button"
            data-testid={`grid-v2-overflow-${tab.id}`}
            aria-label="More Tab actions"
            title="More Tab actions"
            aria-expanded={overflowOpen}
            {...overflowInteractions.getReferenceProps()}
            className="inline-flex items-center justify-center rounded border border-border p-1 text-text-secondary hover:text-text-primary hover:bg-bg-hover"
          >
            <MoreGlyph />
          </button>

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
                    setRenameDraft(tab.title);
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
                        {pg.title}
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
                    className="px-2 pb-1 text-[10px] leading-snug text-amber-300/90"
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

          <button
            type="button"
            data-testid={`grid-v2-close-tab-${tab.id}`}
            aria-label={`Close ${tab.title}`}
            title={`Close ${tab.title}`}
            onClick={() => onCloseTab(tab.id)}
            className="inline-flex items-center justify-center rounded border border-border p-1 text-signal-red hover:bg-bg-hover"
          >
            <TileCloseGlyph />
          </button>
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
