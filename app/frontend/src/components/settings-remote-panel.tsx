import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  addHost,
  checkHosts,
  getHosts,
  getTailscaleStatus,
  normalizeRemoteOrigin,
  postTailscaleRetry,
  removeHost,
  type HostCheckResult,
  type HostListEntry,
} from "@/api/client";
import { HostFormDialog } from "@/components/host-form-dialog";
import { CopyValueButton } from "@/components/settings-all-panel";
import { LinearAuthSettingsCard } from "@/components/settings-linear-auth";
import { OpenAIMCPDisclosure } from "@/components/settings-openai-mcp";
import { useSettingsScope } from "@/components/settings-scope-mark";
import {
  deriveShellTransport,
  SettingsRemoteOtherHosts,
  type OtherHostItem,
} from "@/components/settings-remote-other-hosts";
import {
  SettingsRemoteThisHost,
  type RemoteRegistrySlice,
} from "@/components/settings-remote-this-host";
import { PreferenceRow, SettingsTopic } from "@/components/text-setting-core";
import { useOptionalInstanceAccent } from "@/contexts/instance-accent-context";
import { useOptionalInstanceName } from "@/contexts/instance-name-context";
import { shortHostLabel } from "@/lib/host-label";
import { useHostsGen, useTailscale } from "@/contexts/session-context";
import { useSettingsDialog } from "@/contexts/settings-dialog-context";
import { useSettingsHostScope } from "@/contexts/settings-host-scope-context";
import {
  classifyLocalOutage,
  defaultTailnetNodeName,
  isTailnetHostAddress,
} from "@/lib/host-workflows";
import { mcpEndpointUrl } from "@/lib/mcp-endpoint";
import { SETTINGS_PLACES, type SettingsAddress } from "@/lib/settings-address";
import {
  canConfigureShellLocalDaemonAutoStart,
  canControlShellLocalDaemon,
  canQueryShellLocalTailnet,
  canRenameShellHost,
  canUseShellHosts,
  checkShellHosts,
  getShellLocalDaemonAutoStart,
  getShellLocalDaemonStatus,
  getShellLocalTailnetStatus,
  listShellHostsEnvelope,
  listShellServers,
  onShellHostsChanged,
  onShellLocalDaemonAutoStartChange,
  onShellServersChanged,
  renameShellHost,
  restartShellLocalDaemon,
  retryShellLocalTailnet,
  setShellHostIdentity,
  setShellLocalDaemonAutoStart,
  setShellLocalTailnetEnabled,
  startShellLocalDaemon,
  switchShellHostEntry,
  switchShellServer,
  type RetiredSshHostNotice,
  type ShellHostCheckResult,
  type ShellLocalDaemonStatus,
  type ShellServer,
} from "@/lib/shell";
import { hostReach, isSelfHost } from "@/lib/shell-strip";
import { narrowTailscaleSignal, type TailscaleSignal } from "@/lib/tailscale-signal";

/** Read-only: the single MCP streamable-HTTP endpoint (`${canonicalUrl}/mcp`
 *  when Tailscale is ready, else `mcpEndpointUrl()`). */
function McpEndpointRow({ canonicalUrl }: { canonicalUrl?: string }) {
  const url = canonicalUrl ? `${canonicalUrl}/mcp` : mcpEndpointUrl();
  return (
    <PreferenceRow
      label="MCP endpoint"
      sublabel="For MCP clients on your tailnet (Claude Code, Codex)."
      scope="host"
      anchor={SETTINGS_PLACES.mcp}
    >
      <div className="flex items-start gap-2 min-[480px]:pt-0.5">
        <code data-testid="settings-mcp-endpoint" className="min-w-0 break-all text-xs text-text-primary pt-1">
          {url}
        </code>
        <CopyValueButton value={url} label="Copy MCP endpoint" />
      </div>
    </PreferenceRow>
  );
}

function tryNormalizeOrigin(url: string): string | null {
  try {
    return normalizeRemoteOrigin(url);
  } catch {
    return null;
  }
}

