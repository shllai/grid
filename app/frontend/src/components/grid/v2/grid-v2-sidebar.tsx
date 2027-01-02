/**
 * Multi-host Grid Pages sidebar.
 *
 * Renders:
 * - Collapsible Workspace sections for every registered host (with Local /
 *   latency ms / explicit offline/unavailable state and host `+` solo Page
 *   button). Selecting any Page or Tab under another host switches hosts in
 *   one action while preserving the outgoing host's layout and selection.
 * - Solo Pages as flat rows and multi-Tab Pages as collapsible groups with
 *   collapsed-only status rollup (`waiting` > `failed` > `working`, PR chip,
 *   Tab count, unread pip — hidden when expanded).
 * - Independent status channels (`StatusDot`, Operator headset, inline PR
 *   chip, right-aligned unread pip, `current` vs `lit` split posture).
 * - Shared `application/x-grid-tab+json` drag-and-drop destinations with live
 *   state Page resolution and `"Tabs stay on <host>"` cross-host refusal.
 * - Lower `PlansSection` + `Host overview` / `Settings` links.
 */

import {
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type DragEvent,
} from "react";
import { useOptionalShellHosts } from "@/components/desktop-shell/shell-hosts-context";
import { GearIcon, PlusIcon } from "@/components/sidebar/icons";
import { PlansSection } from "@/components/sidebar/plans-section";
import { useOptionalToast } from "@/components/toast";
import { useOptionalClientTabs } from "@/contexts/client-tabs-context";
import {
  formatHostStatusLabel,
  isLoopbackHostConnection,
  useOptionalGridV2Workspace,
  type GridV2HostEntry,
} from "@/contexts/grid-v2-workspace-context";
import { usePlanQueue } from "@/contexts/plan-context";
import { SettingsDialogContext, useSettingsDialog } from "@/contexts/settings-dialog-context";
import {
  hostKeyForConnection,
  toWsOrigin,
  useHostConnection,
  type HostConnection,
} from "@/lib/host-connection";
import { switchShellHostEntry } from "@/lib/shell";
import {
  resolvePageDisplayTitle,
  resolveTabDisplayTitle,
} from "@/lib/grid-v2-display-name";
import {
  clearActiveGridTabDrag,
  formatNewPageDropHint,
  hasGridTabDragPayload,
  readGridTabDragPayload,
  readGridTabDragPreview,
  resolveGridTabDrop,
  type GridTabDragPayload,
  type GridTabDropTargetSpec,
} from "@/lib/grid-v2-tab-drag";
import {
  gridV2PageToSidebarModel,
  type GridV2IssuePrMeta,
  type GridV2PlanIssueLookup,
  type GridV2SidebarPageModel,
} from "@/lib/grid-v2-view-adapters";
import { SETTINGS_PLACES } from "@/lib/settings-address";
import {
  countLostTerminals,
  deriveWorkspaceSelection,
  type NewTabSpec,
  type PageV2,
  type ReconciledWorkspaceV2,
  type TabMoveTarget,
} from "@/types/grid-v2";
import {
  ChevronIcon,
  GridV2PageGroup,
  GridV2TabRow,
  type SidebarRowCallbacks,
} from "./grid-v2-sidebar-rows";

const WS_FOLD_KEY_PREFIX = "grid-v2-ws-fold:";
const PAGE_EXPANDED_KEY_PREFIX = "grid-v2-page-expanded:";

function readStoredBool(key: string, fallback: boolean): boolean {
  try {
    const raw = typeof localStorage !== "undefined" ? localStorage.getItem(key) : null;
    if (raw === "true") return true;
    if (raw === "false") return false;
  } catch {
    // Ignore storage errors
  }
  return fallback;
}

function writeStoredBool(key: string, value: boolean): void {
  try {
    if (typeof localStorage !== "undefined") {
      localStorage.setItem(key, String(value));
    }
  } catch {
    // Ignore storage errors
  }
}

function LaptopIcon({ size = 14, className = "" }: { size?: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={className}
    >
      <path d="M18 5a2 2 0 0 1 2 2v8.526a2 2 0 0 0 .212.897l1.068 2.127a1 1 0 0 1-.9 1.45H3.62a1 1 0 0 1-.9-1.45l1.068-2.127A2 2 0 0 0 4 15.526V7a2 2 0 0 1 2-2z" />
      <path d="M20.054 15.987H3.946" />
    </svg>
  );
}

function ServerIcon({ size = 14, className = "" }: { size?: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={className}
    >
      <rect width="20" height="8" x="2" y="2" rx="2" ry="2" />
      <rect width="20" height="8" x="2" y="14" rx="2" ry="2" />
      <line x1="6" x2="6.01" y1="6" y2="6" />
      <line x1="6" x2="6.01" y1="18" y2="18" />
    </svg>
  );
}

function HardDriveIcon({ size = 13, className = "" }: { size?: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={className}
    >
      <path d="M10 16h.01" />
      <path d="M2.212 11.577a2 2 0 0 0-.212.896V18a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-5.527a2 2 0 0 0-.212-.896L18.55 5.11A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z" />
      <path d="M21.946 12.013H2.054" />
      <path d="M6 16h.01" />
    </svg>
  );
}

function SparklesIcon({ size = 13, className = "" }: { size?: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={className}
    >
      <path d="M12 3l1.9 5.1L19 10l-5.1 1.9L12 17l-1.9-5.1L5 10l5.1-1.9z" />
    </svg>
  );
}

function InfoIcon({ size = 12, className = "" }: { size?: number; className?: string }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={className}
    >
      <circle cx="12" cy="12" r="10" />
      <path d="M12 16v-4" />
      <path d="M12 8h.01" />
    </svg>
  );
}

function hostStatusDotClass(entry: GridV2HostEntry): string {
  if (entry.available) return "bg-accent-green";
  switch (entry.status) {
    case "connecting":
    case "auth_required":
      return "bg-signal-yellow";
    case "cert_error":
    case "version_incompatible":
      return "bg-signal-red";
    default:
      return "bg-text-secondary/50";
  }
}

