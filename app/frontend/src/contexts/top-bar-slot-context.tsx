import { createContext, useContext, useEffect, useMemo, useRef, useState } from "react";
import type { ProjectSession, WindowInfo } from "@/types";

/**
 * TopBar slot context — the prop-delivery channel for the single persistent
 * `TopBar` mounted once at the root layout (`RootTopBar` in `app.tsx`), above
 * the router `<Outlet>`.
 */

export type TerminalToolbar = {
  connected: boolean;
  showTelemetry?: boolean;
  splitActive?: boolean;
  paneActions?: React.ReactNode;
};

export type TopBarSlot = {
  terminalToolbar?: TerminalToolbar;
  connected?: boolean;
  sessions: ProjectSession[];
  currentSession: ProjectSession | null;
  currentWindow: WindowInfo | null;
  sessionName: string;
  windowName: string;
  sidebarOpen: boolean;
  server: string;
  onNavigate: (windowId: string) => void;
  onToggleSidebar: () => void;
  /** Plan-mode metadata (registered by `PlanPage`; absent otherwise). */
  planName?: string;
  onRefreshPlan?: () => void;
} | null;

type TopBarSlotContextValue = {
  slot: TopBarSlot;
  setSlot: (slot: TopBarSlot) => void;
  notFound: boolean;
  setNotFound: (notFound: boolean) => void;
};

const TopBarSlotContext = createContext<TopBarSlotContextValue | null>(null);

export function TopBarSlotProvider({ children }: { children: React.ReactNode }) {
  const [slot, setSlotState] = useState<TopBarSlot>(null);
  const [notFound, setNotFoundState] = useState(false);

  const setSlotRef = useRef<((slot: TopBarSlot) => void) | null>(null);
  if (!setSlotRef.current) {
    setSlotRef.current = (next: TopBarSlot) => setSlotState(next);
  }
  const setNotFoundRef = useRef<((notFound: boolean) => void) | null>(null);
  if (!setNotFoundRef.current) {
    setNotFoundRef.current = (next: boolean) => setNotFoundState(next);
  }

  const value = useMemo<TopBarSlotContextValue>(
    () => ({
      slot,
      setSlot: setSlotRef.current!,
      notFound,
      setNotFound: setNotFoundRef.current!,
    }),
    [slot, notFound],
  );

  return (
    <TopBarSlotContext.Provider value={value}>
      {children}
    </TopBarSlotContext.Provider>
  );
}

export function useTopBarSlot(): TopBarSlot {
  const ctx = useContext(TopBarSlotContext);
  if (!ctx) {
    throw new Error("useTopBarSlot must be used within TopBarSlotProvider");
  }
  return ctx.slot;
}

export function useTopBarNotFound(): boolean {
  const ctx = useContext(TopBarSlotContext);
  if (!ctx) {
    throw new Error("useTopBarNotFound must be used within TopBarSlotProvider");
  }
  return ctx.notFound;
}

export function useSignalTopBarNotFound(): void {
  const ctx = useContext(TopBarSlotContext);
  if (!ctx) {
    throw new Error("useSignalTopBarNotFound must be used within TopBarSlotProvider");
  }
  const { setNotFound } = ctx;
  useEffect(() => {
    setNotFound(true);
    return () => setNotFound(false);
  }, [setNotFound]);
}

export function useRegisterTopBarSlot(slot: NonNullable<TopBarSlot>): void {
  const ctx = useContext(TopBarSlotContext);
  if (!ctx) {
    throw new Error("useRegisterTopBarSlot must be used within TopBarSlotProvider");
  }
  const { setSlot } = ctx;
  useEffect(() => {
    setSlot(slot);
    return () => setSlot(null);
  }, [setSlot, slot]);
}

export function useOptionalRegisterTopBarSlot(slot: NonNullable<TopBarSlot>): void {
  const ctx = useContext(TopBarSlotContext);
  const setSlot = ctx?.setSlot;
  useEffect(() => {
    if (!setSlot) return;
    setSlot(slot);
    return () => setSlot(null);
  }, [setSlot, slot]);
}
