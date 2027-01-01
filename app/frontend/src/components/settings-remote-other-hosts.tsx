import { useEffect, useMemo, useRef, useState } from "react";
import {
  addHost,
  probeRemoteHealth,
  removeHost,
  safeHttpUrl,
  updateHostUrl,
  type HealthResponse,
  type HostCheckResult,
  type HostTransport,
} from "@/api/client";
import { controlClass } from "@/components/control";
import { settingsButtonClass } from "@/components/settings-controls";
import { HostFormDialog, INVALID_HOST_URL_MESSAGE, reduceOrigin } from "@/components/host-form-dialog";
import { HostSwatchPopover } from "@/components/host-swatch-popover";
import { CopyValueButton } from "@/components/settings-all-panel";
import { ScopeRow } from "@/components/settings-scope-mark";
import {
  SettingsTopic,
  TextSettingError,
  textSettingInputClass,
} from "@/components/text-setting-core";
import { hostColorOutline, normalizeHostHex, resolveHostColor } from "@/lib/host-colors";
import { shortHostLabel } from "@/lib/host-label";
import {
  buildLinkHostCommand,
  formatLinkPeerTarget,
  isTailnetHostAddress,
  LOCAL_GRIDD_INSTALL_COMMAND,
  normalizeAddHostAddress,
  type HostTransportFailureClass,
  type LocalOutageBannerModel,
} from "@/lib/host-workflows";
import { SETTINGS_PLACES } from "@/lib/settings-address";
import { useTheme } from "@/contexts/theme-context";
import { deriveUIColors } from "@/themes";
import {
  addShellHost,
  addShellHostDirect,
  addShellHostEntry,
  canAddShellHostDirect,
  canConfirmedRemoveShellHost,
  canRemoveShellHost,
  canSetShellHostEntryUrl,
  canSetShellHostUrl,
  canUseShellHosts,
  confirmedRemoveShellHost,
  dismissShellRetiredSshHost,
  probeShellHost,
  removeShellHost,
  removeShellHostEntry,
  replaceShellHostIdentity,
  setShellHostEntryUrl,
  setShellHostUrl,
  switchShellHostEntry,
  switchShellServer,
  type HostIdConflictInfo,
  type RetiredSshHostNotice,
  type ShellLocalDaemonStatus,
} from "@/lib/shell";
import { hostReach } from "@/lib/shell-strip";
import type { TailscaleSignal } from "@/lib/tailscale-signal";

export { formatLinkPeerTarget };

export type OtherHostTransport = HostTransport | "local";

export interface OtherHostItem {
  id: string;
  name: string;
  url: string;
  canonicalUrl?: string;
  hostId?: string;
  verified?: boolean;
  isDefault?: boolean;
  transport: OtherHostTransport;
  accentColor?: string;
  isSelf?: boolean;
  check?: HostCheckResult & {
    idConflict?: HostIdConflictInfo;
    failureClass?: HostTransportFailureClass;
  };
}

export interface SettingsRemoteOtherHostsProps {
  scope: "app" | "host";
  surface: "shell" | "browser";
  hosts: OtherHostItem[];
  retiredSshHosts?: RetiredSshHostNotice[];
  legacyReviews?: string[];
  loading: boolean;
  listError: string;
  checking: boolean;
  canCheckReachability?: boolean;
  linkTargetCanonicalUrl?: string;
  canReceiveLinks?: boolean;
  localCanReachHosts?: boolean;
  localTailscaleStatus?: TailscaleSignal | null;
  localDaemon?: ShellLocalDaemonStatus | null;
  localDaemonBusy?: boolean;
  localOutage?: LocalOutageBannerModel | null;
  canEnableTailscaleOnTarget?: boolean;
  tailscaleEnabled?: boolean;
  selfInstanceName?: string | null;
  selfHostname?: string;
  selfEditOpen?: boolean;
  onSelfEditOpenChange?: (open: boolean) => void;
  autoOpenAdd?: boolean;
  autoOpenMode?: "none" | "add" | "link";
  arrival?: number;
  onEnableTailscale?: () => Promise<void>;
  onRetryLocalTailscale?: () => Promise<void>;
  onStartLocalDaemon?: () => Promise<void>;
  onRestartLocalDaemon?: () => Promise<void>;
  onSetupTailscaleRequested?: () => void;
  onOpenWorkspace?: (host: OtherHostItem) => void;
  onSelectSelfColor?: (color: string | null) => void;
  onRenameSelf?: (id: string, nextInstanceName: string | null) => Promise<void>;
  onCheckAll: () => void;
  onAddedBrowserHost: (warning: string) => Promise<void>;
  onUpdatedBrowserHost: () => Promise<void>;
  onRemovedBrowserHost: () => Promise<void>;
  onShellHostsRefresh: () => Promise<void>;
}

const chipClass = settingsButtonClass;
const PROBE_DEBOUNCE_MS = 300;
const ADMIN_MACHINES_URL = "https://login.tailscale.com/admin/machines";

export function deriveShellTransport(url: string): OtherHostTransport {
  const reach = hostReach(url);
  if (reach.kind === "local") return "local";
  if (reach.link === "tailscale") return "tailnet";
  try {
    return new URL(url).protocol === "http:" ? "http" : "https";
  } catch {
    return "https";
  }
}

function resolvePreviewHex(value: string | undefined): string | null {
  if (!value) return null;
  return normalizeHostHex(value) ?? resolveHostColor(value)?.hex ?? null;
}

export function HostColorSquare({ color, surface = "card" }: { color?: string; surface?: "card" | "primary" }) {
  const { theme } = useTheme();
  const hex = resolvePreviewHex(color);
  if (!hex) {
    return (
      <span
        aria-hidden="true"
        className="inline-block h-[14px] w-[14px] shrink-0 rounded-[3px] border border-border bg-bg-inset"
      />
    );
  }
  const colors = deriveUIColors(theme.palette, theme.category);
  const surfaceBg = surface === "primary" ? colors.bgPrimary : colors.bgCard;
  const outline = hostColorOutline(hex, surfaceBg);
  return (
    <span
      aria-hidden="true"
      style={{ backgroundColor: hex, boxShadow: outline ?? undefined }}
      className="inline-block h-[14px] w-[14px] shrink-0 rounded-[3px]"
    />
  );
}

type ProbeState =
  | { kind: "idle" }
  | { kind: "probing" }
  | { kind: "ok"; health: HealthResponse }
  | { kind: "unreachable"; reason: string };

