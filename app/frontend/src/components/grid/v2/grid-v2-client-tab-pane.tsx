/**
 * Ephemeral client-local shell tab UI primitives (`welcome`, `settings`,
 * `host-overview`, `host-recovery`).
 *
 * Visually distinguished from host-persisted `state.db` Tabs (`tab_<12>`):
 * - Dashed border + subtle `Local` ephemeral badge in the pane tab bar and toolbar.
 * - Closable `×`, never draggable into host `WorkspaceDocV2` layouts.
 * - Strictly zero host-only actions (`Copy Link`, `Copy Tab ID`, Operator, Move).
 * - Never writes to `state.db` or issues `POST /api/grid/tabs`.
 */

import { useCallback, useEffect, useRef, useState } from "react";
import { Control, controlClass } from "@/components/control";
import { BundledHostStatus } from "@/components/desktop-shell/bundled-host-status";
import { SETTINGS_TAB_LABELS, SettingsSurface } from "@/components/settings-surface";
import {
  SplitHorizontalGlyph,
  SplitVerticalGlyph,
  TileCloseGlyph,
} from "@/components/top-bar-icons";
import {
  clientTabKindMeta,
  useClientTabs,
  type ClientTab,
  type ClientTabSplitDir,
} from "@/contexts/client-tabs-context";
import {
  formatHostStatusLabel,
  useOptionalGridV2Workspace,
} from "@/contexts/grid-v2-workspace-context";
import { useSettingsDialog } from "@/contexts/settings-dialog-context";
import { resolvePageDisplayTitle } from "@/lib/grid-v2-display-name";
import { useHostConnection } from "@/lib/host-connection";
import {
  parseSettingsAddress,
  serializeSettingsAddress,
  SETTINGS_PLACES,
  SETTINGS_TABS,
  type SettingsAddress,
  type SettingsAddressInput,
} from "@/lib/settings-address";

export interface GridV2ClientTabPillProps {
  tab: ClientTab;
  active: boolean;
  onSelect: (id: string) => void;
  onClose: (id: string) => void;
}

/**
 * Ephemeral client-local tab pill shared by `GridV2PaneTabBar` (docked beside
 * persisted host tabs) and `GridV2ClientTabBar` (standalone or split-beside).
 */
export function GridV2ClientTabPill({
  tab,
  active,
  onSelect,
  onClose,
}: GridV2ClientTabPillProps) {
  const meta = clientTabKindMeta(tab.kind);
  return (
    <div
      role="tab"
      tabIndex={active ? 0 : -1}
      aria-selected={active}
      data-testid={`grid-v2-client-pill-${tab.id}`}
      data-client-tab="true"
      data-client-tab-kind={tab.kind}
      data-active={String(active)}
      draggable={false}
      onClick={() => onSelect(tab.id)}
      onKeyDown={(e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          onSelect(tab.id);
        }
      }}
      title={`${tab.title} · Client-local tab (not saved to host)`}
      className={`group inline-flex items-center gap-1.5 rounded px-2 text-[11px] font-mono max-w-[220px] min-w-0 shrink-0 cursor-pointer transition-colors border border-dashed ${controlClass({
        variant: "icon",
        box: "height",
        glint: false,
      })} ${
        active
          ? "bg-accent/15 text-text-primary border-accent/70"
          : "bg-bg-inset/50 text-text-secondary border-border/80 hover:bg-bg-hover hover:text-text-primary"
      }`}
    >
      <span aria-hidden="true" className="text-text-muted shrink-0">
        {meta.glyph}
      </span>
      <span className="truncate">{tab.title}</span>
      <span
        data-testid={`grid-v2-client-pill-badge-${tab.id}`}
        className="rounded px-1 py-0.5 text-[9px] uppercase tracking-wider leading-none bg-bg-primary/70 text-text-muted border border-border/60 shrink-0"
      >
        Local
      </span>
      <button
        type="button"
        data-pill-close="true"
        data-testid={`grid-v2-client-pill-close-${tab.id}`}
        aria-label={`Close ${tab.title}`}
        title={`Close ${tab.title}`}
        draggable={false}
        onMouseDown={(e) => e.stopPropagation()}
        onClick={(e) => {
          e.stopPropagation();
          onClose(tab.id);
        }}
        className="ml-0.5 inline-flex h-5 w-5 coarse:h-7 coarse:w-7 items-center justify-center rounded text-text-muted hover:text-signal-red hover:bg-bg-primary/60 shrink-0"
      >
        <TileCloseGlyph />
      </button>
    </div>
  );
}

