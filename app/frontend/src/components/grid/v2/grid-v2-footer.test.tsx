import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import workspaceFixture from "@configs/fixtures/grid-v2/workspace.json";
import {
  GridV2WorkspaceProvider,
  useGridV2Workspace,
  type GridV2WorkspaceContextValue,
} from "@/contexts/grid-v2-workspace-context";
import {
  resetActiveHostConnectionForTest,
  type HostConnection,
} from "@/lib/host-connection";
import { GridV2MockServer } from "@/test-utils/grid-v2-mock-server";
import type { ReconciledWorkspaceV2 } from "@/types/grid-v2";
import { GridV2Footer } from "./grid-v2-footer";

const HOST_A_ID = "host_y8m4k2qx7n3p";
const HOST_B_ID = "host_9p3n7xq2k4m8";

const HOST_A: HostConnection = {
  hostId: HOST_A_ID,
  durableHostId: HOST_A_ID,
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

const HOST_B: HostConnection = {
  hostId: HOST_B_ID,
  durableHostId: HOST_B_ID,
  name: "MacBook",
  origin: "http://127.0.0.1:6133",
  wsOrigin: "ws://127.0.0.1:6133",
  canonicalUrl: null,
  mode: "bundled",
  negotiatedApiVersion: 2,
  health: null,
  status: "connected",
  error: null,
  errorCode: null,
};

function createRichServer(): GridV2MockServer {
  const server = new GridV2MockServer({ seedDefaults: false });
  const a = JSON.parse(JSON.stringify(workspaceFixture.with_origin)) as ReconciledWorkspaceV2;
  const b = JSON.parse(JSON.stringify(workspaceFixture.without_origin)) as ReconciledWorkspaceV2;

  a.tabs!["tab_7kf3m9x2qp4d"].terminal!.agent = {
    state: "active",
    agent_session: "codex:ses_op",
  };
  a.tabs!["tab_7kf3m9x2qp4d"].terminal!.labels = {
    git_branch: "main",
  };
  a.tabs!["tab_9fx2r6m3vw7b"].terminal!.labels = {
    git_branch: "feat/scratch",
  };

  server.addHost(a, HOST_A.origin);
  server.addHost(b, HOST_B.origin);
  return server;
}

describe("GridV2Footer", () => {
  let mockServer: GridV2MockServer;

  beforeEach(() => {
    resetActiveHostConnectionForTest();
    mockServer = createRichServer();
    vi.stubGlobal("fetch", mockServer.createFetchMock());
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    resetActiveHostConnectionForTest();
  });

  it("renders host, Page / Tab, branch, gridd, terminal count, activity, and shortcuts and updates live", async () => {
    let ctx!: GridV2WorkspaceContextValue;
    function Probe() {
      ctx = useGridV2Workspace();
      return null;
    }

    const { container } = render(
      <GridV2WorkspaceProvider hosts={[HOST_A, HOST_B]}>
        <Probe />
        <GridV2Footer />
      </GridV2WorkspaceProvider>,
    );

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-footer-branch")).toHaveTextContent("main"),
    );

    expect(screen.getByTestId("grid-v2-footer-host-btn")).toHaveTextContent("aws-01");
    expect(screen.getByTestId("grid-v2-footer-page-tab")).toHaveTextContent("Release/Operator");
    expect(screen.getByTestId("grid-v2-footer-gridd")).toHaveTextContent("gridd");
    expect(screen.getByTestId("grid-v2-footer-terminals")).toHaveTextContent("2 terminals");
    expect(screen.getByTestId("grid-v2-footer-activity-btn")).toHaveTextContent("1 running");
    expect(container.innerHTML).not.toContain("pane_");
    expect(container.innerHTML).not.toContain("grid-mux.service");

    // Switch Tab -> updates Page / Tab and branch live
    await act(async () => {
      await ctx.selectTab("tab_9fx2r6m3vw7b");
    });
    expect(screen.getByTestId("grid-v2-footer-page-tab")).toHaveTextContent("Scratch/Scratch");
    expect(screen.getByTestId("grid-v2-footer-branch")).toHaveTextContent("feat/scratch");

    // Create a new terminal Tab -> terminal count increments to 3
    await act(async () => {
      await ctx.createSoloTab({ kind: "terminal", title: "Extra" }, { pageTitle: "Extra" });
    });
    expect(screen.getByTestId("grid-v2-footer-terminals")).toHaveTextContent("3 terminals");

    // Host switcher popover switches to MacBook -> updates host, Page / Tab, terminal count, activity
    fireEvent.click(screen.getByTestId("grid-v2-footer-host-btn"));
    expect(screen.getByTestId("grid-v2-footer-hosts-popover")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId(`grid-v2-footer-host-option-${HOST_B_ID}`));

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-footer-host-btn")).toHaveTextContent("MacBook"),
    );
    expect(screen.getByTestId("grid-v2-footer-page-tab")).toHaveTextContent(
      "Local shell/Local shell",
    );
    expect(screen.getByTestId("grid-v2-footer-terminals")).toHaveTextContent("1 terminal");
    expect(screen.getByTestId("grid-v2-footer-activity-btn")).toHaveTextContent("Local");

    // Shortcuts modal opens & closes on Escape
    fireEvent.click(screen.getByTestId("grid-v2-footer-shortcuts-btn"));
    expect(screen.getByTestId("grid-v2-shortcuts-modal")).toBeInTheDocument();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByTestId("grid-v2-shortcuts-modal")).toBeNull();
  });

  it("renders compact mobile layout without branch, gridd, terminal count, or shortcuts button", async () => {
    render(
      <GridV2WorkspaceProvider hosts={[HOST_A, HOST_B]}>
        <GridV2Footer compact />
      </GridV2WorkspaceProvider>,
    );

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-footer-host-btn")).toHaveTextContent("aws-01"),
    );

    expect(screen.getByTestId("grid-v2-footer-page-tab")).toHaveTextContent("Release/Operator");
    expect(screen.getByTestId("grid-v2-footer-activity-btn")).toHaveTextContent("1 running");
    expect(screen.queryByTestId("grid-v2-footer-branch")).toBeNull();
    expect(screen.queryByTestId("grid-v2-footer-gridd")).toBeNull();
    expect(screen.queryByTestId("grid-v2-footer-terminals")).toBeNull();
    expect(screen.queryByTestId("grid-v2-footer-shortcuts-btn")).toBeNull();
  });
});