function AddHostForm({
  surface,
  existingHosts,
  localCanReachHosts,
  initialUrl = "",
  initialName = "",
  onSetupTailscale,
  onOpenWorkspace,
  onCancel,
  onSavedBrowser,
  onSavedShell,
}: {
  surface: "shell" | "browser";
  existingHosts: OtherHostItem[];
  localCanReachHosts: boolean;
  initialUrl?: string;
  initialName?: string;
  onSetupTailscale?: () => void;
  onOpenWorkspace?: (host: OtherHostItem) => void;
  onCancel: () => void;
  onSavedBrowser: (warning: string, existingHost?: OtherHostItem | null) => Promise<void>;
  onSavedShell: (warning: string, existingHost?: OtherHostItem | null) => Promise<void>;
}) {
  const [urlDraft, setUrlDraft] = useState(initialUrl);
  const [nameDraft, setNameDraft] = useState(initialName);
  const [probe, setProbe] = useState<ProbeState>({ kind: "idle" });
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState("");
  const [repeatMatch, setRepeatMatch] = useState<OtherHostItem | null>(null);
  const useShellHosts = surface === "shell" && canUseShellHosts();

  useEffect(() => {
    setUrlDraft(initialUrl);
    setNameDraft(initialName);
    setRepeatMatch(null);
  }, [initialUrl, initialName]);

  useEffect(() => {
    let origin: string;
    try {
      origin = normalizeAddHostAddress(urlDraft);
    } catch {
      setProbe({ kind: "idle" });
      return;
    }

    let cancelled = false;
    const controller = new AbortController();
    const timer = setTimeout(() => {
      setProbe({ kind: "probing" });
      if (useShellHosts) {
        void probeShellHost(origin).then((health) => {
          if (cancelled) return;
          if (health) {
            setProbe({ kind: "ok", health });
          } else {
            setProbe({ kind: "unreachable", reason: "Host unreachable" });
          }
        });
        return;
      }
      void probeRemoteHealth(origin, controller.signal)
        .then((health) => {
          if (!controller.signal.aborted) setProbe({ kind: "ok", health });
        })
        .catch((err: unknown) => {
          if (controller.signal.aborted) return;
          setProbe({
            kind: "unreachable",
            reason: err instanceof Error && err.message ? err.message : "Host unreachable",
          });
        });
    }, PROBE_DEBOUNCE_MS);

    return () => {
      cancelled = true;
      clearTimeout(timer);
      controller.abort();
    };
  }, [urlDraft, useShellHosts]);

  const probedName =
    probe.kind === "ok"
      ? probe.health.instanceName || shortHostLabel(probe.health.hostname)
      : "";
  const isTailnetDraft = isTailnetHostAddress(urlDraft);
  const needsLocalTailscale =
    probe.kind === "unreachable" && isTailnetDraft && !localCanReachHosts;

  const findExistingHostByOrigin = (origin: string): OtherHostItem | null => {
    const lower = origin.toLowerCase();
    return (
      existingHosts.find(
        (h) =>
          h.url.toLowerCase() === lower ||
          (h.canonicalUrl !== undefined && h.canonicalUrl.toLowerCase() === lower),
      ) ?? null
    );
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSubmitError("");
    setRepeatMatch(null);

    if (surface === "shell" && !useShellHosts && !canAddShellHostDirect()) {
      setSubmitting(true);
      try {
        await addShellHost();
        onCancel();
      } finally {
        setSubmitting(false);
      }
      return;
    }

    let origin: string;
    try {
      origin = normalizeAddHostAddress(urlDraft);
    } catch (err: unknown) {
      setSubmitError(
        err instanceof Error && err.message
          ? err.message
          : "Enter a valid https:// URL or *.ts.net name",
      );
      return;
    }

    const existingLocalMatch = findExistingHostByOrigin(origin);
    const trimmedName = nameDraft.trim();
    setSubmitting(true);
    try {
      if (surface === "shell") {
        if (useShellHosts) {
          const res = await addShellHostEntry({
            url: origin,
            ...(trimmedName ? { name: trimmedName } : {}),
          });
          if (!res.ok) {
            if (existingLocalMatch && /already registered/i.test(res.error)) {
              setRepeatMatch(existingLocalMatch);
              return;
            }
            setSubmitError(res.error);
            return;
          }
          const savedItem: OtherHostItem | null = res.host
            ? {
                id: res.host.id,
                name: res.host.name,
                url: res.host.url,
                canonicalUrl: res.host.canonicalUrl,
                hostId: res.host.hostId,
                verified: res.host.verified,
                transport: deriveShellTransport(res.host.url),
                accentColor: res.host.accentColor,
              }
            : null;
          await onSavedShell(res.warning ?? "", savedItem);
        } else {
          const res = await addShellHostDirect(trimmedName, origin);
          if (!res.ok) {
            if (existingLocalMatch && /already registered/i.test(res.error)) {
              setRepeatMatch(existingLocalMatch);
              return;
            }
            setSubmitError(res.error);
            return;
          }
          await onSavedShell("");
        }
      } else {
        const res = await addHost({
          url: origin,
          ...(trimmedName ? { name: trimmedName } : {}),
          ...(probe.kind === "unreachable" ? { offline: true } : {}),
        });
        const savedItem: OtherHostItem = {
          id: res.host.hostId || res.host.name || res.host.url,
          name: res.host.name,
          url: res.host.url,
          canonicalUrl: res.host.canonicalUrl,
          hostId: res.host.hostId,
          verified: res.host.verified,
          transport: res.host.transport,
          accentColor: res.host.instanceColor,
        };
        if (res.existing) {
          setRepeatMatch(existingLocalMatch ?? savedItem);
          await onSavedBrowser(res.warning ?? "", savedItem);
          return;
        }
        await onSavedBrowser(res.warning ?? "", savedItem);
      }
      onCancel();
    } catch (err: unknown) {
      setSubmitError(err instanceof Error && err.message ? err.message : "Failed to add host");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <form
      data-testid="add-host-form"
      onSubmit={(e) => void handleSubmit(e)}
      className="rounded border border-border bg-bg-card p-3 space-y-2.5"
    >
      <div className="space-y-1">
        <label htmlFor="add-host-url" className="block text-xs font-medium text-text-primary">
          Host address
        </label>
        <input
          id="add-host-url"
          type="text"
          value={urlDraft}
          onChange={(e) => {
            setUrlDraft(e.target.value);
            setSubmitError("");
            setRepeatMatch(null);
          }}
          placeholder="https://grid-box.tail1234.ts.net or grid-box.tail1234.ts.net"
          spellCheck={false}
          autoComplete="off"
          className={textSettingInputClass}
        />
        <p className="text-[10px] text-text-secondary">
          Copy from Settings → Hosts on the other machine or run <code className="text-text-primary">grid whoami</code>{" "}
          there. Saved on this computer only (no reciprocal registration).
        </p>
      </div>
      <div className="space-y-1">
        <label htmlFor="add-host-name" className="block text-xs text-text-primary">
          Name (optional)
        </label>
        <input
          id="add-host-name"
          type="text"
          value={nameDraft}
          onChange={(e) => {
            setNameDraft(e.target.value);
            setSubmitError("");
          }}
          placeholder={probedName || "reported by the host when reachable"}
          spellCheck={false}
          autoComplete="off"
          className={textSettingInputClass}
        />
      </div>

      {probe.kind === "probing" && (
        <p className="text-[10px] text-text-secondary">Checking /api/health…</p>
      )}
      {probe.kind === "ok" && (
        <div
          data-testid="add-host-probe-preview"
          className="flex flex-wrap items-center gap-2 rounded border border-border/70 bg-bg-primary px-2.5 py-1.5 text-xs"
        >
          <HostColorSquare color={probe.health.instanceColor} surface="primary" />
          <span className="text-text-primary font-medium">{probedName || "Reachable"}</span>
          {(probe.health.version || probe.health.os) && (
            <span className="text-[10px] text-text-secondary">
              {[probe.health.os, probe.health.version].filter(Boolean).join(" · ")}
            </span>
          )}
        </div>
      )}
      {probe.kind === "unreachable" && (
        <div
          data-testid="add-host-probe-unreachable"
          className="rounded border border-border/70 bg-bg-primary px-2.5 py-2 space-y-1.5 text-[10px] text-signal-yellow"
        >
          <p>
            Could not reach /api/health ({probe.reason}).{" "}
            {surface === "browser" || useShellHosts
              ? "You can still save this address offline; it will display its address until verification succeeds."
              : "Check that the host is reachable."}
          </p>
          {needsLocalTailscale && (
            <div className="flex flex-wrap items-center gap-2 pt-0.5 text-text-secondary">
              <span>
                Reaching a <code className="text-text-primary">*.ts.net</code> address needs outbound Grid Tailscale on
                this computer (no inbound callback endpoint required).
              </span>
              {onSetupTailscale && (
                <button
                  type="button"
                  data-testid="add-host-setup-tailscale"
                  onClick={onSetupTailscale}
                  className={chipClass}
                >
                  Set up Grid Tailscale
                </button>
              )}
            </div>
          )}
        </div>
      )}

      {repeatMatch && (
        <div
          role="status"
          data-testid="add-host-repeat-notice"
          className="flex flex-wrap items-center justify-between gap-2 rounded border border-border bg-bg-primary px-2.5 py-2 text-xs"
        >
          <span className="text-text-secondary">
            Already registered as <strong className="text-text-primary">{repeatMatch.name}</strong> — existing identity
            preserved without duplicates.
          </span>
          {onOpenWorkspace && (
            <button
              type="button"
              data-testid="add-host-repeat-open"
              onClick={() => onOpenWorkspace(repeatMatch)}
              className={chipClass}
            >
              Open Workspace
            </button>
          )}
        </div>
      )}

      <TextSettingError error={submitError} />

      <div className="flex flex-wrap items-center gap-2">
        <button type="submit" disabled={submitting} className={chipClass}>
          {submitting
            ? "Saving…"
            : probe.kind === "unreachable" && (surface === "browser" || useShellHosts)
              ? "Save offline"
              : "Save"}
        </button>
        <button type="button" disabled={submitting} onClick={onCancel} className={chipClass}>
          Cancel
        </button>
      </div>
    </form>
  );
}

function LinkHostPanel({
  hosts,
  checking,
  linkTargetCanonicalUrl,
  canReceiveLinks,
  localTailscaleStatus,
  localDaemon,
  localDaemonBusy,
  canEnableTailscaleOnTarget,
  tailscaleEnabled,
  onEnableTailscale,
  onRetryLocalTailscale,
  onStartLocalDaemon,
  onRestartLocalDaemon,
  onSwitchToAdd,
  onOpenWorkspace,
  onCheckAll,
  onCancel,
}: {
  hosts: OtherHostItem[];
  checking: boolean;
  linkTargetCanonicalUrl: string;
  canReceiveLinks: boolean;
  localTailscaleStatus?: TailscaleSignal | null;
  localDaemon?: ShellLocalDaemonStatus | null;
  localDaemonBusy?: boolean;
  canEnableTailscaleOnTarget: boolean;
  tailscaleEnabled: boolean;
  onEnableTailscale?: () => Promise<void>;
  onRetryLocalTailscale?: () => Promise<void>;
  onStartLocalDaemon?: () => Promise<void>;
  onRestartLocalDaemon?: () => Promise<void>;
  onSwitchToAdd: () => void;
  onOpenWorkspace?: (host: OtherHostItem) => void;
  onCheckAll: () => void;
  onCancel: () => void;
}) {
  const [enablingTailscale, setEnablingTailscale] = useState(false);
  const [enableError, setEnableError] = useState("");
  const [retrying, setRetrying] = useState(false);
  const [fallbackExpanded, setFallbackExpanded] = useState(false);

  // Snapshot existing hosts when Link new host opens so we detect automatic
  // registrations arriving from the remote machine and offer Open Workspace.
  const initialKeysRef = useRef<Set<string> | null>(null);
  if (initialKeysRef.current === null) {
    initialKeysRef.current = new Set(
      hosts.flatMap((h) => [h.id.toLowerCase(), h.url.toLowerCase()]),
    );
  }
  const newlyLinkedHosts = useMemo(
    () =>
      hosts.filter(
        (h) =>
          !h.isSelf &&
          !initialKeysRef.current?.has(h.id.toLowerCase()) &&
          !initialKeysRef.current?.has(h.url.toLowerCase()),
      ),
    [hosts],
  );

  // Trigger a viewer-side reachability check whenever a newly registered host
  // arrives automatically (a server may be able to reach a peer the viewer cannot).
  const checkedNewIdsRef = useRef<Set<string>>(new Set());
  useEffect(() => {
    const unchecked = newlyLinkedHosts.filter((h) => !checkedNewIdsRef.current.has(h.id));
    if (unchecked.length === 0) return;
    for (const h of unchecked) checkedNewIdsRef.current.add(h.id);
    onCheckAll();
  }, [newlyLinkedHosts, onCheckAll]);

  const readyToReceive = canReceiveLinks && linkTargetCanonicalUrl !== "";
  const command = readyToReceive ? buildLinkHostCommand(linkTargetCanonicalUrl) : "";
  const authUrl = localTailscaleStatus ? safeHttpUrl(localTailscaleStatus.authUrl) : null;
  const docsUrl = localTailscaleStatus ? safeHttpUrl(localTailscaleStatus.docsUrl) : null;

  const handleEnable = async () => {
    if (!onEnableTailscale || enablingTailscale) return;
    setEnableError("");
    setEnablingTailscale(true);
    try {
      await onEnableTailscale();
    } catch (err: unknown) {
      setEnableError(
        err instanceof Error && err.message ? err.message : "Failed to enable Grid Tailscale",
      );
    } finally {
      setEnablingTailscale(false);
    }
  };

  const handleRetry = async () => {
    if (!onRetryLocalTailscale || retrying) return;
    setEnableError("");
    setRetrying(true);
    try {
      await onRetryLocalTailscale();
    } catch (err: unknown) {
      setEnableError(err instanceof Error && err.message ? err.message : "Failed to retry Tailscale");
    } finally {
      setRetrying(false);
    }
  };

  return (
    <div
      data-testid="link-host-panel"
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          e.stopPropagation();
          onCancel();
        }
      }}
      className="rounded border border-border bg-bg-card p-3 space-y-3"
    >
      {readyToReceive ? (
        <div className="space-y-2.5">
          <p className="text-[11px] text-text-secondary">
            Run this single command on the other machine (works for both fresh and existing Grid installs). It installs
            missing server components, guides Tailscale setup if needed, and links both machines automatically.
          </p>
          <code
            data-testid="link-host-command"
            className="block select-all break-all rounded border border-border/70 bg-bg-primary px-2.5 py-2 font-mono text-[11px] text-text-primary"
          >
            {command}
          </code>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <CopyValueButton value={command} label="Copy command" />
              <button type="button" onClick={onCancel} className={chipClass}>
                Done
              </button>
            </div>
            <p className="text-[10px] text-text-secondary">
              New Workspaces appear automatically. Closing Grid during setup does not lose the registration.
            </p>
          </div>

          {newlyLinkedHosts.length > 0 && (
            <div
              data-testid="link-host-linked-card"
              role="status"
              className="rounded border border-accent-green/50 bg-bg-primary p-2.5 space-y-2"
            >
              <p className="text-xs font-medium text-accent-green">
                {newlyLinkedHosts.length === 1
                  ? "Host registered automatically"
                  : `${newlyLinkedHosts.length} hosts registered automatically`}
              </p>
              {newlyLinkedHosts.map((linked) => (
                <div
                  key={linked.id}
                  data-testid={`link-host-linked-row-${linked.name}`}
                  className="flex flex-wrap items-center justify-between gap-2 text-xs"
                >
                  <div className="min-w-0 flex items-center gap-2">
                    <HostColorSquare color={linked.accentColor} surface="primary" />
                    <div className="min-w-0">
                      <div className="font-medium text-text-primary break-words">{linked.name}</div>
                      <code className="block text-[10px] text-text-secondary break-all">{linked.url}</code>
                      <div
                        data-testid={`link-host-viewer-reachability-${linked.name}`}
                        className="text-[10px] text-text-secondary"
                      >
                        {!linked.check && checking
                          ? "Checking reachability from this viewer…"
                          : linked.check?.reachable
                            ? `Reachable from this viewer${linked.check.latencyMs !== undefined ? ` (${linked.check.latencyMs} ms)` : ""}`
                            : linked.check && !linked.check.reachable
                              ? `Registered on server, but unreachable from this viewer (${linked.check.error || "check connectivity"})`
                              : "Waiting for viewer reachability check"}
                      </div>
                    </div>
                  </div>
                  {onOpenWorkspace && (
                    <button
                      type="button"
                      data-testid="link-host-open-workspace"
                      onClick={() => onOpenWorkspace(linked)}
                      className={chipClass}
                    >
                      Open Workspace
                    </button>
                  )}
                </div>
              ))}
            </div>
          )}

          <div
            data-testid="link-host-fallback"
            className="border-t border-border/60 pt-2 space-y-1.5 text-[10px] text-text-secondary"
          >
            <button
              type="button"
              aria-expanded={fallbackExpanded}
              onClick={() => setFallbackExpanded((v) => !v)}
              className="text-[11px] text-text-secondary hover:text-text-primary transition-colors"
            >
              {fallbackExpanded
                ? "▾ Callback failed or only one direction succeeded?"
                : "▸ Callback failed or only one direction succeeded?"}
            </button>
            {fallbackExpanded && (
              <div className="rounded border border-border/70 bg-bg-primary p-2.5 space-y-1.5">
                <p>
                  Each direction is reported independently. If the target cannot call back to this computer, it prints
                  its canonical HTTPS address and a ready-to-copy <code className="text-text-primary">grid hosts add &lt;url&gt;</code>{" "}
                  command.
                </p>
                <p>
                  If only one direction succeeded, the completed side is preserved. Paste the target&apos;s printed
                  address into <strong>Add existing host</strong> — repeating setup preserves identities without
                  duplicates.
                </p>
                <div className="pt-0.5">
                  <button
                    type="button"
                    data-testid="link-host-fallback-add-btn"
                    onClick={onSwitchToAdd}
                    className={chipClass}
                  >
                    Add from target&apos;s address
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>
      ) : (
        <div
          data-testid="link-host-tailscale-gate"
          className="rounded border border-border/70 bg-bg-primary p-3 space-y-2.5"
        >
          {localDaemon && !localDaemon.installed ? (
            <>
              <p className="text-xs text-text-primary font-medium">
                Install local gridd to receive automatic host links
              </p>
              <p className="text-[11px] text-text-secondary">
                Link new host needs a local HTTPS endpoint on this computer so the new machine can call back. You can
                still use <strong>Add existing host</strong> right now for any reachable HTTPS host.
              </p>
              <div className="flex flex-wrap items-center gap-2">
                <code className="rounded border border-border px-2 py-1 font-mono text-[11px] text-text-primary">
                  {LOCAL_GRIDD_INSTALL_COMMAND}
                </code>
                <CopyValueButton value={LOCAL_GRIDD_INSTALL_COMMAND} label="Copy install command" />
              </div>
            </>
          ) : localDaemon && localDaemon.state === "stopped" ? (
            <>
              <p className="text-xs text-text-primary font-medium">
                Start local gridd to generate a Link new host command
              </p>
              <p className="text-[11px] text-text-secondary">
                Local gridd is stopped on this computer. Start it to bring up this computer&apos;s HTTPS callback
                endpoint, or use <strong>Add existing host</strong> for a host that already has an HTTPS address.
              </p>
              {onStartLocalDaemon && (
                <button
                  type="button"
                  data-testid="link-host-start-gridd"
                  disabled={localDaemonBusy}
                  onClick={() => void onStartLocalDaemon()}
                  className={chipClass}
                >
                  {localDaemonBusy ? "Starting…" : "Start local server"}
                </button>
              )}
            </>
          ) : localDaemon && localDaemon.state === "wedged" ? (
            <>
              <p className="text-xs text-text-primary font-medium">
                Local gridd is not responding
              </p>
              <p className="text-[11px] text-text-secondary">
                Restart local gridd before linking a new host, or use <strong>Add existing host</strong> instead.
              </p>
              {onRestartLocalDaemon && (
                <button
                  type="button"
                  disabled={localDaemonBusy}
                  onClick={() => void onRestartLocalDaemon()}
                  className={chipClass}
                >
                  {localDaemonBusy ? "Restarting…" : "Restart local server"}
                </button>
              )}
            </>
          ) : localTailscaleStatus?.state === "waiting_cert" ? (
            <>
              <p className="text-xs text-text-primary font-medium">
                Waiting for HTTPS certificate on this computer
              </p>
              <p className="text-[11px] text-text-secondary">
                This computer can reach other hosts now, but cannot receive automatic callbacks until Tailscale finishes
                issuing its HTTPS certificate. You can use <strong>Add existing host</strong> immediately.
              </p>
            </>
          ) : localTailscaleStatus?.state === "needs_login" ? (
            <>
              <p className="text-xs text-text-primary font-medium">
                Finish Tailscale sign-in on this computer
              </p>
              <p className="text-[11px] text-text-secondary">
                Sign in to Tailscale (and complete any device approval and HTTPS cert issuance) so this computer can
                receive automatic host links.
              </p>
              {authUrl && (
                <div className="flex flex-wrap items-center gap-2">
                  <a href={authUrl} target="_blank" rel="noopener noreferrer" className={chipClass}>
                    Sign in to Tailscale ↗
                  </a>
                  <CopyValueButton value={authUrl} label="Copy sign-in URL" />
                </div>
              )}
            </>
          ) : localTailscaleStatus?.state === "needs_approval" ? (
            <>
              <p className="text-xs text-text-primary font-medium">
                Waiting for Tailscale device approval
              </p>
              <p className="text-[11px] text-text-secondary">
                Approve this computer in Tailscale admin. Once approved and its HTTPS certificate is ready, the link
                command will appear here automatically.
              </p>
              <a href={docsUrl ?? ADMIN_MACHINES_URL} target="_blank" rel="noopener noreferrer" className={chipClass}>
                Open admin machines ↗
              </a>
            </>
          ) : localTailscaleStatus?.state === "tailnet_lock" ? (
            <>
              <p className="text-xs text-text-primary font-medium">
                Tailnet Lock signing required
              </p>
              <p className="text-[11px] text-text-secondary">
                Sign this computer from a trusted Tailscale device so it can publish an HTTPS address.
              </p>
              {localTailscaleStatus.lockCommand && (
                <div className="flex flex-wrap items-center gap-2">
                  <code className="text-[11px] text-text-primary break-all">{localTailscaleStatus.lockCommand}</code>
                  <CopyValueButton value={localTailscaleStatus.lockCommand} label="Copy lock command" />
                </div>
              )}
            </>
          ) : localTailscaleStatus?.state === "error" ? (
            <>
              <p className="text-xs text-signal-red">
                {localTailscaleStatus.error || "Tailscale encountered an error on this computer."}
              </p>
              {localTailscaleStatus.hint && (
                <p className="text-[11px] text-text-secondary">{localTailscaleStatus.hint}</p>
              )}
              {onRetryLocalTailscale && (
                <button
                  type="button"
                  disabled={retrying}
                  onClick={() => void handleRetry()}
                  className={chipClass}
                >
                  {retrying ? "Retrying…" : "Retry Tailscale"}
                </button>
              )}
            </>
          ) : canEnableTailscaleOnTarget ? (
            tailscaleEnabled ? (
              <p className="text-xs text-text-secondary">
                Finish setting up Grid Tailscale under <strong>This computer</strong> above to generate a Link new host
                command.
              </p>
            ) : (
              <>
                <p className="text-xs text-text-secondary">
                  Enable Grid Tailscale on this computer to get a reachable HTTPS address for Link new host.
                </p>
                {onEnableTailscale && (
                  <button
                    type="button"
                    data-testid="link-host-enable-tailscale"
                    disabled={enablingTailscale}
                    onClick={() => void handleEnable()}
                    className={chipClass}
                  >
                    {enablingTailscale ? "Enabling…" : "Enable Tailscale"}
                  </button>
                )}
              </>
            )
          ) : (
            <p className="text-xs text-text-secondary">
              Link new host requires an active HTTPS endpoint on this computer. Enable Grid Tailscale under{" "}
              <strong>This computer</strong> above, or add a host directly with <strong>Add existing host</strong>.
            </p>
          )}
          <TextSettingError error={enableError} />
          <div className="flex flex-wrap items-center gap-2 pt-0.5">
            <button
              type="button"
              data-testid="link-host-switch-to-add"
              onClick={onSwitchToAdd}
              className={chipClass}
            >
              Add existing host
            </button>
            <button type="button" onClick={onCancel} className={chipClass}>
              Close
            </button>
          </div>
        </div>
      )}
    </div>
  );
}

