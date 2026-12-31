/**
 * Isolated Grid Pages API v2 activation entry point (`SHL-205` / `SHL-200`).
 *
 * Designed so the final cutover PR (`SHL-206`) can switch Grid.app onto v2 in
 * one deterministic swap and remove old v1 wiring (`grid-client.ts`,
 * `grid-workspace-context.tsx`, `types/grid.ts`, `grid-workspace-page.tsx`).
 *
 * UX boundaries respected:
 * - Multi-host sidebar, status rows, drag-and-drop, and footer -> `SHL-200`
 * - New toolbar, compose strip, and confirmation dialog polish -> `SHL-199`
 * - Canonical `/tab_<12>` routing and browser handoff -> `SHL-187`
 * - Plan-binding client methods -> plan PR (`SHL-203`)
 */

import { useCallback, useMemo, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { Shell } from "@/components/shell/shell";
import {
  ChromeProvider,
  useChromeDispatch,
  useChromeState,
  useOptionalChromeState,
} from "@/contexts/chrome-context";
import {
  GridV2WorkspaceProvider,
  formatHostStatusLabel,
  useGridV2Workspace,
} from "@/contexts/grid-v2-workspace-context";
import { useOptionalRegisterTopBarSlot } from "@/contexts/top-bar-slot-context";
import { useIsMobile } from "@/hooks/use-is-mobile";
import { useSidebarResize } from "@/hooks/use-sidebar-resize";
import type { HostConnection } from "@/lib/host-connection";
import { GridV2Footer } from "./grid-v2-footer";
import { GridV2Sidebar } from "./grid-v2-sidebar";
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

function GridV2InnerShell({
  liveViews = false,
  onOpenPlan,
  onOpenPlanQueue,
  onOpenWorkspace,
  onOpenHostOverview,
}: {
  liveViews?: boolean;
  onOpenPlan?: (slugId: string) => void;
  onOpenPlanQueue?: (slugId: string) => void;
  onOpenWorkspace?: (targetHostId: string) => void;
  onOpenHostOverview?: () => void;
}) {
  const ctx = useGridV2Workspace();
  const {
    hostKey,
    hostId,
    hosts,
    workspace,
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

  const isMobile = useIsMobile();
  const { sidebarOpen } = useChromeState();
  const { setSidebarOpen, dismissSidebar } = useChromeDispatch();
  const { isDragging: sidebarResizing, sidebarResizeHandle } = useSidebarResize();

  const onToggleSidebar = useCallback(
    () => setSidebarOpen(!sidebarOpen),
    [setSidebarOpen, sidebarOpen],
  );

  const activeHostEntry = useMemo(
    () => hosts.find((h) => h.hostKey === hostKey) ?? hosts[0],
    [hosts, hostKey],
  );

  const topBarSlot = useMemo(
    () => ({
      connected: Boolean(activeHostEntry?.available ?? true),
      sessions: [],
      currentSession: null,
      currentWindow: null,
      sessionName: selectedPage?.title ?? "",
      windowName: focusedTab?.title ?? "",
      sidebarOpen,
      server: hostId ?? "",
      onNavigate: () => {},
      onToggleSidebar,
    }),
    [
      activeHostEntry?.available,
      focusedTab?.title,
      hostId,
      onToggleSidebar,
      selectedPage?.title,
      sidebarOpen,
    ],
  );
  useOptionalRegisterTopBarSlot(topBarSlot);

  const focusedAddress = focusedTab ? ctx.getTabAddress(focusedTab.id) : null;
  const otherHosts = hosts.filter(
    (h) => h.hostId && h.hostId !== hostId && h.hostKey !== hostKey,
  );
  const otherPages = pages.filter((p) => p.id !== selectedPage?.id);

  const handleDestinationSelected = useCallback(() => {
    if (isMobile) dismissSidebar();
  }, [dismissSidebar, isMobile]);

  const sidebarElement = (
    <GridV2Sidebar
      onOpenPlan={onOpenPlan}
      onOpenPlanQueue={onOpenPlanQueue}
      onOpenWorkspace={onOpenWorkspace}
      onOpenHostOverview={onOpenHostOverview}
      onDestinationSelected={handleDestinationSelected}
      className="h-full"
    />
  );

  return (
    <div
      data-testid="grid-v2-shell"
      data-host-id={hostId ?? ""}
      data-selected-page-id={selection.selected_page_id ?? ""}
      data-focused-tab-id={selection.focused_tab_id ?? ""}
      data-visible-tab-ids={selection.visible_tab_ids.join(",")}
      className="h-full w-full min-h-0 flex flex-col bg-bg-chrome text-text-primary font-mono"
    >
      <div className="flex-1 min-h-0">
        <Shell
          sidebarChildren={sidebarElement}
          sidebarResizing={sidebarResizing}
          sidebarResizeHandle={sidebarResizeHandle}
          statusBarChildren={!isMobile ? <GridV2Footer /> : null}
        >
          {/* Main stage & minimal adapter status header (full toolbar/confirm UX belongs to SHL-199) */}
          <main
            style={{ gridArea: "content" }}
            className={`flex h-full min-h-0 min-w-0 flex-col ${
              !isMobile
                ? "rounded-md rk-card-border bg-bg-primary overflow-hidden"
                : "bg-bg-primary overflow-hidden"
            }${sidebarResizing ? " pointer-events-none select-none" : ""}`}
          >
            <header
              data-testid="grid-v2-header"
              className="px-3 py-2 border-b border-border bg-bg-card flex items-center justify-between gap-3 shrink-0 text-xs"
            >
              <div className="flex items-center gap-2 min-w-0">
                <span className="font-semibold truncate">
                  {selectedPage?.title ?? activeHostEntry?.name ?? "No Page Selected"}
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

              <div className="flex items-center gap-1.5 shrink-0">
                <button
                  type="button"
                  data-testid="grid-v2-new-solo-page"
                  disabled={!activeHostEntry?.available}
                  onClick={() => {
                    void ctx.createSoloTab(
                      { kind: "terminal", title: "New Solo" },
                      { pageTitle: "New Solo", focus: true },
                    );
                  }}
                  className="rounded border border-border px-2 py-0.5 text-[11px] hover:bg-bg-hover disabled:opacity-40"
                >
                  + Page
                </button>
                {focusedTab && otherPages.length > 0 && (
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
                {focusedTab && otherHosts.length > 0 && (
                  <button
                    type="button"
                    data-testid="grid-v2-attempt-cross-host-move"
                    onClick={() => {
                      void ctx.moveTab(
                        focusedTab.id,
                        { mode: "new_page", page_title: focusedTab.title },
                        { targetHostId: otherHosts[0].hostId ?? otherHosts[0].hostKey },
                      );
                    }}
                    className="rounded border border-border px-2 py-0.5 text-[11px] text-amber-300 hover:bg-bg-hover"
                  >
                    Cross-Host Move
                  </button>
                )}
              </div>
            </header>

            {error && (
              <div
                role="alert"
                data-testid="grid-v2-error-banner"
                data-error-kind={error.kind}
                data-error-code={error.code ?? ""}
                className="px-3 py-2 border-b border-red-500/40 bg-red-500/10 text-red-200 text-xs flex items-center justify-between gap-2 shrink-0"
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
                className="px-3 py-2 border-b border-amber-500/40 bg-amber-500/10 text-amber-100 text-xs flex items-center justify-between gap-2 shrink-0"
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

            <div className="flex-1 min-h-0 flex flex-col">
              {activeHostEntry && !activeHostEntry.available ? (
                <div
                  data-testid="grid-v2-host-offline-stage"
                  className="flex-1 flex flex-col items-center justify-center gap-2 p-6 text-center text-xs text-text-secondary"
                >
                  <div className="text-sm font-semibold text-text-primary">
                    {activeHostEntry.name} · {formatHostStatusLabel(activeHostEntry)}
                  </div>
                  <div>
                    {activeHostEntry.connection.error ||
                      activeHostEntry.error?.message ||
                      "Host is currently unavailable. Actions stay scoped to this host."}
                  </div>
                </div>
              ) : loading && !workspace ? (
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
                  onUpdateSettingsSection={(tid, section) =>
                    void ctx.updateTab(tid, { section })
                  }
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
            </div>

            {isMobile && (
              <div className="shrink-0">
                <GridV2Footer compact />
              </div>
            )}
          </main>
        </Shell>
      </div>
    </div>
  );
}

function LiveRouterInnerShell({ liveViews }: { liveViews: boolean }) {
  const navigate = useNavigate();
  const { hostId } = useGridV2Workspace();

  return (
    <GridV2InnerShell
      liveViews={liveViews}
      onOpenPlan={(slugId) => void navigate({ to: "/plan/$id", params: { id: slugId } })}
      onOpenPlanQueue={(slugId) => void navigate({ to: "/plan/$id", params: { id: slugId } })}
      onOpenWorkspace={(targetHostId) =>
        void navigate({
          to: "/workspace/$workspace",
          params: { workspace: targetHostId || hostId || "" },
        })
      }
      onOpenHostOverview={() => void navigate({ to: "/" })}
    />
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
  const existingChrome = useOptionalChromeState();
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

  const content = (
    <GridV2WorkspaceProvider
      hosts={hosts}
      connection={activeConnection}
      onSelectHost={setSelectedHostId}
    >
      {effectiveLiveViews ? (
        <LiveRouterInnerShell liveViews={effectiveLiveViews} />
      ) : (
        <GridV2InnerShell liveViews={false} />
      )}
    </GridV2WorkspaceProvider>
  );

  if (!existingChrome) {
    return <ChromeProvider>{content}</ChromeProvider>;
  }
  return content;
}

export const DEFAULT_HARNESS_HOSTS: HostConnection[] = [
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
  {
    hostId: "host_3ab5cd7ef9gh",
    durableHostId: "host_3ab5cd7ef9gh",
    name: "gpu-02",
    origin: "https://gpu-02.example.org",
    wsOrigin: "wss://gpu-02.example.org",
    canonicalUrl: null,
    mode: "bundled",
    negotiatedApiVersion: null,
    health: null,
    status: "offline",
    error: "Host offline",
    errorCode: "host_offline",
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
