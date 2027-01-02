import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, fireEvent, waitFor, cleanup, act } from "@testing-library/react";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from "@tanstack/react-router";
import { ToastProvider } from "@/components/toast";
import { ChromeProvider } from "@/contexts/chrome-context";
import {
  ClientTabsProvider,
  useClientTabs,
  type ClientTab,
} from "@/contexts/client-tabs-context";
import {
  SettingsDialogProvider,
  useSettingsDialog,
} from "@/contexts/settings-dialog-context";
import { ThemeProvider } from "@/contexts/theme-context";
import { GridV2ClientTabPane } from "@/components/grid/v2/grid-v2-client-tab-pane";
import {
  ClientSettingsTab,
  type SettingsHostOption,
} from "@/components/client-tabs/settings-tab";
import {
  GRID_CLIENT_API_CURRENT,
  getActiveHostConnection,
  resetActiveHostConnectionForTest,
  setActiveHostConnection,
  type HostConnection,
} from "@/lib/host-connection";
import { validateAppLayoutSearch } from "@/lib/settings-address";
import { stubMatchMedia } from "@/test-utils/match-media";

function makeHostConn(id: string, name: string, origin: string): HostConnection {
  return {
    hostId: id,
    durableHostId: id,
    name,
    origin,
    wsOrigin: origin.replace(/^http/, "ws"),
    canonicalUrl: origin,
    mode: "bundled",
    negotiatedApiVersion: GRID_CLIENT_API_CURRENT,
    health: null,
    status: "connected",
    error: null,
    errorCode: null,
  };
}

function makeOfflineHostConn(id: string, name: string, origin: string): HostConnection {
  return {
    ...makeHostConn(id, name, origin),
    status: "disconnected",
    error: "Connection refused",
  };
}

const DEFAULT_SETTINGS_TAB: ClientTab = {
  id: "client:settings",
  kind: "settings",
  title: "Settings",
  settingsSection: "general",
};

