import { createContext, useContext, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useNavigate, useRouter, useSearch } from "@tanstack/react-router";
import {
  buildClientTabId,
  useOptionalClientTabs,
} from "@/contexts/client-tabs-context";
import { discardPresetsIntentOutside } from "@/lib/agent-presets-intent";
import {
  agentPresetName,
  parseSettingsAddress,
  serializeSettingsAddress,
  SETTINGS_PLACES,
  SETTINGS_SEARCH_KEY,
  type SettingsAddress,
  type SettingsAddressInput,
  type SettingsTab,
} from "@/lib/settings-address";
import { onShellOpenSettings } from "@/lib/shell";

export type { SettingsTab } from "@/lib/settings-address";

export const CLIENT_SETTINGS_TAB_ID = buildClientTabId("settings");

export type OpenSettings = (address?: SettingsAddressInput, options?: { quiet?: boolean }) => void;

export type SettingsDialogState = {
  isOpen: boolean;
  activeTab: SettingsTab;
  address: SettingsAddress;
  serializedAddress: string;
  /** Bumps when an explicit open names the place already showing, so the
   *  anchor resolver re-runs (focus + scroll) without a history entry. */
  arrival: number;
  quietAddress: { readonly current: string | undefined };
  cancelArrivalRef: React.RefObject<(() => void) | null>;
  openSettings: OpenSettings;
  closeSettings: () => void;
  setActiveTab: (tab: SettingsTab) => void;
};

export const SettingsDialogContext = createContext<SettingsDialogState | null>(null);

