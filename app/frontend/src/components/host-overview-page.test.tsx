import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { createContext } from "react";
import { render, screen, cleanup, fireEvent, waitFor } from "@testing-library/react";
import type { Service, ProjectSession, MetricsSnapshot } from "@/types";
import type { ServerInfo } from "@/api/client";
import type { ReconciledWorkspaceV2 } from "@/types/grid-v2";
import { ThemeProvider } from "@/contexts/theme-context";
import { ChromeProvider } from "@/contexts/chrome-context";
import { TopBarSlotProvider } from "@/contexts/top-bar-slot-context";
import { PaletteActionsProvider } from "@/contexts/palette-actions-context";
import { NewSheetProvider } from "@/contexts/new-sheet-context";
import { TestSettingsDialogProvider } from "@/test-utils/settings-dialog";
import { stubMatchMedia } from "@/test-utils/match-media";

const navigateMock = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigateMock,
  useRouterState: ({ select }: { select: (s: { location: { pathname: string } }) => unknown }) =>
    select({ location: { pathname: "/" } }),
}));

vi.mock("@/api/client", async () => {
  const actual = await vi.importActual<typeof import("@/api/client")>("@/api/client");
  return {
    ...actual,
    getDaemonAutostart: vi.fn().mockRejectedValue(new Error("not stubbed")),
    getHealth: vi.fn().mockResolvedValue({
      status: "ok",
      hostname: "test-host",
      product: "Grid",
      gmux: { available: true, version: "gmuxd version v0.1.3", running: 1 },
      tmux: { available: false, optional: true },
    }),
    getHopRepos: vi.fn().mockResolvedValue({ status: "missing", repos: [] }),
    scanHopRepos: vi.fn().mockResolvedValue({ status: "ready", repos: [] }),
    listPlans: vi.fn().mockResolvedValue({ configured: true, plans: [] }),
  };
});

vi.mock("@/api/grid-v2-client", async () => {
  const actual = await vi.importActual<typeof import("@/api/grid-v2-client")>("@/api/grid-v2-client");
  return {
    ...actual,
    fetchGridV2Workspace: vi.fn(),
    createGridV2Page: vi.fn(),
    createGridV2TopLeftTab: vi.fn(),
    reorderGridV2Pages: vi.fn(),
  };
});

const addToastMock = vi.fn();
vi.mock("@/components/toast", () => ({
  useToast: () => ({ addToast: addToastMock }),
  useOptionalToast: () => ({ addToast: addToastMock }),
}));

let mockServices: Service[] = [];
let mockServers: ServerInfo[] = [];
let mockSessionsByServer: Map<string, ProjectSession[]> = new Map();
let mockHostMetrics: MetricsSnapshot | null = null;
const attachServerMock = vi.fn();
const restartNowMock = vi.fn().mockResolvedValue({ status: "ok" });

vi.mock("@/contexts/session-context", () => ({
  SessionContext: createContext(null),
  useHostMetrics: () => mockHostMetrics,
  useHostServices: () => mockServices,
  useTailscale: () => null,
  usePlansGen: () => 0,
  useMetrics: () => null,
  useUpdateNotification: () => ({ daemonVersion: null }),
  useSessionContext: () => ({
    servers: mockServers,
    serversLoaded: true,
    refreshServers: vi.fn(),
    markServerPending: vi.fn(),
    sessionsByServer: mockSessionsByServer,
    sessionOrderByServer: new Map<string, string[]>(),
    isConnectedByServer: new Map(mockServers.map((s) => [s.name, true])),
    attachServer: attachServerMock,
    subscribeStatusRefresh: () => () => {},
    subscribeNotify: () => () => {},
    subscribeOpenURL: () => () => {},
    daemonVersion: "4.0.0",
    daemonStarted: null,
    daemonPort: null,
    restartNow: restartNowMock,
  }),
}));

vi.mock("@/components/host-metrics", () => ({
  HostMetrics: () => null,
  formatUptime: (s: number) => `${Math.floor(s / 60)}m`,
}));

import { HostOverviewPage } from "./host-overview-page";
import { getHopRepos, listPlans } from "@/api/client";
import {
  createGridV2Page,
  createGridV2TopLeftTab,
  fetchGridV2Workspace,
} from "@/api/grid-v2-client";
import { InstanceNameValueProvider, type InstanceName } from "@/contexts/instance-name-context";

const HOST_ID = "host_y8m4k2qx7n3p";
const PAGE_ID = "pg_3mx8k4qp9w2d";
const TAB_ID = "tab_7kf3m9x2qp4d";

function sampleWorkspaceV2(withPage = false): ReconciledWorkspaceV2 {
  return {
    store_state: "ok",
    workspace: {
      schema_version: 3,
      host_id: HOST_ID,
      rev: withPage ? 2 : 1,
      updated_at: "2026-12-31T00:00:00Z",
      name: "dev-host",
      selected_page_id: withPage ? PAGE_ID : "",
      page_order: withPage ? [PAGE_ID] : [],
      pages: withPage
        ? {
            [PAGE_ID]: {
              id: PAGE_ID,
              title: "Release",
              focused_pane_id: "pane_01",
              focused_tab_id: TAB_ID,
              layout: {
                type: "pane",
                id: "pane_01",
                active_tab_id: TAB_ID,
                tab_ids: [TAB_ID],
              },
              created_at: "",
              updated_at: "",
            },
          }
        : {},
      tabs: withPage
        ? {
            [TAB_ID]: {
              id: TAB_ID,
              page_id: PAGE_ID,
              kind: "terminal",
              title: "Shell",
              created_at: "",
              updated_at: "",
            },
          }
        : {},
      plan_bindings: [],
    },
    selection: {
      selected_page_id: withPage ? PAGE_ID : "",
      focused_tab_id: withPage ? TAB_ID : "",
      visible_tab_ids: withPage ? [TAB_ID] : [],
    },
    tabs: {},
    engine: { reachable: true, status: "running" },
  };
}

