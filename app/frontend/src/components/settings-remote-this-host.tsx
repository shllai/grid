import { useState } from "react";
import {
  postTailscaleLogout,
  postTailscaleRename,
  postTailscaleRetry,
  safeHttpUrl,
  type HostListEntry,
} from "@/api/client";
import { controlClass } from "@/components/control";
import { INPUT_COARSE, INPUT_FOCUS } from "@/components/controls";
import { SETTINGS_TOGGLE_BASE, settingsButtonClass } from "@/components/settings-controls";
import { BoolToggle, CopyValueButton } from "@/components/settings-all-panel";
import { HostColorControl } from "@/components/settings-host-color";
import type { SettingsRegistry } from "@/components/settings-registry-seam";
import { ScopeRow } from "@/components/settings-scope-mark";
import {
  PreferenceRow,
  SettingsTopic,
  TextSetting,
  TextSettingError,
  textSettingInputClass,
  useTextSettingDraft,
} from "@/components/text-setting-core";
import {
  defaultTailnetNodeName,
  deriveLocalCapabilities,
  LOCAL_GRIDD_INSTALL_COMMAND,
  type LocalDaemonFacts,
} from "@/lib/host-workflows";
import { SETTINGS_PLACES } from "@/lib/settings-address";
import {
  expectShellTailscaleRename,
  isShell,
  type ShellLocalDaemonStatus,
  type ShellServer,
} from "@/lib/shell";
import { hostReach } from "@/lib/shell-strip";
import type { TailscaleSignal } from "@/lib/tailscale-signal";

const ADMIN_MACHINES_URL = "https://login.tailscale.com/admin/machines";
const chipClass = settingsButtonClass;

export type RemoteRegistrySlice = Pick<SettingsRegistry, "entries" | "settingValue" | "commitSetting"> & {
  syncEntryValue?: (key: string, value: unknown) => void;
};

export interface SettingsRemoteThisHostProps {
  /** `"this-computer"` renders the local machine section (always first, even in
   *  remote view). `"viewing-remote"` renders the owning remote host's own
   *  settings (name, color, its Tailscale, peers) below Other hosts. */
  mode?: "this-computer" | "viewing-remote";
  hostName: string;
  rawHostname?: string;
  /** Non-empty when in `"this-computer"` mode while viewing a different remote host. */
  viewingRemoteName?: string;
  onSwitchToLocal?: () => void;
  /** Optional local gridd status (shell mode). */
  localDaemon?: ShellLocalDaemonStatus | null;
  localDaemonBusy?: boolean;
  localDaemonError?: string;
  onStartLocalDaemon?: () => Promise<void>;
  onRestartLocalDaemon?: () => Promise<void>;
  /** Desktop `localDaemon.autoStart` preference (shell mode, when supported). */
  localDaemonAutoStart?: boolean | null;
  onToggleLocalDaemonAutoStart?: (enabled: boolean) => Promise<void>;
  /** Whether a host is currently connected (defaults to `true`). */
  hostOnline?: boolean;
  /** Override toggle/retry callbacks when managing local computer from a remote view. */
  onToggleTailscale?: (enabled: boolean) => Promise<void>;
  onRetryTailscale?: () => Promise<TailscaleSignal | null>;
  status: TailscaleSignal;
  registry: RemoteRegistrySlice;
  onStatusUpdate: (next: TailscaleSignal) => void;
  onRequestRenameSelf?: () => void;
  showPeers: boolean;
  remotePeers: HostListEntry[];
  peersLoading: boolean;
  peersError: string;
  shareCandidates: ShellServer[];
  onRemovePeer: (name: string) => Promise<void>;
  onSharePeer: (server: ShellServer) => Promise<void>;
}

type StepPhase = "done" | "active" | "pending" | "error";

function computeStepPhases(status: TailscaleSignal): [StepPhase, StepPhase, StepPhase] {
  switch (status.state) {
    case "off":
      return ["pending", "pending", "pending"];
    case "starting":
    case "needs_login":
      return ["active", "pending", "pending"];
    case "needs_approval":
    case "tailnet_lock":
      return ["done", "active", "pending"];
    case "waiting_cert":
      return ["done", "done", "active"];
    case "ready":
      return ["done", "done", "done"];
    case "error":
      if (status.fqdn || status.tailnet) return ["done", "done", "error"];
      if (status.account) return ["done", "error", "pending"];
      return ["error", "pending", "pending"];
  }
}

const STEP_LABELS = ["1. Signed in", "2. Joined tailnet", "3. HTTPS cert ready"] as const;

function stepDotClass(phase: StepPhase): string {
  switch (phase) {
    case "done":
      return "bg-accent-green";
    case "active":
      return "bg-signal-yellow";
    case "error":
      return "bg-signal-red";
    case "pending":
      return "bg-text-secondary/40";
  }
}

