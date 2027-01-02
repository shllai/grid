/**
 * Ephemeral viewer-owned client-local shell tabs (`welcome`, `settings`,
 * `host-overview`, `host-recovery`).
 *
 * Invariants:
 * - Strictly in client memory — NEVER persisted to `state.db` or `localStorage`.
 * - IDs are strictly prefixed `client:` — NEVER `tab_<12>`.
 * - Opening, focusing, updating, splitting, or closing a client-local tab NEVER
 *   mutates `WorkspaceDocV2` and NEVER issues `POST /api/grid/tabs` or any other
 *   host mutation.
 */

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";

export const CLIENT_TAB_ID_PREFIX = "client:" as const;

export type ClientTabKind =
  | "welcome"
  | "settings"
  | "host-overview"
  | "host-recovery";

export type ClientTabSplitDir = "h" | "v";

export interface ClientTab {
  /** Strictly viewer-local ID (`client:<kind>[:<hostKey>]`), never `tab_<12>`. */
  id: string;
  kind: ClientTabKind;
  title: string;
  /** Optional host scope for host-specific client tabs (`host-overview`, `host-recovery`). */
  hostKey?: string;
  hostId?: string | null;
  hostName?: string | null;
  /** Optional settings address/section for `settings` client tabs. */
  settingsSection?: string;
  /** Optional ephemeral client-only metadata. */
  meta?: Record<string, unknown>;
}

export interface OpenClientTabInput {
  kind: ClientTabKind;
  title?: string;
  hostKey?: string;
  hostId?: string | null;
  hostName?: string | null;
  settingsSection?: string;
  meta?: Record<string, unknown>;
  /**
   * When true and a host Page is visible, place client tabs in a side-by-side
   * (or stacked) client-local split pane beside the live host stage without
   * mutating `WorkspaceDocV2`.
   */
  splitBeside?: boolean;
  splitDir?: ClientTabSplitDir;
  /** Defaults to `true`. Pass `false` to open without taking focus. */
  focus?: boolean;
}

export interface UpdateClientTabPatch {
  title?: string;
  hostKey?: string;
  hostId?: string | null;
  hostName?: string | null;
  settingsSection?: string;
  meta?: Record<string, unknown>;
}

export interface ClientTabsContextValue {
  /** Ordered open client-local tabs (strictly in client memory). */
  tabs: ClientTab[];
  /** Active/focused client-local tab ID, or `null` when a host Tab/Page is focused. */
  activeClientTabId: string | null;
  /** Active `ClientTab`, or `null`. */
  activeClientTab: ClientTab | null;
  /**
   * Optional split-beside-active-pane posture when a host Page is visible so
   * e.g. Settings or Host Overview can sit beside a live Terminal without
   * mutating `WorkspaceDocV2`.
   */
  splitBeside: boolean;
  /** Orientation when `splitBeside` is enabled (`"h"` right, `"v"` below). */
  splitDir: ClientTabSplitDir;
  /** Client-only split fraction allocated to the host stage (`0.2..0.8`). */
  splitRatio: number;
  /** True when a route-level stage (`GridV2ShellEntry` or `HostOverviewPage`) mounts client tabs inline. */
  hasStageHost: boolean;

  openClientTab: (input: OpenClientTabInput) => ClientTab;
  focusClientTab: (id: string | null) => boolean;
  closeClientTab: (id: string) => boolean;
  closeClientTabsWhere: (predicate: (tab: ClientTab) => boolean) => number;
  updateClientTab: (id: string, patch: UpdateClientTabPatch) => boolean;
  closeAllClientTabs: () => void;
  setSplitBeside: (split: boolean, dir?: ClientTabSplitDir) => void;
  setSplitDir: (dir: ClientTabSplitDir) => void;
  setSplitRatio: (ratio: number) => void;
  registerStageHost: () => () => void;
}

export function isClientTabId(id: string | null | undefined): id is string {
  return typeof id === "string" && id.startsWith(CLIENT_TAB_ID_PREFIX);
}