function defaultOffStatus(hostName: string, registry?: RemoteRegistrySlice): TailscaleSignal {
  const regEnabled = registry?.settingValue("tailscale.enabled");
  const regHostname = registry?.settingValue("tailscale.hostname");
  const regAllow = registry?.settingValue("tailscale.allow_tailnet_members");
  const desired =
    typeof regHostname === "string" && regHostname !== ""
      ? regHostname
      : defaultTailnetNodeName(hostName);
  return narrowTailscaleSignal({
    state: "off",
    enabled: regEnabled === true,
    canReachHosts: false,
    canReceiveLinks: false,
    desiredHostname: desired,
    allowTailnetMembers: regAllow === true,
  });
}

export function SettingsRemotePanel({
  registry,
  address,
  arrival,
}: {
  registry: RemoteRegistrySlice;
  address?: SettingsAddress;
  arrival?: number;
}) {
  const { surface, hostName } = useSettingsScope();
  const { hostOnline } = useSettingsHostScope();
  const { address: dialogAddress, arrival: dialogArrival, closeSettings, openSettings } = useSettingsDialog();
  const instanceNameCtx = useOptionalInstanceName();
  const instanceAccentCtx = useOptionalInstanceAccent();
  const effectiveAddress = address ?? dialogAddress;
  const effectiveArrival = arrival ?? dialogArrival;
  const autoOpenMode: "none" | "add" | "link" =
    effectiveAddress.tab === SETTINGS_PLACES.addHost.tab &&
    effectiveAddress.section === SETTINGS_PLACES.addHost.section &&
    effectiveAddress.item === SETTINGS_PLACES.addHost.item
      ? "add"
      : effectiveAddress.tab === SETTINGS_PLACES.linkHost.tab &&
          effectiveAddress.section === SETTINGS_PLACES.linkHost.section &&
          effectiveAddress.item === SETTINGS_PLACES.linkHost.item
        ? "link"
        : "none";

  const effectiveDisplayName = instanceNameCtx?.displayName || shortHostLabel(hostName);
  const effectiveHostname = shortHostLabel(instanceNameCtx?.hostname || hostName);
  const regInstanceName = registry.settingValue("instance_name");
  const effectiveInstanceName =
    instanceNameCtx !== null
      ? instanceNameCtx.instanceName
      : typeof regInstanceName === "string" && regInstanceName !== ""
        ? regInstanceName
        : null;
  const socketStatus = useTailscale();
  const [seededStatus, setSeededStatus] = useState<TailscaleSignal | null>(null);
  const [optimisticStatus, setOptimisticStatus] = useState<TailscaleSignal | null>(null);

  useEffect(() => {
    setOptimisticStatus(null);
  }, [socketStatus]);

  useEffect(() => {
    if (!hostOnline || socketStatus !== null) return;
    let cancelled = false;
    void getTailscaleStatus()
      .then((next) => {
        if (!cancelled) setSeededStatus(next);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [hostOnline, socketStatus]);

  const viewedHostStatus = optimisticStatus ?? socketStatus ?? seededStatus ?? defaultOffStatus(hostName, registry);

  const [shellServers, setShellServers] = useState<ShellServer[]>([]);
  const [retiredSshHosts, setRetiredSshHosts] = useState<RetiredSshHostNotice[]>([]);
  const [legacyReviews, setLegacyReviews] = useState<string[]>([]);
  const [shellYamlError, setShellYamlError] = useState<string>("");
  const [shellChecksById, setShellChecksById] = useState<Record<string, ShellHostCheckResult>>({});
  const useShellHostsBridge = surface === "shell" && canUseShellHosts();

  // Local computer's gridd + embedded Tailscale status (used in shell mode even
  // when viewing a remote host so "This computer" is always accurate).
  const [localDaemon, setLocalDaemon] = useState<ShellLocalDaemonStatus | null>(null);
  const [localTransportAvailable, setLocalTransportAvailable] = useState<boolean | null>(null);
  const [localTailscaleOverride, setLocalTailscaleOverride] = useState<TailscaleSignal | null>(null);
  const [localDaemonBusy, setLocalDaemonBusy] = useState(false);
  const [localDaemonError, setLocalDaemonError] = useState("");
  const [localDaemonAutoStart, setLocalDaemonAutoStart] = useState<boolean | null>(() =>
    surface === "shell" && canConfigureShellLocalDaemonAutoStart() ? true : null,
  );

  useEffect(() => {
    if (surface !== "shell") {
      setLocalDaemonAutoStart(null);
      return;
    }
    let cancelled = false;
    void getShellLocalDaemonAutoStart().then((val) => {
      if (!cancelled && val !== null) {
        setLocalDaemonAutoStart(val);
      }
    });
    const unsub = onShellLocalDaemonAutoStartChange((next) => {
      if (!cancelled) setLocalDaemonAutoStart(next);
    });
    return () => {
      cancelled = true;
      unsub?.();
    };
  }, [surface]);

  const handleToggleLocalDaemonAutoStart = useCallback(async (enabled: boolean) => {
    const prev = localDaemonAutoStart;
    setLocalDaemonAutoStart(enabled);
    const ok = await setShellLocalDaemonAutoStart(enabled);
    if (!ok) {
      setLocalDaemonAutoStart(prev);
      throw new Error("Failed to update local server auto-start preference");
    }
  }, [localDaemonAutoStart]);

  const refreshLocalComputerStatus = useCallback(async () => {
    if (surface !== "shell") return;
    if (canQueryShellLocalTailnet()) {
      const snap = await getShellLocalTailnetStatus();
      if (snap) {
        if (snap.localDaemon) setLocalDaemon(snap.localDaemon);
        setLocalTransportAvailable(snap.transportAvailable);
        setLocalTailscaleOverride(snap.tailscale);
        return;
      }
    }
    if (canControlShellLocalDaemon()) {
      const st = await getShellLocalDaemonStatus();
      if (st) setLocalDaemon(st);
    }
  }, [surface]);

  useEffect(() => {
    if (surface !== "shell") return;
    void refreshLocalComputerStatus();
  }, [surface, refreshLocalComputerStatus]);

  const applyShellHostsList = useCallback(async () => {
    if (canUseShellHosts()) {
      const env = await listShellHostsEnvelope();
      if (env) {
        setShellServers(env.hosts);
        setRetiredSshHosts(env.retiredSshHosts);
        setLegacyReviews(env.legacyReviews);
        setShellYamlError(env.yamlError ?? "");
      }
      return;
    }
    const list = await listShellServers();
    if (list) setShellServers(list);
  }, []);

  const [checking, setChecking] = useState(false);

  const runShellReachabilityCheck = useCallback(async () => {
    if (!canUseShellHosts()) return;
    setChecking(true);
    try {
      const results = await checkShellHosts();
      if (!results) return;
      const map: Record<string, ShellHostCheckResult> = {};
      for (const r of results) map[r.id] = r;
      setShellChecksById(map);
    } finally {
      setChecking(false);
    }
  }, []);

  const refreshShellServers = useCallback(async () => {
    await applyShellHostsList();
    void refreshLocalComputerStatus();
    if (canUseShellHosts()) {
      void runShellReachabilityCheck();
    }
  }, [applyShellHostsList, refreshLocalComputerStatus, runShellReachabilityCheck]);

  useEffect(() => {
    if (surface !== "shell") return;
    let cancelled = false;
    const syncList = () => {
      if (canUseShellHosts()) {
        void listShellHostsEnvelope().then((env) => {
          if (!cancelled && env) {
            setShellServers(env.hosts);
            setRetiredSshHosts(env.retiredSshHosts);
            setLegacyReviews(env.legacyReviews);
            setShellYamlError(env.yamlError ?? "");
          }
        });
      } else {
        void listShellServers().then((list) => {
          if (!cancelled && list) setShellServers(list);
        });
      }
      void refreshLocalComputerStatus();
    };
    syncList();
    if (canUseShellHosts()) {
      void runShellReachabilityCheck();
    }
    const unsubscribe = canUseShellHosts()
      ? onShellHostsChanged(syncList)
      : onShellServersChanged(syncList);
    return () => {
      cancelled = true;
      unsubscribe();
    };
  }, [surface, runShellReachabilityCheck, refreshLocalComputerStatus]);

  const currentShellServer = useMemo(
    () => (surface === "shell" ? shellServers.find(isSelfHost) ?? null : null),
    [surface, shellServers],
  );
  const isRemoteShellHost =
    surface === "shell" &&
    currentShellServer !== null &&
    hostReach(currentShellServer.url).kind !== "local";
  const localShellServer = useMemo(() => {
    if (surface !== "shell") return null;
    if (currentShellServer && hostReach(currentShellServer.url).kind === "local") {
      return currentShellServer;
    }
    return shellServers.find((s) => hostReach(s.url).kind === "local") ?? null;
  }, [surface, currentShellServer, shellServers]);

  // Resolve the Tailscale signal that describes THIS computer (not a remote host).
  const thisComputerName = useMemo(() => {
    if (!isRemoteShellHost) return effectiveDisplayName;
    if (localShellServer?.name) return localShellServer.name;
    if (localDaemon && localDaemon.installed && localDaemon.state === "running" && localDaemon.hostname) {
      return shortHostLabel(localDaemon.hostname);
    }
    return "";
  }, [isRemoteShellHost, effectiveDisplayName, localShellServer, localDaemon]);

  const thisComputerStatus: TailscaleSignal = useMemo(() => {
    if (!isRemoteShellHost) {
      return viewedHostStatus;
    }
    if (localTailscaleOverride !== null) {
      return localTailscaleOverride;
    }
    if (localShellServer?.canonicalUrl) {
      return narrowTailscaleSignal({
        state: "ready",
        enabled: true,
        canReachHosts: true,
        canReceiveLinks: true,
        canonicalUrl: localShellServer.canonicalUrl,
        url: localShellServer.canonicalUrl,
      });
    }
    return defaultOffStatus(thisComputerName || "local");
  }, [isRemoteShellHost, viewedHostStatus, localTailscaleOverride, localShellServer, thisComputerName]);

  const linkTargetCanonicalUrl = thisComputerStatus.canonicalUrl;
  const canReceiveLinks =
    thisComputerStatus.canReceiveLinks &&
    linkTargetCanonicalUrl !== "" &&
    !(localDaemon && (!localDaemon.installed || localDaemon.state !== "running"));
  const localCanReachHosts =
    thisComputerStatus.canReachHosts &&
    !(localDaemon && (!localDaemon.installed || localDaemon.state !== "running"));
  const canEnableTailscaleOnTarget =
    !isRemoteShellHost ||
    (canQueryShellLocalTailnet() &&
      !(localDaemon && (!localDaemon.installed || localDaemon.state !== "running")));
  const thisComputerTailscaleEnabled =
    thisComputerStatus.enabled ||
    (!isRemoteShellHost && registry.settingValue("tailscale.enabled") === true);

  const [hostEntries, setHostEntries] = useState<HostListEntry[]>([]);
  const [hostsLoading, setHostsLoading] = useState(false);
  const [hostsError, setHostsError] = useState("");
  const [checksByName, setChecksByName] = useState<Record<string, HostCheckResult>>({});

  const runReachabilityCheck = useCallback(async () => {
    if (surface === "shell") {
      await runShellReachabilityCheck();
      return;
    }
    setChecking(true);
    try {
      const { results } = await checkHosts();
      const map: Record<string, HostCheckResult> = {};
      for (const r of results) map[r.name] = r;
      setChecksByName(map);
    } catch {
      // Check failures leave the existing reachability indicators untouched.
    } finally {
      setChecking(false);
    }
  }, [surface, runShellReachabilityCheck]);

  const loadHostEntries = useCallback(async () => {
    setHostsLoading(true);
    setHostsError("");
    try {
      const res = await getHosts();
      setHostEntries(res.hosts);
    } catch (err: unknown) {
      setHostsError(err instanceof Error && err.message ? err.message : "Failed to load hosts");
    } finally {
      setHostsLoading(false);
    }
  }, []);

  const needsDaemonHosts = hostOnline && (surface === "browser" || isRemoteShellHost);
  useEffect(() => {
    if (!needsDaemonHosts) return;
    void loadHostEntries();
    if (surface === "browser") {
      void runReachabilityCheck();
    }
  }, [needsDaemonHosts, surface, loadHostEntries, runReachabilityCheck]);

  const hostsGen = useHostsGen();
  const lastHandledHostsGenRef = useRef(hostsGen);
  useEffect(() => {
    if (hostsGen <= lastHandledHostsGenRef.current) return;
    lastHandledHostsGenRef.current = hostsGen;
    if (surface === "shell" && !isRemoteShellHost) {
      void refreshShellServers();
      return;
    }
    if (!hostOnline) return;
    void loadHostEntries();
    if (surface === "browser") {
      void runReachabilityCheck();
    }
  }, [hostsGen, hostOnline, surface, isRemoteShellHost, refreshShellServers, loadHostEntries, runReachabilityCheck]);

  const shareCandidates = useMemo(() => {
    if (!isRemoteShellHost || !currentShellServer) return [];
    const existingOrigins = new Set<string>();
    const selfOrigin = tryNormalizeOrigin(currentShellServer.url);
    if (selfOrigin) existingOrigins.add(selfOrigin);
    if (currentShellServer.canonicalUrl) {
      const selfCanonical = tryNormalizeOrigin(currentShellServer.canonicalUrl);
      if (selfCanonical) existingOrigins.add(selfCanonical);
    }
    for (const entry of hostEntries) {
      const origin = tryNormalizeOrigin(entry.url);
      if (origin) existingOrigins.add(origin);
      if (entry.canonicalUrl) {
        const canonical = tryNormalizeOrigin(entry.canonicalUrl);
        if (canonical) existingOrigins.add(canonical);
      }
    }
    return shellServers.filter((s) => {
      if (isSelfHost(s)) return false;
      const isLocal = hostReach(s.url).kind === "local";
      const shareOrigin = isLocal
        ? s.canonicalUrl
          ? tryNormalizeOrigin(s.canonicalUrl)
          : null
        : tryNormalizeOrigin(s.url);
      if (shareOrigin === null || existingOrigins.has(shareOrigin)) return false;
      if (s.canonicalUrl) {
        const canonOrigin = tryNormalizeOrigin(s.canonicalUrl);
        if (canonOrigin !== null && existingOrigins.has(canonOrigin)) return false;
      }
      return true;
    });
  }, [isRemoteShellHost, currentShellServer, hostEntries, shellServers]);

  const otherHosts = useMemo<OtherHostItem[]>(() => {
    if (surface === "shell") {
      const localSectionId = localShellServer?.id ?? null;
      return shellServers
        .filter((s) => s.id !== localSectionId)
        .map((s) => {
          const self = isSelfHost(s);
          const rawTransport = deriveShellTransport(s.url);
          const checkTransport: "http" | "https" | "tailnet" =
            rawTransport === "local" ? "http" : rawTransport;
          const check = shellChecksById[s.id];
          return {
            id: s.id,
            name: self ? (instanceNameCtx?.displayName || s.name) : s.name,
            url: s.url,
            canonicalUrl: s.canonicalUrl,
            hostId: s.hostId,
            verified: s.verified,
            isDefault: s.isDefault,
            transport: rawTransport,
            accentColor: self ? (instanceAccentCtx?.color ?? s.accentColor) : s.accentColor,
            isSelf: self,
            ...(check
              ? {
                  check: {
                    name: check.name,
                    url: check.url,
                    transport: checkTransport,
                    reachable: check.reachable,
                    latencyMs: check.latencyMs,
                    version: check.version,
                    canonicalUrl: check.canonicalUrl,
                    drift: check.drift ?? false,
                    ...(check.autoSwitched !== undefined ? { autoSwitched: check.autoSwitched } : {}),
                    ...(check.previousUrl !== undefined ? { previousUrl: check.previousUrl } : {}),
                    ...(check.idConflict !== undefined ? { idConflict: check.idConflict } : {}),
                    ...(check.failureClass !== undefined ? { failureClass: check.failureClass } : {}),
                    error: check.error,
                  },
                }
              : {}),
          };
        });
    }
    return hostEntries.map((entry) => ({
      id: entry.hostId || entry.name || entry.url,
      name: entry.name,
      url: entry.url,
      ...(entry.canonicalUrl ? { canonicalUrl: entry.canonicalUrl } : {}),
      ...(entry.hostId ? { hostId: entry.hostId } : {}),
      ...(entry.verified !== undefined ? { verified: entry.verified } : {}),
      ...(entry.default !== undefined ? { isDefault: entry.default } : {}),
      ...(entry.instanceColor ? { accentColor: entry.instanceColor } : {}),
      transport: entry.transport,
      check: checksByName[entry.name],
    }));
  }, [
    surface,
    shellServers,
    localShellServer?.id,
    shellChecksById,
    instanceNameCtx?.displayName,
    instanceAccentCtx?.color,
    hostEntries,
    checksByName,
  ]);

  const localOutage = useMemo(() => {
    const hasTailnetHosts = otherHosts.some(
      (h) => h.transport === "tailnet" || isTailnetHostAddress(h.url),
    );
    const failureClasses = otherHosts
      .filter((h) => h.check && !h.check.reachable)
      .map((h) => h.check?.failureClass);
    const anyTailnetUnreachable = otherHosts.some(
      (h) =>
        (h.transport === "tailnet" || isTailnetHostAddress(h.url)) &&
        h.check &&
        !h.check.reachable,
    );
    // Only surface a local outage banner if local gridd/transport is actually
    // unhealthy OR Tailscale is off/not ready while tailnet hosts exist and
    // are failing (or local gridd itself is missing/stopped/wedged).
    const localDaemonUnhealthy =
      localDaemon !== null && (!localDaemon.installed || localDaemon.state !== "running");
    if (!localDaemonUnhealthy && !anyTailnetUnreachable && localTransportAvailable !== false) {
      return null;
    }
    return classifyLocalOutage({
      localDaemon,
      tailscale: thisComputerStatus,
      transportAvailable: localTransportAvailable,
      hasTailnetHosts,
      failureClasses,
    });
  }, [otherHosts, localDaemon, thisComputerStatus, localTransportAvailable]);

  const [selfEditOpen, setSelfEditOpen] = useState(false);

  const handleRenameSelf = useCallback(
    async (id: string, nextInstanceName: string | null) => {
      if (instanceNameCtx) {
        instanceNameCtx.setInstanceName(nextInstanceName);
        registry.syncEntryValue?.("instance_name", nextInstanceName);
      } else {
        await registry.commitSetting("instance_name", nextInstanceName);
      }
      if (surface === "shell") {
        const nextLabel = nextInstanceName ?? (effectiveHostname || hostName);
        if (nextLabel) {
          const synced = await setShellHostIdentity({
            displayName: nextLabel,
            hasInstanceName: true,
          });
          if (!synced && canRenameShellHost() && id) {
            await renameShellHost(id, nextLabel);
          }
        }
      }
    },
    [instanceNameCtx, registry, surface, effectiveHostname, hostName],
  );

  const handleToggleThisComputerTailscale = useCallback(
    async (on: boolean) => {
      if (isRemoteShellHost) {
        const res = await setShellLocalTailnetEnabled(on);
        if (!res.ok) throw new Error(res.error);
        if (res.localDaemon) setLocalDaemon(res.localDaemon);
        setLocalTransportAvailable(res.transportAvailable);
        if (res.tailscale) setLocalTailscaleOverride(res.tailscale);
        return;
      }
      await registry.commitSetting("tailscale.enabled", on);
    },
    [isRemoteShellHost, registry],
  );

  const handleRetryThisComputerTailscale = useCallback(async (): Promise<TailscaleSignal | null> => {
    if (isRemoteShellHost) {
      const res = await retryShellLocalTailnet();
      if (!res.ok) throw new Error(res.error);
      if (res.localDaemon) setLocalDaemon(res.localDaemon);
      setLocalTransportAvailable(res.transportAvailable);
      if (res.tailscale) setLocalTailscaleOverride(res.tailscale);
      return res.tailscale;
    }
    const next = await postTailscaleRetry();
    setOptimisticStatus(next);
    return next;
  }, [isRemoteShellHost]);

  const handleStartLocalDaemon = useCallback(async () => {
    if (localDaemonBusy) return;
    setLocalDaemonBusy(true);
    setLocalDaemonError("");
    try {
      const res = await startShellLocalDaemon();
      if (!res.ok) setLocalDaemonError(res.error);
      await refreshLocalComputerStatus();
      await refreshShellServers();
    } finally {
      setLocalDaemonBusy(false);
    }
  }, [localDaemonBusy, refreshLocalComputerStatus, refreshShellServers]);

  const handleRestartLocalDaemon = useCallback(async () => {
    if (localDaemonBusy) return;
    setLocalDaemonBusy(true);
    setLocalDaemonError("");
    try {
      const res = await restartShellLocalDaemon();
      if (!res.ok) setLocalDaemonError(res.error);
      await refreshLocalComputerStatus();
      await refreshShellServers();
    } finally {
      setLocalDaemonBusy(false);
    }
  }, [localDaemonBusy, refreshLocalComputerStatus, refreshShellServers]);

  const handleOpenWorkspace = useCallback(
    (host: OtherHostItem) => {
      if (surface === "shell") {
        const switchPromise = useShellHostsBridge
          ? switchShellHostEntry(host.id)
          : switchShellServer(host.id);
        void switchPromise.then((ok) => {
          if (ok) closeSettings();
        });
        return;
      }
      const safe = host.url && /^https?:\/\//i.test(host.url) ? host.url : null;
      if (safe) window.open(safe, "_blank", "noopener,noreferrer");
    },
    [surface, useShellHostsBridge, closeSettings],
  );

  const handleSwitchToLocal = useCallback(() => {
    if (!localShellServer) return;
    const switchPromise = useShellHostsBridge
      ? switchShellHostEntry(localShellServer.id)
      : switchShellServer(localShellServer.id);
    void switchPromise.then((ok) => {
      if (ok) closeSettings();
    });
  }, [localShellServer, useShellHostsBridge, closeSettings]);

  return (
    <div data-testid="settings-remote-panel" className="space-y-4">
      <SettingsRemoteThisHost
        mode="this-computer"
        hostName={thisComputerName}
        rawHostname={!isRemoteShellHost ? instanceNameCtx?.hostname : undefined}
        viewingRemoteName={isRemoteShellHost ? effectiveDisplayName : undefined}
        onSwitchToLocal={isRemoteShellHost && localShellServer ? handleSwitchToLocal : undefined}
        localDaemon={surface === "shell" ? localDaemon : null}
        localDaemonBusy={localDaemonBusy}
        localDaemonError={localDaemonError}
        onStartLocalDaemon={canControlShellLocalDaemon() ? handleStartLocalDaemon : undefined}
        onRestartLocalDaemon={canControlShellLocalDaemon() ? handleRestartLocalDaemon : undefined}
        localDaemonAutoStart={surface === "shell" ? localDaemonAutoStart : null}
        onToggleLocalDaemonAutoStart={
          surface === "shell" && localDaemonAutoStart !== null
            ? handleToggleLocalDaemonAutoStart
            : undefined
        }
        hostOnline={hostOnline}
        onToggleTailscale={isRemoteShellHost && canQueryShellLocalTailnet() ? handleToggleThisComputerTailscale : undefined}
        onRetryTailscale={isRemoteShellHost && canQueryShellLocalTailnet() ? handleRetryThisComputerTailscale : undefined}
        status={thisComputerStatus}
        registry={registry}
        onStatusUpdate={isRemoteShellHost ? setLocalTailscaleOverride : setOptimisticStatus}
        onRequestRenameSelf={!isRemoteShellHost && hostOnline ? () => setSelfEditOpen(true) : undefined}
        showPeers={false}
        remotePeers={[]}
        peersLoading={false}
        peersError=""
        shareCandidates={[]}
        onRemovePeer={async () => {}}
        onSharePeer={async () => {}}
      />

      <SettingsRemoteOtherHosts
        scope={surface === "shell" ? "app" : "host"}
        surface={surface}
        hosts={otherHosts}
        retiredSshHosts={surface === "shell" ? retiredSshHosts : []}
        legacyReviews={surface === "shell" ? legacyReviews : []}
        loading={surface === "browser" ? hostsLoading : false}
        listError={surface === "browser" ? hostsError : shellYamlError}
        checking={checking}
        canCheckReachability={surface === "browser" || useShellHostsBridge}
        linkTargetCanonicalUrl={linkTargetCanonicalUrl}
        canReceiveLinks={canReceiveLinks}
        localCanReachHosts={localCanReachHosts}
        localTailscaleStatus={thisComputerStatus}
        localDaemon={surface === "shell" ? localDaemon : null}
        localDaemonBusy={localDaemonBusy}
        localOutage={localOutage}
        canEnableTailscaleOnTarget={canEnableTailscaleOnTarget}
        tailscaleEnabled={thisComputerTailscaleEnabled}
        selfInstanceName={effectiveInstanceName}
        selfHostname={effectiveHostname}
        selfEditOpen={isRemoteShellHost ? selfEditOpen : false}
        onSelfEditOpenChange={isRemoteShellHost ? setSelfEditOpen : undefined}
        autoOpenMode={autoOpenMode}
        arrival={effectiveArrival}
        onEnableTailscale={() => handleToggleThisComputerTailscale(true)}
        onRetryLocalTailscale={async () => {
          await handleRetryThisComputerTailscale();
        }}
        onStartLocalDaemon={canControlShellLocalDaemon() ? handleStartLocalDaemon : undefined}
        onRestartLocalDaemon={canControlShellLocalDaemon() ? handleRestartLocalDaemon : undefined}
        onSetupTailscaleRequested={() => openSettings(SETTINGS_PLACES.hostsThisHost)}
        onOpenWorkspace={handleOpenWorkspace}
        onSelectSelfColor={(color) => instanceAccentCtx?.setColor(color)}
        onRenameSelf={handleRenameSelf}
        onCheckAll={() => void runReachabilityCheck()}
        onAddedBrowserHost={async () => {
          await loadHostEntries();
          await runReachabilityCheck();
        }}
        onUpdatedBrowserHost={async () => {
          await loadHostEntries();
          await runReachabilityCheck();
        }}
        onRemovedBrowserHost={loadHostEntries}
        onShellHostsRefresh={refreshShellServers}
      />

      {isRemoteShellHost && (
        <SettingsRemoteThisHost
          mode="viewing-remote"
          hostName={effectiveDisplayName}
          rawHostname={instanceNameCtx?.hostname}
          status={viewedHostStatus}
          registry={registry}
          onStatusUpdate={setOptimisticStatus}
          onRequestRenameSelf={() => setSelfEditOpen(true)}
          showPeers={true}
          remotePeers={hostEntries}
          peersLoading={hostsLoading}
          peersError={hostsError}
          shareCandidates={shareCandidates}
          onRemovePeer={async (name) => {
            await removeHost(name);
            await loadHostEntries();
          }}
          onSharePeer={async (server) => {
            const targetUrl =
              hostReach(server.url).kind === "local" && server.canonicalUrl
                ? server.canonicalUrl
                : server.url;
            const origin = normalizeRemoteOrigin(targetUrl);
            await addHost({ url: origin, name: server.name });
            await loadHostEntries();
          }}
        />
      )}

      {!isRemoteShellHost && selfEditOpen && (
        <HostFormDialog
          mode="edit"
          title="Rename this computer"
          initialName={effectiveInstanceName ?? ""}
          initialUrl={localShellServer?.url ?? (typeof window !== "undefined" ? window.location.origin : "")}
          nameEditable={true}
          namePlaceholder={effectiveHostname || effectiveDisplayName}
          nameHint="Owned by this host. Empty uses the hostname. Does not rename your Tailscale node."
          urlEnabled={false}
          urlDisabledHint="Local host address is discovered automatically"
          submitLabel="Save"
          onSubmit={async ({ name }) => {
            const trimmed = name.trim();
            await handleRenameSelf(localShellServer?.id ?? "__self__", trimmed === "" ? null : trimmed);
            if (surface === "shell") await refreshShellServers();
            setSelfEditOpen(false);
            return null;
          }}
          onCancel={() => setSelfEditOpen(false)}
        />
      )}

      {hostOnline ? (
        <SettingsTopic label="Connections">
          <McpEndpointRow canonicalUrl={viewedHostStatus.canonicalUrl} />
          <LinearAuthSettingsCard registry={registry} />
          <OpenAIMCPDisclosure
            registry={registry}
            address={effectiveAddress}
            arrival={effectiveArrival}
          />
        </SettingsTopic>
      ) : (
        <SettingsTopic label="Connections">
          <p
            data-testid="settings-connections-offline-note"
            className="text-xs text-text-secondary py-1.5"
          >
            Connect a host above to view its MCP endpoint, Linear auth, and OpenAI MCP settings.
          </p>
        </SettingsTopic>
      )}
    </div>
  );
}