export function TailscaleCapabilitiesStrip({
  localDaemon,
  status,
}: {
  localDaemon?: LocalDaemonFacts | null;
  status: TailscaleSignal | null;
}) {
  const caps = deriveLocalCapabilities(localDaemon ?? null, status);
  return (
    <div
      data-testid="tailscale-capabilities"
      className="grid gap-1.5 sm:grid-cols-2 rounded border border-border/80 bg-bg-primary px-2.5 py-2 text-[11px]"
    >
      <div data-testid="capability-reach-hosts" className="space-y-0.5">
        <div className="flex items-center gap-1.5 font-medium text-text-primary">
          <span
            aria-hidden="true"
            className={`inline-block h-2 w-2 shrink-0 rounded-full ${
              caps.canReachHosts ? "bg-accent-green" : "bg-text-secondary/40"
            }`}
          />
          <span>Can reach other hosts</span>
          <span
            className={`ml-auto text-[10px] ${
              caps.canReachHosts ? "text-accent-green" : "text-text-secondary"
            }`}
          >
            {caps.reachLabel}
          </span>
        </div>
        <p className="text-[10px] text-text-secondary">{caps.reachDetail}</p>
      </div>
      <div data-testid="capability-receive-links" className="space-y-0.5">
        <div className="flex items-center gap-1.5 font-medium text-text-primary">
          <span
            aria-hidden="true"
            className={`inline-block h-2 w-2 shrink-0 rounded-full ${
              caps.canReceiveLinks
                ? "bg-accent-green"
                : caps.canReachHosts
                  ? "bg-signal-yellow"
                  : "bg-text-secondary/40"
            }`}
          />
          <span>This computer can receive links</span>
          <span
            className={`ml-auto text-[10px] ${
              caps.canReceiveLinks
                ? "text-accent-green"
                : caps.canReachHosts
                  ? "text-signal-yellow"
                  : "text-text-secondary"
            }`}
          >
            {caps.receiveLabel}
          </span>
        </div>
        <p className="text-[10px] text-text-secondary">{caps.receiveDetail}</p>
      </div>
    </div>
  );
}

export function TailscaleProgressStrip({
  status,
  localDaemon,
  showCapabilities = true,
}: {
  status: TailscaleSignal;
  localDaemon?: LocalDaemonFacts | null;
  showCapabilities?: boolean;
}) {
  const phases = computeStepPhases(status);
  return (
    <div
      data-testid="tailscale-progress-strip"
      data-state={status.state}
      className="my-2 rounded border border-border bg-bg-card px-3 py-2 space-y-2"
    >
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        {STEP_LABELS.map((label, idx) => (
          <span key={label} className="inline-flex items-center gap-1.5 text-xs text-text-primary">
            <span aria-hidden="true" className={`inline-block h-2 w-2 rounded-full ${stepDotClass(phases[idx])}`} />
            <span>{label}</span>
          </span>
        ))}
      </div>
      {status.state === "waiting_cert" && (
        <p data-testid="tailscale-waiting-cert-note" className="text-[10px] text-text-secondary">
          Provisioning HTTPS certificate… Outbound connections to other hosts work now; receiving links waits until the
          certificate is ready.
        </p>
      )}
      {status.state === "ready" && (status.account || status.tailnet) && (
        <p className="text-[10px] text-text-secondary break-words">
          {[status.account, status.tailnet].filter(Boolean).join(" · ")}
        </p>
      )}
      {status.canonicalUrl !== "" && (
        <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
          <code data-testid="remote-canonical-url" className="min-w-0 break-all text-xs text-text-primary">
            {status.canonicalUrl}
          </code>
          <CopyValueButton value={status.canonicalUrl} label="Copy address" text="Copy address" />
        </div>
      )}
      {status.hostnameSuffixed && status.assignedHostname && (
        <p data-testid="tailscale-strip-suffixed" className="text-[10px] text-signal-yellow">
          Node name collided: assigned <code className="text-text-primary">{status.assignedHostname}</code> (change
          under Advanced Tailscale → Tailnet node name).
        </p>
      )}
      {showCapabilities && <TailscaleCapabilitiesStrip localDaemon={localDaemon} status={status} />}
    </div>
  );
}

