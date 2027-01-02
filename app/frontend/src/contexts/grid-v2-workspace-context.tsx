/**
 * Host-scoped React state provider for Grid Pages API v2.
 *
 * Clean-break singleton-Workspace-per-host state (`Host/Workspace -> Page ->
 * internal Pane -> Tab`):
 * - Maintains independent per-host state slices keyed by host scope so
 *   switching hosts preserves each host's selected Page, focused Tab, visible
 *   Tabs, and pending confirmations without cross-host leakage or stale
 *   in-flight overwrites.
 * - Prefetches `ReconciledWorkspaceV2` for all registered hosts (`hosts` prop
 *   or Electron `ShellHostsContext`) and tracks RTT latency, local loopback
 *   status, and explicit unavailable host diagnostics without ever redirecting
 *   actions to another host.
 * - Serializes mutations per host so rapid actions never self-conflict on CAS
 *   `expected_rev`.
 * - Exposes only public IDs (`host_<12>`, `pg_<12>`, `tab_<12>`); internal
 *   `pane_<ULID>` IDs never cross the context API boundary.
 */

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  GridV2ClientError,
  closeGridV2Page,
  closeGridV2Tab,
  createGridV2AnchorPaneTab,
  createGridV2FocusedTab,
  createGridV2Page,
  createGridV2SoloTab,
  createGridV2TopLeftTab,
  fetchGridV2Workspace,
  moveGridV2Tab,
  reorderGridV2Pages,
  resolveGridV2Target,
  respawnGridV2Tab,
  respawnGridV2TabsBatch,
  selectGridV2Workspace,
  setGridV2HostOperator,
  setGridV2SplitWeights,
  splitGridV2Tab,
  updateGridV2Page,
  updateGridV2Tab,
  updateGridV2Workspace,
} from "@/api/grid-v2-client";
import { PlanBindingsApiError, setPlanOperatorV2 } from "@/api/plan-bindings-v2";
import { useOptionalShellHosts } from "@/components/desktop-shell/shell-hosts-context";
import { useOptionalToast } from "@/components/toast";
import { useTailscale } from "@/contexts/session-context";
import {
  resolvePageDisplayTitle,
  resolveTabDisplayTitle,
} from "@/lib/grid-v2-display-name";
import { reconnectGridTerminalMuxForHost } from "@/lib/gmux/grid-mux";
import {
  canCreateShellHostPage,
  canPrefetchShellHostWorkspace,
  createShellHostPage,
  onShellTransportReconnect,
  prefetchShellHostWorkspace,
} from "@/lib/shell";
import {
  applyOptimisticSelectTabV2,
  applyOptimisticSplitWeightsV2,
  collectPageTabIds,
} from "@/lib/grid-v2-layout";
import {
  gridV2TabAddressView,
  type GridV2TabAddressView,
} from "@/lib/grid-v2-view-adapters";
import {
  hostKeyForConnection,
  toWsOrigin,
  useHostConnection,
  type HostConnection,
  type HostConnectionStatus,
} from "@/lib/host-connection";
import { isShell, switchShellHostEntry } from "@/lib/shell";
import { reportShellGridV2State, reportShellGridV2TabAddress } from "@/lib/shell-grid-v2";
import { markWindowRead } from "@/lib/tab-unread";
import {
  countLostTerminals,
  deriveWorkspaceSelection,
  findPaneByTab,
  isValidTabId,
  parseCanonicalTabUrl,
  validateHttpsFqdnOrigin,
  type DaemonHealthV2,
  type GridV2ErrorCode,
  type MoveTabRespV2,
  type NewTabSpec,
  type PageV2,
  type PlanBindingMutationRespV2,
  type ReconciledTabV2,
  type ReconciledWorkspaceV2,
  type RespawnTabsBatchRespV2,
  type SetHostOperatorRespV2,
  type ResolvedTabV2,
  type SplitDir,
  type SplitSide,
  type TabBindingCleanupResult,
  type TabMoveTarget,
  type TabV2,
  type UpdateTabReqV2,
  type UpdateWorkspaceReqV2,
  type WorkspaceDocV2,
  type WorkspaceSelection,
} from "@/types/grid-v2";

export type GridV2ErrorKind =
  | "rev_conflict"
  | "incompatible_version"
  | "store_corrupt"
  | "host_boundary"
  | "retired_tab"
  | "engine_unavailable"
  | "idempotency_conflict"
  | "request_error";

export interface GridV2StateError {
  kind: GridV2ErrorKind;
  code?: GridV2ErrorCode | "unknown_error";
  status?: number;
  message: string;
  path?: string;
  currentRev?: number;
  tabId?: string;
  hostId?: string;
  targetHostId?: string;
  retired?: boolean;
}

export type PendingCloseConfirmation =
  | {
      kind: "tab";
      tabId: string;
      title: string;
      hostId: string;
      hostName: string;
      cwd?: string;
      command?: string;
      isOperator: boolean;
      isHostOperator?: boolean;
      operatorPlanKeys: string[];
      reason: string;
    }
  | {
      kind: "page";
      pageId: string;
      title: string;
      hostId: string;
      hostName: string;
      activeTabIds: string[];
      activeTabs: Array<{
        tabId: string;
        title: string;
        cwd?: string;
        command?: string;
        isOperator: boolean;
        isHostOperator?: boolean;
        operatorPlanKeys?: string[];
      }>;
      reason: string;
    };

export interface TabOperatorRoles {
  isHostOperator: boolean;
  operatorPlanKeys: string[];
  isOperator: boolean;
}

export function deriveTabOperatorRoles(
  doc: WorkspaceDocV2 | null | undefined,
  tabId: string,
): TabOperatorRoles {
  if (!doc || !tabId) {
    return { isHostOperator: false, operatorPlanKeys: [], isOperator: false };
  }
  const isHostOperator = doc.host_operator_tab_id === tabId;
  const operatorPlanKeys = doc.plan_bindings
    .filter((b) => b.operator_tab_id === tabId)
    .map((b) => b.plan_key);
  const isOperator = isHostOperator || operatorPlanKeys.length > 0;
  return { isHostOperator, operatorPlanKeys, isOperator };
}

export interface GridV2LiveSnapshot {
  hostKey: string;
  hostId: string | null;
  connection: HostConnection;
  workspace: WorkspaceDocV2 | null;
  selection: WorkspaceSelection;
  reconciledTabs: Record<string, ReconciledTabV2>;
}

export type SafeCloseTabOutcome =
  | {
      status: "closed";
      closedTabId: string;
      closedPageId?: string;
      bindingCleanup: TabBindingCleanupResult;
    }
  | {
      status: "confirmation_required";
      confirmation: Extract<PendingCloseConfirmation, { kind: "tab" }>;
    }
  | {
      status: "error";
      error: GridV2StateError;
    };

export type SafeClosePageOutcome =
  | {
      status: "closed";
      closedPageId: string;
      closedTabIds: string[];
      bindingCleanup: TabBindingCleanupResult;
    }
  | {
      status: "confirmation_required";
      confirmation: Extract<PendingCloseConfirmation, { kind: "page" }>;
    }
  | {
      status: "error";
      error: GridV2StateError;
    };

export type MoveTabOutcome =
  | { ok: true; response: MoveTabRespV2 }
  | { ok: false; error: GridV2StateError };

export type RespawnTabsBatchOutcome =
  | { ok: true; response: RespawnTabsBatchRespV2 }
  | { ok: false; error: GridV2StateError };

export type ResolveAndFocusReason =
  | "invalid_url"
  | "unregistered_origin"
  | "offline_host"
  | "retired_tab"
  | "missing_tab"
  | "request_error";

export type ResolveAndFocusOutcome =
  | { ok: true; resolved: ResolvedTabV2; hostKey: string }
  | {
      ok: false;
      reason: ResolveAndFocusReason;
      error: GridV2StateError;
      origin?: string;
    };

export interface GridV2HostEntry {
  hostKey: string;
  hostId: string | null;
  name: string;
  connection: HostConnection;
  status: HostConnectionStatus;
  available: boolean;
  isLocal: boolean;
  latencyMs: number | null;
  loading: boolean;
  mutating: boolean;
  error: GridV2StateError | null;
  engine: DaemonHealthV2 | null;
  workspaceData: ReconciledWorkspaceV2 | null;
  workspace: WorkspaceDocV2 | null;
  selection: WorkspaceSelection;
  pages: PageV2[];
  reconciledTabs: Record<string, ReconciledTabV2>;
  lostTerminalCount: number;
}

interface HostWorkspaceSlice {
  workspaceData: ReconciledWorkspaceV2 | null;
  loading: boolean;
  mutatingCount: number;
  latencyMs: number | null;
  error: GridV2StateError | null;
  lastSyncNotice: string | null;
  maximizedTabId: string | null;
  pendingCloseConfirmation: PendingCloseConfirmation | null;
}

function emptySlice(): HostWorkspaceSlice {
  return {
    workspaceData: null,
    loading: true,
    mutatingCount: 0,
    latencyMs: null,
    error: null,
    lastSyncNotice: null,
    maximizedTabId: null,
    pendingCloseConfirmation: null,
  };
}

const EMPTY_SELECTION: WorkspaceSelection = { visible_tab_ids: [] };
const LOOPBACK_HOSTS = new Set(["localhost", "127.0.0.1", "::1", "[::1]"]);
const ZERO_HOST_CONNECTION: HostConnection = {
  hostId: null,
  durableHostId: null,
  name: null,
  origin: "",
  wsOrigin: "",
  canonicalUrl: null,
  mode: "bundled",
  negotiatedApiVersion: null,
  health: null,
  status: "offline",
  error: null,
  errorCode: null,
};

export function isLoopbackHostConnection(conn: HostConnection): boolean {
  const rawOrigin = conn.origin?.trim() || "";
  if (!rawOrigin) {
    if (typeof window !== "undefined" && window.location) {
      return LOOPBACK_HOSTS.has(window.location.hostname.toLowerCase());
    }
    return false;
  }
  try {
    const u = new URL(rawOrigin);
    return LOOPBACK_HOSTS.has(u.hostname.toLowerCase());
  } catch {
    return false;
  }
}

export function formatHostStatusLabel(entry: Pick<GridV2HostEntry, "status" | "isLocal" | "latencyMs" | "available">): string {
  if (!entry.available) {
    switch (entry.status) {
      case "offline":
        return "Offline";
      case "disconnected":
        return "Disconnected";
      case "connecting":
        return "Connecting…";
      case "auth_required":
        return "Auth required";
      case "id_conflict":
        return "ID conflict";
      case "cert_error":
        return "Cert error";
      case "version_incompatible":
        return "Incompatible";
      default:
        return "Unavailable";
    }
  }
  if (entry.isLocal) return "Local";
  if (entry.latencyMs !== null) return `${entry.latencyMs} ms`;
  return "Connected";
}