describe("ClientSettingsTab", () => {
  stubMatchMedia(() => false);

  beforeEach(() => {
    delete window.gridShell;
    localStorage.clear();
    resetActiveHostConnectionForTest();
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    localStorage.clear();
    delete window.gridShell;
    resetActiveHostConnectionForTest();
  });

  it("works offline with 0 hosts connected: disables/explains host scope picker, skips host fetches, and keeps Hosts/Appearance/Shortcuts functional", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockRejectedValue(
      new Error("unexpected network fetch while offline"),
    );

    render(
      <ThemeProvider>
        <ToastProvider>
          <ChromeProvider>
            <ClientTabsProvider initialTabs={[DEFAULT_SETTINGS_TAB]} initialActiveId="client:settings">
              <ClientSettingsTab tab={DEFAULT_SETTINGS_TAB} hostOptions={[]} />
            </ClientTabsProvider>
          </ChromeProvider>
        </ToastProvider>
      </ThemeProvider>,
    );

    // Zero modal dialog / aria-modal
    expect(screen.queryByRole("dialog")).toBeNull();

    // Host scope picker is disabled and explained
    const picker = screen.getByTestId("settings-host-scope-picker");
    expect(picker).toBeDisabled();
    expect(picker).toHaveTextContent("No host connected (offline)");
    expect(screen.getByTestId("settings-host-scope-offline-hint")).toHaveTextContent(
      /Offline · Hosts, Appearance & Shortcuts work without a host/,
    );

    // General shows offline notice and disables host-scoped switches
    expect(screen.getByTestId("settings-host-offline-notice")).toBeVisible();
    expect(screen.getByRole("switch", { name: "Auto-name tabs" })).toBeDisabled();
    expect(screen.getByRole("switch", { name: "PR watch" })).toBeDisabled();

    // Agents and All show offline notices without firing fetches
    fireEvent.click(screen.getByRole("tab", { name: "Agents" }));
    expect(screen.getByTestId("settings-host-offline-notice")).toHaveTextContent(
      /Agents settings require an online host/,
    );

    fireEvent.click(screen.getByRole("tab", { name: "All settings" }));
    expect(screen.getByTestId("settings-host-offline-notice")).toHaveTextContent(
      /All settings require an online host/,
    );

    // Appearance works 100% offline (theme + terminal font)
    fireEvent.click(screen.getByRole("tab", { name: "Appearance" }));
    expect(screen.queryByTestId("settings-host-offline-notice")).toBeNull();
    fireEvent.click(screen.getByTestId("theme-picker-trigger"));
    fireEvent.click(screen.getByText("Dracula"));
    expect(localStorage.getItem("grid-theme")).toBe("dracula");
    fireEvent.click(screen.getByRole("button", { name: "Increase terminal font" }));

    // Shortcuts works 100% offline
    fireEvent.click(screen.getByRole("tab", { name: "Shortcuts" }));
    expect(screen.getByTestId("settings-shortcuts-panel")).toBeVisible();

    // Hosts works 100% offline
    fireEvent.click(screen.getByRole("tab", { name: "Hosts" }));
    expect(screen.getByTestId("settings-remote-panel")).toBeVisible();
    expect(screen.getByTestId("settings-connections-offline-note")).toBeVisible();

    // Zero host-scoped network calls were issued while offline
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it("switches host scope online across connected hosts and routes GET/POST /api/settings to the selected host without mutating global activeConnection", async () => {
    const connA = makeHostConn("host_aaaaaaaaaaaa", "aws-01", "https://aws-01.example.test");
    const connB = makeHostConn("host_bbbbbbbbbbbb", "mac-studio", "https://mac-studio.example.test");
    const connOffline = makeOfflineHostConn("host_cccccccccccc", "gpu-box", "https://gpu.example.test");

    setActiveHostConnection(connA);

    const hostOptions: SettingsHostOption[] = [
      {
        hostKey: "host_aaaaaaaaaaaa",
        hostId: "host_aaaaaaaaaaaa",
        name: "aws-01",
        available: true,
        statusLabel: "Connected",
        connection: connA,
      },
      {
        hostKey: "host_bbbbbbbbbbbb",
        hostId: "host_bbbbbbbbbbbb",
        name: "mac-studio",
        available: true,
        statusLabel: "Connected",
        connection: connB,
      },
      {
        hostKey: "host_cccccccccccc",
        hostId: "host_cccccccccccc",
        name: "gpu-box",
        available: false,
        statusLabel: "Offline",
        connection: connOffline,
      },
    ];

    const calls: Array<{ method: string; url: string; body?: unknown }> = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method ?? "GET").toUpperCase();
      const body = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
      calls.push({ method, url, body });

      if (url.endsWith("/api/settings") && method === "GET") {
        const autoName = url.startsWith("https://mac-studio.example.test");
        return new Response(
          JSON.stringify({
            settings: [
              {
                key: "auto_name",
                kind: "bool",
                default: "false",
                description: "Auto-name tabs",
                category: "behavior",
                ui: true,
                live: true,
                value: autoName,
              },
            ],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      if (url.endsWith("/api/settings") && method === "POST") {
        return new Response(JSON.stringify({ ok: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    });

    render(
      <ThemeProvider>
        <ToastProvider>
          <ChromeProvider>
            <ClientTabsProvider initialTabs={[DEFAULT_SETTINGS_TAB]} initialActiveId="client:settings">
              <ClientSettingsTab tab={DEFAULT_SETTINGS_TAB} hostOptions={hostOptions} />
            </ClientTabsProvider>
          </ChromeProvider>
        </ToastProvider>
      </ThemeProvider>,
    );

    const picker = screen.getByTestId("settings-host-scope-picker") as HTMLSelectElement;
    expect(picker).toBeEnabled();
    expect(picker.value).toBe("host_aaaaaaaaaaaa");

    // Offline option is disabled
    const offlineOpt = Array.from(picker.options).find((o) => o.value === "host_cccccccccccc");
    expect(offlineOpt?.disabled).toBe(true);
    expect(offlineOpt?.textContent).toBe("gpu-box (Offline)");

    // Initial GET hits aws-01 and switch starts false
    await waitFor(() =>
      expect(calls.some((c) => c.method === "GET" && c.url === "https://aws-01.example.test/api/settings")).toBe(true),
    );
    expect(screen.getByRole("switch", { name: "Auto-name tabs" })).toHaveAttribute("aria-checked", "false");

    // Switch Host scope picker to mac-studio
    fireEvent.change(picker, { target: { value: "host_bbbbbbbbbbbb" } });

    await waitFor(() =>
      expect(calls.some((c) => c.method === "GET" && c.url === "https://mac-studio.example.test/api/settings")).toBe(true),
    );
    await waitFor(() =>
      expect(screen.getByRole("switch", { name: "Auto-name tabs" })).toHaveAttribute("aria-checked", "true"),
    );
    expect(screen.getByTestId("settings-host-scope-status")).toHaveTextContent("Editing host mac-studio");
    expect(screen.getByRole("button", { name: "mac-studio · this host" })).toBeInTheDocument();

    // Toggling Auto-name tabs POSTs to mac-studio (NOT aws-01)
    fireEvent.click(screen.getByRole("switch", { name: "Auto-name tabs" }));
    await waitFor(() =>
      expect(
        calls.some(
          (c) =>
            c.method === "POST" &&
            c.url === "https://mac-studio.example.test/api/settings" &&
            (c.body as { auto_name?: boolean })?.auto_name === false,
        ),
      ).toBe(true),
    );

    // Global active host connection stayed on aws-01 (sibling terminals unaffected)
    expect(getActiveHostConnection().origin).toBe("https://aws-01.example.test");
    // Zero POST /api/grid/tabs calls
    expect(calls.some((c) => c.url.includes("/api/grid/tabs"))).toBe(false);
  });

  it("renders and persists the localDaemon.autoStart toggle under Settings → Hosts → This computer (including offline)", async () => {
    const viewerChangeHandlers = new Set<(prefs: unknown) => void>();
    const getAutoStart = vi.fn().mockResolvedValue({ ok: true, autoStart: true });
    const setAutoStart = vi
      .fn()
      .mockResolvedValueOnce({ ok: true, autoStart: false })
      .mockResolvedValueOnce({ ok: false, error: "disk full" });

    window.gridShell = {
      version: "4.1.0",
      platform: "darwin",
      localDaemon: {
        status: vi.fn().mockResolvedValue({
          ok: true,
          status: { installed: true, state: "stopped", version: "4.1.0", origin: "http://127.0.0.1:6133" },
        }),
        start: vi.fn().mockResolvedValue({ ok: true }),
        restart: vi.fn().mockResolvedValue({ ok: true }),
        stop: vi.fn().mockResolvedValue({ ok: true }),
        getAutoStart,
        setAutoStart,
      },
      prefs: {
        get: vi.fn().mockResolvedValue({ ok: true, prefs: { localDaemon: { autoStart: true } } }),
        set: vi.fn().mockResolvedValue({ ok: true }),
        onViewerChange: vi.fn((cb: (prefs: unknown) => void) => {
          viewerChangeHandlers.add(cb);
          return () => {
            viewerChangeHandlers.delete(cb);
          };
        }),
      },
      hosts: {
        list: vi.fn().mockResolvedValue({ ok: true, hosts: [] }),
        check: vi.fn().mockResolvedValue({ ok: true, results: [] }),
        onChanged: vi.fn(() => () => {}),
      },
    };

    const hostsTab: ClientTab = {
      id: "client:settings",
      kind: "settings",
      title: "Settings",
      settingsSection: "hosts",
    };

    render(
      <ThemeProvider>
        <ToastProvider>
          <ChromeProvider>
            <ClientTabsProvider initialTabs={[hostsTab]} initialActiveId="client:settings">
              <ClientSettingsTab tab={hostsTab} hostOptions={[]} />
            </ClientTabsProvider>
          </ChromeProvider>
        </ToastProvider>
      </ThemeProvider>,
    );

    const toggle = await screen.findByRole("switch", {
      name: "Auto-start local server on app launch",
    });
    expect(toggle).toHaveAttribute("aria-checked", "true");
    await waitFor(() => expect(getAutoStart).toHaveBeenCalled());

    // Toggle off -> writes localDaemon.autoStart = false
    fireEvent.click(toggle);
    await waitFor(() => expect(setAutoStart).toHaveBeenCalledWith(false));
    expect(toggle).toHaveAttribute("aria-checked", "false");

    // External viewer-pref sync flips it back on
    act(() => {
      for (const cb of viewerChangeHandlers) {
        cb({ localDaemon: { autoStart: true } });
      }
    });
    expect(toggle).toHaveAttribute("aria-checked", "true");

    // Failed write rolls back and shows inline error
    fireEvent.click(toggle);
    await waitFor(() => expect(setAutoStart).toHaveBeenCalledTimes(2));
    expect(toggle).toHaveAttribute("aria-checked", "true");
    expect(screen.getByRole("alert")).toHaveTextContent(/Failed to update local server auto-start/);
  });

  it("routes ?settings=<section> URL deep links into the ephemeral client-local Settings tab and syncs close, Back, and tab switching with zero POST /api/grid/tabs", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ settings: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    function DeepLinkProbe() {
      const { openSettings } = useSettingsDialog();
      const { openClientTab, activeClientTabId, tabs } = useClientTabs();
      return (
        <div className="flex flex-col h-full">
          <button type="button" onClick={() => openSettings("shortcuts")}>
            Open shortcuts
          </button>
          <button type="button" onClick={() => openClientTab({ kind: "welcome" })}>
            Open welcome
          </button>
          <span data-testid="probe-active-id">{activeClientTabId ?? ""}</span>
          <span data-testid="probe-tab-ids">{tabs.map((t) => t.id).join(",")}</span>
          <GridV2ClientTabPane />
        </div>
      );
    }

    const root = createRootRoute();
    const layout = createRoute({
      getParentRoute: () => root,
      id: "layout",
      validateSearch: validateAppLayoutSearch,
      component: () => (
        <ThemeProvider>
          <ToastProvider>
            <ChromeProvider>
              <ClientTabsProvider>
                <SettingsDialogProvider>
                  <DeepLinkProbe />
                  <Outlet />
                </SettingsDialogProvider>
              </ClientTabsProvider>
            </ChromeProvider>
          </ToastProvider>
        </ThemeProvider>
      ),
    });
    const workspace = createRoute({
      getParentRoute: () => layout,
      path: "/workspace",
      component: () => <div data-testid="ws-outlet" />,
    });
    const routeTree = root.addChildren([layout.addChildren([workspace])]);
    const history = createMemoryHistory({ initialEntries: ["/workspace?settings=appearance"] });
    const router = createRouter({ routeTree, history });

    render(<RouterProvider router={router} />);

    // Deep link opens ephemeral client:settings tab on Appearance with zero role="dialog"
    const settingsView = await screen.findByTestId("grid-v2-client-view-settings");
    expect(settingsView).toHaveAttribute("data-settings-section", "appearance");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByTestId("probe-active-id")).toHaveTextContent("client:settings");

    // Switching to another client tab (Welcome) clears ?settings= while keeping the Settings pill
    fireEvent.click(screen.getByRole("button", { name: "Open welcome" }));
    await waitFor(() =>
      expect(screen.getByTestId("probe-active-id")).toHaveTextContent("client:welcome"),
    );
    await waitFor(() =>
      expect(new URLSearchParams(history.location.search).has("settings")).toBe(false),
    );
    expect(screen.getByTestId("probe-tab-ids")).toHaveTextContent("client:settings,client:welcome");

    // Clicking the Settings pill restores focus and ?settings=appearance
    fireEvent.click(screen.getByTestId("grid-v2-client-pill-client:settings"));
    await waitFor(() =>
      expect(new URLSearchParams(history.location.search).get("settings")).toBe("appearance"),
    );

    // Closing via toolbar × clears ?settings= and removes client:settings
    fireEvent.click(screen.getByTestId("grid-v2-client-toolbar-close-client:settings"));
    await waitFor(() =>
      expect(screen.queryByTestId("grid-v2-client-view-settings")).toBeNull(),
    );
    await waitFor(() =>
      expect(new URLSearchParams(history.location.search).has("settings")).toBe(false),
    );

    // Explicit open pushes history entry so Back closes client:settings
    fireEvent.click(screen.getByRole("button", { name: "Open shortcuts" }));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-client-view-settings")).toHaveAttribute(
        "data-settings-section",
        "shortcuts",
      ),
    );
    act(() => {
      history.back();
    });
    await waitFor(() =>
      expect(screen.queryByTestId("grid-v2-client-view-settings")).toBeNull(),
    );

    // Zero POST /api/grid/tabs calls across the entire lifecycle
    const gridTabPosts = fetchSpy.mock.calls.filter(([input, init]) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      return url.includes("/api/grid/tabs") && (init?.method ?? "GET").toUpperCase() === "POST";
    });
    expect(gridTabPosts).toEqual([]);
  });
});
