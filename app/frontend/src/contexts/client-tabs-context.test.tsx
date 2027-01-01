import { act, cleanup, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  buildClientTabId,
  CLIENT_TAB_ID_PREFIX,
  ClientTabsProvider,
  defaultClientTabTitle,
  isClientTabId,
  useClientTabs,
} from "./client-tabs-context";

function wrapper({ children }: { children: ReactNode }) {
  return <ClientTabsProvider>{children}</ClientTabsProvider>;
}

describe("ClientTabsContext", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    localStorage.clear();
  });

  it("opens, deduplicates, updates, focuses, and closes ephemeral client-local tabs strictly in memory", () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    const setItemSpy = vi.spyOn(Storage.prototype, "setItem");

    const { result } = renderHook(() => useClientTabs(), { wrapper });

    expect(result.current.tabs).toEqual([]);
    expect(result.current.activeClientTabId).toBeNull();
    expect(result.current.splitBeside).toBe(false);

    // Open Welcome (singleton)
    let welcomeId = "";
    act(() => {
      const tab = result.current.openClientTab({ kind: "welcome" });
      welcomeId = tab.id;
    });
    expect(welcomeId).toBe("client:welcome");
    expect(isClientTabId(welcomeId)).toBe(true);
    expect(welcomeId).not.toMatch(/^tab_/);
    expect(result.current.activeClientTab?.title).toBe("Welcome");

    // Re-opening Welcome deduplicates instead of creating a second tab
    act(() => {
      result.current.openClientTab({ kind: "welcome" });
    });
    expect(result.current.tabs).toHaveLength(1);

    // Open Settings (singleton) with custom section, then update section
    act(() => {
      result.current.openClientTab({
        kind: "settings",
        settingsSection: "appearance",
      });
    });
    expect(result.current.tabs).toHaveLength(2);
    expect(result.current.activeClientTabId).toBe("client:settings");
    expect(result.current.activeClientTab?.settingsSection).toBe("appearance");

    act(() => {
      const ok = result.current.updateClientTab("client:settings", {
        settingsSection: "hosts",
        meta: { anchor: "link" },
      });
      expect(ok).toBe(true);
    });
    expect(result.current.activeClientTab?.settingsSection).toBe("hosts");
    expect(result.current.activeClientTab?.meta).toEqual({ anchor: "link" });

    // Open per-host Host Overview and Host Recovery for two distinct hosts
    act(() => {
      result.current.openClientTab({
        kind: "host-overview",
        hostKey: "host_a",
        hostId: "host_aaaaaaaaaaaa",
        hostName: "aws-01",
      });
      result.current.openClientTab({
        kind: "host-recovery",
        hostKey: "host_b",
        hostId: "host_bbbbbbbbbbbb",
        hostName: "gpu-02",
      });
    });
    expect(result.current.tabs).toHaveLength(4);
    expect(result.current.tabs.map((t) => t.id)).toEqual([
      "client:welcome",
      "client:settings",
      "client:host-overview:host_a",
      "client:host-recovery:host_b",
    ]);
    for (const t of result.current.tabs) {
      expect(t.id.startsWith(CLIENT_TAB_ID_PREFIX)).toBe(true);
      expect(t.id).not.toMatch(/^tab_/);
    }
    expect(result.current.tabs[2].title).toBe("aws-01 · Host");
    expect(result.current.tabs[3].title).toBe("gpu-02 · Recovery");

    // Focus null returns focus to host stage without closing client tabs
    act(() => {
      expect(result.current.focusClientTab(null)).toBe(true);
    });
    expect(result.current.activeClientTabId).toBeNull();
    expect(result.current.tabs).toHaveLength(4);

    // Focusing an unknown ID returns false
    act(() => {
      expect(result.current.focusClientTab("client:nonexistent")).toBe(false);
    });

    // Closing active tab selects adjacent remaining client tab
    act(() => {
      result.current.focusClientTab("client:settings");
      expect(result.current.closeClientTab("client:settings")).toBe(true);
    });
    expect(result.current.tabs).toHaveLength(3);
    expect(result.current.activeClientTabId).toBe("client:welcome");

    // Strictly zero network requests and zero localStorage persistence
    expect(fetchSpy).not.toHaveBeenCalled();
    expect(setItemSpy).not.toHaveBeenCalled();
  });

  it("supports split-beside-active-pane posture and resets split state when last tab closes", () => {
    const { result } = renderHook(() => useClientTabs(), { wrapper });

    act(() => {
      result.current.openClientTab({
        kind: "settings",
        splitBeside: true,
        splitDir: "v",
      });
    });
    expect(result.current.splitBeside).toBe(true);
    expect(result.current.splitDir).toBe("v");

    act(() => {
      result.current.setSplitRatio(0.95);
    });
    expect(result.current.splitRatio).toBe(0.8);

    act(() => {
      result.current.setSplitRatio(0.05);
    });
    expect(result.current.splitRatio).toBe(0.2);

    act(() => {
      result.current.closeClientTab("client:settings");
    });
    expect(result.current.tabs).toHaveLength(0);
    expect(result.current.activeClientTabId).toBeNull();
    expect(result.current.splitBeside).toBe(false);
  });

  it("generates deterministic client-local IDs and default titles", () => {
    expect(buildClientTabId("welcome")).toBe("client:welcome");
    expect(buildClientTabId("settings")).toBe("client:settings");
    expect(buildClientTabId("host-overview", "mac")).toBe("client:host-overview:mac");
    expect(buildClientTabId("host-recovery")).toBe("client:host-recovery");
    expect(defaultClientTabTitle({ kind: "host-overview", hostName: "MacBook" })).toBe(
      "MacBook · Host",
    );
    expect(defaultClientTabTitle({ kind: "host-recovery", hostName: "gpu-02" })).toBe(
      "gpu-02 · Recovery",
    );
  });
});