export interface GridV2ClientTabBarProps {
  tabs: ClientTab[];
  activeClientTabId: string | null;
  onSelectTab: (id: string) => void;
  onCloseTab: (id: string) => void;
}

export function GridV2ClientTabBar({
  tabs,
  activeClientTabId,
  onSelectTab,
  onCloseTab,
}: GridV2ClientTabBarProps) {
  if (tabs.length === 0) return null;
  return (
    <div
      data-testid="grid-v2-client-tab-bar"
      role="tablist"
      aria-label="Client-local tabs"
      className="flex items-center gap-1 px-1.5 h-9 coarse:h-12 border-b border-border/70 bg-bg-card/80 shrink-0 min-w-0 overflow-x-auto select-none"
    >
      {tabs.map((tab) => (
        <GridV2ClientTabPill
          key={tab.id}
          tab={tab}
          active={tab.id === activeClientTabId}
          onSelect={onSelectTab}
          onClose={onCloseTab}
        />
      ))}
    </div>
  );
}

export interface GridV2ClientTabToolbarProps {
  tab: ClientTab;
  canSplitBeside?: boolean;
  splitBeside?: boolean;
  splitDir?: ClientTabSplitDir;
  onToggleSplitBeside?: () => void;
  onToggleSplitDir?: () => void;
  onUpdateSettingsSection?: (section: string) => void;
  onClose: () => void;
}

/**
 * Uniform-height client-local tab toolbar.
 * Intentionally excludes host-persisted actions (`Copy Link`, `Copy Tab ID`,
 * `Move to Page`, `Operator`).
 */
export function GridV2ClientTabToolbar({
  tab,
  canSplitBeside = false,
  splitBeside = false,
  splitDir = "h",
  onToggleSplitBeside,
  onToggleSplitDir,
  onUpdateSettingsSection,
  onClose,
}: GridV2ClientTabToolbarProps) {
  const meta = clientTabKindMeta(tab.kind);
  const currentSettingsSection =
    tab.kind === "settings"
      ? parseSettingsAddress(tab.settingsSection ?? "general").tab
      : null;

  return (
    <div
      data-testid={`grid-v2-client-toolbar-${tab.id}`}
      data-client-tab="true"
      data-client-tab-kind={tab.kind}
      className="flex items-center justify-between gap-2 px-2 h-9 coarse:h-12 border-b border-border bg-bg-card shrink-0 min-w-0 font-mono text-xs select-none"
    >
      <div className="flex items-center gap-2 min-w-0 flex-1 overflow-x-auto">
        <span className="inline-flex items-center gap-1.5 min-w-0 shrink-0">
          <span aria-hidden="true" className="text-text-muted shrink-0">
            {meta.glyph}
          </span>
          <span
            data-testid={`grid-v2-client-toolbar-title-${tab.id}`}
            className="font-medium truncate text-text-primary"
          >
            {tab.title}
          </span>
          <span
            data-testid="grid-v2-client-toolbar-badge"
            title="Ephemeral viewer-local tab — never saved to state.db"
            className="rounded border border-dashed border-border px-1.5 py-0.5 text-[9.5px] uppercase tracking-wider text-text-muted shrink-0"
          >
            Client-local
          </span>
        </span>

        {tab.kind === "settings" && onUpdateSettingsSection && (
          <div
            role="tablist"
            aria-label="Settings sections"
            className="flex items-center gap-1 min-w-0 overflow-x-auto"
          >
            {SETTINGS_TABS.map((sec) => {
              const active = sec === currentSettingsSection;
              return (
                <button
                  key={sec}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  data-testid={`grid-v2-client-settings-section-${sec}`}
                  onClick={() => onUpdateSettingsSection(sec)}
                  className={`rounded px-2 py-0.5 text-[11px] shrink-0 transition-colors ${
                    active
                      ? "bg-accent/20 text-text-primary border border-accent/60"
                      : "text-text-secondary hover:text-text-primary hover:bg-bg-hover border border-transparent"
                  }`}
                >
                  {SETTINGS_TAB_LABELS[sec]}
                </button>
              );
            })}
          </div>
        )}
      </div>

      <div className="flex items-center gap-1 shrink-0">
        {canSplitBeside && onToggleSplitBeside && (
          <Control
            variant="icon"
            box="auto"
            data-testid="grid-v2-client-toggle-split"
            aria-pressed={splitBeside}
            title={
              splitBeside
                ? "Dock client tab in active pane"
                : "Split client tab beside active pane"
            }
            onClick={onToggleSplitBeside}
            className="px-1.5 text-[11px] gap-1"
          >
            <SplitHorizontalGlyph />
            <span className="hidden sm:inline">
              {splitBeside ? "Dock" : "Split beside"}
            </span>
          </Control>
        )}

        {canSplitBeside && splitBeside && onToggleSplitDir && (
          <Control
            variant="icon"
            data-testid="grid-v2-client-toggle-split-dir"
            title={splitDir === "h" ? "Stack split vertically" : "Arrange split side by side"}
            aria-label={splitDir === "h" ? "Stack split vertically" : "Arrange split side by side"}
            onClick={onToggleSplitDir}
          >
            {splitDir === "h" ? <SplitVerticalGlyph /> : <SplitHorizontalGlyph />}
          </Control>
        )}

        <Control
          variant="icon"
          data-testid={`grid-v2-client-toolbar-close-${tab.id}`}
          aria-label={`Close ${tab.title}`}
          title={`Close ${tab.title}`}
          onClick={onClose}
          className="hover:text-signal-red"
        >
          <TileCloseGlyph />
        </Control>
      </div>
    </div>
  );
}

