/**
 * Compact Grid Pages footer.
 *
 * Displays live host-scoped context:
 *   host · Page / Tab · branch · gridd · terminal count · activity · shortcuts
 *
 * Mounted in `<Shell statusBarChildren>` on desktop (>= 640px) and in a
 * compact single-row mobile footer bar at < 640px with zero horizontal
 * overflow. Strictly excludes private engine/terminal/pane IDs.
 */

import { useEffect, useMemo, useRef, useState } from "react";
import { GearIcon, HostSectionIcon, KeyboardIcon } from "@/components/sidebar/icons";
import { statusDotState } from "@/components/pr-status-model";
import { Tip } from "@/components/tip";
import { useOptionalChromeState } from "@/contexts/chrome-context";
import {
  clientTabKindMeta,
  useOptionalClientTabs,
} from "@/contexts/client-tabs-context";
import { useSettingsDialog } from "@/contexts/settings-dialog-context";
import {
  formatHostStatusLabel,
  useGridV2Workspace,
  type GridV2HostEntry,
} from "@/contexts/grid-v2-workspace-context";
import {
  resolvePageDisplayTitle,
  resolveTabDisplayTitle,
} from "@/lib/grid-v2-display-name";
import {
  extractTabPrAndBranch,
  gridV2TabToWindowInfo,
} from "@/lib/grid-v2-view-adapters";
import type { DaemonHealthV2, TabKind } from "@/types/grid-v2";
import { GlobeIcon, WorkflowIcon } from "./grid-v2-sidebar-rows";

function PanelsTopLeftIcon({ size = 12 }: { size?: number }) {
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
    >
      <rect width="18" height="18" x="3" y="3" rx="2" />
      <path d="M3 9h18" />
      <path d="M9 21V9" />
    </svg>
  );
}

function TerminalGlyph({ size = 12 }: { size?: number }) {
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
    >
      <path d="m7 11 2-2-2-2" />
      <path d="M11 13h4" />
      <rect width="18" height="18" x="3" y="3" rx="2" />
    </svg>
  );
}

function GitBranchIcon({ size = 12 }: { size?: number }) {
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
    >
      <path d="M15 6a9 9 0 0 0-9 9V3" />
      <circle cx="18" cy="6" r="3" />
      <circle cx="6" cy="18" r="3" />
    </svg>
  );
}

function KindIcon({ kind, size = 12 }: { kind: TabKind; size?: number }) {
  switch (kind) {
    case "terminal":
      return <TerminalGlyph size={size} />;
    case "plan":
      return <WorkflowIcon size={size} className="text-signal-purple" />;
    case "webview":
      return <GlobeIcon size={size} />;
    case "settings":
      return <GearIcon size={size} />;
  }
}

function griddHealthMeta(
  hostEntry: GridV2HostEntry | undefined,
  engine: DaemonHealthV2 | null,
): { dotClass: string; label: string; title: string } {
  if (hostEntry && !hostEntry.available) {
    const label = formatHostStatusLabel(hostEntry);
    return {
      dotClass: "bg-signal-red",
      label: `gridd · ${label}`,
      title: `gridd (${label})`,
    };
  }
  if (!engine) {
    return {
      dotClass: "bg-text-secondary/50",
      label: "gridd",
      title: "gridd status unknown",
    };
  }
  if (engine.status === "running" || engine.reachable) {
    return {
      dotClass: "bg-accent-green",
      label: "gridd",
      title: "gridd connected",
    };
  }
  if (engine.status === "not_started") {
    return {
      dotClass: "bg-accent-green/60",
      label: "gridd",
      title: "gridd standby (lazy start)",
    };
  }
  return {
    dotClass: "bg-signal-red",
    label: "gridd",
    title: `gridd ${engine.status ?? "unreachable"}`,
  };
}

export interface GridV2FooterProps {
  /** Mobile compact layout (< 640px): shows host, Page / Tab, and activity without overflow. */
  compact?: boolean;
}

