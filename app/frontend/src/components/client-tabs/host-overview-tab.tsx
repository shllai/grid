/**
 * Ephemeral `<host> · Host` client-local shell tab.
 *
 * Mounted inside `GridV2ClientTabBody` without leaving the workspace shell.
 * Sections (in priority order):
 * 1. Post-Reboot Restore card (shown at top whenever `lost_terminal_count > 0`
 *    on the target host) — grouped by Page, per-tab selection, cwd, resumable
 *    agent vs. fresh-shell badge, agent-resume toggle, `Respawn Selected`
 *    (`POST /api/grid/tabs/respawn-batch`), inline partial-failure reporting,
 *    and `Dismiss`.
 * 2. Host Health — `SystemCard` + `HostMetrics` (CPU, Memory, Disk, Load).
 * 3. Listening Services — auto-detected TCP ports with 1-click `Open Webview Tab`
 *    (`/proxy/:port/`) on the target host.
 * 4. Repos (`hop`) — filterable repo list, `Scan with hop` (with `-p` preview),
 *    `Clone & new`, and `+ New Page` in repo on the target host.
 *
 * Intentionally omits Pages and Plans grids (owned by `GridV2Sidebar` and the
 * Plan picker) and never issues `POST /api/grid/*` mutations on mount.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  getHopRepos,
  scanHopRepos,
  type HopRepo,
  type HopReposResponse,
} from "@/api/client";
import { Control, controlClass } from "@/components/control";
import { HostMetrics } from "@/components/host-metrics";
import { SectionHeading } from "@/components/section-heading";
import { SystemCard } from "@/components/system-card";
import { useOptionalToast } from "@/components/toast";
import { useClientTabs, type ClientTab } from "@/contexts/client-tabs-context";
import {
  formatHostStatusLabel,
  useOptionalGridV2Workspace,
} from "@/contexts/grid-v2-workspace-context";
import { useOptionalInstanceName } from "@/contexts/instance-name-context";
import {
  useOptionalHostMetrics,
  useOptionalHostServices,
} from "@/contexts/session-context";
import { abbreviateHomePath } from "@/lib/format";
import {
  resolvePageDisplayTitle,
  resolveTabDisplayTitle,
} from "@/lib/grid-v2-display-name";
import { useHostConnection } from "@/lib/host-connection";
import { shortHostLabel } from "@/lib/host-label";
import {
  getOpenWorkspacesForRepo,
  nextWorkspaceNameForRepo,
  openWorkspacesByPath,
} from "@/lib/workspace-launcher";
import type { ProjectSession } from "@/types";
import {
  countLostTerminals,
  isTabRestorable,
  type ReconciledTabV2,
  type RespawnTabBatchResultV2,
  type ResumableAgentV2,
  type TabV2,
  type TerminalLiveState,
} from "@/types/grid-v2";

function isWellKnownPort(port: number): boolean {
  return port < 1024;
}

function shellSingleQuote(value: string): string {
  return `'${value.replace(/'/g, `'\\''`)}'`;
}

const EMPTY_RECONCILED_TABS: Record<string, ReconciledTabV2> = {};

interface RestorableTerminalItem {
  tab: TabV2;
  reconciled?: ReconciledTabV2;
  pageId: string;
  pageTitle: string;
  title: string;
  cwd: string;
  state: TerminalLiveState;
  resumableAgent?: ResumableAgentV2;
}

interface RestorablePageGroup {
  pageId: string;
  pageTitle: string;
  items: RestorableTerminalItem[];
}

function stateBadgeLabel(state: TerminalLiveState): string {
  switch (state) {
    case "exited":
      return "exited";
    case "restorable":
      return "restorable";
    case "missing":
      return "lost";
    case "daemon_unavailable":
      return "engine offline";
    default:
      return state;
  }
}

export interface HostOverviewTabProps {
  tab: ClientTab;
}

export function HostOverviewTab({ tab }: HostOverviewTabProps) {
  const { openClientTab, focusClientTab, splitBeside } = useClientTabs();
  const wsCtx = useOptionalGridV2Workspace();
  const hostConn = useHostConnection();
  const toast = useOptionalToast();
  const instanceNameCtx = useOptionalInstanceName();
  const hostMetrics = useOptionalHostMetrics();
  const hostServices = useOptionalHostServices();

  const targetHost = useMemo(() => {
    if (!wsCtx) return undefined;
    if (tab.hostKey || tab.hostId) {
      const matched = wsCtx.hosts.find(
        (h) =>
          (tab.hostKey && h.hostKey === tab.hostKey) ||
          (tab.hostId && h.hostId === tab.hostId),
      );
      if (matched) return matched;
    }
    return wsCtx.hosts.find((h) => h.hostKey === wsCtx.hostKey) ?? wsCtx.hosts[0];
  }, [tab.hostId, tab.hostKey, wsCtx]);

  const targetHostKey = targetHost?.hostKey ?? "";
  const targetConnection = targetHost?.connection;
  const targetWorkspace = targetHost?.workspace ?? null;
  const targetReconciledTabs = targetHost?.reconciledTabs ?? EMPTY_RECONCILED_TABS;

  // --- 1. Post-Reboot Restore state ---
  const restorableGroups = useMemo<RestorablePageGroup[]>(() => {
    if (!targetWorkspace) return [];
    const byPage = new Map<string, RestorableTerminalItem[]>();
    const pageTitles = new Map<string, string>();

    for (const pageId of targetWorkspace.page_order) {
      const page = targetWorkspace.pages[pageId];
      if (!page) continue;
      pageTitles.set(
        pageId,
        resolvePageDisplayTitle(page, targetWorkspace, targetReconciledTabs),
      );
    }

    for (const t of Object.values(targetWorkspace.tabs)) {
      if (t.kind !== "terminal") continue;
      const rec = targetReconciledTabs[t.id];
      if (!isTabRestorable(rec)) continue;
      const cwd =
        rec?.terminal?.last_cwd ||
        rec?.terminal?.cwd ||
        t.terminal?.spawn?.cwd ||
        "";
      const pageTitle =
        pageTitles.get(t.page_id) ??
        targetWorkspace.pages[t.page_id]?.title ??
        t.page_id;
      const item: RestorableTerminalItem = {
        tab: t,
        reconciled: rec,
        pageId: t.page_id,
        pageTitle,
        title: resolveTabDisplayTitle(t, rec),
        cwd,
        state: rec?.terminal?.state ?? "restorable",
        resumableAgent: rec?.terminal?.resumable_agent,
      };
      const existing = byPage.get(t.page_id);
      if (existing) existing.push(item);
      else byPage.set(t.page_id, [item]);
    }

    const groups: RestorablePageGroup[] = [];
    const emitted = new Set<string>();
    for (const pageId of targetWorkspace.page_order) {
      const items = byPage.get(pageId);
      if (!items || items.length === 0) continue;
      emitted.add(pageId);
      groups.push({
        pageId,
        pageTitle: pageTitles.get(pageId) ?? pageId,
        items,
      });
    }
    for (const [pageId, items] of byPage.entries()) {
      if (emitted.has(pageId) || items.length === 0) continue;
      groups.push({
        pageId,
        pageTitle: pageTitles.get(pageId) ?? pageId,
        items,
      });
    }
    return groups;
  }, [targetReconciledTabs, targetWorkspace]);

  const restorableTabIds = useMemo(
    () => restorableGroups.flatMap((g) => g.items.map((it) => it.tab.id)),
    [restorableGroups],
  );
  const restorableIdKey = restorableTabIds.join(",");

  const lostTerminalCount = useMemo(() => {
    if (!targetHost) return 0;
    const fromHost =
      typeof targetHost.lostTerminalCount === "number"
        ? targetHost.lostTerminalCount
        : countLostTerminals(targetHost.workspaceData);
    return Math.max(fromHost, restorableTabIds.length);
  }, [restorableTabIds.length, targetHost]);

  const [selectedRestoreIds, setSelectedRestoreIds] = useState<Set<string>>(
    () => new Set(restorableTabIds),
  );
  const seenRestorableIdsRef = useRef<Set<string>>(new Set(restorableTabIds));
  const [resumeAgents, setResumeAgents] = useState(true);
  const [restoreDismissed, setRestoreDismissed] = useState(false);
  const [respawning, setRespawning] = useState(false);
  const [tabResults, setTabResults] = useState<Record<string, RespawnTabBatchResultV2>>({});
  const [restoreSummary, setRestoreSummary] = useState<string | null>(null);
  const [restoreRequestError, setRestoreRequestError] = useState<string | null>(null);
  const restoreSectionRef = useRef<HTMLElement | null>(null);

  // Sync checkbox selection as lost terminals appear or get respawned.
  useEffect(() => {
    const ids = restorableIdKey ? restorableIdKey.split(",") : [];
    const currentSet = new Set(ids);
    setSelectedRestoreIds((prev) => {
      const next = new Set<string>();
      for (const id of prev) {
        if (currentSet.has(id)) next.add(id);
      }
      for (const id of ids) {
        if (!seenRestorableIdsRef.current.has(id)) {
          next.add(id);
        }
      }
      seenRestorableIdsRef.current = currentSet;
      if (next.size === prev.size && [...next].every((id) => prev.has(id))) {
        return prev;
      }
      return next;
    });
  }, [restorableIdKey]);

  // Reset per-host restore state when switching host scope.
  const prevHostKeyRef = useRef(targetHostKey);
  useEffect(() => {
    if (prevHostKeyRef.current !== targetHostKey) {
      prevHostKeyRef.current = targetHostKey;
      const ids = restorableIdKey ? restorableIdKey.split(",") : [];
      setRestoreDismissed(false);
      setTabResults({});
      setRestoreSummary(null);
      setRestoreRequestError(null);
      seenRestorableIdsRef.current = new Set(ids);
      setSelectedRestoreIds(new Set(ids));
    }
  }, [restorableIdKey, targetHostKey]);

  // Clicking the sidebar `Restore N` pill sets/bumps `meta.focusRestoreSeq` to
  // un-dismiss the Restore card and scroll directly to it.
  const focusRestoreSeq = tab.meta?.focusRestoreSeq;
  useEffect(() => {
    if (focusRestoreSeq !== undefined) {
      setRestoreDismissed(false);
      restoreSectionRef.current?.scrollIntoView?.({ block: "nearest" });
    }
  }, [focusRestoreSeq]);

  const selectedCount = useMemo(
    () => restorableTabIds.filter((id) => selectedRestoreIds.has(id)).length,
    [restorableTabIds, selectedRestoreIds],
  );
  const allSelected =
    restorableTabIds.length > 0 && selectedCount === restorableTabIds.length;

  const toggleRestoreTab = useCallback((tabId: string) => {
    setSelectedRestoreIds((prev) => {
      const next = new Set(prev);
      if (next.has(tabId)) next.delete(tabId);
      else next.add(tabId);
      return next;
    });
  }, []);

  const toggleSelectAllRestore = useCallback(() => {
    setSelectedRestoreIds(
      allSelected ? new Set() : new Set(restorableTabIds),
    );
  }, [allSelected, restorableTabIds]);

  const handleRespawnSelected = useCallback(async () => {
    if (!wsCtx || !targetHost || respawning) return;
    const ids = restorableTabIds.filter((id) => selectedRestoreIds.has(id));
    if (ids.length === 0) return;

    setRespawning(true);
    setRestoreRequestError(null);
    setRestoreSummary(null);
    try {
      const outcome = await wsCtx.respawnTabsBatchOnHost(
        targetHost.hostKey,
        ids,
        { resumeAgents },
      );
      if (!outcome.ok) {
        setRestoreRequestError(outcome.error.message);
        return;
      }

      const results = outcome.response.results ?? [];
      const nextMap: Record<string, RespawnTabBatchResultV2> = {};
      let respawnedCount = 0;
      let skippedCount = 0;
      let errorCount = 0;
      for (const r of results) {
        nextMap[r.tab_id] = r;
        if (r.status === "respawned") respawnedCount++;
        else if (r.status === "skipped") skippedCount++;
        else if (r.status === "error") errorCount++;
      }
      setTabResults(nextMap);

      const parts: string[] = [];
      if (respawnedCount > 0) {
        parts.push(
          `Respawned ${respawnedCount} terminal${respawnedCount === 1 ? "" : "s"}`,
        );
      }
      if (skippedCount > 0) {
        parts.push(`${skippedCount} skipped`);
      }
      if (errorCount > 0) {
        parts.push(`${errorCount} failed`);
      }
      const summary = parts.join(" · ") || "Restore complete";
      setRestoreSummary(summary);
      toast?.addToast(summary, errorCount > 0 ? "error" : "info");
    } catch (err) {
      setRestoreRequestError(
        err instanceof Error ? err.message : "Failed to respawn selected terminals",
      );
    } finally {
      setRespawning(false);
    }
  }, [
    respawning,
    restorableTabIds,
    resumeAgents,
    selectedRestoreIds,
    targetHost,
    toast,
    wsCtx,
  ]);

  // --- 3. Listening Services ---
  const [openingServicePort, setOpeningServicePort] = useState<number | null>(null);
  const orderedServices = useMemo(() => {
    const regular = hostServices.filter((s) => !isWellKnownPort(s.port));
    const wellKnown = hostServices.filter((s) => isWellKnownPort(s.port));
    const byPort = (
      a: (typeof hostServices)[number],
      b: (typeof hostServices)[number],
    ) => a.port - b.port;
    return regular.sort(byPort).concat(wellKnown.sort(byPort));
  }, [hostServices]);

  const handleOpenServiceWebview = useCallback(
    async (port: number) => {
      if (!wsCtx || !targetHost || !targetHost.available || openingServicePort !== null) {
        return;
      }
      setOpeningServicePort(port);
      try {
        const ws = targetHost.workspace;
        const firstPageId = ws?.selected_page_id || ws?.page_order[0];
        const tabSpec = {
          kind: "webview" as const,
          title: `port-${port}`,
          webview: { url: `/proxy/${port}/` },
        };

        let createdTabId: string | null = null;
        if (firstPageId) {
          const tabCreated = await wsCtx.createTopLeftTabOnHost(
            targetHost.hostKey,
            firstPageId,
            tabSpec,
            { focus: true },
          );
          createdTabId = tabCreated?.id ?? null;
        } else {
          const pageCreated = await wsCtx.createSoloPageOnHost(
            targetHost.hostKey,
            tabSpec,
            { title: "Services", select: true },
          );
          createdTabId = pageCreated?.tab.id ?? null;
        }

        if (!createdTabId) {
          toast?.addToast("Failed to open service webview tab", "error");
          return;
        }

        if (!splitBeside) {
          focusClientTab(null);
        }
        if (wsCtx.hostKey !== targetHost.hostKey) {
          wsCtx.selectHost(targetHost.hostKey);
        }
      } catch (err) {
        toast?.addToast(
          err instanceof Error ? err.message : "Failed to open service webview tab",
          "error",
        );
      } finally {
        setOpeningServicePort(null);
      }
    },
    [focusClientTab, openingServicePort, splitBeside, targetHost, toast, wsCtx],
  );

  // --- 4. Repos (hop) ---
  const [hopData, setHopData] = useState<HopReposResponse>({
    status: "missing",
    repos: [],
  });
  const [hopScanOpen, setHopScanOpen] = useState(false);
  const [hopScanDir, setHopScanDir] = useState("~/code");
  const [hopScanning, setHopScanning] = useState(false);
  const [hopScanPreview, setHopScanPreview] = useState<string | null>(null);
  const [hopFilter, setHopFilter] = useState("");
  const [launchingRepo, setLaunchingRepo] = useState<string | null>(null);

  const connFetchKey = targetConnection
    ? `${targetHostKey}:${targetConnection.origin}:${targetHost?.available ? "1" : "0"}`
    : "";

  useEffect(() => {
    if (!targetHost?.available) {
      setHopData({ status: "missing", repos: [] });
      return;
    }
    let cancelled = false;
    void getHopRepos(undefined, targetConnection)
      .then((res) => {
        if (!cancelled) setHopData(res);
      })
      .catch(() => {
        if (!cancelled) setHopData({ status: "missing", repos: [] });
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [connFetchKey]);

  const pageNames = useMemo(() => {
    if (!targetWorkspace) return [];
    return targetWorkspace.page_order
      .map((id) => targetWorkspace.pages[id])
      .filter((p): p is NonNullable<typeof p> => Boolean(p))
      .map((p) =>
        resolvePageDisplayTitle(p, targetWorkspace, targetReconciledTabs),
      );
  }, [targetReconciledTabs, targetWorkspace]);

  const hopOpenMap = useMemo(() => {
    const rec: Record<string, ProjectSession[] | undefined> = {};
    if (targetWorkspace) {
      for (const t of Object.values(targetWorkspace.tabs)) {
        const cwd =
          targetReconciledTabs[t.id]?.terminal?.cwd ?? t.terminal?.spawn?.cwd;
        if (cwd) {
          rec[t.id] = [
            {
              name: resolveTabDisplayTitle(t, targetReconciledTabs[t.id]),
              sessionPath: cwd,
              windows: [],
            },
          ];
        }
      }
    }
    return openWorkspacesByPath(rec, Object.keys(rec));
  }, [targetReconciledTabs, targetWorkspace]);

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

  const handleHopScan = useCallback(
    (dryRun = false) => {
      if (hopScanning || !targetHost?.available) return;
      const dir = hopScanDir.trim() || "~/code";
      setHopScanning(true);
      if (!dryRun) setHopScanPreview(null);
      void scanHopRepos(
        dir,
        dryRun ? { dryRun: true } : undefined,
        targetConnection,
      )
        .then((res) => {
          setHopScanning(false);
          if (dryRun) {
            setHopScanPreview(res.output || "(no changes)");
            return;
          }
          setHopScanPreview(null);
          setHopScanOpen(false);
          setHopData({
            status: res.status,
            configPath: res.configPath,
            repos: res.repos,
          });
          toast?.addToast(
            res.repos.length > 0
              ? `Registered ${res.repos.length} repos with hop`
              : "hop scan complete — no repositories found",
          );
        })
        .catch((err: unknown) => {
          setHopScanning(false);
          toast?.addToast(
            err instanceof Error ? err.message : "Failed to run hop scan",
            "error",
          );
        });
    },
    [hopScanning, hopScanDir, targetConnection, targetHost?.available, toast],
  );

  const handleHopLaunch = useCallback(
    async (repo: HopRepo) => {
      if (!wsCtx || !targetHost || !targetHost.available || launchingRepo) return;
      const targetName = nextWorkspaceNameForRepo(repo, pageNames);
      const repoKey = `${repo.group}:${repo.name}:${repo.path}`;
      setLaunchingRepo(repoKey);
      try {
        const spec = repo.cloned
          ? {
              kind: "terminal" as const,
              title: "Terminal",
              terminal: {
                spawn: { cwd: repo.path },
              },
            }
          : {
              kind: "terminal" as const,
              title: repo.name || "Clone",
              terminal: {
                spawn: {
                  argv: [
                    "sh",
                    "-lc",
                    `hop clone ${shellSingleQuote(repo.name)}; exec "\${SHELL:-sh}"`,
                  ],
                },
              },
            };

        const created = await wsCtx.createSoloPageOnHost(
          targetHost.hostKey,
          spec,
          { title: targetName, select: true },
        );
        if (!created) {
          toast?.addToast(
            repo.cloned
              ? "Failed to create Page in repo"
              : "Failed to start clone Page",
            "error",
          );
          return;
        }
        if (!splitBeside) {
          focusClientTab(null);
        }
        if (wsCtx.hostKey !== targetHost.hostKey) {
          wsCtx.selectHost(targetHost.hostKey);
        }
      } catch (err) {
        toast?.addToast(
          err instanceof Error ? err.message : "Failed to launch repo Page",
          "error",
        );
      } finally {
        setLaunchingRepo(null);
      }
    },
    [focusClientTab, launchingRepo, pageNames, splitBeside, targetHost, toast, wsCtx],
  );

  // --- Header & unavailable / empty rendering ---
  const hostName = targetHost?.name ?? tab.hostName ?? hostConn.name ?? "Host";
  const statusLabel = targetHost
    ? formatHostStatusLabel(targetHost)
    : hostConn.status === "connected"
      ? "Connected"
      : "Offline";

  const showRestoreCard = lostTerminalCount > 0 && !restoreDismissed;

  return (
    <div
      data-testid="grid-v2-client-view-host-overview"
      data-client-tab-id={tab.id}
      data-client-tab-kind="host-overview"
      data-host-key={targetHostKey}
      className="flex-1 h-full min-h-0 overflow-y-auto bg-bg-primary p-4 sm:p-6 font-mono text-xs text-text-primary"
    >
      <div className="mx-auto max-w-3xl space-y-6">
        {/* Host header */}
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border pb-3">
          <div className="space-y-0.5 min-w-0">
            <h1 className="text-base font-semibold text-text-primary truncate">
              {hostName}
            </h1>
            {targetHost?.connection.origin && (
              <div className="text-[11px] text-text-secondary truncate">
                {targetHost.connection.origin}
              </div>
            )}
          </div>
          <div className="flex items-center gap-2 shrink-0">
            {lostTerminalCount > 0 && restoreDismissed && (
              <button
                type="button"
                data-testid="host-restore-reopen-btn"
                onClick={() => setRestoreDismissed(false)}
                className="rounded-full border border-signal-yellow/60 bg-signal-yellow/10 px-2 py-0.5 text-[11px] text-signal-yellow hover:bg-signal-yellow/20 transition-colors"
              >
                Restore {lostTerminalCount}
              </button>
            )}
            <span
              data-testid="client-host-overview-status"
              className="rounded border border-border bg-bg-card px-2 py-0.5 text-[11px] text-text-secondary"
            >
              {statusLabel}
            </span>
          </div>
        </div>

        {!targetHost ? (
          <p className="text-text-secondary">
            No host is currently selected. Connect or add a host to inspect its health, services, and repositories.
          </p>
        ) : !targetHost.available ? (
          <div className="space-y-2 rounded border border-border bg-bg-card p-3">
            <div className="text-text-primary font-medium">
              {targetHost.name} is unavailable ({statusLabel})
            </div>
            <div className="text-text-secondary">
              {targetHost.connection.error ||
                targetHost.error?.message ||
                "Host is offline."}
            </div>
            <Control
              variant="chip"
              data-testid="client-host-overview-open-recovery"
              onClick={() =>
                openClientTab({
                  kind: "host-recovery",
                  hostKey: targetHost.hostKey,
                  hostId: targetHost.hostId,
                  hostName: targetHost.name,
                })
              }
            >
              Open Recovery
            </Control>
          </div>
        ) : (
          <>
            {/* 1. POST-REBOOT RESTORE CARD */}
            {showRestoreCard && (
              <section
                ref={restoreSectionRef}
                aria-label="Post-Reboot Restore"
                data-testid="host-restore-card"
                className="rounded border border-signal-yellow/50 bg-bg-card p-4 space-y-3"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2 min-w-0">
                    <h2 className="text-sm font-semibold text-text-primary">
                      Post-Reboot Restore
                    </h2>
                    <span
                      data-testid="host-restore-count"
                      className="rounded-full border border-signal-yellow/60 bg-signal-yellow/10 px-2 py-0.5 text-[10px] font-semibold text-signal-yellow"
                    >
                      {lostTerminalCount} lost terminal
                      {lostTerminalCount === 1 ? "" : "s"}
                    </span>
                  </div>
                  {restorableTabIds.length > 0 && (
                    <button
                      type="button"
                      data-testid="host-restore-select-all"
                      onClick={toggleSelectAllRestore}
                      className="rounded border border-border px-2 py-0.5 text-[11px] text-text-secondary hover:text-text-primary hover:border-text-secondary transition-colors"
                    >
                      {allSelected ? "Deselect all" : "Select all"}
                    </button>
                  )}
                </div>

                <p className="text-text-secondary text-[11px] leading-relaxed">
                  Select exited or lost terminal tabs to respawn in place while preserving tab IDs, layouts, working directories, and Operator bindings.
                </p>

                {restoreSummary && (
                  <div
                    role="status"
                    data-testid="host-restore-summary"
                    className="rounded border border-border bg-bg-inset px-2.5 py-1.5 text-[11px] text-text-primary"
                  >
                    {restoreSummary}
                  </div>
                )}

                {restoreRequestError && (
                  <div
                    role="alert"
                    data-testid="host-restore-request-error"
                    className="rounded border border-signal-red/50 bg-signal-red/10 px-2.5 py-1.5 text-[11px] text-signal-red"
                  >
                    {restoreRequestError}
                  </div>
                )}

                <div className="space-y-3">
                  {restorableGroups.map((group) => (
                    <div
                      key={group.pageId}
                      data-testid={`host-restore-page-group-${group.pageId}`}
                      className="space-y-1.5"
                    >
                      <div className="text-[10px] font-bold uppercase tracking-[0.12em] text-text-secondary">
                        {group.pageTitle}
                      </div>
                      <div className="space-y-1">
                        {group.items.map((item) => {
                          const checked = selectedRestoreIds.has(item.tab.id);
                          const result = tabResults[item.tab.id];
                          const isError = result?.status === "error";
                          return (
                            <div
                              key={item.tab.id}
                              data-testid={`host-restore-tab-row-${item.tab.id}`}
                              className={`rounded border px-2.5 py-2 transition-colors ${
                                isError
                                  ? "border-signal-red/60 bg-signal-red/5"
                                  : "border-border bg-bg-primary/60"
                              }`}
                            >
                              <label className="flex flex-wrap items-center gap-2 cursor-pointer">
                                <input
                                  type="checkbox"
                                  data-testid={`host-restore-checkbox-${item.tab.id}`}
                                  checked={checked}
                                  disabled={respawning}
                                  onChange={() => toggleRestoreTab(item.tab.id)}
                                  className="accent-accent-green h-3.5 w-3.5 shrink-0"
                                />
                                <span className="font-medium text-text-primary truncate min-w-0">
                                  {item.title}
                                </span>
                                <span className="rounded border border-border bg-bg-inset px-1.5 py-0.5 text-[10px] text-text-secondary shrink-0">
                                  {stateBadgeLabel(item.state)}
                                </span>
                                {item.resumableAgent ? (
                                  <span
                                    data-testid={`host-restore-badge-${item.tab.id}`}
                                    data-badge-kind="resumable-agent"
                                    className="rounded border border-accent-green/50 bg-accent-green/10 px-1.5 py-0.5 text-[10px] text-accent-green shrink-0"
                                  >
                                    Resume {item.resumableAgent.agent}
                                  </span>
                                ) : (
                                  <span
                                    data-testid={`host-restore-badge-${item.tab.id}`}
                                    data-badge-kind="fresh-shell"
                                    className="rounded border border-border bg-bg-inset px-1.5 py-0.5 text-[10px] text-text-secondary shrink-0"
                                  >
                                    Fresh shell
                                  </span>
                                )}
                                {item.cwd && (
                                  <span
                                    data-testid={`host-restore-cwd-${item.tab.id}`}
                                    title={item.cwd}
                                    className="ml-auto text-[11px] text-text-secondary truncate max-w-full sm:max-w-[260px]"
                                  >
                                    {abbreviateHomePath(item.cwd)}
                                  </span>
                                )}
                              </label>
                              {isError && (
                                <div
                                  role="alert"
                                  data-testid={`host-restore-error-${item.tab.id}`}
                                  className="mt-1.5 pl-5 text-[11px] text-signal-red"
                                >
                                  {result.error || result.reason || "Failed to respawn terminal"}
                                </div>
                              )}
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  ))}
                </div>

                <label className="flex items-center gap-2 pt-1 cursor-pointer select-none">
                  <input
                    type="checkbox"
                    data-testid="host-restore-resume-toggle"
                    checked={resumeAgents}
                    disabled={respawning}
                    onChange={(e) => setResumeAgents(e.target.checked)}
                    className="accent-accent-green h-3.5 w-3.5 shrink-0"
                  />
                  <span className="text-[11px] text-text-primary">
                    Resume AI agent conversations at composer (no auto-send)
                  </span>
                </label>

                <div className="flex flex-wrap items-center gap-2 pt-1">
                  <button
                    type="button"
                    data-testid="host-restore-respawn-btn"
                    disabled={respawning || selectedCount === 0}
                    onClick={() => void handleRespawnSelected()}
                    className={`${controlClass({ variant: "wide" })} disabled:opacity-50 disabled:cursor-not-allowed`}
                  >
                    {respawning
                      ? "Respawning…"
                      : selectedCount > 0
                        ? `Respawn Selected (${selectedCount})`
                        : "Respawn Selected"}
                  </button>
                  <button
                    type="button"
                    data-testid="host-restore-dismiss-btn"
                    disabled={respawning}
                    onClick={() => setRestoreDismissed(true)}
                    className="rounded border border-border px-2.5 py-1 text-xs text-text-secondary hover:text-text-primary hover:border-text-secondary transition-colors disabled:opacity-50"
                  >
                    Dismiss
                  </button>
                </div>
              </section>
            )}

            {/* 2. HOST HEALTH */}
            <section
              aria-label="Host health"
              data-testid="host-overview-health-section"
              className="max-w-md"
            >
              <SectionHeading label="Host Health" className="mb-2" />
              <SystemCard
                hostData={targetHost.workspaceData}
                connection={targetConnection}
              />
              {hostMetrics && (
                <div className="text-xs text-text-secondary font-mono truncate mb-2">
                  {instanceNameCtx?.instanceName ??
                    shortHostLabel(hostMetrics.hostname)}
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

            {/* 3. LISTENING SERVICES */}
            <section
              aria-label="Listening Services"
              data-testid="host-overview-services-section"
              className="max-w-md"
            >
              <SectionHeading label="Listening Services" className="mb-2" />
              {orderedServices.length === 0 ? (
                <div className="text-xs text-text-secondary">
                  No services — listening TCP ports appear here automatically
                </div>
              ) : (
                <div className="flex flex-col gap-1.5">
                  {orderedServices.map((svc) => (
                    <div
                      key={svc.port}
                      data-testid={`host-service-row-${svc.port}`}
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
                        data-testid={`host-service-open-webview-${svc.port}`}
                        disabled={openingServicePort !== null}
                        onClick={() => void handleOpenServiceWebview(svc.port)}
                        className="shrink-0 text-xs px-2 py-1 border border-border rounded text-text-secondary hover:text-text-primary hover:border-text-secondary transition-colors disabled:opacity-50"
                      >
                        {openingServicePort === svc.port
                          ? "Opening…"
                          : "Open Webview Tab"}
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </section>

            {/* 4. REPOS (HOP) */}
            {hopData.status === "unconfigured" && (
              <section
                aria-label="Repos (hop)"
                data-testid="host-hop-section"
                className="max-w-xl"
              >
                <SectionHeading label="Repos (hop)" className="mb-2" />
                <div className="rounded border border-dashed border-accent-green/60 bg-accent-green/10 p-4">
                  <div className="text-sm font-medium text-text-primary">
                    Scan repos with hop
                  </div>
                  <p className="mt-1 text-xs text-text-secondary">
                    <code>~/.config/hop/hop.yaml</code> isn&apos;t set up yet. Scan your
                    code folder once to launch any repo as a Page in 1 click.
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
                      {hopScanning ? "Scanning…" : "Scan with hop"}
                    </button>
                  </div>
                  {hopScanPreview !== null && (
                    <div className="mt-3 flex flex-col gap-1.5 rounded border border-border bg-bg-inset p-2">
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
              </section>
            )}

            {hopData.status === "ready" && (
              <section aria-label="Repos (hop)" data-testid="host-hop-section">
                <SectionHeading label="Repos (hop)" className="mb-2" />
                <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2 text-xs font-mono text-text-secondary">
                    <span>
                      {hopData.repos.length} repo
                      {hopData.repos.length !== 1 ? "s" : ""}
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
                      ↻ Scan with hop
                    </button>
                  </div>
                  {hopData.repos.length > 0 && (
                    <input
                      type="text"
                      data-testid="host-hop-filter"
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
                {filteredHopRepos.length === 0 ? (
                  <div className="text-xs text-text-secondary">
                    No matching repositories.
                  </div>
                ) : (
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
                    {filteredHopRepos.map((repo) => {
                      const openList = getOpenWorkspacesForRepo(repo, hopOpenMap);
                      const repoKey = `${repo.group}:${repo.name}:${repo.path}`;
                      return (
                        <div
                          key={repoKey}
                          data-testid={`host-hop-repo-${repo.name}`}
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
                              data-testid={`host-hop-launch-${repo.name}`}
                              disabled={launchingRepo !== null}
                              onClick={() => void handleHopLaunch(repo)}
                              className="rounded border border-border bg-bg-inset px-2 py-1 font-mono text-xs text-text-secondary hover:border-accent-green hover:text-text-primary disabled:opacity-50"
                            >
                              {repo.cloned ? "+ New Page" : "Clone & new"}
                            </button>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}
              </section>
            )}
          </>
        )}
      </div>
    </div>
  );
}
