/**
 * Isolated Grid Pages API v2 activation entry point (`SHL-205`).
 *
 * Designed so the final cutover PR (`SHL-206`) can switch Grid.app onto v2 in
 * one deterministic swap and remove old v1 wiring (`grid-client.ts`,
 * `grid-workspace-context.tsx`, `types/grid.ts`, `grid-workspace-page.tsx`).
 *
 * UX boundaries respected:
 * - New toolbar, compose strip, and confirmation dialog polish -> `SHL-199`
 * - Multi-host sidebar, drag-and-drop, and footer polish -> `SHL-200`
 * - Canonical `/tab_<12>` routing and browser handoff -> `SHL-187`
 * - Plan-binding client methods -> plan PR (`SHL-203`)
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { PlansSection } from "@/components/sidebar/plans-section";
import { useChromeDispatch, useChromeState } from "@/contexts/chrome-context";
import {
  GridV2WorkspaceProvider,
  useGridV2Workspace,
} from "@/contexts/grid-v2-workspace-context";
import { useRegisterTopBarSlot } from "@/contexts/top-bar-slot-context";
import { useIsMobile } from "@/hooks/use-is-mobile";
import { gridV2PageToSidebarModel } from "@/lib/grid-v2-view-adapters";
import type { HostConnection } from "@/lib/host-connection";
import { GridV2Stage } from "./grid-v2-stage";

/**
 * Explicit activation seam recorded for `SHL-206`.
 */
export const GRID_V2_ACTIVATION_POINT = {
  issue: "SHL-205",
  activateIn: "SHL-206",
  frontendEntry: "app/frontend/src/components/grid/v2/grid-v2-entry.tsx#GridV2ShellEntry",
  frontendState: "app/frontend/src/contexts/grid-v2-workspace-context.tsx#GridV2WorkspaceProvider",
  frontendClient: "app/frontend/src/api/grid-v2-client.ts",
  frontendAdapters: "app/frontend/src/lib/grid-v2-view-adapters.ts",
  frontendLayout: "app/frontend/src/lib/grid-v2-layout.ts",
  desktopBridge: "app/desktop/src/grid-v2-bridge.ts",
  devHarnessRoute: "/__grid-v2",
  replaceInCutover: [
    "app/frontend/src/router.tsx (swap GridWorkspacePage for GridV2ShellEntry + SHL-187 routes)",
    "app/frontend/src/lib/host-connection.ts (bump GRID_CLIENT_API_* to 2)",
    "app/desktop/src/api-version.ts + main.ts + preload.ts (activate desktop grid-v2-bridge)",
  ],
} as const;

export interface GridV2ShellEntryProps {
  /**
   * Optional explicit host list for multi-host switching (used by isolated
   * tests, E2E, and demos; production multi-host shell injects registered hosts).
   */
  hosts?: HostConnection[];
  /** Single explicit connection override when `hosts` is omitted. */
  connection?: HostConnection;
  initialHostId?: string;
  /** Mount live `<GridTerminal>` and `<iframe>` views (defaults true when `hosts` is omitted). */
  liveViews?: boolean;
}

function LiveSidebarFooter({ hostId }: { hostId: string | null }) {
  const navigate = useNavigate();
  return (
    <div className="border-t border-border px-2 py-2 shrink-0 overflow-y-auto max-h-[45%]">
      <PlansSection
        activePlanId={null}
        onOpenPlan={(slugId) => void navigate({ to: "/plan/$id", params: { id: slugId } })}
        onOpenPlanQueue={(slugId) =>
          void navigate({ to: "/plan/$id", params: { id: slugId } })
        }
        onOpenWorkspace={(targetHostId) =>
          void navigate({ to: "/workspace/$workspace", params: { workspace: targetHostId || hostId || "" } })
        }
      />
    </div>
  );
}

