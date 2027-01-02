import { useEffect, useState } from "react";
import { getDaemonAutostart, type DaemonAutostartResponse } from "@/api/client";
import { useSettingsHostScope } from "@/contexts/settings-host-scope-context";
import { runWithHostConnection, type HostConnection } from "@/lib/host-connection";

type AutostartListener = (next: DaemonAutostartResponse, scopeKey: string) => void;
const listeners = new Set<AutostartListener>();

/** Push a freshly mutated autostart response to every mounted consumer on the
 *  same host scope without polling. */
export function notifyDaemonAutostart(
  next: DaemonAutostartResponse,
  scopeKey: string = "default",
): void {
  for (const listener of listeners) {
    listener(next, scopeKey);
  }
}

/** Mount-time read of GET /api/daemon/autostart, staying in sync with any
 *  in-page mutation via `notifyDaemonAutostart`. `null` until it resolves, and
 *  stays `null` when offline or when the fetch rejects (an older daemon 404s
 *  the route) so callers render nothing. */
export function useDaemonAutostart(conn?: HostConnection): DaemonAutostartResponse | null {
  const { hostConnection, hostScopeKey, hostOnline } = useSettingsHostScope();
  const effectiveConn = conn ?? hostConnection;
  const effectiveScopeKey = conn
    ? conn.hostId || conn.origin || "default"
    : hostScopeKey;
  const effectiveOnline = conn ? conn.status === "connected" : hostOnline;
  const [autostart, setAutostart] = useState<DaemonAutostartResponse | null>(null);
  const connKey = effectiveConn
    ? `${effectiveConn.hostId ?? ""}:${effectiveConn.origin}:${effectiveConn.status}`
    : "";
  useEffect(() => {
    if (!effectiveOnline) {
      setAutostart(null);
      return;
    }
    let cancelled = false;
    setAutostart(null);
    const onUpdate: AutostartListener = (next, scopeKey) => {
      if (!cancelled && scopeKey === effectiveScopeKey) setAutostart(next);
    };
    listeners.add(onUpdate);
    runWithHostConnection(effectiveConn, () => getDaemonAutostart(conn)).then(
      (res) => {
        if (!cancelled) setAutostart(res);
      },
      () => {},
    );
    return () => {
      cancelled = true;
      listeners.delete(onUpdate);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [connKey, effectiveScopeKey, effectiveOnline]);
  return autostart;
}