export function TailscaleStateActionCard({
  status,
  onStatusUpdate,
  onRetryOverride,
}: {
  status: TailscaleSignal;
  onStatusUpdate: (next: TailscaleSignal) => void;
  onRetryOverride?: () => Promise<TailscaleSignal | null>;
}) {
  const [retrying, setRetrying] = useState(false);
  const [retryError, setRetryError] = useState("");
  const authUrl = safeHttpUrl(status.authUrl);
  const docsUrl = safeHttpUrl(status.docsUrl);

  if (status.state === "needs_login") {
    return (
      <ScopeRow scope="host" className="py-1">
        <div data-testid="tailscale-login-card" className="my-2 rounded border border-border bg-bg-card p-3 space-y-2">
          <p className="text-xs text-text-primary">Sign in to connect this computer to your tailnet.</p>
          <p className="text-[10px] text-text-secondary">
            Signing in alone does not make an HTTPS endpoint ready — device approval (if enabled on your tailnet) and
            HTTPS certificate issuance follow automatically.
          </p>
          {authUrl && (
            <div className="flex flex-wrap items-center gap-2">
              <a href={authUrl} target="_blank" rel="noopener noreferrer" className={chipClass}>
                Sign in to Tailscale ↗
              </a>
              <CopyValueButton value={authUrl} label="Copy sign-in URL" />
            </div>
          )}
        </div>
      </ScopeRow>
    );
  }

  if (status.state === "needs_approval") {
    return (
      <ScopeRow scope="host" className="py-1">
        <div data-testid="tailscale-approval-card" className="my-2 rounded border border-border bg-bg-card p-3 space-y-2">
          <p className="text-xs text-text-primary">This tailnet requires admin device approval before joining.</p>
          <p className="text-[10px] text-text-secondary">
            Approve this device in Tailscale admin. Certificate issuance starts automatically once approved.
          </p>
          <a href={docsUrl ?? ADMIN_MACHINES_URL} target="_blank" rel="noopener noreferrer" className={chipClass}>
            Open admin machines ↗
          </a>
        </div>
      </ScopeRow>
    );
  }

  if (status.state === "tailnet_lock") {
    return (
      <ScopeRow scope="host" className="py-1">
        <div data-testid="tailscale-lock-card" className="my-2 rounded border border-border bg-bg-card p-3 space-y-2">
          <p className="text-xs text-text-primary">Tailnet Lock requires signing this node from a trusted device.</p>
          {status.lockCommand && (
            <div className="flex flex-wrap items-start gap-2">
              <code data-testid="tailscale-lock-command" className="min-w-0 break-all text-xs text-text-primary pt-1">
                {status.lockCommand}
              </code>
              <CopyValueButton value={status.lockCommand} label="Copy lock command" />
            </div>
          )}
          {status.hint && <p className="text-[10px] text-text-secondary">{status.hint}</p>}
        </div>
      </ScopeRow>
    );
  }

  if (status.state === "error") {
    return (
      <ScopeRow scope="host" className="py-1">
        <div
          role="alert"
          data-testid="tailscale-error-card"
          className="my-2 rounded border border-signal-red bg-bg-card p-3 space-y-2"
        >
          <p className="text-xs text-signal-red break-words">{status.error || "Tailscale encountered an error."}</p>
          {status.hint && <p className="text-[10px] text-text-secondary break-words">{status.hint}</p>}
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              className={chipClass}
              disabled={retrying}
              onClick={() => {
                setRetrying(true);
                setRetryError("");
                const task = onRetryOverride ? onRetryOverride() : postTailscaleRetry();
                void task
                  .then((next) => {
                    if (next) onStatusUpdate(next);
                  })
                  .catch((err: unknown) =>
                    setRetryError(err instanceof Error && err.message ? err.message : "Retry failed"),
                  )
                  .finally(() => setRetrying(false));
              }}
            >
              {retrying ? "Retrying…" : "Retry"}
            </button>
            {docsUrl && (
              <a href={docsUrl} target="_blank" rel="noopener noreferrer" className={chipClass}>
                Open docs ↗
              </a>
            )}
          </div>
          <TextSettingError error={retryError} />
        </div>
      </ScopeRow>
    );
  }

  return null;
}

