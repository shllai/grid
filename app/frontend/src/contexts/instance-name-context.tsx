import { createContext, useContext, useState, useEffect, useCallback, useMemo, useRef } from "react";
import { useToast } from "@/components/toast";
import { getHealth, setInstanceName as setInstanceNameApi } from "@/api/client";
import { shortHostLabel } from "@/lib/host-label";
import { useHostConnection } from "@/lib/host-connection";

export type InstanceName = {
  /** The real hostname reported by GET /api/health (empty until fetched). */
  hostname: string;
  /** The explicit display-name override, or null when unset. */
  instanceName: string | null;
  /** What display surfaces should render: the override when set, else the
   *  short label derived from the real hostname (substring before first dot). */
  displayName: string;
  /** Optional canonical HTTPS URL reported by GET /api/health (tsnet ready URL
   *  or active host tailscale serve URL), or null when unavailable. */
  canonicalUrl?: string | null;
  /** Set (non-empty string) or clear (null) the display-name override.
   *  Optimistic; POSTs to the instance host, toasting on failure. */
  setInstanceName: (name: string | null) => void;
};

const InstanceNameContext = createContext<InstanceName | null>(null);

export function InstanceNameProvider({ children }: { children: React.ReactNode }) {
  const { addToast } = useToast();
  const hostConn = useHostConnection();
  const hostReady = hostConn.mode !== "bundled" || hostConn.status === "connected";
  const hostKey = hostConn.mode === "bundled" ? `${hostConn.hostId ?? ""}|${hostConn.origin}` : "viewer";
  const [hostname, setHostname] = useState("");
  const [instanceName, setInstanceNameState] = useState<string | null>(null);
  const [canonicalUrl, setCanonicalUrl] = useState<string | null>(null);

  const fetchedKeyRef = useRef<string | null>(null);
  useEffect(() => {
    if (!hostReady) {
      fetchedKeyRef.current = null;
      return;
    }
    if (fetchedKeyRef.current === hostKey) return;
    fetchedKeyRef.current = hostKey;
    getHealth()
      .then((data) => {
        setHostname(data.hostname ?? "");
        setInstanceNameState(data.instanceName ?? null);
        setCanonicalUrl(typeof data.canonicalUrl === "string" && data.canonicalUrl !== "" ? data.canonicalUrl : null);
      })
      .catch(() => {});
  }, [hostReady, hostKey]);

  const setInstanceName = useCallback(
    (name: string | null) => {
      setInstanceNameState(name);
      setInstanceNameApi(name).catch((err: unknown) => {
        addToast(err instanceof Error && err.message ? err.message : "Failed to save instance name");
      });
    },
    [addToast],
  );

  const displayName = instanceName ?? shortHostLabel(hostname);

  useEffect(() => {
    if (document.title === "Grid" || document.title.startsWith("Grid \u2014 ")) {
      document.title = displayName ? `Grid \u2014 ${displayName}` : "Grid";
    }
  }, [displayName]);

  const value = useMemo<InstanceName>(
    () => ({
      hostname,
      instanceName,
      displayName,
      canonicalUrl,
      setInstanceName,
    }),
    [hostname, instanceName, displayName, canonicalUrl, setInstanceName],
  );

  return <InstanceNameContext.Provider value={value}>{children}</InstanceNameContext.Provider>;
}

export function InstanceNameValueProvider({
  value,
  children,
}: {
  value: InstanceName;
  children: React.ReactNode;
}) {
  return <InstanceNameContext.Provider value={value}>{children}</InstanceNameContext.Provider>;
}

export function useInstanceName(): InstanceName {
  const ctx = useContext(InstanceNameContext);
  if (!ctx) throw new Error("useInstanceName must be used within InstanceNameProvider");
  return ctx;
}

export function useHealthCanonicalUrl(): string | null {
  return useContext(InstanceNameContext)?.canonicalUrl ?? null;
}

export function useOptionalInstanceName(): InstanceName | null {
  return useContext(InstanceNameContext);
}