export interface GridV2SidebarProps {
  /** Standalone single-host snapshot (used by HostOverviewPage & PlanPage). */
  workspaceData?: ReconciledWorkspaceV2 | null;
  activePlanId?: string;
  mutating?: boolean;
  onSelectPage?: (pageId: string, focusedTabId?: string | null) => void;
  onCreatePage?: () => void;
  onOpenPlan?: (slugId: string) => void;
  onOpenPlanQueue?: (slugId: string) => void;
  onOpenWorkspace?: (hostId: string) => void;
  onSyncWorkspaceRoute?: (hostId: string, tabId?: string | null) => void;
  onOpenHostOverview?: () => void;
  onOpenWelcome?: () => void;
  onOpenSettings?: () => void;
  onDestinationSelected?: () => void;
  onSidebarResizeStart?: (e: React.PointerEvent<HTMLDivElement>) => void;
  className?: string;
}

export function GridV2Sidebar({
  workspaceData: propWorkspaceData,
  activePlanId,
  mutating: propMutating,
  onSelectPage: propOnSelectPage,
  onCreatePage: propOnCreatePage,
  onOpenPlan,
  onOpenPlanQueue,
  onOpenWorkspace,
  onSyncWorkspaceRoute,
  onOpenHostOverview,
  onOpenWelcome,
  onOpenSettings,
  onDestinationSelected,
  onSidebarResizeStart,
  className = "",
}: GridV2SidebarProps) {
  const ctx = useOptionalGridV2Workspace();
  const clientTabs = useOptionalClientTabs();
  const hostConn = useHostConnection();
  const shellHosts = useOptionalShellHosts();
  const canMutate = Boolean(ctx);
  const planQueue = usePlanQueue();
  const toast = useOptionalToast();
  const { openSettings } = useSettingsDialog();
  const hasSettingsDialogProvider = useContext(SettingsDialogContext) !== null;

  // Build fallback host entries when rendered outside GridV2WorkspaceProvider
  // (e.g. HostOverviewPage / PlanPage). In bundled desktop mode, surface ALL
  // registered hosts from ShellHostsContext so other hosts remain clickable
  // even while the active host is errored/auth-gated.
  const fallbackHosts = useMemo<GridV2HostEntry[]>(() => {
    if (!propWorkspaceData && ctx) return ctx.hosts;
    const ws = propWorkspaceData?.workspace ?? null;
    const sel =
      propWorkspaceData?.selection ??
      (ws ? deriveWorkspaceSelection(ws) : { visible_tab_ids: [] });
    const pages: PageV2[] = ws
      ? ws.page_order.map((id) => ws.pages[id]).filter((p): p is PageV2 => Boolean(p))
      : [];

    if (hostConn.mode === "bundled" && shellHosts?.servers && shellHosts.servers.length > 0) {
      const activeKey = hostKeyForConnection(hostConn);
      return shellHosts.servers.map((srv) => {
        const origin = srv.url.replace(/\/+$/, "");
        const baseConn: HostConnection = {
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
        const hasActiveIdentity = Boolean(hostConn.origin || hostConn.hostId);
        const isCurrent =
          hostKeyForConnection(baseConn) === activeKey ||
          (Boolean(origin) && Boolean(hostConn.origin) && origin === hostConn.origin.replace(/\/+$/, "")) ||
          (Boolean(srv.id) && Boolean(hostConn.hostId) && srv.id === hostConn.hostId) ||
          (!hasActiveIdentity && Boolean(srv.current));
        const entryConn = isCurrent
          ? {
              ...baseConn,
              ...hostConn,
              hostId: hostConn.hostId ?? srv.id,
              name: hostConn.name ?? srv.name,
            }
          : baseConn;
        const entryStatus = entryConn.status;
        const entryAvailable = entryStatus === "connected";
        return {
          hostKey: hostKeyForConnection(entryConn),
          hostId: entryConn.durableHostId ?? entryConn.hostId,
          name: (isCurrent ? ws?.name : null) ?? entryConn.name ?? srv.name,
          connection: entryConn,
          status: entryStatus,
          available: entryAvailable,
          isLocal: isLoopbackHostConnection(entryConn),
          latencyMs: null,
          loading: isCurrent && entryStatus === "connecting",
          mutating: isCurrent && Boolean(propMutating),
          error:
            isCurrent && entryConn.error
              ? { kind: "request_error", message: entryConn.error }
              : null,
          engine: isCurrent ? (propWorkspaceData?.engine ?? null) : null,
          workspaceData: isCurrent ? (propWorkspaceData ?? null) : null,
          workspace: isCurrent ? ws : null,
          selection: isCurrent ? sel : { visible_tab_ids: [] },
          pages: isCurrent ? pages : [],
          reconciledTabs: isCurrent ? (propWorkspaceData?.tabs ?? {}) : {},
          lostTerminalCount: isCurrent ? countLostTerminals(propWorkspaceData) : 0,
        };
      });
    }

    if (!ws && hostConn.mode === "bundled") {
      if (hostConn.status === "offline" && !hostConn.hostId && !hostConn.origin) {
        return [];
      }
      if (hostConn.status !== "connected") {
        const key = hostConn.hostId ?? hostConn.origin ?? "bundled";
        return [
          {
            hostKey: key,
            hostId: hostConn.durableHostId ?? hostConn.hostId,
            name: hostConn.name ?? hostConn.hostId ?? "Host",
            connection: hostConn,
            status: hostConn.status,
            available: false,
            isLocal: isLoopbackHostConnection(hostConn),
            latencyMs: null,
            loading: hostConn.status === "connecting",
            mutating: false,
            error: hostConn.error
              ? { kind: "request_error", message: hostConn.error }
              : null,
            engine: null,
            workspaceData: null,
            workspace: null,
            selection: { visible_tab_ids: [] },
            pages: [],
            reconciledTabs: {},
            lostTerminalCount: 0,
          },
        ];
      }
    }
    const key = ws?.host_id ?? "default";
    const conn = {
      hostId: ws?.host_id ?? null,
      durableHostId: ws?.host_id ?? null,
      name: ws?.name ?? ws?.host_id ?? "Host",
      origin: "",
      wsOrigin: "",
      canonicalUrl: ws?.canonical_origin ?? null,
      mode: "viewer" as const,
      negotiatedApiVersion: 2,
      health: null,
      status: "connected" as const,
      error: null,
      errorCode: null,
    };
    return [
      {
        hostKey: key,
        hostId: ws?.host_id ?? null,
        name: ws?.name ?? ws?.host_id ?? "Host Workspace",
        connection: conn,
        status: "connected",
        available: Boolean(ws),
        isLocal: isLoopbackHostConnection(conn),
        latencyMs: null,
        loading: false,
        mutating: Boolean(propMutating),
        error: null,
        engine: propWorkspaceData?.engine ?? null,
        workspaceData: propWorkspaceData ?? null,
        workspace: ws,
        selection: sel,
        pages,
        reconciledTabs: propWorkspaceData?.tabs ?? {},
        lostTerminalCount: countLostTerminals(propWorkspaceData),
      },
    ];
  }, [propWorkspaceData, ctx, propMutating, hostConn, shellHosts]);

  const hosts = ctx?.hosts ?? fallbackHosts;
  const activeHostKey =
    ctx?.hostKey ??
    (hostConn.mode === "bundled" && hostConn.hostId
      ? hosts.find(
          (h) => h.hostKey === hostConn.hostId || h.hostId === hostConn.hostId,
        )?.hostKey
      : undefined) ??
    hosts[0]?.hostKey ??
    "";
  const dismissedUnreadKeys = ctx?.dismissedUnreadKeys ?? new Set<string>();

  // Optional PR metadata cross-reference from PlanContext issues
  const planIssueLookup = useMemo<GridV2PlanIssueLookup | undefined>(() => {
    const issues = planQueue?.detail?.issues;
    if (!issues || issues.length === 0) return undefined;
    const map: Record<string, GridV2IssuePrMeta> = {};
    for (const issue of issues) {
      const pr = issue.pr;
      if (!pr) continue;
      const prState =
        pr.state === "open" || pr.state === "merged" || pr.state === "closed"
          ? pr.state
          : undefined;
      const prChecks =
        pr.checks === "pass" ||
        pr.checks === "fail" ||
        pr.checks === "pending" ||
        pr.checks === "none"
          ? pr.checks
          : undefined;
      const prReview =
        pr.review === "approved" ||
        pr.review === "changes_requested" ||
        pr.review === "review_required" ||
        pr.review === "none"
          ? pr.review
          : undefined;
      map[issue.identifier] = {
        prUrl: pr.url,
        prNumber: pr.number,
        ...(prState ? { prState } : {}),
        ...(pr.is_draft !== undefined ? { prIsDraft: pr.is_draft } : {}),
        ...(prChecks ? { prChecks } : {}),
        ...(prReview ? { prReview } : {}),
      };
    }
    return map;
  }, [planQueue?.detail?.issues]);

  // Per-host fold & per-Page expand state persisted in viewer localStorage
  const [foldedHosts, setFoldedHosts] = useState<Record<string, boolean>>({});
  const [expandedPages, setExpandedPages] = useState<Record<string, boolean>>({});

  const isHostFolded = useCallback(
    (hKey: string): boolean => {
      if (hKey in foldedHosts) return foldedHosts[hKey];
      return readStoredBool(`${WS_FOLD_KEY_PREFIX}${hKey}`, false);
    },
    [foldedHosts],
  );

  const toggleHostFold = useCallback((hKey: string) => {
    setFoldedHosts((prev) => {
      const cur =
        hKey in prev ? prev[hKey] : readStoredBool(`${WS_FOLD_KEY_PREFIX}${hKey}`, false);
      const next = !cur;
      writeStoredBool(`${WS_FOLD_KEY_PREFIX}${hKey}`, next);
      return { ...prev, [hKey]: next };
    });
  }, []);

  const allHostsFolded =
    hosts.length > 0 && hosts.every((h) => isHostFolded(h.hostKey));

  const toggleCollapseAllHosts = useCallback(() => {
    const targetFold = !allHostsFolded;
    setFoldedHosts((prev) => {
      const next = { ...prev };
      for (const h of hosts) {
        next[h.hostKey] = targetFold;
        writeStoredBool(`${WS_FOLD_KEY_PREFIX}${h.hostKey}`, targetFold);
      }
      return next;
    });
  }, [allHostsFolded, hosts]);

  const isPageExpanded = useCallback(
    (hKey: string, pageId: string): boolean => {
      const k = `${hKey}:${pageId}`;
      if (k in expandedPages) return expandedPages[k];
      return readStoredBool(`${PAGE_EXPANDED_KEY_PREFIX}${k}`, true);
    },
    [expandedPages],
  );

  const togglePageExpanded = useCallback((hKey: string, pageId: string) => {
    const k = `${hKey}:${pageId}`;
    setExpandedPages((prev) => {
      const cur =
        k in prev ? prev[k] : readStoredBool(`${PAGE_EXPANDED_KEY_PREFIX}${k}`, true);
      const next = !cur;
      writeStoredBool(`${PAGE_EXPANDED_KEY_PREFIX}${k}`, next);
      return { ...prev, [k]: next };
    });
  }, []);

  const expandPage = useCallback((hKey: string, pageId: string) => {
    const k = `${hKey}:${pageId}`;
    writeStoredBool(`${PAGE_EXPANDED_KEY_PREFIX}${k}`, true);
    setExpandedPages((prev) => (prev[k] === true ? prev : { ...prev, [k]: true }));
  }, []);

  // --- Drag & Drop State & Handlers ---
  const [activeDrag, setActiveDrag] = useState<{
    hostId: string;
    hostName: string;
    sourcePageId: string;
    tabId: string;
  } | null>(null);
  const [dropOverKey, setDropOverKey] = useState<string | null>(null);
  const [dragNote, setDragNote] = useState<string | null>(null);
  const [dragNotice, setDragNotice] = useState<string | null>(null);
  const lastCrossHostRefusalRef = useRef<string | null>(null);
  const noticeTimerRef = useRef<number | null>(null);

  const showTimedNotice = useCallback((message: string) => {
    setDragNotice(message);
    if (noticeTimerRef.current !== null && typeof window !== "undefined") {
      window.clearTimeout(noticeTimerRef.current);
    }
    if (typeof window !== "undefined") {
      noticeTimerRef.current = window.setTimeout(() => {
        setDragNotice(null);
        noticeTimerRef.current = null;
      }, 3200);
    }
  }, []);

  const resetDragState = useCallback(() => {
    clearActiveGridTabDrag();
    setActiveDrag(null);
    setDragNote(null);
    setDropOverKey(null);
    if (lastCrossHostRefusalRef.current) {
      const refusal = lastCrossHostRefusalRef.current;
      lastCrossHostRefusalRef.current = null;
      showTimedNotice(refusal);
    }
  }, [showTimedNotice]);

  // Clear hover dragNote even when a drag initiated from an external source
  // (e.g. a pane header grip or pill) is cancelled outside a drop target.
  useEffect(() => {
    if (typeof window === "undefined") return;
    window.addEventListener("dragend", resetDragState);
    return () => window.removeEventListener("dragend", resetDragState);
  }, [resetDragState]);

  useEffect(() => {
    return () => {
      if (noticeTimerRef.current !== null && typeof window !== "undefined") {
        window.clearTimeout(noticeTimerRef.current);
      }
    };
  }, []);

  const hostNamesById = useMemo<Record<string, string>>(() => {
    const map: Record<string, string> = {};
    for (const h of hosts) {
      const hid = h.hostId ?? h.hostKey;
      map[hid] = h.name;
      map[h.hostKey] = h.name;
    }
    return map;
  }, [hosts]);

  const hostEntryByIdOrKey = useCallback(
    (idOrKey: string): GridV2HostEntry | undefined =>
      hosts.find((h) => h.hostId === idOrKey || h.hostKey === idOrKey),
    [hosts],
  );

  const handleDragOverTarget = useCallback(
    (e: DragEvent<HTMLElement>, target: GridTabDropTargetSpec): boolean => {
      if (!canMutate || !hasGridTabDragPayload(e.dataTransfer)) return false;
      e.preventDefault();
      e.stopPropagation();

      const previewResult = activeDrag
        ? {
            status: "payload" as const,
            payload: { host_id: activeDrag.hostId, tab_id: activeDrag.tabId },
          }
        : readGridTabDragPreview(e.dataTransfer);

      if (previewResult.status === "invalid") {
        e.dataTransfer.dropEffect = "none";
        lastCrossHostRefusalRef.current = null;
        setDragNote("Invalid Tab drag payload");
        return false;
      }

      const targetHost = hostEntryByIdOrKey(target.targetHostId);
      if (previewResult.status === "opaque") {
        if (!targetHost?.available) {
          e.dataTransfer.dropEffect = "none";
          lastCrossHostRefusalRef.current = null;
          setDragNote(`${targetHost?.name ?? target.targetHostId} is unavailable`);
          return false;
        }
        e.dataTransfer.dropEffect = "move";
        lastCrossHostRefusalRef.current = null;
        if (target.kind === "new_page") {
          setDragNote(formatNewPageDropHint(targetHost.name));
        } else {
          const destPage = targetHost.workspace?.pages[target.targetPageId];
          const destLabel =
            destPage && targetHost.workspace
              ? resolvePageDisplayTitle(destPage, targetHost.workspace, targetHost.reconciledTabs)
              : null;
          setDragNote(
            destLabel ? `Move to ${destLabel}` : `Move to Page on ${targetHost.name}`,
          );
        }
        return true;
      }

      const preview = previewResult.payload;
      const sourceHost = hostEntryByIdOrKey(preview.host_id);
      const resolution = resolveGridTabDrop({
        payload: preview,
        target,
        targetHostAvailable: Boolean(targetHost?.available),
        sourceWorkspace: sourceHost?.workspace,
        targetWorkspace: targetHost?.workspace,
        hostNamesById,
      });

      if (resolution.kind === "refuse_cross_host") {
        e.dataTransfer.dropEffect = "none";
        lastCrossHostRefusalRef.current = resolution.message;
        setDragNote(resolution.message);
        return false;
      }

      if (resolution.kind === "move") {
        e.dataTransfer.dropEffect = "move";
        lastCrossHostRefusalRef.current = null;
        if (resolution.target.mode === "new_page") {
          setDragNote(formatNewPageDropHint(targetHost?.name ?? target.targetHostId));
        } else if (target.kind !== "new_page") {
          const destPage = targetHost?.workspace?.pages[target.targetPageId];
          const destLabel =
            destPage && targetHost?.workspace
              ? resolvePageDisplayTitle(destPage, targetHost.workspace, targetHost.reconciledTabs)
              : null;
          setDragNote(
            destLabel ? `Move to ${destLabel}` : `Move to Page on ${targetHost?.name ?? ""}`,
          );
        }
        return true;
      }

      e.dataTransfer.dropEffect = "none";
      lastCrossHostRefusalRef.current = null;
      setDragNote(resolution.message);
      return false;
    },
    [activeDrag, canMutate, hostEntryByIdOrKey, hostNamesById],
  );

  const handleDropTarget = useCallback(
    (
      _e: DragEvent<HTMLElement>,
      target: GridTabDropTargetSpec,
      rawPayload: GridTabDragPayload | null,
    ) => {
      setActiveDrag(null);
      setDragNote(null);
      setDropOverKey(null);
      lastCrossHostRefusalRef.current = null;

      if (!ctx) return;

      const targetHost = hostEntryByIdOrKey(target.targetHostId);
      const sourceHost = rawPayload ? hostEntryByIdOrKey(rawPayload.host_id) : undefined;

      const resolution = resolveGridTabDrop({
        payload: rawPayload,
        target,
        targetHostAvailable: Boolean(targetHost?.available),
        sourceWorkspace: sourceHost?.workspace,
        targetWorkspace: targetHost?.workspace,
        hostNamesById,
      });

      if (resolution.kind === "refuse_cross_host") {
        showTimedNotice(resolution.message);
        toast?.addToast(resolution.message, "error");
        return;
      }

      if (
        resolution.kind === "refuse_unavailable" ||
        resolution.kind === "noop_same_page" ||
        resolution.kind === "invalid"
      ) {
        showTimedNotice(resolution.message);
        return;
      }

      const sourceHostKey = sourceHost?.hostKey ?? resolution.payload.host_id;
      const targetHostKey = targetHost?.hostKey ?? target.targetHostId;
      if (target.kind !== "new_page") {
        expandPage(targetHostKey, target.targetPageId);
      }

      void ctx
        .moveTabOnHost(
          sourceHostKey,
          resolution.payload.tab_id,
          targetHostKey,
          resolution.target,
          { focus: true },
        )
        .then((outcome) => {
          if (!outcome.ok) {
            showTimedNotice(outcome.error.message);
          } else {
            const movedWs = outcome.response.workspace;
            const destPage = movedWs.pages[outcome.response.target_page_id];
            const destName = destPage
              ? resolvePageDisplayTitle(destPage, movedWs, targetHost?.reconciledTabs)
              : "Page";
            const tabName = resolveTabDisplayTitle(
              outcome.response.tab,
              targetHost?.reconciledTabs?.[outcome.response.tab.id],
            );
            showTimedNotice(`Moved ${tabName} to ${destName}`);
          }
        });
    },
    [ctx, expandPage, hostEntryByIdOrKey, hostNamesById, showTimedNotice, toast],
  );

  const handleSectionDragOver = useCallback(
    (e: DragEvent<HTMLElement>, entry: GridV2HostEntry, folded: boolean) => {
      if (!canMutate || !hasGridTabDragPayload(e.dataTransfer)) return;
      const effectiveHostId = entry.hostId ?? entry.hostKey;
      const target: GridTabDropTargetSpec = {
        kind: "new_page",
        targetHostId: effectiveHostId,
      };
      const allowed = handleDragOverTarget(e, target);
      if (!allowed) {
        setDropOverKey(null);
        return;
      }

      const targetEl =
        e.target instanceof Element
          ? e.target
          : e.target instanceof Node
            ? e.target.parentElement
            : null;
      const inEmptySpace = Boolean(targetEl?.closest('[data-drop-zone="empty-space"]'));
      const inWorkspaceRow = Boolean(targetEl?.closest('[data-drop-zone="workspace-row"]'));
      if (inEmptySpace || (!inWorkspaceRow && !folded && entry.available)) {
        setDropOverKey(`new_page_space:${effectiveHostId}`);
      } else {
        setDropOverKey(`new_page_row:${effectiveHostId}`);
      }
    },
    [canMutate, handleDragOverTarget],
  );

  const handleSectionDrop = useCallback(
    (e: DragEvent<HTMLElement>, entry: GridV2HostEntry) => {
      if (!canMutate || !hasGridTabDragPayload(e.dataTransfer)) return;
      e.preventDefault();
      e.stopPropagation();

      const rawPayload = readGridTabDragPayload(e.dataTransfer);
      clearActiveGridTabDrag();
      const effectiveHostId = entry.hostId ?? entry.hostKey;
      handleDropTarget(
        e,
        { kind: "new_page", targetHostId: effectiveHostId },
        rawPayload,
      );
    },
    [canMutate, handleDropTarget],
  );

  // Build per-host Page models
  const hostModels = useMemo(() => {
    return hosts.map((entry) => {
      const ws = entry.workspace;
      const models: GridV2SidebarPageModel[] = ws
        ? entry.pages.map((p) =>
            gridV2PageToSidebarModel(
              p,
              ws,
              entry.reconciledTabs,
              entry.selection,
              planIssueLookup,
            ),
          )
        : [];
      return { entry, models };
    });
  }, [hosts, planIssueLookup]);

  const newTabSpecDefault: NewTabSpec = { kind: "terminal" };

  return (
    <nav
      data-testid="grid-sidebar"
      aria-label="Workspaces and plans"
      className={`flex h-full flex-col bg-bg-chrome text-text-primary text-xs font-mono select-none min-h-0 ${className}`}
    >
      {/* Top section header: WORKSPACES + Collapse All */}
      <div className="flex items-center justify-between gap-2 px-2.5 pt-2 pb-1 shrink-0">
        <span className="text-[10px] font-bold uppercase tracking-[0.12em] text-text-secondary">
          Workspaces
        </span>
        <button
          type="button"
          data-testid="grid-v2-collapse-all-hosts"
          aria-label={allHostsFolded ? "Expand workspaces" : "Collapse workspaces"}
          title={allHostsFolded ? "Expand workspaces" : "Collapse workspaces"}
          onClick={toggleCollapseAllHosts}
          className="w-5 h-5 coarse:w-7 coarse:h-7 rounded flex items-center justify-center text-text-secondary hover:text-text-primary hover:bg-bg-chrome-raised transition-colors"
        >
          <ChevronIcon expanded={!allHostsFolded} size={12} />
        </button>
      </div>

      {/* Scrollable Workspaces + Plans rail */}
      <div className="flex-1 min-h-0 overflow-y-auto px-2 pb-2 space-y-2">
        {hostModels.length === 0 && (
          <div
            data-testid="grid-v2-sidebar-zero-hosts"
            className="rounded border border-dashed border-border/70 bg-bg-inset/50 px-2.5 py-2 text-[11px] text-text-secondary"
          >
            No hosts connected
          </div>
        )}
        {hostModels.map(({ entry, models }) => {
          const isActiveHost = entry.hostKey === activeHostKey;
          const folded = isHostFolded(entry.hostKey);
          const effectiveHostId = entry.hostId ?? entry.hostKey;
          const isSourceHostInDrag =
            activeDrag !== null &&
            (activeDrag.hostId === effectiveHostId || activeDrag.hostId === entry.hostKey);
          const dimNonSource = activeDrag !== null && !isSourceHostInDrag;
          const newPageRowDropKey = `new_page_row:${effectiveHostId}`;
          const newPageSpaceDropKey = `new_page_space:${effectiveHostId}`;
          const isNewPageRowDropOver = dropOverKey === newPageRowDropKey;
          const isNewPageSpaceDropOver = dropOverKey === newPageSpaceDropKey;

          const unfocusNonSplitClientTab = () => {
            if (clientTabs && !clientTabs.splitBeside && clientTabs.activeClientTabId !== null) {
              clientTabs.focusClientTab(null);
            }
          };

          const callbacks: SidebarRowCallbacks = {
            onSelectPage: (pageId) => {
              expandPage(entry.hostKey, pageId);
              unfocusNonSplitClientTab();
              const page = entry.workspace?.pages[pageId];
              const targetTabId =
                page?.focused_tab_id ?? models.find((m) => m.pageId === pageId)?.tabs[0]?.tabId ?? null;
              if (ctx) {
                void ctx.selectHostPage(entry.hostKey, pageId);
                if (isActiveHost && entry.hostId) {
                  onSyncWorkspaceRoute?.(entry.hostId, targetTabId);
                }
              } else if (propOnSelectPage) {
                propOnSelectPage(pageId, targetTabId);
              }
              onDestinationSelected?.();
            },
            onSelectTab: (tabId) => {
              unfocusNonSplitClientTab();
              if (ctx) {
                void ctx.selectHostTab(entry.hostKey, tabId);
                if (isActiveHost && entry.hostId) {
                  onSyncWorkspaceRoute?.(entry.hostId, tabId);
                }
              } else if (propOnSelectPage) {
                const tab = entry.workspace?.tabs[tabId];
                if (tab) propOnSelectPage(tab.page_id, tabId);
              }
              onDestinationSelected?.();
            },
            onAddTopLeftTab: (pageId) => {
              if (!ctx || !entry.available) return;
              void ctx.createTopLeftTabOnHost(entry.hostKey, pageId, newTabSpecDefault, {
                focus: false,
              });
            },
            onRenamePage: (pageId, title) => {
              if (!ctx || !entry.available) return;
              void ctx.renamePageOnHost(entry.hostKey, pageId, title);
            },
            onRenameTab: (tabId, title) => {
              if (!ctx || !entry.available) return;
              void ctx.renameTabOnHost(entry.hostKey, tabId, title);
            },
            onMoveTabToPage: (tabId, targetPageId) => {
              if (!ctx || !entry.available) return;
              expandPage(entry.hostKey, targetPageId);
              const target: TabMoveTarget = {
                mode: "page_top_left",
                target_page_id: targetPageId,
              };
              void ctx.moveTabOnHost(entry.hostKey, tabId, entry.hostKey, target, {
                focus: true,
              });
            },
            onMoveTabToNewPage: (tabId) => {
              if (!ctx || !entry.available) return;
              const target: TabMoveTarget = {
                mode: "new_page",
              };
              void ctx.moveTabOnHost(entry.hostKey, tabId, entry.hostKey, target, {
                focus: true,
              });
            },
            onCloseTab: (tabId) => {
              if (!ctx || !entry.available) return;
              void ctx.closeTabOnHost(entry.hostKey, tabId).then((outcome) => {
                if (
                  outcome.status === "confirmation_required" &&
                  entry.hostKey !== ctx.hostKey
                ) {
                  ctx.selectHost(entry.hostKey);
                }
              });
            },
            onClosePage: (pageId) => {
              if (!ctx || !entry.available) return;
              void ctx.closePageOnHost(entry.hostKey, pageId).then((outcome) => {
                if (
                  outcome.status === "confirmation_required" &&
                  entry.hostKey !== ctx.hostKey
                ) {
                  ctx.selectHost(entry.hostKey);
                }
              });
            },
            onDragStartTab: (tabId, sourcePageId) => {
              setActiveDrag({
                hostId: effectiveHostId,
                hostName: entry.name,
                sourcePageId,
                tabId,
              });
              setDragNote(`Drop on another Page in ${entry.name} or on ${entry.name} for a new Page`);
            },
            onDragEndTab: resetDragState,
            onDragOverTarget: handleDragOverTarget,
            onDropTarget: handleDropTarget,
          };

          const statusLabel = formatHostStatusLabel(entry);
          const canCreateOnHost = canMutate || Boolean(propOnCreatePage);
          const lostTerminalCount =
            typeof entry.lostTerminalCount === "number"
              ? entry.lostTerminalCount
              : countLostTerminals(entry.workspaceData);

          const openHostOverviewTab = (focusRestore = false) => {
            if (clientTabs) {
              clientTabs.openClientTab({
                kind: "host-overview",
                hostKey: entry.hostKey,
                hostId: entry.hostId,
                hostName: entry.name,
                ...(focusRestore
                  ? {
                      meta: {
                        focusSection: "restore",
                        focusRestoreSeq: Date.now(),
                      },
                    }
                  : {}),
              });
            }
            if (!ctx && onOpenHostOverview) {
              onOpenHostOverview();
            }
            onDestinationSelected?.();
          };

          return (
            <section
              key={entry.hostKey}
              data-testid={`grid-v2-host-section-${entry.hostKey}`}
              data-host-id={entry.hostId ?? ""}
              data-host-key={entry.hostKey}
              data-host-available={String(entry.available)}
              data-drop-over={String(isNewPageRowDropOver || isNewPageSpaceDropOver)}
              onDragOver={(e) => handleSectionDragOver(e, entry, folded)}
              onDragLeave={(e) => {
                if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
                  setDropOverKey((prev) =>
                    prev === newPageRowDropKey || prev === newPageSpaceDropKey ? null : prev,
                  );
                }
              }}
              onDrop={(e) => handleSectionDrop(e, entry)}
              className={`space-y-1 pt-1 first:pt-0 border-t first:border-t-0 border-border/50 transition-opacity ${
                dimNonSource ? "opacity-45" : ""
              }`}
            >
              {/* Host Workspace Header */}
              <div
                data-testid={`grid-v2-host-row-${entry.hostKey}`}
                data-drop-new-page={entry.hostKey}
                data-drop-zone="workspace-row"
                data-drop-over={String(isNewPageRowDropOver)}
                className={`flex items-center gap-0.5 rounded px-1 min-h-[32px] coarse:min-h-[38px] transition-colors ${
                  isNewPageRowDropOver
                    ? "bg-accent/25 ring-1 ring-inset ring-accent text-text-primary"
                    : isActiveHost
                      ? "bg-accent/15 text-text-primary"
                      : "bg-bg-chrome-raised/50 text-text-secondary hover:bg-bg-chrome-raised"
                }`}
              >
                <button
                  type="button"
                  aria-expanded={!folded}
                  aria-label={`${folded ? "Expand" : "Collapse"} ${entry.name}`}
                  data-testid={`grid-v2-host-fold-${entry.hostKey}`}
                  onClick={() => toggleHostFold(entry.hostKey)}
                  className="w-5 h-6 coarse:w-7 coarse:h-7 shrink-0 flex items-center justify-center rounded text-text-secondary hover:text-text-primary"
                >
                  <ChevronIcon expanded={!folded} size={12} />
                </button>

                <button
                  type="button"
                  data-testid={`grid-v2-host-btn-${entry.hostKey}`}
                  aria-pressed={isActiveHost}
                  onClick={() => {
                    if (!entry.available && clientTabs) {
                      if (ctx && entry.hostKey !== activeHostKey) {
                        ctx.selectHost(entry.hostKey);
                      } else if (!ctx && hostConn.mode === "bundled" && entry.hostId && entry.hostKey !== activeHostKey) {
                        void switchShellHostEntry(entry.hostId);
                      }
                      clientTabs.openClientTab({
                        kind: "host-recovery",
                        hostKey: entry.hostKey,
                        hostId: entry.hostId,
                        hostName: entry.name,
                        meta: { autoHostRecovery: true },
                      });
                      onDestinationSelected?.();
                      return;
                    }
                    unfocusNonSplitClientTab();
                    if (ctx) {
                      ctx.selectHost(entry.hostKey);
                    } else if (
                      hostConn.mode === "bundled" &&
                      entry.hostId &&
                      entry.hostKey !== activeHostKey
                    ) {
                      void switchShellHostEntry(entry.hostId);
                    }
                    onDestinationSelected?.();
                  }}
                  className="flex items-center gap-1.5 flex-1 min-w-0 text-left py-1 pr-1"
                >
                  {entry.isLocal ? (
                    <LaptopIcon
                      size={13}
                      className={`shrink-0 ${isActiveHost ? "text-signal-purple" : "text-text-secondary"}`}
                    />
                  ) : (
                    <ServerIcon
                      size={13}
                      className={`shrink-0 ${isActiveHost ? "text-signal-purple" : "text-text-secondary"}`}
                    />
                  )}
                  <span
                    className={`truncate font-semibold flex-1 ${
                      isActiveHost ? "text-text-primary" : ""
                    }`}
                  >
                    {entry.name}
                  </span>
                  <span
                    data-testid={`grid-v2-host-status-${entry.hostKey}`}
                    className="shrink-0 text-[10px] text-text-secondary tabular-nums"
                  >
                    {statusLabel}
                  </span>
                  <span
                    aria-hidden="true"
                    className={`inline-block w-1.5 h-1.5 rounded-full shrink-0 ${hostStatusDotClass(entry)}`}
                  />
                </button>

                {/* Post-reboot Restore N pill */}
                {entry.available && lostTerminalCount > 0 && (
                  <button
                    type="button"
                    data-testid={`grid-v2-host-restore-pill-${entry.hostKey}`}
                    aria-label={`Restore ${lostTerminalCount} lost terminal${lostTerminalCount === 1 ? "" : "s"} on ${entry.name}`}
                    title={`Restore ${lostTerminalCount} lost terminal${lostTerminalCount === 1 ? "" : "s"} on ${entry.name}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      openHostOverviewTab(true);
                    }}
                    className="shrink-0 rounded-full border border-signal-yellow/60 bg-signal-yellow/15 px-1.5 py-0.5 text-[10px] font-semibold leading-none text-signal-yellow hover:bg-signal-yellow/25 transition-colors tabular-nums"
                  >
                    Restore {lostTerminalCount}
                  </button>
                )}

                {/* Host info button — opens ephemeral <host> · Host client-local tab */}
                <button
                  type="button"
                  data-testid={`grid-v2-host-info-btn-${entry.hostKey}`}
                  aria-label={`Host overview for ${entry.name}`}
                  title={`${entry.name} · Host`}
                  onClick={(e) => {
                    e.stopPropagation();
                    openHostOverviewTab(false);
                  }}
                  className="w-5 h-6 coarse:w-7 coarse:h-7 shrink-0 rounded flex items-center justify-center text-text-secondary hover:text-text-primary hover:bg-bg-well transition-colors"
                >
                  <InfoIcon size={12} />
                </button>

                {/* Host + New Page button (bubbles new_page drops to the host section) */}
                {canCreateOnHost && (
                  <button
                    type="button"
                    disabled={!entry.available || entry.mutating}
                    aria-label={`New Page on ${entry.name}`}
                    title={`New Page on ${entry.name}`}
                    data-testid={`grid-v2-host-add-page-${entry.hostKey}`}
                    data-drop-new-page={entry.hostKey}
                    data-drop-over={String(isNewPageRowDropOver)}
                    onClick={(e) => {
                      e.stopPropagation();
                      if (!entry.available) return;
                      if (ctx) {
                        void ctx
                          .createSoloPageOnHost(entry.hostKey, {
                            kind: "terminal",
                          })
                          .then((created) => {
                            if (created && isActiveHost && entry.hostId) {
                              onSyncWorkspaceRoute?.(entry.hostId, created.tab.id);
                            }
                          });
                      } else if (propOnCreatePage) {
                        propOnCreatePage();
                      }
                    }}
                    className={`w-6 h-6 coarse:w-7 coarse:h-7 shrink-0 rounded flex items-center justify-center transition-colors ${
                      isNewPageRowDropOver
                        ? "bg-accent text-bg-primary ring-1 ring-accent"
                        : "text-text-secondary hover:text-text-primary hover:bg-bg-well disabled:opacity-35 disabled:cursor-not-allowed"
                    }`}
                  >
                    <PlusIcon size={12} />
                  </button>
                )}
              </div>

              {/* Host Body */}
              {!folded && (
                <div className="pl-2 ml-1.5 border-l border-border/50 space-y-0.5">
                  {!entry.available ? (
                    <div
                      data-testid={`grid-v2-host-unavailable-${entry.hostKey}`}
                      className="px-2 py-1.5 text-[11px] text-text-secondary rounded bg-bg-inset/60 border border-border/50"
                    >
                      {entry.connection.error || entry.error?.message || `Host ${statusLabel}`}
                    </div>
                  ) : entry.loading && models.length === 0 ? (
                    <div className="px-2 py-1 text-[11px] text-text-secondary">
                      Loading Pages…
                    </div>
                  ) : models.length === 0 ? (
                    <div className="px-2 py-1 text-[11px] text-text-secondary">
                      No Pages yet
                    </div>
                  ) : (
                    models.map((pm) => {
                      const otherPages = models.filter((m) => m.pageId !== pm.pageId);
                      const dimSourcePage =
                        isSourceHostInDrag && activeDrag?.sourcePageId === pm.pageId;
                      return (
                        <div
                          key={pm.pageId}
                          className={dimSourcePage ? "opacity-50" : undefined}
                        >
                          {pm.isSolo && pm.tabs[0] ? (
                            <GridV2TabRow
                              hostKey={entry.hostKey}
                              hostId={effectiveHostId}
                              hostName={entry.name}
                              hostAvailable={entry.available}
                              canMutate={canMutate}
                              isActiveHost={isActiveHost}
                              pageModel={pm}
                              item={pm.tabs[0]}
                              otherPages={otherPages}
                              isSolo={true}
                              dismissedUnreadKeys={dismissedUnreadKeys}
                              dropOverKey={dropOverKey}
                              onDropKeyChange={setDropOverKey}
                              callbacks={callbacks}
                            />
                          ) : (
                            <GridV2PageGroup
                              hostKey={entry.hostKey}
                              hostId={effectiveHostId}
                              hostName={entry.name}
                              hostAvailable={entry.available}
                              canMutate={canMutate}
                              isActiveHost={isActiveHost}
                              pageModel={pm}
                              otherPages={otherPages}
                              expanded={isPageExpanded(entry.hostKey, pm.pageId)}
                              onToggleExpand={() => togglePageExpanded(entry.hostKey, pm.pageId)}
                              dismissedUnreadKeys={dismissedUnreadKeys}
                              dropOverKey={dropOverKey}
                              onDropKeyChange={setDropOverKey}
                              callbacks={callbacks}
                            />
                          )}
                        </div>
                      );
                    })
                  )}
                  {entry.available && canMutate && (
                    <div
                      data-testid={`grid-v2-host-empty-space-${entry.hostKey}`}
                      data-drop-new-page={entry.hostKey}
                      data-drop-zone="empty-space"
                      data-drop-over={String(isNewPageSpaceDropOver)}
                      className={`mt-0.5 rounded px-2 min-h-[28px] flex items-center text-[11px] transition-colors ${
                        isNewPageSpaceDropOver
                          ? "bg-accent/25 ring-1 ring-inset ring-accent text-text-primary"
                          : "text-transparent"
                      }`}
                    >
                      {isNewPageSpaceDropOver ? (
                        <span className="truncate">{formatNewPageDropHint(entry.name)}</span>
                      ) : (
                        <span aria-hidden="true">&nbsp;</span>
                      )}
                    </div>
                  )}
                </div>
              )}
            </section>
          );
        })}

        {/* Host workflow shortcuts — Link new host & Add existing host */}
        <div
          data-testid="grid-v2-sidebar-host-actions"
          className="pt-1.5 border-t border-border/50 flex flex-wrap items-center gap-1"
        >
          <button
            type="button"
            data-testid="sidebar-link-new-host"
            onClick={() => {
              openSettings(SETTINGS_PLACES.linkHost);
              onDestinationSelected?.();
            }}
            className="flex-1 min-w-[90px] flex items-center justify-center gap-1 rounded border border-border/70 px-1.5 py-1 min-h-[26px] coarse:min-h-[36px] text-[11px] text-text-secondary hover:text-text-primary hover:bg-bg-chrome-raised transition-colors"
          >
            <PlusIcon size={11} />
            <span className="truncate">Link new host</span>
          </button>
          <button
            type="button"
            data-testid="sidebar-add-existing-host"
            onClick={() => {
              openSettings(SETTINGS_PLACES.addHost);
              onDestinationSelected?.();
            }}
            className="flex-1 min-w-[90px] flex items-center justify-center gap-1 rounded border border-border/70 px-1.5 py-1 min-h-[26px] coarse:min-h-[36px] text-[11px] text-text-secondary hover:text-text-primary hover:bg-bg-chrome-raised transition-colors"
          >
            <span className="truncate">Add existing host</span>
          </button>
        </div>

        {/* Plans Section */}
        <div className="pt-2 border-t border-border/60">
          <PlansSection
            activePlanId={activePlanId ?? null}
            onOpenPlan={onOpenPlan ?? (() => {})}
            onOpenPlanQueue={onOpenPlanQueue ?? (() => {})}
            onOpenWorkspace={onOpenWorkspace ?? (() => {})}
            onSidebarResizeStart={onSidebarResizeStart}
          />
        </div>
      </div>

      {/* Lower navigation links */}
      <div className="border-t border-border px-2 py-1.5 space-y-0.5 shrink-0">
        {onOpenHostOverview && (
          <button
            type="button"
            data-testid="grid-v2-nav-host-overview"
            onClick={() => {
              onOpenHostOverview();
              onDestinationSelected?.();
            }}
            className="w-full flex items-center gap-2 rounded px-2 py-1 min-h-[26px] coarse:min-h-[36px] text-left text-text-secondary hover:text-text-primary hover:bg-bg-chrome-raised transition-colors"
          >
            <HardDriveIcon size={13} className="shrink-0" />
            <span className="truncate">Host overview</span>
          </button>
        )}
        <button
          type="button"
          data-testid="grid-v2-nav-welcome"
          onClick={() => {
            if (onOpenWelcome) {
              onOpenWelcome();
            } else if (clientTabs) {
              clientTabs.openClientTab({ kind: "welcome" });
            }
            onDestinationSelected?.();
          }}
          className="w-full flex items-center gap-2 rounded px-2 py-1 min-h-[26px] coarse:min-h-[36px] text-left text-text-secondary hover:text-text-primary hover:bg-bg-chrome-raised transition-colors"
        >
          <SparklesIcon size={13} className="shrink-0" />
          <span className="truncate">Welcome</span>
        </button>
        <button
          type="button"
          data-testid="grid-v2-nav-settings"
          onClick={() => {
            if (onOpenSettings) {
              onOpenSettings();
            } else if (hasSettingsDialogProvider) {
              openSettings(SETTINGS_PLACES.general);
            } else if (clientTabs) {
              clientTabs.openClientTab({ kind: "settings", settingsSection: "general" });
            } else {
              openSettings(SETTINGS_PLACES.general);
            }
            onDestinationSelected?.();
          }}
          className="w-full flex items-center justify-between gap-2 rounded px-2 py-1 min-h-[26px] coarse:min-h-[36px] text-left text-text-secondary hover:text-text-primary hover:bg-bg-chrome-raised transition-colors"
        >
          <span className="flex items-center gap-2 min-w-0">
            <span className="shrink-0">
              <GearIcon size={13} />
            </span>
            <span className="truncate">Settings</span>
          </span>
          <kbd className="text-[10px] text-text-secondary shrink-0">⌘ ,</kbd>
        </button>
      </div>

      {/* Live drag feedback / cross-host refusal banner */}
      {(dragNote || dragNotice) && (
        <div
          role="status"
          data-testid={dragNote ? "grid-v2-drag-note" : "grid-v2-drag-notice"}
          className="fixed left-1/2 bottom-9 -translate-x-1/2 z-50 rounded-md border border-border bg-bg-card px-3.5 py-2 text-xs font-mono text-text-primary shadow-xl pointer-events-none whitespace-nowrap"
        >
          {dragNote ?? dragNotice}
        </div>
      )}
    </nav>
  );
}