function LocalGriddStatusRow({
  localDaemon,
  busy,
  error,
  onStart,
  onRestart,
}: {
  localDaemon: ShellLocalDaemonStatus;
  busy?: boolean;
  error?: string;
  onStart?: () => Promise<void>;
  onRestart?: () => Promise<void>;
}) {
  if (!localDaemon.installed) {
    return (
      <PreferenceRow
        label="Local Grid server"
        sublabel="Optional for direct HTTPS hosts; required for Grid Tailscale and receiving host links"
        scope="app"
      >
        <div
          data-testid="this-computer-gridd-missing"
          className="rounded border border-border bg-bg-card p-2.5 space-y-2 text-xs"
        >
          <p className="text-text-primary font-medium">Local gridd is not installed on this computer</p>
          <p className="text-[10px] text-text-secondary">
            Install the supervised local service to connect to tailnet hosts or accept automatic links:
          </p>
          <div className="flex flex-wrap items-center gap-2">
            <code
              data-testid="this-computer-install-command"
              className="rounded border border-border/70 bg-bg-primary px-2 py-1 font-mono text-[11px] text-text-primary"
            >
              {LOCAL_GRIDD_INSTALL_COMMAND}
            </code>
            <CopyValueButton value={LOCAL_GRIDD_INSTALL_COMMAND} label="Copy install command" />
          </div>
        </div>
      </PreferenceRow>
    );
  }

  const stateLabel =
    localDaemon.state === "running"
      ? "Running"
      : localDaemon.state === "wedged"
        ? "Not responding"
        : "Stopped";
  const dotClass =
    localDaemon.state === "running"
      ? "bg-accent-green"
      : localDaemon.state === "wedged"
        ? "bg-signal-yellow"
        : "bg-text-secondary/50";

  return (
    <PreferenceRow
      label="Local Grid server"
      sublabel={
        localDaemon.state === "running"
          ? "Local gridd handles loopback Workspaces and Grid's embedded Tailscale node"
          : "Start local gridd for local Workspaces, tailnet connections, and receiving host links"
      }
      scope="app"
    >
      <div
        data-testid="this-computer-local-daemon"
        data-state={localDaemon.state}
        className="rounded border border-border bg-bg-card px-3 py-2 space-y-1.5 text-xs"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <span aria-hidden="true" className={`inline-block h-2 w-2 rounded-full ${dotClass}`} />
            <span className="font-medium text-text-primary">{stateLabel}</span>
            {localDaemon.version && (
              <span className="text-[10px] text-text-secondary">v{localDaemon.version}</span>
            )}
            {localDaemon.origin && (
              <code className="text-[10px] text-text-secondary">{localDaemon.origin}</code>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            {localDaemon.state === "stopped" && onStart && (
              <button
                type="button"
                data-testid="this-computer-start-gridd"
                disabled={busy}
                onClick={() => void onStart()}
                className={chipClass}
              >
                {busy ? "Starting…" : "Start local server"}
              </button>
            )}
            {localDaemon.state === "wedged" && onRestart && (
              <button
                type="button"
                data-testid="this-computer-restart-gridd"
                disabled={busy}
                onClick={() => void onRestart()}
                className={chipClass}
              >
                {busy ? "Restarting…" : "Restart local server"}
              </button>
            )}
          </div>
        </div>
        {localDaemon.summary && (
          <p className="text-[10px] text-text-secondary break-words">{localDaemon.summary}</p>
        )}
        {localDaemon.recoveryHint && (
          <p className="text-[10px] text-text-secondary break-words">{localDaemon.recoveryHint}</p>
        )}
        <TextSettingError error={error ?? ""} />
      </div>
    </PreferenceRow>
  );
}

function TailscaleHostnameRow({
  hostName,
  status,
  registry,
  onStatusUpdate,
}: {
  hostName: string;
  status: TailscaleSignal;
  registry: RemoteRegistrySlice;
  onStatusUpdate: (next: TailscaleSignal) => void;
}) {
  const regHostname = registry.settingValue("tailscale.hostname");
  const value = typeof regHostname === "string" ? regHostname : "";
  const fallbackPlaceholder = defaultTailnetNodeName(hostName);
  const activeNodeName = status.assignedHostname || status.desiredHostname || fallbackPlaceholder;
  const currentEffective = (value || status.desiredHostname || activeNodeName).trim();

  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(currentEffective);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  const inShell = isShell();
  const draftTrim = draft.trim();
  const missingGridPrefix = draftTrim !== "" && !draftTrim.toLowerCase().startsWith("grid-");
  const canSubmit =
    value !== ""
      ? draftTrim !== value.trim()
      : draftTrim !== "" && draftTrim !== currentEffective;

  const openChange = () => {
    setDraft(currentEffective);
    setError("");
    setEditing(true);
  };

  const handleRename = async () => {
    if (!canSubmit || submitting) return;
    const nextValue = draftTrim === "" ? null : draftTrim;
    const targetNode = draftTrim.toLowerCase();
    const matchesCurrent =
      targetNode === status.assignedHostname.trim().toLowerCase() ||
      targetNode === status.desiredHostname.trim().toLowerCase();
    setSubmitting(true);
    setError("");
    try {
      if (inShell && status.tailnet && targetNode !== "" && !matchesCurrent) {
        await expectShellTailscaleRename(`https://${targetNode}.${status.tailnet}`);
      }
      const next = await postTailscaleRename(nextValue);
      onStatusUpdate(next);
      registry.syncEntryValue?.("tailscale.hostname", nextValue);
      setEditing(false);
    } catch (err: unknown) {
      setError(err instanceof Error && err.message ? err.message : "Failed to rename tailnet node");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <PreferenceRow
      label="Tailnet node name"
      sublabel="Changes the *.ts.net URL (not the display name)"
      meta="tailscale.hostname"
      scope="host"
      htmlFor={editing ? "settings-tailscale-hostname" : undefined}
    >
      {!editing ? (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <code data-testid="tailscale-active-node-name" className="text-xs text-text-primary">
              {activeNodeName}
            </code>
            <button type="button" className={chipClass} onClick={openChange}>
              Change…
            </button>
          </div>
          {status.fqdn && (
            <p className="mt-1 text-[10px] text-text-secondary break-all">
              FQDN: <code className="text-text-primary">{status.fqdn}</code>
            </p>
          )}
          {status.hostnameSuffixed && status.assignedHostname && (
            <p data-testid="tailscale-hostname-suffixed" className="mt-1 text-[10px] text-signal-yellow">
              Tailscale assigned <code className="text-text-primary">{status.assignedHostname}</code> because{" "}
              <code>{status.desiredHostname}</code> was already taken on the tailnet.
            </p>
          )}
        </>
      ) : (
        <div
          data-testid="tailscale-rename-panel"
          className="rounded border border-border bg-bg-card p-2.5 space-y-2"
        >
          <input
            id="settings-tailscale-hostname"
            type="text"
            value={draft}
            disabled={submitting}
            onChange={(e) => {
              setDraft(e.target.value);
              setError("");
            }}
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                e.stopPropagation();
                if (!submitting) {
                  setEditing(false);
                  setError("");
                }
              }
            }}
            placeholder={status.desiredHostname || fallbackPlaceholder}
            spellCheck={false}
            autoComplete="off"
            className={`w-full max-w-[420px] bg-bg-inset text-text-primary px-2 py-1 border border-border rounded text-xs ${INPUT_COARSE} ${INPUT_FOCUS} placeholder:text-text-secondary`}
          />
          {missingGridPrefix ? (
            <p data-testid="tailscale-prefix-warning" className="text-[10px] text-signal-yellow">
              <code>{draftTrim}</code> has no <code>grid-</code> prefix — if another device already uses{" "}
              <code>{draftTrim}</code> on the tailnet, Tailscale will suffix it to <code>{draftTrim}-1</code>.
            </p>
          ) : (
            draftTrim !== "" &&
            status.tailnet && (
              <p className="text-[10px] text-text-secondary break-all">
                New URL will be{" "}
                <code className="text-text-primary">{`https://${draftTrim.toLowerCase()}.${status.tailnet}`}</code>
              </p>
            )
          )}
          <p className="text-[10px] text-text-secondary">
            Changes this host&apos;s HTTPS URL and briefly reconnects active sessions.
            {inShell ? " Grid Desktop will auto-migrate to the new URL." : ""}
          </p>
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              disabled={!canSubmit || submitting}
              onClick={() => void handleRename()}
              className={controlClass({
                variant: "wide",
                disabled: !canSubmit || submitting,
                className: "px-2.5 text-xs border-accent-green/60 text-accent-green",
              })}
            >
              {submitting ? "Renaming & waiting for cert…" : "Rename & reconnect"}
            </button>
            <button
              type="button"
              disabled={submitting}
              onClick={() => {
                setEditing(false);
                setError("");
              }}
              className={controlClass({
                variant: "confirm",
                className: "px-2.5 text-xs",
              })}
            >
              Cancel
            </button>
          </div>
          <TextSettingError error={error} />
        </div>
      )}
    </PreferenceRow>
  );
}

