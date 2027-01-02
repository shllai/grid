/**
 * Grid Pages API v2 shell entry point.
 *
 * Composes `GridV2WorkspaceProvider`, `<Shell>`, `useSidebarResize()`,
 * `GridV2Sidebar`, `GridV2Stage` (adaptive Pane Tab Bar + shared Tab Toolbar),
 * `GridV2PageCompose` (single Page-level docked ComposeStrip),
 * `GridV2CloseConfirmDialog` (unified active-work Cancel/Terminate modal),
 * and `GridV2Footer`.
 */

import { useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import type { PaletteAction } from "@/components/command-palette";
import type { GridTerminalExportHandle } from "@/components/grid-terminal/grid-terminal";
import { Shell } from "@/components/shell/shell";
import { ToastProvider, useOptionalToast } from "@/components/toast";
import {
  ChromeProvider,
  useChromeDispatch,
  useChromeState,
  useOptionalChromeState,
} from "@/contexts/chrome-context";
import {
  ClientTabsProvider,
  useClientTabs,
  useOptionalClientTabs,
  useRegisterClientTabStageHost,
} from "@/contexts/client-tabs-context";
import {
  GridV2WorkspaceProvider,
  formatHostStatusLabel,
  useGridV2Workspace,
  type ResolveAndFocusReason,
} from "@/contexts/grid-v2-workspace-context";
import { useRegisterOptionalPaletteActions } from "@/contexts/palette-actions-context";
import { usePlanQueue } from "@/contexts/plan-context";
import { SettingsDialogContext } from "@/contexts/settings-dialog-context";
import { parseSettingsAddress } from "@/lib/settings-address";
import { useOptionalRegisterTopBarSlot } from "@/contexts/top-bar-slot-context";
import { useIsMobile } from "@/hooks/use-is-mobile";
import { useKeybindings } from "@/hooks/use-keybindings";
import { useSidebarResize } from "@/hooks/use-sidebar-resize";
import { matchGridChord } from "@/lib/grid-chords";
import {
  resolvePageDisplayTitle,
  resolveTabDisplayTitle,
} from "@/lib/grid-v2-display-name";
import {
  getAdjacentTabInPane,
  getAdjacentVisibleTabId,
} from "@/lib/grid-v2-layout";
import {
  copyGridV2TabId,
  copyGridV2TabLink,
  triggerGridV2TabExport,
} from "@/lib/grid-v2-tab-actions";
import { resolvePlanSlugFromProjectRef } from "@/lib/grid-v2-view-adapters";
import {
  useHostConnection,
  useLocalTransportStatus,
  type HostConnection,
} from "@/lib/host-connection";
import {
  onShellDeepLinkError,
  onShellDeepLinkPromptOpen,
  refreshShellTransport,
  type DeepLinkErrorPayload,
} from "@/lib/shell";
import { OpenLinkDialog } from "@/components/desktop-shell/open-link-dialog";
import {
  chordHintFor,
  findMatches,
  shouldSuppressChord,
} from "@/lib/keybindings";
import { isModalOpen } from "@/lib/overlay-presence";
import { buildPlanActiveControlsActions } from "@/lib/palette/plan";
import { TERMINAL_FIND_OPEN_EVENT } from "@/lib/terminal-find";
import {
  type NewTabSpec,
  type PlanTabViewport,
  type SplitDir,
  type TabKind,
  type TabMoveTarget,
} from "@/types/grid-v2";
import { GridV2ClientTabPane } from "./grid-v2-client-tab-pane";
import { GridV2CloseConfirmDialog } from "./grid-v2-close-confirm-dialog";
import { GridV2Footer } from "./grid-v2-footer";
import {
  GridV2OperatorHandoffDialog,
  type PendingOperatorTakeover,
} from "./grid-v2-operator-handoff-dialog";
import { GridV2PageCompose } from "./grid-v2-page-compose";
import {
  GridV2PlanPickerDialog,
  type GridV2PlanPickerChoice,
} from "./grid-v2-plan-picker-dialog";
import { PLAN_TAB_COMMAND_EVENT } from "./grid-v2-plan-tab-view";
import { GridV2Sidebar } from "./grid-v2-sidebar";
import { GridV2Stage } from "./grid-v2-stage";

/**
 * Activation seam metadata for Grid Pages API v2.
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
  /** Optional canonical Tab ID (`tab_<12>`) from `/tab_<12>` or `/workspace/.../$tab`. */
  initialTabId?: string;
  /** Optional canonical HTTPS Tab URL (`https://<fqdn>[:port]/tab_<12>`) to resolve across hosts. */
  initialTargetUrl?: string;
  /** Mount live `<GridTerminal>` and `<iframe>` views (defaults true when `hosts` is omitted). */
  liveViews?: boolean;
}

function buildPlanTabSpec(projectRef: string, title?: string): NewTabSpec {
  return {
    kind: "plan",
    title: title?.trim() || resolvePlanSlugFromProjectRef(projectRef) || "Plan",
    plan: { project_ref: projectRef, viewport: { mode: "dag" } },
  };
}

function defaultSpecForKind(kind: Exclude<TabKind, "plan" | "settings">): NewTabSpec {
  switch (kind) {
    case "terminal":
      return { kind: "terminal" };
    case "webview":
      return { kind: "webview", title: "Preview", webview: { url: "" } };
  }
}

function EnsureStandaloneProviders({ children }: { children: React.ReactNode }) {
  const hasChrome = useOptionalChromeState() !== null;
  const hasToast = useOptionalToast() !== null;
  const hasClientTabs = useOptionalClientTabs() !== null;

  let content = children;
  if (!hasClientTabs) {
    content = <ClientTabsProvider>{content}</ClientTabsProvider>;
  }
  if (!hasChrome) {
    content = <ChromeProvider>{content}</ChromeProvider>;
  }
  if (!hasToast) {
    content = <ToastProvider>{content}</ToastProvider>;
  }
  return <>{content}</>;
}

interface TabResolveErrorState {
  reason: ResolveAndFocusReason;
  message: string;
  tabId?: string;
  origin?: string;
}

