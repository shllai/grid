import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import workspaceFixture from "@configs/fixtures/grid-v2/workspace.json";
import { ChromeProvider, useChromeState } from "@/contexts/chrome-context";
import { drainComposeStripAttachments } from "@/lib/compose-strip-events";
import type { GridTerminalMux } from "@/lib/gmux/grid-mux";
import type { HostConnection } from "@/lib/host-connection";
import type { ReconciledWorkspaceV2 } from "@/types/grid-v2";
import { GridV2TabView, isBoundHostResourceUrl } from "./grid-v2-tab-view";

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => vi.fn(),
  useMatches: () => [],
}));

const capturedMuxes: GridTerminalMux[] = [];
const capturedFocusRequests: Array<(() => void) | undefined> = [];
let muxChangeSubscriptions = 0;

vi.mock("@/components/grid-terminal/grid-terminal", async () => {
  const { useEffect } = await import("react");
  return {
    GridTerminal: ({
      mux,
      target,
      onFocusRequest,
    }: {
      mux: GridTerminalMux;
      target: string;
      onFocusRequest?: () => void;
    }) => {
      capturedMuxes.push(mux);
      capturedFocusRequests.push(onFocusRequest);
      useEffect(() => {
        muxChangeSubscriptions += 1;
      }, [mux]);
      return <div data-testid={`mock-grid-terminal-${target}`} />;
    },
  };
});

let currentConn: HostConnection;
vi.mock("@/lib/host-connection", async (orig) => {
  const actual = await orig<typeof import("@/lib/host-connection")>();
  return {
    ...actual,
    useHostConnection: () => currentConn,
  };
});

const withOrigin = workspaceFixture.with_origin as ReconciledWorkspaceV2;

function makeConn(): HostConnection {
  return {
    hostId: "host_y8m4k2qx7n3p",
    durableHostId: "host_y8m4k2qx7n3p",
    name: "aws-01",
    origin: "https://hk-aws-01.bat-ordinal.ts.net",
    wsOrigin: "wss://hk-aws-01.bat-ordinal.ts.net",
    canonicalUrl: "https://hk-aws-01.bat-ordinal.ts.net",
    mode: "bundled",
    negotiatedApiVersion: 2,
    health: null,
    status: "connected",
    error: null,
    errorCode: null,
  };
}