export function GridV2Footer({ compact = false }: GridV2FooterProps) {
  const {
    hostKey,
    hosts,
    workspace,
    engine,
    selectedPage,
    focusedTab,
    reconciledTabs,
    selectHost,
    selectTab,
  } = useGridV2Workspace();
  const clientTabs = useOptionalClientTabs();
  const activeClientTab = clientTabs?.activeClientTab ?? null;
  const chromeState = useOptionalChromeState();
  const sidebarOpen = chromeState?.sidebarOpen ?? false;
  const { isOpen: settingsOpen, openSettings, closeSettings } = useSettingsDialog();

  const [popover, setPopover] = useState<"hosts" | "activity" | "shortcuts" | null>(null);
  const hostBtnRef = useRef<HTMLButtonElement>(null);
  const activityBtnRef = useRef<HTMLButtonElement>(null);
  const popRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!popover) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        setPopover(null);
      }
    };
    const onMouseDown = (e: MouseEvent) => {
      const target = e.target as Node;
      if (
        popRef.current?.contains(target) ||
        hostBtnRef.current?.contains(target) ||
        activityBtnRef.current?.contains(target)
      ) {
        return;
      }
      setPopover(null);
    };
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("mousedown", onMouseDown);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("mousedown", onMouseDown);
    };
  }, [popover]);

  const activeHost = useMemo(
    () => hosts.find((h) => h.hostKey === hostKey) ?? hosts[0],
    [hosts, hostKey],
  );

  const focusedBranch = useMemo(() => {
    if (!focusedTab || focusedTab.kind !== "terminal") return undefined;
    const rec = reconciledTabs[focusedTab.id];
    return extractTabPrAndBranch(focusedTab, rec).gitBranch;
  }, [focusedTab, reconciledTabs]);

  const terminalMetrics = useMemo(() => {
    if (!workspace) {
      return {
        terminalCount: 0,
        waitingTabs: [] as Array<{ tabId: string; title: string; state: "waiting" | "working" }>,
        waitingCount: 0,
        runningCount: 0,
      };
    }
    let terminalCount = 0;
    const waitingTabs: Array<{ tabId: string; title: string; state: "waiting" | "working" }> = [];
    let waitingCount = 0;
    let runningCount = 0;

    for (const tab of Object.values(workspace.tabs)) {
      if (tab.kind !== "terminal") continue;
      terminalCount++;
      const rec = reconciledTabs[tab.id];
      const winInfo = gridV2TabToWindowInfo(tab, rec, workspace, false);
      const exec = statusDotState(winInfo).execution;
      if (exec === "waiting") {
        waitingCount++;
        waitingTabs.push({
          tabId: tab.id,
          title: resolveTabDisplayTitle(tab, rec),
          state: "waiting",
        });
      } else if (exec === "working") {
        runningCount++;
        waitingTabs.push({
          tabId: tab.id,
          title: resolveTabDisplayTitle(tab, rec),
          state: "working",
        });
      }
    }
    return { terminalCount, waitingTabs, waitingCount, runningCount };
  }, [workspace, reconciledTabs]);

  const activitySummary = useMemo(() => {
    if (hosts.length === 0) {
      return {
        text: "Offline",
        toneClass: "text-text-secondary",
      };
    }
    if (activeHost && !activeHost.available) {
      return {
        text: formatHostStatusLabel(activeHost),
        toneClass: "text-signal-red",
      };
    }
    if (terminalMetrics.waitingCount > 0) {
      return {
        text: `${terminalMetrics.waitingCount} waiting`,
        toneClass: "text-signal-yellow",
      };
    }
    if (terminalMetrics.runningCount > 0) {
      return {
        text: `${terminalMetrics.runningCount} running`,
        toneClass: "text-signal-blue",
      };
    }
    return {
      text: activeHost?.isLocal ? "Local" : "Idle",
      toneClass: "text-text-secondary",
    };
  }, [hosts.length, activeHost, terminalMetrics.runningCount, terminalMetrics.waitingCount]);

  const gridd = griddHealthMeta(activeHost, engine);
  const hostDotClass =
    hosts.length === 0
      ? "bg-text-secondary/50"
      : activeHost?.available
        ? "bg-accent-green"
        : "bg-signal-red";

  return (
    <div
      role="region"
      aria-label="Workspace footer"
      data-testid="grid-v2-footer"
      className="rk-status-bar relative flex items-center justify-between gap-3 h-[var(--rk-status-bar-height)] border-t border-border bg-bg-chrome px-3 font-mono text-[10.5px] leading-none text-text-secondary overflow-hidden select-none w-full"
    >
      {/* Left cluster: Host · Page / Tab */}
      <div className="flex items-center gap-2.5 min-w-0 flex-1">
        <button
          ref={hostBtnRef}
          type="button"
          data-testid="grid-v2-footer-host-btn"
          aria-expanded={popover === "hosts"}
          title="Switch host"
          onClick={() => setPopover((p) => (p === "hosts" ? null : "hosts"))}
          className="inline-flex items-center gap-1.5 shrink-0 text-text-primary hover:text-accent transition-colors py-1"
        >
          <span
            aria-hidden="true"
            className={`inline-block w-1.5 h-1.5 rounded-full ${hostDotClass}`}
          />
          <span>
            {hosts.length === 0
              ? "No hosts"
              : (activeHost?.name ?? workspace?.name ?? "Host")}
          </span>
        </button>

        <div
          data-testid="grid-v2-footer-page-tab"
          className="flex items-center gap-1.5 min-w-0 truncate text-text-primary"
        >
          {activeClientTab && (!selectedPage || !clientTabs?.splitBeside) ? (
            <span className="inline-flex items-center gap-1 min-w-0 truncate text-text-primary">
              <span aria-hidden="true" className="text-text-muted shrink-0">
                {clientTabKindMeta(activeClientTab.kind).glyph}
              </span>
              <span className="truncate">{activeClientTab.title}</span>
              <span className="text-[9.5px] text-text-muted shrink-0">(local)</span>
            </span>
          ) : (
            <>
              <span className="inline-flex items-center gap-1 min-w-0 truncate text-text-secondary">
                <PanelsTopLeftIcon size={12} />
                <span className="truncate">
                  {selectedPage && workspace
                    ? resolvePageDisplayTitle(selectedPage, workspace, reconciledTabs)
                    : "No Page"}
                </span>
              </span>
              {focusedTab && (
                <>
                  <span aria-hidden="true" className="text-text-secondary/60 shrink-0">
                    /
                  </span>
                  <span className="inline-flex items-center gap-1 min-w-0 truncate">
                    <KindIcon kind={focusedTab.kind} size={12} />
                    <span className="truncate">
                      {resolveTabDisplayTitle(focusedTab, reconciledTabs[focusedTab.id])}
                    </span>
                  </span>
                </>
              )}
            </>
          )}
        </div>
      </div>

      {/* Right cluster: Branch · gridd · terminal count · activity · shortcuts */}
      <div className="flex items-center gap-3 shrink-0">
        {!compact && focusedBranch && (
          <span
            data-testid="grid-v2-footer-branch"
            title={`Git branch: ${focusedBranch}`}
            className="hidden sm:inline-flex items-center gap-1 text-text-secondary truncate max-w-[160px]"
          >
            <GitBranchIcon size={12} />
            <span className="truncate">{focusedBranch}</span>
          </span>
        )}

        {!compact && (
          <span
            data-testid="grid-v2-footer-gridd"
            title={gridd.title}
            className="hidden sm:inline-flex items-center gap-1.5 shrink-0"
          >
            <span
              aria-hidden="true"
              className={`inline-block w-1.5 h-1.5 rounded-full ${gridd.dotClass}`}
            />
            <span>{gridd.label}</span>
          </span>
        )}

        {!compact && (
          <span
            data-testid="grid-v2-footer-terminals"
            className="hidden sm:inline-flex items-center gap-1 shrink-0 tabular-nums"
          >
            <TerminalGlyph size={12} />
            <span>
              {terminalMetrics.terminalCount}{" "}
              {terminalMetrics.terminalCount === 1 ? "terminal" : "terminals"}
            </span>
          </span>
        )}

        <button
          ref={activityBtnRef}
          type="button"
          data-testid="grid-v2-footer-activity-btn"
          aria-expanded={popover === "activity"}
          onClick={() => setPopover((p) => (p === "activity" ? null : "activity"))}
          className={`inline-flex items-center gap-1 shrink-0 hover:text-text-primary transition-colors py-1 ${activitySummary.toneClass}`}
        >
          <HostSectionIcon size={12} />
          <span>{activitySummary.text}</span>
        </button>

        {!compact && sidebarOpen && (
          <Tip label="Settings">
            <button
              type="button"
              aria-label="Open settings"
              aria-pressed={settingsOpen}
              data-testid="grid-v2-footer-settings-btn"
              onClick={() => (settingsOpen ? closeSettings() : openSettings())}
              className={`hidden sm:inline-flex items-center justify-center rounded p-1 transition-colors ${
                settingsOpen
                  ? "text-text-primary bg-bg-well"
                  : "text-text-secondary hover:text-text-primary hover:bg-bg-chrome-raised"
              }`}
            >
              <GearIcon size={13} />
            </button>
          </Tip>
        )}

        {!compact && (
          <button
            type="button"
            aria-label="Keyboard shortcuts"
            title="Keyboard shortcuts"
            data-testid="grid-v2-footer-shortcuts-btn"
            aria-expanded={popover === "shortcuts"}
            onClick={() => setPopover((p) => (p === "shortcuts" ? null : "shortcuts"))}
            className="hidden sm:inline-flex items-center justify-center rounded p-1 text-text-secondary hover:text-text-primary hover:bg-bg-chrome-raised transition-colors"
          >
            <KeyboardIcon size={13} />
          </button>
        )}
      </div>

      {/* Host switcher popover */}
      {popover === "hosts" && (
        <div
          ref={popRef}
          role="dialog"
          aria-label="Switch host"
          data-testid="grid-v2-footer-hosts-popover"
          className="fixed bottom-8 left-3 z-50 w-[230px] rounded-md border border-border bg-bg-card p-1.5 shadow-2xl space-y-0.5"
        >
          <div className="px-2 py-1 text-[10px] uppercase tracking-wider text-text-secondary">
            Workspaces
          </div>
          {hosts.length === 0 ? (
            <div className="px-2 py-1.5 text-xs text-text-secondary">
              No hosts connected
            </div>
          ) : (
            hosts.map((h) => {
              const active = h.hostKey === hostKey;
              return (
                <button
                  key={h.hostKey}
                  type="button"
                  data-testid={`grid-v2-footer-host-option-${h.hostKey}`}
                  onClick={() => {
                    setPopover(null);
                    selectHost(h.hostKey);
                  }}
                  className={`w-full flex items-center justify-between gap-2 rounded px-2 py-1.5 text-left text-xs ${
                    active
                      ? "bg-accent/20 text-text-primary"
                      : "text-text-secondary hover:bg-bg-chrome-raised hover:text-text-primary"
                  }`}
                >
                  <span className="truncate font-medium">{h.name}</span>
                  <span className="text-[10px] shrink-0">{formatHostStatusLabel(h)}</span>
                </button>
              );
            })
          )}
        </div>
      )}

      {/* Activity popover */}
      {popover === "activity" && (
        <div
          ref={popRef}
          role="dialog"
          aria-label="Host activity"
          data-testid="grid-v2-footer-activity-popover"
          className="fixed bottom-8 right-3 z-50 w-[250px] rounded-md border border-border bg-bg-card p-1.5 shadow-2xl space-y-0.5"
        >
          <div className="px-2 py-1 text-[10px] uppercase tracking-wider text-text-secondary">
            Activity · {activeHost?.name ?? "Host"}
          </div>
          {terminalMetrics.waitingTabs.length === 0 ? (
            <div className="px-2 py-1.5 text-xs text-text-secondary">
              No active or waiting agents
            </div>
          ) : (
            terminalMetrics.waitingTabs.map((item) => (
              <button
                key={item.tabId}
                type="button"
                onClick={() => {
                  setPopover(null);
                  void selectTab(item.tabId);
                }}
                className="w-full flex items-center justify-between gap-2 rounded px-2 py-1.5 text-left text-xs text-text-primary hover:bg-bg-chrome-raised"
              >
                <span className="truncate">{item.title}</span>
                <span
                  className={`text-[10px] shrink-0 ${
                    item.state === "waiting" ? "text-signal-yellow" : "text-signal-blue"
                  }`}
                >
                  {item.state}
                </span>
              </button>
            ))
          )}
        </div>
      )}

      {/* Shortcuts modal */}
      {popover === "shortcuts" && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
          onClick={() => setPopover(null)}
        >
          <div
            ref={popRef}
            role="dialog"
            aria-label="Keyboard shortcuts"
            data-testid="grid-v2-shortcuts-modal"
            onClick={(e) => e.stopPropagation()}
            className="w-full max-w-[360px] rounded-md border border-border bg-bg-card p-4 shadow-2xl space-y-2 text-xs"
          >
            <div className="flex items-center justify-between pb-1 border-b border-border">
              <span className="font-semibold text-text-primary">Keyboard shortcuts</span>
              <button
                type="button"
                aria-label="Close shortcuts"
                onClick={() => setPopover(null)}
                className="rounded px-1.5 py-0.5 text-text-secondary hover:text-text-primary hover:bg-bg-chrome-raised"
              >
                Esc
              </button>
            </div>
            {[
              ["Command palette", "⌘ K"],
              ["New Tab", "⌘ T"],
              ["Toggle sidebar", "⌘ B"],
              ["Settings", "⌘ ,"],
              ["Dismiss", "Esc"],
            ].map(([label, keys]) => (
              <div
                key={label}
                className="flex items-center justify-between py-1 border-b border-border/40 last:border-b-0"
              >
                <span className="text-text-secondary">{label}</span>
                <kbd className="rounded border border-border bg-bg-inset px-1.5 py-0.5 text-[10px] text-text-primary">
                  {keys}
                </kbd>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