function ReachabilityDot({ check, checking }: { check?: HostCheckResult; checking: boolean }) {
  if (!check && checking) {
    return (
      <span
        aria-label="Checking reachability"
        title="Checking reachability"
        className="inline-block h-2 w-2 shrink-0 rounded-full bg-text-secondary/60"
      />
    );
  }
  if (!check) {
    return (
      <span
        aria-label="Reachability unchecked"
        title="Unchecked"
        className="inline-block h-2 w-2 shrink-0 rounded-full bg-text-secondary/35"
      />
    );
  }
  if (check.reachable) {
    return (
      <span
        aria-label="Reachable"
        title={check.latencyMs !== undefined ? `Reachable (${check.latencyMs} ms)` : "Reachable"}
        className="inline-block h-2 w-2 shrink-0 rounded-full bg-accent-green"
      />
    );
  }
  return (
    <span
      aria-label="Unreachable"
      title={check.error || "Unreachable"}
      className="inline-block h-2 w-2 shrink-0 rounded-full bg-signal-red"
    />
  );
}

function OtherHostRow({
  item,
  surface,
  checking,
  showReachability,
  selfInstanceName,
  selfHostname,
  controlledEditOpen,
  onControlledEditOpenChange,
  onOpenWorkspace,
  onSelectSelfColor,
  onRenameSelf,
  onUpdatedBrowserHost,
  onRemovedBrowserHost,
  onShellHostsRefresh,
}: {
  item: OtherHostItem;
  surface: "shell" | "browser";
  checking: boolean;
  showReachability: boolean;
  selfInstanceName?: string | null;
  selfHostname?: string;
  controlledEditOpen?: boolean;
  onControlledEditOpenChange?: (open: boolean) => void;
  onOpenWorkspace?: (host: OtherHostItem) => void;
  onSelectSelfColor?: (color: string | null) => void;
  onRenameSelf?: (id: string, nextInstanceName: string | null) => Promise<void>;
  onUpdatedBrowserHost: () => Promise<void>;
  onRemovedBrowserHost: () => Promise<void>;
  onShellHostsRefresh: () => Promise<void>;
}) {
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [busy, setBusy] = useState(false);
  const [updatingUrl, setUpdatingUrl] = useState(false);
  const [rowError, setRowError] = useState("");
  const [swatchOpen, setSwatchOpen] = useState(false);
  const [localEditOpen, setLocalEditOpen] = useState(false);
  const safeOpenUrl = safeHttpUrl(item.url);
  const isSelf = item.isSelf === true;
  const editOpen =
    isSelf && controlledEditOpen !== undefined ? controlledEditOpen : localEditOpen;
  const setEditOpen = (open: boolean) => {
    if (isSelf && controlledEditOpen !== undefined && onControlledEditOpenChange) {
      onControlledEditOpenChange(open);
    } else {
      setLocalEditOpen(open);
    }
  };

  const useShellHosts = surface === "shell" && canUseShellHosts();
  const canDirectShellRemove =
    surface === "shell" && (useShellHosts || canConfirmedRemoveShellHost());
  const canAnyShellRemove = surface === "shell" && (canDirectShellRemove || canRemoveShellHost());
  const showRemove = surface === "browser" ? !isSelf : canAnyShellRemove;
  const driftCanonicalUrl =
    !isSelf && item.check?.drift && item.check.canonicalUrl && item.check.canonicalUrl !== item.url
      ? item.check.canonicalUrl
      : null;
  const canUseDriftUrl =
    surface === "browser" ? true : canSetShellHostEntryUrl();
  const canEditShellUrl = canSetShellHostEntryUrl() || canSetShellHostUrl();

  const executeRemove = async () => {
    setBusy(true);
    setRowError("");
    try {
      if (surface === "shell") {
        const ok = useShellHosts
          ? await removeShellHostEntry(item.id)
          : canDirectShellRemove
            ? await confirmedRemoveShellHost(item.id)
            : await removeShellHost(item.id);
        if (!ok) {
          setRowError("Could not remove host");
          return;
        }
        await onShellHostsRefresh();
      } else {
        await removeHost(item.name);
        await onRemovedBrowserHost();
      }
      setConfirmRemove(false);
    } catch (err: unknown) {
      setRowError(err instanceof Error && err.message ? err.message : "Remove failed");
    } finally {
      setBusy(false);
    }
  };

  const executeUseDriftUrl = async (nextUrl: string) => {
    setUpdatingUrl(true);
    setRowError("");
    try {
      if (surface === "shell") {
        const res = await setShellHostEntryUrl(item.id, nextUrl);
        if (!res.ok) {
          setRowError(res.error);
          return;
        }
        await onShellHostsRefresh();
      } else {
        await updateHostUrl({ name: item.name, url: nextUrl });
        await onUpdatedBrowserHost();
      }
    } catch (err: unknown) {
      setRowError(err instanceof Error && err.message ? err.message : "Failed to update URL");
    } finally {
      setUpdatingUrl(false);
    }
  };

  const handleSaveEdit = async ({
    name,
    url,
  }: {
    name: string;
    url: string;
  }): Promise<string | null> => {
    const trimmedUrl = url.trim();
    const canEditUrl = isSelf ? surface === "shell" && canEditShellUrl : surface === "browser" || canEditShellUrl;
    let nextOrigin = item.url;
    const urlChanged = canEditUrl && trimmedUrl !== "" && trimmedUrl !== item.url;
    if (urlChanged) {
      let normalized: string | null = null;
      try {
        normalized = normalizeAddHostAddress(trimmedUrl);
      } catch {
        normalized = reduceOrigin(trimmedUrl);
      }
      if (normalized === null) return INVALID_HOST_URL_MESSAGE;
      nextOrigin = normalized;
    }

    if (isSelf) {
      const trimmedName = name.trim();
      const prevName = selfInstanceName ?? "";
      const nameChanged = trimmedName !== prevName;
      if (urlChanged && surface === "shell") {
        if (canSetShellHostEntryUrl()) {
          const res = await setShellHostEntryUrl(item.id, nextOrigin);
          if (!res.ok) return res.error;
        } else {
          const ok = await setShellHostUrl(item.id, nextOrigin);
          if (!ok) return "Failed to update URL";
        }
      }
      if (nameChanged && onRenameSelf) {
        await onRenameSelf(item.id, trimmedName === "" ? null : trimmedName);
      }
      if ((urlChanged || nameChanged) && surface === "shell") {
        await onShellHostsRefresh();
      }
      setEditOpen(false);
      return null;
    }

    if (!urlChanged) {
      setEditOpen(false);
      return null;
    }
    try {
      if (surface === "shell") {
        if (canSetShellHostEntryUrl()) {
          const res = await setShellHostEntryUrl(item.id, nextOrigin);
          if (!res.ok) return res.error;
        } else {
          const ok = await setShellHostUrl(item.id, nextOrigin);
          if (!ok) return "Failed to update URL";
        }
        await onShellHostsRefresh();
      } else {
        await updateHostUrl({ name: item.name, url: nextOrigin });
        await onUpdatedBrowserHost();
      }
      setEditOpen(false);
      return null;
    } catch (err: unknown) {
      return err instanceof Error && err.message ? err.message : "Failed to update URL";
    }
  };

  return (
    <div
      data-testid={isSelf ? "self-host-row" : `other-host-row-${item.name}`}
      data-host-self={isSelf ? "true" : undefined}
      className={`rounded border px-3 py-2 space-y-1.5 ${
        isSelf ? "border-accent-green/45 bg-bg-card" : "border-border/70 bg-bg-card"
      }`}
    >
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
        <div className="flex min-w-0 flex-1 items-start gap-2.5">
          <div className="relative flex items-center gap-1.5 pt-0.5">
            {isSelf ? (
              <>
                <button
                  type="button"
                  aria-label="Change host color"
                  aria-expanded={swatchOpen}
                  data-testid="self-host-color-square"
                  data-host-swatch-trigger="self"
                  onClick={() => setSwatchOpen((v) => !v)}
                  className="inline-flex items-center justify-center rounded-[3px] focus-visible:outline-2 focus-visible:outline-accent-green"
                >
                  <HostColorSquare color={item.accentColor} />
                </button>
                {swatchOpen && (
                  <div className="absolute left-0 top-full z-50 mt-1.5">
                    <HostSwatchPopover
                      selectedColor={item.accentColor}
                      onSelect={(next) => onSelectSelfColor?.(next)}
                      onClose={() => setSwatchOpen(false)}
                      dismissIgnoreSelector='[data-host-swatch-trigger="self"]'
                    />
                  </div>
                )}
              </>
            ) : (
              <HostColorSquare color={item.accentColor} />
            )}
            {showReachability && <ReachabilityDot check={item.check} checking={checking} />}
          </div>
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-xs font-medium text-text-primary break-words">{item.name}</span>
              {isSelf && (
                <span className="rounded border border-accent-green/50 bg-accent-green/10 px-1.5 py-px text-[9px] uppercase tracking-wide text-accent-green">
                  VIEWING
                </span>
              )}
              {item.verified === false && (
                <span
                  data-testid={`host-unverified-badge-${item.name}`}
                  className="rounded border border-signal-yellow/50 bg-signal-yellow/10 px-1.5 py-px text-[9px] uppercase tracking-wide text-signal-yellow"
                >
                  Unverified
                </span>
              )}
              {item.isDefault && (
                <span className="rounded border border-border px-1.5 py-px text-[9px] uppercase tracking-wide text-text-secondary">
                  CLI default
                </span>
              )}
              <span className="rounded border border-border px-1.5 py-px text-[9px] uppercase tracking-wide text-text-secondary">
                {item.transport}
              </span>
            </div>
            <code className="block text-[11px] text-text-secondary break-all">
              {item.url}
            </code>
            {item.check && !item.check.reachable && !item.check.idConflict && (
              <p
                data-testid={`host-offline-reason-${item.name}`}
                className="text-[10px] text-text-secondary break-words"
              >
                {item.check.failureClass === "remote_peer_unreachable"
                  ? `Host offline or unreachable (${item.check.error || "no response"})`
                  : item.check.error || "Disconnected"}
              </p>
            )}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-1.5 max-w-full">
          {!isSelf &&
            (surface === "browser" ? (
              safeOpenUrl && (
                <a
                  href={safeOpenUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className={chipClass}
                >
                  Open Workspace
                </a>
              )
            ) : (
              <button
                type="button"
                className={chipClass}
                onClick={() => {
                  setRowError("");
                  if (onOpenWorkspace) {
                    onOpenWorkspace(item);
                    return;
                  }
                  const switchPromise = useShellHosts
                    ? switchShellHostEntry(item.id)
                    : switchShellServer(item.id);
                  void switchPromise.then((ok) => {
                    if (!ok) setRowError("Host switch failed");
                  });
                }}
              >
                Open Workspace
              </button>
            ))}
          {isSelf ? (
            <button
              type="button"
              className={chipClass}
              onClick={() => setEditOpen(true)}
            >
              Edit
            </button>
          ) : (
            (surface === "browser" || canEditShellUrl) && (
              <button
                type="button"
                className={chipClass}
                onClick={() => setEditOpen(true)}
              >
                Edit URL
              </button>
            )
          )}
          <CopyValueButton value={item.url} label={`Copy address for ${item.name}`} text="Copy address" />
          {showRemove && !confirmRemove && (
            <button
              type="button"
              disabled={busy || updatingUrl}
              className={chipClass}
              onClick={() => {
                if (surface === "shell" && !canDirectShellRemove) {
                  void executeRemove();
                } else {
                  setConfirmRemove(true);
                }
              }}
            >
              Remove
            </button>
          )}
        </div>
      </div>

      {editOpen && (
        <HostFormDialog
          mode="edit"
          title={isSelf ? "Edit host" : "Edit host URL"}
          initialName={isSelf ? (selfInstanceName ?? "") : item.name}
          initialUrl={item.url}
          nameEditable={isSelf}
          namePlaceholder={isSelf ? (selfHostname || item.name) : undefined}
          nameHint={
            isSelf
              ? "Owned by this host. Empty uses the hostname."
              : `Owned by ${item.name} — open that host to rename or recolor it.`
          }
          urlEnabled={isSelf ? surface === "shell" && canEditShellUrl : surface === "browser" || canEditShellUrl}
          urlDisabledHint={isSelf && surface === "browser" ? "Current browser origin" : undefined}
          submitLabel="Save"
          onSubmit={handleSaveEdit}
          onCancel={() => setEditOpen(false)}
        />
      )}

      {confirmRemove && (
        <div className="flex flex-wrap items-center gap-2 pt-1 text-xs">
          <span className="text-text-secondary">Remove {item.name}?</span>
          <button
            type="button"
            disabled={busy}
            onClick={() => setConfirmRemove(false)}
            className={controlClass({ variant: "confirm", className: "px-2.5 text-xs" })}
          >
            Cancel
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={() => void executeRemove()}
            className={controlClass({ variant: "confirm", danger: true, className: "px-2.5 text-xs" })}
          >
            {busy ? "Removing…" : "Confirm remove"}
          </button>
        </div>
      )}

      {item.check?.idConflict && (
        <div
          data-testid={`host-id-conflict-${item.name}`}
          role="alert"
          className="rounded border border-signal-red/60 bg-bg-primary p-2 space-y-1.5 text-[10px] text-signal-red break-all"
        >
          <p>
            Host ID mismatch: expected <code>{item.check.idConflict.expectedHostId ?? "unknown"}</code>, reported{" "}
            <code>{item.check.idConflict.reportedHostId}</code>. Connection stopped so work is not sent to the wrong
            Workspace.
          </p>
          {surface === "shell" && item.check.idConflict.reason === "mismatch" && (
            <button
              type="button"
              disabled={busy || updatingUrl}
              onClick={() => {
                setBusy(true);
                setRowError("");
                void replaceShellHostIdentity(item.id)
                  .then(async (res) => {
                    if (!res.ok) {
                      setRowError(res.error);
                      return;
                    }
                    await onShellHostsRefresh();
                  })
                  .finally(() => setBusy(false));
              }}
              className={chipClass}
            >
              {busy ? "Replacing…" : "Confirm replacement"}
            </button>
          )}
        </div>
      )}

      {driftCanonicalUrl && (
        <div
          data-testid={`host-drift-${item.name}`}
          className="flex flex-wrap items-center gap-2 text-[10px] text-signal-yellow break-all"
        >
          <span>
            Canonical URL: <code>{driftCanonicalUrl}</code>
          </span>
          {canUseDriftUrl && (
            <button
              type="button"
              disabled={updatingUrl || busy}
              onClick={() => void executeUseDriftUrl(driftCanonicalUrl)}
              className={chipClass}
            >
              {updatingUrl ? "Updating…" : "Use this URL"}
            </button>
          )}
        </div>
      )}
      <TextSettingError error={rowError} />
    </div>
  );
}

export function SettingsRemoteOtherHosts({
  scope,
  surface,
  hosts,
  retiredSshHosts = [],
  legacyReviews = [],
  loading,
  listError,
  checking,
  canCheckReachability,
  linkTargetCanonicalUrl = "",
  canReceiveLinks = false,
  localCanReachHosts = true,
  localTailscaleStatus = null,
  localDaemon = null,
  localDaemonBusy = false,
  localOutage = null,
  canEnableTailscaleOnTarget = true,
  tailscaleEnabled = false,
  selfInstanceName,
  selfHostname,
  selfEditOpen,
  onSelfEditOpenChange,
  autoOpenAdd = false,
  autoOpenMode,
  arrival = 0,
  onEnableTailscale,
  onRetryLocalTailscale,
  onStartLocalDaemon,
  onRestartLocalDaemon,
  onSetupTailscaleRequested,
  onOpenWorkspace,
  onSelectSelfColor,
  onRenameSelf,
  onCheckAll,
  onAddedBrowserHost,
  onUpdatedBrowserHost,
  onRemovedBrowserHost,
  onShellHostsRefresh,
}: SettingsRemoteOtherHostsProps) {
  const effectiveAutoMode = autoOpenMode ?? (autoOpenAdd ? "add" : "none");
  const [openForm, setOpenForm] = useState<"none" | "url" | "link">(() =>
    effectiveAutoMode === "add" ? "url" : effectiveAutoMode === "link" ? "link" : "none",
  );
  const [addPrefill, setAddPrefill] = useState<{ url: string; name: string }>({ url: "", name: "" });
  const [addWarning, setAddWarning] = useState("");
  const [lastAddedHost, setLastAddedHost] = useState<OtherHostItem | null>(null);
  const showReachability = canCheckReachability ?? surface === "browser";
  const hasCheckTargets =
    surface === "shell" ? hosts.length > 0 : hosts.some((h) => !h.isSelf);

  useEffect(() => {
    if (effectiveAutoMode === "add") {
      setOpenForm("url");
      setAddWarning("");
      setLastAddedHost(null);
    } else if (effectiveAutoMode === "link") {
      setOpenForm("link");
      setAddWarning("");
      setLastAddedHost(null);
    }
  }, [effectiveAutoMode, arrival]);

  const handleLocalOutageAction = () => {
    if (!localOutage) return;
    switch (localOutage.action) {
      case "start_gridd":
        void onStartLocalDaemon?.();
        break;
      case "restart_gridd":
        void onRestartLocalDaemon?.();
        break;
      case "enable_tailscale":
        void onEnableTailscale?.();
        break;
      case "setup_tailscale":
        onSetupTailscaleRequested?.();
        break;
      case "retry":
        onCheckAll();
        break;
      default:
        break;
    }
  };

  return (
    <SettingsTopic
      label="Other hosts"
      anchor={SETTINGS_PLACES.hostsList}
    >
      <ScopeRow scope={scope} className="py-2.5 space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <p className="text-[10px] text-text-secondary">
            Remote Grid hosts registered on this computer
          </p>
          <div className="flex flex-wrap items-center gap-1.5">
            {showReachability && hasCheckTargets && (
              <button
                type="button"
                disabled={checking}
                onClick={onCheckAll}
                className={chipClass}
              >
                {checking ? "Checking…" : "Check reachability"}
              </button>
            )}
            {openForm === "none" && (
              <>
                <button
                  type="button"
                  data-testid="other-hosts-link-btn"
                  onClick={() => {
                    setOpenForm("link");
                    setAddWarning("");
                    setLastAddedHost(null);
                  }}
                  className={chipClass}
                >
                  Link new host
                </button>
                <button
                  type="button"
                  data-testid="other-hosts-add-btn"
                  onClick={() => {
                    setAddPrefill({ url: "", name: "" });
                    setOpenForm("url");
                    setAddWarning("");
                    setLastAddedHost(null);
                  }}
                  className={chipClass}
                >
                  Add existing host
                </button>
              </>
            )}
          </div>
        </div>

        {localOutage && (
          <div
            role="status"
            data-testid="local-tailnet-outage-banner"
            data-outage-kind={localOutage.kind}
            className="rounded border border-signal-yellow/60 bg-bg-card p-2.5 space-y-1.5 text-xs"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <strong className="text-text-primary">{localOutage.headline}</strong>
              {localOutage.action === "install_gridd" ? (
                <CopyValueButton
                  value={LOCAL_GRIDD_INSTALL_COMMAND}
                  label="Copy install command"
                  text={localOutage.actionLabel}
                />
              ) : (
                <button
                  type="button"
                  data-testid="local-outage-action-btn"
                  disabled={localDaemonBusy}
                  onClick={handleLocalOutageAction}
                  className={chipClass}
                >
                  {localOutage.actionLabel}
                </button>
              )}
            </div>
            <p className="text-[10px] text-text-secondary">{localOutage.detail}</p>
          </div>
        )}

        {openForm === "url" && (
          <AddHostForm
            surface={surface}
            existingHosts={hosts}
            localCanReachHosts={localCanReachHosts}
            initialUrl={addPrefill.url}
            initialName={addPrefill.name}
            onSetupTailscale={() => {
              setOpenForm("none");
              if (onSetupTailscaleRequested) onSetupTailscaleRequested();
              else void onEnableTailscale?.();
            }}
            onOpenWorkspace={onOpenWorkspace}
            onCancel={() => {
              setOpenForm("none");
              setAddPrefill({ url: "", name: "" });
            }}
            onSavedBrowser={async (warning, savedHost) => {
              setAddWarning(warning);
              if (savedHost) setLastAddedHost(savedHost);
              await onAddedBrowserHost(warning);
            }}
            onSavedShell={async (warning, savedHost) => {
              setAddWarning(warning);
              if (savedHost) setLastAddedHost(savedHost);
              await onShellHostsRefresh();
            }}
          />
        )}

        {openForm === "link" && (
          <LinkHostPanel
            hosts={hosts}
            checking={checking}
            linkTargetCanonicalUrl={linkTargetCanonicalUrl}
            canReceiveLinks={canReceiveLinks}
            localTailscaleStatus={localTailscaleStatus}
            localDaemon={localDaemon}
            localDaemonBusy={localDaemonBusy}
            canEnableTailscaleOnTarget={canEnableTailscaleOnTarget}
            tailscaleEnabled={tailscaleEnabled}
            onEnableTailscale={onEnableTailscale}
            onRetryLocalTailscale={onRetryLocalTailscale}
            onStartLocalDaemon={onStartLocalDaemon}
            onRestartLocalDaemon={onRestartLocalDaemon}
            onSwitchToAdd={() => {
              setAddPrefill({ url: "", name: "" });
              setOpenForm("url");
              setAddWarning("");
            }}
            onOpenWorkspace={onOpenWorkspace}
            onCheckAll={onCheckAll}
            onCancel={() => setOpenForm("none")}
          />
        )}

        {lastAddedHost && openForm === "none" && (
          <div
            role="status"
            data-testid="add-host-saved-banner"
            className="flex flex-wrap items-center justify-between gap-2 rounded border border-accent-green/45 bg-bg-card px-2.5 py-2 text-xs"
          >
            <span className="text-text-secondary">
              Saved <strong className="text-text-primary">{lastAddedHost.name}</strong> (
              <code className="text-text-primary">{lastAddedHost.url}</code>).
            </span>
            {onOpenWorkspace && (
              <button
                type="button"
                data-testid="add-host-saved-open"
                onClick={() => onOpenWorkspace(lastAddedHost)}
                className={chipClass}
              >
                Open Workspace
              </button>
            )}
          </div>
        )}

        {addWarning && (
          <p role="status" className="text-[10px] text-signal-yellow">
            {addWarning}
          </p>
        )}

        {retiredSshHosts.length > 0 && (
          <div
            data-testid="settings-retired-ssh-notice"
            className="rounded border border-border bg-bg-card p-2.5 space-y-2 text-xs"
          >
            <p className="text-[11px] font-medium text-text-primary">
              Legacy tunnel host entries need an HTTPS address
            </p>
            <p className="text-[10px] text-text-secondary">
              Add each former host&apos;s HTTPS address (run <code>grid whoami</code> on that host).
            </p>
            <div className="space-y-1.5">
              {retiredSshHosts.map((notice) => (
                <div
                  key={notice.target}
                  className="flex flex-wrap items-center justify-between gap-2 rounded border border-border/70 bg-bg-primary px-2.5 py-1.5"
                >
                  <div className="min-w-0">
                    <div className="font-medium text-text-primary">{notice.name}</div>
                    <div className="text-[10px] text-text-secondary">
                      Former target: <code>{notice.target}</code>
                      {notice.suggestedUrl ? ` · ${notice.suggestedUrl}` : ""}
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => {
                        setAddPrefill({ url: notice.suggestedUrl ?? "", name: notice.name });
                        setOpenForm("url");
                        setAddWarning("");
                      }}
                      className={chipClass}
                    >
                      Add HTTPS address
                    </button>
                    <button
                      type="button"
                      onClick={() => {
                        void dismissShellRetiredSshHost(notice.target).then(() =>
                          onShellHostsRefresh(),
                        );
                      }}
                      className={chipClass}
                    >
                      Dismiss
                    </button>
                  </div>
                </div>
              ))}
            </div>
          </div>
        )}

        {legacyReviews.length > 0 && (
          <div
            data-testid="settings-legacy-reviews"
            className="rounded border border-border bg-bg-card p-2.5 space-y-1 text-[10px] text-signal-yellow"
          >
            {legacyReviews.map((note, idx) => (
              <p key={idx}>{note}</p>
            ))}
          </div>
        )}

        {listError && <TextSettingError error={listError} />}

        {loading && hosts.length === 0 ? (
          <p className="text-xs text-text-secondary">Loading hosts…</p>
        ) : hosts.length === 0 ? (
          <p className="text-xs text-text-secondary">No other hosts registered yet.</p>
        ) : (
          <div className="space-y-2">
            {hosts.map((item) => (
              <OtherHostRow
                key={item.id}
                item={item}
                surface={surface}
                checking={checking}
                showReachability={showReachability}
                selfInstanceName={selfInstanceName}
                selfHostname={selfHostname}
                controlledEditOpen={item.isSelf ? selfEditOpen : undefined}
                onControlledEditOpenChange={item.isSelf ? onSelfEditOpenChange : undefined}
                onOpenWorkspace={onOpenWorkspace}
                onSelectSelfColor={onSelectSelfColor}
                onRenameSelf={onRenameSelf}
                onRemovedBrowserHost={onRemovedBrowserHost}
                onUpdatedBrowserHost={onUpdatedBrowserHost}
                onShellHostsRefresh={onShellHostsRefresh}
              />
            ))}
          </div>
        )}
      </ScopeRow>
    </SettingsTopic>
  );
}
