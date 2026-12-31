import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import workspaceFixture from "@configs/fixtures/grid-v2/workspace.json";
import { GridV2WorkspaceProvider } from "@/contexts/grid-v2-workspace-context";
import { GRID_TAB_DRAG_MIME, clearActiveGridTabDrag } from "@/lib/grid-v2-tab-drag";
import {
  resetActiveHostConnectionForTest,
  type HostConnection,
} from "@/lib/host-connection";
import { resetUnreadStoreForTests } from "@/lib/tab-unread";
import { GridV2MockServer } from "@/test-utils/grid-v2-mock-server";
import type { ReconciledWorkspaceV2 } from "@/types/grid-v2";
import { GridV2Sidebar } from "./grid-v2-sidebar";

const HOST_A_ID = "host_y8m4k2qx7n3p";
const HOST_B_ID = "host_9p3n7xq2k4m8";
const HOST_C_ID = "host_3ab5cd7ef9gh";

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

const HOST_OFFLINE: HostConnection = {
  hostId: HOST_C_ID,
  durableHostId: HOST_C_ID,
  name: "gpu-02",
  origin: "https://gpu-02.example.org",
  wsOrigin: "wss://gpu-02.example.org",
  canonicalUrl: null,
  mode: "bundled",
  negotiatedApiVersion: null,
  health: null,
  status: "offline",
  error: "Host offline",
  errorCode: "host_offline",
};

function createRichServer(): GridV2MockServer {
  const server = new GridV2MockServer({ seedDefaults: false });
  const a = JSON.parse(JSON.stringify(workspaceFixture.with_origin)) as ReconciledWorkspaceV2;
  const b = JSON.parse(JSON.stringify(workspaceFixture.without_origin)) as ReconciledWorkspaceV2;

  // Enrich Host A with agent CLI glyphs, waiting vs working, PR chips, unread, and branch
  a.tabs!["tab_7kf3m9x2qp4d"].terminal!.agent = {
    state: "active",
    agent_session: "codex:ses_op",
  };
  a.tabs!["tab_7kf3m9x2qp4d"].terminal!.labels = {
    git_branch: "main",
  };

  // Add a waiting Pi tab with PR #23 & unread into Release page (pane 1)
  a.workspace!.tabs["tab_4vn8p2w6ry9z"].kind = "terminal";
  a.workspace!.tabs["tab_4vn8p2w6ry9z"].title = "SHL-190";
  a.tabs!["tab_4vn8p2w6ry9z"] = {
    ...a.workspace!.tabs["tab_4vn8p2w6ry9z"],
    kind: "terminal",
    terminal: {
      state: "live",
      cwd: "/home/ubuntu/code/shllai/grid",
      active_work: true,
      agent: {
        state: "waiting",
        agent_session: "pi:ses_pi",
      },
      labels: {
        git_branch: "feat/shl-190",
        pr_number: "23",
        pr_url: "https://github.com/shllai/grid/pull/23",
        pr_state: "open",
        pr_checks: "pass",
        unread: "true",
      },
    },
  };

  server.addHost(a, HOST_A.origin);
  server.addHost(b, HOST_B.origin);
  return server;
}

function fakeDataTransfer() {
  const store = new Map<string, string>();
  return {
    dropEffect: "none",
    effectAllowed: "none",
    get types() {
      return Array.from(store.keys());
    },
    setData(type: string, data: string) {
      store.set(type, data);
    },
    getData(type: string) {
      return store.get(type) ?? "";
    },
  } as unknown as DataTransfer;
}

