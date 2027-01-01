import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { Control } from "@/components/control";
import { OpenLinkDialog } from "@/components/desktop-shell/open-link-dialog";
import {
  connectToBoundHost,
  submitHostAuthToken,
  useLocalTransportStatus,
  type HostConnection,
} from "@/lib/host-connection";
import {
  addShellHostDirect,
  addShellHostEntry,
  canAddShellHostDirect,
  canConfirmedRemoveShellHost,
  canControlShellLocalDaemon,
  canOpenShellDeepLink,
  canRemoveShellHost,
  canSetShellHostEntryUrl,
  canSetShellHostUrl,
  canUseShellHosts,
  confirmedRemoveShellHost,
  dismissShellRetiredSshHost,
  getShellLocalDaemonStatus,
  listShellHostsEnvelope,
  onShellDeepLinkPromptOpen,
  refreshShellTransport,
  removeShellHost,
  removeShellHostEntry,
  replaceShellHostIdentity,
  restartShellLocalDaemon,
  setShellHostEntryUrl,
  setShellHostUrl,
  startShellLocalDaemon,
  stopShellLocalDaemon,
  switchShellHostEntry,
  type RetiredSshHostNotice,
  type ShellLocalDaemonStatus,
  type ShellServer,
} from "@/lib/shell";

function isLoopbackHttpOrigin(origin: string): boolean {
  if (!origin) return false;
  try {
    const h = new URL(origin).hostname.toLowerCase();
    return h === "localhost" || h === "::1" || h === "[::1]" || /^127\.\d+\.\d+\.\d+$/.test(h);
  } catch {
    return false;
  }
}

