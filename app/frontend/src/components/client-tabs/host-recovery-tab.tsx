/**
 * Non-blocking Per-Host Recovery client-local tab (`client:host-recovery:<hostKey>`).
 *
 * Renders strictly inside the stage when the user selects an unavailable host
 * (`auth_required`, `id_conflict`, `cert_error`, `version_incompatible`,
 * `disconnected`, or named `offline`), keeping `GridV2Sidebar`, `GridV2Footer`,
 * and every other host clickable and unaffected.
 *
 * Preserves all security and recovery contracts:
 * - Strictly in-memory `401` bearer token submission (masked input cleared
 *   immediately on submit; never written to `hosts.yaml`, `prefs.json`, or `localStorage`).
 * - Explicit `hosts:replace-identity` confirmation on `host_id_mismatch` (`id_conflict`).
 * - Fail-closed TLS certificate errors (`cert_error`) with zero bypass controls.
 * - API version mismatch & HTTP `426` guidance (`version_incompatible`).
 * - Consolidated local Tailscale outage banner (`local-tailnet-outage-banner`)
 *   and local supervised `gridd` recovery controls when recovering a local host.
 */

import { useCallback, useEffect, useMemo, useState, type FormEvent } from "react";
import { safeHttpUrl } from "@/api/client";
import { Control } from "@/components/control";
import { CopyValueButton } from "@/components/settings-all-panel";
import {
  TailscaleCapabilitiesStrip,
  TailscaleProgressStrip,
} from "@/components/settings-remote-this-host";
import {
  connectToBoundHost,
  submitHostAuthToken,
  useLocalTransportStatus,
  type HostConnection,
} from "@/lib/host-connection";
import {
  classifyLocalOutage,
  isLoopbackOrigin,
  isTailnetHostAddress,
  LOCAL_GRIDD_INSTALL_COMMAND,
} from "@/lib/host-workflows";
import {
  canConfirmedRemoveShellHost,
  canControlShellLocalDaemon,
  canQueryShellLocalTailnet,
  canRemoveShellHost,
  canSetShellHostEntryUrl,
  canSetShellHostUrl,
  canUseShellHosts,
  confirmedRemoveShellHost,
  getShellLocalDaemonLifecycle,
  getShellLocalDaemonStatus,
  getShellLocalTailnetStatus,
  listShellHostsEnvelope,
  onShellHostsChanged,
  onShellLocalDaemonLifecycle,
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
  type ShellLocalDaemonLifecycleEvent,
  type ShellLocalDaemonStatus,
  type ShellServer,
} from "@/lib/shell";
import type { TailscaleSignal } from "@/lib/tailscale-signal";

const ADMIN_MACHINES_URL = "https://login.tailscale.com/admin/machines";

export interface HostRecoveryTabProps {
  hostConn: HostConnection;
  /** Optional unresolved canonical Tab ID when navigating to an unavailable host. */
  unresolvedTabId?: string;
  /** Optional custom retry handler (e.g. `wsCtx.refreshWorkspace` in viewer/multi-host mode). */
  onRetry?: () => void;
  /** Optional callback to open client-local Settings -> Hosts. */
  onManageHosts?: () => void;
}