export function SettingsDialogProvider({ children, onOpenRequest }: {
  children: React.ReactNode;
  onOpenRequest?: () => void;
}) {
  const navigate = useNavigate();
  const { history } = useRouter();
  const clientTabs = useOptionalClientTabs();
  const rawAddress = useSearch({ strict: false })[SETTINGS_SEARCH_KEY];

  const clientSettingsTab = clientTabs?.tabs.find((t) => t.id === CLIENT_SETTINGS_TAB_ID) ?? null;
  const isClientSettingsVisible = Boolean(
    clientSettingsTab &&
      clientTabs &&
      (clientTabs.activeClientTabId === CLIENT_SETTINGS_TAB_ID ||
        (clientTabs.splitBeside &&
          clientTabs.activeClientTabId === null &&
          clientTabs.tabs[clientTabs.tabs.length - 1]?.id === CLIENT_SETTINGS_TAB_ID)),
  );

  const isOpen = rawAddress !== undefined || isClientSettingsVisible;
  const effectiveRawAddress =
    rawAddress !== undefined
      ? rawAddress
      : isClientSettingsVisible
        ? clientSettingsTab?.settingsSection
        : undefined;
  const address = useMemo(() => parseSettingsAddress(effectiveRawAddress), [effectiveRawAddress]);
  const serializedAddress = serializeSettingsAddress(address);
  const presetName = isOpen ? agentPresetName(address) : undefined;
  const [arrival, setArrival] = useState(0);
  const quietAddress = useRef<string>(undefined);
  const cancelArrivalRef = useRef<(() => void) | null>(null);

  const didInitialUrlSyncRef = useRef(false);
  const prevRawAddressRef = useRef<string | undefined>(rawAddress);
  const clearingUrlForUnfocusRef = useRef(false);
  const prevClientSettingsVisibleRef = useRef<boolean>(isClientSettingsVisible);
  const prevClientSettingsSectionRef = useRef<string | undefined>(
    clientSettingsTab?.settingsSection,
  );

  useLayoutEffect(() => history.subscribe(({ action, location }) => {
    if (quietAddress.current === undefined) return;
    const sameAddress = new URLSearchParams(location.search).get(SETTINGS_SEARCH_KEY) === quietAddress.current;
    if (action.type === "REPLACE" && sameAddress) return;
    quietAddress.current = undefined;
    // Traversal can return to the same Settings address on another history entry.
    if (sameAddress && action.type !== "PUSH") setArrival((n) => n + 1);
  }), [history]);

  useLayoutEffect(() => {
    discardPresetsIntentOutside(presetName, isOpen && address.tab === "agents");
  }, [isOpen, address.tab, presetName]);

  useLayoutEffect(() => {
    if (isOpen) onOpenRequest?.();
  }, [isOpen, onOpenRequest]);

  const updateSearch = useCallback((nextAddress: string | undefined, replace: boolean) => {
    void navigate({
      // Fuzzy Not Found matches can have a shorter route template than the URL.
      to: ".",
      unsafeRelative: "path",
      hash: true,
      resetScroll: false,
      hashScrollIntoView: false,
      search: (previous: Record<string, unknown>) => {
        const next = { ...previous };
        if (nextAddress === undefined) delete next[SETTINGS_SEARCH_KEY];
        else next[SETTINGS_SEARCH_KEY] = nextAddress;
        return next;
      },
      replace,
    });
  }, [navigate]);

  // URL -> ClientTabs sync (deep links, reload, browser Back/Forward).
  useLayoutEffect(() => {
    if (!clientTabs) return;
    const isInitial = !didInitialUrlSyncRef.current;
    didInitialUrlSyncRef.current = true;
    const prevRaw = prevRawAddressRef.current;
    prevRawAddressRef.current = rawAddress;

    if (rawAddress !== undefined) {
      if (isInitial || rawAddress !== prevRaw) {
        const nextSection = serializeSettingsAddress(parseSettingsAddress(rawAddress));
        clientTabs.openClientTab({
          kind: "settings",
          settingsSection: nextSection,
          focus: true,
        });
      }
      return;
    }

    if (prevRaw !== undefined) {
      if (clearingUrlForUnfocusRef.current) {
        clearingUrlForUnfocusRef.current = false;
        return;
      }
      clientTabs.closeClientTab(CLIENT_SETTINGS_TAB_ID);
    }
  }, [clientTabs, rawAddress]);

  // ClientTabs -> URL sync (tab close ×, unfocus docked pill, refocus pill, direct openClientTab).
  useEffect(() => {
    if (!clientTabs) return;
    const wasVisible = prevClientSettingsVisibleRef.current;
    prevClientSettingsVisibleRef.current = isClientSettingsVisible;
    const prevSection = prevClientSettingsSectionRef.current;
    const currentSection = clientSettingsTab?.settingsSection;
    prevClientSettingsSectionRef.current = currentSection;

    if (wasVisible && !isClientSettingsVisible) {
      if (rawAddress !== undefined) {
        if (clientSettingsTab !== null) {
          clearingUrlForUnfocusRef.current = true;
        }
        updateSearch(undefined, true);
      }
      return;
    }

    if (!wasVisible && isClientSettingsVisible) {
      const normalized = serializeSettingsAddress(
        parseSettingsAddress(currentSection ?? SETTINGS_PLACES.general),
      );
      if (
        rawAddress === undefined ||
        serializeSettingsAddress(parseSettingsAddress(rawAddress)) !== normalized
      ) {
        updateSearch(normalized, true);
      }
      return;
    }

    if (
      wasVisible &&
      isClientSettingsVisible &&
      currentSection !== undefined &&
      currentSection !== prevSection
    ) {
      const normalized = serializeSettingsAddress(parseSettingsAddress(currentSection));
      if (
        rawAddress === undefined ||
        serializeSettingsAddress(parseSettingsAddress(rawAddress)) !== normalized
      ) {
        updateSearch(normalized, true);
      }
    }
  }, [clientSettingsTab, clientTabs, isClientSettingsVisible, rawAddress, updateSearch]);

  const openSettings = useCallback<OpenSettings>((input, options) => {
    const next = serializeSettingsAddress(input ?? SETTINGS_PLACES.general);
    if (isOpen && options?.quiet) {
      if (input === undefined) return;
      quietAddress.current = next;
      cancelArrivalRef.current?.();
      if (clientTabs) {
        clientTabs.openClientTab({ kind: "settings", settingsSection: next, focus: true });
      }
      if (next !== serializedAddress) updateSearch(next, true);
      return;
    }
    quietAddress.current = undefined;
    onOpenRequest?.();
    if (isOpen && input === undefined) {
      if (clientTabs) {
        clientTabs.openClientTab({ kind: "settings", focus: true });
      }
      return;
    }
    if (clientTabs) {
      clientTabs.openClientTab({ kind: "settings", settingsSection: next, focus: true });
    }
    if (!isOpen || next !== serializedAddress) updateSearch(next, isOpen);
    else setArrival((n) => n + 1);
  }, [clientTabs, isOpen, onOpenRequest, serializedAddress, updateSearch]);

  const closeSettings = useCallback(() => {
    quietAddress.current = undefined;
    if (clientTabs) {
      clientTabs.closeClientTab(CLIENT_SETTINGS_TAB_ID);
    }
    if (rawAddress !== undefined) updateSearch(undefined, true);
  }, [clientTabs, rawAddress, updateSearch]);

  const setActiveTab = useCallback((tab: SettingsTab) => openSettings(tab), [openSettings]);
  const openSettingsRef = useRef(openSettings);
  openSettingsRef.current = openSettings;

  useEffect(() => {
    return onShellOpenSettings((tab) => {
      openSettingsRef.current(tab);
    });
  }, []);

  const value = useMemo<SettingsDialogState>(() => ({
    isOpen,
    activeTab: address.tab,
    address,
    serializedAddress,
    arrival,
    quietAddress,
    cancelArrivalRef,
    openSettings,
    closeSettings,
    setActiveTab,
  }), [isOpen, address, serializedAddress, arrival, openSettings, closeSettings, setActiveTab]);

  return <SettingsDialogContext.Provider value={value}>{children}</SettingsDialogContext.Provider>;
}

const INERT_SETTINGS_DIALOG: SettingsDialogState = {
  isOpen: false,
  activeTab: SETTINGS_PLACES.general.tab,
  address: SETTINGS_PLACES.general,
  serializedAddress: serializeSettingsAddress(SETTINGS_PLACES.general),
  arrival: 0,
  quietAddress: { current: undefined },
  cancelArrivalRef: { current: null },
  openSettings: () => {},
  closeSettings: () => {},
  setActiveTab: () => {},
};

export function useSettingsDialog(): SettingsDialogState {
  return useContext(SettingsDialogContext) ?? INERT_SETTINGS_DIALOG;
}
