/**
 * Ephemeral client-local Settings tab (`client:settings`).
 *
 * Mounts the single shared registry-driven `SettingsSurface` (Constitution IV)
 * inside an ephemeral client-local shell tab with:
 * - Zero `state.db` / `POST /api/grid/tabs` persistence.
 * - Zero modal dialog (`role="dialog"`, `aria-modal`), focus traps, or occlusion,
 *   so Settings can sit split side-by-side with a live Terminal or Plan pane.
 * - Full offline capability for app-scoped sections (`Hosts`, `Appearance`,
 *   `Shortcuts`) with zero hosts connected.
 * - A Host scope picker in the tab header (defaulting to the active connected
 *   host; disabled and explained when offline) targeting host-scoped sections
 *   (`General`, `Agents`, `All`).
 */

import { useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import { useOptionalShellHosts } from "@/components/desktop-shell/shell-hosts-context";
import { SettingsSurface } from "@/components/settings-surface";
import { useOptionalClientTabs, type ClientTab } from "@/contexts/client-tabs-context";
import {
  formatHostStatusLabel,
  useOptionalGridV2Workspace,
} from "@/contexts/grid-v2-workspace-context";
import { useOptionalInstanceName } from "@/contexts/instance-name-context";
import {
  SettingsDialogContext,
  type OpenSettings,
} from "@/contexts/settings-dialog-context";
import {
  GRID_CLIENT_API_CURRENT,
  hostKeyForConnection,
  toWsOrigin,
  useHostConnection,
  type HostConnection,
} from "@/lib/host-connection";
import {
  parseSettingsAddress,
  serializeSettingsAddress,
  type SettingsAddress,
  type SettingsAddressInput,
  type SettingsTab,
} from "@/lib/settings-address";

export const SETTINGS_HOST_SCOPED_TABS: ReadonlySet<SettingsTab> = new Set<SettingsTab>([
  "general",
  "agents",
  "all",
]);

export const SETTINGS_APP_SCOPED_TABS: ReadonlySet<SettingsTab> = new Set<SettingsTab>([
  "hosts",
  "appearance",
  "shortcuts",
]);

export function isHostScopedSettingsTab(tab: SettingsTab): boolean {
  return SETTINGS_HOST_SCOPED_TABS.has(tab);
}

export interface SettingsHostOption {
  hostKey: string;
  hostId: string | null;
  name: string;
  available: boolean;
  statusLabel: string;
  connection: HostConnection;
}

function buildShellHostConnection(
  host: { id: string; name: string; url: string; canonicalUrl?: string; current?: boolean; active?: boolean },
  activeConn: HostConnection,
): HostConnection {
  const isCurrent = Boolean(
    host.current ||
      host.active ||
      (activeConn.hostId && activeConn.hostId === host.id) ||
      (activeConn.origin && activeConn.origin === host.url),
  );
  if (isCurrent) return activeConn;
  const origin = host.url.replace(/\/+$/, "");
  return {
    hostId: host.id,
    durableHostId: host.id,
    name: host.name,
    origin,
    wsOrigin: toWsOrigin(origin),
    canonicalUrl: host.canonicalUrl ?? null,
    mode: activeConn.mode,
    negotiatedApiVersion: GRID_CLIENT_API_CURRENT,
    health: null,
    status: "connected",
    error: null,
    errorCode: null,
  };
}

function useSettingsHostOptions(explicitOptions?: SettingsHostOption[]): {
  options: SettingsHostOption[];
  defaultHostKey: string | null;
} {
  const wsCtx = useOptionalGridV2Workspace();
  const shellHostsCtx = useOptionalShellHosts();
  const hostConn = useHostConnection();
  const instanceName = useOptionalInstanceName();

  return useMemo(() => {
    if (explicitOptions) {
      const firstAvailable = explicitOptions.find((o) => o.available)?.hostKey ?? null;
      return { options: explicitOptions, defaultHostKey: firstAvailable };
    }

    if (wsCtx) {
      const options: SettingsHostOption[] = wsCtx.hosts.map((h) => ({
        hostKey: h.hostKey,
        hostId: h.hostId,
        name: h.name,
        available: h.available,
        statusLabel: formatHostStatusLabel(h),
        connection: h.connection,
      }));
      const activeAvailable = options.find((o) => o.hostKey === wsCtx.hostKey && o.available);
      const firstAvailable = options.find((o) => o.available);
      return {
        options,
        defaultHostKey: activeAvailable?.hostKey ?? firstAvailable?.hostKey ?? null,
      };
    }

    const activeConnected =
      hostConn.mode !== "bundled" || hostConn.status === "connected";

    if (shellHostsCtx?.servers && shellHostsCtx.servers.length > 0) {
      const options: SettingsHostOption[] = shellHostsCtx.servers.map((h) => {
        const isCurrent = Boolean(
          h.current ||
            h.active ||
            (hostConn.hostId && hostConn.hostId === h.id) ||
            (hostConn.origin && hostConn.origin === h.url),
        );
        const available = isCurrent ? activeConnected : Boolean(h.url);
        return {
          hostKey: h.id,
          hostId: h.id,
          name: h.name || h.id,
          available,
          statusLabel: available ? "Connected" : "Offline",
          connection: buildShellHostConnection(h, hostConn),
        };
      });
      const current = options.find((o) => o.available && (o.hostId === hostConn.hostId || o.connection === hostConn));
      const firstAvailable = options.find((o) => o.available);
      return {
        options,
        defaultHostKey: current?.hostKey ?? firstAvailable?.hostKey ?? null,
      };
    }

    if (!activeConnected) {
      return { options: [], defaultHostKey: null };
    }

    const hostKey = hostKeyForConnection(hostConn);
    const fallbackName =
      instanceName?.displayName ||
      hostConn.name ||
      (typeof window !== "undefined" ? window.location.hostname : "") ||
      "this host";

    return {
      options: [
        {
          hostKey,
          hostId: hostConn.hostId,
          name: fallbackName,
          available: true,
          statusLabel: "Connected",
          connection: hostConn,
        },
      ],
      defaultHostKey: hostKey,
    };
  }, [explicitOptions, wsCtx, shellHostsCtx, hostConn, instanceName?.displayName]);
}

export interface ClientSettingsTabProps {
  tab: ClientTab;
  /** Optional host options override (primarily for isolated unit tests). */
  hostOptions?: SettingsHostOption[];
  className?: string;
}

export function ClientSettingsTab({
  tab,
  hostOptions,
  className = "",
}: ClientSettingsTabProps) {
  const clientTabs = useOptionalClientTabs();
  const dialogCtx = useContext(SettingsDialogContext);

  const rawSection = tab.settingsSection ?? "general";
  const [localAddress, setLocalAddress] = useState<SettingsAddress>(() =>
    parseSettingsAddress(rawSection),
  );
  const [localArrival, setLocalArrival] = useState(0);
  const lastSectionRef = useRef(rawSection);

  useEffect(() => {
    if (lastSectionRef.current !== rawSection) {
      lastSectionRef.current = rawSection;
      setLocalAddress(parseSettingsAddress(rawSection));
    }
  }, [rawSection]);

  const useDialogAddress = Boolean(dialogCtx && dialogCtx.isOpen);
  const address = useDialogAddress ? dialogCtx!.address : localAddress;
  const arrival = useDialogAddress ? dialogCtx!.arrival : localArrival;
  const quietAddress = useDialogAddress ? dialogCtx!.quietAddress : undefined;
  const cancelArrivalRef = useDialogAddress ? dialogCtx!.cancelArrivalRef : undefined;

  const handleNavigate = useCallback<OpenSettings>(
    (input, options) => {
      if (dialogCtx) {
        dialogCtx.openSettings(input, options);
        return;
      }
      const next =
        input === undefined
          ? parseSettingsAddress("general")
          : typeof input === "string"
            ? parseSettingsAddress(input)
            : input;
      const serialized = serializeSettingsAddress(next);
      lastSectionRef.current = serialized;
      setLocalAddress(next);
      if (!options?.quiet) setLocalArrival((n) => n + 1);
      clientTabs?.updateClientTab(tab.id, { settingsSection: serialized });
    },
    [clientTabs, dialogCtx, tab.id],
  );

  const { options: resolvedHostOptions, defaultHostKey } = useSettingsHostOptions(hostOptions);
  const [pickedHostKey, setPickedHostKey] = useState<string | null>(() => tab.hostKey ?? null);

  useEffect(() => {
    if (tab.hostKey && tab.hostKey !== pickedHostKey) {
      setPickedHostKey(tab.hostKey);
    }
  }, [tab.hostKey, pickedHostKey]);

  const selectedHost = useMemo<SettingsHostOption | null>(() => {
    if (pickedHostKey) {
      const match = resolvedHostOptions.find(
        (o) => o.hostKey === pickedHostKey && o.available,
      );
      if (match) return match;
    }
    if (defaultHostKey) {
      const def = resolvedHostOptions.find(
        (o) => o.hostKey === defaultHostKey && o.available,
      );
      if (def) return def;
    }
    return resolvedHostOptions.find((o) => o.available) ?? null;
  }, [defaultHostKey, pickedHostKey, resolvedHostOptions]);

  const hostOnline = selectedHost !== null;
  const isHostScoped = isHostScopedSettingsTab(address.tab);

  const handleSelectHostScope = useCallback(
    (nextKey: string) => {
      const target = resolvedHostOptions.find((o) => o.hostKey === nextKey && o.available);
      if (!target) return;
      setPickedHostKey(target.hostKey);
      clientTabs?.updateClientTab(tab.id, {
        hostKey: target.hostKey,
        hostId: target.hostId,
        hostName: target.name,
      });
    },
    [clientTabs, resolvedHostOptions, tab.id],
  );

  return (
    <div
      data-testid="grid-v2-client-view-settings"
      data-client-tab-id={tab.id}
      data-client-tab-kind="settings"
      data-settings-section={address.tab}
      data-settings-host-scope={selectedHost?.hostKey ?? "offline"}
      data-settings-host-online={String(hostOnline)}
      className={`flex flex-col h-full min-h-0 min-w-0 bg-bg-primary text-text-primary overflow-hidden ${className}`}
    >
      <div
        data-testid="client-settings-header"
        className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 border-b border-border/70 bg-bg-card/50 px-3 py-1.5 text-[11px] font-mono shrink-0"
      >
        <div className="flex items-center gap-2 min-w-0">
          <label
            htmlFor="settings-host-scope-select"
            className="text-[10px] uppercase tracking-wider text-text-secondary shrink-0"
          >
            Host scope
          </label>
          <select
            id="settings-host-scope-select"
            aria-label="Host scope"
            data-testid="settings-host-scope-picker"
            disabled={!hostOnline}
            value={selectedHost?.hostKey ?? ""}
            onChange={(e) => handleSelectHostScope(e.target.value)}
            title={
              hostOnline
                ? `Host-scoped sections (General, Agents, All) apply to ${selectedHost.name}`
                : "No host connected — connect a host to edit General, Agents, or All settings"
            }
            className="max-w-[220px] min-w-[130px] rounded border border-border bg-bg-primary px-2 py-0.5 text-[11px] text-text-primary disabled:opacity-60 disabled:cursor-not-allowed focus:outline-none focus:border-accent"
          >
            {!hostOnline ? (
              <option value="">No host connected (offline)</option>
            ) : (
              resolvedHostOptions.map((opt) => (
                <option key={opt.hostKey} value={opt.hostKey} disabled={!opt.available}>
                  {opt.available ? opt.name : `${opt.name} (${opt.statusLabel})`}
                </option>
              ))
            )}
          </select>
        </div>

        {!hostOnline ? (
          <span
            data-testid="settings-host-scope-offline-hint"
            className="text-[10px] text-text-secondary"
          >
            Offline · Hosts, Appearance &amp; Shortcuts work without a host
          </span>
        ) : (
          <span
            data-testid="settings-host-scope-status"
            className="text-[10px] text-text-secondary"
          >
            {isHostScoped ? (
              <>
                Editing host <strong className="text-text-primary">{selectedHost.name}</strong>
              </>
            ) : (
              <>App-scoped · Host scope applies to General, Agents &amp; All</>
            )}
          </span>
        )}
      </div>

      <SettingsSurface
        address={address}
        onNavigateAddress={handleNavigate}
        arrival={arrival}
        quietAddress={quietAddress}
        cancelArrivalRef={cancelArrivalRef}
        hideTabList={false}
        mode="tab"
        hostConnection={selectedHost?.connection ?? null}
        hostName={selectedHost?.name}
        hostOnline={hostOnline}
        hostScopeKey={selectedHost?.hostKey ?? "offline"}
      />
    </div>
  );
}