function ClientSettingsBody({ tab }: { tab: ClientTab }) {
  const { updateClientTab } = useClientTabs();
  const rawSection = tab.settingsSection ?? "general";
  const [address, setAddress] = useState<SettingsAddress>(() =>
    parseSettingsAddress(rawSection),
  );
  const [arrival, setArrival] = useState(0);
  const lastSectionRef = useRef(rawSection);

  useEffect(() => {
    if (lastSectionRef.current !== rawSection) {
      lastSectionRef.current = rawSection;
      setAddress(parseSettingsAddress(rawSection));
    }
  }, [rawSection]);

  const handleNavigate = useCallback(
    (input?: SettingsAddressInput) => {
      const next =
        input === undefined
          ? parseSettingsAddress("general")
          : typeof input === "string"
            ? parseSettingsAddress(input)
            : input;
      const serialized = serializeSettingsAddress(next);
      lastSectionRef.current = serialized;
      setAddress(next);
      setArrival((n) => n + 1);
      updateClientTab(tab.id, { settingsSection: serialized });
    },
    [tab.id, updateClientTab],
  );

  return (
    <div
      data-testid="grid-v2-client-view-settings"
      data-client-tab-id={tab.id}
      data-client-tab-kind="settings"
      data-settings-section={address.tab}
      className="flex flex-col h-full min-h-0 min-w-0 bg-bg-primary text-text-primary overflow-hidden"
    >
      <SettingsSurface
        address={address}
        onNavigateAddress={handleNavigate}
        arrival={arrival}
        hideTabList
        mode="tab"
      />
    </div>
  );
}