export function buildClientTabId(kind: ClientTabKind, hostKey?: string): string {
  if (kind === "welcome" || kind === "settings") {
    return `${CLIENT_TAB_ID_PREFIX}${kind}`;
  }
  const trimmedHost = hostKey?.trim();
  return trimmedHost
    ? `${CLIENT_TAB_ID_PREFIX}${kind}:${trimmedHost}`
    : `${CLIENT_TAB_ID_PREFIX}${kind}`;
}

export function defaultClientTabTitle(
  input: Pick<OpenClientTabInput, "kind" | "hostName">,
): string {
  const hostLabel = input.hostName?.trim();
  switch (input.kind) {
    case "welcome":
      return "Welcome";
    case "settings":
      return "Settings";
    case "host-overview":
      return hostLabel ? `${hostLabel} · Host` : "Host Overview";
    case "host-recovery":
      return hostLabel ? `${hostLabel} · Recovery` : "Host Recovery";
  }
}

export function clientTabKindMeta(kind: ClientTabKind): {
  glyph: string;
  label: string;
} {
  switch (kind) {
    case "welcome":
      return { glyph: "✦", label: "Welcome" };
    case "settings":
      return { glyph: "⚙", label: "Settings" };
    case "host-overview":
      return { glyph: "▣", label: "Host" };
    case "host-recovery":
      return { glyph: "△", label: "Recovery" };
  }
}

const MIN_SPLIT_RATIO = 0.2;
const MAX_SPLIT_RATIO = 0.8;
const DEFAULT_SPLIT_RATIO = 0.55;

function clampSplitRatio(ratio: number): number {
  if (!Number.isFinite(ratio)) return DEFAULT_SPLIT_RATIO;
  return Math.min(MAX_SPLIT_RATIO, Math.max(MIN_SPLIT_RATIO, ratio));
}

const ClientTabsContext = createContext<ClientTabsContextValue | null>(null);

export interface ClientTabsProviderProps {
  initialTabs?: ClientTab[];
  initialActiveId?: string | null;
  initialSplitBeside?: boolean;
  initialSplitDir?: ClientTabSplitDir;
  initialSplitRatio?: number;
  children: ReactNode;
}