function TailscaleAccessRow({
  status,
  registry,
}: {
  status: TailscaleSignal;
  registry: RemoteRegistrySlice;
}) {
  const [error, setError] = useState("");
  const regAllow = registry.settingValue("tailscale.allow_tailnet_members");
  const allowMembers = typeof regAllow === "boolean" ? regAllow : status.allowTailnetMembers;

  const pick = (allow: boolean) => {
    setError("");
    void registry.commitSetting("tailscale.allow_tailnet_members", allow).catch((err: unknown) => {
      setError(err instanceof Error && err.message ? err.message : "Failed to save access control");
    });
  };

  const btnClass = (pressed: boolean) =>
    controlClass({
      variant: "toggle",
      base: SETTINGS_TOGGLE_BASE,
      pressed,
    });

  const accessNote = status.tagged
    ? "This node is tagged — Tailscale ACLs govern access regardless of this setting."
    : allowMembers
      ? "Any member or tagged device permitted by your Tailscale ACLs can connect."
      : "Only untagged devices signed in to your Tailscale account can connect. Your own tagged devices require Tailnet ACLs here or tagging this host in Tailscale.";

  return (
    <PreferenceRow
      label="Access control"
      sublabel="Who on your tailnet can open Grid"
      meta="tailscale.allow_tailnet_members"
      scope="host"
    >
      <div className="flex flex-wrap gap-1.5" role="group" aria-label="Access control">
        <button type="button" aria-pressed={!allowMembers} className={btnClass(!allowMembers)} onClick={() => pick(false)}>
          Owner only
        </button>
        <button type="button" aria-pressed={allowMembers} className={btnClass(allowMembers)} onClick={() => pick(true)}>
          Tailnet ACLs
        </button>
      </div>
      <p className="mt-1 text-[10px] text-text-secondary">{accessNote}</p>
      <TextSettingError error={error} />
    </PreferenceRow>
  );
}

