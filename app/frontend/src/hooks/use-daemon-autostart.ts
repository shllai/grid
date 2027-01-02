import { useEffect, useState } from "react";
import { getDaemonAutostart, type DaemonAutostartResponse } from "@/api/client";
import { useSettingsHostScope } from "@/contexts/settings-host-scope-context";
import { runWithHostConnection } from "@/lib/host-connection";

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
export function useDaemonAutostart(): DaemonAutostartResponse | null {
  const { hostConnection, hostScopeKey, hostOnline } = useSettingsHostScope();
  const [autostart, setAutostart] = useState<DaemonAutostartResponse | null>(null);
  useEffect(() => {
    if (!hostOnline) {
      setAutostart(null);
      return;
    }
    let cancelled = false;
    setAutostart(null);
    const onUpdate: AutostartListener = (next, scopeKey) => {
      if (!cancelled && scopeKey === hostScopeKey) setAutostart(next);
    };
    listeners.add(onUpdate);
    runWithHostConnection(hostConnection, () => getDaemonAutostart()).then(
      (res) => {
        if (!cancelled) setAutostart(res);
      },
      () => {},
    );
    return () => {
      cancelled = true;
      listeners.delete(onUpdate);
    };
  }, [hostConnection, hostScopeKey, hostOnline]);
  return autostart;
}