export function ClientTabsProvider({
  initialTabs = [],
  initialActiveId = null,
  initialSplitBeside = false,
  initialSplitDir = "h",
  initialSplitRatio = DEFAULT_SPLIT_RATIO,
  children,
}: ClientTabsProviderProps) {
  const [tabs, setTabs] = useState<ClientTab[]>(() => [...initialTabs]);
  const [activeClientTabId, setActiveClientTabId] = useState<string | null>(() => {
    if (initialActiveId && initialTabs.some((t) => t.id === initialActiveId)) {
      return initialActiveId;
    }
    return null;
  });
  const [splitBeside, setSplitBesideState] = useState<boolean>(initialSplitBeside);
  const [splitDir, setSplitDirState] = useState<ClientTabSplitDir>(initialSplitDir);
  const [splitRatio, setSplitRatioState] = useState<number>(() =>
    clampSplitRatio(initialSplitRatio),
  );
  const [stageHostCount, setStageHostCount] = useState<number>(0);

  const registerStageHost = useCallback(() => {
    setStageHostCount((c) => c + 1);
    return () => {
      setStageHostCount((c) => Math.max(0, c - 1));
    };
  }, []);

  // Synchronous ref mirror so callers receive accurate return values immediately.
  const tabsRef = useRef<ClientTab[]>(tabs);
  tabsRef.current = tabs;
  const activeIdRef = useRef<string | null>(activeClientTabId);
  activeIdRef.current = activeClientTabId;

  const openClientTab = useCallback((input: OpenClientTabInput): ClientTab => {
    const id = buildClientTabId(input.kind, input.hostKey);
    const shouldFocus = input.focus !== false;
    const prev = tabsRef.current;
    const existingIdx = prev.findIndex((t) => t.id === id);

    let resultTab: ClientTab;
    let nextTabs: ClientTab[];

    if (existingIdx >= 0) {
      const existing = prev[existingIdx];
      resultTab = {
        ...existing,
        ...(input.title?.trim() ? { title: input.title.trim() } : {}),
        ...(input.hostKey !== undefined ? { hostKey: input.hostKey } : {}),
        ...(input.hostId !== undefined ? { hostId: input.hostId } : {}),
        ...(input.hostName !== undefined ? { hostName: input.hostName } : {}),
        ...(input.settingsSection !== undefined
          ? { settingsSection: input.settingsSection }
          : {}),
        ...(input.meta !== undefined
          ? { meta: { ...(existing.meta ?? {}), ...input.meta } }
          : {}),
      };
      nextTabs = [...prev];
      nextTabs[existingIdx] = resultTab;
    } else {
      resultTab = {
        id,
        kind: input.kind,
        title: input.title?.trim() || defaultClientTabTitle(input),
        ...(input.hostKey !== undefined ? { hostKey: input.hostKey } : {}),
        ...(input.hostId !== undefined ? { hostId: input.hostId } : {}),
        ...(input.hostName !== undefined ? { hostName: input.hostName } : {}),
        ...(input.kind === "settings"
          ? { settingsSection: input.settingsSection ?? "general" }
          : input.settingsSection !== undefined
            ? { settingsSection: input.settingsSection }
            : {}),
        ...(input.meta !== undefined ? { meta: { ...input.meta } } : {}),
      };
      nextTabs = [...prev, resultTab];
    }

    tabsRef.current = nextTabs;
    setTabs(nextTabs);

    if (shouldFocus) {
      activeIdRef.current = id;
      setActiveClientTabId(id);
    }
    if (input.splitBeside !== undefined) {
      setSplitBesideState(input.splitBeside);
    }
    if (input.splitDir !== undefined) {
      setSplitDirState(input.splitDir);
    }
    return resultTab;
  }, []);

  const focusClientTab = useCallback((id: string | null): boolean => {
    if (id === null) {
      activeIdRef.current = null;
      setActiveClientTabId(null);
      return true;
    }
    if (!tabsRef.current.some((t) => t.id === id)) {
      return false;
    }
    activeIdRef.current = id;
    setActiveClientTabId(id);
    return true;
  }, []);

  const closeClientTab = useCallback((id: string): boolean => {
    const prev = tabsRef.current;
    const idx = prev.findIndex((t) => t.id === id);
    if (idx < 0) return false;

    const nextTabs = [...prev.slice(0, idx), ...prev.slice(idx + 1)];
    tabsRef.current = nextTabs;
    setTabs(nextTabs);

    if (activeIdRef.current === id) {
      const replacement = nextTabs[Math.max(0, idx - 1)] ?? nextTabs[0] ?? null;
      const nextActive = replacement?.id ?? null;
      activeIdRef.current = nextActive;
      setActiveClientTabId(nextActive);
    }

    if (nextTabs.length === 0) {
      setSplitBesideState(false);
    }
    return true;
  }, []);

  const closeClientTabsWhere = useCallback(
    (predicate: (tab: ClientTab) => boolean): number => {
      const prev = tabsRef.current;
      const nextTabs = prev.filter((t) => !predicate(t));
      const removedCount = prev.length - nextTabs.length;
      if (removedCount === 0) return 0;

      tabsRef.current = nextTabs;
      setTabs(nextTabs);

      if (activeIdRef.current && !nextTabs.some((t) => t.id === activeIdRef.current)) {
        const nextActive = nextTabs[nextTabs.length - 1]?.id ?? null;
        activeIdRef.current = nextActive;
        setActiveClientTabId(nextActive);
      }

      if (nextTabs.length === 0) {
        setSplitBesideState(false);
      }
      return removedCount;
    },
    [],
  );

  const updateClientTab = useCallback(
    (id: string, patch: UpdateClientTabPatch): boolean => {
      const prev = tabsRef.current;
      const idx = prev.findIndex((t) => t.id === id);
      if (idx < 0) return false;
      const existing = prev[idx];
      const updated: ClientTab = {
        ...existing,
        ...(patch.title !== undefined && patch.title.trim()
          ? { title: patch.title.trim() }
          : {}),
        ...(patch.hostKey !== undefined ? { hostKey: patch.hostKey } : {}),
        ...(patch.hostId !== undefined ? { hostId: patch.hostId } : {}),
        ...(patch.hostName !== undefined ? { hostName: patch.hostName } : {}),
        ...(patch.settingsSection !== undefined
          ? { settingsSection: patch.settingsSection }
          : {}),
        ...(patch.meta !== undefined
          ? { meta: { ...(existing.meta ?? {}), ...patch.meta } }
          : {}),
      };
      const nextTabs = [...prev];
      nextTabs[idx] = updated;
      tabsRef.current = nextTabs;
      setTabs(nextTabs);
      return true;
    },
    [],
  );

  const closeAllClientTabs = useCallback(() => {
    tabsRef.current = [];
    activeIdRef.current = null;
    setTabs([]);
    setActiveClientTabId(null);
    setSplitBesideState(false);
  }, []);

  const setSplitBeside = useCallback(
    (split: boolean, dir?: ClientTabSplitDir) => {
      setSplitBesideState(split);
      if (dir) {
        setSplitDirState(dir);
      }
      if (split && activeIdRef.current === null && tabsRef.current.length > 0) {
        const fallback = tabsRef.current[tabsRef.current.length - 1].id;
        activeIdRef.current = fallback;
        setActiveClientTabId(fallback);
      }
    },
    [],
  );

  const setSplitDir = useCallback((dir: ClientTabSplitDir) => {
    setSplitDirState(dir);
  }, []);

  const setSplitRatio = useCallback((ratio: number) => {
    setSplitRatioState(clampSplitRatio(ratio));
  }, []);

  const activeClientTab = useMemo(
    () => (activeClientTabId ? tabs.find((t) => t.id === activeClientTabId) ?? null : null),
    [tabs, activeClientTabId],
  );

  const value = useMemo<ClientTabsContextValue>(
    () => ({
      tabs,
      activeClientTabId,
      activeClientTab,
      splitBeside,
      splitDir,
      splitRatio,
      hasStageHost: stageHostCount > 0,
      openClientTab,
      focusClientTab,
      closeClientTab,
      closeClientTabsWhere,
      updateClientTab,
      closeAllClientTabs,
      setSplitBeside,
      setSplitDir,
      setSplitRatio,
      registerStageHost,
    }),
    [
      tabs,
      activeClientTabId,
      activeClientTab,
      splitBeside,
      splitDir,
      splitRatio,
      stageHostCount,
      openClientTab,
      focusClientTab,
      closeClientTab,
      closeClientTabsWhere,
      updateClientTab,
      closeAllClientTabs,
      setSplitBeside,
      setSplitDir,
      setSplitRatio,
      registerStageHost,
    ],
  );

  return (
    <ClientTabsContext.Provider value={value}>
      {children}
    </ClientTabsContext.Provider>
  );
}

export function useOptionalClientTabs(): ClientTabsContextValue | null {
  return useContext(ClientTabsContext);
}

export function useClientTabs(): ClientTabsContextValue {
  const ctx = useContext(ClientTabsContext);
  if (!ctx) {
    throw new Error("useClientTabs must be used within ClientTabsProvider");
  }
  return ctx;
}

/**
 * Registers the calling route-level stage (`GridV2ShellEntry`, `HostOverviewPage`)
 * as a native host for `GridV2ClientTabPane`, suppressing `AppLayout`'s
 * fallback inline client-tab stage for non-stage routes (`/plan/$id`, Not Found).
 */
export function useRegisterClientTabStageHost(): void {
  const ctx = useOptionalClientTabs();
  const registerStageHost = ctx?.registerStageHost;
  useEffect(() => {
    if (!registerStageHost) return;
    return registerStageHost();
  }, [registerStageHost]);
}
