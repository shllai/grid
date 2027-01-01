import { useEffect, useRef } from "react";
import { useOptionalInstanceAccent } from "@/contexts/instance-accent-context";
import { useHealthCanonicalUrl, useOptionalInstanceName } from "@/contexts/instance-name-context";
import { useTailscale } from "@/contexts/session-context";
import { useHostConnection } from "@/lib/host-connection";
import { shortHostLabel } from "@/lib/host-label";
import { setShellAccent, setShellCanonicalUrl, setShellHostIdentity } from "@/lib/shell";

/**
 * Desktop-shell host-identity, color & canonical-URL reporter: mirrors this
 * host's live canonical URL (`event: tailscale` when available, else
 * `/api/health`) over `canonicalUrl.set`, its resolved display name over
 * `hostIdentity.set`, and its live `instance_color` (including clears) over
 * `accent.set` so `hosts.yaml` cache and local host deduplication stay current.
 * Renders nothing; callers gate the mount on `isShell()`.
 */
export function ShellCanonicalUrlReporter() {
  const hostConn = useHostConnection();
  const tailscaleSignal = useTailscale();
  const healthCanonicalUrl = useHealthCanonicalUrl();
  const instanceNameCtx = useOptionalInstanceName();
  const instanceAccentCtx = useOptionalInstanceAccent();
  const lastReportedRef = useRef<string | null>(null);
  const lastReportedIdentityRef = useRef<string | null>(null);
  const lastReportedColorRef = useRef<string | null>(null);

  const hostScope = hostConn.mode === "bundled" ? `${hostConn.hostId ?? ""}|${hostConn.origin}` : "viewer";
  const resolved = tailscaleSignal !== null || healthCanonicalUrl !== null;
  const canonicalUrl =
    tailscaleSignal !== null ? tailscaleSignal.canonicalUrl : (healthCanonicalUrl ?? "");
  const reportKey = `${hostScope}\0${canonicalUrl}`;

  useEffect(() => {
    if (!resolved) return;
    if (lastReportedRef.current === reportKey) return;
    lastReportedRef.current = reportKey;
    void setShellCanonicalUrl(canonicalUrl);
  }, [resolved, reportKey, canonicalUrl]);

  const resolvedDisplayName = (
    instanceNameCtx?.displayName ||
    instanceNameCtx?.instanceName ||
    shortHostLabel(instanceNameCtx?.hostname ?? "")
  ).trim();
  const hasInstanceName = Boolean(
    instanceNameCtx?.instanceName && instanceNameCtx.instanceName.trim() !== "",
  );
  const identityKey =
    resolvedDisplayName !== "" ? `${hostScope}\0${hasInstanceName ? "1" : "0"}:${resolvedDisplayName}` : null;

  useEffect(() => {
    if (identityKey === null || resolvedDisplayName === "") return;
    if (lastReportedIdentityRef.current === identityKey) return;
    lastReportedIdentityRef.current = identityKey;
    void setShellHostIdentity({ displayName: resolvedDisplayName, hasInstanceName });
  }, [identityKey, resolvedDisplayName, hasInstanceName]);

  const accentReady = instanceAccentCtx !== null && (instanceAccentCtx.color !== null || !instanceAccentCtx.isExplicit);
  const accentColorValue = instanceAccentCtx?.color ?? "";
  const colorKey = accentReady ? `${hostScope}\0${accentColorValue}` : null;

  useEffect(() => {
    if (colorKey === null || !instanceAccentCtx) return;
    if (lastReportedColorRef.current === colorKey) return;
    lastReportedColorRef.current = colorKey;
    void setShellAccent(accentColorValue);
  }, [colorKey, accentColorValue, instanceAccentCtx]);

  return null;
}