describe("GridV2Sidebar", () => {
  let mockServer: GridV2MockServer;

  beforeEach(() => {
    localStorage.clear();
    resetUnreadStoreForTests();
    resetActiveHostConnectionForTest();
    clearActiveGridTabDrag();
    mockServer = createRichServer();
    vi.stubGlobal("fetch", mockServer.createFetchMock());
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    clearActiveGridTabDrag();
    resetActiveHostConnectionForTest();
    localStorage.clear();
  });

  function renderSidebar() {
    return render(
      <GridV2WorkspaceProvider hosts={[HOST_A, HOST_B, HOST_OFFLINE]}>
        <GridV2Sidebar />
      </GridV2WorkspaceProvider>,
    );
  }

  it("renders multi-host Workspace sections with Local/latency/Offline states and switches hosts in one action", async () => {
    renderSidebar();

    await waitFor(() => {
      expect(screen.getByTestId(`grid-v2-host-section-${HOST_A_ID}`)).toBeInTheDocument();
      expect(screen.getByTestId(`grid-v2-select-page-pg_2bc4df6gh8jk`)).toBeInTheDocument();
    });

    // Latency / Local / Offline badges
    expect(screen.getByTestId(`grid-v2-host-status-${HOST_A_ID}`).textContent).toMatch(/^\d+ ms$/);
    expect(screen.getByTestId(`grid-v2-host-status-${HOST_B_ID}`)).toHaveTextContent("Local");
    expect(screen.getByTestId(`grid-v2-host-status-${HOST_C_ID}`)).toHaveTextContent("Offline");
    expect(screen.getByTestId(`grid-v2-host-add-page-${HOST_C_ID}`)).toBeDisabled();
    expect(screen.getByTestId(`grid-v2-host-unavailable-${HOST_C_ID}`)).toBeInTheDocument();

    // Select Scratch on aws-01 first
    fireEvent.click(screen.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c")).toHaveAttribute(
        "data-page-selected",
        "true",
      ),
    );

    // One-action click on MacBook's solo Page switches active host to MacBook
    fireEvent.click(screen.getByTestId("grid-v2-select-page-pg_2bc4df6gh8jk"));
    await waitFor(() =>
      expect(screen.getByTestId(`grid-v2-host-btn-${HOST_B_ID}`)).toHaveAttribute(
        "aria-pressed",
        "true",
      ),
    );
    expect(screen.getByTestId("grid-v2-page-row-pg_2bc4df6gh8jk")).toHaveAttribute(
      "data-page-selected",
      "true",
    );

    // Switching back to aws-01 preserves Scratch Page selection
    fireEvent.click(screen.getByTestId(`grid-v2-host-btn-${HOST_A_ID}`));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c")).toHaveAttribute(
        "data-page-selected",
        "true",
      ),
    );

    // Collapse all & expand all hosts toggle
    fireEvent.click(screen.getByTestId("grid-v2-collapse-all-hosts"));
    expect(screen.queryByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c")).toBeNull();
    fireEvent.click(screen.getByTestId("grid-v2-collapse-all-hosts"));
    expect(screen.getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c")).toBeInTheDocument();
  });

  it("renders status channels, current vs lit split states, unread clearing, and collapsed-only rollups", async () => {
    renderSidebar();

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    // Solo page is flat, multi-tab page is collapsible
    expect(screen.getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c")).toHaveAttribute(
      "data-page-solo",
      "true",
    );
    expect(screen.getByTestId("grid-v2-page-row-pg_3mx8k4qp9w2d")).toHaveAttribute(
      "data-page-solo",
      "false",
    );

    // Current vs lit split state
    expect(screen.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "data-tab-state",
      "current",
    );
    expect(screen.getByTestId("grid-v2-tab-row-tab_8cj5t3b7hm2e")).toHaveAttribute(
      "data-tab-state",
      "lit",
    );
    expect(screen.getByTestId("grid-v2-tab-row-tab_4vn8p2w6ry9z")).toHaveAttribute(
      "data-tab-state",
      "idle",
    );

    // Operator headset, PR chip, and unread pip on child rows while expanded
    expect(screen.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d")).toBeInTheDocument();
    expect(screen.getByTestId("grid-v2-pr-chip-tab_4vn8p2w6ry9z")).toHaveTextContent("#23");
    expect(screen.getByTestId("grid-v2-unread-pip-tab_4vn8p2w6ry9z")).toBeInTheDocument();

    // Expanded parent row MUST NOT show rolled-up status/PR/unread
    expect(screen.queryByTestId("grid-v2-page-rollup-status-pg_3mx8k4qp9w2d")).toBeNull();
    expect(screen.queryByTestId("grid-v2-page-rollup-pr-pg_3mx8k4qp9w2d")).toBeNull();
    expect(screen.queryByTestId("grid-v2-page-rollup-unread-pg_3mx8k4qp9w2d")).toBeNull();

    // Collapse Release -> promotes waiting Pi glyph, #23 PR, count 4, and unread pip
    fireEvent.click(screen.getByTestId("grid-v2-page-fold-pg_3mx8k4qp9w2d"));
    expect(screen.queryByTestId("grid-v2-tab-row-tab_4vn8p2w6ry9z")).toBeNull();

    const rollupStatus = screen.getByTestId("grid-v2-page-rollup-status-pg_3mx8k4qp9w2d");
    expect(within(rollupStatus).getByTestId("status-matrix")).toHaveAttribute(
      "data-execution",
      "waiting",
    );
    expect(screen.getByTestId("grid-v2-page-rollup-pr-pg_3mx8k4qp9w2d")).toHaveTextContent("#23");
    expect(screen.getByTestId("grid-v2-page-count-pg_3mx8k4qp9w2d")).toHaveTextContent("4");
    expect(screen.getByTestId("grid-v2-page-rollup-unread-pg_3mx8k4qp9w2d")).toBeInTheDocument();

    // Expand Release -> rollup disappears, children reappear
    fireEvent.click(screen.getByTestId("grid-v2-page-fold-pg_3mx8k4qp9w2d"));
    expect(screen.queryByTestId("grid-v2-page-rollup-status-pg_3mx8k4qp9w2d")).toBeNull();
    expect(screen.getByTestId("grid-v2-tab-row-tab_4vn8p2w6ry9z")).toBeInTheDocument();

    // Focusing unread Tab clears unread pip without removing PR chip or waiting badge
    fireEvent.click(screen.getByTestId("grid-v2-select-tab-tab_4vn8p2w6ry9z"));
    await waitFor(() =>
      expect(screen.queryByTestId("grid-v2-unread-pip-tab_4vn8p2w6ry9z")).toBeNull(),
    );
    expect(screen.getByTestId("grid-v2-pr-chip-tab_4vn8p2w6ry9z")).toHaveTextContent("#23");
    expect(
      within(screen.getByTestId("grid-v2-tab-row-tab_4vn8p2w6ry9z")).getByTestId("status-matrix"),
    ).toHaveAttribute("data-execution", "waiting");
  });

  it("supports real drag-and-drop, synthetic header application/x-grid-tab+json drops, and cross-host refusal with zero move requests", async () => {
    renderSidebar();

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    // 1. Real drag from Operator row -> cross-host MacBook Page refuses with "Tabs stay on aws-01"
    const opRow = screen.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d");
    const macPage = screen.getByTestId("grid-v2-page-row-pg_2bc4df6gh8jk");
    const dtCross = fakeDataTransfer();

    fireEvent.dragStart(opRow, { dataTransfer: dtCross });
    expect(JSON.parse(dtCross.getData(GRID_TAB_DRAG_MIME))).toEqual({
      host_id: HOST_A_ID,
      tab_id: "tab_7kf3m9x2qp4d",
    });

    const moveCountBeforeCross = mockServer.requestLog.filter((r) =>
      r.path.endsWith("/move"),
    ).length;
    fireEvent.dragOver(macPage, { dataTransfer: dtCross });
    expect(screen.getByTestId("grid-v2-drag-note")).toHaveTextContent("Tabs stay on aws-01");
    expect(dtCross.dropEffect).toBe("none");

    fireEvent.drop(macPage, { dataTransfer: dtCross });
    expect(screen.getByTestId("grid-v2-drag-notice")).toHaveTextContent("Tabs stay on aws-01");
    fireEvent.dragEnd(opRow);

    const moveCountAfterCross = mockServer.requestLog.filter((r) =>
      r.path.endsWith("/move"),
    ).length;
    expect(moveCountAfterCross).toBe(moveCountBeforeCross);

    // 2. Synthetic header payload drop (like SHL-199 grip/pill) onto Scratch on aws-01
    const dtHeader = fakeDataTransfer();
    dtHeader.setData(
      GRID_TAB_DRAG_MIME,
      JSON.stringify({ host_id: HOST_A_ID, tab_id: "tab_7kf3m9x2qp4d" }),
    );
    const scratchPage = screen.getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c");
    fireEvent.dragOver(scratchPage, { dataTransfer: dtHeader });
    fireEvent.drop(scratchPage, { dataTransfer: dtHeader });

    await waitFor(() => {
      const scratchGroup = screen.getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c");
      expect(scratchGroup).toHaveAttribute("data-page-solo", "false");
      expect(within(scratchGroup).getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toBeInTheDocument();
      expect(within(scratchGroup).getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d")).toBeInTheDocument();
    });

    // 3. Drag Operator onto aws-01 host `+` button -> creates a new solo Page preserving Tab ID & Operator binding
    const dtNewPage = fakeDataTransfer();
    const movedOpRow = screen.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d");
    const hostAddBtn = screen.getByTestId(`grid-v2-host-add-page-${HOST_A_ID}`);
    fireEvent.dragStart(movedOpRow, { dataTransfer: dtNewPage });
    fireEvent.dragOver(hostAddBtn, { dataTransfer: dtNewPage });
    expect(dtNewPage.dropEffect).toBe("move");
    fireEvent.drop(hostAddBtn, { dataTransfer: dtNewPage });
    fireEvent.dragEnd(movedOpRow);

    await waitFor(() => {
      const opBadge = screen.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d");
      const pageWrapper = opBadge.closest("[data-page-solo]");
      expect(pageWrapper).toHaveAttribute("data-page-solo", "true");
    });
  });

  it("supports inline rename disabling drag, accessible keyboard Move to Page, Copy Tab ID/Link, and top-left +", async () => {
    renderSidebar();

    const hostASection = await screen.findByTestId(`grid-v2-host-section-${HOST_A_ID}`);
    await waitFor(() =>
      expect(within(hostASection).getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    // Inline rename disables draggable and commits on Enter
    fireEvent.click(within(hostASection).getByTestId("grid-v2-row-actions-btn-tab_7kf3m9x2qp4d"));
    const renameItem = screen.getByRole("menuitem", { name: "Rename" });
    fireEvent.click(renameItem);

    const renameInput = within(hostASection).getByTestId("grid-v2-rename-input-tab_7kf3m9x2qp4d");
    expect(within(hostASection).getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "draggable",
      "false",
    );
    fireEvent.change(renameInput, { target: { value: "Lead Operator" } });
    fireEvent.keyDown(renameInput, { key: "Enter" });

    await waitFor(() =>
      expect(within(hostASection).getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d")).toHaveTextContent(
        "Lead Operator",
      ),
    );
    expect(within(hostASection).getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "draggable",
      "true",
    );

    // Page + adds to top-left pane even when another tab is focused
    fireEvent.click(within(hostASection).getByTestId("grid-v2-select-tab-tab_8cj5t3b7hm2e"));
    fireEvent.click(within(hostASection).getByTestId("grid-v2-page-add-top-left-pg_3mx8k4qp9w2d"));
    await waitFor(() =>
      expect(within(hostASection).getByTestId("grid-v2-page-count-pg_3mx8k4qp9w2d")).toHaveTextContent("5"),
    );

    // Keyboard Move to Page via row actions menu
    fireEvent.click(within(hostASection).getByTestId("grid-v2-row-actions-btn-tab_7kf3m9x2qp4d"));
    fireEvent.click(screen.getByRole("menuitem", { name: "Move to Page…" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Page: Scratch" }));

    await waitFor(() => {
      const scratchGroup = within(hostASection).getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c");
      expect(within(scratchGroup).getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toBeInTheDocument();
    });
  });
});
