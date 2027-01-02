import { createContext, useContext, useMemo, type ReactNode } from "react";
import {
  getActiveHostConnection,
  hostKeyForConnection,
  type HostConnection,
} from "@/lib/host-connection";

export interface SettingsHostScopeValue {
  /** Target host connection for host-scoped Settings API calls, or `null` to use default active host. */
  hostConnection: HostConnection | null;
  /** Stable key identifying the scoped host (changes when user switches Host scope picker). */
  hostScopeKey: string;
  /** Whether a connected host is available for host-scoped sections (`General`, `Agents`, `All`). */
  hostOnline: boolean;
  /** True when scoped to a host different from the global active host connection. */
  isNonDefaultHost: boolean;
}

const DEFAULT_SETTINGS_HOST_SCOPE: SettingsHostScopeValue = {
  hostConnection: null,
  hostScopeKey: "default",
  hostOnline: true,
  isNonDefaultHost: false,
};

const SettingsHostScopeContext = createContext<SettingsHostScopeValue>(
  DEFAULT_SETTINGS_HOST_SCOPE,
);

export function SettingsHostScopeProvider({
  hostConnection = null,
  hostScopeKey,
  hostOnline = true,
  children,
}: {
  hostConnection?: HostConnection | null;
  hostScopeKey?: string;
  hostOnline?: boolean;
  children: ReactNode;
}) {
  const value = useMemo<SettingsHostScopeValue>(() => {
    const active = getActiveHostConnection();
    const effectiveKey =
      hostScopeKey ?? (hostConnection ? hostKeyForConnection(hostConnection) : "default");
    const isNonDefaultHost = Boolean(
      hostConnection &&
        ((hostConnection.origin && hostConnection.origin !== active.origin) ||
          (hostConnection.hostId &&
            active.hostId &&
            hostConnection.hostId !== active.hostId)),
    );
    return {
      hostConnection: hostConnection ?? null,
      hostScopeKey: effectiveKey,
      hostOnline,
      isNonDefaultHost,
    };
  }, [hostConnection, hostScopeKey, hostOnline]);

  return (
    <SettingsHostScopeContext.Provider value={value}>
      {children}
    </SettingsHostScopeContext.Provider>
  );
}

export function useSettingsHostScope(): SettingsHostScopeValue {
  return useContext(SettingsHostScopeContext);
}