describe("GridV2TabView live terminal stability", () => {
  beforeEach(() => {
    capturedMuxes.length = 0;
    capturedFocusRequests.length = 0;
    muxChangeSubscriptions = 0;
    currentConn = makeConn();
  });

  afterEach(() => {
    cleanup();
  });

  it("preserves mux identity across new onFocusTab/hostConn object references and skips redundant onFocusTab when already focused", () => {
    const doc = withOrigin.workspace!;
    const tab = doc.tabs["tab_7kf3m9x2qp4d"];
    const rec = withOrigin.tabs!["tab_7kf3m9x2qp4d"];

    const onFocusA = vi.fn();
    const { rerender } = render(
      <GridV2TabView
        tab={tab}
        reconciled={rec}
        workspace={doc}
        selection={withOrigin.selection}
        liveViews
        onFocusTab={onFocusA}
      />,
    );

    expect(muxChangeSubscriptions).toBe(1);
    const firstMux = capturedMuxes[0];
    expect(firstMux).toBeDefined();

    // Clicking an already-focused terminal must NOT invoke onFocusTab
    const viewEl = screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d");
    fireEvent.mouseDown(viewEl);
    capturedFocusRequests[0]?.();
    expect(onFocusA).not.toHaveBeenCalled();

    // Re-render with fresh onFocusTab and fresh HostConnection object references (same hostKey/wsUrl)
    currentConn = makeConn();
    const onFocusB = vi.fn();
    rerender(
      <GridV2TabView
        tab={tab}
        reconciled={rec}
        workspace={doc}
        selection={{
          ...withOrigin.selection,
          focused_tab_id: "tab_8cj5t3b7hm2e",
        }}
        liveViews
        onFocusTab={onFocusB}
      />,
    );

    // Mux identity remained identical -> GridTerminal never unsubscribed/resubscribed!
    expect(capturedMuxes[1]).toBe(firstMux);
    expect(muxChangeSubscriptions).toBe(1);

    // Now that the terminal is unfocused, mouseDown calls the latest onFocusB ref
    fireEvent.mouseDown(viewEl);
    expect(onFocusB).toHaveBeenCalledWith("tab_7kf3m9x2qp4d");
    expect(onFocusA).not.toHaveBeenCalled();
  });

  it("renders GridV2PlanTabView for kind:plan and inline SettingsSurface (no role=dialog) for kind:settings", async () => {
    const doc = withOrigin.workspace!;
    const planTab = doc.tabs["tab_8cj5t3b7hm2e"];
    const settingsTab = doc.tabs["tab_5dq9g4k8ns3a"];
    const onUpdateSettingsSection = vi.fn();

    render(
      <div>
        <GridV2TabView
          tab={planTab}
          workspace={doc}
          selection={withOrigin.selection}
          liveViews={false}
          onFocusTab={vi.fn()}
        />
        <GridV2TabView
          tab={settingsTab}
          workspace={doc}
          selection={withOrigin.selection}
          liveViews={false}
          onFocusTab={vi.fn()}
          onUpdateSettingsSection={onUpdateSettingsSection}
        />
      </div>,
    );

    expect(screen.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toHaveAttribute(
      "data-tab-kind",
      "plan",
    );
    expect(screen.getByTestId("dag-viewport")).toBeInTheDocument();

    const settingsView = screen.getByTestId("grid-v2-tab-view-tab_5dq9g4k8ns3a");
    expect(settingsView).toHaveAttribute("data-tab-kind", "settings");
    expect(settingsView).toHaveAttribute("data-settings-section", "hosts");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByTestId("settings-surface")).toHaveAttribute("data-settings-mode", "tab");
    await waitFor(() =>
      expect(screen.getByTestId("settings-remote-panel")).toBeInTheDocument(),
    );
  });

  it("classifies bound host resources and renders them in an iframe over the host session", () => {
    const conn: HostConnection = {
      ...currentConn,
      origin: "https://vm-a.tail1234.ts.net",
      wsOrigin: "wss://vm-a.tail1234.ts.net",
      canonicalUrl: "https://vm-a.tail1234.ts.net",
      mode: "bundled",
    };
    expect(isBoundHostResourceUrl("/present/doc.html", conn)).toBe(true);
    expect(isBoundHostResourceUrl("https://vm-a.tail1234.ts.net/present/doc.html", conn)).toBe(true);
    expect(isBoundHostResourceUrl("https://example.com/page", conn)).toBe(false);

    const prevConn = currentConn;
    currentConn = conn;
    try {
      const doc = withOrigin.workspace!;
      const boundTab = {
        id: "tab_9ab1c2d3e4f5",
        page_id: "pg_3mx8k4qp9w2d",
        kind: "webview" as const,
        title: "Docs",
        webview: { url: "/present/doc.html" },
        created_at: "2027-01-01T00:00:00Z",
        updated_at: "2027-01-01T00:00:00Z",
      };
      render(
        <GridV2TabView
          tab={boundTab}
          workspace={doc}
          selection={{
            ...withOrigin.selection,
            focused_tab_id: boundTab.id,
            visible_tab_ids: [boundTab.id],
          }}
          liveViews
          onFocusTab={vi.fn()}
        />,
      );
      const iframe = screen.getByTestId("grid-v2-bound-resource-tab_9ab1c2d3e4f5");
      expect(iframe.tagName).toBe("IFRAME");
      expect(iframe).toHaveAttribute("src", "https://vm-a.tail1234.ts.net/present/doc.html");
    } finally {
      currentConn = prevConn;
    }
  });

  it("focuses target terminal Tab, expands collapsed Compose, and dispatches files on drop without blocking application/x-grid-tab+json", () => {
    localStorage.setItem("grid-compose-strip", "false");
    drainComposeStripAttachments();

    const doc = withOrigin.workspace!;
    const tab = doc.tabs["tab_7kf3m9x2qp4d"];
    const onFocusTab = vi.fn();
    const parentDrop = vi.fn();

    function ChromeProbe() {
      const { composeStripEnabled } = useChromeState();
      return <div data-testid="compose-enabled">{String(composeStripEnabled)}</div>;
    }

    render(
      <ChromeProvider>
        <ChromeProbe />
        <div onDrop={parentDrop}>
          <GridV2TabView
            tab={tab}
            reconciled={withOrigin.tabs?.["tab_7kf3m9x2qp4d"]}
            workspace={doc}
            selection={{
              ...withOrigin.selection,
              focused_tab_id: "tab_8cj5t3b7hm2e", // different tab currently focused
            }}
            liveViews={false}
            onFocusTab={onFocusTab}
          />
        </div>
      </ChromeProvider>,
    );

    expect(screen.getByTestId("compose-enabled")).toHaveTextContent("false");
    const viewEl = screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d");

    // Pane-rearrange drag passes through untouched
    const tabDt = {
      types: ["application/x-grid-tab+json"],
      files: [],
      dropEffect: "none",
    };
    fireEvent.dragOver(viewEl, { dataTransfer: tabDt });
    expect(viewEl).not.toHaveAttribute("data-file-drag-over");
    fireEvent.drop(viewEl, { dataTransfer: tabDt });
    expect(parentDrop).toHaveBeenCalledTimes(1);
    expect(onFocusTab).not.toHaveBeenCalled();

    // File drop highlights, focuses Tab, expands Compose, and queues attach batch for tab_7kf3m9x2qp4d
    const droppedFile = new File(["diff"], "patch.diff", { type: "text/plain" });
    const fileDt = {
      types: ["Files"],
      files: [droppedFile],
      dropEffect: "none",
    };
    fireEvent.dragOver(viewEl, { dataTransfer: fileDt });
    expect(viewEl).toHaveAttribute("data-file-drag-over", "true");
    expect(screen.getByTestId("grid-v2-tab-drop-overlay-tab_7kf3m9x2qp4d")).toBeInTheDocument();

    fireEvent.drop(viewEl, { dataTransfer: fileDt });
    expect(viewEl).not.toHaveAttribute("data-file-drag-over");
    expect(onFocusTab).toHaveBeenCalledWith("tab_7kf3m9x2qp4d");
    expect(screen.getByTestId("compose-enabled")).toHaveTextContent("true");
    expect(parentDrop).toHaveBeenCalledTimes(1); // stopped propagation on Files drop

    // Matching target drains the file; mismatched target leaves it queued
    expect(drainComposeStripAttachments("tab_other0000000")).toEqual([]);
    expect(drainComposeStripAttachments("tab_7kf3m9x2qp4d")).toEqual([droppedFile]);
    localStorage.clear();
  });
});