function classifyV2Error(err: unknown): GridV2StateError {
  if (err instanceof GridV2ClientError || err instanceof PlanBindingsApiError) {
    let kind: GridV2ErrorKind = "request_error";
    if (err.code === "rev_conflict") kind = "rev_conflict";
    else if (err.code === "incompatible_api_version" || err.code === "incompatible_schema_version") {
      kind = "incompatible_version";
    } else if (err.code === "store_corrupt") kind = "store_corrupt";
    else if (err.code === "cross_host_move_forbidden" || err.code === "foreign_tab") {
      kind = "host_boundary";
    } else if (err.code === "not_found" && err.retired) kind = "retired_tab";
    else if (err.code === "engine_unavailable") kind = "engine_unavailable";
    else if (err.code === "idempotency_conflict") kind = "idempotency_conflict";

    return {
      kind,
      code: err.code ?? "unknown_error",
      status: err.status,
      message: err.message,
      path: err instanceof GridV2ClientError ? err.path : undefined,
      currentRev: err.currentRev,
      tabId: err.tabId,
      hostId: err.hostId,
      targetHostId: err.targetHostId,
      retired: err.retired,
    };
  }
  return {
    kind: "request_error",
    message: err instanceof Error ? err.message : "Grid API v2 operation failed",
  };
}

function isConnReadyForFetch(conn: HostConnection): boolean {
  if (conn.mode === "bundled") {
    return conn.status === "connected" && Boolean(conn.origin);
  }
  return (
    conn.status !== "offline" &&
    conn.status !== "disconnected" &&
    conn.status !== "auth_required" &&
    conn.status !== "cert_error" &&
    conn.status !== "version_incompatible"
  );
}

export interface GridV2WorkspaceContextValue {
  /** Active host scope key (isolated per host). */
  hostKey: string;
  /** Durable server `host_<12>` identity when loaded. */
  hostId: string | null;
  /** All registered hosts with prefetched slices, latency, and status. */
  hosts: GridV2HostEntry[];
  workspaceData: ReconciledWorkspaceV2 | null;
  workspace: WorkspaceDocV2 | null;
  engine: DaemonHealthV2 | null;
  loading: boolean;
  mutating: boolean;
  error: GridV2StateError | null;
  lastSyncNotice: string | null;

  /** Host-scoped Page and Tab selection (`selected_page_id`, `focused_tab_id`, `visible_tab_ids`). */
  selection: WorkspaceSelection;
  pages: PageV2[];
  selectedPage: PageV2 | null;
  focusedTab: TabV2 | null;
  visibleTabs: TabV2[];
  reconciledTabs: Record<string, ReconciledTabV2>;
  maximizedTabId: string | null;
  pendingCloseConfirmation: PendingCloseConfirmation | null;

  /** Tracks `hostKey:tabId` keys whose initial fixture unread hint was cleared by user focus. */
  dismissedUnreadKeys: ReadonlySet<string>;

  refreshWorkspace: () => Promise<ReconciledWorkspaceV2 | null>;
  clearError: () => void;

  // Host & cross-host selection (preserves outgoing host layout)
  selectHost: (hostKeyOrId: string) => boolean;
  selectHostPage: (hostKeyOrId: string, pageId: string) => Promise<boolean>;
  selectHostTab: (hostKeyOrId: string, tabId: string) => Promise<boolean>;

  // Active-host selection
  selectPage: (pageId: string) => Promise<boolean>;
  selectTab: (tabId: string) => Promise<boolean>;

  // Canonical Tab URL & Tab ID resolution/focus (no fallback on error)
  resolveAndFocusTab: (tabId: string) => Promise<ResolveAndFocusOutcome>;
  resolveAndFocusTabUrl: (rawUrl: string) => Promise<ResolveAndFocusOutcome>;

  // Creation (solo, top-left, focused, anchor-pane — active host & host-targeted)
  createSoloPage: (
    tab: NewTabSpec,
    opts?: { title?: string; select?: boolean },
  ) => Promise<{ page: PageV2; tab: TabV2 } | null>;
  createSoloPageOnHost: (
    hostKeyOrId: string,
    tab: NewTabSpec,
    opts?: { title?: string; select?: boolean },
  ) => Promise<{ page: PageV2; tab: TabV2 } | null>;
  createSoloTab: (
    tab: NewTabSpec,
    opts?: { pageTitle?: string; focus?: boolean },
  ) => Promise<TabV2 | null>;
  createTopLeftTab: (
    pageId: string,
    tab: NewTabSpec,
    opts?: { index?: number; focus?: boolean },
  ) => Promise<TabV2 | null>;
  createTopLeftTabOnHost: (
    hostKeyOrId: string,
    pageId: string,
    tab: NewTabSpec,
    opts?: { index?: number; focus?: boolean },
  ) => Promise<TabV2 | null>;
  createFocusedTab: (
    pageId: string,
    tab: NewTabSpec,
    opts?: { index?: number; focus?: boolean },
  ) => Promise<TabV2 | null>;
  createTabInAnchorPane: (
    anchorTabId: string,
    tab: NewTabSpec,
    opts?: { index?: number; focus?: boolean },
  ) => Promise<TabV2 | null>;

  // Split, Move, Layout, Update, Respawn
  splitTab: (
    tabId: string,
    dir: SplitDir,
    tab: NewTabSpec,
    opts?: { side?: SplitSide; ratio?: number; focus?: boolean },
  ) => Promise<TabV2 | null>;
  moveTab: (
    tabId: string,
    target: TabMoveTarget,
    opts?: { targetHostId?: string; focus?: boolean },
  ) => Promise<MoveTabOutcome>;
  moveTabOnHost: (
    sourceHostIdOrKey: string,
    tabId: string,
    targetHostIdOrKey: string,
    target: TabMoveTarget,
    opts?: { focus?: boolean },
  ) => Promise<MoveTabOutcome>;
  setSplitWeights: (pageId: string, path: number[], weights: number[]) => Promise<boolean>;
  reorderPages: (pageOrder: string[]) => Promise<boolean>;
  renamePage: (pageId: string, title: string) => Promise<boolean>;
  renamePageOnHost: (hostKeyOrId: string, pageId: string, title: string) => Promise<boolean>;
  renameTabOnHost: (hostKeyOrId: string, tabId: string, title: string) => Promise<boolean>;
  updateTab: (
    tabId: string,
    patch: Omit<UpdateTabReqV2, "expected_rev" | "op_id">,
  ) => Promise<boolean>;
  updateWorkspace: (
    patch: Omit<UpdateWorkspaceReqV2, "expected_rev" | "op_id">,
  ) => Promise<boolean>;
  respawnTab: (tabId: string, opts?: { cols?: number; rows?: number }) => Promise<boolean>;
  respawnTabsBatchOnHost: (
    hostKeyOrId: string,
    tabIds: string[],
    opts?: { resumeAgents?: boolean; cols?: number; rows?: number },
  ) => Promise<RespawnTabsBatchOutcome>;

  // Role-based Plan & Host Operator assignment, atomic takeover & role lookup
  getTabOperatorRoles: (tabId: string) => TabOperatorRoles;
  setHostOperator: (
    tabId: string,
    opts?: {
      expectedOperatorTabId?: string;
      handoffNote?: string;
      deliverHandoff?: boolean;
      hostKeyOrId?: string;
    },
  ) => Promise<SetHostOperatorRespV2 | null>;
  setPlanOperator: (
    planKey: string,
    tabId: string,
    opts?: {
      expectedOperatorTabId?: string;
      handoffNote?: string;
      deliverHandoff?: boolean;
      hostKeyOrId?: string;
    },
  ) => Promise<PlanBindingMutationRespV2 | null>;

  // Safe Close (explicit close only, active-work confirmation)
  closeTab: (tabId: string, opts?: { confirmActiveWork?: boolean }) => Promise<SafeCloseTabOutcome>;
  closeTabOnHost: (
    hostKeyOrId: string,
    tabId: string,
    opts?: { confirmActiveWork?: boolean },
  ) => Promise<SafeCloseTabOutcome>;
  closePage: (
    pageId: string,
    opts?: { confirmActiveWork?: boolean },
  ) => Promise<SafeClosePageOutcome>;
  closePageOnHost: (
    hostKeyOrId: string,
    pageId: string,
    opts?: { confirmActiveWork?: boolean },
  ) => Promise<SafeClosePageOutcome>;
  confirmPendingClose: () => Promise<SafeCloseTabOutcome | SafeClosePageOutcome | null>;
  cancelPendingClose: () => void;

  // Per-viewer maximize (addressed strictly by Tab ID, never Pane ID)
  setMaximizedTabId: (tabId: string | null) => void;
  toggleMaximizeTab: (tabId?: string | null) => void;

  // Server-formatted Tab address with bare-ID fallback
  getTabAddress: (tabId: string) => GridV2TabAddressView | null;

  // Atomic live workspace snapshot for pre-send compose revalidation
  getLiveSnapshot: () => GridV2LiveSnapshot;
}

const GridV2WorkspaceContext = createContext<GridV2WorkspaceContextValue | null>(null);

export interface GridV2WorkspaceProviderProps {
  /**
   * Optional explicit `HostConnection` override for multi-host shells and
   * isolated tests. Defaults to the global active `useHostConnection()`.
   */
  connection?: HostConnection;
  /**
   * Optional multi-host connection list. When omitted inside the Electron
   * desktop shell, synthesized from `ShellHostsContext` when available.
   */
  hosts?: HostConnection[];
  /** Optional external callback invoked when switching active host. */
  onSelectHost?: (hostKey: string) => void;
  /**
   * Optional interval (ms) for refreshing reconciled terminal state (`agent`,
   * `foreground_comm`, `cwd`) on the active connected host without changing
   * layout rev. Defaults to 2500ms; pass 0 to disable.
   */
  reconcilePollMs?: number;
  children: ReactNode;
}

