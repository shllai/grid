import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { Control } from "@/components/control";
import { OpenLinkDialog } from "@/components/desktop-shell/open-link-dialog";
import { CopyValueButton } from "@/components/settings-all-panel";
import { HostColorSquare } from "@/components/settings-remote-other-hosts";
import { TailscaleCapabilitiesStrip, TailscaleProgressStrip } from "@/components/settings-remote-this-host";
import {
  connectToBoundHost,
  submitHostAuthToken,
  useLocalTransportStatus,
  type HostConnection,
} from "@/lib/host-connection";
import { shortHostLabel } from "@/lib/host-label";
import {
  buildLinkHostCommand,
  classifyLocalOutage,
  isTailnetHostAddress,
  LOCAL_GRIDD_INSTALL_COMMAND,
  normalizeAddHostAddress,
} from "@/lib/host-workflows";
import {
  addShellHostDirect,
  addShellHostEntry,
  canAddShellHostDirect,
  canConfirmedRemoveShellHost,
  canControlShellLocalDaemon,
  canOpenShellDeepLink,
  canQueryShellLocalTailnet,
  canRemoveShellHost,
  canSetShellHostEntryUrl,
  canSetShellHostUrl,
  canUseShellHosts,
  confirmedRemoveShellHost,
  dismissShellRetiredSshHost,
  getShellLocalDaemonLifecycle,
  getShellLocalDaemonStatus,
  getShellLocalTailnetStatus,
  listShellHostsEnvelope,
  onShellDeepLinkPromptOpen,
  onShellHostsChanged,
  onShellLocalDaemonLifecycle,
  probeShellHost,
  refreshShellTransport,
  removeShellHost,
  removeShellHostEntry,
  replaceShellHostIdentity,
  restartShellLocalDaemon,
  retryShellLocalTailnet,
  setShellHostEntryUrl,
  setShellHostUrl,
  setShellLocalTailnetEnabled,
  startShellLocalDaemon,
  stopShellLocalDaemon,
  switchShellHostEntry,
  type RetiredSshHostNotice,
  type ShellLocalDaemonLifecycleEvent,
  type ShellLocalDaemonStatus,
  type ShellServer,
} from "@/lib/shell";
import type { HealthResponse } from "@/api/client";
import { safeHttpUrl } from "@/api/client";
import type { TailscaleSignal } from "@/lib/tailscale-signal";

function isLoopbackHttpOrigin(origin: string): boolean {
  if (!origin) return false;
  try {
    const h = new URL(origin).hostname.toLowerCase();
    return h === "localhost" || h === "::1" || h === "[::1]" || /^127\.\d+\.\d+\.\d+$/.test(h);
  } catch {
    return false;
  }
}

const PROBE_DEBOUNCE_MS = 300;
const ADMIN_MACHINES_URL = "https://login.tailscale.com/admin/machines";

