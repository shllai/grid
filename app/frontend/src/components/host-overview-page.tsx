import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import {
  DAEMON_SERVER,
  getHopRepos,
  scanHopRepos,
  type HopRepo,
  type HopReposResponse,
} from "@/api/client";
import {
  createGridV2Page,
  createGridV2TopLeftTab,
  fetchGridV2Workspace,
  reorderGridV2Pages,
} from "@/api/grid-v2-client";
import { CreateWorkspaceDialog } from "@/components/create-workspace-dialog";
import type { PaletteAction } from "@/components/command-palette";
import { controlClass } from "@/components/control";
import { OpenLinkDialog } from "@/components/desktop-shell/open-link-dialog";
import { GridV2ClientTabPane } from "@/components/grid/v2/grid-v2-client-tab-pane";
import { GridV2Sidebar } from "@/components/grid/v2/grid-v2-sidebar";
import { HostMetrics } from "@/components/host-metrics";
import { SectionHeading } from "@/components/section-heading";
import { Shell } from "@/components/shell/shell";
import { StatusBar } from "@/components/status-bar";
import { SystemCard } from "@/components/system-card";
import { useToast } from "@/components/toast";
import { useChromeDispatch, useChromeState } from "@/contexts/chrome-context";
import {
  useOptionalClientTabs,
  useRegisterClientTabStageHost,
} from "@/contexts/client-tabs-context";
import { useInstanceName } from "@/contexts/instance-name-context";
import { useRegisterOptionalPaletteActions } from "@/contexts/palette-actions-context";
import { usePlanQueue } from "@/contexts/plan-context";
import { useHostMetrics, useHostServices, useSessionContext } from "@/contexts/session-context";
import { useRegisterTopBarSlot } from "@/contexts/top-bar-slot-context";
import { useCloneHopWorkspace, useCreateWorkspace } from "@/hooks/use-create-workspace";
import { useIsMobile } from "@/hooks/use-is-mobile";
import { usePlanList } from "@/hooks/use-plan";
import { useSidebarResize } from "@/hooks/use-sidebar-resize";
import { abbreviateHomePath } from "@/lib/format";
import {
  resolvePageDisplayTitle,
  resolveTabDisplayTitle,
} from "@/lib/grid-v2-display-name";
import { useHostConnection } from "@/lib/host-connection";
import { shortHostLabel } from "@/lib/host-label";
import { onShellDeepLinkPromptOpen } from "@/lib/shell";
import { displayVersion } from "@/lib/palette/version";
import {
  getOpenWorkspacesForRepo,
  nextWorkspaceNameForRepo,
  openWorkspacesByPath,
} from "@/lib/workspace-launcher";
import type { ProjectSession } from "@/types";
import {
  allTabIds,
  type PageV2,
  type ReconciledWorkspaceV2,
} from "@/types/grid-v2";

function isWellKnownPort(port: number): boolean {
  return port < 1024;
}

const GRID_PAGE_DRAG_MIME = "application/x-grid-page-reorder";
const noop = () => {};