export function GridV2WorkspaceProvider({
  connection: connectionOverride,
  hosts: hostsProp,
  onSelectHost,
  reconcilePollMs = 2500,
  children,
}: GridV2WorkspaceProviderProps) {
  const toast = useOptionalToast();
  const activeConn = useHostConnection();
  const shellHosts = useOptionalShellHosts();
  const inShell = isShell();

  const shellConnections = useMemo<HostConnection[]>(() => {
    if (!inShell || !shellHosts?.servers || shellHosts.servers.length === 0) return [];
    const activeKey = hostKeyForConnection(activeConn);
    return shellHosts.servers.map((srv) => {
      const origin = srv.url.replace(/\/+$/, "");
      const base: HostConnection = {
        hostId: srv.id,
        durableHostId: srv.hostId ?? srv.id,
        name: srv.name,
        origin,
        wsOrigin: toWsOrigin(origin),
        canonicalUrl: srv.canonicalUrl ?? null,
        mode: "bundled",
        negotiatedApiVersion: 2,
        health: null,
        status: srv.url ? "connected" : "offline",
        error: null,
        errorCode: null,
      };
      const hasActiveIdentity = Boolean(activeConn.origin || activeConn.hostId);
      const matchesActive =
        hostKeyForConnection(base) === activeKey ||
        (Boolean(origin) && Boolean(activeConn.origin) && origin === activeConn.origin.replace(/\/+$/, "")) ||
        (Boolean(srv.id) && Boolean(activeConn.hostId) && srv.id === activeConn.hostId) ||
        (!hasActiveIdentity && Boolean(srv.current));
      if (matchesActive) {
        return {
          ...base,
          ...activeConn,
          hostId: activeConn.hostId ?? srv.id,
          name: activeConn.name ?? srv.name,
        };
      }
      return base;
    });
  }, [inShell, shellHosts?.servers, activeConn]);

  const isZeroHostMode =
    (hostsProp !== undefined && hostsProp.length === 0) ||
    (hostsProp === undefined &&
      !connectionOverride &&
      shellConnections.length === 0 &&
      activeConn.mode === "bundled" &&
      activeConn.status === "offline" &&
      !activeConn.hostId &&
      !activeConn.origin);

  const baseHosts = useMemo<HostConnection[]>(() => {
    if (isZeroHostMode) return [];
    if (hostsProp && hostsProp.length > 0) return hostsProp;
    if (shellConnections.length > 0) return shellConnections;
    return [connectionOverride ?? activeConn];
  }, [isZeroHostMode, hostsProp, shellConnections, connectionOverride, activeConn]);

  const [internalHostKey, setInternalHostKey] = useState<string>(() =>
    hostKeyForConnection(
      isZeroHostMode
        ? ZERO_HOST_CONNECTION
        : (connectionOverride ?? baseHosts[0] ?? activeConn),
    ),
  );

  // Sync internal host key if baseHosts shifts and current key disappears.
  useEffect(() => {
    if (connectionOverride) return;
    if (baseHosts.some((h) => hostKeyForConnection(h) === internalHostKey)) return;
    if (baseHosts[0]) {
      setInternalHostKey(hostKeyForConnection(baseHosts[0]));
    }
  }, [baseHosts, connectionOverride, internalHostKey]);

  const conn = useMemo<HostConnection>(() => {
    if (isZeroHostMode) return ZERO_HOST_CONNECTION;
    if (connectionOverride) return connectionOverride;
    if (hostsProp && hostsProp.length > 0) {
      return (
        hostsProp.find((h) => hostKeyForConnection(h) === internalHostKey) ?? hostsProp[0]
      );
    }
    return activeConn;
  }, [isZeroHostMode, connectionOverride, hostsProp, internalHostKey, activeConn]);

  const registeredHosts = useMemo<HostConnection[]>(() => {
    if (isZeroHostMode) return [];
    const seen = new Set<string>();
    const list: HostConnection[] = [];
    for (const h of baseHosts) {
      const k = hostKeyForConnection(h);
      if (seen.has(k)) continue;
      seen.add(k);
      list.push(h);
    }
    const activeKey = hostKeyForConnection(conn);
    if (!seen.has(activeKey)) {
      list.unshift(conn);
    }
    return list;
  }, [isZeroHostMode, baseHosts, conn]);

  const hostKey = hostKeyForConnection(conn);
  const hostReady = isConnReadyForFetch(conn);

  const [slices, setSlices] = useState<Record<string, HostWorkspaceSlice>>({});
  const slicesRef = useRef<Record<string, HostWorkspaceSlice>>({});
  slicesRef.current = slices;

  const [dismissedUnreadKeys, setDismissedUnreadKeys] = useState<Set<string>>(() => new Set());
  const markTabRead = useCallback((targetHostKey: string, tabId: string) => {
    markWindowRead(targetHostKey, tabId);
    const composite = `${targetHostKey}:${tabId}`;
    setDismissedUnreadKeys((prev) => {
      if (prev.has(composite)) return prev;
      const next = new Set(prev);
      next.add(composite);
      return next;
    });
  }, []);

  const connRef = useRef(conn);
  connRef.current = conn;
  const hostKeyRef = useRef(hostKey);
  hostKeyRef.current = hostKey;
  const registeredHostsRef = useRef(registeredHosts);
  registeredHostsRef.current = registeredHosts;
  const onSelectHostRef = useRef(onSelectHost);
  onSelectHostRef.current = onSelectHost;

  // Per-host serialized mutation queues & fetch generation counters.
  const queuesRef = useRef<Map<string, Promise<unknown>>>(new Map());
  const fetchGenRef = useRef<Map<string, number>>(new Map());

  const updateHostSlice = useCallback(
    (key: string, updater: (prev: HostWorkspaceSlice) => HostWorkspaceSlice) => {
      const prevMap = slicesRef.current;
      const prevSlice = prevMap[key] ?? emptySlice();
      const nextSlice = updater(prevSlice);
      const nextMap = { ...prevMap, [key]: nextSlice };
      slicesRef.current = nextMap;
      setSlices(nextMap);
    },
    [],
  );

  const findRegisteredHost = useCallback((hostKeyOrId: string): HostConnection | null => {
    const trimmed = hostKeyOrId.trim();
    if (!trimmed) return null;
    for (const h of registeredHostsRef.current) {
      const k = hostKeyForConnection(h);
      const wsHostId = slicesRef.current[k]?.workspaceData?.workspace?.host_id;
      if (k === trimmed || h.hostId === trimmed || h.durableHostId === trimmed || wsHostId === trimmed) {
        return h;
      }
    }
    return null;
  }, []);

  const enqueueHostTask = useCallback(
    <T,>(key: string, fn: () => Promise<T>): Promise<T> => {
      updateHostSlice(key, (s) => ({ ...s, mutatingCount: s.mutatingCount + 1 }));
      const tail = queuesRef.current.get(key) ?? Promise.resolve();
      const next = tail.then(fn, fn).finally(() => {
        updateHostSlice(key, (s) => ({
          ...s,
          mutatingCount: Math.max(0, s.mutatingCount - 1),
        }));
      });
      queuesRef.current.set(
        key,
        next.catch(() => undefined),
      );
      return next;
    },
    [updateHostSlice],
  );

  const refreshHostByKey = useCallback(
    async (
      key: string,
      targetConn: HostConnection,
      opts?: { skipIfMutating?: boolean },
    ): Promise<ReconciledWorkspaceV2 | null> => {
      if (!isConnReadyForFetch(targetConn)) {
        updateHostSlice(key, (s) => ({ ...s, loading: false }));
        return null;
      }

      const gen = (fetchGenRef.current.get(key) ?? 0) + 1;
      fetchGenRef.current.set(key, gen);

      updateHostSlice(key, (s) => ({
        ...s,
        loading: s.workspaceData === null,
      }));

      const startedAt = typeof performance !== "undefined" ? performance.now() : Date.now();
      try {
        let next: ReconciledWorkspaceV2;
        let measuredLatencyMs: number | null = null;
        const useShellPrefetch =
          key !== hostKeyRef.current &&
          targetConn.mode === "bundled" &&
          Boolean(targetConn.hostId) &&
          canPrefetchShellHostWorkspace();
        if (useShellPrefetch && targetConn.hostId) {
          const prefetched = await prefetchShellHostWorkspace(targetConn.hostId);
          if (!prefetched.ok) {
            throw new GridV2ClientError(prefetched.status, {
              error: prefetched.error,
              ...(prefetched.errorCode
                ? {
                    code: prefetched.errorCode as ConstructorParameters<
                      typeof GridV2ClientError
                    >[1]["code"],
                  }
                : {}),
            });
          }
          next = prefetched.workspaceData as ReconciledWorkspaceV2;
          measuredLatencyMs = prefetched.latencyMs;
        } else {
          next = await fetchGridV2Workspace(targetConn);
        }
        const finishedAt = typeof performance !== "undefined" ? performance.now() : Date.now();
        const latencyMs =
          measuredLatencyMs ?? Math.max(1, Math.round(finishedAt - startedAt));
        // Ignore stale in-flight response if a newer fetch for this host started.
        if (fetchGenRef.current.get(key) !== gen) {
          return slicesRef.current[key]?.workspaceData ?? null;
        }
        const normalized: ReconciledWorkspaceV2 =
          next.workspace && !next.selection
            ? { ...next, selection: deriveWorkspaceSelection(next.workspace) }
            : next;

        updateHostSlice(key, (s) => {
          if (opts?.skipIfMutating) {
            const cachedRev = s.workspaceData?.workspace?.rev ?? -1;
            const fetchedRev = normalized.workspace?.rev ?? -1;
            if (
              s.mutatingCount > 0 ||
              (cachedRev >= 0 && fetchedRev >= 0 && fetchedRev < cachedRev)
            ) {
              return { ...s, loading: false, latencyMs };
            }
          }
          return {
            ...s,
            workspaceData: normalized,
            loading: false,
            latencyMs,
            error:
              normalized.store_state === "corrupt"
                ? {
                    kind: "store_corrupt",
                    code: "store_corrupt",
                    message: normalized.error || "Grid store is corrupt",
                  }
                : null,
          };
        });
        return normalized;
      } catch (err) {
        if (fetchGenRef.current.get(key) !== gen) {
          return null;
        }
        const classified = classifyV2Error(err);
        updateHostSlice(key, (s) => ({
          ...s,
          loading: false,
          error: classified,
        }));
        return null;
      }
    },
    [updateHostSlice],
  );

  const refreshWorkspace = useCallback((): Promise<ReconciledWorkspaceV2 | null> => {
    return refreshHostByKey(hostKeyRef.current, connRef.current);
  }, [refreshHostByKey]);

  // Initial load when switching to a host that has not been loaded yet
  // (preserving cached slices and avoiding races with one-action cross-host select).
  useEffect(() => {
    if (!hostReady) {
      updateHostSlice(hostKey, (s) => ({ ...s, loading: false }));
      return;
    }
    const existing = slicesRef.current[hostKey];
    if (existing?.workspaceData || existing?.mutatingCount) {
      return;
    }
    void refreshHostByKey(hostKey, conn, { skipIfMutating: true });
  }, [hostKey, hostReady, conn.origin, conn.hostId, conn.status, refreshHostByKey, updateHostSlice]);

  // Periodically refresh reconciled terminal telemetry (agent, foreground_comm,
  // cwd) on the active connected host so automatic Tab and Page display names
  // follow live activity without rewriting stored titles or bumping rev.
  useEffect(() => {
    if (!hostReady || reconcilePollMs <= 0) return;
    const timer = window.setInterval(() => {
      if (typeof document !== "undefined" && document.visibilityState === "hidden") {
        return;
      }
      if (!slicesRef.current[hostKey]?.workspaceData) return;
      void refreshHostByKey(hostKey, conn, { skipIfMutating: true });
    }, reconcilePollMs);
    return () => {
      window.clearInterval(timer);
    };
  }, [hostKey, hostReady, conn.origin, conn.hostId, conn.status, reconcilePollMs, refreshHostByKey]);

  // Prefetch all non-active registered hosts so the multi-host sidebar displays
  // their Pages and Tabs immediately, and refresh any non-active host whose
  // canonicalUrl changes at runtime.
  const prevHostCanonicalRef = useRef<Record<string, string>>({});
  const prefetchSignature = registeredHosts
    .map((h) => `${hostKeyForConnection(h)}:${h.origin}:${h.status}:${h.canonicalUrl ?? ""}`)
    .join("|");
  useEffect(() => {
    for (const h of registeredHosts) {
      const k = hostKeyForConnection(h);
      const nextCanonical = h.canonicalUrl ?? "";
      const prevCanonical = prevHostCanonicalRef.current[k];
      prevHostCanonicalRef.current[k] = nextCanonical;
      if (k === hostKey) continue;
      if (!isConnReadyForFetch(h)) {
        updateHostSlice(k, (s) => ({ ...s, loading: false }));
        continue;
      }
      const existing = slicesRef.current[k]?.workspaceData;
      const canonicalChanged =
        prevCanonical !== undefined &&
        prevCanonical !== nextCanonical &&
        existing != null &&
        existing.workspace != null &&
        (existing.workspace.canonical_origin ?? "") !== nextCanonical;
      if (existing === undefined || canonicalChanged) {
        void refreshHostByKey(k, h, { skipIfMutating: true });
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [prefetchSignature]);

  // Reconnect active terminal muxes and refresh affected host slices smoothly
  // when local gridd rotates/restores its private tailnet transport, preserving
  // active Tab, focus, and unread state without duplicating workers.
  useEffect(() => {
    if (!inShell) return;
    return onShellTransportReconnect((payload) => {
      const active = connRef.current;
      const activeK = hostKeyRef.current;
      if (
        payload.hostId === active.hostId ||
        payload.hostId === active.durableHostId ||
        payload.hostId === activeK
      ) {
        reconnectGridTerminalMuxForHost(activeK, true);
        if (isConnReadyForFetch(active)) {
          void refreshHostByKey(activeK, active, { skipIfMutating: true });
        }
      }
      for (const h of registeredHostsRef.current) {
        const k = hostKeyForConnection(h);
        if (k === activeK) continue;
        if (
          payload.hostId === h.hostId ||
          payload.hostId === h.durableHostId ||
          payload.hostId === k
        ) {
          void refreshHostByKey(k, h, { skipIfMutating: true });
        }
      }
    });
  }, [inShell, refreshHostByKey]);

  const currentSlice = slices[hostKey] ?? emptySlice();
  const workspaceData = currentSlice.workspaceData;
  const workspace = workspaceData?.workspace ?? null;

  // Live canonical origin sync without restart: when the host's live
  // `event: tailscale` stream reports a canonicalUrl that differs from the
  // loaded workspace's `canonical_origin` (delayed Tailscale readiness,
  // enable, rename, disable, or explicit `canonical_origin` change), re-fetch
  // `/api/grid/workspace` so Copy Link and server-formatted Tab URLs update
  // immediately.
  const tailscaleSignal = useTailscale();
  const liveActiveOrigin =
    tailscaleSignal !== null ? (tailscaleSignal.canonicalUrl || "") : null;
  const lastOriginRefreshKeyRef = useRef<string | null>(null);
  useEffect(() => {
    if (liveActiveOrigin === null || !hostReady || !workspace) return;
    const loadedOrigin = workspace.canonical_origin ?? "";
    if (loadedOrigin === liveActiveOrigin) {
      lastOriginRefreshKeyRef.current = null;
      return;
    }
    if (currentSlice.mutatingCount > 0) return;
    const refreshKey = `${hostKey}\0${liveActiveOrigin}`;
    if (lastOriginRefreshKeyRef.current === refreshKey) return;
    lastOriginRefreshKeyRef.current = refreshKey;
    void refreshHostByKey(hostKey, conn, { skipIfMutating: false });
  }, [
    liveActiveOrigin,
    hostReady,
    hostKey,
    conn,
    workspace,
    currentSlice.mutatingCount,
    refreshHostByKey,
  ]);

  const selection = useMemo<WorkspaceSelection>(() => {
    if (workspaceData?.selection) return workspaceData.selection;
    if (workspace) return deriveWorkspaceSelection(workspace);
    return EMPTY_SELECTION;
  }, [workspaceData?.selection, workspace]);

  const pages = useMemo<PageV2[]>(() => {
    if (!workspace) return [];
    return workspace.page_order
      .map((id) => workspace.pages[id])
      .filter((p): p is PageV2 => Boolean(p));
  }, [workspace]);

  const selectedPage = useMemo<PageV2 | null>(() => {
    if (!workspace || !selection.selected_page_id) return null;
    return workspace.pages[selection.selected_page_id] ?? null;
  }, [workspace, selection.selected_page_id]);

  const focusedTab = useMemo<TabV2 | null>(() => {
    if (!workspace || !selection.focused_tab_id) return null;
    return workspace.tabs[selection.focused_tab_id] ?? null;
  }, [workspace, selection.focused_tab_id]);

  const visibleTabs = useMemo<TabV2[]>(() => {
    if (!workspace) return [];
    return selection.visible_tab_ids
      .map((id) => workspace.tabs[id])
      .filter((t): t is TabV2 => Boolean(t));
  }, [workspace, selection.visible_tab_ids]);

  const reconciledTabs = useMemo<Record<string, ReconciledTabV2>>(
    () => workspaceData?.tabs ?? {},
    [workspaceData?.tabs],
  );

  // Build normalized host entries for multi-host sidebar and footer.
  const hostEntries = useMemo<GridV2HostEntry[]>(() => {
    return registeredHosts.map((hConn) => {
      const k = hostKeyForConnection(hConn);
      const sl = slices[k] ?? emptySlice();
      const wsData = sl.workspaceData;
      const ws = wsData?.workspace ?? null;
      const sel =
        wsData?.selection ?? (ws ? deriveWorkspaceSelection(ws) : EMPTY_SELECTION);
      const hostPages = ws
        ? ws.page_order.map((id) => ws.pages[id]).filter((p): p is PageV2 => Boolean(p))
        : [];
      const isLocal = isLoopbackHostConnection(hConn);

      let status: HostConnectionStatus = hConn.status;
      if (status === "connected" && sl.error && !wsData) {
        status =
          sl.error.kind === "incompatible_version"
            ? "version_incompatible"
            : "disconnected";
      }
      const available =
        status === "connected" &&
        sl.error?.kind !== "incompatible_version" &&
        sl.error?.kind !== "store_corrupt";

      return {
        hostKey: k,
        hostId: ws?.host_id ?? hConn.durableHostId ?? hConn.hostId,
        name: ws?.name ?? hConn.name ?? hConn.hostId ?? k,
        connection: hConn,
        status,
        available,
        isLocal,
        latencyMs: isLocal ? null : sl.latencyMs,
        loading: sl.loading,
        mutating: sl.mutatingCount > 0,
        error: sl.error,
        engine: wsData?.engine ?? null,
        workspaceData: wsData,
        workspace: ws,
        selection: sel,
        pages: hostPages,
        reconciledTabs: wsData?.tabs ?? {},
        lostTerminalCount: countLostTerminals(wsData),
      };
    });
  }, [registeredHosts, slices]);

  // Sync host-scoped Page/Tab selection and focused Tab address to desktop bridge.
  useEffect(() => {
    if (!workspace) return;
    let activeWorkTabCount = 0;
    for (const rec of Object.values(reconciledTabs)) {
      if (rec.kind === "terminal" && rec.terminal?.active_work) activeWorkTabCount++;
    }
    void reportShellGridV2State({
      hostId: conn.hostId ?? undefined,
      durableHostId: workspace.host_id,
      canonicalOrigin: workspace.canonical_origin ?? null,
      selection,
      activeWorkTabCount,
    });
    if (focusedTab) {
      void reportShellGridV2TabAddress({
        hostId: conn.hostId ?? undefined,
        tabId: focusedTab.id,
        canonicalUrl: focusedTab.canonical_url,
      });
    }
  }, [conn.hostId, workspace, selection, focusedTab, reconciledTabs]);

  const handleMutationError = useCallback(
    async (
      key: string,
      targetConn: HostConnection,
      err: unknown,
    ): Promise<GridV2StateError> => {
      const classified = classifyV2Error(err);
      if (classified.kind === "rev_conflict") {
        await refreshHostByKey(key, targetConn);
        const notice = `External update detected (rev ${classified.currentRev ?? "?"}) — workspace synced`;
        updateHostSlice(key, (s) => ({
          ...s,
          error: classified,
          lastSyncNotice: notice,
        }));
        toast?.addToast(notice, "info");
        return classified;
      }
      updateHostSlice(key, (s) => ({ ...s, error: classified }));
      toast?.addToast(classified.message, "error");
      return classified;
    },
    [refreshHostByKey, toast, updateHostSlice],
  );

  const commitDocUpdate = useCallback(
    (
      key: string,
      nextDoc: WorkspaceDocV2,
      nextSelection: WorkspaceSelection,
    ) => {
      updateHostSlice(key, (s) => {
        const prev = s.workspaceData;
        return {
          ...s,
          error: null,
          workspaceData: prev
            ? {
                ...prev,
                store_state: "ok",
                workspace: nextDoc,
                selection: nextSelection,
              }
            : {
                store_state: "ok",
                workspace: nextDoc,
                selection: nextSelection,
              },
        };
      });
    },
    [updateHostSlice],
  );

  const runMutationForHost = useCallback(
    async <T,>(
      key: string,
      targetConn: HostConnection,
      fn: (
        doc: WorkspaceDocV2,
        c: HostConnection,
      ) => Promise<{
        workspace: WorkspaceDocV2;
        selection: WorkspaceSelection;
        value: T;
        reconcile?: boolean;
      }>,
    ): Promise<{ ok: true; value: T } | { ok: false; error: GridV2StateError }> => {
      if (!isConnReadyForFetch(targetConn)) {
        const err: GridV2StateError = {
          kind: "request_error",
          message: `${targetConn.name ?? key} is unavailable (${targetConn.status})`,
          hostId: targetConn.durableHostId ?? targetConn.hostId ?? undefined,
        };
        updateHostSlice(key, (s) => ({ ...s, error: err }));
        return { ok: false, error: err };
      }

      return enqueueHostTask(key, async () => {
        let doc = slicesRef.current[key]?.workspaceData?.workspace;
        if (!doc) {
          const fetched = await refreshHostByKey(key, targetConn);
          doc = fetched?.workspace;
        }
        if (!doc) {
          return {
            ok: false as const,
            error: { kind: "request_error" as const, message: "Workspace not loaded" },
          };
        }
        try {
          const out = await fn(doc, targetConn);
          commitDocUpdate(key, out.workspace, out.selection);
          if (out.reconcile) {
            await refreshHostByKey(key, targetConn);
          }
          return { ok: true as const, value: out.value };
        } catch (err) {
          const classified = await handleMutationError(key, targetConn, err);
          return { ok: false as const, error: classified };
        }
      });
    },
    [commitDocUpdate, enqueueHostTask, handleMutationError, refreshHostByKey, updateHostSlice],
  );

  const runHostMutation = useCallback(
    async <T,>(
      fn: (
        doc: WorkspaceDocV2,
        targetConn: HostConnection,
      ) => Promise<{
        workspace: WorkspaceDocV2;
        selection: WorkspaceSelection;
        value: T;
        reconcile?: boolean;
      }>,
    ) => runMutationForHost(hostKeyRef.current, connRef.current, fn),
    [runMutationForHost],
  );

  // --- Host Switching & Cross-Host Navigation ---

  const selectHost = useCallback(
    (hostKeyOrId: string): boolean => {
      const target = findRegisteredHost(hostKeyOrId);
      if (!target) return false;
      const targetKey = hostKeyForConnection(target);
      setInternalHostKey(targetKey);
      if (onSelectHostRef.current) {
        onSelectHostRef.current(targetKey);
      } else if (inShell && target.hostId && shellHosts?.servers?.some((s) => s.id === target.hostId)) {
        void switchShellHostEntry(target.hostId);
      }
      return true;
    },
    [findRegisteredHost, inShell, shellHosts?.servers],
  );

  const selectPageOnKey = useCallback(
    async (key: string, targetConn: HostConnection, pageId: string): Promise<boolean> => {
      if (!isConnReadyForFetch(targetConn)) return false;
      let resolvedFocusedTabId: string | undefined;
      updateHostSlice(key, (s) => {
        const doc = s.workspaceData?.workspace;
        if (!doc || !doc.pages[pageId]) return s;
        const nextDoc: WorkspaceDocV2 = { ...doc, selected_page_id: pageId };
        const nextSel = deriveWorkspaceSelection(nextDoc);
        resolvedFocusedTabId = nextSel.focused_tab_id;
        return {
          ...s,
          maximizedTabId: null,
          workspaceData: {
            ...s.workspaceData!,
            workspace: nextDoc,
            selection: nextSel,
          },
        };
      });
      if (resolvedFocusedTabId) {
        markTabRead(key, resolvedFocusedTabId);
      }
      const res = await runMutationForHost(key, targetConn, async (doc, c) => {
        const out = await selectGridV2Workspace({ expected_rev: doc.rev, page_id: pageId }, c);
        return { workspace: out.workspace, selection: out.selection, value: true };
      });
      if (res.ok && slicesRef.current[key]?.workspaceData?.selection.focused_tab_id) {
        markTabRead(key, slicesRef.current[key]!.workspaceData!.selection.focused_tab_id!);
      }
      return res.ok;
    },
    [markTabRead, runMutationForHost, updateHostSlice],
  );

  const selectTabOnKey = useCallback(
    async (key: string, targetConn: HostConnection, tabId: string): Promise<boolean> => {
      if (!isConnReadyForFetch(targetConn)) return false;
      updateHostSlice(key, (s) => {
        const doc = s.workspaceData?.workspace;
        const tab = doc?.tabs[tabId];
        if (!doc || !tab) return s;
        const page = doc.pages[tab.page_id];
        if (!page) return s;
        const nextLayout = applyOptimisticSelectTabV2(page.layout, tabId);
        const focusedPane = findPaneByTab(nextLayout, tabId);
        const nextPage: PageV2 = {
          ...page,
          focused_pane_id: focusedPane?.id ?? page.focused_pane_id,
          focused_tab_id: tabId,
          layout: nextLayout,
        };
        const nextDoc: WorkspaceDocV2 = {
          ...doc,
          selected_page_id: page.id,
          pages: { ...doc.pages, [page.id]: nextPage },
        };
        return {
          ...s,
          workspaceData: {
            ...s.workspaceData!,
            workspace: nextDoc,
            selection: deriveWorkspaceSelection(nextDoc),
          },
        };
      });
      markTabRead(key, tabId);
      const res = await runMutationForHost(key, targetConn, async (doc, c) => {
        const out = await selectGridV2Workspace({ expected_rev: doc.rev, tab_id: tabId }, c);
        return { workspace: out.workspace, selection: out.selection, value: true };
      });
      return res.ok;
    },
    [markTabRead, runMutationForHost, updateHostSlice],
  );

  const selectHostPage = useCallback(
    async (hostKeyOrId: string, pageId: string): Promise<boolean> => {
      const target = findRegisteredHost(hostKeyOrId);
      if (!target || !isConnReadyForFetch(target)) return false;
      const targetKey = hostKeyForConnection(target);
      if (targetKey !== hostKeyRef.current) {
        selectHost(targetKey);
      }
      return selectPageOnKey(targetKey, target, pageId);
    },
    [findRegisteredHost, selectHost, selectPageOnKey],
  );

  const selectHostTab = useCallback(
    async (hostKeyOrId: string, tabId: string): Promise<boolean> => {
      const target = findRegisteredHost(hostKeyOrId);
      if (!target || !isConnReadyForFetch(target)) return false;
      const targetKey = hostKeyForConnection(target);
      if (targetKey !== hostKeyRef.current) {
        selectHost(targetKey);
      }
      return selectTabOnKey(targetKey, target, tabId);
    },
    [findRegisteredHost, selectHost, selectTabOnKey],
  );

  const selectPage = useCallback(
    async (pageId: string): Promise<boolean> =>
      selectPageOnKey(hostKeyRef.current, connRef.current, pageId),
    [selectPageOnKey],
  );

  const selectTab = useCallback(
    async (tabId: string): Promise<boolean> =>
      selectTabOnKey(hostKeyRef.current, connRef.current, tabId),
    [selectTabOnKey],
  );

  const resolveAndFocusTabOnKey = useCallback(
    async (
      key: string,
      targetConn: HostConnection,
      tabId: string,
    ): Promise<ResolveAndFocusOutcome> => {
      if (!isValidTabId(tabId)) {
        return {
          ok: false,
          reason: "invalid_url",
          error: {
            kind: "request_error",
            code: "invalid_request",
            message: `Invalid Tab ID "${tabId}"`,
            tabId,
          },
        };
      }
      if (!isConnReadyForFetch(targetConn)) {
        const err: GridV2StateError = {
          kind: "request_error",
          message: `${targetConn.name ?? key} is unavailable (${targetConn.status})`,
          tabId,
          hostId: targetConn.durableHostId ?? targetConn.hostId ?? undefined,
        };
        return { ok: false, reason: "offline_host", error: err };
      }

      let resolved: ResolvedTabV2;
      try {
        resolved = await resolveGridV2Target(tabId, targetConn);
      } catch (err) {
        const classified = classifyV2Error(err);
        let reason: ResolveAndFocusReason = "request_error";
        if (classified.kind === "retired_tab") reason = "retired_tab";
        else if (classified.code === "not_found") reason = "missing_tab";
        else if (classified.code === "engine_unavailable") reason = "offline_host";
        updateHostSlice(key, (s) => ({ ...s, error: classified }));
        return { ok: false, reason, error: classified };
      }

      const cachedTab = slicesRef.current[key]?.workspaceData?.workspace?.tabs[resolved.tab_id];
      if (!cachedTab || cachedTab.page_id !== resolved.page_id) {
        await refreshHostByKey(key, targetConn);
      }
      const selected = await selectTabOnKey(key, targetConn, resolved.tab_id);
      if (!selected) {
        const sliceErr = slicesRef.current[key]?.error ?? {
          kind: "request_error" as const,
          message: `Unable to focus Tab ${resolved.tab_id}`,
          tabId: resolved.tab_id,
        };
        return { ok: false, reason: "request_error", error: sliceErr };
      }
      return { ok: true, resolved, hostKey: key };
    },
    [refreshHostByKey, selectTabOnKey, updateHostSlice],
  );

  const resolveAndFocusTab = useCallback(
    async (tabId: string): Promise<ResolveAndFocusOutcome> =>
      resolveAndFocusTabOnKey(hostKeyRef.current, connRef.current, tabId),
    [resolveAndFocusTabOnKey],
  );

  const resolveAndFocusTabUrl = useCallback(
    async (rawUrl: string): Promise<ResolveAndFocusOutcome> => {
      const parsed = parseCanonicalTabUrl(rawUrl);
      if (!parsed) {
        return {
          ok: false,
          reason: "invalid_url",
          error: {
            kind: "request_error",
            code: "invalid_request",
            message: `Invalid canonical Tab URL "${rawUrl}"`,
          },
        };
      }

      let matchedHost: HostConnection | null = null;
      for (const h of registeredHostsRef.current) {
        const k = hostKeyForConnection(h);
        const normOrigin = validateHttpsFqdnOrigin(h.origin);
        const normCanon = h.canonicalUrl ? validateHttpsFqdnOrigin(h.canonicalUrl) : null;
        const wsOriginRaw = slicesRef.current[k]?.workspaceData?.workspace?.canonical_origin;
        const wsCanon = wsOriginRaw ? validateHttpsFqdnOrigin(wsOriginRaw) : null;
        if (
          normOrigin === parsed.origin ||
          normCanon === parsed.origin ||
          wsCanon === parsed.origin
        ) {
          matchedHost = h;
          break;
        }
      }

      if (!matchedHost) {
        return {
          ok: false,
          reason: "unregistered_origin",
          origin: parsed.origin,
          error: {
            kind: "host_boundary",
            code: "foreign_tab",
            message: `Unregistered Grid host origin: ${parsed.origin}`,
            tabId: parsed.tab_id,
          },
        };
      }

      const targetKey = hostKeyForConnection(matchedHost);
      if (targetKey !== hostKeyRef.current) {
        selectHost(targetKey);
      }
      if (!isConnReadyForFetch(matchedHost)) {
        return {
          ok: false,
          reason: "offline_host",
          origin: parsed.origin,
          error: {
            kind: "request_error",
            message: `${matchedHost.name ?? targetKey} is unavailable (${matchedHost.status})`,
            tabId: parsed.tab_id,
            hostId: matchedHost.durableHostId ?? matchedHost.hostId ?? undefined,
          },
        };
      }

      return resolveAndFocusTabOnKey(targetKey, matchedHost, parsed.tab_id);
    },
    [resolveAndFocusTabOnKey, selectHost],
  );

  // --- Creation ---

  const createSoloPageOnHost = useCallback(
    async (
      hostKeyOrId: string,
      tab: NewTabSpec,
      opts?: { title?: string; select?: boolean },
    ): Promise<{ page: PageV2; tab: TabV2 } | null> => {
      const target = findRegisteredHost(hostKeyOrId);
      if (!target || !isConnReadyForFetch(target)) return null;
      const targetKey = hostKeyForConnection(target);
      const useShellCreatePage =
        targetKey !== hostKeyRef.current &&
        target.mode === "bundled" &&
        Boolean(target.hostId) &&
        tab.kind === "terminal" &&
        canCreateShellHostPage();

      if (useShellCreatePage && target.hostId) {
        return enqueueHostTask(targetKey, async () => {
          try {
            const created = await createShellHostPage(target.hostId!, {
              tab: {
                kind: "terminal",
                ...(tab.title !== undefined ? { title: tab.title } : {}),
                ...(tab.terminal !== undefined ? { terminal: tab.terminal } : {}),
              },
              ...(opts?.title !== undefined ? { title: opts.title } : {}),
              ...(opts?.select !== undefined ? { select: opts.select } : {}),
            });
            if (!created.ok) {
              throw new GridV2ClientError(created.status, {
                error: created.error,
                ...(created.errorCode
                  ? {
                      code: created.errorCode as ConstructorParameters<
                        typeof GridV2ClientError
                      >[1]["code"],
                    }
                  : {}),
                ...(created.currentRev !== undefined
                  ? { current_rev: created.currentRev }
                  : {}),
              });
            }
            const workspaceDoc = created.workspace as WorkspaceDocV2;
            const nextSel =
              (created.selection as WorkspaceSelection | undefined) ??
              deriveWorkspaceSelection(workspaceDoc);
            commitDocUpdate(targetKey, workspaceDoc, nextSel);
            if (!created.switched && opts?.select !== false) {
              selectHost(targetKey);
            } else if (opts?.select === false) {
              await refreshHostByKey(targetKey, target);
            }
            return {
              page: created.page as PageV2,
              tab: created.tab as TabV2,
            };
          } catch (err) {
            await handleMutationError(targetKey, target, err);
            return null;
          }
        });
      }

      const res = await runMutationForHost(targetKey, target, async (doc, c) => {
        const out = await createGridV2Page(
          {
            expected_rev: doc.rev,
            ...(opts?.title !== undefined ? { title: opts.title } : {}),
            ...(opts?.select !== undefined ? { select: opts.select } : {}),
            tab,
          },
          c,
        );
        return {
          workspace: out.workspace,
          selection: out.selection,
          value: { page: out.page, tab: out.tab },
          reconcile: true,
        };
      });
      if (!res.ok) return null;
      if (opts?.select !== false && targetKey !== hostKeyRef.current) {
        selectHost(targetKey);
      }
      return res.value;
    },
    [
      commitDocUpdate,
      enqueueHostTask,
      findRegisteredHost,
      handleMutationError,
      refreshHostByKey,
      runMutationForHost,
      selectHost,
    ],
  );

  const createSoloPage = useCallback(
    async (
      tab: NewTabSpec,
      opts?: { title?: string; select?: boolean },
    ): Promise<{ page: PageV2; tab: TabV2 } | null> =>
      createSoloPageOnHost(hostKeyRef.current, tab, opts),
    [createSoloPageOnHost],
  );

  const createSoloTab = useCallback(
    async (
      tab: NewTabSpec,
      opts?: { pageTitle?: string; focus?: boolean },
    ): Promise<TabV2 | null> => {
      const res = await runHostMutation(async (doc, c) => {
        const out = await createGridV2SoloTab(doc.rev, tab, opts, c);
        return {
          workspace: out.workspace,
          selection: out.selection,
          value: out.tab,
          reconcile: true,
        };
      });
      return res.ok ? res.value : null;
    },
    [runHostMutation],
  );

  const createTopLeftTabOnHost = useCallback(
    async (
      hostKeyOrId: string,
      pageId: string,
      tab: NewTabSpec,
      opts?: { index?: number; focus?: boolean },
    ): Promise<TabV2 | null> => {
      const target = findRegisteredHost(hostKeyOrId);
      if (!target || !isConnReadyForFetch(target)) return null;
      const targetKey = hostKeyForConnection(target);
      const res = await runMutationForHost(targetKey, target, async (doc, c) => {
        const out = await createGridV2TopLeftTab(doc.rev, pageId, tab, opts, c);
        return {
          workspace: out.workspace,
          selection: out.selection,
          value: out.tab,
          reconcile: true,
        };
      });
      return res.ok ? res.value : null;
    },
    [findRegisteredHost, runMutationForHost],
  );

  const createTopLeftTab = useCallback(
    async (
      pageId: string,
      tab: NewTabSpec,
      opts?: { index?: number; focus?: boolean },
    ): Promise<TabV2 | null> =>
      createTopLeftTabOnHost(hostKeyRef.current, pageId, tab, opts),
    [createTopLeftTabOnHost],
  );

  const createFocusedTab = useCallback(
    async (
      pageId: string,
      tab: NewTabSpec,
      opts?: { index?: number; focus?: boolean },
    ): Promise<TabV2 | null> => {
      const res = await runHostMutation(async (doc, c) => {
        const out = await createGridV2FocusedTab(doc.rev, pageId, tab, opts, c);
        return {
          workspace: out.workspace,
          selection: out.selection,
          value: out.tab,
          reconcile: true,
        };
      });
      return res.ok ? res.value : null;
    },
    [runHostMutation],
  );

  const createTabInAnchorPane = useCallback(
    async (
      anchorTabId: string,
      tab: NewTabSpec,
      opts?: { index?: number; focus?: boolean },
    ): Promise<TabV2 | null> => {
      const res = await runHostMutation(async (doc, c) => {
        const out = await createGridV2AnchorPaneTab(doc.rev, anchorTabId, tab, opts, c);
        return {
          workspace: out.workspace,
          selection: out.selection,
          value: out.tab,
          reconcile: true,
        };
      });
      return res.ok ? res.value : null;
    },
    [runHostMutation],
  );

  // --- Split, Move, Layout, Update, Respawn ---

  const splitTab = useCallback(
    async (
      tabId: string,
      dir: SplitDir,
      tab: NewTabSpec,
      opts?: { side?: SplitSide; ratio?: number; focus?: boolean },
    ): Promise<TabV2 | null> => {
      const res = await runHostMutation(async (doc, c) => {
        const out = await splitGridV2Tab(
          tabId,
          {
            expected_rev: doc.rev,
            dir,
            ...(opts?.side !== undefined ? { side: opts.side } : {}),
            ...(opts?.ratio !== undefined ? { ratio: opts.ratio } : {}),
            ...(opts?.focus !== undefined ? { focus: opts.focus } : {}),
            tab,
          },
          c,
        );
        return {
          workspace: out.workspace,
          selection: out.selection,
          value: out.tab,
          reconcile: true,
        };
      });
      return res.ok ? res.value : null;
    },
    [runHostMutation],
  );

  const moveTabOnHost = useCallback(
    async (
      sourceHostIdOrKey: string,
      tabId: string,
      targetHostIdOrKey: string,
      target: TabMoveTarget,
      opts?: { focus?: boolean },
    ): Promise<MoveTabOutcome> => {
      const sourceConn = findRegisteredHost(sourceHostIdOrKey);
      const sourceKey = sourceConn ? hostKeyForConnection(sourceConn) : sourceHostIdOrKey;
      const sourceSlice = slicesRef.current[sourceKey];
      const sourceDoc = sourceSlice?.workspaceData?.workspace;
      const resolvedSourceId =
        sourceDoc?.host_id ?? sourceConn?.durableHostId ?? sourceConn?.hostId ?? sourceHostIdOrKey;
      const sourceHostName =
        sourceDoc?.name ?? sourceConn?.name ?? resolvedSourceId;

      const targetConn = findRegisteredHost(targetHostIdOrKey);
      const targetKey = targetConn ? hostKeyForConnection(targetConn) : targetHostIdOrKey;
      const targetDoc = slicesRef.current[targetKey]?.workspaceData?.workspace;
      const resolvedTargetId =
        targetDoc?.host_id ?? targetConn?.durableHostId ?? targetConn?.hostId ?? targetHostIdOrKey;

      if (resolvedSourceId !== resolvedTargetId || sourceKey !== targetKey) {
        const boundaryError: GridV2StateError = {
          kind: "host_boundary",
          code: "cross_host_move_forbidden",
          status: 422,
          message: `Tabs stay on ${sourceHostName}`,
          hostId: resolvedSourceId,
          targetHostId: resolvedTargetId,
          tabId,
        };
        updateHostSlice(sourceKey, (s) => ({ ...s, error: boundaryError }));
        toast?.addToast(boundaryError.message, "error");
        return { ok: false, error: boundaryError };
      }

      if (!sourceConn || !isConnReadyForFetch(sourceConn)) {
        const unavailableErr: GridV2StateError = {
          kind: "request_error",
          message: `${sourceHostName} is unavailable`,
          hostId: resolvedSourceId,
          tabId,
        };
        return { ok: false, error: unavailableErr };
      }

      const res = await runMutationForHost(sourceKey, sourceConn, async (doc, c) => {
        const out = await moveGridV2Tab(
          tabId,
          {
            expected_rev: doc.rev,
            target_host_id: doc.host_id,
            target,
            ...(opts?.focus !== undefined ? { focus: opts.focus } : {}),
          },
          c,
        );
        return {
          workspace: out.workspace,
          selection: out.selection,
          value: out,
          reconcile: true,
        };
      });
      if (!res.ok) return { ok: false, error: res.error };
      if (opts?.focus !== false && sourceKey !== hostKeyRef.current) {
        selectHost(sourceKey);
      }
      return { ok: true, response: res.value };
    },
    [findRegisteredHost, runMutationForHost, selectHost, toast, updateHostSlice],
  );

  const moveTab = useCallback(
    async (
      tabId: string,
      target: TabMoveTarget,
      opts?: { targetHostId?: string; focus?: boolean },
    ): Promise<MoveTabOutcome> => {
      const sourceKey = hostKeyRef.current;
      const sourceDoc = slicesRef.current[sourceKey]?.workspaceData?.workspace;
      const sourceHostId = sourceDoc?.host_id ?? connRef.current.hostId ?? sourceKey;
      return moveTabOnHost(
        sourceHostId,
        tabId,
        opts?.targetHostId ?? sourceHostId,
        target,
        { focus: opts?.focus },
      );
    },
    [moveTabOnHost],
  );

  const setSplitWeights = useCallback(
    async (pageId: string, path: number[], weights: number[]): Promise<boolean> => {
      const key = hostKeyRef.current;
      updateHostSlice(key, (s) => {
        const doc = s.workspaceData?.workspace;
        const page = doc?.pages[pageId];
        if (!doc || !page) return s;
        const nextPage: PageV2 = {
          ...page,
          layout: applyOptimisticSplitWeightsV2(page.layout, path, weights),
        };
        return {
          ...s,
          workspaceData: {
            ...s.workspaceData!,
            workspace: {
              ...doc,
              pages: { ...doc.pages, [pageId]: nextPage },
            },
          },
        };
      });
      const res = await runHostMutation(async (doc, c) => {
        const out = await setGridV2SplitWeights(
          pageId,
          { expected_rev: doc.rev, path, weights },
          c,
        );
        return { workspace: out.workspace, selection: out.selection, value: true };
      });
      return res.ok;
    },
    [runHostMutation, updateHostSlice],
  );

  const reorderPages = useCallback(
    async (pageOrder: string[]): Promise<boolean> => {
      const res = await runHostMutation(async (doc, c) => {
        const out = await reorderGridV2Pages(
          { expected_rev: doc.rev, page_order: pageOrder },
          c,
        );
        return { workspace: out.workspace, selection: out.selection, value: true };
      });
      return res.ok;
    },
    [runHostMutation],
  );

  const renamePageOnHost = useCallback(
    async (hostKeyOrId: string, pageId: string, title: string): Promise<boolean> => {
      const target = findRegisteredHost(hostKeyOrId);
      if (!target || !isConnReadyForFetch(target)) return false;
      const targetKey = hostKeyForConnection(target);
      const res = await runMutationForHost(targetKey, target, async (doc, c) => {
        const out = await updateGridV2Page(pageId, { expected_rev: doc.rev, title }, c);
        return { workspace: out.workspace, selection: out.selection, value: true };
      });
      return res.ok;
    },
    [findRegisteredHost, runMutationForHost],
  );

  const renamePage = useCallback(
    async (pageId: string, title: string): Promise<boolean> =>
      renamePageOnHost(hostKeyRef.current, pageId, title),
    [renamePageOnHost],
  );

  const renameTabOnHost = useCallback(
    async (hostKeyOrId: string, tabId: string, title: string): Promise<boolean> => {
      const target = findRegisteredHost(hostKeyOrId);
      if (!target || !isConnReadyForFetch(target)) return false;
      const targetKey = hostKeyForConnection(target);
      const res = await runMutationForHost(targetKey, target, async (doc, c) => {
        const out = await updateGridV2Tab(tabId, { expected_rev: doc.rev, title }, c);
        return { workspace: out.workspace, selection: out.selection, value: true };
      });
      return res.ok;
    },
    [findRegisteredHost, runMutationForHost],
  );

  const updateTab = useCallback(
    async (
      tabId: string,
      patch: Omit<UpdateTabReqV2, "expected_rev" | "op_id">,
    ): Promise<boolean> => {
      const res = await runHostMutation(async (doc, c) => {
        const out = await updateGridV2Tab(tabId, { ...patch, expected_rev: doc.rev }, c);
        return {
          workspace: out.workspace,
          selection: out.selection,
          value: true,
          reconcile: patch.webview_url !== undefined,
        };
      });
      return res.ok;
    },
    [runHostMutation],
  );

  const updateWorkspace = useCallback(
    async (patch: Omit<UpdateWorkspaceReqV2, "expected_rev" | "op_id">): Promise<boolean> => {
      const res = await runHostMutation(async (doc, c) => {
        const out = await updateGridV2Workspace({ ...patch, expected_rev: doc.rev }, c);
        return { workspace: out.workspace, selection: out.selection, value: true };
      });
      return res.ok;
    },
    [runHostMutation],
  );

  const respawnTab = useCallback(
    async (tabId: string, opts?: { cols?: number; rows?: number }): Promise<boolean> => {
      const res = await runHostMutation(async (doc, c) => {
        const out = await respawnGridV2Tab(
          tabId,
          { expected_rev: doc.rev, ...opts },
          c,
        );
        return {
          workspace: out.workspace,
          selection: out.selection,
          value: true,
          reconcile: true,
        };
      });
      return res.ok;
    },
    [runHostMutation],
  );

  const respawnTabsBatchOnHost = useCallback(
    async (
      hostKeyOrId: string,
      tabIds: string[],
      opts?: { resumeAgents?: boolean; cols?: number; rows?: number },
    ): Promise<RespawnTabsBatchOutcome> => {
      const target = findRegisteredHost(hostKeyOrId);
      if (!target || !isConnReadyForFetch(target)) {
        return {
          ok: false,
          error: {
            kind: "request_error",
            message: "Target host is unavailable",
          },
        };
      }
      const key = hostKeyForConnection(target);
      const res = await runMutationForHost(key, target, async (doc, c) => {
        const out = await respawnGridV2TabsBatch(
          {
            expected_rev: doc.rev,
            tab_ids: tabIds,
            ...(opts?.resumeAgents !== undefined ? { resume_agents: opts.resumeAgents } : {}),
            ...(opts?.cols !== undefined ? { cols: opts.cols } : {}),
            ...(opts?.rows !== undefined ? { rows: opts.rows } : {}),
          },
          c,
        );
        return {
          workspace: out.workspace,
          selection: out.selection,
          value: out,
          reconcile: true,
        };
      });
      if (!res.ok) {
        return {
          ok: false,
          error:
            slicesRef.current[key]?.error ?? {
              kind: "request_error",
              message: "Failed to respawn selected terminals",
            },
        };
      }
      return { ok: true, response: res.value };
    },
    [findRegisteredHost, runMutationForHost],
  );

  const getTabOperatorRoles = useCallback(
    (tabId: string): TabOperatorRoles => deriveTabOperatorRoles(workspace, tabId),
    [workspace],
  );

  const setHostOperator = useCallback(
    async (
      tabId: string,
      opts?: {
        expectedOperatorTabId?: string;
        handoffNote?: string;
        deliverHandoff?: boolean;
        hostKeyOrId?: string;
      },
    ): Promise<SetHostOperatorRespV2 | null> => {
      const target = opts?.hostKeyOrId
        ? findRegisteredHost(opts.hostKeyOrId)
        : connRef.current;
      if (!target || !isConnReadyForFetch(target)) return null;
      const key = hostKeyForConnection(target);
      const res = await runMutationForHost(key, target, async (doc, c) => {
        const out = await setGridV2HostOperator(
          {
            expected_rev: doc.rev,
            operator_tab_id: tabId,
            ...(opts?.expectedOperatorTabId !== undefined
              ? { expected_operator_tab_id: opts.expectedOperatorTabId }
              : {}),
            ...(opts?.handoffNote ? { handoff_note: opts.handoffNote } : {}),
            ...(opts?.deliverHandoff !== undefined
              ? { deliver_handoff: opts.deliverHandoff }
              : {}),
          },
          c,
        );
        return { workspace: out.workspace, selection: out.selection, value: out };
      });
      if (!res.ok) return null;
      const out = res.value;
      if (out.handoff_summary) {
        const statusMsg = out.handoff_summary.delivered
          ? "Host Operator handoff delivered"
          : "Host Operator promoted (summary ready to copy)";
        toast?.addToast(statusMsg, "info");
      } else if (tabId === "") {
        toast?.addToast("Cleared Host Operator role", "info");
      } else {
        toast?.addToast("Assigned Host Operator", "info");
      }
      return out;
    },
    [findRegisteredHost, runMutationForHost, toast],
  );

  const setPlanOperator = useCallback(
    async (
      planKey: string,
      tabId: string,
      opts?: {
        expectedOperatorTabId?: string;
        handoffNote?: string;
        deliverHandoff?: boolean;
        hostKeyOrId?: string;
      },
    ): Promise<PlanBindingMutationRespV2 | null> => {
      const target = opts?.hostKeyOrId
        ? findRegisteredHost(opts.hostKeyOrId)
        : connRef.current;
      if (!target || !isConnReadyForFetch(target)) return null;
      const key = hostKeyForConnection(target);
      const res = await runMutationForHost(key, target, async (doc, c) => {
        const out = await setPlanOperatorV2(
          {
            expected_rev: doc.rev,
            plan_key: planKey,
            operator_tab_id: tabId,
            ...(opts?.expectedOperatorTabId !== undefined
              ? { expected_operator_tab_id: opts.expectedOperatorTabId }
              : {}),
            ...(opts?.handoffNote ? { handoff_note: opts.handoffNote } : {}),
            ...(opts?.deliverHandoff !== undefined
              ? { deliver_handoff: opts.deliverHandoff }
              : {}),
          },
          c,
        );
        const nextDoc: WorkspaceDocV2 = {
          ...doc,
          rev: out.rev,
          plan_bindings: out.bindings,
        };
        return {
          workspace: nextDoc,
          selection: deriveWorkspaceSelection(nextDoc),
          value: out,
        };
      });
      if (!res.ok) return null;
      const out = res.value;
      if (out.handoff_summary) {
        const statusMsg = out.handoff_summary.delivered
          ? `Plan Operator (${planKey}) handoff delivered`
          : `Plan Operator (${planKey}) promoted (summary ready to copy)`;
        toast?.addToast(statusMsg, "info");
      } else if (tabId === "") {
        toast?.addToast(`Cleared Plan Operator for ${planKey}`, "info");
      } else {
        toast?.addToast(`Assigned Plan Operator for ${planKey}`, "info");
      }
      return out;
    },
    [findRegisteredHost, runMutationForHost, toast],
  );

  // --- Safe Close (no detach; active-work confirmation) ---

  const closeTabOnHost = useCallback(
    async (
      hostKeyOrId: string,
      tabId: string,
      opts?: { confirmActiveWork?: boolean },
    ): Promise<SafeCloseTabOutcome> => {
      const targetConn = findRegisteredHost(hostKeyOrId);
      if (!targetConn || !isConnReadyForFetch(targetConn)) {
        return {
          status: "error",
          error: {
            kind: "request_error",
            message: `${targetConn?.name ?? hostKeyOrId} is unavailable`,
          },
        };
      }
      const key = hostKeyForConnection(targetConn);
      return enqueueHostTask(key, async () => {
        const slice = slicesRef.current[key];
        const doc = slice?.workspaceData?.workspace;
        if (!doc) {
          return {
            status: "error",
            error: { kind: "request_error", message: "Workspace not loaded" },
          };
        }
        const tab = doc.tabs[tabId];
        const rec = slice?.workspaceData?.tabs?.[tabId];
        const confirmActiveWork = Boolean(opts?.confirmActiveWork);
        const hostName = doc.name || targetConn.name || doc.host_id;
        const roles = deriveTabOperatorRoles(doc, tabId);
        const operatorPlanKeys = roles.operatorPlanKeys;
        const isOperator = roles.isOperator;
        const isHostOperator = roles.isHostOperator;
        const cwd = rec?.terminal?.cwd ?? tab?.terminal?.spawn?.cwd;
        const command =
          rec?.terminal?.foreground_comm ??
          rec?.terminal?.argv?.[0] ??
          tab?.terminal?.spawn?.argv?.[0];

        const tabDisplayTitle = tab ? resolveTabDisplayTitle(tab, rec) : tabId;
        if (tab?.kind === "terminal" && rec?.terminal?.active_work && !confirmActiveWork) {
          const confirmation: Extract<PendingCloseConfirmation, { kind: "tab" }> = {
            kind: "tab",
            tabId,
            title: tabDisplayTitle,
            hostId: doc.host_id,
            hostName,
            ...(cwd ? { cwd } : {}),
            ...(command ? { command } : {}),
            isOperator,
            isHostOperator,
            operatorPlanKeys,
            reason: `Terminal "${tabDisplayTitle}" has active work. Confirm to terminate.`,
          };
          updateHostSlice(key, (s) => ({ ...s, pendingCloseConfirmation: confirmation }));
          return { status: "confirmation_required", confirmation };
        }

        try {
          const out = await closeGridV2Tab(
            tabId,
            {
              expected_rev: doc.rev,
              ...(confirmActiveWork ? { confirm_active_work: true } : {}),
            },
            targetConn,
          );
          updateHostSlice(key, (s) => ({
            ...s,
            pendingCloseConfirmation: null,
            maximizedTabId: s.maximizedTabId === tabId ? null : s.maximizedTabId,
          }));
          commitDocUpdate(key, out.workspace, out.selection);
          await refreshHostByKey(key, targetConn);
          return {
            status: "closed",
            closedTabId: out.closed_tab_id,
            closedPageId: out.closed_page_id,
            bindingCleanup: out.binding_cleanup,
          };
        } catch (err) {
          if (err instanceof GridV2ClientError && err.isActiveWorkConfirmationRequired()) {
            const confirmation: Extract<PendingCloseConfirmation, { kind: "tab" }> = {
              kind: "tab",
              tabId,
              title: tabDisplayTitle,
              hostId: doc.host_id,
              hostName,
              ...(cwd ? { cwd } : {}),
              ...(command ? { command } : {}),
              isOperator,
              isHostOperator,
              operatorPlanKeys,
              reason: err.message,
            };
            updateHostSlice(key, (s) => ({ ...s, pendingCloseConfirmation: confirmation }));
            return { status: "confirmation_required", confirmation };
          }
          const classified = await handleMutationError(key, targetConn, err);
          return { status: "error", error: classified };
        }
      });
    },
    [
      commitDocUpdate,
      enqueueHostTask,
      findRegisteredHost,
      handleMutationError,
      refreshHostByKey,
      updateHostSlice,
    ],
  );

  const closeTab = useCallback(
    async (
      tabId: string,
      opts?: { confirmActiveWork?: boolean },
    ): Promise<SafeCloseTabOutcome> =>
      closeTabOnHost(hostKeyRef.current, tabId, opts),
    [closeTabOnHost],
  );

  const closePageOnHost = useCallback(
    async (
      hostKeyOrId: string,
      pageId: string,
      opts?: { confirmActiveWork?: boolean },
    ): Promise<SafeClosePageOutcome> => {
      const targetConn = findRegisteredHost(hostKeyOrId);
      if (!targetConn || !isConnReadyForFetch(targetConn)) {
        return {
          status: "error",
          error: {
            kind: "request_error",
            message: `${targetConn?.name ?? hostKeyOrId} is unavailable`,
          },
        };
      }
      const key = hostKeyForConnection(targetConn);
      return enqueueHostTask(key, async () => {
        const slice = slicesRef.current[key];
        const doc = slice?.workspaceData?.workspace;
        if (!doc) {
          return {
            status: "error",
            error: { kind: "request_error", message: "Workspace not loaded" },
          };
        }
        const page = doc.pages[pageId];
        const confirmActiveWork = Boolean(opts?.confirmActiveWork);
        const hostName = doc.name || targetConn.name || doc.host_id;
        const buildActiveTabMeta = (id: string) => {
          const t = doc.tabs[id];
          const r = slice?.workspaceData?.tabs?.[id];
          const roles = deriveTabOperatorRoles(doc, id);
          const cwd = r?.terminal?.cwd ?? t?.terminal?.spawn?.cwd;
          const command =
            r?.terminal?.foreground_comm ??
            r?.terminal?.argv?.[0] ??
            t?.terminal?.spawn?.argv?.[0];
          return {
            tabId: id,
            title: t ? resolveTabDisplayTitle(t, r) : id,
            ...(cwd ? { cwd } : {}),
            ...(command ? { command } : {}),
            isOperator: roles.isOperator,
            isHostOperator: roles.isHostOperator,
            operatorPlanKeys: roles.operatorPlanKeys,
          };
        };

        const pageDisplayTitle = page
          ? resolvePageDisplayTitle(page, doc, slice?.workspaceData?.tabs)
          : pageId;
        if (page && !confirmActiveWork) {
          const activeTabIds = collectPageTabIds(page).filter(
            (id) =>
              doc.tabs[id]?.kind === "terminal" &&
              slice?.workspaceData?.tabs?.[id]?.terminal?.active_work === true,
          );
          if (activeTabIds.length > 0) {
            const confirmation: Extract<PendingCloseConfirmation, { kind: "page" }> = {
              kind: "page",
              pageId,
              title: pageDisplayTitle,
              hostId: doc.host_id,
              hostName,
              activeTabIds,
              activeTabs: activeTabIds.map(buildActiveTabMeta),
              reason: `Page "${pageDisplayTitle}" has ${activeTabIds.length} active terminal(s). Confirm to terminate.`,
            };
            updateHostSlice(key, (s) => ({ ...s, pendingCloseConfirmation: confirmation }));
            return { status: "confirmation_required", confirmation };
          }
        }

        try {
          const out = await closeGridV2Page(
            pageId,
            {
              expected_rev: doc.rev,
              ...(confirmActiveWork ? { confirm_active_work: true } : {}),
            },
            targetConn,
          );
          updateHostSlice(key, (s) => ({
            ...s,
            pendingCloseConfirmation: null,
            maximizedTabId: null,
          }));
          commitDocUpdate(key, out.workspace, out.selection);
          await refreshHostByKey(key, targetConn);
          return {
            status: "closed",
            closedPageId: out.closed_page_id,
            closedTabIds: out.closed_tab_ids,
            bindingCleanup: out.binding_cleanup,
          };
        } catch (err) {
          if (err instanceof GridV2ClientError && err.isActiveWorkConfirmationRequired()) {
            const ids = err.tabId ? [err.tabId] : [];
            const confirmation: Extract<PendingCloseConfirmation, { kind: "page" }> = {
              kind: "page",
              pageId,
              title: pageDisplayTitle,
              hostId: doc.host_id,
              hostName,
              activeTabIds: ids,
              activeTabs: ids.map(buildActiveTabMeta),
              reason: err.message,
            };
            updateHostSlice(key, (s) => ({ ...s, pendingCloseConfirmation: confirmation }));
            return { status: "confirmation_required", confirmation };
          }
          const classified = await handleMutationError(key, targetConn, err);
          return { status: "error", error: classified };
        }
      });
    },
    [
      commitDocUpdate,
      enqueueHostTask,
      findRegisteredHost,
      handleMutationError,
      refreshHostByKey,
      updateHostSlice,
    ],
  );

  const closePage = useCallback(
    async (
      pageId: string,
      opts?: { confirmActiveWork?: boolean },
    ): Promise<SafeClosePageOutcome> =>
      closePageOnHost(hostKeyRef.current, pageId, opts),
    [closePageOnHost],
  );

  const confirmPendingClose = useCallback(async () => {
    const pending = slicesRef.current[hostKeyRef.current]?.pendingCloseConfirmation;
    if (!pending) return null;
    if (pending.kind === "tab") {
      return closeTab(pending.tabId, { confirmActiveWork: true });
    }
    return closePage(pending.pageId, { confirmActiveWork: true });
  }, [closePage, closeTab]);

  const cancelPendingClose = useCallback(() => {
    updateHostSlice(hostKeyRef.current, (s) => ({
      ...s,
      pendingCloseConfirmation: null,
    }));
  }, [updateHostSlice]);

  const clearError = useCallback(() => {
    updateHostSlice(hostKeyRef.current, (s) => ({
      ...s,
      error: null,
      lastSyncNotice: null,
    }));
  }, [updateHostSlice]);

  const setMaximizedTabId = useCallback(
    (tabId: string | null) => {
      updateHostSlice(hostKeyRef.current, (s) => ({ ...s, maximizedTabId: tabId }));
    },
    [updateHostSlice],
  );

  const toggleMaximizeTab = useCallback(
    (tabId?: string | null) => {
      const target = tabId ?? selection.focused_tab_id ?? null;
      if (!target) return;
      updateHostSlice(hostKeyRef.current, (s) => ({
        ...s,
        maximizedTabId: s.maximizedTabId === target ? null : target,
      }));
    },
    [selection.focused_tab_id, updateHostSlice],
  );

  const getTabAddress = useCallback(
    (tabId: string): GridV2TabAddressView | null => {
      const tab = workspace?.tabs[tabId];
      if (!tab) return null;
      return gridV2TabAddressView(tab);
    },
    [workspace],
  );

  const getLiveSnapshot = useCallback((): GridV2LiveSnapshot => {
    const key = hostKeyRef.current;
    const liveSlice = slicesRef.current[key];
    const liveData = liveSlice?.workspaceData ?? null;
    const liveDoc = liveData?.workspace ?? null;
    const liveSelection =
      liveData?.selection ??
      (liveDoc ? deriveWorkspaceSelection(liveDoc) : EMPTY_SELECTION);
    return {
      hostKey: key,
      hostId: liveDoc?.host_id ?? null,
      connection: connRef.current,
      workspace: liveDoc,
      selection: liveSelection,
      reconciledTabs: liveData?.tabs ?? {},
    };
  }, []);

  const value = useMemo<GridV2WorkspaceContextValue>(
    () => ({
      hostKey,
      hostId: workspace?.host_id ?? conn.durableHostId ?? conn.hostId ?? null,
      hosts: hostEntries,
      workspaceData,
      workspace,
      engine: workspaceData?.engine ?? null,
      loading: isZeroHostMode ? false : currentSlice.loading,
      mutating: currentSlice.mutatingCount > 0,
      error: currentSlice.error,
      lastSyncNotice: currentSlice.lastSyncNotice,
      selection,
      pages,
      selectedPage,
      focusedTab,
      visibleTabs,
      reconciledTabs,
      maximizedTabId: currentSlice.maximizedTabId,
      pendingCloseConfirmation: currentSlice.pendingCloseConfirmation,
      dismissedUnreadKeys,
      refreshWorkspace,
      clearError,
      selectHost,
      selectHostPage,
      selectHostTab,
      selectPage,
      selectTab,
      resolveAndFocusTab,
      resolveAndFocusTabUrl,
      createSoloPage,
      createSoloPageOnHost,
      createSoloTab,
      createTopLeftTab,
      createTopLeftTabOnHost,
      createFocusedTab,
      createTabInAnchorPane,
      splitTab,
      moveTab,
      moveTabOnHost,
      setSplitWeights,
      reorderPages,
      renamePage,
      renamePageOnHost,
      renameTabOnHost,
      updateTab,
      updateWorkspace,
      respawnTab,
      respawnTabsBatchOnHost,
      getTabOperatorRoles,
      setHostOperator,
      setPlanOperator,
      closeTab,
      closeTabOnHost,
      closePage,
      closePageOnHost,
      confirmPendingClose,
      cancelPendingClose,
      setMaximizedTabId,
      toggleMaximizeTab,
      getTabAddress,
      getLiveSnapshot,
    }),
    [
      hostKey,
      workspace?.host_id,
      conn.durableHostId,
      conn.hostId,
      hostEntries,
      workspaceData,
      workspace,
      currentSlice.loading,
      currentSlice.mutatingCount,
      currentSlice.error,
      currentSlice.lastSyncNotice,
      currentSlice.maximizedTabId,
      currentSlice.pendingCloseConfirmation,
      selection,
      pages,
      selectedPage,
      focusedTab,
      visibleTabs,
      reconciledTabs,
      dismissedUnreadKeys,
      refreshWorkspace,
      clearError,
      selectHost,
      selectHostPage,
      selectHostTab,
      selectPage,
      selectTab,
      resolveAndFocusTab,
      resolveAndFocusTabUrl,
      createSoloPage,
      createSoloPageOnHost,
      createSoloTab,
      createTopLeftTab,
      createTopLeftTabOnHost,
      createFocusedTab,
      createTabInAnchorPane,
      splitTab,
      moveTab,
      moveTabOnHost,
      setSplitWeights,
      reorderPages,
      renamePage,
      renamePageOnHost,
      renameTabOnHost,
      updateTab,
      updateWorkspace,
      respawnTab,
      respawnTabsBatchOnHost,
      getTabOperatorRoles,
      setHostOperator,
      setPlanOperator,
      closeTab,
      closeTabOnHost,
      closePage,
      closePageOnHost,
      confirmPendingClose,
      cancelPendingClose,
      setMaximizedTabId,
      toggleMaximizeTab,
      getTabAddress,
      getLiveSnapshot,
    ],
  );

  return (
    <GridV2WorkspaceContext.Provider value={value}>{children}</GridV2WorkspaceContext.Provider>
  );
}

export function useGridV2Workspace(): GridV2WorkspaceContextValue {
  const ctx = useContext(GridV2WorkspaceContext);
  if (!ctx) {
    throw new Error("useGridV2Workspace must be used within GridV2WorkspaceProvider");
  }
  return ctx;
}

export function useOptionalGridV2Workspace(): GridV2WorkspaceContextValue | null {
  return useContext(GridV2WorkspaceContext);
}