function LiveTopBarBridge({
  hostId,
  pageTitle,
  tabTitle,
}: {
  hostId: string;
  pageTitle: string;
  tabTitle: string;
}) {
  const { sidebarOpen } = useChromeState();
  const { setSidebarOpen } = useChromeDispatch();
  const onToggleSidebar = useCallback(
    () => setSidebarOpen(!sidebarOpen),
    [setSidebarOpen, sidebarOpen],
  );
  const slot = useMemo(
    () => ({
      connected: true,
      sessions: [],
      currentSession: null,
      currentWindow: null,
      sessionName: pageTitle,
      windowName: tabTitle,
      sidebarOpen,
      server: hostId,
      onNavigate: () => {},
      onToggleSidebar,
    }),
    [hostId, onToggleSidebar, pageTitle, sidebarOpen, tabTitle],
  );
  useRegisterTopBarSlot(slot);
  return null;
}

function LiveSidebarGate({ children }: { children: React.ReactNode }) {
  const isMobile = useIsMobile();
  const { sidebarOpen } = useChromeState();
  const { dismissSidebar } = useChromeDispatch();

  useEffect(() => {
    if (!isMobile || !sidebarOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        dismissSidebar();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [isMobile, sidebarOpen, dismissSidebar]);

  if (isMobile) {
    if (!sidebarOpen) return null;
    return (
      <div
        role="dialog"
        aria-modal="true"
        aria-label="Navigation"
        className="fixed inset-0 z-40 flex"
      >
        <div className="relative z-10 h-full">{children}</div>
        <button
          type="button"
          aria-label="Close sidebar"
          className="flex-1 bg-black/40"
          onClick={dismissSidebar}
        />
      </div>
    );
  }
  if (!sidebarOpen) return null;
  return <>{children}</>;
}

function GridV2InnerShell({
  hosts,
  activeHostId,
  onSelectHost,
  liveViews = false,
}: {
  hosts?: HostConnection[];
  activeHostId?: string | null;
  onSelectHost?: (hostId: string) => void;
  liveViews?: boolean;
}) {
  const ctx = useGridV2Workspace();
  const {
    hostId,
    workspace,
    engine,
    loading,
    error,
    lastSyncNotice,
    selection,
    pages,
    selectedPage,
    focusedTab,
    reconciledTabs,
    maximizedTabId,
    pendingCloseConfirmation,
  } = ctx;

  const sidebarModels = useMemo(() => {
    if (!workspace) return [];
    return pages.map((p) => gridV2PageToSidebarModel(p, workspace, reconciledTabs, selection));
  }, [pages, workspace, reconciledTabs, selection]);

  const focusedAddress = focusedTab ? ctx.getTabAddress(focusedTab.id) : null;
  const otherHosts = (hosts ?? []).filter((h) => h.hostId && h.hostId !== activeHostId);
  const otherPages = pages.filter((p) => p.id !== selectedPage?.id);

  const asideEl = (
    <aside
      data-testid={liveViews ? "grid-sidebar" : "grid-v2-rail"}
      aria-label="Sidebar"
      className="w-64 h-full shrink-0 border-r border-border bg-bg-card flex flex-col min-h-0"
    >
        {hosts && hosts.length > 0 && onSelectHost && (
          <div
            data-testid="grid-v2-host-switcher"
            className="p-2 border-b border-border flex flex-wrap gap-1"
          >
            {hosts.map((h) => {
              const id = h.hostId ?? h.origin;
              const active = id === activeHostId;
              return (
                <button
                  key={id}
                  type="button"
                  data-testid={`grid-v2-host-btn-${id}`}
                  aria-pressed={active}
                  onClick={() => onSelectHost(id)}
                  className={`rounded border px-2 py-1 text-xs ${
                    active
                      ? "border-accent bg-accent/15 text-text-primary"
                      : "border-border text-text-secondary hover:bg-bg-hover"
                  }`}
                >
                  {h.name ?? id}
                </button>
              );
            })}
          </div>
        )}

        <div className="p-2 border-b border-border flex items-center justify-between gap-2">
          <div className="min-w-0">
            <div data-testid="grid-v2-workspace-name" className="text-xs font-semibold truncate">
              {workspace?.name ?? hostId ?? "Loading…"}
            </div>
            <div className="text-[10px] text-text-muted truncate">
              rev {workspace?.rev ?? "—"} · engine {engine?.status ?? "unknown"}
            </div>
          </div>
          <button
            type="button"
            data-testid="grid-v2-new-solo-page"
            onClick={() => {
              void ctx.createSoloTab(
                { kind: "terminal", title: "New Solo" },
                { pageTitle: "New Solo", focus: true },
              );
            }}
            className="rounded border border-border px-2 py-1 text-[11px] hover:bg-bg-hover shrink-0"
          >
            + Page
          </button>
        </div>

        <div className="flex-1 min-h-0 overflow-y-auto p-2 space-y-2">
          {sidebarModels.map((pm) => (
            <div
              key={pm.pageId}
              data-testid={`grid-v2-page-row-${pm.pageId}`}
              data-page-solo={String(pm.isSolo)}
              data-page-selected={String(pm.isSelected)}
              className={`rounded border p-1.5 space-y-1 ${
                pm.isSelected ? "border-accent/60 bg-accent/5" : "border-border/60"
              }`}
            >
              <div className="flex items-center justify-between gap-1">
                <button
                  type="button"
                  data-testid={`grid-v2-select-page-${pm.pageId}`}
                  onClick={() => void ctx.selectPage(pm.pageId)}
                  className="text-left text-xs font-medium truncate flex-1 hover:underline"
                >
                  {pm.title}
                </button>
                <button
                  type="button"
                  title="Add Tab to top-left pane"
                  data-testid={`grid-v2-page-add-top-left-${pm.pageId}`}
                  onClick={() => {
                    void ctx.createTopLeftTab(
                      pm.pageId,
                      { kind: "terminal", title: "Top-Left Tab" },
                      { focus: false },
                    );
                  }}
                  className="rounded border border-border px-1.5 py-0.5 text-[10px] hover:bg-bg-hover"
                >
                  +
                </button>
                <button
                  type="button"
                  title="Close Page"
                  data-testid={`grid-v2-close-page-${pm.pageId}`}
                  onClick={() => void ctx.closePage(pm.pageId)}
                  className="rounded border border-border px-1.5 py-0.5 text-[10px] text-red-400 hover:bg-bg-hover"
                >
                  ×
                </button>
              </div>

              {!pm.isSolo && (
                <div className="pl-2 space-y-0.5">
                  {pm.tabs.map((t) => (
                    <button
                      key={t.tabId}
                      type="button"
                      data-testid={`grid-v2-select-tab-${t.tabId}`}
                      data-tab-focused={String(t.isFocused)}
                      data-tab-visible={String(t.isVisible)}
                      onClick={() => void ctx.selectTab(t.tabId)}
                      className={`w-full flex items-center justify-between gap-1 rounded px-1.5 py-0.5 text-[11px] text-left ${
                        t.isFocused
                          ? "bg-accent/20 text-text-primary"
                          : "text-text-secondary hover:bg-bg-hover"
                      }`}
                    >
                      <span className="truncate">
                        {t.kindGlyph} {t.title}
                      </span>
                      {t.isOperator && (
                        <span className="text-[9px] text-accent shrink-0">OP</span>
                      )}
                    </button>
                  ))}
                </div>
              )}
            </div>
          ))}
        </div>
        {liveViews && <LiveSidebarFooter hostId={hostId} />}
      </aside>
  );

  return (
    <div
      data-testid="grid-v2-shell"
      data-host-id={hostId ?? ""}
      data-selected-page-id={selection.selected_page_id ?? ""}
      data-focused-tab-id={selection.focused_tab_id ?? ""}
      data-visible-tab-ids={selection.visible_tab_ids.join(",")}
      className={`flex ${liveViews ? "h-full flex-1" : "h-screen"} w-full min-h-0 bg-bg-primary text-text-primary font-mono`}
    >
      {liveViews && (
        <LiveTopBarBridge
          hostId={hostId ?? ""}
          pageTitle={selectedPage?.title ?? ""}
          tabTitle={focusedTab?.title ?? ""}
        />
      )}
      {liveViews ? <LiveSidebarGate>{asideEl}</LiveSidebarGate> : asideEl}

      {/* Main stage & minimal adapter status header (full toolbar/confirm UX belongs to SHL-199) */}
      <main className="flex-1 flex flex-col min-h-0 min-w-0">
        <header
          data-testid="grid-v2-header"
          className="px-3 py-2 border-b border-border bg-bg-card flex items-center justify-between gap-3 shrink-0 text-xs"
        >
          <div className="flex items-center gap-2 min-w-0">
            <span className="font-semibold truncate">
              {selectedPage?.title ?? "No Page Selected"}
            </span>
            {focusedAddress && (
              <span
                data-testid="grid-v2-focused-address"
                data-can-copy-link={String(focusedAddress.canCopyLink)}
                className="text-[11px] text-text-secondary truncate"
              >
                {focusedAddress.displayAddress}
              </span>
            )}
          </div>

          {focusedTab && (
            <div className="flex items-center gap-1.5 shrink-0">
              {otherPages.length > 0 && (
                <button
                  type="button"
                  data-testid="grid-v2-move-to-next-page"
                  onClick={() => {
                    void ctx.moveTab(focusedTab.id, {
                      mode: "page_top_left",
                      target_page_id: otherPages[0].id,
                    });
                  }}
                  className="rounded border border-border px-2 py-0.5 text-[11px] hover:bg-bg-hover"
                >
                  Move → {otherPages[0].title}
                </button>
              )}
              {otherHosts.length > 0 && (
                <button
                  type="button"
                  data-testid="grid-v2-attempt-cross-host-move"
                  onClick={() => {
                    void ctx.moveTab(
                      focusedTab.id,
                      { mode: "new_page", page_title: focusedTab.title },
                      { targetHostId: otherHosts[0].durableHostId ?? otherHosts[0].hostId ?? "" },
                    );
                  }}
                  className="rounded border border-border px-2 py-0.5 text-[11px] text-amber-300 hover:bg-bg-hover"
                >
                  Cross-Host Move
                </button>
              )}
            </div>
          )}
        </header>

        {error && (
          <div
            role="alert"
            data-testid="grid-v2-error-banner"
            data-error-kind={error.kind}
            data-error-code={error.code ?? ""}
            className="px-3 py-2 border-b border-red-500/40 bg-red-500/10 text-red-200 text-xs flex items-center justify-between gap-2"
          >
            <span>
              [{error.kind}] {error.message}
              {lastSyncNotice ? ` — ${lastSyncNotice}` : ""}
            </span>
            <button
              type="button"
              data-testid="grid-v2-dismiss-error"
              onClick={ctx.clearError}
              className="rounded border border-red-400/50 px-2 py-0.5 text-[11px]"
            >
              Dismiss
            </button>
          </div>
        )}

        {pendingCloseConfirmation && (
          <div
            role="dialog"
            aria-label="Confirm terminate active work"
            data-testid="grid-v2-close-confirm"
            className="px-3 py-2 border-b border-amber-500/40 bg-amber-500/10 text-amber-100 text-xs flex items-center justify-between gap-2"
          >
            <span>{pendingCloseConfirmation.reason}</span>
            <div className="flex items-center gap-1.5 shrink-0">
              <button
                type="button"
                data-testid="grid-v2-close-cancel"
                onClick={ctx.cancelPendingClose}
                className="rounded border border-border px-2 py-0.5 text-[11px]"
              >
                Cancel
              </button>
              <button
                type="button"
                data-testid="grid-v2-close-confirm-terminate"
                onClick={() => void ctx.confirmPendingClose()}
                className="rounded border border-red-400 bg-red-500/20 px-2 py-0.5 text-[11px] text-red-200"
              >
                Terminate
              </button>
            </div>
          </div>
        )}

        {loading && !workspace ? (
          <div
            data-testid="grid-v2-loading"
            className="flex-1 flex items-center justify-center text-xs text-text-muted"
          >
            Loading Grid Pages workspace…
          </div>
        ) : workspace && selectedPage ? (
          <GridV2Stage
            page={selectedPage}
            workspace={workspace}
            reconciledTabs={reconciledTabs}
            selection={selection}
            maximizedTabId={maximizedTabId}
            liveViews={liveViews}
            onSelectTab={(tid) => void ctx.selectTab(tid)}
            onSplitTab={(tid, dir) => {
              void ctx.splitTab(tid, dir, { kind: "terminal", title: "Split Terminal" });
            }}
            onCloseTab={(tid) => void ctx.closeTab(tid)}
            onCommitSplitWeights={(path, weights) => {
              void ctx.setSplitWeights(selectedPage.id, path, weights);
            }}
            onRespawnTab={(tid) => void ctx.respawnTab(tid)}
            onUpdateWebviewUrl={(tid, url) => void ctx.updateTab(tid, { webview_url: url })}
            onUpdateSettingsSection={(tid, section) => void ctx.updateTab(tid, { section })}
            onUpdatePlanMode={(tid, mode) =>
              void ctx.updateTab(tid, {
                viewport: { ...(workspace.tabs[tid]?.plan?.viewport ?? {}), mode },
              })
            }
          />
        ) : (
          <div
            data-testid="grid-v2-empty"
            className="flex-1 flex items-center justify-center text-xs text-text-muted"
          >
            No Pages on this host. Click + Page to create one.
          </div>
        )}
      </main>
    </div>
  );
}

/**
 * Isolated activation entry point for Grid Pages API v2.
 */
export function GridV2ShellEntry({
  hosts,
  connection,
  initialHostId,
  liveViews,
}: GridV2ShellEntryProps) {
  const [selectedHostId, setSelectedHostId] = useState<string | null>(
    () => initialHostId ?? hosts?.[0]?.hostId ?? hosts?.[0]?.origin ?? null,
  );

  const activeConnection = useMemo<HostConnection | undefined>(() => {
    if (hosts && hosts.length > 0) {
      return (
        hosts.find((h) => (h.hostId ?? h.origin) === selectedHostId) ?? hosts[0]
      );
    }
    return connection;
  }, [hosts, selectedHostId, connection]);

  const effectiveLiveViews = liveViews ?? (!hosts || hosts.length === 0);

  return (
    <GridV2WorkspaceProvider connection={activeConnection}>
      <GridV2InnerShell
        hosts={hosts}
        activeHostId={activeConnection?.hostId ?? activeConnection?.origin ?? null}
        onSelectHost={setSelectedHostId}
        liveViews={effectiveLiveViews}
      />
    </GridV2WorkspaceProvider>
  );
}

const DEFAULT_HARNESS_HOSTS: HostConnection[] = [
  {
    hostId: "host_y8m4k2qx7n3p",
    durableHostId: "host_y8m4k2qx7n3p",
    name: "aws-01",
    origin: "https://hk-aws-01.bat-ordinal.ts.net",
    wsOrigin: "wss://hk-aws-01.bat-ordinal.ts.net",
    canonicalUrl: "https://hk-aws-01.bat-ordinal.ts.net",
    mode: "bundled",
    negotiatedApiVersion: 2,
    health: null,
    status: "connected",
    error: null,
    errorCode: null,
  },
  {
    hostId: "host_9p3n7xq2k4m8",
    durableHostId: "host_9p3n7xq2k4m8",
    name: "MacBook",
    origin: "http://127.0.0.1:6133",
    wsOrigin: "ws://127.0.0.1:6133",
    canonicalUrl: null,
    mode: "bundled",
    negotiatedApiVersion: 2,
    health: null,
    status: "connected",
    error: null,
    errorCode: null,
  },
];

/**
 * Dev-only harness route (`/__grid-v2`, registered only under `import.meta.env.DEV`)
 * used by Playwright E2E and demo scripts to qualify `GridV2ShellEntry` in
 * Chromium independently of the live v1 server.
 */
export function GridV2HarnessPage() {
  return <GridV2ShellEntry hosts={DEFAULT_HARNESS_HOSTS} />;
}
