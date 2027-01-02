/**
 * Ephemeral client-local Welcome / Get Started tab (`client:welcome`).
 *
 * Three non-blocking states rendered inside the live Grid stage while keeping
 * `GridV2Sidebar`, `GridV2Footer`, and Settings immediately usable:
 * - State A (`autostart`): Local supervised `gridd` auto-starting on launch
 *   (boot progress card; diagnostics + `Retry` only if auto-start fails).
 * - State B (`zero-hosts`): Zero hosts / client-only desktop — two balanced
 *   cards (*Work on this computer* + *Connect a remote host*), zero internal
 *   daemon jargon, and no `Open link in Grid` hero button.
 * - State C (`connected`): Connected host with 0 Pages (or opened on demand) —
 *   action-oriented Get Started cards (*New Terminal or Agent*, *Open a Repo*,
 *   *Open a Linear Plan*, *Link Another Machine*) plus essential shortcuts;
 *   closable anytime and automatically yields when the user opens a Tab.
 */

import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import type { HealthResponse } from "@/api/client";
import { safeHttpUrl } from "@/api/client";
import { Control } from "@/components/control";
import { CopyValueButton } from "@/components/settings-all-panel";
import { HostColorSquare } from "@/components/settings-remote-other-hosts";
import {
  TailscaleCapabilitiesStrip,
  TailscaleProgressStrip,
} from "@/components/settings-remote-this-host";
import { useOptionalClientTabs } from "@/contexts/client-tabs-context";
import { useOptionalGridV2Workspace } from "@/contexts/grid-v2-workspace-context";
import { usePlanQueue } from "@/contexts/plan-context";
import { useSettingsDialog } from "@/contexts/settings-dialog-context";
import { useKeybindings } from "@/hooks/use-keybindings";
import { useHostConnection, type HostConnection } from "@/lib/host-connection";
import { shortHostLabel } from "@/lib/host-label";
import {
  buildLinkHostCommand,
  isLoopbackOrigin,
  isTailnetHostAddress,
  LOCAL_GRIDD_INSTALL_COMMAND,
  normalizeAddHostAddress,
} from "@/lib/host-workflows";
import { chordHintFor } from "@/lib/keybindings";
import {
  SETTINGS_PLACES,
  serializeSettingsAddress,
} from "@/lib/settings-address";
import {
  addShellHostDirect,
  addShellHostEntry,
  canAddShellHostDirect,
  canControlShellLocalDaemon,
  canQueryShellLocalTailnet,
  canUseShellHosts,
  dismissShellRetiredSshHost,
  getShellLocalDaemonLifecycle,
  getShellLocalDaemonStatus,
  getShellLocalTailnetStatus,
  listShellHostsEnvelope,
  onShellHostsChanged,
  onShellLocalDaemonLifecycle,
  probeShellHost,
  restartShellLocalDaemon,
  retryShellLocalTailnet,
  setShellLocalTailnetEnabled,
  startShellLocalDaemon,
  stopShellLocalDaemon,
  switchShellHostEntry,
  type RetiredSshHostNotice,
  type ShellLocalDaemonLifecycleEvent,
  type ShellLocalDaemonStatus,
  type ShellServer,
} from "@/lib/shell";
import type { TailscaleSignal } from "@/lib/tailscale-signal";
import { requestWorkspaceLauncher } from "@/lib/workspace-launcher";

const PROBE_DEBOUNCE_MS = 300;
const ADMIN_MACHINES_URL = "https://login.tailscale.com/admin/machines";

export type WelcomeTabState = "autostart" | "zero-hosts" | "connected";

export interface WelcomeTabProps {
  /** Override active host connection (defaults to `useHostConnection()`). */
  hostConn?: HostConnection;
  /** Connected host display name for State C. */
  connectedHostName?: string | null;
  /** Explicit override for whether a connected host is available. */
  connected?: boolean;
  /** Action callbacks for State C (wired by `GridV2ShellEntry` / `GridV2ClientTabBody`). */
  onNewTerminal?: () => void;
  onOpenRepo?: () => void;
  onOpenPlan?: () => void;
  onLinkMachine?: () => void;
  onOpenSettings?: (section?: string) => void;
}

