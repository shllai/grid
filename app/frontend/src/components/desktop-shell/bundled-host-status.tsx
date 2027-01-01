import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Control } from "@/components/control";
import {
  connectToBoundHost,
  submitHostAuthToken,
  type HostConnection,
} from "@/lib/host-connection";
import {
  addShellHostDirect,
  addShellHostEntry,
  addShellSshHost,
  canAddShellHostDirect,
  canConfirmedRemoveShellHost,
  canControlShellLocalDaemon,
  canRemoveShellHost,
  canSetShellHostEntryUrl,
  canSetShellHostUrl,
  canSshTunnelShellHosts,
  canUseShellHosts,
  confirmedRemoveShellHost,
  getShellLocalDaemonStatus,
  listShellHosts,
  reconnectShellSshTunnel,
  removeShellHost,
  removeShellHostEntry,
  restartShellLocalDaemon,
  setShellHostEntryUrl,
  setShellHostUrl,
  startShellLocalDaemon,
  stopShellLocalDaemon,
  switchShellHostEntry,
  testShellSshTunnel,
  updateShellSshHost,
  type ShellLocalDaemonStatus,
  type ShellServer,
} from "@/lib/shell";

const SSH_PREREQ_TEXT =
  "Requires OpenSSH client (ssh), key-based / ssh-agent / ~/.ssh/config auth, and a trusted known_hosts entry.";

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
  const [addMode, setAddMode] = useState<"direct" | "ssh">("direct");
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [sshTarget, setSshTarget] = useState("");
  const [sshRemotePort, setSshRemotePort] = useState("6133");
  const [sshPort, setSshPort] = useState("");
  const [sshTestNote, setSshTestNote] = useState<string | null>(null);
  const [testingSsh, setTestingSsh] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  // Auth recovery (401)
  const [authToken, setAuthToken] = useState("");
  const [authSubmitting, setAuthSubmitting] = useState(false);
  const [authError, setAuthError] = useState<string | null>(null);

  // Disconnected host actions (retry/reconnect, edit, remove)
  const [actionBusy, setActionBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [editingHost, setEditingHost] = useState(false);
  const [editUrl, setEditUrl] = useState("");
  const [editSshTarget, setEditSshTarget] = useState("");
  const [editSshRemotePort, setEditSshRemotePort] = useState("6133");
  const [editSshPort, setEditSshPort] = useState("");
  const [confirmingRemove, setConfirmingRemove] = useState(false);

  // Optional local server controls (when installed locally)
  const [localDaemon, setLocalDaemon] = useState<ShellLocalDaemonStatus | null>(null);
  const [localBusy, setLocalBusy] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);

  const sshAvailable = canSshTunnelShellHosts();
  const canAddDirect = canAddShellHostDirect() || canUseShellHosts();

  const loadHosts = useCallback(() => {
    void listShellHosts().then((entries) => {
      if (entries) setSavedHosts(entries);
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
    const showLocalCheck =
      hostConn.status === "offline" ||
      (!hostConn.sshTunnel && isLoopbackHttpOrigin(hostConn.origin));
    if (showLocalCheck) {
      refreshLocalDaemon();
    } else {
      setLocalDaemon(null);
    }
  }, [hostConn.status, hostConn.sshTunnel, hostConn.origin, refreshLocalDaemon]);

  const handleRetry = useCallback(() => {
    setActionError(null);
    void connectToBoundHost({
      mode: "bundled",
      hostId: hostConn.hostId,
      name: hostConn.name,
      origin: hostConn.origin || null,
      canonicalUrl: hostConn.canonicalUrl ?? undefined,
      sshTunnel: hostConn.sshTunnel,
      tunnelStatus: hostConn.tunnelStatus,
    });
  }, [
    hostConn.canonicalUrl,
    hostConn.hostId,
    hostConn.name,
    hostConn.origin,
    hostConn.sshTunnel,
    hostConn.tunnelStatus,
  ]);

  const handleReconnectTunnel = useCallback(async () => {
    if (!hostConn.hostId || actionBusy) return;
    setActionBusy(true);
    setActionError(null);
    try {
      const res = await reconnectShellSshTunnel(hostConn.hostId);
      if (!res.ok) {
        setActionError(res.error);
      }
    } finally {
      setActionBusy(false);
    }
  }, [actionBusy, hostConn.hostId]);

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
    if (hostConn.sshTunnel) {
      setEditSshTarget(hostConn.sshTunnel.target);
      setEditSshRemotePort(String(hostConn.sshTunnel.remotePort));
      setEditSshPort(hostConn.sshTunnel.sshPort ? String(hostConn.sshTunnel.sshPort) : "");
    } else {
      setEditUrl(hostConn.origin || "");
    }
    setEditingHost(true);
  }, [hostConn.origin, hostConn.sshTunnel]);

  const handleSaveEdit = useCallback(
    async (e: FormEvent) => {
      e.preventDefault();
      if (!hostConn.hostId || actionBusy) return;
      setActionBusy(true);
      setActionError(null);
      try {
        if (hostConn.sshTunnel) {
          const remotePort = Number(editSshRemotePort.trim());
          if (!Number.isInteger(remotePort) || remotePort < 1 || remotePort > 65535) {
            setActionError("Remote port must be between 1 and 65535");
            return;
          }
          const sshPortNum = editSshPort.trim() ? Number(editSshPort.trim()) : undefined;
          if (
            sshPortNum !== undefined &&
            (!Number.isInteger(sshPortNum) || sshPortNum < 1 || sshPortNum > 65535)
          ) {
            setActionError("SSH port must be between 1 and 65535");
            return;
          }
          const res = await updateShellSshHost(hostConn.hostId, {
            target: editSshTarget.trim(),
            remotePort,
            ...(sshPortNum !== undefined ? { sshPort: sshPortNum } : {}),
          });
          if (!res.ok) {
            setActionError(res.error);
            return;
          }
          setEditingHost(false);
          return;
        }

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
      editSshPort,
      editSshRemotePort,
      editSshTarget,
      editUrl,
      hostConn.hostId,
      hostConn.name,
      hostConn.sshTunnel,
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
      if (submitting) return;
      setSubmitting(true);
      setFormError(null);
      setSshTestNote(null);
      try {
        if (addMode === "ssh") {
          const remotePort = Number(sshRemotePort.trim() || "6133");
          if (!Number.isInteger(remotePort) || remotePort < 1 || remotePort > 65535) {
            setFormError("Remote port must be between 1 and 65535");
            return;
          }
          const sshPortNum = sshPort.trim() ? Number(sshPort.trim()) : undefined;
          if (
            sshPortNum !== undefined &&
            (!Number.isInteger(sshPortNum) || sshPortNum < 1 || sshPortNum > 65535)
          ) {
            setFormError("SSH port must be between 1 and 65535");
            return;
          }
          const res = await addShellSshHost({
            ...(name.trim() ? { name: name.trim() } : {}),
            sshTunnel: {
              target: sshTarget.trim(),
              remotePort,
              ...(sshPortNum !== undefined ? { sshPort: sshPortNum } : {}),
            },
            switchToHost: true,
          });
          if (!res.ok) {
            setFormError(res.error);
            return;
          }
          setName("");
          setSshTarget("");
          setSshRemotePort("6133");
          setSshPort("");
          loadHosts();
          return;
        }

        if (!url.trim()) return;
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
    [addMode, loadHosts, name, sshPort, sshRemotePort, sshTarget, submitting, url],
  );

  const handleTestSsh = useCallback(async () => {
    if (testingSsh || !sshTarget.trim()) return;
    setTestingSsh(true);
    setFormError(null);
    setSshTestNote(null);
    try {
      const remotePort = Number(sshRemotePort.trim() || "6133");
      const sshPortNum = sshPort.trim() ? Number(sshPort.trim()) : undefined;
      const res = await testShellSshTunnel({
        target: sshTarget.trim(),
        remotePort: Number.isInteger(remotePort) ? remotePort : 6133,
        ...(sshPortNum !== undefined && Number.isInteger(sshPortNum) ? { sshPort: sshPortNum } : {}),
      });
      if (res.ok) {
        setSshTestNote(
          `Connected to ${res.instanceName || sshTarget.trim()}${res.latencyMs !== undefined ? ` (${res.latencyMs} ms)` : ""}`,
        );
      } else {
        setFormError(res.error || "SSH tunnel test failed");
      }
    } finally {
      setTestingSsh(false);
    }
  }, [sshPort, sshRemotePort, sshTarget, testingSsh]);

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
  let detail = hostConn.sshTunnel
    ? `Opening SSH tunnel to ${hostConn.sshTunnel.target}:${hostConn.sshTunnel.remotePort}…`
    : hostConn.origin
      ? `Probing ${hostConn.origin}…`
      : "Connecting…";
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
    if (hostConn.sshTunnel) {
      hint = hostConn.tunnelStatus?.sshPrerequisites || SSH_PREREQ_TEXT;
    }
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
        {hostConn.sshTunnel ? (
          <div className="mt-1 break-all text-xs text-text-secondary">
            ssh://{hostConn.sshTunnel.target} → 127.0.0.1:{hostConn.sshTunnel.remotePort}
          </div>
        ) : (
          hostConn.origin && (
            <div className="mt-1 break-all text-xs text-text-secondary">{hostConn.origin}</div>
          )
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
            {hostConn.sshTunnel ? (
              <Control
                data-testid="bundled-host-reconnect-tunnel"
                disabled={actionBusy}
                onClick={() => void handleReconnectTunnel()}
                variant="chip"
              >
                {actionBusy ? "Reconnecting…" : "Reconnect Tunnel"}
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
                {hostConn.sshTunnel ? "Edit SSH Tunnel" : "Edit URL"}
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
            {hostConn.sshTunnel ? (
              <>
                <input
                  type="text"
                  required
                  value={editSshTarget}
                  onChange={(e) => setEditSshTarget(e.target.value)}
                  aria-label="Edit SSH target"
                  placeholder="user@host"
                  className="w-full border border-border bg-bg-surface px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
                />
                <div className="flex gap-2">
                  <input
                    type="text"
                    required
                    value={editSshRemotePort}
                    onChange={(e) => setEditSshRemotePort(e.target.value)}
                    aria-label="Edit remote port"
                    placeholder="6133"
                    className="w-1/2 border border-border bg-bg-surface px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
                  />
                  <input
                    type="text"
                    value={editSshPort}
                    onChange={(e) => setEditSshPort(e.target.value)}
                    aria-label="Edit SSH port"
                    placeholder="SSH port (22)"
                    className="w-1/2 border border-border bg-bg-surface px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
                  />
                </div>
              </>
            ) : (
              <input
                type="url"
                required
                value={editUrl}
                onChange={(e) => setEditUrl(e.target.value)}
                aria-label="Edit host URL"
                placeholder="http://127.0.0.1:6133"
                className="w-full border border-border bg-bg-surface px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
              />
            )}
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

        {localDaemon && !localDaemon.installed && hostConn.status === "disconnected" && !hostConn.sshTunnel && isLoopbackHttpOrigin(hostConn.origin) && (
          <div
            data-testid="bundled-local-not-installed"
            className="mt-4 border-t border-border pt-3 text-[11px] text-text-muted"
          >
            Local Grid server is not installed on this machine (optional). Connect to a remote host directly or over SSH.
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
                      {h.sshTunnel && (
                        <span className="shrink-0 rounded border border-border px-1 text-[10px] text-text-muted">
                          SSH
                        </span>
                      )}
                    </div>
                    <div className="truncate text-[11px] text-text-muted">
                      {h.sshTunnel ? `ssh://${h.sshTunnel.target}:${h.sshTunnel.remotePort}` : h.url}
                    </div>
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

        {(canAddDirect || sshAvailable) && (
          <form
            data-testid="bundled-offline-add-host-form"
            onSubmit={(e) => void handleAddHost(e)}
            className="mt-5 border-t border-border pt-4"
          >
            <div className="mb-2 flex items-center justify-between gap-2">
              <span className="text-[11px] font-medium text-text-secondary">Add Grid Host</span>
              {sshAvailable && (
                <div className="flex gap-1" role="tablist" aria-label="Host connection mode">
                  <Control
                    type="button"
                    data-testid="bundled-add-mode-direct"
                    variant="toggle"
                    base="px-2 py-0.5 text-[11px] rounded border"
                    pressed={addMode === "direct"}
                    onClick={() => {
                      setAddMode("direct");
                      setFormError(null);
                      setSshTestNote(null);
                    }}
                  >
                    Direct URL
                  </Control>
                  <Control
                    type="button"
                    data-testid="bundled-add-mode-ssh"
                    variant="toggle"
                    base="px-2 py-0.5 text-[11px] rounded border"
                    pressed={addMode === "ssh"}
                    onClick={() => {
                      setAddMode("ssh");
                      setFormError(null);
                      setSshTestNote(null);
                    }}
                  >
                    SSH Tunnel
                  </Control>
                </div>
              )}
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

              {addMode === "direct" ? (
                <input
                  type="url"
                  required
                  value={url}
                  onChange={(e) => setUrl(e.target.value)}
                  placeholder="http://127.0.0.1:6133"
                  aria-label="Host URL"
                  className="border border-border bg-bg-primary px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
                />
              ) : (
                <div data-testid="bundled-add-ssh-fields" className="flex flex-col gap-2">
                  <input
                    type="text"
                    required
                    value={sshTarget}
                    onChange={(e) => setSshTarget(e.target.value)}
                    placeholder="ubuntu@my-vm or ~/.ssh/config alias"
                    aria-label="SSH target"
                    className="border border-border bg-bg-primary px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
                  />
                  <div className="flex gap-2">
                    <input
                      type="text"
                      required
                      value={sshRemotePort}
                      onChange={(e) => setSshRemotePort(e.target.value)}
                      placeholder="Remote port (6133)"
                      aria-label="Remote port"
                      className="w-1/2 border border-border bg-bg-primary px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
                    />
                    <input
                      type="text"
                      value={sshPort}
                      onChange={(e) => setSshPort(e.target.value)}
                      placeholder="SSH port (optional)"
                      aria-label="SSH port"
                      className="w-1/2 border border-border bg-bg-primary px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
                    />
                  </div>
                  <p data-testid="bundled-ssh-prerequisites" className="text-[11px] text-text-muted">
                    {SSH_PREREQ_TEXT}
                  </p>
                </div>
              )}

              {sshTestNote && (
                <div data-testid="bundled-ssh-test-ok" className="text-xs text-accent-green">
                  {sshTestNote}
                </div>
              )}

              {formError && (
                <div role="alert" className="text-xs text-status-error">
                  {formError}
                </div>
              )}

              <div className="flex flex-wrap gap-2">
                {addMode === "ssh" && (
                  <Control
                    type="button"
                    data-testid="bundled-test-ssh-btn"
                    disabled={testingSsh || !sshTarget.trim()}
                    onClick={() => void handleTestSsh()}
                    variant="chip"
                  >
                    {testingSsh ? "Testing…" : "Test SSH"}
                  </Control>
                )}
                <Control
                  type="submit"
                  data-testid={addMode === "ssh" ? "bundled-add-ssh-submit" : "bundled-add-direct-submit"}
                  disabled={submitting}
                  variant="chip"
                >
                  {submitting
                    ? "Connecting…"
                    : addMode === "ssh"
                      ? "Connect via SSH"
                      : "Connect Host"}
                </Control>
              </div>
            </div>
          </form>
        )}
      </div>
    </div>
  );
}