function TailscaleAdvancedDisclosure({
  hostName,
  enabled,
  status,
  registry,
  onStatusUpdate,
}: {
  hostName: string;
  enabled: boolean;
  status: TailscaleSignal;
  registry: RemoteRegistrySlice;
  onStatusUpdate: (next: TailscaleSignal) => void;
}) {
  const [open, setOpen] = useState(false);
  const [confirmLogout, setConfirmLogout] = useState(false);
  const [logoutBusy, setLogoutBusy] = useState(false);
  const [logoutError, setLogoutError] = useState("");

  const regControlUrl = registry.settingValue("tailscale.control_url");
  const controlUrlValue = typeof regControlUrl === "string" ? regControlUrl : "";
  const { draft, error, handleCommit, onChange, onKeyDown } = useTextSettingDraft(
    controlUrlValue,
    (trimmed) => registry.commitSetting("tailscale.control_url", trimmed === "" ? null : trimmed),
  );
  const canSignOut = enabled || status.account !== "" || status.fqdn !== "";
  const fallbackNode = defaultTailnetNodeName(hostName);
  const activeNodeName = status.assignedHostname || status.desiredHostname || fallbackNode;

  return (
    <>
      <ScopeRow scope="host" className="py-2">
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen((v) => !v)}
          className="text-xs text-text-secondary hover:text-text-primary transition-colors"
        >
          <span>{open ? "▾ Advanced Tailscale" : "▸ Advanced Tailscale"}</span>
          {!open && (
            <span className="ml-2 text-[10px] text-text-secondary">
              (node: {activeNodeName})
            </span>
          )}
        </button>
      </ScopeRow>
      {open && (
        <>
          <TailscaleHostnameRow
            hostName={hostName}
            status={status}
            registry={registry}
            onStatusUpdate={onStatusUpdate}
          />
          <PreferenceRow
            label="Control server URL"
            sublabel="Optional Headscale or self-hosted control plane URL"
            meta="tailscale.control_url"
            scope="host"
            htmlFor="settings-tailscale-control-url"
          >
            <input
              id="settings-tailscale-control-url"
              type="url"
              value={draft}
              onChange={onChange}
              onBlur={handleCommit}
              onKeyDown={onKeyDown}
              placeholder="https://controlplane.tailscale.com"
              spellCheck={false}
              autoComplete="off"
              className={textSettingInputClass}
            />
            <TextSettingError error={error} />
          </PreferenceRow>
          {canSignOut && (
            <PreferenceRow
              label="Sign out"
              sublabel="Disconnect this node and clear stored tsnet keys"
              scope="host"
            >
              {!confirmLogout ? (
                <button type="button" className={chipClass} onClick={() => setConfirmLogout(true)}>
                  Sign out
                </button>
              ) : (
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-xs text-text-primary">Sign out and clear node keys?</span>
                  <button
                    type="button"
                    disabled={logoutBusy}
                    onClick={() => setConfirmLogout(false)}
                    className={controlClass({ variant: "confirm", className: "px-2.5 text-xs" })}
                  >
                    Cancel
                  </button>
                  <button
                    type="button"
                    disabled={logoutBusy}
                    onClick={() => {
                      setLogoutBusy(true);
                      setLogoutError("");
                      void postTailscaleLogout()
                        .then((next) => {
                          onStatusUpdate(next);
                          registry.syncEntryValue?.("tailscale.enabled", false);
                          setConfirmLogout(false);
                        })
                        .catch((err: unknown) =>
                          setLogoutError(err instanceof Error && err.message ? err.message : "Sign out failed"),
                        )
                        .finally(() => setLogoutBusy(false));
                    }}
                    className={controlClass({ variant: "confirm", danger: true, className: "px-2.5 text-xs" })}
                  >
                    {logoutBusy ? "Signing out…" : "Confirm sign out"}
                  </button>
                </div>
              )}
              <TextSettingError error={logoutError} />
            </PreferenceRow>
          )}
        </>
      )}
    </>
  );
}