export function WelcomeTab({
  hostConn: hostConnProp,
  connectedHostName: connectedHostNameProp,
  connected: connectedProp,
  onNewTerminal,
  onOpenRepo,
  onOpenPlan,
  onLinkMachine,
  onOpenSettings,
}: WelcomeTabProps) {
  const ctxHostConn = useHostConnection();
  const hostConn = hostConnProp ?? ctxHostConn;
  const wsCtx = useOptionalGridV2Workspace();
  const clientTabs = useOptionalClientTabs();
  const planQueue = usePlanQueue();
  const { openSettings } = useSettingsDialog();
  const { bindings, host: keybindingHost } = useKeybindings();

  const activeHostEntry = useMemo(() => {
    if (!wsCtx) return undefined;
    return wsCtx.hosts.find((h) => h.hostKey === wsCtx.hostKey) ?? wsCtx.hosts[0];
  }, [wsCtx]);

  const isConnected = useMemo(() => {
    if (connectedProp !== undefined) return connectedProp;
    if (wsCtx) {
      if (wsCtx.hosts.length === 0) return false;
      return Boolean(activeHostEntry?.available);
    }
    return hostConn.status === "connected";
  }, [connectedProp, wsCtx, activeHostEntry?.available, hostConn.status]);

  const connectedHostName =
    connectedHostNameProp ??
    activeHostEntry?.name ??
    hostConn.name ??
    (isConnected ? "this host" : null);

  // Shell host & local daemon state (used in States A and B)
  const [savedHosts, setSavedHosts] = useState<ShellServer[]>([]);
  const [retiredSshHosts, setRetiredSshHosts] = useState<RetiredSshHostNotice[]>([]);
  const [yamlError, setYamlError] = useState<string | null>(null);
  const [localDaemon, setLocalDaemon] = useState<ShellLocalDaemonStatus | null>(null);
  const [localLifecycle, setLocalLifecycle] =
    useState<ShellLocalDaemonLifecycleEvent | null>(null);
  const [localTailscale, setLocalTailscale] = useState<TailscaleSignal | null>(null);
  const [localBusy, setLocalBusy] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);
  const [dismissedAutostart, setDismissedAutostart] = useState(false);

  // Add existing host + Link new host state (State B)
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
  const [repeatMatch, setRepeatMatch] = useState<ShellServer | null>(null);
  const [probeState, setProbeState] = useState<
    | { kind: "idle" }
    | { kind: "probing" }
    | { kind: "ok"; health: HealthResponse }
    | { kind: "unreachable" }
  >({ kind: "idle" });
  const [linkOpen, setLinkOpen] = useState(false);
  const [linkFallbackOpen, setLinkFallbackOpen] = useState(false);
  const initialLinkIdsRef = useRef<Set<string> | null>(null);
  const urlInputRef = useRef<HTMLInputElement | null>(null);

  const useShellHosts = canUseShellHosts();
  const canAddDirect = canAddShellHostDirect() || useShellHosts;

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
    if (isConnected) return;
    loadHosts();
    refreshLocalComputer();
  }, [isConnected, loadHosts, refreshLocalComputer]);

  useEffect(() => {
    if (isConnected) return;
    return onShellHostsChanged(() => {
      loadHosts();
      refreshLocalComputer();
    });
  }, [isConnected, loadHosts, refreshLocalComputer]);

  useEffect(() => {
    if (isConnected) return;
    const applyLifecycle = (ev: ShellLocalDaemonLifecycleEvent) => {
      setLocalLifecycle(ev);
      if (ev.phase === "starting") {
        setLocalError(null);
        setDismissedAutostart(false);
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
  }, [isConnected, loadHosts, refreshLocalComputer]);

  // Live debounced `/api/health` probe for Add existing host
  useEffect(() => {
    if (isConnected || !useShellHosts) {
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
  }, [isConnected, url, useShellHosts]);

  const localSavedHost = useMemo(
    () => savedHosts.find((h) => isLoopbackOrigin(h.url)) ?? null,
    [savedHosts],
  );
  const remoteSavedHosts = useMemo(
    () => savedHosts.filter((h) => !isLoopbackOrigin(h.url)),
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

  const newlyLinkedHosts = useMemo(() => {
    if (!linkOpen || !initialLinkIdsRef.current) return [];
    return remoteSavedHosts.filter(
      (h) =>
        !initialLinkIdsRef.current?.has(h.id.toLowerCase()) &&
        !initialLinkIdsRef.current?.has(h.url.toLowerCase()),
    );
  }, [linkOpen, remoteSavedHosts]);

  const handleOpenSettings = useCallback(
    (section: string = "general") => {
      if (onOpenSettings) {
        onOpenSettings(section);
        return;
      }
      if (clientTabs) {
        clientTabs.openClientTab({ kind: "settings", settingsSection: section });
        return;
      }
      openSettings(section === "general" ? SETTINGS_PLACES.general : SETTINGS_PLACES.hosts);
    },
    [clientTabs, onOpenSettings, openSettings],
  );

  const handleOpenLinkPanel = useCallback(() => {
    initialLinkIdsRef.current = new Set(
      remoteSavedHosts.flatMap((h) => [h.id.toLowerCase(), h.url.toLowerCase()]),
    );
    setLinkOpen(true);
  }, [remoteSavedHosts]);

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
      if (res.tailscale) setLocalTailscale(res.tailscale);
    } finally {
      setLocalBusy(false);
    }
  }, [localBusy]);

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
        const res = useShellHosts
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
    [loadHosts, name, savedHosts, submitting, url, useShellHosts],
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

  // State C action handlers
  const handleNewTerminal = useCallback(() => {
    if (onNewTerminal) {
      onNewTerminal();
      return;
    }
    if (clientTabs && !clientTabs.splitBeside) {
      clientTabs.focusClientTab(null);
    }
    if (wsCtx) {
      if (wsCtx.selectedPage) {
        void wsCtx.createFocusedTab(wsCtx.selectedPage.id, { kind: "terminal" }, { focus: true });
      } else {
        void wsCtx.createSoloPage({ kind: "terminal" }, { select: true });
      }
    }
  }, [clientTabs, onNewTerminal, wsCtx]);

  const handleOpenRepo = useCallback(() => {
    if (onOpenRepo) {
      onOpenRepo();
      return;
    }
    requestWorkspaceLauncher();
  }, [onOpenRepo]);

  const handleOpenPlan = useCallback(() => {
    if (onOpenPlan) {
      onOpenPlan();
      return;
    }
    planQueue?.openLinkPlanDialog?.();
  }, [onOpenPlan, planQueue]);

  const handleLinkMachine = useCallback(() => {
    if (onLinkMachine) {
      onLinkMachine();
      return;
    }
    handleOpenSettings(serializeSettingsAddress(SETTINGS_PLACES.linkHost));
  }, [handleOpenSettings, onLinkMachine]);

  const welcomeState: WelcomeTabState = useMemo(() => {
    if (isConnected) return "connected";
    if (
      !dismissedAutostart &&
      (localLifecycle?.phase === "starting" ||
        (localLifecycle?.phase === "failed" && localLifecycle.autoStart === true))
    ) {
      return "autostart";
    }
    return "zero-hosts";
  }, [dismissedAutostart, isConnected, localLifecycle?.autoStart, localLifecycle?.phase]);

  const shortcutHints = useMemo(() => {
    const plat = keybindingHost.platform;
    return [
      {
        id: "command-palette",
        label: "Command Palette",
        hint: chordHintFor("command-palette", bindings, plat) || "⌘ K",
      },
      {
        id: "create-window",
        label: "New Terminal Tab",
        hint: chordHintFor("create-window", bindings, plat) || "⌘ T",
      },
      {
        id: "create-server",
        label: "Open Repo / Workspace",
        hint: chordHintFor("create-server", bindings, plat) || "⌘ N",
      },
      {
        id: "kill-window",
        label: "Close Tab",
        hint: chordHintFor("kill-window", bindings, plat) || "⌘ W",
      },
      {
        id: "settings-open",
        label: "Settings",
        hint: chordHintFor("settings-open", bindings, plat) || "⌘ ,",
      },
      {
        id: "sidebar-toggle",
        label: "Toggle Sidebar",
        hint: chordHintFor("sidebar-toggle", bindings, plat) || "⌘ S",
      },
    ];
  }, [bindings, keybindingHost.platform]);

  const newTabShortcut =
    chordHintFor("create-window", bindings, keybindingHost.platform) || "⌘T";

  // State A — Auto-starting local gridd
  if (welcomeState === "autostart" && localLifecycle) {
    const isFailed = localLifecycle.phase === "failed";
    const diagnosticError =
      localError || localLifecycle.error || localDaemon?.summary || null;
    const diagnosticHint =
      localLifecycle.recoveryHint &&
      (!diagnosticError || !diagnosticError.includes(localLifecycle.recoveryHint))
        ? localLifecycle.recoveryHint
        : localDaemon?.recoveryHint &&
            (!diagnosticError || !diagnosticError.includes(localDaemon.recoveryHint))
          ? localDaemon.recoveryHint
          : null;

    return (
      <div
        data-testid="welcome-tab"
        data-welcome-state="autostart"
        className="flex-1 h-full min-h-0 overflow-y-auto bg-bg-primary p-4 sm:p-6 font-mono text-xs text-text-primary"
      >
        <div className="mx-auto max-w-xl space-y-4">
          <div
            data-testid="welcome-autostart-card"
            data-lifecycle-phase={localLifecycle.phase}
            className="rounded border border-border bg-bg-card p-5 space-y-3"
          >
            <div className="flex items-center gap-2.5">
              {!isFailed ? (
                <span
                  aria-hidden="true"
                  className="inline-block h-2.5 w-2.5 rounded-full bg-accent animate-pulse shrink-0"
                />
              ) : (
                <span
                  aria-hidden="true"
                  className="inline-block h-2.5 w-2.5 rounded-full bg-status-error shrink-0"
                />
              )}
              <h1
                data-testid="welcome-autostart-title"
                className="text-sm font-semibold text-text-primary"
              >
                {isFailed
                  ? "Local Grid server couldn't start"
                  : "Starting Grid on this computer…"}
              </h1>
            </div>

            {!isFailed ? (
              <p
                data-testid="welcome-autostart-status"
                className="text-xs text-text-secondary leading-relaxed"
              >
                Your local Grid workspace will connect automatically once startup finishes.
                The sidebar, Settings, and remote hosts remain usable right now.
              </p>
            ) : (
              <div
                role="alert"
                data-testid="welcome-autostart-diagnostics"
                className="rounded border border-status-error/50 bg-bg-primary p-3 space-y-1 text-xs"
              >
                <div className="whitespace-pre-line break-words text-status-error">
                  {diagnosticError || "Local Grid server did not respond before timing out."}
                </div>
                {diagnosticHint && (
                  <p className="break-words text-[11px] text-text-secondary">
                    {diagnosticHint}
                  </p>
                )}
              </div>
            )}

            <div className="flex flex-wrap gap-2 pt-1">
              {isFailed && (
                <Control
                  variant="chip"
                  data-testid="welcome-autostart-retry"
                  disabled={localBusy}
                  onClick={() => void handleLocalAction("start")}
                >
                  {localBusy ? "Retrying…" : "Retry"}
                </Control>
              )}
              <Control
                variant="chip"
                data-testid="welcome-autostart-remote"
                onClick={() => setDismissedAutostart(true)}
              >
                Connect a remote host
              </Control>
              <Control
                variant="chip"
                data-testid="welcome-autostart-settings"
                onClick={() => handleOpenSettings("general")}
              >
                Open Settings
              </Control>
            </div>
          </div>
        </div>
      </div>
    );
  }

  // State C — Connected host with 0 Pages (Get Started)
  if (welcomeState === "connected") {
    return (
      <div
        data-testid="welcome-tab"
        data-welcome-state="connected"
        className="flex-1 h-full min-h-0 overflow-y-auto bg-bg-primary p-4 sm:p-6 font-mono text-xs text-text-primary"
      >
        <div className="mx-auto max-w-2xl space-y-6">
          <div className="space-y-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <h1
                data-testid="welcome-get-started-title"
                className="text-base font-semibold text-text-primary"
              >
                Get started
              </h1>
              {connectedHostName && (
                <span
                  data-testid="welcome-connected-host-badge"
                  className="rounded border border-border bg-bg-card px-2 py-0.5 text-[11px] text-text-secondary"
                >
                  {connectedHostName}
                </span>
              )}
            </div>
            <p className="text-text-secondary leading-relaxed">
              Open a terminal, jump into a repo, track a Linear plan, or link another machine.
              This tab closes anytime and automatically yields when you open a Tab.
            </p>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <button
              type="button"
              data-testid="welcome-action-new-terminal"
              onClick={handleNewTerminal}
              className="group rounded border border-border bg-bg-card p-4 text-left hover:border-accent/70 hover:bg-bg-hover transition-colors space-y-1.5"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="font-semibold text-text-primary group-hover:text-accent transition-colors">
                  New Terminal or Agent
                </span>
                <kbd className="rounded border border-border bg-bg-primary px-1.5 py-0.5 text-[10px] text-text-secondary shrink-0">
                  {newTabShortcut}
                </kbd>
              </div>
              <p className="text-[11px] text-text-secondary leading-relaxed">
                Start a shell or coding agent session in a fresh Tab.
              </p>
            </button>

            <button
              type="button"
              data-testid="welcome-action-open-repo"
              onClick={handleOpenRepo}
              className="group rounded border border-border bg-bg-card p-4 text-left hover:border-accent/70 hover:bg-bg-hover transition-colors space-y-1.5"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="font-semibold text-text-primary group-hover:text-accent transition-colors">
                  Open a Repo
                </span>
                <span className="rounded border border-border bg-bg-primary px-1.5 py-0.5 text-[10px] text-text-secondary shrink-0">
                  hop
                </span>
              </div>
              <p className="text-[11px] text-text-secondary leading-relaxed">
                Browse or clone registered repositories into a workspace.
              </p>
            </button>

            <button
              type="button"
              data-testid="welcome-action-open-plan"
              onClick={handleOpenPlan}
              className="group rounded border border-border bg-bg-card p-4 text-left hover:border-accent/70 hover:bg-bg-hover transition-colors space-y-1.5"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="font-semibold text-text-primary group-hover:text-accent transition-colors">
                  Open a Linear Plan
                </span>
                <span className="rounded border border-border bg-bg-primary px-1.5 py-0.5 text-[10px] text-text-secondary shrink-0">
                  Plans
                </span>
              </div>
              <p className="text-[11px] text-text-secondary leading-relaxed">
                View the Plan DAG, inspect issues, and coordinate agents.
              </p>
            </button>

            <button
              type="button"
              data-testid="welcome-action-link-machine"
              onClick={handleLinkMachine}
              className="group rounded border border-border bg-bg-card p-4 text-left hover:border-accent/70 hover:bg-bg-hover transition-colors space-y-1.5"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="font-semibold text-text-primary group-hover:text-accent transition-colors">
                  Link Another Machine
                </span>
                <span className="rounded border border-border bg-bg-primary px-1.5 py-0.5 text-[10px] text-text-secondary shrink-0">
                  Hosts
                </span>
              </div>
              <p className="text-[11px] text-text-secondary leading-relaxed">
                Connect another Mac, Linux workstation, or cloud GPU box.
              </p>
            </button>
          </div>

          <section
            aria-label="Keyboard shortcuts"
            data-testid="welcome-shortcuts-grid"
            className="rounded border border-border/80 bg-bg-card/60 p-4 space-y-2.5"
          >
            <div className="text-[10px] font-bold uppercase tracking-[0.12em] text-text-secondary">
              Essential shortcuts
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-x-6 gap-y-1.5">
              {shortcutHints.map((item) => (
                <div
                  key={item.id}
                  className="flex items-center justify-between gap-2 text-[11px]"
                >
                  <span className="text-text-secondary truncate">{item.label}</span>
                  <kbd className="rounded border border-border bg-bg-primary px-1.5 py-0.5 text-[10px] text-text-primary shrink-0">
                    {item.hint}
                  </kbd>
                </div>
              ))}
            </div>
          </section>
        </div>
      </div>
    );
  }

  // State B — Zero hosts / client-only desktop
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
      data-testid="welcome-tab"
      data-welcome-state="zero-hosts"
      className="flex-1 h-full min-h-0 overflow-y-auto bg-bg-primary p-4 sm:p-6 font-mono text-xs text-text-primary"
    >
      <div className="mx-auto max-w-3xl space-y-5">
        <div className="space-y-1">
          <h1
            data-testid="welcome-zero-hosts-title"
            className="text-base font-semibold text-text-primary"
          >
            Welcome to Grid
          </h1>
          <p className="text-text-secondary leading-relaxed">
            Work locally on this computer or connect to a remote Grid host.
          </p>
        </div>

        {yamlError && (
          <div
            role="alert"
            data-testid="welcome-yaml-error"
            className="rounded border border-status-error/50 bg-bg-card p-3 text-xs text-status-error"
          >
            Shared hosts.yaml could not be loaded (file left untouched): {yamlError}
          </div>
        )}

        <div className="grid grid-cols-1 md:grid-cols-2 gap-4 items-start">
          {/* Card 1: Work on this computer */}
          <section
            aria-label="Work on this computer"
            data-testid="welcome-card-this-computer"
            className="rounded border border-border bg-bg-card p-4 space-y-3"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-xs font-semibold text-text-primary">
                Work on this computer
              </h2>
              {localSavedHost && (
                <Control
                  data-testid={`welcome-connect-host-${localSavedHost.id}`}
                  onClick={() => void switchShellHostEntry(localSavedHost.id)}
                  variant="chip"
                >
                  Open local Workspace
                </Control>
              )}
            </div>

            {localDaemon && localDaemon.installed ? (
              <div
                data-testid="welcome-local-controls"
                data-local-state={localDaemon.state}
                className="space-y-2.5"
              >
                <p className="text-[11px] text-text-secondary leading-relaxed">
                  {localDaemon.state === "running"
                    ? "Local Grid server is running on this computer."
                    : localDaemon.state === "wedged"
                      ? "Local Grid server isn't responding. Restart it to reconnect."
                      : "Grid is installed on this computer and ready to start."}
                </p>

                {localError && (
                  <div
                    role="alert"
                    data-testid="welcome-local-error"
                    className="rounded border border-status-error/50 bg-bg-primary p-2.5 whitespace-pre-line break-words text-xs text-status-error"
                  >
                    {localError}
                  </div>
                )}

                <div className="flex flex-wrap gap-2">
                  {localDaemon.state === "stopped" && (
                    <Control
                      data-testid="welcome-local-start"
                      disabled={localBusy}
                      onClick={() => void handleLocalAction("start")}
                      variant="chip"
                    >
                      {localBusy ? "Starting…" : "Start local server"}
                    </Control>
                  )}
                  {(localDaemon.state === "running" || localDaemon.state === "wedged") && (
                    <Control
                      data-testid="welcome-local-restart"
                      disabled={localBusy}
                      onClick={() => void handleLocalAction("restart")}
                      variant="chip"
                    >
                      {localBusy ? "Restarting…" : "Restart local server"}
                    </Control>
                  )}
                  {localDaemon.state === "running" && (
                    <Control
                      data-testid="welcome-local-stop"
                      disabled={localBusy}
                      onClick={() => void handleLocalAction("stop")}
                      variant="chip"
                    >
                      {localBusy ? "Stopping…" : "Stop"}
                    </Control>
                  )}
                </div>

                {localTailscale && (
                  <div
                    data-testid="welcome-local-tailscale"
                    className="pt-2 border-t border-border/60 space-y-2"
                  >
                    {localTailscale.state === "off" ? (
                      <div className="space-y-2">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <span className="text-[11px] text-text-secondary">
                            Grid Tailscale is off on this computer.
                          </span>
                          {canQueryShellLocalTailnet() && (
                            <Control
                              data-testid="welcome-enable-tailscale"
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
                            <CopyValueButton
                              value={localAuthUrl}
                              label="Copy sign-in URL"
                            />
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
                            <span className="text-status-error">
                              {localTailscale.error}
                            </span>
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
            ) : (
              <div
                data-testid="welcome-local-not-installed"
                className="space-y-2.5 text-[11px] text-text-secondary leading-relaxed"
              >
                <p>
                  Optional if you only connect to remote machines. Install{" "}
                  <code className="text-text-primary">gridd</code> to run workspaces locally
                  or receive automatic host links:
                </p>
                <div className="flex flex-wrap items-center gap-2">
                  <code
                    data-testid="welcome-install-gridd-command"
                    className="rounded border border-border bg-bg-primary px-2 py-1 text-text-primary select-all"
                  >
                    {LOCAL_GRIDD_INSTALL_COMMAND}
                  </code>
                  <CopyValueButton
                    value={LOCAL_GRIDD_INSTALL_COMMAND}
                    label="Copy install command"
                  />
                </div>
              </div>
            )}
          </section>

          {/* Card 2: Connect a remote host */}
          <section
            aria-label="Connect a remote host"
            data-testid="welcome-card-remote-host"
            className="rounded border border-border bg-bg-card p-4 space-y-3"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-xs font-semibold text-text-primary">
                Connect a remote host
              </h2>
              {canAddDirect && (
                <Control
                  data-testid="welcome-link-host-toggle"
                  onClick={() => (linkOpen ? setLinkOpen(false) : handleOpenLinkPanel())}
                  variant="chip"
                >
                  {linkOpen ? "Hide Link new host" : "Link new host"}
                </Control>
              )}
            </div>

            {retiredSshHosts.length > 0 && (
              <div
                data-testid="welcome-retired-ssh-notice"
                className="rounded border border-border/70 bg-bg-primary p-2.5 text-xs space-y-2"
              >
                <div className="text-[11px] font-medium text-text-secondary">
                  Legacy Host Entries Need HTTPS Addresses
                </div>
                <p className="text-[11px] text-text-muted">
                  Grid connects to remote hosts over HTTPS. Add each host&apos;s HTTPS address
                  (from <code>grid whoami</code> on that machine) below.
                </p>
                <div className="flex flex-col gap-1.5">
                  {retiredSshHosts.map((notice) => (
                    <div
                      key={notice.target}
                      data-testid={`retired-ssh-row-${notice.target}`}
                      className="flex flex-wrap items-center justify-between gap-2 border border-border/70 bg-bg-surface px-2.5 py-1.5"
                    >
                      <div className="min-w-0">
                        <div className="truncate font-medium text-text-primary">
                          {notice.name}
                        </div>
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

            {linkOpen && canAddDirect && (
              <div
                data-testid="welcome-link-host-panel"
                className="rounded border border-border bg-bg-primary p-3 text-xs space-y-2.5"
              >
                {localCanReceiveLinks ? (
                  <>
                    <p className="text-[11px] text-text-secondary">
                      Run this single command on the new machine to install missing server
                      components and link both machines automatically:
                    </p>
                    <code
                      data-testid="welcome-link-host-command"
                      className="block select-all break-all border border-border bg-bg-surface px-2.5 py-1.5 font-mono text-[11px] text-text-primary"
                    >
                      {buildLinkHostCommand(localCanonicalUrl)}
                    </code>
                    <div className="flex flex-wrap items-center gap-2">
                      <CopyValueButton
                        value={buildLinkHostCommand(localCanonicalUrl)}
                        label="Copy command"
                      />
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
                        If the target cannot call back, paste the target&apos;s printed HTTPS
                        address into <strong>Add existing host</strong> below.
                      </p>
                    )}
                    {newlyLinkedHosts.length > 0 && (
                      <div
                        data-testid="welcome-link-host-arrived"
                        role="status"
                        className="border border-accent-green/50 bg-bg-surface p-2 space-y-1.5"
                      >
                        <div className="text-[11px] font-medium text-accent-green">
                          Host registered automatically
                        </div>
                        {newlyLinkedHosts.map((h) => (
                          <div
                            key={h.id}
                            className="flex items-center justify-between gap-2"
                          >
                            <span className="truncate text-text-primary">{h.name}</span>
                            <Control
                              data-testid="welcome-link-open-workspace"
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
                  <div
                    data-testid="welcome-link-host-gate"
                    className="space-y-2 text-[11px] text-text-secondary"
                  >
                    <p>
                      Link new host needs local <code>gridd</code> and an active HTTPS
                      Tailscale address on <strong>Work on this computer</strong>. You can
                      still use <strong>Add existing host</strong> below immediately.
                    </p>
                    {localDaemon && localDaemon.installed && localDaemon.state === "stopped" && (
                      <Control
                        disabled={localBusy}
                        onClick={() => void handleLocalAction("start")}
                        variant="chip"
                      >
                        Start local server
                      </Control>
                    )}
                    {localDaemon &&
                      localDaemon.installed &&
                      localDaemon.state === "running" &&
                      canQueryShellLocalTailnet() && (
                        <Control
                          disabled={localBusy}
                          onClick={() => void handleEnableLocalTailscale()}
                          variant="chip"
                        >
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
                    className="flex items-center justify-between gap-2 rounded border border-border/70 bg-bg-primary px-2.5 py-1.5 text-xs"
                  >
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5">
                        <span className="truncate font-medium text-text-primary">
                          {h.name}
                        </span>
                        {h.verified === false && (
                          <span className="shrink-0 rounded border border-border px-1 text-[10px] text-text-muted">
                            Unverified
                          </span>
                        )}
                      </div>
                      <div className="truncate text-[11px] text-text-muted">{h.url}</div>
                    </div>
                    <Control
                      data-testid={`welcome-connect-host-${h.id}`}
                      onClick={() => void switchShellHostEntry(h.id)}
                      variant="chip"
                    >
                      Open Workspace
                    </Control>
                  </div>
                ))}
              </div>
            )}

            {canAddDirect ? (
              <form
                data-testid="welcome-add-host-form"
                onSubmit={(e) => void handleAddHost(e)}
                className="rounded border border-border/80 bg-bg-primary p-3 space-y-2"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[11px] font-medium text-text-primary">
                    Add existing host
                  </span>
                  <span className="text-[10px] text-text-muted">
                    Saved on this computer only
                  </span>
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
                    className="w-full min-w-0 border border-border bg-bg-surface px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
                  />

                  <input
                    type="text"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder={probedName || "Name (optional — reported by host)"}
                    aria-label="Host name"
                    className="w-full min-w-0 border border-border bg-bg-surface px-2.5 py-1.5 text-xs text-text-primary outline-none focus:border-accent"
                  />

                  {probeState.kind === "probing" && (
                    <p className="text-[10px] text-text-muted">Checking /api/health…</p>
                  )}
                  {probeState.kind === "ok" && (
                    <div
                      data-testid="welcome-add-probe-preview"
                      className="flex items-center gap-2 border border-border/70 bg-bg-surface px-2 py-1 text-xs"
                    >
                      <HostColorSquare color={probeState.health.instanceColor} />
                      <span className="font-medium text-text-primary">
                        {probedName || "Reachable"}
                      </span>
                    </div>
                  )}
                  {probeState.kind === "unreachable" && (
                    <div className="space-y-1 text-[10px] text-signal-yellow">
                      <p>
                        Could not reach /api/health. You can still save this address offline.
                      </p>
                      {addNeedsTailscale && canQueryShellLocalTailnet() && (
                        <Control
                          data-testid="welcome-add-setup-tailscale"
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
                      data-testid="welcome-add-repeat-notice"
                      className="flex flex-wrap items-center justify-between gap-2 border border-border bg-bg-surface px-2 py-1.5 text-xs"
                    >
                      <span className="text-text-secondary">
                        Already registered as{" "}
                        <strong className="text-text-primary">{repeatMatch.name}</strong>.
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
                      data-testid="welcome-add-host-submit"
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
            ) : (
              <div className="space-y-2.5 text-[11px] text-text-secondary leading-relaxed">
                <p>
                  Connect over HTTPS or Tailscale to open workspaces on remote machines.
                </p>
                <div className="flex flex-wrap gap-2">
                  <Control
                    variant="chip"
                    data-testid="welcome-open-add-host"
                    onClick={() =>
                      handleOpenSettings(serializeSettingsAddress(SETTINGS_PLACES.addHost))
                    }
                  >
                    Add existing host
                  </Control>
                  <Control
                    variant="chip"
                    data-testid="welcome-open-link-host"
                    onClick={() =>
                      handleOpenSettings(serializeSettingsAddress(SETTINGS_PLACES.linkHost))
                    }
                  >
                    Link new host
                  </Control>
                  <Control
                    variant="chip"
                    data-testid="welcome-open-settings"
                    onClick={() => handleOpenSettings("general")}
                  >
                    Open Settings
                  </Control>
                </div>
              </div>
            )}
          </section>
        </div>

        <div className="rounded border border-dashed border-border/80 bg-bg-card/50 px-3 py-2 text-[11px] text-text-secondary">
          Press{" "}
          <kbd className="rounded border border-border bg-bg-primary px-1 py-0.5 text-[10px] text-text-primary">
            {chordHintFor("command-palette", bindings, keybindingHost.platform) || "⌘ K"}
          </kbd>{" "}
          anytime to open the Command Palette, switch hosts, or paste a Grid link.
        </div>
      </div>
    </div>
  );
}
