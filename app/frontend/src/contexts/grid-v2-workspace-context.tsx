/**
 * Host-scoped React state provider for Grid Pages API v2 (`SHL-205`).
 *
 * Clean-break singleton-Workspace-per-host state (`Host/Workspace -> Page ->
 * internal Pane -> Tab`):
 * - Maintains independent per-host state slices keyed by host scope so
 *   switching hosts preserves each host's selected Page, focused Tab, visible
 *   Tabs, and pending confirmations without cross-host leakage or stale
 *   in-flight overwrites.
 * - Serializes mutations per host so rapid actions never self-conflict on CAS
 *   `expected_rev`.
 * - Exposes only public IDs (`host_<12>`, `pg_<12>`, `tab_<12>`); internal
 *   `pane_<ULID>` IDs never cross the context API boundary.
 * - Provides solo, top-left, focused, and anchor-pane creation, live splits,
 *   same-host moves with cross-host refusal, safe close with active-work
 *   confirmation, and server-formatted Tab addresses with bare-ID fallback.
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
  respawnGridV2Tab,
  selectGridV2Workspace,
  setGridV2SplitWeights,
  splitGridV2Tab,
  updateGridV2Page,
  updateGridV2Tab,
  updateGridV2Workspace,
} from "@/api/grid-v2-client";
import { useOptionalToast } from "@/components/toast";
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
  useHostConnection,
  type HostConnection,
} from "@/lib/host-connection";
import { reportShellGridV2State, reportShellGridV2TabAddress } from "@/lib/shell-grid-v2";
import {
  deriveWorkspaceSelection,
  type DaemonHealthV2,
  type GridV2ErrorCode,
  type MoveTabRespV2,
  type NewTabSpec,
  type PageV2,
  type ReconciledTabV2,
  type ReconciledWorkspaceV2,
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
      reason: string;
    }
  | {
      kind: "page";
      pageId: string;
      title: string;
      activeTabIds: string[];
      reason: string;
    };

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

interface HostWorkspaceSlice {
  workspaceData: ReconciledWorkspaceV2 | null;
  loading: boolean;
  mutatingCount: number;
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
    error: null,
    lastSyncNotice: null,
    maximizedTabId: null,
    pendingCloseConfirmation: null,
  };
}

const EMPTY_SELECTION: WorkspaceSelection = { visible_tab_ids: [] };

function classifyV2Error(err: unknown): GridV2StateError {
  if (err instanceof GridV2ClientError) {
    let kind: GridV2ErrorKind = "request_error";
    if (err.isRevConflict()) kind = "rev_conflict";
    else if (err.isVersionIncompatible()) kind = "incompatible_version";
    else if (err.isStoreCorrupt()) kind = "store_corrupt";
    else if (err.isCrossHostMoveForbidden() || err.code === "foreign_tab") kind = "host_boundary";
    else if (err.isRetiredTab()) kind = "retired_tab";
    else if (err.code === "engine_unavailable") kind = "engine_unavailable";
    else if (err.code === "idempotency_conflict") kind = "idempotency_conflict";

    return {
      kind,
      code: err.code,
      status: err.status,
      message: err.message,
      path: err.path,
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

export interface GridV2WorkspaceContextValue {
  /** Active host scope key (isolated per host). */
  hostKey: string;
  /** Durable server `host_<12>` identity when loaded. */
  hostId: string | null;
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

  refreshWorkspace: () => Promise<ReconciledWorkspaceV2 | null>;
  clearError: () => void;

  // Selection
  selectPage: (pageId: string) => Promise<boolean>;
  selectTab: (tabId: string) => Promise<boolean>;

  // Creation (solo, top-left, focused, anchor-pane)
  createSoloPage: (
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
  setSplitWeights: (pageId: string, path: number[], weights: number[]) => Promise<boolean>;
  reorderPages: (pageOrder: string[]) => Promise<boolean>;
  renamePage: (pageId: string, title: string) => Promise<boolean>;
  updateTab: (
    tabId: string,
    patch: Omit<UpdateTabReqV2, "expected_rev" | "op_id">,
  ) => Promise<boolean>;
  updateWorkspace: (
    patch: Omit<UpdateWorkspaceReqV2, "expected_rev" | "op_id">,
  ) => Promise<boolean>;
  respawnTab: (tabId: string, opts?: { cols?: number; rows?: number }) => Promise<boolean>;

  // Safe Close (explicit close only, active-work confirmation)
  closeTab: (tabId: string, opts?: { confirmActiveWork?: boolean }) => Promise<SafeCloseTabOutcome>;
  closePage: (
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
}

const GridV2WorkspaceContext = createContext<GridV2WorkspaceContextValue | null>(null);

export interface GridV2WorkspaceProviderProps {
  /**
   * Optional explicit `HostConnection` override for multi-host shells and
   * isolated tests. Defaults to the global active `useHostConnection()`.
   */
  connection?: HostConnection;
  children: ReactNode;
}

export function GridV2WorkspaceProvider({
  connection: connectionOverride,
  children,
}: GridV2WorkspaceProviderProps) {
  const toast = useOptionalToast();
  const activeConn = useHostConnection();
  const conn = connectionOverride ?? activeConn;
  const hostKey = hostKeyForConnection(conn);
  const hostReady = conn.mode !== "bundled" || conn.status === "connected";

  const [slices, setSlices] = useState<Record<string, HostWorkspaceSlice>>({});
  const slicesRef = useRef<Record<string, HostWorkspaceSlice>>({});
  slicesRef.current = slices;

  const connRef = useRef(conn);
  connRef.current = conn;
  const hostKeyRef = useRef(hostKey);
  hostKeyRef.current = hostKey;

  // Per-host serialized mutation queues & fetch generation counters.
  const queuesRef = useRef<Map<string, Promise<unknown>>>(new Map());
  const fetchGenRef = useRef<Map<string, number>>(new Map());

  const updateHostSlice = useCallback(
    (key: string, updater: (prev: HostWorkspaceSlice) => HostWorkspaceSlice) => {
      setSlices((prevMap) => {
        const prevSlice = prevMap[key] ?? emptySlice();
        const nextSlice = updater(prevSlice);
        const nextMap = { ...prevMap, [key]: nextSlice };
        slicesRef.current = nextMap;
        return nextMap;
      });
    },
    [],
  );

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
    ): Promise<ReconciledWorkspaceV2 | null> => {
      const targetReady = targetConn.mode !== "bundled" || targetConn.status === "connected";
      if (!targetReady) {
        updateHostSlice(key, (s) => ({ ...s, loading: false }));
        return null;
      }

      const gen = (fetchGenRef.current.get(key) ?? 0) + 1;
      fetchGenRef.current.set(key, gen);

      updateHostSlice(key, (s) => ({
        ...s,
        loading: s.workspaceData === null,
      }));

      try {
        const next = await fetchGridV2Workspace(targetConn);
        // Ignore stale in-flight response if a newer fetch for this host started.
        if (fetchGenRef.current.get(key) !== gen) {
          return slicesRef.current[key]?.workspaceData ?? null;
        }
        const normalized: ReconciledWorkspaceV2 =
          next.workspace && !next.selection
            ? { ...next, selection: deriveWorkspaceSelection(next.workspace) }
            : next;

        updateHostSlice(key, (s) => ({
          ...s,
          workspaceData: normalized,
          loading: false,
          error:
            normalized.store_state === "corrupt"
              ? {
                  kind: "store_corrupt",
                  code: "store_corrupt",
                  message: normalized.error || "Grid store is corrupt",
                }
              : null,
        }));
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

  // Initial load & host switch refresh (preserving other hosts' cached slices).
  useEffect(() => {
    if (!hostReady) {
      updateHostSlice(hostKey, (s) => ({ ...s, loading: false }));
      return;
    }
    void refreshHostByKey(hostKey, conn);
  }, [hostKey, hostReady, conn.origin, conn.hostId, conn.status, refreshHostByKey, updateHostSlice]);

  const currentSlice = slices[hostKey] ?? emptySlice();
  const workspaceData = currentSlice.workspaceData;
  const workspace = workspaceData?.workspace ?? null;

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
    ): Promise<{ ok: true; value: T } | { ok: false; error: GridV2StateError }> => {
      const key = hostKeyRef.current;
      const targetConn = connRef.current;
      return enqueueHostTask(key, async () => {
        const doc = slicesRef.current[key]?.workspaceData?.workspace;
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
    [commitDocUpdate, enqueueHostTask, handleMutationError, refreshHostByKey],
  );

  // --- Selection ---

  const selectPage = useCallback(
    async (pageId: string): Promise<boolean> => {
      const key = hostKeyRef.current;
      updateHostSlice(key, (s) => {
        const doc = s.workspaceData?.workspace;
        if (!doc || !doc.pages[pageId]) return s;
        const nextDoc: WorkspaceDocV2 = { ...doc, selected_page_id: pageId };
        return {
          ...s,
          maximizedTabId: null,
          workspaceData: {
            ...s.workspaceData!,
            workspace: nextDoc,
            selection: deriveWorkspaceSelection(nextDoc),
          },
        };
      });
      const res = await runHostMutation(async (doc, c) => {
        const out = await selectGridV2Workspace(
          { expected_rev: doc.rev, page_id: pageId },
          c,
        );
        return { workspace: out.workspace, selection: out.selection, value: true };
      });
      return res.ok;
    },
    [runHostMutation, updateHostSlice],
  );

  const selectTab = useCallback(
    async (tabId: string): Promise<boolean> => {
      const key = hostKeyRef.current;
      updateHostSlice(key, (s) => {
        const doc = s.workspaceData?.workspace;
        const tab = doc?.tabs[tabId];
        if (!doc || !tab) return s;
        const page = doc.pages[tab.page_id];
        if (!page) return s;
        const nextPage: PageV2 = {
          ...page,
          focused_tab_id: tabId,
          layout: applyOptimisticSelectTabV2(page.layout, tabId),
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
      const res = await runHostMutation(async (doc, c) => {
        const out = await selectGridV2Workspace(
          { expected_rev: doc.rev, tab_id: tabId },
          c,
        );
        return { workspace: out.workspace, selection: out.selection, value: true };
      });
      return res.ok;
    },
    [runHostMutation, updateHostSlice],
  );

  // --- Creation ---

  const createSoloPage = useCallback(
    async (
      tab: NewTabSpec,
      opts?: { title?: string; select?: boolean },
    ): Promise<{ page: PageV2; tab: TabV2 } | null> => {
      const res = await runHostMutation(async (doc, c) => {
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
      return res.ok ? res.value : null;
    },
    [runHostMutation],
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

  const createTopLeftTab = useCallback(
    async (
      pageId: string,
      tab: NewTabSpec,
      opts?: { index?: number; focus?: boolean },
    ): Promise<TabV2 | null> => {
      const res = await runHostMutation(async (doc, c) => {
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
    [runHostMutation],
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

  const moveTab = useCallback(
    async (
      tabId: string,
      target: TabMoveTarget,
      opts?: { targetHostId?: string; focus?: boolean },
    ): Promise<MoveTabOutcome> => {
      const key = hostKeyRef.current;
      const curDoc = slicesRef.current[key]?.workspaceData?.workspace;
      if (opts?.targetHostId && curDoc && opts.targetHostId !== curDoc.host_id) {
        const hostName = curDoc.name || curDoc.host_id;
        const boundaryError: GridV2StateError = {
          kind: "host_boundary",
          code: "cross_host_move_forbidden",
          status: 422,
          message: `Tabs stay on ${hostName}: cannot move ${tabId} to ${opts.targetHostId}`,
          hostId: curDoc.host_id,
          targetHostId: opts.targetHostId,
          tabId,
        };
        updateHostSlice(key, (s) => ({ ...s, error: boundaryError }));
        toast?.addToast(boundaryError.message, "error");
        return { ok: false, error: boundaryError };
      }

      const res = await runHostMutation(async (doc, c) => {
        const out = await moveGridV2Tab(
          tabId,
          {
            expected_rev: doc.rev,
            ...(opts?.targetHostId ? { target_host_id: opts.targetHostId } : {}),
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
      return { ok: true, response: res.value };
    },
    [runHostMutation, toast, updateHostSlice],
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

  const renamePage = useCallback(
    async (pageId: string, title: string): Promise<boolean> => {
      const res = await runHostMutation(async (doc, c) => {
        const out = await updateGridV2Page(pageId, { expected_rev: doc.rev, title }, c);
        return { workspace: out.workspace, selection: out.selection, value: true };
      });
      return res.ok;
    },
    [runHostMutation],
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

  // --- Safe Close (no detach; active-work confirmation) ---

  const closeTab = useCallback(
    async (
      tabId: string,
      opts?: { confirmActiveWork?: boolean },
    ): Promise<SafeCloseTabOutcome> => {
      const key = hostKeyRef.current;
      const targetConn = connRef.current;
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

        if (tab?.kind === "terminal" && rec?.terminal?.active_work && !confirmActiveWork) {
          const confirmation: Extract<PendingCloseConfirmation, { kind: "tab" }> = {
            kind: "tab",
            tabId,
            title: tab.title,
            reason: `Terminal "${tab.title}" has active work. Confirm to terminate.`,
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
              title: tab?.title ?? tabId,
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
    [commitDocUpdate, enqueueHostTask, handleMutationError, refreshHostByKey, updateHostSlice],
  );

  const closePage = useCallback(
    async (
      pageId: string,
      opts?: { confirmActiveWork?: boolean },
    ): Promise<SafeClosePageOutcome> => {
      const key = hostKeyRef.current;
      const targetConn = connRef.current;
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
              title: page.title,
              activeTabIds,
              reason: `Page "${page.title}" has ${activeTabIds.length} active terminal(s). Confirm to terminate.`,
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
            const confirmation: Extract<PendingCloseConfirmation, { kind: "page" }> = {
              kind: "page",
              pageId,
              title: page?.title ?? pageId,
              activeTabIds: err.tabId ? [err.tabId] : [],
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
    [commitDocUpdate, enqueueHostTask, handleMutationError, refreshHostByKey, updateHostSlice],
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

  const value = useMemo<GridV2WorkspaceContextValue>(
    () => ({
      hostKey,
      hostId: workspace?.host_id ?? null,
      workspaceData,
      workspace,
      engine: workspaceData?.engine ?? null,
      loading: currentSlice.loading,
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
      refreshWorkspace,
      clearError,
      selectPage,
      selectTab,
      createSoloPage,
      createSoloTab,
      createTopLeftTab,
      createFocusedTab,
      createTabInAnchorPane,
      splitTab,
      moveTab,
      setSplitWeights,
      reorderPages,
      renamePage,
      updateTab,
      updateWorkspace,
      respawnTab,
      closeTab,
      closePage,
      confirmPendingClose,
      cancelPendingClose,
      setMaximizedTabId,
      toggleMaximizeTab,
      getTabAddress,
    }),
    [
      hostKey,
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
      refreshWorkspace,
      clearError,
      selectPage,
      selectTab,
      createSoloPage,
      createSoloTab,
      createTopLeftTab,
      createFocusedTab,
      createTabInAnchorPane,
      splitTab,
      moveTab,
      setSplitWeights,
      reorderPages,
      renamePage,
      updateTab,
      updateWorkspace,
      respawnTab,
      closeTab,
      closePage,
      confirmPendingClose,
      cancelPendingClose,
      setMaximizedTabId,
      toggleMaximizeTab,
      getTabAddress,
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