function renderPage(
  instance: InstanceName = {
    instanceName: null,
    hostname: "test-host",
    displayName: "test-host",
    setInstanceName: vi.fn(),
  },
) {
  return render(
    <ThemeProvider>
      <ChromeProvider>
        <TopBarSlotProvider>
          <PaletteActionsProvider globalActions={[]}>
            <NewSheetProvider>
              <TestSettingsDialogProvider>
                <InstanceNameValueProvider value={instance}>
                  <HostOverviewPage />
                </InstanceNameValueProvider>
              </TestSettingsDialogProvider>
            </NewSheetProvider>
          </PaletteActionsProvider>
        </TopBarSlotProvider>
      </ChromeProvider>
    </ThemeProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  stubMatchMedia();
  mockServices = [];
  mockServers = [];
  mockSessionsByServer = new Map();
  mockHostMetrics = null;
  vi.mocked(fetchGridV2Workspace).mockResolvedValue(sampleWorkspaceV2(false));
  vi.mocked(getHopRepos).mockResolvedValue({ status: "missing", repos: [] });
  vi.mocked(listPlans).mockResolvedValue({ configured: true, plans: [] });
});

afterEach(() => {
  cleanup();
});

describe("HostOverviewPage (Grid Pages v2)", () => {
  it("renders Pages from GET /api/grid/workspace and navigates on click", async () => {
    vi.mocked(fetchGridV2Workspace).mockResolvedValue(sampleWorkspaceV2(true));
    renderPage();

    const card = await screen.findByTestId(`grid-page-card-${PAGE_ID}`);
    expect(card).toHaveTextContent("Release");
    expect(card).toHaveTextContent("1 tab");
    fireEvent.click(card);
    expect(navigateMock).toHaveBeenCalledWith({
      to: "/workspace/$workspace/$tab",
      params: { workspace: HOST_ID, tab: TAB_ID },
    });
  });

  it("opens a listening TCP service into a top-left webview Tab on an existing Page", async () => {
    mockServices = [{ port: 3000, process: "vite" } as Service];
    vi.mocked(fetchGridV2Workspace).mockResolvedValue(sampleWorkspaceV2(true));
    vi.mocked(createGridV2TopLeftTab).mockResolvedValue({
      workspace: sampleWorkspaceV2(true).workspace!,
      page: sampleWorkspaceV2(true).workspace!.pages[PAGE_ID],
      tab: {
        id: "tab_8mg4n8y3rq5e",
        page_id: PAGE_ID,
        kind: "webview",
        title: "port-3000",
        webview: { url: "/proxy/3000/" },
        created_at: "",
        updated_at: "",
      },
      selection: { selected_page_id: PAGE_ID, focused_tab_id: "tab_8mg4n8y3rq5e", visible_tab_ids: ["tab_8mg4n8y3rq5e"] },
      idempotent_replay: false,
    });

    renderPage();
    await screen.findByTestId(`grid-page-card-${PAGE_ID}`);
    fireEvent.click(screen.getByRole("button", { name: "Open in tab" }));

    await waitFor(() =>
      expect(createGridV2TopLeftTab).toHaveBeenCalledWith(2, PAGE_ID, {
        kind: "webview",
        title: "port-3000",
        webview: { url: "/proxy/3000/" },
      }),
    );
    await waitFor(() =>
      expect(navigateMock).toHaveBeenCalledWith({
        to: "/workspace/$workspace/$tab",
        params: { workspace: HOST_ID, tab: "tab_8mg4n8y3rq5e" },
      }),
    );
  });

  it("creates a solo Services Page when opening a service on an empty host", async () => {
    mockServices = [{ port: 8080, process: "api" } as Service];
    vi.mocked(createGridV2Page).mockResolvedValue({
      workspace: sampleWorkspaceV2(true).workspace!,
      page: sampleWorkspaceV2(true).workspace!.pages[PAGE_ID],
      tab: {
        id: TAB_ID,
        page_id: PAGE_ID,
        kind: "webview",
        title: "port-8080",
        webview: { url: "/proxy/8080/" },
        created_at: "",
        updated_at: "",
      },
      selection: { selected_page_id: PAGE_ID, focused_tab_id: TAB_ID, visible_tab_ids: [TAB_ID] },
      idempotent_replay: false,
    });

    renderPage();
    await waitFor(() => expect(fetchGridV2Workspace).toHaveBeenCalled());
    fireEvent.click(screen.getByRole("button", { name: "Open in tab" }));

    await waitFor(() =>
      expect(createGridV2Page).toHaveBeenCalledWith({
        expected_rev: 1,
        title: "Services",
        tab: {
          kind: "webview",
          title: "port-8080",
          webview: { url: "/proxy/8080/" },
        },
      }),
    );
  });

  it("does not render legacy Import from tmux section", async () => {
    renderPage();
    await waitFor(() => expect(fetchGridV2Workspace).toHaveBeenCalled());
    expect(screen.queryByTestId("host-import-tmux-section")).toBeNull();
  });
});