export function HostRecoveryTab({
  hostConn,
  unresolvedTabId,
  onRetry,
  onManageHosts,
}: HostRecoveryTabProps) {
  const [savedHosts, setSavedHosts] = useState<ShellServer[]>([]);
  const [yamlError, setYamlError] = useState<string | null>(null);

  // Auth recovery (401) — token kept strictly in transient component state and cleared on submit
  const [authToken, setAuthToken] = useState("");
  const [authSubmitting, setAuthSubmitting] = useState(false);
  const [authError, setAuthError] = useState<string | null>(null);

  // Per-host recovery actions (replace identity, edit URL, remove host)
  const [actionBusy, setActionBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [editingHost, setEditingHost] = useState(false);
  const [editUrl, setEditUrl] = useState("");
  const [confirmingRemove, setConfirmingRemove] = useState(false);

  // Local gridd + local Tailscale diagnostics (only for loopback or tailnet recovery)
  const [localDaemon, setLocalDaemon] = useState<ShellLocalDaemonStatus | null>(null);
  const [localLifecycle, setLocalLifecycle] =
    useState<ShellLocalDaemonLifecycleEvent | null>(null);
  const [localTailscale, setLocalTailscale] = useState<TailscaleSignal | null>(null);
  const [localTransportAvailable, setLocalTransportAvailable] = useState<boolean | null>(null);
  const [localBusy, setLocalBusy] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);

  const localTransport = useLocalTransportStatus();
  const isLoopbackHost = isLoopbackOrigin(hostConn.origin);

  const canEditUrl =
    Boolean(hostConn.hostId) &&
    (hostConn.mode === "bundled" || canSetShellHostEntryUrl() || canSetShellHostUrl());
  const canRemove =
    Boolean(hostConn.hostId) &&
    (hostConn.mode === "bundled" ||
      canConfirmedRemoveShellHost() ||
      canUseShellHosts() ||
      canRemoveShellHost());

  const loadHosts = useCallback(() => {
    void listShellHostsEnvelope().then((env) => {
      if (!env) return;
      setSavedHosts(env.hosts);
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
    setAuthToken("");
  }, [loadHosts, hostConn.status, hostConn.hostId, hostConn.origin]);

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
    const needsLocalCheck =
      isLoopbackHost || isTailnetHostAddress(hostConn.origin) || isTailnetLocalIssue;
    if (needsLocalCheck) {
      refreshLocalComputer();
    } else {
      setLocalDaemon(null);
      setLocalTailscale(null);
      setLocalTransportAvailable(null);
    }
  }, [
    isLoopbackHost,
    hostConn.origin,
    hostConn.hostId,
    localTransport,
    refreshLocalComputer,
  ]);

  const remoteSavedHosts = useMemo(
    () => savedHosts.filter((h) => !isLoopbackOrigin(h.url)),
    [savedHosts],
  );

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
  }, [
    remoteSavedHosts,
    hostConn.origin,
    hostConn.status,
    localDaemon,
    localTailscale,
    localTransportAvailable,
  ]);

  const handleRetry = useCallback(() => {
    setActionError(null);
    if (onRetry && hostConn.mode !== "bundled") {
      onRetry();
      return;
    }
    void refreshShellTransport();
    if (hostConn.origin) {
      void connectToBoundHost({
        mode: hostConn.mode,
        hostId: hostConn.hostId,
        verifiedHostId: hostConn.expectedHostId ?? hostConn.durableHostId ?? null,
        name: hostConn.name,
        origin: hostConn.origin,
        canonicalUrl: hostConn.canonicalUrl ?? undefined,
      });
    } else {
      onRetry?.();
    }
  }, [
    hostConn.canonicalUrl,
    hostConn.durableHostId,
    hostConn.expectedHostId,
    hostConn.hostId,
    hostConn.mode,
    hostConn.name,
    hostConn.origin,
    onRetry,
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

  const hostLabel = hostConn.name || hostConn.origin || "Host";
  let title = `Can't reach ${hostLabel}`;
  let detail = hostConn.error || "No response from host.";
  let hint: string | null = null;
  let badgeLabel = hostConn.status.replace(/_/g, " ");

  if (hostConn.status === "auth_required") {
    title = `Authentication Required · ${hostLabel}`;
    detail =
      hostConn.error || "Enter the host's bearer token (GRID_API_TOKEN) to connect.";
    hint =
      "Tokens stay in memory for this session only and are never written to hosts.yaml or localStorage.";
    badgeLabel = "Auth required";
  } else if (hostConn.status === "id_conflict") {
    title = `Host Identity Changed · ${hostLabel}`;
    detail =
      hostConn.error ||
      `Expected host ID ${hostConn.expectedHostId ?? "unknown"}, but this address reported ${hostConn.reportedHostId ?? "a different host"}.`;
    hint =
      "Connection stopped so work is never sent to the wrong Workspace. Confirm replacing the saved host identity only if you rebuilt or replaced this machine.";
    badgeLabel = "Identity conflict";
  } else if (hostConn.status === "cert_error") {
    title = "TLS Certificate Error";
    detail = hostConn.error || "TLS certificate verification failed.";
    hint =
      "Connection refused fail-closed. Untrusted, expired, or self-signed certificates cannot be bypassed.";
    badgeLabel = "Certificate error";
  } else if (hostConn.status === "version_incompatible") {
    title = "Incompatible Server Version";
    detail = hostConn.error || "Client and server API versions do not overlap.";
    hint =
      "Upgrade or roll back either the Grid desktop app or the target gridd/grid daemon so API versions match.";
    badgeLabel = "Version mismatch";
  } else if (hostConn.status === "offline") {
    title = `${hostLabel} · Offline`;
    detail =
      hostConn.error ||
      "Host is currently unavailable. Actions stay scoped to this host.";
    badgeLabel = "Offline";
  } else if (hostConn.status === "connecting") {
    title = `Connecting to ${hostLabel}`;
    detail = hostConn.origin ? `Probing ${hostConn.origin}…` : "Connecting…";
    badgeLabel = "Connecting";
  } else {
    badgeLabel = "Disconnected";
  }

  const localAuthUrl = localTailscale ? safeHttpUrl(localTailscale.authUrl) : null;
  const localDocsUrl = localTailscale ? safeHttpUrl(localTailscale.docsUrl) : null;

  return (
    <div
      data-testid="host-recovery-tab"
      data-status={hostConn.status}
      className="flex-1 h-full min-h-0 overflow-y-auto bg-bg-primary p-4 sm:p-6 font-mono text-xs text-text-primary"
    >
      <div className="mx-auto max-w-xl space-y-4">
        <div className="rounded border border-border bg-bg-card p-5 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-[10px] uppercase tracking-wider text-text-muted">
              Host Recovery
            </span>
            <span
              data-testid="host-recovery-status-badge"
              className="rounded border border-border bg-bg-primary px-2 py-0.5 text-[10px] uppercase tracking-wider text-text-secondary"
            >
              {badgeLabel}
            </span>
          </div>

          <h1
            data-testid="host-recovery-title"
            data-recovery-kind={hostConn.status}
            className="text-sm font-semibold text-text-primary"
          >
            {title}
          </h1>

          {hostConn.origin && (
            <div className="break-all text-xs text-text-secondary">
              {hostConn.origin}
            </div>
          )}

          <p
            data-testid="host-recovery-detail"
            className="text-xs text-text-secondary leading-relaxed"
          >
            {detail}
          </p>

          {hostConn.errorCode && (
            <div
              data-testid="host-recovery-code"
              className="text-[11px] text-text-muted"
            >
              Code: <code>{hostConn.errorCode}</code>
            </div>
          )}

          {unresolvedTabId && (
            <div
              data-testid="host-recovery-unresolved-tab"
              className="text-[11px] text-text-muted"
            >
              Cannot resolve <code>{unresolvedTabId}</code> while host is offline.
            </div>
          )}

          {hint && <p className="text-xs text-text-muted leading-relaxed">{hint}</p>}

          {yamlError && (
            <div
              role="alert"
              data-testid="host-recovery-yaml-error"
              className="rounded border border-status-error/50 bg-bg-primary p-2.5 text-xs text-status-error"
            >
              Shared hosts.yaml could not be loaded (file left untouched): {yamlError}
            </div>
          )}

          {localTransport &&
            localTransport.phase !== "ready" &&
            localTransport.affectedHostCount > 0 && (
              <div
                role="alert"
                data-testid="host-recovery-local-transport-notice"
                data-transport-phase={localTransport.phase}
                className="rounded border border-amber-500/40 bg-amber-500/10 p-2.5 text-xs text-amber-200"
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
              className="rounded border border-signal-yellow/60 bg-bg-primary p-3 text-xs space-y-1.5"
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
                  <Control
                    disabled={localBusy}
                    onClick={() => void handleLocalAction("start")}
                    variant="chip"
                  >
                    {localOutage.actionLabel}
                  </Control>
                ) : localOutage.action === "restart_gridd" ? (
                  <Control
                    disabled={localBusy}
                    onClick={() => void handleLocalAction("restart")}
                    variant="chip"
                  >
                    {localOutage.actionLabel}
                  </Control>
                ) : localOutage.action === "enable_tailscale" ? (
                  <Control
                    disabled={localBusy}
                    onClick={() => void handleEnableLocalTailscale()}
                    variant="chip"
                  >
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
              data-testid="host-recovery-auth-form"
              onSubmit={(e) => void handleAuthSubmit(e)}
              className="space-y-2 rounded border border-border/80 bg-bg-primary p-3"
            >
              <label
                htmlFor="host-recovery-auth-token-input"
                className="block text-[11px] font-medium text-text-secondary"
              >
                Bearer Token
              </label>
              <input
                id="host-recovery-auth-token-input"
                data-testid="host-recovery-auth-token-input"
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
                <div
                  role="alert"
                  data-testid="host-recovery-auth-error"
                  className="text-xs text-status-error"
                >
                  {authError}
                </div>
              )}
              <div className="flex flex-wrap gap-2">
                <Control
                  type="submit"
                  data-testid="host-recovery-auth-submit"
                  disabled={authSubmitting || !authToken.trim()}
                  variant="chip"
                >
                  {authSubmitting ? "Verifying…" : "Sign In"}
                </Control>
              </div>
            </form>
          )}

          {hostConn.status !== "connecting" && (
            <div className="flex flex-wrap gap-2 pt-1">
              {hostConn.status === "id_conflict" ? (
                <Control
                  data-testid="host-recovery-replace-identity"
                  disabled={actionBusy}
                  onClick={() => void handleReplaceIdentity()}
                  variant="chip"
                >
                  {actionBusy ? "Replacing…" : "Replace Host Identity"}
                </Control>
              ) : (
                <Control
                  data-testid="host-recovery-retry"
                  onClick={handleRetry}
                  variant="chip"
                >
                  Retry
                </Control>
              )}

              {canEditUrl && (
                <Control
                  data-testid="host-recovery-edit-toggle"
                  onClick={openEditForm}
                  variant="chip"
                >
                  Edit URL
                </Control>
              )}

              {canRemove && !confirmingRemove && (
                <Control
                  data-testid="host-recovery-remove-toggle"
                  onClick={() => setConfirmingRemove(true)}
                  variant="chip"
                >
                  Remove Host
                </Control>
              )}

              {onManageHosts && (
                <Control
                  data-testid="host-recovery-manage-hosts"
                  onClick={onManageHosts}
                  variant="chip"
                >
                  Manage hosts
                </Control>
              )}
            </div>
          )}

          {actionError && (
            <div role="alert" className="text-xs text-status-error">
              {actionError}
            </div>
          )}

          {editingHost && hostConn.hostId && (
            <form
              data-testid="host-recovery-edit-form"
              onSubmit={(e) => void handleSaveEdit(e)}
              className="space-y-2 rounded border border-border/80 bg-bg-primary p-3 text-xs"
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
                <Control
                  type="button"
                  onClick={() => setEditingHost(false)}
                  variant="chip"
                >
                  Cancel
                </Control>
              </div>
            </form>
          )}

          {confirmingRemove && hostConn.hostId && (
            <div
              data-testid="host-recovery-remove-confirm-box"
              className="rounded border border-status-error/50 bg-bg-primary p-3 text-xs"
            >
              <p className="text-text-secondary">
                Remove{" "}
                <strong className="text-text-primary">
                  {hostConn.name || hostConn.origin}
                </strong>{" "}
                from saved hosts?
              </p>
              <div className="mt-2 flex gap-2">
                <Control
                  data-testid="host-recovery-remove-confirm"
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

          {/* Local supervised gridd controls when recovering a local loopback host */}
          {isLoopbackHost && localDaemon && localDaemon.installed && (
            <div
              data-testid="host-recovery-local-server-controls"
              data-lifecycle-phase={localLifecycle?.phase ?? localDaemon.state}
              className="rounded border border-border/70 bg-bg-primary p-3 space-y-1.5"
            >
              <div className="text-text-secondary">
                Local server (
                {localDaemon.mode === "supervised" ? "Supervised gridd" : "Local daemon"}):{" "}
                <strong className="text-text-primary">
                  {localLifecycle?.phase === "starting" ? "starting" : localDaemon.state}
                </strong>
                {localDaemon.version ? ` · v${localDaemon.version}` : ""}
                {localDaemon.classification ? ` · ${localDaemon.classification}` : ""}
              </div>
              {localLifecycle?.phase === "starting" && (
                <p
                  data-testid="host-recovery-local-starting-hint"
                  className="text-[11px] text-text-muted"
                >
                  {localLifecycle.autoStart
                    ? "Starting local Grid server automatically…"
                    : "Starting local Grid server…"}
                </p>
              )}
              {localDaemon.summary && !localError?.includes(localDaemon.summary) && (
                <p className="break-words text-[11px] text-text-muted">
                  {localDaemon.summary}
                </p>
              )}
              {localDaemon.recoveryHint &&
                !localError?.includes(localDaemon.recoveryHint) && (
                  <p className="break-words text-[11px] text-text-muted">
                    {localDaemon.recoveryHint}
                  </p>
                )}
              {localError && (
                <div
                  role="alert"
                  className="whitespace-pre-line break-words text-xs text-status-error"
                >
                  {localError}
                </div>
              )}
              <div className="flex flex-wrap gap-2 pt-0.5">
                {localDaemon.state === "stopped" && (
                  <Control
                    data-testid="host-recovery-local-start"
                    disabled={localBusy || localLifecycle?.phase === "starting"}
                    onClick={() => void handleLocalAction("start")}
                    variant="chip"
                  >
                    {localBusy || localLifecycle?.phase === "starting"
                      ? "Starting…"
                      : "Start Local Server"}
                  </Control>
                )}
                {(localDaemon.state === "wedged" || localDaemon.state === "running") && (
                  <Control
                    data-testid="host-recovery-local-restart"
                    disabled={localBusy}
                    onClick={() => void handleLocalAction("restart")}
                    variant="chip"
                  >
                    {localBusy ? "Restarting…" : "Restart Local Server"}
                  </Control>
                )}
                {localDaemon.state === "running" && (
                  <Control
                    data-testid="host-recovery-local-stop"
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

          {isLoopbackHost && localDaemon && !localDaemon.installed && (
            <div
              data-testid="host-recovery-local-not-installed"
              className="rounded border border-border/70 bg-bg-primary p-3 space-y-1.5 text-[11px] text-text-muted"
            >
              <p className="text-text-primary font-medium">
                Local Grid server is not installed on this computer
              </p>
              <div className="flex flex-wrap items-center gap-2">
                <code className="border border-border bg-bg-surface px-2 py-0.5 text-text-primary">
                  {LOCAL_GRIDD_INSTALL_COMMAND}
                </code>
                <CopyValueButton
                  value={LOCAL_GRIDD_INSTALL_COMMAND}
                  label="Copy install command"
                />
              </div>
            </div>
          )}

          {localTailscale && (
            <div data-testid="host-recovery-local-tailscale" className="space-y-2 pt-1">
              {localTailscale.state === "off" ? (
                <div className="rounded border border-border/70 bg-bg-primary p-2.5 space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-text-secondary">
                      Grid Tailscale is off on this computer.
                    </span>
                    {canQueryShellLocalTailnet() && (
                      <Control
                        data-testid="host-recovery-enable-tailscale"
                        disabled={localBusy}
                        onClick={() => void handleEnableLocalTailscale()}
                        variant="chip"
                      >
                        {localBusy ? "Enabling…" : "Enable Tailscale"}
                      </Control>
                    )}
                  </div>
                  <TailscaleCapabilitiesStrip
                    localDaemon={localDaemon}
                    status={localTailscale}
                  />
                </div>
              ) : (
                <>
                  <TailscaleProgressStrip
                    status={localTailscale}
                    localDaemon={localDaemon}
                    showCapabilities={true}
                  />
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
                        <Control
                          disabled={localBusy}
                          onClick={() => void handleRetryLocalTailscale()}
                          variant="chip"
                        >
                          Retry
                        </Control>
                      )}
                    </div>
                  )}
                </>
              )}
            </div>
          )}
        </div>

        <div className="rounded border border-dashed border-border/80 bg-bg-card/50 px-3 py-2 text-[11px] text-text-secondary">
          Other hosts in the sidebar stay live and clickable while this host is unavailable.
        </div>
      </div>
    </div>
  );
}