export function HostOverviewPage() {
  const {
    servers: daemonServers,
    isConnectedByServer,
    attachServer,
    daemonVersion,
  } = useSessionContext();
  const { sidebarOpen } = useChromeState();
  const { setSidebarOpen, dismissSidebar } = useChromeDispatch();
  const hostConn = useHostConnection();
  const clientTabs = useOptionalClientTabs();
  const bundledNotConnected =
    hostConn.mode === "bundled" && hostConn.status !== "connected";
  const createWorkspace = useCreateWorkspace();
  const cloneHopWorkspace = useCloneHopWorkspace();

  useEffect(() => {
    attachServer(DAEMON_SERVER);
  }, [attachServer]);

  const daemonConnected = isConnectedByServer.get(DAEMON_SERVER) ?? true;
  const hostConnected =
    !bundledNotConnected && (daemonServers.length === 0 || daemonConnected);

  const [hostData, setHostData] = useState<ReconciledWorkspaceV2 | null>(null);
  const [hostLoaded, setHostLoaded] = useState(false);
  const [mutating, setMutating] = useState(false);

  const loadHost = useCallback(async () => {
    if (bundledNotConnected) {
      setHostData(null);
      setHostLoaded(true);
      return;
    }
    try {
      const next = await fetchGridV2Workspace();
      setHostData(next);
    } catch {
      // Keep previous snapshot or empty state when daemon is unreachable.
    } finally {
      setHostLoaded(true);
    }
  }, [bundledNotConnected]);

  useEffect(() => {
    void loadHost();
  }, [loadHost, hostConn.origin, hostConn.hostId, hostConn.durableHostId, hostConn.status]);

  const openClientTab = clientTabs?.openClientTab;
  const closeClientTabsWhere = clientTabs?.closeClientTabsWhere;
  useEffect(() => {
    if (!openClientTab || !closeClientTabsWhere || hostConn.mode !== "bundled") return;
    if (hostConn.status === "connected") {
      closeClientTabsWhere((t) => t.meta?.autoBundled === true);
      return;
    }
    const isZeroHostOffline =
      hostConn.status === "offline" && !hostConn.hostId && !hostConn.origin;
    const opened = isZeroHostOffline
      ? openClientTab({ kind: "welcome", meta: { autoBundled: true } })
      : openClientTab({
          kind: "host-recovery",
          hostKey: hostConn.hostId ?? hostConn.origin ?? "bundled",
          hostId: hostConn.durableHostId ?? hostConn.hostId,
          hostName: hostConn.name ?? hostConn.hostId ?? "Host",
          meta: { autoBundled: true },
        });
    closeClientTabsWhere((t) => t.meta?.autoBundled === true && t.id !== opened.id);
  }, [
    openClientTab,
    closeClientTabsWhere,
    hostConn.mode,
    hostConn.status,
    hostConn.hostId,
    hostConn.durableHostId,
    hostConn.origin,
    hostConn.name,
  ]);

  const [showCreateDialog, setShowCreateDialog] = useState(false);
  const [openLinkOpen, setOpenLinkOpen] = useState(false);
  useEffect(() => {
    return onShellDeepLinkPromptOpen(() => {
      setOpenLinkOpen(true);
    });
  }, []);
  const [hopData, setHopData] = useState<HopReposResponse>({ status: "missing", repos: [] });
  const [hopScanOpen, setHopScanOpen] = useState(false);
  const [hopScanDir, setHopScanDir] = useState("~/code");
  const [hopScanning, setHopScanning] = useState(false);
  const [hopScanPreview, setHopScanPreview] = useState<string | null>(null);
  const [hopFilter, setHopFilter] = useState("");
  useEffect(() => {
    if (bundledNotConnected) return;
    let cancelled = false;
    void getHopRepos()
      .then((res) => {
        if (!cancelled) setHopData(res);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [bundledNotConnected]);

  const gridPages: PageV2[] = useMemo(() => {
    const ws = hostData?.workspace;
    if (!ws) return [];
    return ws.page_order
      .map((id) => ws.pages[id])
      .filter((p): p is PageV2 => Boolean(p));
  }, [hostData]);

  const quickPicks = useMemo(() => {
    const seen = new Set<string>();
    const roots: string[] = [];
    const defaultCwd = hostData?.workspace?.default_cwd;
    if (defaultCwd && !seen.has(defaultCwd)) {
      seen.add(defaultCwd);
      roots.push(defaultCwd);
    }
    for (const repo of hopData.repos) {
      if (repo.cloned && repo.path && !seen.has(repo.path)) {
        seen.add(repo.path);
        roots.push(repo.path);
      }
    }
    return roots;
  }, [hostData?.workspace?.default_cwd, hopData.repos]);

  const navigate = useNavigate();
  const { addToast } = useToast();
  useRegisterClientTabStageHost();

  const hostMetrics = useHostMetrics();
  const isMobile = useIsMobile();
  const { instanceName } = useInstanceName();
  const hostServices = useHostServices();

  const onToggleSidebar = useCallback(
    () => setSidebarOpen(!sidebarOpen),
    [setSidebarOpen, sidebarOpen],
  );
  const topBarSlot = useMemo(
    () => ({
      connected: hostConnected,
      sessions: [],
      currentSession: null,
      currentWindow: null,
      sessionName: "",
      windowName: "",
      sidebarOpen,
      server: "",
      onNavigate: noop,
      onToggleSidebar,
    }),
    [sidebarOpen, onToggleSidebar, hostConnected],
  );
  useRegisterTopBarSlot(topBarSlot);

  const orderedServices = useMemo(() => {
    const regular = hostServices.filter((s) => !isWellKnownPort(s.port));
    const wellKnown = hostServices.filter((s) => isWellKnownPort(s.port));
    const byPort = (a: (typeof hostServices)[number], b: (typeof hostServices)[number]) =>
      a.port - b.port;
    return regular.sort(byPort).concat(wellKnown.sort(byPort));
  }, [hostServices]);

  const planQueue = usePlanQueue();
  const standalonePlans = usePlanList(planQueue === null && !bundledNotConnected, {
    includeUnbound: true,
  });
  const plans = (planQueue ? (planQueue.plans ?? planQueue.boundPlans) : standalonePlans.plans) ?? [];
  const boundPlanCount = plans.filter((p) => p.workspaces.length > 0).length;
  const unboundPlanCount = plans.length - boundPlanCount;
  const openingRef = useRef(false);

  const pageNames = useMemo(() => {
    const ws = hostData?.workspace;
    return gridPages.map((p) =>
      ws ? resolvePageDisplayTitle(p, ws, hostData?.tabs) : p.title || p.id,
    );
  }, [gridPages, hostData?.tabs, hostData?.workspace]);
  const hopOpenMap = useMemo(() => {
    const rec: Record<string, ProjectSession[] | undefined> = {};
    const ws = hostData?.workspace;
    if (ws) {
      for (const tab of Object.values(ws.tabs)) {
        const cwd = hostData?.tabs?.[tab.id]?.terminal?.cwd ?? tab.terminal?.spawn?.cwd;
        if (cwd) {
          rec[tab.id] = [
            {
              name: resolveTabDisplayTitle(tab, hostData?.tabs?.[tab.id]),
              sessionPath: cwd,
              windows: [],
            },
          ];
        }
      }
    }
    return openWorkspacesByPath(rec, Object.keys(rec));
  }, [hostData?.tabs, hostData?.workspace]);

  const filteredHopRepos = useMemo(() => {
    const q = hopFilter.trim().toLowerCase();
    if (!q) return hopData.repos;
    return hopData.repos.filter(
      (r) =>
        r.name.toLowerCase().includes(q) ||
        r.group.toLowerCase().includes(q) ||
        r.path.toLowerCase().includes(q),
    );
  }, [hopData.repos, hopFilter]);

  const dragSourceIdRef = useRef<string | null>(null);
  const [draggingId, setDraggingId] = useState<string | null>(null);

  const handleReorderDrop = useCallback(
    async (targetId: string) => {
      const sourceId = dragSourceIdRef.current;
      dragSourceIdRef.current = null;
      setDraggingId(null);
      if (!sourceId || sourceId === targetId || !hostData?.workspace) return;
      const currentOrder = gridPages.map((p) => p.id);
      const fromIdx = currentOrder.indexOf(sourceId);
      const toIdx = currentOrder.indexOf(targetId);
      if (fromIdx < 0 || toIdx < 0 || fromIdx === toIdx) return;
      const nextOrder = [...currentOrder];
      const [moved] = nextOrder.splice(fromIdx, 1);
      nextOrder.splice(toIdx, 0, moved);
      try {
        await reorderGridV2Pages({
          expected_rev: hostData.workspace.rev,
          page_order: nextOrder,
        });
        void loadHost();
      } catch (err) {
        addToast(err instanceof Error ? err.message : "Failed to reorder Pages", "error");
      }
    },
    [gridPages, hostData, loadHost, addToast],
  );

  const handleCreate = useCallback(
    (name: string, cwd: string | undefined) => {
      createWorkspace(name, cwd);
      setShowCreateDialog(false);
    },
    [createWorkspace],
  );

  const handleHopLaunch = useCallback(
    (repo: HopRepo) => {
      const targetName = nextWorkspaceNameForRepo(repo, pageNames);
      if (!repo.cloned) {
        cloneHopWorkspace({ server: targetName, name: repo.name });
        return;
      }
      createWorkspace(targetName, repo.path);
    },
    [pageNames, cloneHopWorkspace, createWorkspace],
  );

  const handleHopScan = useCallback(
    (dryRun = false) => {
      if (hopScanning) return;
      const dir = hopScanDir.trim() || "~/code";
      setHopScanning(true);
      if (!dryRun) setHopScanPreview(null);
      void scanHopRepos(dir, dryRun ? { dryRun: true } : undefined)
        .then((res) => {
          setHopScanning(false);
          if (dryRun) {
            setHopScanPreview(res.output || "(no changes)");
            return;
          }
          setHopScanPreview(null);
          setHopScanOpen(false);
          setHopData({ status: res.status, configPath: res.configPath, repos: res.repos });
          addToast(
            res.repos.length > 0
              ? `Registered ${res.repos.length} repos with hop`
              : "hop scan complete — no repositories found",
          );
        })
        .catch((err: unknown) => {
          setHopScanning(false);
          addToast(err instanceof Error ? err.message : "Failed to run hop scan");
        });
    },
    [hopScanning, hopScanDir, addToast],
  );

  const handleOpenServiceInTab = useCallback(
    async (port: number) => {
      if (openingRef.current) return;
      openingRef.current = true;
      try {
        const current = hostData ?? (await fetchGridV2Workspace());
        const ws = current.workspace;
        if (!ws) throw new Error("Host workspace is unavailable");
        const firstPageId = ws.selected_page_id || ws.page_order[0];
        const tabSpec = {
          kind: "webview" as const,
          title: `port-${port}`,
          webview: { url: `/proxy/${port}/` },
        };
        const resp = firstPageId
          ? await createGridV2TopLeftTab(ws.rev, firstPageId, tabSpec)
          : await createGridV2Page({
              expected_rev: ws.rev,
              title: "Services",
              tab: tabSpec,
            });
        void loadHost();
        void navigate({
          to: "/workspace/$workspace/$tab",
          params: { workspace: resp.workspace.host_id, tab: resp.tab.id },
        });
      } catch (err) {
        addToast(err instanceof Error ? err.message : "Failed to open service in tab", "error");
      } finally {
        openingRef.current = false;
      }
    },
    [hostData, loadHost, navigate, addToast],
  );

  const handleSelectPage = useCallback(
    (pageId: string, focusedTabId?: string | null) => {
      const hostId = hostData?.workspace?.host_id || pageId;
      if (focusedTabId) {
        void navigate({
          to: "/workspace/$workspace/$tab",
          params: { workspace: hostId, tab: focusedTabId },
        });
      } else {
        void navigate({
          to: "/workspace/$workspace",
          params: { workspace: hostId },
        });
      }
      if (isMobile) dismissSidebar();
    },
    [hostData?.workspace?.host_id, navigate, isMobile, dismissSidebar],
  );

  const handleSidebarCreatePage = useCallback(async () => {
    if (mutating) return;
    setMutating(true);
    try {
      const current = hostData ?? (await fetchGridV2Workspace());
      const rev = current.workspace?.rev ?? 1;
      const created = await createGridV2Page({
        expected_rev: rev,
        tab: { kind: "terminal", terminal: {} },
      });
      await loadHost();
      void navigate({
        to: "/workspace/$workspace/$tab",
        params: { workspace: created.workspace.host_id, tab: created.tab.id },
      });
      if (isMobile) dismissSidebar();
    } catch (err) {
      addToast(err instanceof Error ? err.message : "Failed to create Page", "error");
    } finally {
      setMutating(false);
    }
  }, [mutating, hostData, loadHost, navigate, isMobile, dismissSidebar, addToast]);

  const { isDragging: sidebarResizing, sidebarResizeHandle } = useSidebarResize();

  const hostOverviewPaletteActions = useMemo<PaletteAction[]>(() => {
    if (!clientTabs) return [];
    const actions: PaletteAction[] = [
      {
        id: "client-tab-open-welcome",
        label: "Open Welcome Tab",
        description: "Open ephemeral client-local Welcome tab",
        onSelect: () =>
          clientTabs.openClientTab({ kind: "welcome", meta: { autoBundled: false } }),
      },
      {
        id: "grid-v2-open-settings-tab",
        label: "Open Settings Tab",
        description: "Open ephemeral client-local Settings tab",
        onSelect: () =>
          clientTabs.openClientTab({ kind: "settings", settingsSection: "general" }),
      },
      {
        id: "client-tab-open-host-overview",
        label: "Open Host Overview Tab",
        description: "Open ephemeral client-local Host Overview tab",
        onSelect: () =>
          clientTabs.openClientTab({
            kind: "host-overview",
            hostKey: hostData?.workspace?.host_id ?? hostConn.hostId ?? undefined,
            hostId: hostData?.workspace?.host_id ?? hostConn.hostId ?? null,
            hostName: hostData?.workspace?.name ?? hostConn.name ?? undefined,
          }),
      },
    ];
    if (clientTabs.activeClientTab) {
      const ct = clientTabs.activeClientTab;
      actions.push({
        id: "client-tab-close-active",
        label: "Close Client Tab",
        description: ct.title,
        onSelect: () => clientTabs.closeClientTab(ct.id),
      });
    }
    return actions;
  }, [
    clientTabs,
    hostConn.hostId,
    hostConn.name,
    hostData?.workspace?.host_id,
    hostData?.workspace?.name,
  ]);
  useRegisterOptionalPaletteActions(hostOverviewPaletteActions);

  const sidebarElement = (
    <GridV2Sidebar
      workspaceData={hostData}
      mutating={mutating}
      onSelectPage={handleSelectPage}
      onCreatePage={() => void handleSidebarCreatePage()}
      onOpenPlan={(slugId) => void navigate({ to: "/plan/$id", params: { id: slugId } })}
      onOpenPlanQueue={(slugId) => {
        void navigate({ to: "/plan/$id", params: { id: slugId } });
        planQueue?.openQueue?.();
      }}
      onOpenWorkspace={(hostId) =>
        void navigate({ to: "/workspace/$workspace", params: { workspace: hostId } })
      }
      onOpenWelcome={
        clientTabs
          ? () => clientTabs.openClientTab({ kind: "welcome", meta: { autoBundled: false } })
          : undefined
      }
    />
  );

  const engineReachable = Boolean(hostData?.engine?.reachable);
  const showingClientTab = Boolean(clientTabs?.activeClientTab);

  return (
    <div className="h-full bg-bg-chrome text-text-primary">
      <Shell
        sidebarChildren={sidebarElement}
        sidebarResizing={sidebarResizing}
        sidebarResizeHandle={sidebarResizeHandle}
        statusBarChildren={
          !isMobile ? (
            <StatusBar
              window={null}
              server={null}
              isConnected={hostConnected}
              showSidebarRail={sidebarOpen}
            />
          ) : null
        }
      >
        <div
          style={{ gridArea: "content" }}
          className={`flex flex-col h-full min-h-0 min-w-0 ${
            !isMobile
              ? "rounded-md rk-card-border bg-bg-primary overflow-hidden"
              : "bg-bg-chrome"
          }${sidebarResizing ? " pointer-events-none select-none" : ""}`}
        >
          {showingClientTab ? (
            <div className="flex-1 min-h-0 min-w-0 p-2 flex flex-col">
              <GridV2ClientTabPane canSplitBeside={false} />
            </div>
          ) : (
            <div className="flex-1 min-h-0 overflow-y-auto pt-6 px-4 sm:px-6 pb-6">
            <SectionHeading label="Host Overview" className="mb-4" />

            {/* 1. PAGES (Grid Pages v2) */}
            <section aria-label="Pages" className="mb-6">
              <SectionHeading label="Pages" className="mb-2" />
              <div className="text-xs text-text-secondary font-mono mb-2">
                {!hostLoaded
                  ? "loading…"
                  : `${gridPages.length} page${gridPages.length !== 1 ? "s" : ""}`}
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                {gridPages.map((pg) => {
                  const canDrag = gridPages.length >= 2;
                  const isDragSource = draggingId === pg.id;
                  const tabIds = allTabIds(pg.layout);
                  const pgDisplayTitle = hostData?.workspace
                    ? resolvePageDisplayTitle(pg, hostData.workspace, hostData?.tabs)
                    : pg.title || pg.id;
                  return (
                    <button
                      key={pg.id}
                      type="button"
                      data-testid={`grid-page-card-${pg.id}`}
                      data-page-title={pgDisplayTitle}
                      draggable={canDrag}
                      onDragStart={(e) => {
                        if (!canDrag) {
                          e.preventDefault();
                          return;
                        }
                        dragSourceIdRef.current = pg.id;
                        setDraggingId(pg.id);
                        e.dataTransfer.effectAllowed = "move";
                        e.dataTransfer.setData(GRID_PAGE_DRAG_MIME, pg.id);
                      }}
                      onDragOver={(e) => {
                        if (!dragSourceIdRef.current) return;
                        e.preventDefault();
                        e.dataTransfer.dropEffect = "move";
                      }}
                      onDrop={(e) => {
                        e.preventDefault();
                        void handleReorderDrop(pg.id);
                      }}
                      onDragEnd={() => {
                        dragSourceIdRef.current = null;
                        setDraggingId(null);
                      }}
                      onClick={() => handleSelectPage(pg.id, pg.focused_tab_id)}
                      className={`relative bg-bg-card border border-border rounded p-4 text-left hover:border-text-secondary transition-colors min-h-[60px] overflow-hidden${
                        isDragSource ? " opacity-50" : ""
                      }`}
                    >
                      <div className="text-text-primary font-medium text-sm truncate pr-6">
                        {pgDisplayTitle}
                      </div>
                      <div className="text-text-secondary text-xs mt-1 font-mono flex items-center gap-1.5">
                        <span
                          aria-hidden="true"
                          className={`inline-block w-1.5 h-1.5 rounded-full ${
                            engineReachable ? "bg-accent-green" : "bg-text-muted/40"
                          }`}
                        />
                        <span>
                          {tabIds.length} tab{tabIds.length !== 1 ? "s" : ""}
                        </span>
                      </div>
                    </button>
                  );
                })}

                <button
                  type="button"
                  onClick={() => setShowCreateDialog(true)}
                  className="border border-dashed border-border rounded p-4 text-sm text-text-secondary hover:text-text-primary hover:border-text-secondary transition-colors min-h-[60px] flex items-center justify-center"
                >
                  + New Page
                </button>
              </div>
            </section>

            {/* 2. PLANS zone */}
            {plans.length > 0 && (
              <section aria-label="Plans" data-testid="host-plans-section" className="mb-6">
                <SectionHeading label="Plans" className="mb-2" />
                <div className="mb-2 font-mono text-xs text-text-secondary">
                  {unboundPlanCount === 0
                    ? `${boundPlanCount} bound plan${boundPlanCount !== 1 ? "s" : ""}`
                    : `${plans.length} plan${plans.length !== 1 ? "s" : ""} (${boundPlanCount} bound, ${unboundPlanCount} unbound)`}
                </div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
                  {plans.map((plan) => {
                    const isBound = plan.workspaces.length > 0;
                    return (
                      <button
                        key={plan.slug_id}
                        type="button"
                        data-testid={`host-plan-tile-${plan.slug_id}`}
                        onClick={() =>
                          void navigate({ to: "/plan/$id", params: { id: plan.slug_id } })
                        }
                        className="flex min-h-[60px] flex-col justify-between gap-2 rounded border border-border bg-bg-card p-3.5 text-left transition-colors hover:border-accent-green"
                      >
                        <div className="flex items-center justify-between gap-2">
                          <strong className="truncate font-mono text-sm text-text-primary">
                            {isBound ? "◈" : "◇"} {plan.name ?? plan.slug_id}
                          </strong>
                          <div className="flex shrink-0 flex-wrap gap-1">
                            {isBound ? (
                              plan.workspaces.map((ws) => (
                                <span
                                  key={ws}
                                  className="rounded-full border border-accent-green/50 bg-accent-green/10 px-1.5 py-0.5 font-mono text-[10px] text-accent-green"
                                >
                                  {ws}
                                </span>
                              ))
                            ) : (
                              <span
                                data-testid={`host-plan-unbound-${plan.slug_id}`}
                                className="rounded border border-dashed border-border px-1.5 py-0.5 font-mono text-[10px] text-text-secondary"
                              >
                                Unbound
                              </span>
                            )}
                          </div>
                        </div>
                        {plan.error ? (
                          <div className="font-mono text-[11px] text-signal-red">{plan.error}</div>
                        ) : plan.counts ? (
                          <div className="flex flex-wrap gap-1 font-mono text-[10px]">
                            {plan.counts.needs_you > 0 && (
                              <span className="rounded-full border border-signal-yellow/55 bg-signal-yellow/10 px-1.5 py-0.5 text-signal-yellow">
                                Needs You: {plan.counts.needs_you}
                              </span>
                            )}
                            <span className="rounded-full border border-cyan-400/55 bg-cyan-400/10 px-1.5 py-0.5 text-cyan-400">
                              Running: {plan.counts.running}
                            </span>
                            <span className="rounded-full border border-accent-green/55 bg-accent-green/10 px-1.5 py-0.5 text-accent-green">
                              In Review: {plan.counts.in_review}
                            </span>
                            <span className="rounded-full border border-marker-ink/55 bg-marker-ink/10 px-1.5 py-0.5 text-marker-ink">
                              Waiting Cap: {plan.counts.waiting_capacity}
                            </span>
                            <span className="rounded-full border border-border bg-bg-inset px-1.5 py-0.5 text-text-secondary">
                              Blocked: {plan.counts.blocked}
                            </span>
                            <span className="rounded-full border border-indigo-400/55 bg-indigo-400/10 px-1.5 py-0.5 text-indigo-400">
                              Done: {plan.counts.done}
                            </span>
                            {plan.hitl_quiescent && (
                              <span className="rounded-full border border-signal-yellow/60 px-1.5 py-0.5 text-signal-yellow">
                                HITL Quiescent
                              </span>
                            )}
                            {plan.plan_complete && (
                              <span className="rounded-full border border-accent-green/60 px-1.5 py-0.5 text-accent-green">
                                Plan Complete
                              </span>
                            )}
                          </div>
                        ) : (
                          <div className="font-mono text-[11px] text-text-secondary">
                            No Linear API key configured
                          </div>
                        )}
                      </button>
                    );
                  })}
                </div>
              </section>
            )}

            {/* 3. REPOS (HOP) zone */}
            {hopData.status === "unconfigured" && (
              <section aria-label="Repos (hop)" data-testid="host-hop-section" className="mb-6 max-w-xl">
                <SectionHeading label="Repos (hop)" className="mb-2" />
                <div className="rounded border border-dashed border-accent-green/60 bg-accent-green/10 p-4">
                  <div className="text-sm font-medium text-text-primary">
                    Scan repos with hop
                  </div>
                  <p className="mt-1 text-xs text-text-secondary">
                    <code>~/.config/hop/hop.yaml</code> isn&apos;t set up yet. Scan your code
                    folder once to launch any repo as a Page in 1 click.
                  </p>
                  <div className="mt-3 flex flex-wrap items-center gap-2">
                    <input
                      type="text"
                      value={hopScanDir}
                      onChange={(e) => setHopScanDir(e.target.value)}
                      aria-label="Hop scan directory"
                      className="min-w-[180px] flex-1 rounded border border-border bg-bg-primary px-2.5 py-1.5 font-mono text-xs text-text-primary outline-none focus:border-accent-green"
                    />
                    <button
                      type="button"
                      disabled={hopScanning}
                      onClick={() => handleHopScan(false)}
                      className={controlClass({ variant: "wide" })}
                    >
                      {hopScanning ? "Scanning…" : "Scan with hop"}
                    </button>
                  </div>
                </div>
              </section>
            )}

            {hopData.status === "ready" && (
              <section aria-label="Repos (hop)" data-testid="host-hop-section" className="mb-6">
                <SectionHeading label="Repos (hop)" className="mb-2" />
                <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2 text-xs font-mono text-text-secondary">
                    <span>
                      {hopData.repos.length} repo{hopData.repos.length !== 1 ? "s" : ""}
                    </span>
                    <button
                      type="button"
                      data-testid="host-hop-scan-toggle"
                      onClick={() => setHopScanOpen((v) => !v)}
                      className={`rounded border px-2 py-0.5 text-[11px] transition-colors ${
                        hopScanOpen
                          ? "border-accent-green bg-accent-green/15 text-accent-green"
                          : "border-border bg-bg-card text-text-secondary hover:border-accent-green hover:text-text-primary"
                      }`}
                    >
                      ↻ Scan
                    </button>
                  </div>
                  {hopData.repos.length > 6 && (
                    <input
                      type="text"
                      value={hopFilter}
                      onChange={(e) => setHopFilter(e.target.value)}
                      aria-label="Filter hop repos"
                      placeholder="Filter repos…"
                      className="rounded border border-border bg-bg-card px-2 py-1 font-mono text-xs text-text-primary outline-none focus:border-accent-green"
                    />
                  )}
                </div>
                {hopScanOpen && (
                  <div
                    data-testid="host-hop-scan-bar"
                    className="mb-3 flex flex-col gap-2 rounded border border-border bg-bg-card p-3 font-mono text-xs"
                  >
                    <div className="flex flex-wrap items-center gap-2">
                      <input
                        type="text"
                        value={hopScanDir}
                        onChange={(e) => setHopScanDir(e.target.value)}
                        aria-label="Hop scan directory"
                        className="min-w-[180px] flex-1 rounded border border-border bg-bg-primary px-2.5 py-1 text-xs text-text-primary outline-none focus:border-accent-green"
                      />
                      <button
                        type="button"
                        disabled={hopScanning}
                        onClick={() => handleHopScan(true)}
                        className="rounded border border-border bg-bg-inset px-2 py-1 text-[11px] text-text-primary hover:border-accent-green disabled:opacity-60"
                      >
                        Preview (-p)
                      </button>
                      <button
                        type="button"
                        disabled={hopScanning}
                        onClick={() => handleHopScan(false)}
                        className={controlClass({ variant: "wide" })}
                      >
                        {hopScanning ? "Scanning…" : "Scan & Register"}
                      </button>
                    </div>
                    {hopScanPreview !== null && (
                      <div className="flex flex-col gap-1.5 rounded border border-border bg-bg-inset p-2">
                        <pre className="max-h-24 overflow-y-auto whitespace-pre-wrap text-[10px] text-text-secondary">
                          {hopScanPreview}
                        </pre>
                        <div className="flex justify-end gap-2">
                          <button
                            type="button"
                            onClick={() => setHopScanPreview(null)}
                            className="rounded border border-border px-2 py-0.5 text-[10px] text-text-secondary hover:text-text-primary"
                          >
                            Discard
                          </button>
                          <button
                            type="button"
                            disabled={hopScanning}
                            onClick={() => handleHopScan(false)}
                            className="rounded border border-accent-green bg-accent-green/20 px-2 py-0.5 text-[10px] font-semibold text-accent-green hover:bg-accent-green/30"
                          >
                            Apply now
                          </button>
                        </div>
                      </div>
                    )}
                  </div>
                )}
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
                  {filteredHopRepos.map((repo) => {
                    const openList = getOpenWorkspacesForRepo(repo, hopOpenMap);
                    return (
                      <div
                        key={`${repo.group}:${repo.name}:${repo.path}`}
                        className="flex flex-col justify-between gap-2 rounded border border-border bg-bg-card p-3"
                      >
                        <div className="min-w-0">
                          <div className="flex items-center justify-between gap-2">
                            <span className="truncate font-mono text-sm font-medium text-text-primary">
                              {repo.name}
                            </span>
                            <span className="shrink-0 rounded border border-border bg-bg-inset px-1.5 py-0.5 font-mono text-[10px] text-text-secondary">
                              {repo.group}
                            </span>
                          </div>
                          <div className="mt-1 truncate font-mono text-[11px] text-text-secondary">
                            {abbreviateHomePath(repo.path)}
                          </div>
                        </div>
                        <div className="flex items-center justify-between gap-2">
                          {openList.length > 0 ? (
                            <span className="rounded border border-accent-green/40 bg-accent-green/10 px-1.5 py-0.5 font-mono text-[10px] text-accent-green">
                              {openList.length} open
                            </span>
                          ) : !repo.cloned ? (
                            <span className="rounded border border-amber-500/40 bg-amber-500/10 px-1.5 py-0.5 font-mono text-[10px] text-amber-400">
                              not cloned
                            </span>
                          ) : (
                            <span />
                          )}
                          <button
                            type="button"
                            onClick={() => handleHopLaunch(repo)}
                            className="rounded border border-border bg-bg-inset px-2 py-1 font-mono text-xs text-text-secondary hover:border-accent-green hover:text-text-primary"
                          >
                            {repo.cloned ? "+ New" : "Clone & new"}
                          </button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </section>
            )}

            {/* 4. HOST HEALTH zone */}
            <section aria-label="Host health" className="mb-6 max-w-md">
              <SectionHeading label="Host Health" className="mb-2" />
              <SystemCard hostData={hostData} />
              {hostMetrics && (
                <div className="text-xs text-text-secondary font-mono truncate mb-2">
                  {instanceName ?? shortHostLabel(hostMetrics.hostname)}
                </div>
              )}
              {hostMetrics ? (
                <HostMetrics metrics={hostMetrics} />
              ) : (
                <div className="text-xs text-text-secondary">
                  No metrics — waiting for the host&apos;s first report
                </div>
              )}
            </section>

            {/* 5. SERVICES zone */}
            <section aria-label="Services" className="mb-6 max-w-md">
              <SectionHeading label="Services" className="mb-2" />
              {orderedServices.length === 0 ? (
                <div className="text-xs text-text-secondary">
                  No services — listening TCP ports appear here automatically
                </div>
              ) : (
                <div className="flex flex-col gap-1.5">
                  {orderedServices.map((svc) => (
                    <div
                      key={svc.port}
                      className="flex items-center justify-between gap-3 bg-bg-card border border-border rounded px-3 py-2"
                    >
                      <div className="min-w-0">
                        <span
                          className={`font-mono text-sm ${
                            isWellKnownPort(svc.port)
                              ? "text-text-secondary"
                              : "text-text-primary"
                          }`}
                        >
                          :{svc.port}
                        </span>
                        {svc.process && (
                          <span className="text-text-secondary text-xs ml-2 truncate">
                            {svc.process}
                          </span>
                        )}
                      </div>
                      <button
                        type="button"
                        onClick={() => void handleOpenServiceInTab(svc.port)}
                        className="shrink-0 text-xs px-2 py-1 border border-border rounded text-text-secondary hover:text-text-primary hover:border-text-secondary transition-colors"
                      >
                        Open in tab
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </section>

            {daemonVersion && (
              <div className="mt-2 text-xs text-text-secondary font-mono">
                Grid {displayVersion(daemonVersion)}
              </div>
            )}
            </div>
          )}
        </div>
      </Shell>

      {showCreateDialog && (
        <CreateWorkspaceDialog
          existingNames={pageNames}
          quickPicks={quickPicks}
          onSubmit={handleCreate}
          onClose={() => setShowCreateDialog(false)}
        />
      )}

      <OpenLinkDialog
        open={openLinkOpen}
        onClose={() => setOpenLinkOpen(false)}
      />
    </div>
  );
}
