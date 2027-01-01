import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  addHost,
  checkHosts,
  getHosts,
  getTailscaleStatus,
  normalizeRemoteOrigin,
  removeHost,
  type HostCheckResult,
  type HostListEntry,
} from "@/api/client";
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
import { getActiveHostConnection } from "@/lib/host-connection";
import { mcpEndpointUrl } from "@/lib/mcp-endpoint";
import { SETTINGS_PLACES, type SettingsAddress } from "@/lib/settings-address";
import {
  canRenameShellHost,
  canUseShellHosts,
  checkShellHosts,
  listShellHostsEnvelope,
  listShellServers,
  onShellHostsChanged,
  onShellServersChanged,
  renameShellHost,
  setShellHostIdentity,
  type RetiredSshHostNotice,
  type ShellHostCheckResult,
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
      sublabel="For MCP clients on your tailnet (Claude Code, Codex). Claude Desktop uses ssh <host> xk mcp instead."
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

function defaultOffStatus(hostName: string, registry: RemoteRegistrySlice): TailscaleSignal {
  const regEnabled = registry.settingValue("tailscale.enabled");
  const regHostname = registry.settingValue("tailscale.hostname");
  const regAllow = registry.settingValue("tailscale.allow_tailnet_members");
  const desired =
    typeof regHostname === "string" && regHostname !== ""
      ? regHostname
      : hostName
        ? `hk-${hostName}`
        : "";
  return narrowTailscaleSignal({
    state: "off",
    enabled: regEnabled === true,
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
  const { address: dialogAddress, arrival: dialogArrival } = useSettingsDialog();
  const instanceNameCtx = useOptionalInstanceName();
  const instanceAccentCtx = useOptionalInstanceAccent();
  const effectiveAddress = address ?? dialogAddress;
  const effectiveArrival = arrival ?? dialogArrival;
  const autoOpenAdd =
    effectiveAddress.tab === SETTINGS_PLACES.addHost.tab &&
    effectiveAddress.section === SETTINGS_PLACES.addHost.section &&
    effectiveAddress.item === SETTINGS_PLACES.addHost.item;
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
    if (socketStatus !== null) return;
    let cancelled = false;
    void getTailscaleStatus()
      .then((next) => {
        if (!cancelled) setSeededStatus(next);
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [socketStatus]);

  const status = optimisticStatus ?? socketStatus ?? seededStatus ?? defaultOffStatus(hostName, registry);

  const [shellServers, setShellServers] = useState<ShellServer[]>([]);
  const [retiredSshHosts, setRetiredSshHosts] = useState<RetiredSshHostNotice[]>([]);
  const [legacyReviews, setLegacyReviews] = useState<string[]>([]);
  const [shellYamlError, setShellYamlError] = useState<string>("");
  const [shellChecksById, setShellChecksById] = useState<Record<string, ShellHostCheckResult>>({});
  const useShellHostsBridge = surface === "shell" && canUseShellHosts();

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
    if (canUseShellHosts()) {
      void runShellReachabilityCheck();
    }
  }, [applyShellHostsList, runShellReachabilityCheck]);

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
  }, [surface, runShellReachabilityCheck]);

  const currentShellServer = useMemo(
    () => (surface === "shell" ? shellServers.find(isSelfHost) ?? null : null),
    [surface, shellServers],
  );
  const isRemoteShellHost =
    surface === "shell" &&
    currentShellServer !== null &&
    hostReach(currentShellServer.url).kind !== "local";
  const localShellServer = useMemo(
    () =>
      surface === "shell"
        ? shellServers.find((s) => hostReach(s.url).kind === "local") ?? null
        : null,
    [surface, shellServers],
  );
  const linkTargetCanonicalUrl =
    surface === "shell" && isRemoteShellHost
      ? localShellServer?.canonicalUrl ?? ""
      : status.canonicalUrl;
  const canEnableTailscaleOnTarget = surface === "browser" || !isRemoteShellHost;
  const tailscaleEnabled = status.enabled || registry.settingValue("tailscale.enabled") === true;

  const [hostEntries, setHostEntries] = useState<HostListEntry[]>([]);
  const [hostsLoading, setHostsLoading] = useState(false);
  const [hostsError, setHostsError] = useState("");
  const [checksByName, setChecksByName] = useState<Record<string, HostCheckResult>>({});
  const [checking, setChecking] = useState(false);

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

  const needsDaemonHosts = surface === "browser" || isRemoteShellHost;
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
    void loadHostEntries();
    if (surface === "browser") {
      void runReachabilityCheck();
    }
  }, [hostsGen, surface, isRemoteShellHost, refreshShellServers, loadHostEntries, runReachabilityCheck]);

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
      return shellServers.map((s) => {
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
                  error: check.error,
                },
              }
            : {}),
        };
      });
    }
    const conn = getActiveHostConnection();
    const selfOrigin =
      conn.mode === "bundled" && conn.origin
        ? conn.origin
        : typeof window !== "undefined"
          ? window.location.origin
          : "";
    const selfTransport = deriveShellTransport(selfOrigin);
    const selfItem: OtherHostItem = {
      id: "__self__",
      name: effectiveDisplayName || "this host",
      url: selfOrigin,
      transport: selfTransport,
      accentColor: instanceAccentCtx?.color ?? undefined,
      isSelf: true,
      check: {
        name: effectiveDisplayName || "this host",
        url: selfOrigin,
        transport: selfTransport === "local" ? "http" : selfTransport,
        reachable: true,
        drift: false,
      },
    };
    return [
      selfItem,
      ...hostEntries.map((entry) => ({
        id: entry.name,
        name: entry.name,
        url: entry.url,
        ...(entry.canonicalUrl ? { canonicalUrl: entry.canonicalUrl } : {}),
        transport: entry.transport,
        check: checksByName[entry.name],
      })),
    ];
  }, [
    surface,
    shellServers,
    shellChecksById,
    instanceNameCtx?.displayName,
    instanceAccentCtx?.color,
    effectiveDisplayName,
    hostEntries,
    checksByName,
  ]);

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
          if (!synced && canRenameShellHost()) {
            await renameShellHost(id, nextLabel);
          }
        }
      }
    },
    [instanceNameCtx, registry, surface, effectiveHostname, hostName],
  );

  return (
    <div data-testid="settings-remote-panel" className="space-y-4">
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
        canEnableTailscaleOnTarget={canEnableTailscaleOnTarget}
        tailscaleEnabled={tailscaleEnabled}
        selfInstanceName={effectiveInstanceName}
        selfHostname={effectiveHostname}
        selfEditOpen={selfEditOpen}
        onSelfEditOpenChange={setSelfEditOpen}
        autoOpenAdd={autoOpenAdd}
        arrival={effectiveArrival}
        onEnableTailscale={async () => {
          await registry.commitSetting("tailscale.enabled", true);
        }}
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
      <SettingsRemoteThisHost
        hostName={effectiveDisplayName}
        rawHostname={instanceNameCtx?.hostname}
        status={status}
        registry={registry}
        onStatusUpdate={setOptimisticStatus}
        onRequestRenameSelf={() => setSelfEditOpen(true)}
        showPeers={isRemoteShellHost}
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
      <SettingsTopic label="Connections">
        <McpEndpointRow canonicalUrl={status.canonicalUrl} />
        <LinearAuthSettingsCard registry={registry} />
        <OpenAIMCPDisclosure
          registry={registry}
          address={effectiveAddress}
          arrival={effectiveArrival}
        />
      </SettingsTopic>
    </div>
  );
}