export function BundledHostStatus({ hostConn }: { hostConn: HostConnection }) {
  const [savedHosts, setSavedHosts] = useState<ShellServer[]>([]);
  const [retiredSshHosts, setRetiredSshHosts] = useState<RetiredSshHostNotice[]>([]);
  const [yamlError, setYamlError] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
  const [repeatMatch, setRepeatMatch] = useState<ShellServer | null>(null);
  const [probeState, setProbeState] = useState<
    { kind: "idle" } | { kind: "probing" } | { kind: "ok"; health: HealthResponse } | { kind: "unreachable" }
  >({ kind: "idle" });
  const [linkOpen, setLinkOpen] = useState(false);
  const [linkFallbackOpen, setLinkFallbackOpen] = useState(false);
  const initialLinkIdsRef = useRef<Set<string> | null>(null);
  const urlInputRef = useRef<HTMLInputElement | null>(null);

  // Auth recovery (401)
  const [authToken, setAuthToken] = useState("");
  const [authSubmitting, setAuthSubmitting] = useState(false);
  const [authError, setAuthError] = useState<string | null>(null);

  // Disconnected / conflict host actions (retry, replace identity, edit, remove)
  const [actionBusy, setActionBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [editingHost, setEditingHost] = useState(false);
  const [editUrl, setEditUrl] = useState("");
  const [confirmingRemove, setConfirmingRemove] = useState(false);

  // Local gridd + local Tailscale state ("This computer")
  const [localDaemon, setLocalDaemon] = useState<ShellLocalDaemonStatus | null>(null);
  const [localLifecycle, setLocalLifecycle] = useState<ShellLocalDaemonLifecycleEvent | null>(null);
  const [localTailscale, setLocalTailscale] = useState<TailscaleSignal | null>(null);
  const [localTransportAvailable, setLocalTransportAvailable] = useState<boolean | null>(null);
  const [localBusy, setLocalBusy] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);
  const [openLinkOpen, setOpenLinkOpen] = useState(false);
  const localTransport = useLocalTransportStatus();
  const canOpenLink = canOpenShellDeepLink();

  const canAddDirect = canAddShellHostDirect() || canUseShellHosts();
  const useShellHosts = canUseShellHosts();

  const loadHosts = useCallback(() => {
    void listShellHostsEnvelope().then((env) => {
      if (!env) return;
      setSavedHosts(env.hosts);
      setRetiredSshHosts(env.retiredSshHosts);
      setYamlError(env.yamlError ?? null);
    });
  }, []);

  const refreshLocalComputer = useCallback(() => {
    if (canQueryShellLocalTailnet()) {
      void getShellLocalTailnetStatus().then((snap) => {
        if (!snap) return;
        if (snap.localDaemon) setLocalDaemon(snap.localDaemon);
        setLocalTransportAvailable(snap.transportAvailable);
        setLocalTailscale(snap.tailscale);
      });
      return;
    }
    if (!canControlShellLocalDaemon()) return;
    void getShellLocalDaemonStatus().then((st) => {
      if (st) setLocalDaemon(st);
    });
  }, []);

  useEffect(() => {
    loadHosts();
    setEditingHost(false);
    setConfirmingRemove(false);
    setActionError(null);
    setAuthError(null);
  }, [loadHosts, hostConn.status, hostConn.hostId]);

  useEffect(() => {
    return onShellDeepLinkPromptOpen(() => {
      setOpenLinkOpen(true);
    });
  }, []);

  useEffect(() => {
    return onShellHostsChanged(() => {
      loadHosts();
      refreshLocalComputer();
    });
  }, [loadHosts, refreshLocalComputer]);

  useEffect(() => {
    const applyLifecycle = (ev: ShellLocalDaemonLifecycleEvent) => {
      setLocalLifecycle(ev);
      if (ev.phase === "starting") {
        setLocalError(null);
      } else if (ev.phase === "failed") {
        const msg = ev.error
          ? ev.recoveryHint && !ev.error.includes(ev.recoveryHint)
            ? `${ev.error}\n${ev.recoveryHint}`
            : ev.error
          : ev.recoveryHint ?? "Local Grid server failed to start";
        setLocalError(msg);
        refreshLocalComputer();
      } else if (ev.phase === "running" || ev.phase === "stopped" || ev.phase === "wedged") {
        if (ev.phase === "running") setLocalError(null);
        refreshLocalComputer();
        loadHosts();
      }
    };
    let active = true;
    void getShellLocalDaemonLifecycle().then((initial) => {
      if (active && initial) applyLifecycle(initial);
    });
    const off = onShellLocalDaemonLifecycle((ev) => {
      if (active) applyLifecycle(ev);
    });
    return () => {
      active = false;
      off?.();
    };
  }, [loadHosts, refreshLocalComputer]);

  useEffect(() => {
    const hostTransport = hostConn.hostId ? localTransport?.hosts[hostConn.hostId] : undefined;
    const isTailnetLocalIssue =
      hostTransport?.route === "tailnet" &&
      localTransport !== null &&
      localTransport.phase !== "ready";
    const showLocalCheck =
      hostConn.status === "offline" ||
      isLoopbackHttpOrigin(hostConn.origin) ||
      isTailnetHostAddress(hostConn.origin) ||
      isTailnetLocalIssue;
    if (showLocalCheck) {
      refreshLocalComputer();
    } else {
      setLocalDaemon(null);
      setLocalTailscale(null);
      setLocalTransportAvailable(null);
    }
  }, [hostConn.status, hostConn.origin, hostConn.hostId, localTransport, refreshLocalComputer]);

  // Live probe preview for Add existing host
  useEffect(() => {
    if (!useShellHosts) {
      setProbeState({ kind: "idle" });
      return;
    }
    let origin: string;
    try {
      origin = normalizeAddHostAddress(url);
    } catch {
      setProbeState({ kind: "idle" });
      return;
    }
    let cancelled = false;
    const timer = setTimeout(() => {
      setProbeState({ kind: "probing" });
      void probeShellHost(origin).then((health) => {
        if (cancelled) return;
        if (health) setProbeState({ kind: "ok", health });
        else setProbeState({ kind: "unreachable" });
      });
    }, PROBE_DEBOUNCE_MS);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [url, useShellHosts]);

  const localSavedHost = useMemo(
    () => savedHosts.find((h) => isLoopbackHttpOrigin(h.url)) ?? null,
    [savedHosts],
  );
  const remoteSavedHosts = useMemo(
    () => savedHosts.filter((h) => !isLoopbackHttpOrigin(h.url)),
    [savedHosts],
  );

  const localCanonicalUrl =
    localTailscale?.canonicalUrl || localSavedHost?.canonicalUrl || "";
  const localCanReachHosts =
    Boolean(localTailscale?.canReachHosts) &&
    !(localDaemon && (!localDaemon.installed || localDaemon.state !== "running"));
  const localCanReceiveLinks =
    Boolean(localTailscale?.canReceiveLinks) &&
    localCanonicalUrl !== "" &&
    !(localDaemon && (!localDaemon.installed || localDaemon.state !== "running"));

  const localOutage = useMemo(() => {
    const hasTailnetHosts =
      remoteSavedHosts.some((h) => isTailnetHostAddress(h.url)) ||
      isTailnetHostAddress(hostConn.origin);
    if (!hasTailnetHosts) return null;
    if (localDaemon === null && localTailscale === null && localTransportAvailable === null) {
      return null;
    }
    const localDaemonUnhealthy =
      localDaemon !== null && (!localDaemon.installed || localDaemon.state !== "running");
    const isDisconnectedTailnet =
      hostConn.status === "disconnected" && isTailnetHostAddress(hostConn.origin);
    if (!localDaemonUnhealthy && !isDisconnectedTailnet && localTransportAvailable !== false) {
      return null;
    }
    return classifyLocalOutage({
      localDaemon,
      tailscale: localTailscale,
      transportAvailable: localTransportAvailable,
      hasTailnetHosts,
    });
  }, [remoteSavedHosts, hostConn.origin, hostConn.status, localDaemon, localTailscale, localTransportAvailable]);

  const newlyLinkedHosts = useMemo(() => {
    if (!linkOpen || !initialLinkIdsRef.current) return [];
    return remoteSavedHosts.filter(
      (h) =>
        !initialLinkIdsRef.current?.has(h.id.toLowerCase()) &&
        !initialLinkIdsRef.current?.has(h.url.toLowerCase()),
    );
  }, [linkOpen, remoteSavedHosts]);

  const handleOpenLinkPanel = useCallback(() => {
    initialLinkIdsRef.current = new Set(
      remoteSavedHosts.flatMap((h) => [h.id.toLowerCase(), h.url.toLowerCase()]),
    );
    setLinkOpen(true);
  }, [remoteSavedHosts]);

  const handleRetry = useCallback(() => {
    setActionError(null);
    void refreshShellTransport();
    void connectToBoundHost({
      mode: "bundled",
      hostId: hostConn.hostId,
      verifiedHostId: hostConn.expectedHostId ?? hostConn.durableHostId ?? null,
      name: hostConn.name,
      origin: hostConn.origin || null,
      canonicalUrl: hostConn.canonicalUrl ?? undefined,
    });
  }, [
    hostConn.canonicalUrl,
    hostConn.durableHostId,
    hostConn.expectedHostId,
    hostConn.hostId,
    hostConn.name,
    hostConn.origin,
  ]);

  const handleReplaceIdentity = useCallback(async () => {
    if (!hostConn.hostId || actionBusy) return;
    setActionBusy(true);
    setActionError(null);
    try {
      const res = await replaceShellHostIdentity(hostConn.hostId);
      if (!res.ok) {
        setActionError(res.error);
        return;
      }
      loadHosts();
      if (res.host) {
        void connectToBoundHost({
          mode: "bundled",
          hostId: res.host.id,
          verifiedHostId: res.host.hostId ?? res.host.id,
          name: res.host.name,
          origin: res.host.url,
          canonicalUrl: res.host.canonicalUrl,
        });
      }
    } finally {
      setActionBusy(false);
    }
  }, [actionBusy, hostConn.hostId, loadHosts]);

  const handleAuthSubmit = useCallback(
    async (e: FormEvent) => {
      e.preventDefault();
      const submitted = authToken;
      setAuthToken(""); // clear DOM/state immediately so credentials never linger
      if (!submitted.trim() || authSubmitting) return;
      setAuthSubmitting(true);
      setAuthError(null);
      try {
        const next = await submitHostAuthToken(submitted, hostConn);
        if (next.status === "auth_required") {
          setAuthError(next.error || "Invalid bearer token");
        }
      } finally {
        setAuthSubmitting(false);
      }
    },
    [authSubmitting, authToken, hostConn],
  );

  const openEditForm = useCallback(() => {
    setActionError(null);
    setEditUrl(hostConn.origin || "");
    setEditingHost(true);
  }, [hostConn.origin]);

  const handleSaveEdit = useCallback(
    async (e: FormEvent) => {
      e.preventDefault();
      if (!hostConn.hostId || actionBusy) return;
      setActionBusy(true);
      setActionError(null);
      try {
        const nextUrl = editUrl.trim();
        if (canSetShellHostEntryUrl()) {
          const res = await setShellHostEntryUrl(hostConn.hostId, nextUrl);
          if (!res.ok) {
            setActionError(res.error);
            return;
          }
          setEditingHost(false);
          void connectToBoundHost({
            mode: "bundled",
            hostId: hostConn.hostId,
            verifiedHostId: hostConn.expectedHostId ?? hostConn.durableHostId ?? null,
            name: hostConn.name,
            origin: res.url,
          });
          return;
        }
        if (canSetShellHostUrl()) {
          const ok = await setShellHostUrl(hostConn.hostId, nextUrl);
          if (!ok) {
            setActionError("Could not update host URL");
            return;
          }
          setEditingHost(false);
          return;
        }
        setActionError("Editing host URL is unavailable in this shell");
      } finally {
        setActionBusy(false);
      }
    },
    [
      actionBusy,
      editUrl,
      hostConn.durableHostId,
      hostConn.expectedHostId,
      hostConn.hostId,
      hostConn.name,
    ],
  );

  const handleConfirmRemove = useCallback(async () => {
    if (!hostConn.hostId || actionBusy) return;
    setActionBusy(true);
    setActionError(null);
    try {
      let ok = false;
      if (canConfirmedRemoveShellHost()) {
        ok = await confirmedRemoveShellHost(hostConn.hostId);
      } else if (canUseShellHosts()) {
        ok = await removeShellHostEntry(hostConn.hostId);
      } else if (canRemoveShellHost()) {
        ok = await removeShellHost(hostConn.hostId);
      }
      if (!ok) {
        setActionError("Failed to remove host");
      }
    } finally {
      setActionBusy(false);
    }
  }, [actionBusy, hostConn.hostId]);

  const handleAddHost = useCallback(
    async (e: FormEvent) => {
      e.preventDefault();
      if (submitting || !url.trim()) return;
      setFormError(null);
      setRepeatMatch(null);
      let normalizedUrl: string;
      try {
        normalizedUrl = normalizeAddHostAddress(url);
      } catch (err: unknown) {
        setFormError(
          err instanceof Error && err.message
            ? err.message
            : "Enter a valid https:// URL or bare *.ts.net name",
        );
        return;
      }
      const existingMatch = savedHosts.find(
        (h) =>
          h.url.toLowerCase() === normalizedUrl.toLowerCase() ||
          (h.canonicalUrl && h.canonicalUrl.toLowerCase() === normalizedUrl.toLowerCase()),
      );
      setSubmitting(true);
      try {
        const res = canUseShellHosts()
          ? await addShellHostEntry({
              url: normalizedUrl,
              ...(name.trim() ? { name: name.trim() } : {}),
              switchToHost: true,
            })
          : await addShellHostDirect(name.trim(), normalizedUrl);
        if (!res.ok) {
          if (existingMatch && /already registered/i.test(res.error)) {
            setRepeatMatch(existingMatch);
            return;
          }
          setFormError(res.error);
          return;
        }
        setName("");
        setUrl("");
        setProbeState({ kind: "idle" });
        loadHosts();
      } finally {
        setSubmitting(false);
      }
    },
    [loadHosts, name, savedHosts, submitting, url],
  );

  const handleAddHttpsForRetired = useCallback((notice: RetiredSshHostNotice) => {
    setFormError(null);
    setName(notice.name);
    setUrl(notice.suggestedUrl ?? "");
    urlInputRef.current?.focus();
  }, []);

  const handleDismissRetired = useCallback(
    async (target: string) => {
      await dismissShellRetiredSshHost(target);
      loadHosts();
    },
    [loadHosts],
  );

  const handleLocalAction = useCallback(
    async (action: "start" | "restart" | "stop") => {
      if (localBusy) return;
      setLocalBusy(true);
      setLocalError(null);
      try {
        const res =
          action === "start"
            ? await startShellLocalDaemon()
            : action === "stop"
              ? await stopShellLocalDaemon()
              : await restartShellLocalDaemon();
        if (!res.ok) {
          setLocalError(res.error);
        }
        refreshLocalComputer();
      } finally {
        setLocalBusy(false);
      }
    },
    [localBusy, refreshLocalComputer],
  );

  const handleEnableLocalTailscale = useCallback(async () => {
    if (localBusy) return;
    setLocalBusy(true);
    setLocalError(null);
    try {
      const res = await setShellLocalTailnetEnabled(true);
      if (!res.ok) {
        setLocalError(res.error);
        return;
      }
      if (res.localDaemon) setLocalDaemon(res.localDaemon);
      setLocalTransportAvailable(res.transportAvailable);
      if (res.tailscale) setLocalTailscale(res.tailscale);
    } finally {
      setLocalBusy(false);
    }
  }, [localBusy]);

  const handleRetryLocalTailscale = useCallback(async () => {
    if (localBusy) return;
    setLocalBusy(true);
    setLocalError(null);
    try {
      const res = await retryShellLocalTailnet();
      if (!res.ok) {
        setLocalError(res.error);
        return;
      }
      if (res.localDaemon) setLocalDaemon(res.localDaemon);
      setLocalTransportAvailable(res.transportAvailable);
      if (res.tailscale) setLocalTailscale(res.tailscale);
    } finally {
      setLocalBusy(false);
    }
  }, [localBusy]);

  let title = "Connecting to Host";
  let detail = hostConn.origin ? `Probing ${hostConn.origin}…` : "Connecting…";
  let hint: string | null = null;
  let titleTestId = "bundled-host-status-title";

  if (hostConn.status === "offline") {
    title = "Welcome to Grid — Connect a Host";
    detail =
      "Set up this computer or connect to an existing Grid host. You can edit hosts offline and open direct HTTPS servers without a local daemon.";
    titleTestId = "bundled-offline-title";
  } else if (hostConn.status === "auth_required") {
    title = `Authentication Required · ${hostConn.name || hostConn.origin || "host"}`;
    detail = hostConn.error || "Enter the host's bearer token (GRID_API_TOKEN) to connect.";
    hint = "Tokens stay in memory for this session only and are never written to hosts.yaml or localStorage.";
    titleTestId = "bundled-auth-title";
  } else if (hostConn.status === "id_conflict") {
    title = `Host Identity Changed · ${hostConn.name || hostConn.origin || "host"}`;
    detail =
      hostConn.error ||
      `Expected host ID ${hostConn.expectedHostId ?? "unknown"}, but this address reported ${hostConn.reportedHostId ?? "a different host"}.`;
    hint =
      "Connection stopped so work is never sent to the wrong Workspace. Confirm replacing the saved host identity only if you rebuilt or replaced this machine.";
    titleTestId = "bundled-id-conflict-title";
  } else if (hostConn.status === "cert_error") {
    title = "TLS Certificate Error";
    detail = hostConn.error || "TLS certificate verification failed.";
    hint =
      "Connection refused fail-closed. Untrusted, expired, or self-signed certificates cannot be bypassed.";
    titleTestId = "bundled-cert-error-title";
  } else if (hostConn.status === "version_incompatible") {
    title = "Incompatible Server Version";
    detail = hostConn.error || "Client and server API versions do not overlap.";
    hint =
      "Upgrade or roll back either the Grid desktop app or the target gridd/grid daemon so API versions match.";
    titleTestId = "bundled-version-error-title";
  } else if (hostConn.status === "disconnected") {
    title = `Can't reach ${hostConn.name || hostConn.origin || "host"}`;
    detail = hostConn.error || "No response from host.";
    titleTestId = "bundled-disconnected-title";
  }

  const probedName =
    probeState.kind === "ok"
      ? probeState.health.instanceName || shortHostLabel(probeState.health.hostname)
      : "";
  const localAuthUrl = localTailscale ? safeHttpUrl(localTailscale.authUrl) : null;
  const localDocsUrl = localTailscale ? safeHttpUrl(localTailscale.docsUrl) : null;
  const addNeedsTailscale =
    probeState.kind === "unreachable" && isTailnetHostAddress(url) && !localCanReachHosts;

  return (
    <div
      data-testid="bundled-host-status"
      data-status={hostConn.status}
      className="flex h-full w-full items-center justify-center overflow-auto bg-bg-primary p-6 text-text-primary"
    >
      <div className="w-full max-w-xl border border-border bg-bg-surface p-5 shadow-sm">
        <div className="mb-1 text-[10px] uppercase tracking-wider text-text-muted">
          Grid Desktop · {hostConn.status}
        </div>
        <h1 data-testid={titleTestId} className="text-sm font-semibold text-text-primary">
          {title}
        </h1>
        {hostConn.origin && (
          <div className="mt-1 break-all text-xs text-text-secondary">{hostConn.origin}</div>
        )}
        <p data-testid="bundled-host-status-detail" className="mt-2 text-xs text-text-secondary">
          {detail}
        </p>
        {hostConn.errorCode && (
          <div
            data-testid="bundled-host-status-code"
            className="mt-1 text-[11px] text-text-muted"
          >
            Code: <code>{hostConn.errorCode}</code>
          </div>
        )}
        {hint && <p className="mt-2 text-xs text-text-muted">{hint}</p>}

        {yamlError && (
          <div
            role="alert"
            data-testid="bundled-yaml-error"
            className="mt-3 border border-status-error/50 bg-bg-primary p-2.5 text-xs text-status-error"
          >
            Shared hosts.yaml could not be loaded (file left untouched): {yamlError}
          </div>
        )}

        {localTransport &&
          localTransport.phase !== "ready" &&
          localTransport.affectedHostCount > 0 && (
            <div
              role="alert"
              data-testid="bundled-local-transport-notice"
              data-transport-phase={localTransport.phase}
              className="mt-3 border border-amber-500/40 bg-amber-500/10 p-2.5 text-xs text-amber-200"
            >
              {localTransport.error ||
                "Local Grid tailnet service is unavailable. Direct HTTPS and local workspaces stay available."}
            </div>
          )}

        {localOutage && (
          <div
            role="status"
            data-testid="local-tailnet-outage-banner"
            data-outage-kind={localOutage.kind}
            className="mt-3 border border-signal-yellow/60 bg-bg-primary p-3 text-xs space-y-1.5"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <strong className="text-text-primary">{localOutage.headline}</strong>
              {localOutage.action === "install_gridd" ? (
                <CopyValueButton
                  value={LOCAL_GRIDD_INSTALL_COMMAND}
                  label="Copy install command"
                  text={localOutage.actionLabel}
                />
              ) : localOutage.action === "start_gridd" ? (
                <Control disabled={localBusy} onClick={() => void handleLocalAction("start")} variant="chip">
                  {localOutage.actionLabel}
                </Control>
              ) : localOutage.action === "restart_gridd" ? (
                <Control disabled={localBusy} onClick={() => void handleLocalAction("restart")} variant="chip">
                  {localOutage.actionLabel}
                </Control>
              ) : localOutage.action === "enable_tailscale" ? (
                <Control disabled={localBusy} onClick={() => void handleEnableLocalTailscale()} variant="chip">
                  {localOutage.actionLabel}
                </Control>
              ) : (
                <Control onClick={handleRetry} variant="chip">
                  {localOutage.actionLabel}
                </Control>
              )}
            </div>
            <p className="text-[11px] text-text-secondary">{localOutage.detail}</p>
          </div>
        )}

        {hostConn.status === "auth_required" && (
          <form
            data-testid="bundled-auth-form"
            onSubmit={(e) => void handleAuthSubmit(e)}
            className="mt-4 space-y-2 border border-border/80 bg-bg-primary p-3"
          >
            <label
              htmlFor="bundled-auth-token-input"
              className="block text-[11px] font-medium text-text-secondary"
            >
              Bearer Token
            </label>
            <input
              id="bundled-auth-token-input"
              data-testid="bundled-auth-token-input"
              type="password"
              value={authToken}
              onChange={(e) => {
                setAuthToken(e.target.value);
                if (authError) setAuthError(null);
              }}
              placeholder="Enter GRID_API_TOKEN"
              autoComplete="off"
              className="w-full border border-border bg-bg-surface px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
            />
            {authError && (
              <div role="alert" data-testid="bundled-auth-error" className="text-xs text-status-error">
                {authError}
              </div>
            )}
            <div className="flex flex-wrap gap-2">
              <Control
                type="submit"
                data-testid="bundled-auth-submit"
                disabled={authSubmitting || !authToken.trim()}
                variant="chip"
              >
                {authSubmitting ? "Verifying…" : "Sign In"}
              </Control>
            </div>
          </form>
        )}

        {hostConn.status !== "offline" && hostConn.status !== "connecting" && (
          <div className="mt-4 flex flex-wrap gap-2">
            {hostConn.status === "id_conflict" ? (
              <Control
                data-testid="bundled-host-replace-identity"
                disabled={actionBusy}
                onClick={() => void handleReplaceIdentity()}
                variant="chip"
              >
                {actionBusy ? "Replacing…" : "Replace Host Identity"}
              </Control>
            ) : (
              <Control
                data-testid="bundled-host-retry"
                onClick={handleRetry}
                variant="chip"
              >
                Retry
              </Control>
            )}
            {hostConn.hostId && (
              <Control
                data-testid="bundled-host-edit-toggle"
                onClick={openEditForm}
                variant="chip"
              >
                Edit URL
              </Control>
            )}
            {hostConn.hostId && !confirmingRemove && (
              <Control
                data-testid="bundled-host-remove-toggle"
                onClick={() => setConfirmingRemove(true)}
                variant="chip"
              >
                Remove Host
              </Control>
            )}
            {canOpenLink && (
              <Control
                data-testid="bundled-open-link-trigger"
                onClick={() => setOpenLinkOpen(true)}
                variant="chip"
              >
                Open link in Grid
              </Control>
            )}
          </div>
        )}

        {hostConn.status === "offline" && canOpenLink && (
          <div className="mt-3 flex flex-wrap gap-2">
            <Control
              data-testid="bundled-open-link-trigger"
              onClick={() => setOpenLinkOpen(true)}
              variant="chip"
            >
              Open link in Grid
            </Control>
          </div>
        )}

        {actionError && (
          <div role="alert" className="mt-2 text-xs text-status-error">
            {actionError}
          </div>
        )}

        {editingHost && hostConn.hostId && (
          <form
            data-testid="bundled-edit-host-form"
            onSubmit={(e) => void handleSaveEdit(e)}
            className="mt-3 space-y-2 border border-border/80 bg-bg-primary p-3 text-xs"
          >
            <input
              type="text"
              required
              value={editUrl}
              onChange={(e) => setEditUrl(e.target.value)}
              aria-label="Edit host URL"
              placeholder="https://grid-host.tail1234.ts.net"
              className="w-full border border-border bg-bg-surface px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
            />
            <div className="flex gap-2">
              <Control type="submit" disabled={actionBusy} variant="chip">
                {actionBusy ? "Saving…" : "Save"}
              </Control>
              <Control type="button" onClick={() => setEditingHost(false)} variant="chip">
                Cancel
              </Control>
            </div>
          </form>
        )}

        {confirmingRemove && hostConn.hostId && (
          <div
            data-testid="bundled-remove-confirm-box"
            className="mt-3 border border-status-error/50 bg-bg-primary p-3 text-xs"
          >
            <p className="text-text-secondary">
              Remove <strong className="text-text-primary">{hostConn.name || hostConn.origin}</strong> from saved hosts?
            </p>
            <div className="mt-2 flex gap-2">
              <Control
                data-testid="bundled-host-remove-confirm"
                disabled={actionBusy}
                onClick={() => void handleConfirmRemove()}
                variant="chip"
              >
                {actionBusy ? "Removing…" : "Confirm Remove"}
              </Control>
              <Control onClick={() => setConfirmingRemove(false)} variant="chip">
                Cancel
              </Control>
            </div>
          </div>
        )}

        {/* Section 1: This computer (always above Other hosts) */}
        {(localDaemon !== null || localTailscale !== null || localSavedHost !== null) && (
          <section
            aria-label="This computer"
            data-testid="bundled-this-computer"
            className="mt-5 border-t border-border pt-4 text-xs space-y-2.5"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-[11px] font-semibold uppercase tracking-wide text-text-secondary">
                This computer
              </h2>
              {localSavedHost && (
                <Control
                  data-testid={`bundled-connect-host-${localSavedHost.id}`}
                  onClick={() => void switchShellHostEntry(localSavedHost.id)}
                  variant="chip"
                >
                  Open local Workspace
                </Control>
              )}
            </div>

            {localDaemon && localDaemon.installed && (
              <div
                data-testid="bundled-local-server-controls"
                data-lifecycle-phase={localLifecycle?.phase ?? localDaemon.state}
                className="border border-border/70 bg-bg-primary p-2.5 space-y-1.5"
              >
                <div className="text-text-secondary">
                  Local server ({localDaemon.mode === "supervised" ? "Supervised gridd" : "Local daemon"}):{" "}
                  <strong className="text-text-primary">
                    {localLifecycle?.phase === "starting" ? "starting" : localDaemon.state}
                  </strong>
                  {localDaemon.version ? ` · v${localDaemon.version}` : ""}
                  {localDaemon.classification ? ` · ${localDaemon.classification}` : ""}
                </div>
                {localLifecycle?.phase === "starting" && (
                  <p data-testid="bundled-local-starting-hint" className="text-[11px] text-text-muted">
                    {localLifecycle.autoStart ? "Starting local Grid server automatically…" : "Starting local Grid server…"}
                  </p>
                )}
                {localDaemon.summary && !localError?.includes(localDaemon.summary) && (
                  <p className="break-words text-[11px] text-text-muted">{localDaemon.summary}</p>
                )}
                {localDaemon.recoveryHint && !localError?.includes(localDaemon.recoveryHint) && (
                  <p className="break-words text-[11px] text-text-muted">{localDaemon.recoveryHint}</p>
                )}
                {localError && (
                  <div role="alert" className="whitespace-pre-line break-words text-xs text-status-error">
                    {localError}
                  </div>
                )}
                <div className="flex flex-wrap gap-2 pt-0.5">
                  {localDaemon.state === "stopped" && (
                    <Control
                      data-testid="bundled-local-start"
                      disabled={localBusy || localLifecycle?.phase === "starting"}
                      onClick={() => void handleLocalAction("start")}
                      variant="chip"
                    >
                      {localBusy || localLifecycle?.phase === "starting" ? "Starting…" : "Start Local Server"}
                    </Control>
                  )}
                  {(localDaemon.state === "wedged" || localDaemon.state === "running") && (
                    <Control
                      data-testid="bundled-local-restart"
                      disabled={localBusy}
                      onClick={() => void handleLocalAction("restart")}
                      variant="chip"
                    >
                      {localBusy ? "Restarting…" : "Restart Local Server"}
                    </Control>
                  )}
                  {localDaemon.state === "running" && (
                    <Control
                      data-testid="bundled-local-stop"
                      disabled={localBusy}
                      onClick={() => void handleLocalAction("stop")}
                      variant="chip"
                    >
                      {localBusy ? "Stopping…" : "Stop Local Server"}
                    </Control>
                  )}
                </div>
              </div>
            )}

            {localDaemon && !localDaemon.installed && (
              <div
                data-testid="bundled-local-not-installed"
                className="border border-border/70 bg-bg-primary p-2.5 space-y-1.5 text-[11px] text-text-muted"
              >
                <p className="text-text-primary font-medium">Local Grid server is not installed on this computer</p>
                <p>
                  Optional for direct HTTPS hosts. Install local <code>gridd</code> to use Grid Tailscale and receive
                  host links:
                </p>
                <div className="flex flex-wrap items-center gap-2">
                  <code className="border border-border bg-bg-surface px-2 py-0.5 text-text-primary">
                    {LOCAL_GRIDD_INSTALL_COMMAND}
                  </code>
                  <CopyValueButton value={LOCAL_GRIDD_INSTALL_COMMAND} label="Copy install command" />
                </div>
              </div>
            )}

            {localTailscale && (
              <div data-testid="bundled-local-tailscale" className="space-y-2">
                {localTailscale.state === "off" ? (
                  <div className="border border-border/70 bg-bg-primary p-2.5 space-y-2">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="text-text-secondary">
                        Grid Tailscale is off on this computer.
                      </span>
                      {canQueryShellLocalTailnet() && (
                        <Control
                          data-testid="bundled-enable-tailscale"
                          disabled={localBusy}
                          onClick={() => void handleEnableLocalTailscale()}
                          variant="chip"
                        >
                          {localBusy ? "Enabling…" : "Enable Tailscale"}
                        </Control>
                      )}
                    </div>
                    <TailscaleCapabilitiesStrip localDaemon={localDaemon} status={localTailscale} />
                  </div>
                ) : (
                  <>
                    <TailscaleProgressStrip status={localTailscale} localDaemon={localDaemon} showCapabilities={true} />
                    {localTailscale.state === "needs_login" && localAuthUrl && (
                      <div className="flex flex-wrap items-center gap-2">
                        <a
                          href={localAuthUrl}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="border border-border px-2 py-1 text-xs text-accent hover:underline"
                        >
                          Sign in to Tailscale ↗
                        </a>
                        <CopyValueButton value={localAuthUrl} label="Copy sign-in URL" />
                      </div>
                    )}
                    {localTailscale.state === "needs_approval" && (
                      <a
                        href={localDocsUrl ?? ADMIN_MACHINES_URL}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="inline-block border border-border px-2 py-1 text-xs text-accent hover:underline"
                      >
                        Open admin machines ↗
                      </a>
                    )}
                    {localTailscale.state === "error" && (
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-status-error">{localTailscale.error}</span>
                        {canQueryShellLocalTailnet() && (
                          <Control disabled={localBusy} onClick={() => void handleRetryLocalTailscale()} variant="chip">
                            Retry
                          </Control>
                        )}
                      </div>
                    )}
                  </>
                )}
              </div>
            )}
          </section>
        )}

        {/* Section 2: Other hosts */}
        <section
          aria-label="Other hosts"
          data-testid="bundled-other-hosts"
          className="mt-5 border-t border-border pt-4 space-y-3"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-[11px] font-semibold uppercase tracking-wide text-text-secondary">
              Other hosts
            </h2>
            {canAddDirect && (
              <div className="flex flex-wrap gap-1.5">
                <Control
                  data-testid="bundled-link-host-toggle"
                  onClick={() => (linkOpen ? setLinkOpen(false) : handleOpenLinkPanel())}
                  variant="chip"
                >
                  {linkOpen ? "Hide Link new host" : "Link new host"}
                </Control>
              </div>
            )}
          </div>

          {retiredSshHosts.length > 0 && (
            <div
              data-testid="bundled-retired-ssh-notice"
              className="border border-border/70 bg-bg-primary p-2.5 text-xs"
            >
              <div className="mb-1 text-[11px] font-medium text-text-secondary">
                Legacy Host Entries Need HTTPS Addresses
              </div>
              <p className="mb-2 text-[11px] text-text-muted">
                Grid connects to remote hosts over HTTPS. Add each host&apos;s HTTPS address (from{" "}
                <code>grid whoami</code> on that machine) below.
              </p>
              <div className="flex flex-col gap-1.5">
                {retiredSshHosts.map((notice) => (
                  <div
                    key={notice.target}
                    data-testid={`retired-ssh-row-${notice.target}`}
                    className="flex flex-wrap items-center justify-between gap-2 border border-border/70 bg-bg-surface px-2.5 py-1.5"
                  >
                    <div className="min-w-0">
                      <div className="truncate font-medium text-text-primary">{notice.name}</div>
                      <div className="truncate text-[11px] text-text-muted">
                        Former target: {notice.target}
                        {notice.suggestedUrl ? ` · ${notice.suggestedUrl}` : ""}
                      </div>
                    </div>
                    <div className="flex gap-1.5">
                      <Control
                        data-testid={`retired-ssh-add-${notice.target}`}
                        onClick={() => handleAddHttpsForRetired(notice)}
                        variant="chip"
                      >
                        Add HTTPS address
                      </Control>
                      <Control
                        data-testid={`retired-ssh-dismiss-${notice.target}`}
                        onClick={() => void handleDismissRetired(notice.target)}
                        variant="chip"
                      >
                        Dismiss
                      </Control>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}

          {linkOpen && (
            <div
              data-testid="bundled-link-host-panel"
              className="border border-border bg-bg-primary p-3 text-xs space-y-2.5"
            >
              {localCanReceiveLinks ? (
                <>
                  <p className="text-[11px] text-text-secondary">
                    Run this single command on the new machine to install missing server components and link both
                    machines automatically:
                  </p>
                  <code
                    data-testid="bundled-link-host-command"
                    className="block select-all break-all border border-border bg-bg-surface px-2.5 py-1.5 font-mono text-[11px] text-text-primary"
                  >
                    {buildLinkHostCommand(localCanonicalUrl)}
                  </code>
                  <div className="flex flex-wrap items-center gap-2">
                    <CopyValueButton value={buildLinkHostCommand(localCanonicalUrl)} label="Copy command" />
                    <button
                      type="button"
                      onClick={() => setLinkFallbackOpen((v) => !v)}
                      className="text-[11px] text-text-secondary hover:text-text-primary"
                    >
                      {linkFallbackOpen ? "▾ Callback failed?" : "▸ Callback failed?"}
                    </button>
                  </div>
                  {linkFallbackOpen && (
                    <p className="text-[11px] text-text-muted">
                      If the target cannot call back, paste the target&apos;s printed HTTPS address into{" "}
                      <strong>Add existing host</strong> below.
                    </p>
                  )}
                  {newlyLinkedHosts.length > 0 && (
                    <div
                      data-testid="bundled-link-host-arrived"
                      role="status"
                      className="border border-accent-green/50 bg-bg-surface p-2 space-y-1.5"
                    >
                      <div className="text-[11px] font-medium text-accent-green">Host registered automatically</div>
                      {newlyLinkedHosts.map((h) => (
                        <div key={h.id} className="flex items-center justify-between gap-2">
                          <span className="truncate text-text-primary">{h.name}</span>
                          <Control
                            data-testid="bundled-link-open-workspace"
                            onClick={() => void switchShellHostEntry(h.id)}
                            variant="chip"
                          >
                            Open Workspace
                          </Control>
                        </div>
                      ))}
                    </div>
                  )}
                </>
              ) : (
                <div data-testid="bundled-link-host-gate" className="space-y-2 text-[11px] text-text-secondary">
                  <p>
                    Link new host needs local <code>gridd</code> and an active HTTPS Tailscale address on{" "}
                    <strong>This computer</strong> above. You can still use <strong>Add existing host</strong> below
                    immediately.
                  </p>
                  {localDaemon && localDaemon.installed && localDaemon.state === "stopped" && (
                    <Control disabled={localBusy} onClick={() => void handleLocalAction("start")} variant="chip">
                      Start Local Server
                    </Control>
                  )}
                  {localDaemon && localDaemon.installed && localDaemon.state === "running" && canQueryShellLocalTailnet() && (
                    <Control disabled={localBusy} onClick={() => void handleEnableLocalTailscale()} variant="chip">
                      Enable Tailscale
                    </Control>
                  )}
                </div>
              )}
            </div>
          )}

          {remoteSavedHosts.length > 0 && (
            <div className="flex flex-col gap-1.5">
              {remoteSavedHosts.map((h) => (
                <div
                  key={h.id}
                  className="flex items-center justify-between gap-2 border border-border/70 bg-bg-primary px-2.5 py-1.5 text-xs"
                >
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5">
                      <span className="truncate font-medium text-text-primary">{h.name}</span>
                      {h.verified === false && (
                        <span className="shrink-0 rounded border border-border px-1 text-[10px] text-text-muted">
                          Unverified
                        </span>
                      )}
                    </div>
                    <div className="truncate text-[11px] text-text-muted">{h.url}</div>
                  </div>
                  <Control
                    data-testid={`bundled-connect-host-${h.id}`}
                    onClick={() => void switchShellHostEntry(h.id)}
                    variant="chip"
                  >
                    Open Workspace
                  </Control>
                </div>
              ))}
            </div>
          )}

          {canAddDirect && (
            <form
              data-testid="bundled-offline-add-host-form"
              onSubmit={(e) => void handleAddHost(e)}
              className="border border-border/80 bg-bg-primary p-3 space-y-2"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="text-[11px] font-medium text-text-primary">Add existing host</span>
                <span className="text-[10px] text-text-muted">Saved on this computer only</span>
              </div>

              <div className="flex flex-col gap-2">
                <input
                  ref={urlInputRef}
                  type="text"
                  required
                  value={url}
                  onChange={(e) => {
                    setUrl(e.target.value);
                    setFormError(null);
                    setRepeatMatch(null);
                  }}
                  placeholder="https://grid-host.tail1234.ts.net or grid-host.tail1234.ts.net"
                  aria-label="Host URL"
                  className="border border-border bg-bg-surface px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
                />

                <input
                  type="text"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder={probedName || "Name (optional — reported by host)"}
                  aria-label="Host name"
                  className="border border-border bg-bg-surface px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
                />

                {probeState.kind === "probing" && (
                  <p className="text-[10px] text-text-muted">Checking /api/health…</p>
                )}
                {probeState.kind === "ok" && (
                  <div
                    data-testid="bundled-add-probe-preview"
                    className="flex items-center gap-2 border border-border/70 bg-bg-surface px-2 py-1 text-xs"
                  >
                    <HostColorSquare color={probeState.health.instanceColor} />
                    <span className="font-medium text-text-primary">{probedName || "Reachable"}</span>
                  </div>
                )}
                {probeState.kind === "unreachable" && (
                  <div className="space-y-1 text-[10px] text-signal-yellow">
                    <p>Could not reach /api/health. You can still save this address offline.</p>
                    {addNeedsTailscale && canQueryShellLocalTailnet() && (
                      <Control
                        data-testid="bundled-add-setup-tailscale"
                        disabled={localBusy}
                        onClick={() => void handleEnableLocalTailscale()}
                        variant="chip"
                      >
                        Set up Grid Tailscale
                      </Control>
                    )}
                  </div>
                )}

                {repeatMatch && (
                  <div
                    role="status"
                    data-testid="bundled-add-repeat-notice"
                    className="flex flex-wrap items-center justify-between gap-2 border border-border bg-bg-surface px-2 py-1.5 text-xs"
                  >
                    <span className="text-text-secondary">
                      Already registered as <strong className="text-text-primary">{repeatMatch.name}</strong>.
                    </span>
                    <Control
                      onClick={() => void switchShellHostEntry(repeatMatch.id)}
                      variant="chip"
                    >
                      Open Workspace
                    </Control>
                  </div>
                )}

                {formError && (
                  <div role="alert" className="text-xs text-status-error">
                    {formError}
                  </div>
                )}

                <div className="flex flex-wrap gap-2">
                  <Control
                    type="submit"
                    data-testid="bundled-add-direct-submit"
                    disabled={submitting}
                    variant="chip"
                  >
                    {submitting
                      ? "Connecting…"
                      : probeState.kind === "unreachable"
                        ? "Save Offline"
                        : "Connect Host"}
                  </Control>
                </div>
              </div>
            </form>
          )}
        </section>
      </div>

      <OpenLinkDialog
        open={openLinkOpen}
        onClose={() => setOpenLinkOpen(false)}
      />
    </div>
  );
}