export function GridV2ClientTabBody({ tab }: { tab: ClientTab }) {
  const { openClientTab, focusClientTab, splitBeside } = useClientTabs();
  const wsCtx = useOptionalGridV2Workspace();
  const hostConn = useHostConnection();
  const { openSettings } = useSettingsDialog();

  if (tab.kind === "settings") {
    return <ClientSettingsBody tab={tab} />;
  }

  if (tab.kind === "welcome") {
    // In bundled Electron offline zero-host boot, keep BundledHostStatus
    // onboarding/local-daemon controls accessible inside the live stage tab
    // without blocking <Shell>, GridV2Sidebar, or footer.
    if (hostConn.mode === "bundled" && hostConn.status === "offline" && (!wsCtx || wsCtx.hosts.length === 0)) {
      return (
        <div
          data-testid="grid-v2-client-view-welcome"
          data-client-tab-id={tab.id}
          data-client-tab-kind="welcome"
          className="h-full min-h-0 overflow-y-auto bg-bg-primary"
        >
          <BundledHostStatus hostConn={hostConn} />
        </div>
      );
    }

    const hostCount = wsCtx?.hosts.length ?? 0;
    const connectedCount = wsCtx?.hosts.filter((h) => h.available).length ?? 0;

    return (
      <div
        data-testid="grid-v2-client-view-welcome"
        data-client-tab-id={tab.id}
        data-client-tab-kind="welcome"
        className="flex-1 h-full min-h-0 overflow-y-auto bg-bg-primary p-6 font-mono text-xs text-text-primary"
      >
        <div className="mx-auto max-w-xl space-y-5">
          <div className="space-y-1.5">
            <h1 className="text-base font-semibold text-text-primary">
              Welcome to Grid
            </h1>
            <p className="text-text-secondary leading-relaxed">
              {hostCount === 0
                ? "No hosts are connected yet. Link a new host or add an existing Grid host from the sidebar or below."
                : `${connectedCount} of ${hostCount} ${hostCount === 1 ? "host" : "hosts"} connected.`}
            </p>
          </div>

          <div className="flex flex-wrap gap-2">
            <Control
              variant="chip"
              data-testid="client-welcome-link-host"
              onClick={() => openSettings(SETTINGS_PLACES.linkHost)}
            >
              Link new host
            </Control>
            <Control
              variant="chip"
              data-testid="client-welcome-add-host"
              onClick={() => openSettings(SETTINGS_PLACES.addHost)}
            >
              Add existing host
            </Control>
            <Control
              variant="chip"
              data-testid="client-welcome-open-settings"
              onClick={() =>
                openClientTab({ kind: "settings", settingsSection: "general" })
              }
            >
              Open Settings
            </Control>
          </div>

          <div className="rounded border border-dashed border-border/80 bg-bg-card/60 p-3 text-[11px] text-text-secondary">
            Client-local tab · Press <kbd className="rounded border border-border px-1 py-0.5 text-[10px] text-text-primary">⌘ K</kbd> anytime to switch hosts, open tabs, or paste a Grid link.
          </div>
        </div>
      </div>
    );
  }

  if (tab.kind === "host-overview") {
    const targetHost =
      (tab.hostKey
        ? wsCtx?.hosts.find(
            (h) => h.hostKey === tab.hostKey || h.hostId === tab.hostId,
          )
        : undefined) ??
      wsCtx?.hosts.find((h) => h.hostKey === wsCtx.hostKey) ??
      wsCtx?.hosts[0];

    const hostName =
      targetHost?.name ?? tab.hostName ?? hostConn.name ?? "Host";
    const statusLabel = targetHost
      ? formatHostStatusLabel(targetHost)
      : hostConn.status === "connected"
        ? "Connected"
        : "Offline";

    return (
      <div
        data-testid="grid-v2-client-view-host-overview"
        data-client-tab-id={tab.id}
        data-client-tab-kind="host-overview"
        className="flex-1 h-full min-h-0 overflow-y-auto bg-bg-primary p-6 font-mono text-xs text-text-primary"
      >
        <div className="mx-auto max-w-2xl space-y-5">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border pb-3">
            <div className="space-y-0.5">
              <h1 className="text-base font-semibold text-text-primary">
                {hostName}
              </h1>
              {targetHost?.connection.origin && (
                <div className="text-[11px] text-text-secondary">
                  {targetHost.connection.origin}
                </div>
              )}
            </div>
            <span
              data-testid="client-host-overview-status"
              className="rounded border border-border bg-bg-card px-2 py-0.5 text-[11px] text-text-secondary"
            >
              {statusLabel}
            </span>
          </div>

          {!targetHost ? (
            <p className="text-text-secondary">
              No host is currently selected. Connect or add a host to inspect its Pages.
            </p>
          ) : !targetHost.available ? (
            <div className="space-y-2 rounded border border-border bg-bg-card p-3">
              <div className="text-text-primary font-medium">
                {targetHost.name} is unavailable ({statusLabel})
              </div>
              <div className="text-text-secondary">
                {targetHost.connection.error || targetHost.error?.message || "Host is offline."}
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
            <div className="space-y-2">
              <div className="text-[10px] font-bold uppercase tracking-[0.12em] text-text-secondary">
                Pages ({targetHost.pages.length})
              </div>
              {targetHost.pages.length === 0 ? (
                <div className="text-text-secondary">No Pages on this host yet.</div>
              ) : (
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  {targetHost.pages.map((pg) => {
                    const title = targetHost.workspace
                      ? resolvePageDisplayTitle(
                          pg,
                          targetHost.workspace,
                          targetHost.reconciledTabs,
                        )
                      : pg.title || pg.id;
                    return (
                      <button
                        key={pg.id}
                        type="button"
                        data-testid={`client-host-overview-page-${pg.id}`}
                        onClick={() => {
                          if (!splitBeside) focusClientTab(null);
                          void wsCtx?.selectHostPage(targetHost.hostKey, pg.id);
                        }}
                        className="rounded border border-border bg-bg-card p-3 text-left hover:border-accent/70 transition-colors"
                      >
                        <div className="font-medium text-text-primary truncate">
                          {title}
                        </div>
                        <div className="mt-0.5 text-[11px] text-text-secondary">
                          {pg.id}
                        </div>
                      </button>
                    );
                  })}
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    );
  }

  // `host-recovery`
  const targetHost =
    (tab.hostKey
      ? wsCtx?.hosts.find(
          (h) => h.hostKey === tab.hostKey || h.hostId === tab.hostId,
        )
      : undefined) ??
    wsCtx?.hosts.find((h) => h.hostKey === wsCtx.hostKey);

  const matchesBundledHost =
    hostConn.mode === "bundled" &&
    hostConn.status !== "connected" &&
    (!tab.hostId ||
      !hostConn.hostId ||
      tab.hostId === hostConn.hostId ||
      tab.hostId === hostConn.durableHostId ||
      tab.hostKey === hostConn.hostId);

  if (matchesBundledHost) {
    return (
      <div
        data-testid="grid-v2-client-view-host-recovery"
        data-client-tab-id={tab.id}
        data-client-tab-kind="host-recovery"
        className="h-full min-h-0 overflow-y-auto bg-bg-primary"
      >
        <BundledHostStatus hostConn={hostConn} />
      </div>
    );
  }

  const recoveryName = targetHost?.name ?? tab.hostName ?? "Host";
  const recoveryStatus = targetHost ? formatHostStatusLabel(targetHost) : "Offline";

  return (
    <div
      data-testid="grid-v2-client-view-host-recovery"
      data-client-tab-id={tab.id}
      data-client-tab-kind="host-recovery"
      className="flex-1 h-full min-h-0 overflow-y-auto bg-bg-primary p-6 font-mono text-xs text-text-primary"
    >
      <div className="mx-auto max-w-lg space-y-4">
        <div className="space-y-1">
          <h1 className="text-base font-semibold text-text-primary">
            {recoveryName} · {recoveryStatus}
          </h1>
          <p className="text-text-secondary">
            {targetHost?.connection.error ||
              targetHost?.error?.message ||
              "This host is currently unavailable. Other hosts and client-local tabs stay live."}
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Control
            variant="chip"
            data-testid="client-host-recovery-retry"
            onClick={() => void wsCtx?.refreshWorkspace()}
          >
            Retry connection
          </Control>
          <Control
            variant="chip"
            data-testid="client-host-recovery-settings"
            onClick={() =>
              openClientTab({ kind: "settings", settingsSection: "hosts" })
            }
          >
            Manage hosts
          </Control>
        </div>
      </div>
    </div>
  );
}

export interface GridV2ClientTabPaneProps {
  canSplitBeside?: boolean;
  className?: string;
}

/**
 * Self-contained ephemeral client-local pane (tab bar + toolbar + view body)
 * used in standalone stage mode (0 hosts / offline) and split-beside-active-pane
 * mode alongside a live host Page.
 */
export function GridV2ClientTabPane({
  canSplitBeside = false,
  className = "",
}: GridV2ClientTabPaneProps) {
  const {
    tabs,
    activeClientTab,
    splitBeside,
    splitDir,
    focusClientTab,
    closeClientTab,
    updateClientTab,
    setSplitBeside,
    setSplitDir,
  } = useClientTabs();

  const displayedTab = activeClientTab ?? tabs[tabs.length - 1] ?? null;
  if (!displayedTab) return null;

  return (
    <div
      data-testid="grid-v2-client-pane"
      data-client-tab-id={displayedTab.id}
      data-client-tab-kind={displayedTab.kind}
      data-client-split-beside={String(splitBeside)}
      className={`flex flex-col h-full min-h-0 min-w-0 rounded border border-dashed border-accent/60 bg-bg-primary overflow-hidden ${className}`}
    >
      <GridV2ClientTabBar
        tabs={tabs}
        activeClientTabId={displayedTab.id}
        onSelectTab={(id) => focusClientTab(id)}
        onCloseTab={(id) => closeClientTab(id)}
      />
      <GridV2ClientTabToolbar
        tab={displayedTab}
        canSplitBeside={canSplitBeside}
        splitBeside={splitBeside}
        splitDir={splitDir}
        onToggleSplitBeside={() => setSplitBeside(!splitBeside)}
        onToggleSplitDir={() => setSplitDir(splitDir === "h" ? "v" : "h")}
        onUpdateSettingsSection={
          displayedTab.kind === "settings"
            ? (section) =>
                updateClientTab(displayedTab.id, { settingsSection: section })
            : undefined
        }
        onClose={() => closeClientTab(displayedTab.id)}
      />
      <div className="flex-1 min-h-0 min-w-0">
        <GridV2ClientTabBody tab={displayedTab} />
      </div>
    </div>
  );
}
