import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Control } from "@/components/control";
import {
  connectToBoundHost,
  type HostConnection,
} from "@/lib/host-connection";
import {
  addShellHostDirect,
  canAddShellHostDirect,
  listShellHosts,
  switchShellHostEntry,
  type ShellServer,
} from "@/lib/shell";

export function BundledHostStatus({ hostConn }: { hostConn: HostConnection }) {
  const [savedHosts, setSavedHosts] = useState<ShellServer[]>([]);
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);

  const loadHosts = useCallback(() => {
    void listShellHosts().then((entries) => {
      if (entries) setSavedHosts(entries);
    });
  }, []);

  useEffect(() => {
    loadHosts();
  }, [loadHosts, hostConn.status, hostConn.hostId]);

  const handleRetry = useCallback(() => {
    void connectToBoundHost({
      mode: "bundled",
      hostId: hostConn.hostId,
      name: hostConn.name,
      origin: hostConn.origin || null,
      canonicalUrl: hostConn.canonicalUrl ?? undefined,
    });
  }, [hostConn.canonicalUrl, hostConn.hostId, hostConn.name, hostConn.origin]);

  const handleAddHost = useCallback(
    async (e: FormEvent) => {
      e.preventDefault();
      if (!url.trim() || submitting) return;
      setSubmitting(true);
      setFormError(null);
      try {
        const res = await addShellHostDirect(name.trim(), url.trim());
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

  let title = "Connecting to Host";
  let detail = hostConn.origin ? `Probing ${hostConn.origin}…` : "Connecting…";
  let hint: string | null = null;
  let titleTestId = "bundled-host-status-title";

  if (hostConn.status === "offline") {
    title = "Offline — No Grid Host Connected";
    detail =
      "Running the local React UI bundle offline. Add a Grid host or connect to a saved host.";
    titleTestId = "bundled-offline-title";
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
      className="flex h-full w-full items-center justify-center bg-bg-primary p-6 text-text-primary"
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

        {hostConn.status !== "offline" && hostConn.status !== "connecting" && (
          <div className="mt-4 flex flex-wrap gap-2">
            <Control
              data-testid="bundled-host-retry"
              onClick={handleRetry}
              variant="chip"
            >
              Retry
            </Control>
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
                    <div className="truncate font-medium text-text-primary">{h.name}</div>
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

        {canAddShellHostDirect() && (
          <form
            data-testid="bundled-offline-add-host-form"
            onSubmit={handleAddHost}
            className="mt-5 border-t border-border pt-4"
          >
            <div className="mb-2 text-[11px] font-medium text-text-secondary">
              Add Grid Host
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
                type="url"
                required
                value={url}
                onChange={(e) => setUrl(e.target.value)}
                placeholder="http://127.0.0.1:6133"
                aria-label="Host URL"
                className="border border-border bg-bg-primary px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
              />
              {formError && (
                <div role="alert" className="text-xs text-status-error">
                  {formError}
                </div>
              )}
              <div>
                <Control
                  type="submit"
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
    </div>
  );
}