function RemotePeersSubsection({
  hostName,
  peers,
  loading,
  error,
  shareCandidates,
  onRemovePeer,
  onSharePeer,
}: {
  hostName: string;
  peers: HostListEntry[];
  loading: boolean;
  error: string;
  shareCandidates: ShellServer[];
  onRemovePeer: (name: string) => Promise<void>;
  onSharePeer: (server: ShellServer) => Promise<void>;
}) {
  const [open, setOpen] = useState(false);
  const [pickerOpen, setPickerOpen] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [actionError, setActionError] = useState("");

  const runAction = (key: string, task: () => Promise<void>) => {
    setBusyKey(key);
    setActionError("");
    void task()
      .catch((err: unknown) => setActionError(err instanceof Error && err.message ? err.message : "Action failed"))
      .finally(() => setBusyKey(null));
  };

  return (
    <ScopeRow scope="host" data-testid="remote-host-peers" className="py-2">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
        className="text-xs text-text-secondary hover:text-text-primary transition-colors"
      >
        <span>{open ? `▾ Peer hosts on ${hostName}` : `▸ Peer hosts on ${hostName}`}</span>
        <span className="ml-2 text-[10px] text-text-secondary">({peers.length})</span>
      </button>
      {open && (
        <div className="mt-2 space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-[10px] text-text-secondary">
              Server-to-server peers stored on {hostName}
            </span>
            <button
              type="button"
              className={chipClass}
              aria-expanded={pickerOpen}
              onClick={() => {
                setPickerOpen((v) => !v);
                setActionError("");
              }}
            >
              + Share from this computer
            </button>
          </div>
          {pickerOpen && (
            <div className="rounded border border-border bg-bg-card p-2 space-y-1.5">
              {shareCandidates.length === 0 ? (
                <p className="text-[10px] text-text-secondary">No additional shareable hosts from this computer.</p>
              ) : (
                shareCandidates.map((candidate) => (
                  <div key={candidate.id} className="flex flex-wrap items-center justify-between gap-2 text-xs">
                    <div className="min-w-0">
                      <span className="text-text-primary">{candidate.name}</span>{" "}
                      <code className="text-[10px] text-text-secondary break-all">
                        {hostReach(candidate.url).kind === "local" && candidate.canonicalUrl
                          ? candidate.canonicalUrl
                          : candidate.url}
                      </code>
                    </div>
                    <button
                      type="button"
                      disabled={busyKey === `share:${candidate.id}`}
                      className={chipClass}
                      onClick={() =>
                        runAction(`share:${candidate.id}`, async () => {
                          await onSharePeer(candidate);
                          setPickerOpen(false);
                        })
                      }
                    >
                      {busyKey === `share:${candidate.id}` ? "Sharing…" : "Share"}
                    </button>
                  </div>
                ))
              )}
            </div>
          )}
          {error && <TextSettingError error={error} />}
          {actionError && <TextSettingError error={actionError} />}
          {loading && peers.length === 0 ? (
            <p className="text-[10px] text-text-secondary">Loading peers…</p>
          ) : peers.length === 0 ? (
            <p className="text-[10px] text-text-secondary">No peer hosts configured on {hostName}.</p>
          ) : (
            <ul className="space-y-1">
              {peers.map((peer) => (
                <li
                  key={peer.hostId || peer.url || peer.name}
                  className="flex flex-wrap items-center justify-between gap-2 rounded border border-border/60 px-2.5 py-1.5 text-xs"
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-text-primary">{peer.name}</span>
                      <span className="rounded border border-border px-1 py-px text-[9px] uppercase text-text-secondary">
                        {peer.transport}
                      </span>
                    </div>
                    <code className="block text-[10px] text-text-secondary break-all">{peer.url}</code>
                  </div>
                  <button
                    type="button"
                    disabled={busyKey === `rm:${peer.name}`}
                    className={chipClass}
                    onClick={() => runAction(`rm:${peer.name}`, () => onRemovePeer(peer.name))}
                  >
                    Remove
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </ScopeRow>
  );
}

export function SettingsRemoteThisHost({
  mode = "this-computer",
  hostName,
  rawHostname,
  viewingRemoteName,
  onSwitchToLocal,
  localDaemon,
  localDaemonBusy,
  localDaemonError,
  onStartLocalDaemon,
  onRestartLocalDaemon,
  localDaemonAutoStart = null,
  onToggleLocalDaemonAutoStart,
  hostOnline = true,
  onToggleTailscale,
  onRetryTailscale,
  status,
  registry,
  onStatusUpdate,
  onRequestRenameSelf,
  showPeers,
  remotePeers,
  peersLoading,
  peersError,
  shareCandidates,
  onRemovePeer,
  onSharePeer,
}: SettingsRemoteThisHostProps) {
  const isLocalComputerCard = mode === "this-computer";
  const isRemoteViewLocalCard = isLocalComputerCard && Boolean(viewingRemoteName);
  const regEnabled = !isRemoteViewLocalCard ? registry.settingValue("tailscale.enabled") : undefined;
  const enabled = typeof regEnabled === "boolean" ? regEnabled : status.enabled;
  const localGriddUnavailable =
    isLocalComputerCard &&
    ((localDaemon !== undefined &&
      localDaemon !== null &&
      (!localDaemon.installed || localDaemon.state !== "running")) ||
      (!hostOnline && !isRemoteViewLocalCard && localDaemon === null));
  const showLocalDaemonAutoStart =
    isLocalComputerCard &&
    localDaemonAutoStart !== null &&
    onToggleLocalDaemonAutoStart !== undefined &&
    localDaemon?.installed !== false;
  const showTailscaleControls = !localGriddUnavailable && (enabled || status.state !== "off");
  const sshHostValue = !isRemoteViewLocalCard ? registry.settingValue("ssh_host") : "";
  const sshHost = typeof sshHostValue === "string" ? sshHostValue : "";
  const headingHint = rawHostname && rawHostname !== hostName ? rawHostname : "";
  const offHintNode = status.desiredHostname || defaultTailnetNodeName(hostName);
  const [enablingInline, setEnablingInline] = useState(false);
  const [enableInlineError, setEnableInlineError] = useState("");

  const commitTailscaleEnabled = async (on: boolean) => {
    if (onToggleTailscale) {
      await onToggleTailscale(on);
      return;
    }
    await registry.commitSetting("tailscale.enabled", on);
  };

  const handleEnableButton = async () => {
    if (enablingInline) return;
    setEnableInlineError("");
    setEnablingInline(true);
    try {
      await commitTailscaleEnabled(true);
    } catch (err: unknown) {
      setEnableInlineError(err instanceof Error && err.message ? err.message : "Failed to enable Tailscale");
    } finally {
      setEnablingInline(false);
    }
  };

  const topicLabel = isLocalComputerCard
    ? hostName
      ? `This computer (${hostName})`
      : "This computer"
    : `Viewing host (${hostName})`;

  return (
    <SettingsTopic
      label={topicLabel}
      hint={headingHint}
      anchor={isLocalComputerCard ? SETTINGS_PLACES.hostsThisHost : undefined}
      headerAction={
        isRemoteViewLocalCard ? (
          onSwitchToLocal ? (
            <button type="button" onClick={onSwitchToLocal} className={chipClass}>
              Open local Workspace
            </button>
          ) : undefined
        ) : onRequestRenameSelf ? (
          <button type="button" onClick={onRequestRenameSelf} className={chipClass}>
            Rename
          </button>
        ) : undefined
      }
    >
      {isRemoteViewLocalCard && (
        <ScopeRow scope="app" className="py-2">
          <div
            data-testid="this-computer-remote-view-banner"
            className="flex flex-wrap items-center justify-between gap-2 rounded border border-border bg-bg-card px-3 py-2 text-xs"
          >
            <span className="text-text-secondary">
              <strong className="text-text-primary">This computer</strong> manages your local server, Tailscale
              connectivity, and host registry. Currently viewing{" "}
              <strong className="text-text-primary">{viewingRemoteName}</strong>.
            </span>
          </div>
        </ScopeRow>
      )}

      {!isRemoteViewLocalCard && hostOnline && <HostColorControl />}

      {isLocalComputerCard && localDaemon && (
        <LocalGriddStatusRow
          localDaemon={localDaemon}
          busy={localDaemonBusy}
          error={localDaemonError}
          onStart={onStartLocalDaemon}
          onRestart={onRestartLocalDaemon}
        />
      )}

      {showLocalDaemonAutoStart && (
        <PreferenceRow
          label="Auto-start local server on app launch"
          sublabel="Start your supervised local gridd automatically when Grid opens (never restarts after an explicit Stop)"
          meta="localDaemon.autoStart"
          scope="app"
          htmlFor="settings-local-daemon-autostart"
        >
          <div data-testid="this-computer-local-daemon-autostart">
            <BoolToggle
              id="settings-local-daemon-autostart"
              label="Auto-start local server on app launch"
              on={localDaemonAutoStart}
              commit={onToggleLocalDaemonAutoStart}
            />
          </div>
        </PreferenceRow>
      )}

      {!localGriddUnavailable && (
        <PreferenceRow
          label="Built-in Tailscale"
          sublabel="Grid owns one embedded Tailscale node shared by Grid Desktop and the CLI"
          meta="tailscale.enabled"
          scope={isRemoteViewLocalCard ? "app" : "host"}
          htmlFor={isLocalComputerCard ? "settings-tailscale-enabled" : "settings-remote-tailscale-enabled"}
        >
          <div className="flex flex-wrap items-center gap-2">
            <BoolToggle
              id={isLocalComputerCard ? "settings-tailscale-enabled" : "settings-remote-tailscale-enabled"}
              label="Built-in Tailscale"
              on={enabled}
              commit={commitTailscaleEnabled}
            />
            {!enabled && (
              <button
                type="button"
                data-testid="enable-tailscale-btn"
                disabled={enablingInline}
                onClick={() => void handleEnableButton()}
                className={chipClass}
              >
                {enablingInline ? "Enabling…" : "Enable Tailscale"}
              </button>
            )}
          </div>
          <TextSettingError error={enableInlineError} />
        </PreferenceRow>
      )}

      {localGriddUnavailable && (
        <ScopeRow scope="app" className="py-1">
          <TailscaleCapabilitiesStrip localDaemon={localDaemon} status={status} />
        </ScopeRow>
      )}

      {!localGriddUnavailable && !showTailscaleControls && (
        <ScopeRow scope={isRemoteViewLocalCard ? "app" : "host"} className="py-1">
          <div
            data-testid="tailscale-off-hint"
            className="my-2 rounded border border-border bg-bg-card px-3 py-2 space-y-2 text-[11px] text-text-secondary"
          >
            <p>
              Grid Tailscale is off. Turn it on for outbound tailnet connections and an automatic HTTPS address (
              <code className="text-text-primary">{offHintNode}.ts.net</code>) to receive host links.
            </p>
            {isLocalComputerCard && <TailscaleCapabilitiesStrip localDaemon={localDaemon} status={status} />}
          </div>
        </ScopeRow>
      )}

      {showTailscaleControls && (
        <>
          <ScopeRow scope={isRemoteViewLocalCard ? "app" : "host"} className="py-1">
            <TailscaleProgressStrip
              status={status}
              localDaemon={isLocalComputerCard ? localDaemon : null}
              showCapabilities={isLocalComputerCard}
            />
          </ScopeRow>
          <TailscaleStateActionCard
            status={status}
            onStatusUpdate={onStatusUpdate}
            onRetryOverride={onRetryTailscale}
          />
          {!isRemoteViewLocalCard && (
            <>
              <TailscaleAccessRow status={status} registry={registry} />
              <TailscaleAdvancedDisclosure
                hostName={hostName}
                enabled={enabled}
                status={status}
                registry={registry}
                onStatusUpdate={onStatusUpdate}
              />
            </>
          )}
        </>
      )}

      {showPeers && (
        <RemotePeersSubsection
          hostName={hostName}
          peers={remotePeers}
          loading={peersLoading}
          error={peersError}
          shareCandidates={shareCandidates}
          onRemovePeer={onRemovePeer}
          onSharePeer={onSharePeer}
        />
      )}

      {!isRemoteViewLocalCard && (
        <TextSetting
          id="settings-ssh-host"
          label="SSH host"
          meta="ssh_host"
          value={sshHost}
          placeholder="alias or user@host"
          hint="Used verbatim in editor deeplinks; empty derives user@hostname"
          anchor={SETTINGS_PLACES.sshHost}
          commit={(trimmed) => registry.commitSetting("ssh_host", trimmed === "" ? null : trimmed)}
        />
      )}
    </SettingsTopic>
  );
}