export function BundledHostStatus({ hostConn }: { hostConn: HostConnection }) {
  const [savedHosts, setSavedHosts] = useState<ShellServer[]>([]);
  const [retiredSshHosts, setRetiredSshHosts] = useState<RetiredSshHostNotice[]>([]);
  const [yamlError, setYamlError] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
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

  // Optional local server controls (when installed locally)
  const [localDaemon, setLocalDaemon] = useState<ShellLocalDaemonStatus | null>(null);
  const [localBusy, setLocalBusy] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);
  const [openLinkOpen, setOpenLinkOpen] = useState(false);
  const localTransport = useLocalTransportStatus();
  const canOpenLink = canOpenShellDeepLink();

  const canAddDirect = canAddShellHostDirect() || canUseShellHosts();

  const loadHosts = useCallback(() => {
    void listShellHostsEnvelope().then((env) => {
      if (!env) return;
      setSavedHosts(env.hosts);
      setRetiredSshHosts(env.retiredSshHosts);
      setYamlError(env.yamlError ?? null);
    });
  }, []);

  const refreshLocalDaemon = useCallback(() => {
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
    const hostTransport = hostConn.hostId ? localTransport?.hosts[hostConn.hostId] : undefined;
    const isTailnetLocalIssue =
      hostTransport?.route === "tailnet" &&
      localTransport !== null &&
      localTransport.phase !== "ready";
    const showLocalCheck =
      hostConn.status === "offline" ||
      isLoopbackHttpOrigin(hostConn.origin) ||
      isTailnetLocalIssue;
    if (showLocalCheck) {
      refreshLocalDaemon();
    } else {
      setLocalDaemon(null);
    }
  }, [hostConn.status, hostConn.origin, hostConn.hostId, localTransport, refreshLocalDaemon]);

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
      setSubmitting(true);
      setFormError(null);
      try {
        const res = canUseShellHosts()
          ? await addShellHostEntry({
              url: url.trim(),
              ...(name.trim() ? { name: name.trim() } : {}),
              switchToHost: true,
            })
          : await addShellHostDirect(name.trim(), url.trim());
        if (!res.ok) {
          setFormError(res.error);
          return;
        }
        setName("");
        setUrl("");
        loadHosts();
      } finally {
        setSubmitting(false);
      }
    },
    [loadHosts, name, submitting, url],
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
        refreshLocalDaemon();
      } finally {
        setLocalBusy(false);
      }
    },
    [localBusy, refreshLocalDaemon],
  );

  let title = "Connecting to Host";
  let detail = hostConn.origin ? `Probing ${hostConn.origin}…` : "Connecting…";
  let hint: string | null = null;
  let titleTestId = "bundled-host-status-title";

  if (hostConn.status === "offline") {
    title = "Offline — No Grid Host Connected";
    detail =
      "Running the local React UI bundle offline. Add a Grid host or connect to a saved host.";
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

  return (
    <div
      data-testid="bundled-host-status"
      data-status={hostConn.status}
      className="flex h-full w-full items-center justify-center overflow-auto bg-bg-primary p-6 text-text-primary"
    >
      <div className="w-full max-w-lg border border-border bg-bg-surface p-5 shadow-sm">
        <div className="mb-1 text-[10px] uppercase tracking-wider text-text-muted">
          Bundled Desktop UI · {hostConn.status}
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
              placeholder="https://host.tail1234.ts.net"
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

        {retiredSshHosts.length > 0 && (
          <div
            data-testid="bundled-retired-ssh-notice"
            className="mt-5 border-t border-border pt-4 text-xs"
          >
            <div className="mb-1 text-[11px] font-medium text-text-secondary">
              SSH Host Connections Retired
            </div>
            <p className="mb-2 text-[11px] text-text-muted">
              Grid now connects to remote hosts over HTTPS instead of SSH tunnels. Add each host&apos;s HTTPS address (from{" "}
              <code>grid whoami</code> on that machine) below.
            </p>
            <div className="flex flex-col gap-1.5">
              {retiredSshHosts.map((notice) => (
                <div
                  key={notice.target}
                  data-testid={`retired-ssh-row-${notice.target}`}
                  className="flex flex-wrap items-center justify-between gap-2 border border-border/70 bg-bg-primary px-2.5 py-1.5"
                >
                  <div className="min-w-0">
                    <div className="truncate font-medium text-text-primary">{notice.name}</div>
                    <div className="truncate text-[11px] text-text-muted">
                      Former SSH target: {notice.target}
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

        {localDaemon && localDaemon.installed && (
          <div
            data-testid="bundled-local-server-controls"
            className="mt-5 border-t border-border pt-4 text-xs"
          >
            <div className="mb-1 text-[11px] font-medium text-text-secondary">
              Local Server {localDaemon.mode === "supervised" ? "(Supervised gridd)" : "(Local Daemon)"}
            </div>
            <div className="text-text-secondary">
              Status: <strong className="text-text-primary">{localDaemon.state}</strong>
              {localDaemon.version ? ` · v${localDaemon.version}` : ""}
              {localDaemon.classification ? ` · ${localDaemon.classification}` : ""}
            </div>
            {localDaemon.summary && !localError?.includes(localDaemon.summary) && (
              <p className="mt-1 break-words text-[11px] text-text-muted">{localDaemon.summary}</p>
            )}
            {localDaemon.recoveryHint && !localError?.includes(localDaemon.recoveryHint) && (
              <p className="mt-1 break-words text-[11px] text-text-muted">{localDaemon.recoveryHint}</p>
            )}
            {localError && (
              <div role="alert" className="mt-1 whitespace-pre-line break-words text-xs text-status-error">
                {localError}
              </div>
            )}
            <div className="mt-2 flex flex-wrap gap-2">
              {localDaemon.state === "stopped" && (
                <Control
                  data-testid="bundled-local-start"
                  disabled={localBusy}
                  onClick={() => void handleLocalAction("start")}
                  variant="chip"
                >
                  {localBusy ? "Starting…" : "Start Local Server"}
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

        {localDaemon && !localDaemon.installed && hostConn.status === "disconnected" && isLoopbackHttpOrigin(hostConn.origin) && (
          <div
            data-testid="bundled-local-not-installed"
            className="mt-4 border-t border-border pt-3 text-[11px] text-text-muted"
          >
            Local Grid server is not installed on this machine (optional). Add a remote host&apos;s HTTPS address below.
          </div>
        )}

        {savedHosts.length > 0 && (
          <div className="mt-5 border-t border-border pt-4">
            <div className="mb-2 text-[11px] font-medium text-text-secondary">Saved Hosts</div>
            <div className="flex flex-col gap-1.5">
              {savedHosts.map((h) => (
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
                    Connect
                  </Control>
                </div>
              ))}
            </div>
          </div>
        )}

        {canAddDirect && (
          <form
            data-testid="bundled-offline-add-host-form"
            onSubmit={(e) => void handleAddHost(e)}
            className="mt-5 border-t border-border pt-4"
          >
            <div className="mb-2 flex items-center justify-between gap-2">
              <span className="text-[11px] font-medium text-text-secondary">Add Grid Host</span>
            </div>

            <div className="flex flex-col gap-2">
              <input
                type="text"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Name (optional)"
                aria-label="Host name"
                className="border border-border bg-bg-primary px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
              />

              <input
                ref={urlInputRef}
                type="text"
                required
                value={url}
                onChange={(e) => setUrl(e.target.value)}
                placeholder="https://host.tail1234.ts.net"
                aria-label="Host URL"
                className="border border-border bg-bg-primary px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
              />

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
                  {submitting ? "Connecting…" : "Connect Host"}
                </Control>
              </div>
            </div>
          </form>
        )}
      </div>

      <OpenLinkDialog
        open={openLinkOpen}
        onClose={() => setOpenLinkOpen(false)}
      />
    </div>
  );
}