function GridV2InnerShell({
  liveViews = false,
  hasExplicitHosts = false,
  initialTabId,
  initialTargetUrl,
  onOpenWorkspace,
  onSyncWorkspaceRoute,
  onOpenHostOverview,
}: {
  liveViews?: boolean;
  hasExplicitHosts?: boolean;
  initialTabId?: string;
  initialTargetUrl?: string;
  onOpenWorkspace?: (targetHostId: string) => void;
  onSyncWorkspaceRoute?: (targetHostId: string, targetTabId?: string | null) => void;
  onOpenHostOverview?: () => void;
}) {
  const ctx = useGridV2Workspace();
  const clientTabs = useClientTabs();
  const hostConn = useHostConnection();
  const {
    hostKey,
    hostId,
    hosts,
    workspace,
    loading,
    mutating,
    error,
    lastSyncNotice,
    selection,
    pages,
    selectedPage,
    focusedTab,
    reconciledTabs,
    maximizedTabId,
    pendingCloseConfirmation,
    resolveAndFocusTab,
    resolveAndFocusTabUrl,
  } = ctx;

  useRegisterClientTabStageHost();
  const settingsDialogCtx = useContext(SettingsDialogContext);
  const isMobile = useIsMobile();
  const toast = useOptionalToast();
  const planQueue = usePlanQueue();
  const { sidebarOpen } = useChromeState();
  const { setSidebarOpen, dismissSidebar } = useChromeDispatch();
  const { isDragging: sidebarResizing, sidebarResizeHandle } = useSidebarResize();
  const { bindings, host: keybindingHost } = useKeybindings();

  const [findOpenTabId, setFindOpenTabId] = useState<string | null>(null);
  const [pendingTakeover, setPendingTakeover] =
    useState<PendingOperatorTakeover | null>(null);
  const [planPickerTarget, setPlanPickerTarget] = useState<{
    open: boolean;
    anchorTabId: string | null;
  }>({ open: false, anchorTabId: null });
  const [deepLinkError, setDeepLinkError] = useState<DeepLinkErrorPayload | null>(null);
  const [openLinkDialogOpen, setOpenLinkDialogOpen] = useState(false);
  const [transportRetrying, setTransportRetrying] = useState(false);
  const localTransport = useLocalTransportStatus();
  const [tabResolveError, setTabResolveError] = useState<TabResolveErrorState | null>(null);
  const [resolvingTarget, setResolvingTarget] = useState<boolean>(
    Boolean(initialTabId || initialTargetUrl),
  );
  const exportHandlesRef = useRef<Map<string, GridTerminalExportHandle>>(new Map());

  useEffect(() => {
    return onShellDeepLinkError((payload) => {
      setDeepLinkError(payload);
      toast?.addToast(payload.message, "error");
    });
  }, [toast]);

  useEffect(() => {
    return onShellDeepLinkPromptOpen(() => {
      setOpenLinkDialogOpen(true);
    });
  }, []);

  const handleRetryLocalTransport = useCallback(async () => {
    if (transportRetrying) return;
    setTransportRetrying(true);
    try {
      await refreshShellTransport();
    } finally {
      setTransportRetrying(false);
    }
  }, [transportRetrying]);

  const handleOpenLinkFallback = useCallback(
    async (rawUrl: string): Promise<{ ok: true } | { ok: false; message: string }> => {
      const res = await resolveAndFocusTabUrl(rawUrl);
      if (res.ok) return { ok: true };
      return { ok: false, message: res.error.message };
    },
    [resolveAndFocusTabUrl],
  );

  const activeHostEntry = useMemo(
    () => hosts.find((h) => h.hostKey === hostKey) ?? hosts[0],
    [hosts, hostKey],
  );

  const { openClientTab, closeClientTabsWhere } = clientTabs;
  const activeClientTabIdRef = useRef<string | null>(clientTabs.activeClientTabId);
  activeClientTabIdRef.current = clientTabs.activeClientTabId;
  const settingsOpenRef = useRef<boolean>(Boolean(settingsDialogCtx?.isOpen));
  settingsOpenRef.current = Boolean(settingsDialogCtx?.isOpen);

  // Auto-open ephemeral Welcome client tab on zero-host mount (ref-guarded so
  // explicitly closing Welcome never forces a reopen loop, and auto-closing
  // it if a host subsequently connects after initial bootstrap).
  const autoOpenedZeroHostsRef = useRef(false);
  useEffect(() => {
    if (hosts.length === 0) {
      if (!autoOpenedZeroHostsRef.current) {
        autoOpenedZeroHostsRef.current = true;
        openClientTab({
          kind: "welcome",
          focus: !activeClientTabIdRef.current && !settingsOpenRef.current,
          meta: { autoBundled: true },
        });
      }
    } else {
      autoOpenedZeroHostsRef.current = false;
      closeClientTabsWhere((t) => t.id === "client:welcome" && t.meta?.autoBundled === true);
    }
  }, [hosts.length, openClientTab, closeClientTabsWhere]);

  // In bundled Electron mode (without explicit harness host overrides), open a
  // non-blocking client-local Welcome or Host Recovery tab while the active
  // host is offline/errored, replacing any earlier auto-opened bootstrap tab
  // (even one opened on another route) and closing all auto-opened tabs on reconnect.
  useEffect(() => {
    if (hasExplicitHosts || hostConn.mode !== "bundled") return;
    if (hostConn.status === "connected") {
      closeClientTabsWhere((t) => t.meta?.autoBundled === true);
      return;
    }
    const shouldFocusAuto =
      !settingsOpenRef.current &&
      (!activeClientTabIdRef.current ||
        activeClientTabIdRef.current === "client:welcome" ||
        activeClientTabIdRef.current.startsWith("client:host-recovery"));
    const isZeroHostOffline =
      hostConn.status === "offline" && !hostConn.hostId && !hostConn.origin;
    const opened = isZeroHostOffline
      ? openClientTab({
          kind: "welcome",
          focus: shouldFocusAuto,
          meta: { autoBundled: true },
        })
      : openClientTab({
          kind: "host-recovery",
          hostKey: hostConn.hostId ?? hostConn.origin ?? "bundled",
          hostId: hostConn.durableHostId ?? hostConn.hostId,
          hostName: hostConn.name ?? hostConn.hostId ?? "Host",
          focus: shouldFocusAuto,
          meta: { autoBundled: true },
        });
    closeClientTabsWhere((t) => t.meta?.autoBundled === true && t.id !== opened.id);
  }, [
    hasExplicitHosts,
    hostConn.mode,
    hostConn.status,
    hostConn.hostId,
    hostConn.durableHostId,
    hostConn.origin,
    hostConn.name,
    openClientTab,
    closeClientTabsWhere,
  ]);

  // Non-blocking Per-Host Recovery in multi-host mode: when the user selects an
  // unavailable host (`auth_required`, `id_conflict`, `cert_error`,
  // `version_incompatible`, `disconnected`, `offline`), open its ephemeral
  // recovery tab strictly inside the stage while keeping all other hosts in
  // GridV2Sidebar live and clickable.
  const autoOpenedRecoveryHostRef = useRef<string | null>(null);
  useEffect(() => {
    if (!hasExplicitHosts && hostConn.mode === "bundled") return;
    if (activeHostEntry && !activeHostEntry.available) {
      if (autoOpenedRecoveryHostRef.current !== activeHostEntry.hostKey) {
        autoOpenedRecoveryHostRef.current = activeHostEntry.hostKey;
        const opened = openClientTab({
          kind: "host-recovery",
          hostKey: activeHostEntry.hostKey,
          hostId: activeHostEntry.hostId,
          hostName: activeHostEntry.name,
          meta: { autoHostRecovery: true },
        });
        closeClientTabsWhere(
          (t) => t.meta?.autoHostRecovery === true && t.id !== opened.id,
        );
      }
      return;
    }
    if (autoOpenedRecoveryHostRef.current !== null) {
      autoOpenedRecoveryHostRef.current = null;
      closeClientTabsWhere((t) => t.meta?.autoHostRecovery === true);
    }
  }, [
    hasExplicitHosts,
    hostConn.mode,
    activeHostEntry,
    openClientTab,
    closeClientTabsWhere,
  ]);

  // State C Welcome / Get Started: when a connected host has 0 Pages, open the
  // ephemeral Welcome tab (closable anytime without reopen loop) and
  // automatically yield/close it as soon as the user opens a Tab / Page.
  const autoOpenedZeroPagesHostRef = useRef<string | null>(null);
  useEffect(() => {
    const isConnectedZeroPages = Boolean(
      activeHostEntry?.available &&
        workspace &&
        pages.length === 0 &&
        !loading &&
        !tabResolveError &&
        !resolvingTarget,
    );
    if (isConnectedZeroPages) {
      if (autoOpenedZeroPagesHostRef.current !== hostKey) {
        autoOpenedZeroPagesHostRef.current = hostKey;
        openClientTab({
          kind: "welcome",
          focus: !activeClientTabIdRef.current && !settingsOpenRef.current,
          meta: { autoZeroPages: true },
        });
      }
      return;
    }
    if (pages.length > 0) {
      autoOpenedZeroPagesHostRef.current = null;
      closeClientTabsWhere(
        (t) => t.id === "client:welcome" && t.meta?.autoZeroPages === true,
      );
    } else if (!activeHostEntry?.available) {
      autoOpenedZeroPagesHostRef.current = null;
    }
  }, [
    activeHostEntry?.available,
    workspace,
    pages.length,
    loading,
    tabResolveError,
    resolvingTarget,
    hostKey,
    openClientTab,
    closeClientTabsWhere,
  ]);

  // Resolve and focus initial `/tab_<12>` or canonical HTTPS URL without falling back on error.
  useEffect(() => {
    if (!initialTargetUrl && !initialTabId) {
      setTabResolveError(null);
      setResolvingTarget(false);
      return;
    }
    if (!hasExplicitHosts && hostConn.mode === "bundled" && hostConn.status !== "connected") {
      setTabResolveError(null);
      setResolvingTarget(false);
      return;
    }
    if (!initialTargetUrl && activeHostEntry && !activeHostEntry.available) {
      setResolvingTarget(activeHostEntry.status === "connecting");
      return;
    }
    // Keep an already-loaded Tab mounted across transient local-transport or
    // host-status transitions (such as a local gridd restart) so a restarting
    // proxy never replaces the active workspace with "Tab Link Not Found".
    if (
      !initialTargetUrl &&
      initialTabId &&
      workspace?.tabs[initialTabId] &&
      (focusedTab?.id === initialTabId ||
        localTransport?.phase === "unavailable" ||
        localTransport?.phase === "restarting")
    ) {
      setTabResolveError(null);
      setResolvingTarget(false);
      return;
    }

    let cancelled = false;
    setResolvingTarget(true);
    setTabResolveError(null);

    const run = initialTargetUrl
      ? resolveAndFocusTabUrl(initialTargetUrl)
      : resolveAndFocusTab(initialTabId!);

    void run.then((outcome) => {
      if (cancelled) return;
      setResolvingTarget(false);
      if (outcome.ok) {
        setTabResolveError(null);
      } else if (
        !initialTargetUrl &&
        initialTabId &&
        workspace?.tabs[initialTabId] &&
        outcome.error.kind === "request_error" &&
        outcome.error.status === undefined
      ) {
        // Transient transport failure while the Tab is already loaded in the
        // workspace; keep the workspace mounted instead of flashing "Tab Link Not Found".
        setTabResolveError(null);
      } else {
        setTabResolveError({
          reason: outcome.reason,
          message: outcome.error.message,
          tabId: outcome.error.tabId ?? initialTabId,
          origin: outcome.origin,
        });
      }
    });

    return () => {
      cancelled = true;
    };
    // Re-run only when the target URL/ID, active host availability, transport recovery, or target host changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    initialTabId,
    initialTargetUrl,
    hasExplicitHosts,
    hostConn.mode,
    hostConn.status,
    activeHostEntry?.available,
    activeHostEntry?.status,
    localTransport?.phase,
    initialTargetUrl ? null : hostKey,
  ]);

  const handleFindOpenChange = useCallback((tabId: string, open: boolean) => {
    setFindOpenTabId((prev) => {
      if (open) return tabId;
      return prev === tabId ? null : prev;
    });
  }, []);

  const handleRegisterExportHandle = useCallback(
    (tabId: string, handle: GridTerminalExportHandle | null) => {
      if (handle) exportHandlesRef.current.set(tabId, handle);
      else exportHandlesRef.current.delete(tabId);
    },
    [],
  );

  useEffect(() => {
    if (findOpenTabId && !workspace?.tabs[findOpenTabId]) {
      setFindOpenTabId(null);
    }
  }, [findOpenTabId, workspace?.tabs]);

  const onToggleSidebar = useCallback(
    () => setSidebarOpen(!sidebarOpen),
    [setSidebarOpen, sidebarOpen],
  );

  const selectedPageTitle = useMemo(
    () =>
      selectedPage && workspace
        ? resolvePageDisplayTitle(selectedPage, workspace, reconciledTabs)
        : "",
    [reconciledTabs, selectedPage, workspace],
  );

  const focusedTabTitle = useMemo(
    () =>
      focusedTab
        ? resolveTabDisplayTitle(focusedTab, reconciledTabs[focusedTab.id])
        : "",
    [focusedTab, reconciledTabs],
  );

  const topBarSlot = useMemo(
    () => ({
      connected: Boolean(activeHostEntry?.available ?? true),
      sessions: [],
      currentSession: null,
      currentWindow: null,
      sessionName: selectedPageTitle,
      windowName: focusedTabTitle,
      sidebarOpen,
      server: hostId ?? "",
      onNavigate: () => {},
      onToggleSidebar,
    }),
    [
      activeHostEntry?.available,
      focusedTabTitle,
      hostId,
      onToggleSidebar,
      selectedPageTitle,
      sidebarOpen,
    ],
  );
  useOptionalRegisterTopBarSlot(topBarSlot);

  const handleDestinationSelected = useCallback(() => {
    setTabResolveError(null);
    if (isMobile) dismissSidebar();
  }, [dismissSidebar, isMobile]);

  const openPlanSpec = useCallback(
    (spec: NewTabSpec, anchorTabId: string | null) => {
      if (clientTabs.activeClientTab?.kind === "welcome" && !clientTabs.splitBeside) {
        clientTabs.focusClientTab(null);
      }
      if (anchorTabId && workspace?.tabs[anchorTabId]) {
        void ctx.createTabInAnchorPane(anchorTabId, spec, { focus: true });
      } else if (selectedPage) {
        void ctx.createFocusedTab(selectedPage.id, spec, { focus: true });
      } else {
        void ctx.createSoloPage(spec, { select: true });
      }
    },
    [clientTabs, ctx, selectedPage, workspace?.tabs],
  );

  const handlePickPlanForTab = useCallback(
    (choice: GridV2PlanPickerChoice) => {
      const anchorTabId = planPickerTarget.anchorTabId;
      setPlanPickerTarget({ open: false, anchorTabId: null });
      openPlanSpec(buildPlanTabSpec(choice.projectRef, choice.title), anchorTabId);
    },
    [openPlanSpec, planPickerTarget.anchorTabId],
  );

  const handleOpenPlanTabBySlug = useCallback(
    (slugId: string) => {
      const binding = workspace?.plan_bindings.find(
        (b) => b.project_slug === slugId || b.plan_key === slugId,
      );
      const discovered = (planQueue?.plans ?? planQueue?.boundPlans ?? []).find(
        (p) => p.slug_id === slugId,
      );
      const projectRef =
        binding?.plan_key ??
        (discovered?.org_slug ? `${discovered.org_slug}:${slugId}` : slugId);
      const title =
        discovered?.name ||
        (slugId === "960a9fcf1722" ? "Grid Pages" : slugId);
      openPlanSpec(buildPlanTabSpec(projectRef, title), null);
    },
    [openPlanSpec, planQueue?.boundPlans, planQueue?.plans, workspace?.plan_bindings],
  );

  const handleOpenPlanQueueTabBySlug = useCallback(
    (slugId: string) => {
      handleOpenPlanTabBySlug(slugId);
      planQueue?.openQueue?.();
    },
    [handleOpenPlanTabBySlug, planQueue],
  );

  const handleOpenWelcomeTab = useCallback(() => {
    clientTabs.openClientTab({ kind: "welcome", meta: { autoBundled: false } });
  }, [clientTabs]);

  const handleOpenSettingsTab = useCallback(
    (section: string = "general") => {
      // Settings is always a single ephemeral client-local tab (Constitution IV)
      // — never persisted to `state.db` via `POST /api/grid/tabs`.
      if (settingsDialogCtx) {
        settingsDialogCtx.openSettings(parseSettingsAddress(section));
        return;
      }
      clientTabs.openClientTab({ kind: "settings", settingsSection: section });
    },
    [clientTabs, settingsDialogCtx],
  );

  const handleOpenClientHostOverviewTab = useCallback(
    (focusRestore = false) => {
      clientTabs.openClientTab({
        kind: "host-overview",
        hostKey: activeHostEntry?.hostKey,
        hostId: activeHostEntry?.hostId,
        hostName: activeHostEntry?.name,
        ...(focusRestore
          ? { meta: { focusSection: "restore", focusRestoreSeq: Date.now() } }
          : {}),
      });
    },
    [activeHostEntry?.hostId, activeHostEntry?.hostKey, activeHostEntry?.name, clientTabs],
  );

  const handleCreateTabInFocusedOrTopLeft = useCallback(
    (kind: TabKind = "terminal") => {
      if (kind === "settings") {
        handleOpenSettingsTab("general");
        return;
      }
      if (kind === "plan") {
        setPlanPickerTarget({ open: true, anchorTabId: null });
        return;
      }
      if (clientTabs.activeClientTab?.kind === "welcome" && !clientTabs.splitBeside) {
        clientTabs.focusClientTab(null);
      }
      const spec = defaultSpecForKind(kind);
      if (selectedPage) {
        void ctx.createFocusedTab(selectedPage.id, spec, { focus: true });
      } else {
        void ctx.createSoloPage(spec, { select: true });
      }
    },
    [clientTabs, ctx, handleOpenSettingsTab, selectedPage],
  );

  const handleCreateTabInPane = useCallback(
    (anchorTabId: string, kind: TabKind) => {
      if (kind === "settings") {
        handleOpenSettingsTab("general");
        return;
      }
      if (kind === "plan") {
        setPlanPickerTarget({ open: true, anchorTabId });
        return;
      }
      const spec = defaultSpecForKind(kind);
      if (workspace?.tabs[anchorTabId]) {
        void ctx.createTabInAnchorPane(anchorTabId, spec, { focus: true });
      } else {
        handleCreateTabInFocusedOrTopLeft(kind);
      }
    },
    [ctx, handleCreateTabInFocusedOrTopLeft, handleOpenSettingsTab, workspace?.tabs],
  );

  const handleExportTab = useCallback(
    (tabId: string, format: "txt" | "md") => {
      triggerGridV2TabExport(exportHandlesRef.current, tabId, format, toast);
    },
    [toast],
  );

  const handleSelectTab = useCallback(
    (tid: string) => {
      void ctx.selectTab(tid);
    },
    [ctx.selectTab],
  );

  const handleSplitTab = useCallback(
    (tid: string, dir: SplitDir) => {
      void ctx.splitTab(tid, dir, { kind: "terminal" });
    },
    [ctx.splitTab],
  );

  const handleCloseTab = useCallback(
    (tid: string) => {
      void ctx.closeTab(tid);
    },
    [ctx.closeTab],
  );

  const handleToggleMaximize = useCallback(
    (tid: string) => {
      ctx.toggleMaximizeTab(tid);
    },
    [ctx.toggleMaximizeTab],
  );

  const handleRenameTab = useCallback(
    (tid: string, title: string) => {
      void ctx.updateTab(tid, { title });
    },
    [ctx.updateTab],
  );

  const handleMoveTab = useCallback(
    (tid: string, target: TabMoveTarget) => {
      void ctx.moveTab(tid, target);
    },
    [ctx.moveTab],
  );

  const handleCommitSplitWeights = useCallback(
    (path: number[], weights: number[]) => {
      if (!selectedPage) return;
      void ctx.setSplitWeights(selectedPage.id, path, weights);
    },
    [ctx.setSplitWeights, selectedPage],
  );

  const handleRespawnTab = useCallback(
    (tid: string) => {
      void ctx.respawnTab(tid);
    },
    [ctx.respawnTab],
  );

  const handleUpdateWebviewUrl = useCallback(
    (tid: string, url: string) => {
      void ctx.updateTab(tid, { webview_url: url });
    },
    [ctx.updateTab],
  );

  const handleUpdateSettingsSection = useCallback(
    (tid: string, section: string) => {
      void ctx.updateTab(tid, { section });
    },
    [ctx.updateTab],
  );

  const handleUpdatePlanMode = useCallback(
    (tid: string, mode: "dag" | "list") => {
      void ctx.updateTab(tid, {
        viewport: { ...(workspace?.tabs[tid]?.plan?.viewport ?? {}), mode },
      });
    },
    [ctx.updateTab, workspace?.tabs],
  );

  const handleUpdatePlanViewport = useCallback(
    (tid: string, viewport: PlanTabViewport) => {
      void ctx.updateTab(tid, { viewport });
    },
    [ctx.updateTab],
  );

  const handleAssignHostOperator = useCallback(
    (tabId: string) => {
      if (!workspace) return;
      const targetTab = workspace.tabs[tabId];
      if (!targetTab || targetTab.kind !== "terminal") return;
      const currentOpId = workspace.host_operator_tab_id ?? "";
      if (currentOpId === tabId) return;
      if (currentOpId && workspace.tabs[currentOpId]) {
        setPendingTakeover({
          role: "host",
          fromTabId: currentOpId,
          fromTabTitle: resolveTabDisplayTitle(
            workspace.tabs[currentOpId],
            reconciledTabs[currentOpId],
          ),
          toTabId: tabId,
          toTabTitle: resolveTabDisplayTitle(targetTab, reconciledTabs[tabId]),
        });
        return;
      }
      void ctx.setHostOperator(tabId, {
        expectedOperatorTabId: currentOpId,
        deliverHandoff: false,
      });
    },
    [ctx, reconciledTabs, workspace],
  );

  const handleClearHostOperator = useCallback(() => {
    void ctx.setHostOperator("");
  }, [ctx]);

  const handleAssignPlanOperator = useCallback(
    (planKey: string, tabId: string) => {
      if (!workspace) return;
      const targetTab = workspace.tabs[tabId];
      if (!targetTab || targetTab.kind !== "terminal") return;
      const binding = workspace.plan_bindings.find((b) => b.plan_key === planKey);
      if (!binding) return;
      const currentOpId = binding.operator_tab_id ?? "";
      if (currentOpId === tabId) return;
      if (currentOpId && workspace.tabs[currentOpId]) {
        setPendingTakeover({
          role: "plan",
          planKey,
          fromTabId: currentOpId,
          fromTabTitle: resolveTabDisplayTitle(
            workspace.tabs[currentOpId],
            reconciledTabs[currentOpId],
          ),
          toTabId: tabId,
          toTabTitle: resolveTabDisplayTitle(targetTab, reconciledTabs[tabId]),
        });
        return;
      }
      void ctx.setPlanOperator(planKey, tabId, {
        expectedOperatorTabId: currentOpId,
        deliverHandoff: false,
      });
    },
    [ctx, reconciledTabs, workspace],
  );

  const handleClearPlanOperator = useCallback(
    (planKey: string) => {
      void ctx.setPlanOperator(planKey, "");
    },
    [ctx],
  );

  const handleConfirmTakeover = useCallback(
    async ({
      handoffNote,
      deliverHandoff,
    }: {
      handoffNote: string;
      deliverHandoff: boolean;
    }) => {
      if (!pendingTakeover) return;
      const current = pendingTakeover;
      setPendingTakeover(null);
      if (current.role === "host") {
        await ctx.setHostOperator(current.toTabId, {
          expectedOperatorTabId: current.fromTabId,
          handoffNote,
          deliverHandoff,
        });
        return;
      }
      await ctx.setPlanOperator(current.planKey, current.toTabId, {
        expectedOperatorTabId: current.fromTabId,
        handoffNote,
        deliverHandoff,
      });
    },
    [ctx, pendingTakeover],
  );

  // Capture-phase Grid keyboard shortcuts (Constitution V & docs/memory/grid/ui/shortcuts.md).
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return;
      const dialogOpen =
        isModalOpen() ||
        pendingCloseConfirmation !== null ||
        pendingTakeover !== null ||
        planPickerTarget.open;
      if (dialogOpen) return;

      const suppressPlainKey = shouldSuppressChord(e.target);

      const settingsMatch = findMatches(e, bindings, keybindingHost.platform).find(
        (b) => b.actionId === "settings-open",
      );
      if (settingsMatch && (settingsMatch.ignoreInputs || !suppressPlainKey)) {
        e.preventDefault();
        e.stopPropagation();
        handleOpenSettingsTab("general");
        return;
      }

      const findMatch = findMatches(e, bindings, keybindingHost.platform).find(
        (b) => b.actionId === "terminal-find",
      );
      if (findMatch && focusedTab?.kind === "terminal") {
        if (findMatch.ignoreInputs || !suppressPlainKey) {
          e.preventDefault();
          e.stopPropagation();
          setFindOpenTabId(focusedTab.id);
          document.dispatchEvent(new CustomEvent(TERMINAL_FIND_OPEN_EVENT));
          return;
        }
      }

      const action = matchGridChord(e, {
        maximized: Boolean(maximizedTabId),
        dialogOpen,
        suppressPlainKey,
        bindings,
        platform: keybindingHost.platform,
        shell: keybindingHost.shell,
      });
      if (!action) return;

      switch (action) {
        case "new-tab":
          e.preventDefault();
          e.stopPropagation();
          handleCreateTabInFocusedOrTopLeft("terminal");
          return;
        case "smart-close-surface":
        case "terminate-surface":
          if (clientTabs.activeClientTab && !clientTabs.splitBeside) {
            e.preventDefault();
            e.stopPropagation();
            clientTabs.closeClientTab(clientTabs.activeClientTab.id);
            return;
          }
          if (!focusedTab) return;
          e.preventDefault();
          e.stopPropagation();
          void ctx.closeTab(focusedTab.id);
          return;
        case "toggle-maximize":
          if (!focusedTab) return;
          e.preventDefault();
          e.stopPropagation();
          ctx.toggleMaximizeTab(focusedTab.id);
          return;
        case "restore-maximize":
          e.preventDefault();
          e.stopPropagation();
          ctx.setMaximizedTabId(null);
          return;
        case "focus-next-stack": {
          const next = getAdjacentVisibleTabId(
            selectedPage?.layout,
            selection.focused_tab_id,
            1,
          );
          if (!next) return;
          e.preventDefault();
          e.stopPropagation();
          void ctx.selectTab(next);
          return;
        }
        case "focus-prev-stack": {
          const prev = getAdjacentVisibleTabId(
            selectedPage?.layout,
            selection.focused_tab_id,
            -1,
          );
          if (!prev) return;
          e.preventDefault();
          e.stopPropagation();
          void ctx.selectTab(prev);
          return;
        }
        case "next-surface": {
          const next = getAdjacentTabInPane(
            selectedPage?.layout,
            selection.focused_tab_id,
            1,
          );
          if (!next) return;
          e.preventDefault();
          e.stopPropagation();
          void ctx.selectTab(next);
          return;
        }
        case "prev-surface": {
          const prev = getAdjacentTabInPane(
            selectedPage?.layout,
            selection.focused_tab_id,
            -1,
          );
          if (!prev) return;
          e.preventDefault();
          e.stopPropagation();
          void ctx.selectTab(prev);
          return;
        }
        case "next-tab":
        case "prev-tab": {
          if (pages.length === 0) return;
          const delta = action === "next-tab" ? 1 : -1;
          const curIdx = selectedPage
            ? pages.findIndex((p) => p.id === selectedPage.id)
            : -1;
          const nextIdx =
            curIdx < 0 ? 0 : (curIdx + delta + pages.length) % pages.length;
          const targetPage = pages[nextIdx];
          if (!targetPage || targetPage.id === selectedPage?.id) return;
          e.preventDefault();
          e.stopPropagation();
          void ctx.selectPage(targetPage.id);
          return;
        }
        case "toggle-sidebar":
          e.preventDefault();
          e.stopPropagation();
          setSidebarOpen(!sidebarOpen);
          return;
      }
    };

    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [
    bindings,
    clientTabs,
    ctx,
    focusedTab,
    handleCreateTabInFocusedOrTopLeft,
    handleOpenSettingsTab,
    keybindingHost.platform,
    keybindingHost.shell,
    maximizedTabId,
    pages,
    pendingCloseConfirmation,
    pendingTakeover,
    planPickerTarget.open,
    selectedPage,
    selection.focused_tab_id,
    setSidebarOpen,
    sidebarOpen,
  ]);

  // Listen for `TERMINAL_FIND_OPEN_EVENT` dispatched by external actions / palette.
  useEffect(() => {
    const onFindEvent = () => {
      if (focusedTab?.kind === "terminal") {
        setFindOpenTabId(focusedTab.id);
      }
    };
    document.addEventListener(TERMINAL_FIND_OPEN_EVENT, onFindEvent);
    return () => document.removeEventListener(TERMINAL_FIND_OPEN_EVENT, onFindEvent);
  }, [focusedTab]);

  const focusedAddress = focusedTab ? ctx.getTabAddress(focusedTab.id) : null;
  const hasVisibleHostPage = Boolean(
    workspace && selectedPage && activeHostEntry?.available !== false,
  );
  const clientTabOccludesHostTab = Boolean(
    clientTabs.activeClientTab && !clientTabs.splitBeside,
  );

  // Command Palette action registration (Constitution Principle V).
  const paletteActions = useMemo<PaletteAction[]>(() => {
    const actions: PaletteAction[] = [
      {
        id: "client-tab-open-welcome",
        label: "Open Welcome Tab",
        description: "Open ephemeral client-local Welcome tab",
        onSelect: handleOpenWelcomeTab,
      },
      {
        id: "grid-v2-open-settings-tab",
        label: "Open Settings Tab",
        description: "Open ephemeral client-local Settings tab",
        shortcut: chordHintFor("settings-open", bindings, keybindingHost.platform),
        onSelect: () => handleOpenSettingsTab("general"),
      },
      {
        id: "client-tab-open-host-overview",
        label: "Open Host Overview Tab",
        description: activeHostEntry
          ? `${activeHostEntry.name} · Host (client-local)`
          : "Open ephemeral client-local Host Overview tab",
        onSelect: () => handleOpenClientHostOverviewTab(false),
      },
    ];

    if (activeHostEntry?.available && activeHostEntry.lostTerminalCount > 0) {
      actions.push({
        id: "client-tab-restore-lost-terminals",
        label: `Restore Lost Terminals (${activeHostEntry.lostTerminalCount})`,
        description: `${activeHostEntry.name} · Host`,
        onSelect: () => handleOpenClientHostOverviewTab(true),
      });
    }

    if (clientTabs.activeClientTab) {
      const activeCt = clientTabs.activeClientTab;
      if (hasVisibleHostPage) {
        actions.push({
          id: "client-tab-toggle-split",
          label: clientTabs.splitBeside
            ? "Dock Client Tab in Active Pane"
            : "Split Client Tab Beside Active Pane",
          description: activeCt.title,
          onSelect: () => clientTabs.setSplitBeside(!clientTabs.splitBeside),
        });
      }
      actions.push({
        id: "client-tab-close-active",
        label: "Close Client Tab",
        description: activeCt.title,
        shortcut: chordHintFor("kill-window", bindings, keybindingHost.platform),
        onSelect: () => clientTabs.closeClientTab(activeCt.id),
      });
    }

    if (activeHostEntry?.available) {
      actions.push(
        {
          id: "grid-v2-new-tab",
          label: "New Tab",
          description: "in active Pane",
          shortcut: chordHintFor("create-window", bindings, keybindingHost.platform),
          onSelect: () => handleCreateTabInFocusedOrTopLeft("terminal"),
        },
        {
          id: "grid-v2-open-plan-tab",
          label: "Open Plan Tab",
          description: "open a first-class Plan DAG/List Tab",
          onSelect: () => setPlanPickerTarget({ open: true, anchorTabId: null }),
        },
      );
    }

    if (focusedTab && !clientTabOccludesHostTab) {
      if (focusedTab.kind === "terminal" && workspace) {
        const isHostOp = workspace.host_operator_tab_id === focusedTab.id;
        actions.push(
          isHostOp
            ? {
                id: "grid-v2-operator-clear-host",
                label: "Operator: Clear Host Operator Role",
                description: focusedTabTitle,
                onSelect: handleClearHostOperator,
              }
            : {
                id: "grid-v2-operator-assign-host",
                label: "Operator: Assign Focused Tab as Host Operator",
                description: workspace.host_operator_tab_id
                  ? `${focusedTabTitle} (takeover)`
                  : focusedTabTitle,
                onSelect: () => handleAssignHostOperator(focusedTab.id),
              },
        );
        for (const b of workspace.plan_bindings) {
          if (b.operator_tab_id === focusedTab.id) {
            actions.push({
              id: `grid-v2-operator-clear-plan-${b.plan_key}`,
              label: `Operator: Clear Plan Operator (${b.plan_key})`,
              description: focusedTabTitle,
              onSelect: () => handleClearPlanOperator(b.plan_key),
            });
          } else {
            actions.push({
              id: `grid-v2-operator-assign-plan-${b.plan_key}`,
              label: `Operator: Assign Focused Tab as Plan Operator (${b.plan_key})`,
              description: b.operator_tab_id
                ? `${focusedTabTitle} (takeover)`
                : focusedTabTitle,
              onSelect: () => handleAssignPlanOperator(b.plan_key, focusedTab.id),
            });
          }
        }
      }

      actions.push(
        {
          id: "grid-v2-split-right",
          label: "Split Right",
          description: focusedTabTitle,
          onSelect: () => {
            void ctx.splitTab(focusedTab.id, "h", {
              kind: "terminal",
            });
          },
        },
        {
          id: "grid-v2-split-below",
          label: "Split Below",
          description: focusedTabTitle,
          onSelect: () => {
            void ctx.splitTab(focusedTab.id, "v", {
              kind: "terminal",
            });
          },
        },
        {
          id: "grid-v2-toggle-maximize",
          label: maximizedTabId ? "Restore Panes" : "Maximize Pane",
          description: focusedTabTitle,
          shortcut: chordHintFor(
            "grid-toggle-maximize",
            bindings,
            keybindingHost.platform,
          ),
          onSelect: () => ctx.toggleMaximizeTab(focusedTab.id),
        },
        {
          id: "grid-v2-copy-tab-id",
          label: "Copy Tab ID",
          description: focusedTab.id,
          onSelect: () => copyGridV2TabId(focusedTab.id, toast),
        },
        {
          id: "grid-v2-copy-link",
          label: "Copy Link",
          description: focusedAddress?.canCopyLink
            ? focusedAddress.canonicalUrl
            : focusedAddress?.linkUnavailableReason,
          disabled: !focusedAddress?.canCopyLink,
          onSelect: () => copyGridV2TabLink(focusedAddress, toast),
        },
      );

      if (focusedTab.kind === "terminal") {
        actions.push(
          {
            id: "grid-v2-find-terminal",
            label: "Find in Terminal",
            description: focusedTabTitle,
            shortcut: chordHintFor(
              "terminal-find",
              bindings,
              keybindingHost.platform,
            ),
            onSelect: () => {
              setFindOpenTabId(focusedTab.id);
              document.dispatchEvent(new CustomEvent(TERMINAL_FIND_OPEN_EVENT));
            },
          },
          {
            id: "grid-v2-export-txt",
            label: "Export Terminal (.txt)",
            description: focusedTabTitle,
            onSelect: () => handleExportTab(focusedTab.id, "txt"),
          },
          {
            id: "grid-v2-export-md",
            label: "Export Terminal (.md)",
            description: focusedTabTitle,
            onSelect: () => handleExportTab(focusedTab.id, "md"),
          },
        );
      }

      if (focusedTab.kind === "plan") {
        actions.push(
          ...buildPlanActiveControlsActions({
            paused: Boolean(
              planQueue?.detail &&
                planQueue.detail.project.slug_id ===
                  resolvePlanSlugFromProjectRef(focusedTab.plan?.project_ref ?? "") &&
                planQueue.detail.project.paused,
            ),
            onTogglePause: () => {
              document.dispatchEvent(
                new CustomEvent(PLAN_TAB_COMMAND_EVENT, {
                  detail: { tabId: focusedTab.id, type: "toggle_pause" },
                }),
              );
            },
            onRetarget: () => {
              document.dispatchEvent(
                new CustomEvent(PLAN_TAB_COMMAND_EVENT, {
                  detail: { tabId: focusedTab.id, type: "retarget" },
                }),
              );
            },
            onEditAuthority: () => {
              document.dispatchEvent(
                new CustomEvent(PLAN_TAB_COMMAND_EVENT, {
                  detail: { tabId: focusedTab.id, type: "edit_authority" },
                }),
              );
            },
            onEditBaseBranch: () => {
              document.dispatchEvent(
                new CustomEvent(PLAN_TAB_COMMAND_EVENT, {
                  detail: { tabId: focusedTab.id, type: "edit_base_branch" },
                }),
              );
            },
          }),
        );
      }

      actions.push(
        {
          id: "grid-v2-focus-next-pane",
          label: "Focus Next Pane",
          shortcut: chordHintFor(
            "grid-focus-next-stack",
            bindings,
            keybindingHost.platform,
          ),
          onSelect: () => {
            const next = getAdjacentVisibleTabId(
              selectedPage?.layout,
              selection.focused_tab_id,
              1,
            );
            if (next) void ctx.selectTab(next);
          },
        },
        {
          id: "grid-v2-focus-prev-pane",
          label: "Focus Previous Pane",
          shortcut: chordHintFor(
            "grid-focus-prev-stack",
            bindings,
            keybindingHost.platform,
          ),
          onSelect: () => {
            const prev = getAdjacentVisibleTabId(
              selectedPage?.layout,
              selection.focused_tab_id,
              -1,
            );
            if (prev) void ctx.selectTab(prev);
          },
        },
        {
          id: "grid-v2-close-tab",
          label: "Close Tab",
          description: focusedTabTitle,
          shortcut: chordHintFor("kill-window", bindings, keybindingHost.platform),
          onSelect: () => {
            void ctx.closeTab(focusedTab.id);
          },
        },
      );
    }

    if (workspace?.host_operator_tab_id) {
      const hostOpId = workspace.host_operator_tab_id;
      const hostOpTab = workspace.tabs[hostOpId];
      actions.push({
        id: "grid-v2-operator-focus-host",
        label: "Operator: Focus Host Operator",
        description: hostOpTab
          ? resolveTabDisplayTitle(hostOpTab, reconciledTabs[hostOpId])
          : hostOpId,
        onSelect: () => void ctx.selectTab(hostOpId),
      });
    }

    actions.push({
      id: "grid-v2-open-link",
      label: "Open link in Grid",
      description: "Paste a canonical HTTPS Tab URL to open directly in Grid",
      onSelect: () => setOpenLinkDialogOpen(true),
    });

    return actions;
  }, [
    activeHostEntry,
    bindings,
    clientTabOccludesHostTab,
    clientTabs,
    ctx,
    focusedAddress,
    focusedTab,
    focusedTabTitle,
    handleAssignHostOperator,
    handleAssignPlanOperator,
    handleClearHostOperator,
    handleClearPlanOperator,
    handleCreateTabInFocusedOrTopLeft,
    handleExportTab,
    handleOpenClientHostOverviewTab,
    handleOpenSettingsTab,
    handleOpenWelcomeTab,
    hasVisibleHostPage,
    keybindingHost.platform,
    maximizedTabId,
    planQueue?.detail,
    reconciledTabs,
    selectedPage?.layout,
    selection.focused_tab_id,
    toast,
    workspace,
  ]);
  useRegisterOptionalPaletteActions(paletteActions);

  const sidebarElement = (
    <GridV2Sidebar
      onOpenPlan={handleOpenPlanTabBySlug}
      onOpenPlanQueue={handleOpenPlanQueueTabBySlug}
      onOpenWorkspace={onOpenWorkspace}
      onSyncWorkspaceRoute={onSyncWorkspaceRoute}
      onOpenHostOverview={onOpenHostOverview ?? (() => handleOpenClientHostOverviewTab(false))}
      onOpenWelcome={handleOpenWelcomeTab}
      onOpenSettings={() => handleOpenSettingsTab("general")}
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
      data-active-client-tab-id={clientTabs.activeClientTabId ?? ""}
      data-client-tab-split={String(clientTabs.splitBeside)}
      className="h-full w-full min-h-0 flex flex-col bg-bg-chrome text-text-primary font-mono"
    >
      <div className="flex-1 min-h-0">
        <Shell
          sidebarChildren={sidebarElement}
          sidebarResizing={sidebarResizing}
          sidebarResizeHandle={sidebarResizeHandle}
          statusBarChildren={!isMobile ? <GridV2Footer /> : null}
        >
          <main
            style={{ gridArea: "content" }}
            className={`flex h-full min-h-0 min-w-0 flex-col ${
              !isMobile
                ? "rounded-md rk-card-border bg-bg-primary overflow-hidden"
                : "bg-bg-primary overflow-hidden"
            }${sidebarResizing ? " pointer-events-none select-none" : ""}`}
          >
            {localTransport &&
              localTransport.phase !== "ready" &&
              localTransport.affectedHostCount > 0 && (
                <div
                  role="alert"
                  data-testid="grid-local-transport-banner"
                  data-transport-phase={localTransport.phase}
                  data-affected-hosts={String(localTransport.affectedHostCount)}
                  className="px-3 py-2 border-b border-amber-500/40 bg-amber-500/10 text-amber-200 text-xs flex items-center justify-between gap-2 shrink-0"
                >
                  <span>
                    {localTransport.phase === "restarting"
                      ? `Local Grid tailnet service is restarting — reconnecting ${localTransport.affectedHostCount} tailnet ${localTransport.affectedHostCount === 1 ? "host" : "hosts"} (remote work continues)…`
                      : localTransport.phase === "tailnet_disabled"
                        ? "Local Grid Tailscale is disabled — enable Tailscale on this computer to reach tailnet hosts."
                        : localTransport.phase === "tailnet_not_ready"
                          ? `Local Grid Tailscale is not ready (${localTransport.tailscaleState}) — finish sign-in or wait for connection.`
                          : `Local Grid tailnet service is unavailable — ${localTransport.affectedHostCount} tailnet ${localTransport.affectedHostCount === 1 ? "host" : "hosts"} paused while direct HTTPS and local workspaces stay available.`}
                  </span>
                  <button
                    type="button"
                    data-testid="grid-local-transport-retry"
                    disabled={transportRetrying}
                    onClick={() => void handleRetryLocalTransport()}
                    className="rounded border border-amber-400/50 px-2 py-0.5 text-[11px] hover:bg-amber-500/20 disabled:opacity-50"
                  >
                    {transportRetrying ? "Reconnecting…" : "Retry"}
                  </button>
                </div>
              )}

            {deepLinkError && (
              <div
                role="alert"
                data-testid="grid-v2-deeplink-error"
                data-error-reason={deepLinkError.reason}
                className="px-3 py-2 border-b border-red-500/40 bg-red-500/10 text-red-200 text-xs flex items-center justify-between gap-2 shrink-0"
              >
                <span>
                  [deep-link] {deepLinkError.message}
                  {deepLinkError.origin ? ` (${deepLinkError.origin})` : ""}
                </span>
                <button
                  type="button"
                  data-testid="grid-v2-dismiss-deeplink-error"
                  onClick={() => setDeepLinkError(null)}
                  className="rounded border border-red-400/50 px-2 py-0.5 text-[11px]"
                >
                  Dismiss
                </button>
              </div>
            )}

            {error && !tabResolveError && (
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

            <div className="flex-1 min-h-0 flex flex-col">
              {tabResolveError ? (
                <div
                  role="alert"
                  data-testid="grid-v2-tab-resolve-error"
                  data-error-reason={tabResolveError.reason}
                  className="flex-1 flex flex-col items-center justify-center gap-3 p-6 text-center text-xs text-text-secondary"
                >
                  <div className="text-sm font-semibold text-text-primary">
                    {tabResolveError.reason === "unregistered_origin"
                      ? "Unregistered Grid Host Origin"
                      : tabResolveError.reason === "retired_tab"
                        ? "Tab Retired"
                        : tabResolveError.reason === "offline_host"
                          ? "Host Offline"
                          : "Tab Link Not Found"}
                  </div>
                  <div className="max-w-md">{tabResolveError.message}</div>
                  {tabResolveError.tabId && (
                    <div className="text-[11px] text-text-muted">
                      Target: {tabResolveError.tabId}
                      {tabResolveError.origin ? ` · ${tabResolveError.origin}` : ""}
                    </div>
                  )}
                  <button
                    type="button"
                    data-testid="grid-v2-tab-resolve-dismiss"
                    onClick={() => {
                      setTabResolveError(null);
                      ctx.clearError();
                      onOpenWorkspace?.(hostId ?? "");
                    }}
                    className="rounded border border-border-default px-3 py-1 text-xs text-text-primary hover:bg-bg-secondary"
                  >
                    Return to Workspace
                  </button>
                </div>
              ) : hasVisibleHostPage && workspace && selectedPage ? (
                <GridV2Stage
                  page={selectedPage}
                  workspace={workspace}
                  reconciledTabs={reconciledTabs}
                  selection={selection}
                  maximizedTabId={maximizedTabId}
                  liveViews={liveViews}
                  findOpenTabId={findOpenTabId}
                  onFindOpenChange={handleFindOpenChange}
                  onRegisterExportHandle={handleRegisterExportHandle}
                  onExportTab={handleExportTab}
                  onSelectTab={handleSelectTab}
                  onSplitTab={handleSplitTab}
                  onCloseTab={handleCloseTab}
                  onToggleMaximize={handleToggleMaximize}
                  onRenameTab={handleRenameTab}
                  onMoveTab={handleMoveTab}
                  onCreateTabInPane={handleCreateTabInPane}
                  onOpenSettings={() => handleOpenSettingsTab("general")}
                  onCommitSplitWeights={handleCommitSplitWeights}
                  onRespawnTab={handleRespawnTab}
                  onUpdateWebviewUrl={handleUpdateWebviewUrl}
                  onUpdateSettingsSection={handleUpdateSettingsSection}
                  onUpdatePlanMode={handleUpdatePlanMode}
                  onUpdatePlanViewport={handleUpdatePlanViewport}
                  onAssignHostOperator={handleAssignHostOperator}
                  onClearHostOperator={handleClearHostOperator}
                  onAssignPlanOperator={handleAssignPlanOperator}
                  onClearPlanOperator={handleClearPlanOperator}
                  onOpenPlanPicker={() =>
                    setPlanPickerTarget({ open: true, anchorTabId: null })
                  }
                />
              ) : clientTabs.activeClientTab ? (
                <div
                  data-testid={
                    activeHostEntry &&
                    !activeHostEntry.available &&
                    clientTabs.activeClientTab.kind === "host-recovery"
                      ? "grid-v2-host-offline-stage"
                      : undefined
                  }
                  className="flex-1 min-h-0 min-w-0 p-2 flex flex-col"
                >
                  <GridV2ClientTabPane
                    canSplitBeside={false}
                    unresolvedTabId={initialTabId}
                    onOpenPlanPicker={() =>
                      setPlanPickerTarget({ open: true, anchorTabId: null })
                    }
                  />
                </div>
              ) : hosts.length === 0 ? (
                <div
                  data-testid="grid-v2-zero-hosts-empty"
                  className="flex-1 flex flex-col items-center justify-center gap-3 p-6 text-center text-xs text-text-secondary"
                >
                  <div className="text-sm font-semibold text-text-primary">
                    No hosts connected
                  </div>
                  <div className="max-w-md">
                    Connect a host from the sidebar or open Welcome / Settings to get started.
                  </div>
                  <div className="flex flex-wrap items-center justify-center gap-2">
                    <button
                      type="button"
                      data-testid="grid-v2-zero-hosts-open-welcome"
                      onClick={handleOpenWelcomeTab}
                      className="rounded border border-border px-3 py-1 text-xs text-text-primary hover:bg-bg-hover"
                    >
                      Open Welcome
                    </button>
                    <button
                      type="button"
                      data-testid="grid-v2-zero-hosts-open-settings"
                      onClick={() => handleOpenSettingsTab("general")}
                      className="rounded border border-border px-3 py-1 text-xs text-text-primary hover:bg-bg-hover"
                    >
                      Open Settings
                    </button>
                  </div>
                </div>
              ) : activeHostEntry && !activeHostEntry.available ? (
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
                  {initialTabId && (
                    <div className="text-[11px] text-text-muted">
                      Cannot resolve {initialTabId} while host is offline.
                    </div>
                  )}
                  <button
                    type="button"
                    data-testid="grid-v2-open-host-recovery"
                    onClick={() =>
                      clientTabs.openClientTab({
                        kind: "host-recovery",
                        hostKey: activeHostEntry.hostKey,
                        hostId: activeHostEntry.hostId,
                        hostName: activeHostEntry.name,
                      })
                    }
                    className="mt-1 rounded border border-border px-3 py-1 text-xs text-text-primary hover:bg-bg-hover"
                  >
                    Open Recovery
                  </button>
                </div>
              ) : (loading && !workspace) || resolvingTarget ? (
                <div
                  data-testid="grid-v2-loading"
                  className="flex-1 flex items-center justify-center text-xs text-text-muted"
                >
                  {resolvingTarget ? "Resolving canonical Tab link…" : "Loading Grid Pages workspace…"}
                </div>
              ) : (
                <div
                  data-testid="grid-v2-empty"
                  className="flex-1 flex flex-col items-center justify-center gap-3 p-6 text-center text-xs text-text-muted"
                >
                  <div>No Pages on this host. Click + in the sidebar to create one.</div>
                  <div className="flex flex-wrap items-center justify-center gap-2">
                    <button
                      type="button"
                      data-testid="grid-v2-empty-new-terminal"
                      onClick={() => handleCreateTabInFocusedOrTopLeft("terminal")}
                      className="rounded border border-border px-3 py-1 text-xs text-text-primary hover:bg-bg-hover"
                    >
                      New Terminal
                    </button>
                    <button
                      type="button"
                      data-testid="grid-v2-empty-open-welcome"
                      onClick={handleOpenWelcomeTab}
                      className="rounded border border-border px-3 py-1 text-xs text-text-primary hover:bg-bg-hover"
                    >
                      Open Welcome
                    </button>
                  </div>
                </div>
              )}
            </div>

            {hasVisibleHostPage && !tabResolveError && !clientTabOccludesHostTab && (
              <GridV2PageCompose />
            )}

            {isMobile && (
              <div className="shrink-0">
                <GridV2Footer compact />
              </div>
            )}
          </main>
        </Shell>
      </div>

      <GridV2CloseConfirmDialog
        confirmation={pendingCloseConfirmation}
        mutating={mutating}
        onCancel={ctx.cancelPendingClose}
        onConfirm={() => void ctx.confirmPendingClose()}
      />

      <GridV2OperatorHandoffDialog
        takeover={pendingTakeover}
        mutating={mutating}
        onCancel={() => setPendingTakeover(null)}
        onConfirm={(opts) => void handleConfirmTakeover(opts)}
      />

      <GridV2PlanPickerDialog
        open={planPickerTarget.open}
        workspace={workspace}
        onClose={() => setPlanPickerTarget({ open: false, anchorTabId: null })}
        onSelectPlan={handlePickPlanForTab}
      />

      <OpenLinkDialog
        open={openLinkDialogOpen}
        onClose={() => setOpenLinkDialogOpen(false)}
        onOpenFallback={handleOpenLinkFallback}
      />
    </div>
  );
}

function LiveRouterInnerShell({
  liveViews,
  hasExplicitHosts,
  initialTabId,
  initialTargetUrl,
}: {
  liveViews: boolean;
  hasExplicitHosts?: boolean;
  initialTabId?: string;
  initialTargetUrl?: string;
}) {
  const navigate = useNavigate();
  const { hostId } = useGridV2Workspace();

  const handleSyncWorkspaceRoute = useCallback(
    (targetHostId: string, targetTabId?: string | null) => {
      const target = targetHostId || hostId || "";
      if (!target) return;
      if (targetTabId) {
        void navigate({
          to: "/workspace/$workspace/$tab",
          params: { workspace: target, tab: targetTabId },
        });
      } else {
        void navigate({
          to: "/workspace/$workspace",
          params: { workspace: target },
        });
      }
    },
    [hostId, navigate],
  );

  return (
    <GridV2InnerShell
      liveViews={liveViews}
      hasExplicitHosts={hasExplicitHosts}
      initialTabId={initialTabId}
      initialTargetUrl={initialTargetUrl}
      onOpenWorkspace={(targetHostId) =>
        void navigate({
          to: "/workspace/$workspace",
          params: { workspace: targetHostId || hostId || "" },
        })
      }
      onSyncWorkspaceRoute={handleSyncWorkspaceRoute}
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
  initialTabId,
  initialTargetUrl,
  liveViews,
}: GridV2ShellEntryProps) {
  const [selectedHostId, setSelectedHostId] = useState<string | null>(
    () => initialHostId ?? hosts?.[0]?.hostId ?? hosts?.[0]?.origin ?? null,
  );

  useEffect(() => {
    if (initialHostId) {
      setSelectedHostId(initialHostId);
    }
  }, [initialHostId]);

  const activeConnection = useMemo<HostConnection | undefined>(() => {
    if (hosts && hosts.length > 0) {
      return (
        hosts.find((h) => (h.hostId ?? h.origin) === selectedHostId) ?? hosts[0]
      );
    }
    return connection;
  }, [hosts, selectedHostId, connection]);

  const hasExplicitHosts = hosts !== undefined;
  const effectiveLiveViews = liveViews ?? !hasExplicitHosts;

  return (
    <EnsureStandaloneProviders>
      <GridV2WorkspaceProvider
        hosts={hosts}
        connection={activeConnection}
        onSelectHost={hosts && hosts.length > 0 ? setSelectedHostId : undefined}
      >
        {effectiveLiveViews ? (
          <LiveRouterInnerShell
            liveViews={effectiveLiveViews}
            hasExplicitHosts={hasExplicitHosts}
            initialTabId={initialTabId}
            initialTargetUrl={initialTargetUrl}
          />
        ) : (
          <GridV2InnerShell
            liveViews={false}
            hasExplicitHosts={hasExplicitHosts}
            initialTabId={initialTabId}
            initialTargetUrl={initialTargetUrl}
          />
        )}
      </GridV2WorkspaceProvider>
    </EnsureStandaloneProviders>
  );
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
  const [hostsMode] = useState<string | null>(() =>
    typeof window !== "undefined"
      ? new URLSearchParams(window.location.search).get("hosts")
      : null,
  );
  const harnessHosts = useMemo(
    () =>
      hostsMode === "0"
        ? []
        : hostsMode === "offline"
          ? [DEFAULT_HARNESS_HOSTS[2]]
          : DEFAULT_HARNESS_HOSTS,
    [hostsMode],
  );
  return <GridV2ShellEntry hosts={harnessHosts} />;
}
