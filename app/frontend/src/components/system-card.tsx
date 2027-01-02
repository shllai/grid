import { useEffect, useState } from "react";
import {
  DAEMON_SERVER,
  getHealth,
  type HealthResponse,
} from "@/api/client";
import { useDaemonAutostart } from "@/hooks/use-daemon-autostart";
import { useSettingsDialog } from "@/contexts/settings-dialog-context";
import { useOptionalSessionContext } from "@/contexts/session-context";
import { formatUptime } from "@/components/host-metrics";
import { useOptionalToast } from "@/components/toast";
import type { HostConnection } from "@/lib/host-connection";
import type { ProjectSession } from "@/types";
import type { ReconciledWorkspaceV2 } from "@/types/grid-v2";
import { SETTINGS_PLACES } from "@/lib/settings-address";

type ServiceRow = {
  key: string;
  label: string;
  status: string;
};

const AUTOSTART_OFF_PREFIX = "off";

function deriveServiceRows(sessions: ProjectSession[]): ServiceRow[] {
  const jobs = sessions.find((s) => s.name === "grid-jobs");
  const codeServer = sessions.find((s) => s.name === "grid-code-server");
  return [
    {
      key: "jobs",
      label: "jobs",
      status: jobs
        ? `${jobs.windows.length} job${jobs.windows.length === 1 ? "" : "s"}`
        : "not running",
    },
    {
      key: "code-server",
      label: "code-server",
      status: codeServer ? "up" : "not running",
    },
  ];
}

function formatGmuxVersion(raw?: string): string {
  if (!raw) return "available";
  return raw.replace(/^gmuxd\s+version\s+/i, "").trim() || raw;
}

function deriveGmuxStatus(
  health: HealthResponse | null,
  hostData?: ReconciledWorkspaceV2 | null,
): { text: string; degraded: boolean } {
  const storeState = hostData?.store_state;
  const storeError = storeState && storeState !== "ok";
  const storeSuffix = storeState
    ? storeError
      ? `store ${storeState}`
      : "store ok"
    : null;

  if (health?.gmux) {
    if (!health.gmux.available) {
      const parts = ["unavailable", storeSuffix].filter(Boolean);
      return { text: parts.join(" · "), degraded: true };
    }
    const ver = formatGmuxVersion(health.gmux.version);
    const active = `${health.gmux.running} active`;
    const parts = [ver, active, storeSuffix].filter(Boolean);
    return { text: parts.join(" · "), degraded: Boolean(storeError) };
  }

  if (hostData) {
    const running = hostData.engine?.reachable ? 1 : 0;
    const parts = [`${running} active`, storeSuffix].filter(Boolean);
    return { text: parts.join(" · "), degraded: Boolean(storeError) };
  }

  return { text: "checking…", degraded: false };
}

function deriveTmuxStatus(health: HealthResponse | null): string {
  if (health?.tmux) {
    if (health.tmux.available) {
      const ver = health.tmux.version?.trim() || "available";
      return `${ver} · internal services`;
    }
    return "not installed · optional";
  }
  return "optional · internal services";
}

/**
 * The Grid system card (mounted inside the Host Overview HOST HEALTH zone):
 * daemon version / uptime / port with Restart, read-only autostart summary +
 * Settings shortcut, primary gmuxd runtime + Grid store health, sibling
 * daemon services (jobs, code-server), and optional internal tmux status.
 */
export function SystemCard({
  hostData,
  connection,
}: {
  hostData?: ReconciledWorkspaceV2 | null;
  connection?: HostConnection;
}) {
  const sessionCtx = useOptionalSessionContext();
  const daemonVersion = sessionCtx?.daemonVersion ?? null;
  const daemonStarted = sessionCtx?.daemonStarted ?? null;
  const daemonPort = sessionCtx?.daemonPort ?? null;
  const sessionsByServer = sessionCtx?.sessionsByServer;
  const restartNow = sessionCtx?.restartNow;
  const toast = useOptionalToast();
  const { openSettings } = useSettingsDialog();
  const autostart = useDaemonAutostart(connection);
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const connKey = connection ? `${connection.hostId ?? ""}:${connection.origin}` : "";

  useEffect(() => {
    let cancelled = false;
    void getHealth(connection)
      .then((res) => {
        if (!cancelled) setHealth(res);
      })
      .catch(() => {
        // Optional health metadata — fall back cleanly when unserved.
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [connKey]);

  const rows = deriveServiceRows(sessionsByServer?.get(DAEMON_SERVER) ?? []);
  const gmuxStatus = deriveGmuxStatus(health, hostData);
  const tmuxStatus = deriveTmuxStatus(health);
  const effectiveVersion = daemonVersion ?? health?.version ?? null;
  const uptime =
    daemonStarted !== null
      ? formatUptime(Math.max(0, Math.floor(Date.now() / 1000) - daemonStarted))
      : null;

  return (
    <div
      aria-label="Grid system"
      className="bg-bg-card border border-border rounded p-3 mb-2 text-xs font-mono flex flex-col gap-1"
    >
      <div className="flex items-center gap-[1ch]">
        <span className="text-text-primary shrink-0">Grid</span>
        <span className="text-text-secondary truncate">
          {effectiveVersion ? `v${effectiveVersion}` : "v…"}
          {uptime !== null && ` · up ${uptime}`}
          {daemonPort !== null && ` · :${daemonPort}`}
        </span>
        {restartNow && (
          <button
            type="button"
            onClick={() =>
              void restartNow().catch((err: unknown) => {
                toast?.addToast(err instanceof Error ? err.message : "Failed to restart Grid");
              })
            }
            className="ml-auto shrink-0 border border-border rounded px-1.5 text-text-secondary hover:text-text-primary hover:border-text-secondary transition-colors"
          >
            Restart
          </button>
        )}
      </div>
      {autostart && (
        <div
          data-testid="system-card-autostart"
          className="flex items-baseline gap-[1ch]"
        >
          <span className="text-text-secondary shrink-0">autostart</span>
          <span className="text-text-secondary min-w-0 break-words">
            {!autostart.supported
              ? autostart.error
                ? `unavailable — ${autostart.error}`
                : "unavailable"
              : autostart.summary.startsWith(AUTOSTART_OFF_PREFIX)
                ? `${autostart.summary} — grid daemon supervise on`
                : autostart.summary}
          </span>
        </div>
      )}
      {autostart && (
        <div className="flex justify-end">
          <button
            type="button"
            onClick={() => openSettings(SETTINGS_PLACES.autostart)}
            className="shrink-0 border border-border rounded px-1.5 text-text-secondary hover:text-text-primary hover:border-text-secondary transition-colors"
          >
            Settings
          </button>
        </div>
      )}
      <div data-testid="system-card-gmux" className="flex items-center gap-[1ch]">
        <span className="text-text-primary shrink-0">gmuxd</span>
        <span
          className={`truncate ${
            gmuxStatus.degraded ? "text-signal-yellow" : "text-accent-green"
          }`}
        >
          {gmuxStatus.text}
        </span>
      </div>
      {rows.map((row) => (
        <div key={row.key} className="flex items-center gap-[1ch]">
          <span className="text-text-secondary shrink-0">{row.label}</span>
          <span className="text-text-secondary truncate">{row.status}</span>
        </div>
      ))}
      <div data-testid="system-card-tmux" className="flex items-center gap-[1ch]">
        <span className="text-text-secondary shrink-0">tmux (optional)</span>
        <span className="text-text-secondary truncate">{tmuxStatus}</span>
      </div>
    </div>
  );
}
