import {
  act,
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
import { SettingsDialogContext } from "@/contexts/settings-dialog-context";
import { SETTINGS_PLACES } from "@/lib/settings-address";
import {
  GRID_TAB_DRAG_MIME,
  clearActiveGridTabDrag,
  writeGridTabDragPayload,
} from "@/lib/grid-v2-tab-drag";
import {
  resetActiveHostConnectionForTest,
  type HostConnection,
} from "@/lib/host-connection";
import {
  markWindowRead,
  resetUnreadStoreForTests,
  syncWindowUnread,
} from "@/lib/tab-unread";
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

  it("gates row mutation controls and drag when rendered standalone outside GridV2WorkspaceProvider", () => {
    const standaloneData = JSON.parse(
      JSON.stringify(workspaceFixture.with_origin),
    ) as ReconciledWorkspaceV2;
    const onSelectPage = vi.fn();

    render(
      <GridV2Sidebar
        workspaceData={standaloneData}
        onSelectPage={onSelectPage}
      />,
    );

    // Read-only navigation works
    fireEvent.click(screen.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c"));
    expect(onSelectPage).toHaveBeenCalledWith("pg_6rv2t8yn4h5c", "tab_9fx2r6m3vw7b");

    // Drag and row mutation controls (+, page menu, Move/Rename/Close) are omitted/disabled
    expect(screen.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "draggable",
      "false",
    );
    expect(screen.getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c")).toHaveAttribute(
      "draggable",
      "false",
    );
    expect(screen.queryByTestId("grid-v2-page-add-top-left-pg_3mx8k4qp9w2d")).toBeNull();
    expect(screen.queryByTestId("grid-v2-page-add-top-left-pg_6rv2t8yn4h5c")).toBeNull();
    expect(screen.queryByTestId("grid-v2-page-actions-btn-pg_3mx8k4qp9w2d")).toBeNull();
    expect(screen.queryByTestId(`grid-v2-host-add-page-${HOST_A_ID}`)).toBeNull();

    // Tab row menu only retains read-only Copy actions (no Move/Rename/Close)
    fireEvent.click(screen.getByTestId("grid-v2-row-actions-btn-tab_7kf3m9x2qp4d"));
    expect(screen.getByRole("menuitem", { name: "Copy Tab ID" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Move to Page…" })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Rename" })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Close" })).toBeNull();
  });

  it("updates collapsed multi-Tab Page unread rollup live when unread store changes while collapsed", async () => {
    const cleanServer = new GridV2MockServer({ seedDefaults: false });
    const a = JSON.parse(JSON.stringify(workspaceFixture.with_origin)) as ReconciledWorkspaceV2;
    const b = JSON.parse(JSON.stringify(workspaceFixture.without_origin)) as ReconciledWorkspaceV2;
    a.tabs!["tab_7kf3m9x2qp4d"].terminal!.agent = {
      state: "active",
      agent_session: "codex:ses_op",
    };
    // Second terminal in Release (not focused, initially active with no unread hint)
    a.workspace!.tabs["tab_4vn8p2w6ry9z"].kind = "terminal";
    a.workspace!.tabs["tab_4vn8p2w6ry9z"].title = "Worker";
    a.tabs!["tab_4vn8p2w6ry9z"] = {
      ...a.workspace!.tabs["tab_4vn8p2w6ry9z"],
      kind: "terminal",
      terminal: {
        state: "live",
        cwd: "/home/ubuntu/code/shllai/grid",
        agent: { state: "active", agent_session: "claude:ses_w", agent_result: "r1" },
      },
    };
    cleanServer.addHost(a, HOST_A.origin);
    cleanServer.addHost(b, HOST_B.origin);
    vi.stubGlobal("fetch", cleanServer.createFetchMock());

    render(
      <GridV2WorkspaceProvider hosts={[HOST_A, HOST_B]}>
        <GridV2Sidebar />
      </GridV2WorkspaceProvider>,
    );

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-row-tab_4vn8p2w6ry9z")).toBeInTheDocument(),
    );

    // Collapse Release -> initially no unread pip
    fireEvent.click(screen.getByTestId("grid-v2-page-fold-pg_3mx8k4qp9w2d"));
    expect(screen.queryByTestId("grid-v2-page-rollup-unread-pg_3mx8k4qp9w2d")).toBeNull();

    // While collapsed, child transitions active -> idle with new result -> rollup unread pip appears
    act(() => {
      syncWindowUnread(
        HOST_A_ID,
        {
          windowId: "tab_4vn8p2w6ry9z",
          index: 1,
          name: "Worker",
          worktreePath: "",
          activity: "idle",
          isActiveWindow: false,
          activityTimestamp: 0,
          agentState: "idle",
          agentProvider: "claude",
          panes: [
            {
              paneId: "tab_4vn8p2w6ry9z",
              paneIndex: 0,
              cwd: "",
              command: "claude",
              isActive: true,
              agentState: "idle",
              agentProvider: "claude",
              agentSessionRef: "claude:ses_w",
              agentResultId: "r2",
            },
          ],
        },
        false,
      );
    });
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-page-rollup-unread-pg_3mx8k4qp9w2d")).toBeInTheDocument(),
    );

    // Marking the child read while still collapsed clears the rollup pip live
    act(() => {
      markWindowRead(HOST_A_ID, "tab_4vn8p2w6ry9z");
    });
    await waitFor(() =>
      expect(screen.queryByTestId("grid-v2-page-rollup-unread-pg_3mx8k4qp9w2d")).toBeNull(),
    );
  });

  it("refuses cross-host drops onto offline or folded host sections and clears dragNote on external window dragend", async () => {
    renderSidebar();

    await waitFor(() =>
      expect(screen.getByTestId(`grid-v2-host-section-${HOST_C_ID}`)).toBeInTheDocument(),
    );

    // Fold MacBook host section
    fireEvent.click(screen.getByTestId(`grid-v2-host-fold-${HOST_B_ID}`));
    expect(screen.queryByTestId("grid-v2-page-row-pg_2bc4df6gh8jk")).toBeNull();

    // Start external drag from aws-01 and hover over offline gpu-02 section -> "Tabs stay on aws-01"
    const dt = fakeDataTransfer();
    writeGridTabDragPayload(dt, { host_id: HOST_A_ID, tab_id: "tab_7kf3m9x2qp4d" }, { hostName: "aws-01" });
    const offlineSection = screen.getByTestId(`grid-v2-host-section-${HOST_C_ID}`);
    fireEvent.dragOver(offlineSection, { dataTransfer: dt });
    expect(dt.dropEffect).toBe("none");
    expect(screen.getByTestId("grid-v2-drag-note")).toHaveTextContent("Tabs stay on aws-01");

    // Hover over folded MacBook section -> still refuses with "Tabs stay on aws-01"
    const foldedMacSection = screen.getByTestId(`grid-v2-host-section-${HOST_B_ID}`);
    fireEvent.dragOver(foldedMacSection, { dataTransfer: dt });
    expect(dt.dropEffect).toBe("none");
    expect(screen.getByTestId("grid-v2-drag-note")).toHaveTextContent("Tabs stay on aws-01");

    // Cancelled external drag (window dragend without drop) clears dragNote cleanly
    fireEvent(window, new Event("dragend"));
    expect(screen.queryByTestId("grid-v2-drag-note")).toBeNull();
    expect(screen.getByTestId("grid-v2-drag-notice")).toHaveTextContent("Tabs stay on aws-01");

    // Direct drop onto offline host section issues zero move requests and shows refusal notice
    const moveCountBefore = mockServer.requestLog.filter((r) => r.path.endsWith("/move")).length;
    const dtDrop = fakeDataTransfer();
    dtDrop.setData(
      GRID_TAB_DRAG_MIME,
      JSON.stringify({ host_id: HOST_A_ID, tab_id: "tab_7kf3m9x2qp4d" }),
    );
    fireEvent.drop(offlineSection, { dataTransfer: dtDrop });
    expect(screen.getByTestId("grid-v2-drag-notice")).toHaveTextContent("Tabs stay on aws-01");
    expect(mockServer.requestLog.filter((r) => r.path.endsWith("/move")).length).toBe(
      moveCountBefore,
    );
  });

  it("displays distinct Host OP and Plan OP badges and updates live on takeover", async () => {
    renderSidebar();

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );
    expect(screen.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "data-operator-role",
      "plan",
    );
    expect(screen.getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d")).toHaveTextContent(
      "Plan OP",
    );

    // Assign tab_9fx2r6m3vw7b as Host Operator via mockServer and refresh
    const snap = mockServer.getHostState(HOST_A_ID)!.snapshot;
    const res = mockServer.handleRequest(
      HOST_A_ID,
      "POST",
      "/api/grid/workspace/operator",
      new Headers({ "X-Grid-Api-Version": "2" }),
      { expected_rev: snap.workspace!.rev, operator_tab_id: "tab_9fx2r6m3vw7b" },
    );
    expect(res.status).toBe(200);

    // Re-render / wait for host operator badge on Scratch row after refresh
    cleanup();
    renderSidebar();
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-operator-badge-tab_9fx2r6m3vw7b")).toHaveAttribute(
        "data-operator-role",
        "host",
      ),
    );
    expect(screen.getByTestId("grid-v2-operator-badge-tab_9fx2r6m3vw7b")).toHaveTextContent(
      "Host OP",
    );
  });

  it("drops a Tab on the Workspace row or empty space to create a single new Page while keeping nested Page/Tab drops, + click, keyboard menu, and refusals", async () => {
    renderSidebar();

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    const hostASection = screen.getByTestId(`grid-v2-host-section-${HOST_A_ID}`);
    const hostARow = screen.getByTestId(`grid-v2-host-row-${HOST_A_ID}`);
    const hostABtn = screen.getByTestId(`grid-v2-host-btn-${HOST_A_ID}`);
    const hostAEmptySpace = screen.getByTestId(`grid-v2-host-empty-space-${HOST_A_ID}`);
    const hostBBtn = screen.getByTestId(`grid-v2-host-btn-${HOST_B_ID}`);
    const hostBEmptySpace = screen.getByTestId(`grid-v2-host-empty-space-${HOST_B_ID}`);

    const initialPageCount = mockServer.getHostState(HOST_A_ID)!.snapshot.workspace!.page_order.length;

    // 1. Drag Operator onto the Workspace row (host button, not just +) -> highlights & creates exactly one new Page
    const opRow = screen.getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d");
    const dtRow = fakeDataTransfer();
    fireEvent.dragStart(opRow, { dataTransfer: dtRow });
    fireEvent.dragOver(hostABtn, { dataTransfer: dtRow });
    expect(dtRow.dropEffect).toBe("move");
    expect(hostARow).toHaveAttribute("data-drop-over", "true");
    expect(hostAEmptySpace).toHaveAttribute("data-drop-over", "false");
    expect(screen.getByTestId("grid-v2-drag-note")).toHaveTextContent(
      "Move to a new Page on aws-01",
    );

    const movesBeforeRow = mockServer.requestLog.filter((r) => r.path.endsWith("/move")).length;
    fireEvent.drop(hostABtn, { dataTransfer: dtRow });
    fireEvent.dragEnd(opRow);

    await waitFor(() =>
      expect(mockServer.getHostState(HOST_A_ID)!.snapshot.workspace!.page_order.length).toBe(
        initialPageCount + 1,
      ),
    );
    expect(mockServer.requestLog.filter((r) => r.path.endsWith("/move")).length).toBe(
      movesBeforeRow + 1,
    );
    const opSoloRow = screen
      .getByTestId("grid-v2-operator-badge-tab_7kf3m9x2qp4d")
      .closest("[data-page-solo]");
    expect(opSoloRow).toHaveAttribute("data-page-solo", "true");

    // 2. Drag SHL-190 onto the empty space below aws-01's Pages -> highlights, hints, and creates exactly one new Page
    const shl190Row = screen.getByTestId("grid-v2-tab-row-tab_4vn8p2w6ry9z");
    const dtSpace = fakeDataTransfer();
    fireEvent.dragStart(shl190Row, { dataTransfer: dtSpace });
    fireEvent.dragOver(hostAEmptySpace, { dataTransfer: dtSpace });
    expect(dtSpace.dropEffect).toBe("move");
    expect(hostAEmptySpace).toHaveAttribute("data-drop-over", "true");
    expect(hostAEmptySpace).toHaveTextContent("Move to a new Page on aws-01");
    expect(hostARow).toHaveAttribute("data-drop-over", "false");
    expect(screen.getByTestId("grid-v2-drag-note")).toHaveTextContent(
      "Move to a new Page on aws-01",
    );

    const movesBeforeSpace = mockServer.requestLog.filter((r) => r.path.endsWith("/move")).length;
    fireEvent.drop(hostAEmptySpace, { dataTransfer: dtSpace });
    fireEvent.dragEnd(shl190Row);

    await waitFor(() =>
      expect(mockServer.getHostState(HOST_A_ID)!.snapshot.workspace!.page_order.length).toBe(
        initialPageCount + 2,
      ),
    );
    expect(mockServer.requestLog.filter((r) => r.path.endsWith("/move")).length).toBe(
      movesBeforeSpace + 1,
    );

    // 3. Regression: nested drop on multi-Tab Page group or child Tab wins over parent host section
    const releaseChildren = screen.getByTestId("grid-v2-page-children-pg_3mx8k4qp9w2d");
    const pageCountBeforeNested = mockServer.getHostState(HOST_A_ID)!.snapshot.workspace!.page_order.length;
    const movesBeforeNested = mockServer.requestLog.filter((r) => r.path.endsWith("/move")).length;
    const dtNestedPage = fakeDataTransfer();
    dtNestedPage.setData(
      GRID_TAB_DRAG_MIME,
      JSON.stringify({ host_id: HOST_A_ID, tab_id: "tab_7kf3m9x2qp4d" }),
    );
    fireEvent.dragOver(releaseChildren, { dataTransfer: dtNestedPage });
    expect(hostARow).toHaveAttribute("data-drop-over", "false");
    expect(hostAEmptySpace).toHaveAttribute("data-drop-over", "false");
    expect(screen.getByTestId("grid-v2-page-row-pg_3mx8k4qp9w2d")).toHaveAttribute(
      "data-drop-over",
      "true",
    );
    fireEvent.drop(releaseChildren, { dataTransfer: dtNestedPage });

    await waitFor(() =>
      expect(
        within(screen.getByTestId("grid-v2-page-row-pg_3mx8k4qp9w2d")).getByTestId(
          "grid-v2-tab-row-tab_7kf3m9x2qp4d",
        ),
      ).toBeInTheDocument(),
    );
    expect(mockServer.requestLog.filter((r) => r.path.endsWith("/move")).length).toBe(
      movesBeforeNested + 1,
    );
    // Moving solo Operator back into Release removed its solo Page (did NOT create a new Page)
    expect(mockServer.getHostState(HOST_A_ID)!.snapshot.workspace!.page_order.length).toBe(
      pageCountBeforeNested - 1,
    );

    // 4. Cross-host drop onto MacBook Workspace row & empty space, and stale Tab drop onto aws-01 row -> refused with zero moves and no selection/layout change
    const revBeforeRefusals = mockServer.getHostState(HOST_A_ID)!.snapshot.workspace!.rev;
    const movesBeforeRefusals = mockServer.requestLog.filter((r) => r.path.endsWith("/move")).length;

    const dtCrossRow = fakeDataTransfer();
    dtCrossRow.setData(
      GRID_TAB_DRAG_MIME,
      JSON.stringify({ host_id: HOST_A_ID, tab_id: "tab_7kf3m9x2qp4d" }),
    );
    fireEvent.dragOver(hostBBtn, { dataTransfer: dtCrossRow });
    expect(dtCrossRow.dropEffect).toBe("none");
    expect(screen.getByTestId(`grid-v2-host-row-${HOST_B_ID}`)).toHaveAttribute(
      "data-drop-over",
      "false",
    );
    expect(screen.getByTestId("grid-v2-drag-note")).toHaveTextContent("Tabs stay on aws-01");
    fireEvent.drop(hostBBtn, { dataTransfer: dtCrossRow });
    expect(screen.getByTestId("grid-v2-drag-notice")).toHaveTextContent("Tabs stay on aws-01");

    const dtCrossSpace = fakeDataTransfer();
    dtCrossSpace.setData(
      GRID_TAB_DRAG_MIME,
      JSON.stringify({ host_id: HOST_A_ID, tab_id: "tab_7kf3m9x2qp4d" }),
    );
    fireEvent.dragOver(hostBEmptySpace, { dataTransfer: dtCrossSpace });
    expect(dtCrossSpace.dropEffect).toBe("none");
    expect(hostBEmptySpace).toHaveAttribute("data-drop-over", "false");
    fireEvent.drop(hostBEmptySpace, { dataTransfer: dtCrossSpace });
    expect(screen.getByTestId("grid-v2-drag-notice")).toHaveTextContent("Tabs stay on aws-01");

    const dtStale = fakeDataTransfer();
    dtStale.setData(
      GRID_TAB_DRAG_MIME,
      JSON.stringify({ host_id: HOST_A_ID, tab_id: "tab_000000000000" }),
    );
    fireEvent.dragOver(hostABtn, { dataTransfer: dtStale });
    expect(dtStale.dropEffect).toBe("none");
    expect(hostARow).toHaveAttribute("data-drop-over", "false");
    fireEvent.drop(hostABtn, { dataTransfer: dtStale });
    expect(screen.getByTestId("grid-v2-drag-notice")).toHaveTextContent(
      "Tab tab_000000000000 no longer exists on aws-01",
    );

    expect(mockServer.requestLog.filter((r) => r.path.endsWith("/move")).length).toBe(
      movesBeforeRefusals,
    );
    expect(mockServer.getHostState(HOST_A_ID)!.snapshot.workspace!.rev).toBe(revBeforeRefusals);
    expect(hostABtn).toHaveAttribute("aria-pressed", "true");

    // 5. Preserves + click and keyboard ⋯ menu Move to Page → + New Page
    const pageCountBeforePlus = mockServer.getHostState(HOST_A_ID)!.snapshot.workspace!.page_order.length;
    fireEvent.click(within(hostASection).getByTestId(`grid-v2-host-add-page-${HOST_A_ID}`));
    await waitFor(() =>
      expect(mockServer.getHostState(HOST_A_ID)!.snapshot.workspace!.page_order.length).toBe(
        pageCountBeforePlus + 1,
      ),
    );

    const pageCountBeforeMenu = mockServer.getHostState(HOST_A_ID)!.snapshot.workspace!.page_order.length;
    fireEvent.click(within(hostASection).getByTestId("grid-v2-row-actions-btn-tab_7kf3m9x2qp4d"));
    fireEvent.click(screen.getByRole("menuitem", { name: "Move to Page…" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "+ New Page" }));
    await waitFor(() =>
      expect(mockServer.getHostState(HOST_A_ID)!.snapshot.workspace!.page_order.length).toBe(
        pageCountBeforeMenu + 1,
      ),
    );
  });

  it("surfaces Link new host and Add existing host in the sidebar and routes to Settings -> Hosts workflows", async () => {
    const openSettings = vi.fn();
    const onDestinationSelected = vi.fn();
    render(
      <SettingsDialogContext.Provider
        value={{
          isOpen: false,
          activeTab: "general",
          address: SETTINGS_PLACES.general,
          serializedAddress: "general",
          arrival: 0,
          quietAddress: { current: undefined },
          cancelArrivalRef: { current: null },
          openSettings,
          closeSettings: vi.fn(),
          setActiveTab: vi.fn(),
        }}
      >
        <GridV2WorkspaceProvider hosts={[HOST_A]}>
          <GridV2Sidebar onDestinationSelected={onDestinationSelected} />
        </GridV2WorkspaceProvider>
      </SettingsDialogContext.Provider>,
    );

    fireEvent.click(screen.getByTestId("sidebar-link-new-host"));
    expect(openSettings).toHaveBeenCalledWith(SETTINGS_PLACES.linkHost);
    expect(onDestinationSelected).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByTestId("sidebar-add-existing-host"));
    expect(openSettings).toHaveBeenCalledWith(SETTINGS_PLACES.addHost);
    expect(onDestinationSelected).toHaveBeenCalledTimes(2);
  });

  it("supports double-click inline rename on sidebar Tab rows and Page headers while ignoring nested interactive controls", async () => {
    renderSidebar();

    const hostASection = await screen.findByTestId(`grid-v2-host-section-${HOST_A_ID}`);
    await waitFor(() =>
      expect(within(hostASection).getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    const countUpdateRequests = () =>
      mockServer.requestLog.filter((r) => r.path.endsWith("/update")).length;

    // 1. Double-clicking nested interactive controls never enters rename mode
    fireEvent.doubleClick(within(hostASection).getByTestId("grid-v2-page-fold-pg_3mx8k4qp9w2d"));
    expect(within(hostASection).queryByTestId("grid-v2-rename-page-input-pg_3mx8k4qp9w2d")).toBeNull();

    fireEvent.doubleClick(within(hostASection).getByTestId("grid-v2-page-add-top-left-pg_3mx8k4qp9w2d"));
    expect(within(hostASection).queryByTestId("grid-v2-rename-page-input-pg_3mx8k4qp9w2d")).toBeNull();

    fireEvent.doubleClick(within(hostASection).getByTestId("grid-v2-page-actions-btn-pg_3mx8k4qp9w2d"));
    expect(within(hostASection).queryByTestId("grid-v2-rename-page-input-pg_3mx8k4qp9w2d")).toBeNull();
    // Dismiss menu if opened by clicks
    fireEvent.keyDown(document, { key: "Escape" });

    fireEvent.doubleClick(within(hostASection).getByTestId("grid-v2-pr-chip-tab_4vn8p2w6ry9z"));
    expect(within(hostASection).queryByTestId("grid-v2-rename-input-tab_4vn8p2w6ry9z")).toBeNull();

    fireEvent.doubleClick(within(hostASection).getByTestId("grid-v2-row-actions-btn-tab_7kf3m9x2qp4d"));
    expect(within(hostASection).queryByTestId("grid-v2-rename-input-tab_7kf3m9x2qp4d")).toBeNull();
    fireEvent.keyDown(document, { key: "Escape" });

    // 2. Double-click Tab row -> focuses, selects text, disables drag, commits on Enter
    fireEvent.doubleClick(within(hostASection).getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d"));
    const tabInput = within(hostASection).getByTestId(
      "grid-v2-rename-input-tab_7kf3m9x2qp4d",
    ) as HTMLInputElement;
    expect(tabInput).toHaveFocus();
    expect(tabInput.value).toBe("Operator");
    expect(tabInput.selectionStart).toBe(0);
    expect(tabInput.selectionEnd).toBe("Operator".length);
    expect(within(hostASection).getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "draggable",
      "false",
    );

    fireEvent.change(tabInput, { target: { value: "Primary Op" } });
    fireEvent.keyDown(tabInput, { key: "Enter" });
    await waitFor(() =>
      expect(within(hostASection).getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d")).toHaveTextContent(
        "Primary Op",
      ),
    );
    expect(within(hostASection).getByTestId("grid-v2-tab-row-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "draggable",
      "true",
    );

    // 3. Escape and whitespace-only cancel without mutating
    const updatesBeforeCancel = countUpdateRequests();
    fireEvent.doubleClick(within(hostASection).getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d"));
    const cancelInput = within(hostASection).getByTestId("grid-v2-rename-input-tab_7kf3m9x2qp4d");
    fireEvent.change(cancelInput, { target: { value: "Should Not Save" } });
    fireEvent.keyDown(cancelInput, { key: "Escape" });
    expect(within(hostASection).queryByTestId("grid-v2-rename-input-tab_7kf3m9x2qp4d")).toBeNull();
    expect(within(hostASection).getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d")).toHaveTextContent(
      "Primary Op",
    );

    fireEvent.doubleClick(within(hostASection).getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d"));
    const emptyInput = within(hostASection).getByTestId("grid-v2-rename-input-tab_7kf3m9x2qp4d");
    fireEvent.change(emptyInput, { target: { value: "   " } });
    fireEvent.blur(emptyInput);
    expect(countUpdateRequests()).toBe(updatesBeforeCancel);
    expect(within(hostASection).getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d")).toHaveTextContent(
      "Primary Op",
    );

    // 4. Blur commits when changed (tested on solo Page row)
    fireEvent.doubleClick(within(hostASection).getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c"));
    const soloInput = within(hostASection).getByTestId(
      "grid-v2-rename-input-tab_9fx2r6m3vw7b",
    ) as HTMLInputElement;
    expect(soloInput).toHaveFocus();
    expect(within(hostASection).getByTestId("grid-v2-page-row-pg_6rv2t8yn4h5c")).toHaveAttribute(
      "draggable",
      "false",
    );
    fireEvent.change(soloInput, { target: { value: "Sandbox" } });
    fireEvent.blur(soloInput);
    await waitFor(() =>
      expect(within(hostASection).getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c")).toHaveTextContent(
        "Sandbox",
      ),
    );

    // 5. Double-click multi-Tab Page header -> focuses, selects text, Enter commits, Escape cancels
    fireEvent.doubleClick(within(hostASection).getByTestId("grid-v2-select-page-pg_3mx8k4qp9w2d"));
    const pageInput = within(hostASection).getByTestId(
      "grid-v2-rename-page-input-pg_3mx8k4qp9w2d",
    ) as HTMLInputElement;
    expect(pageInput).toHaveFocus();
    expect(pageInput.value).toBe("Release");
    expect(pageInput.selectionStart).toBe(0);
    expect(pageInput.selectionEnd).toBe("Release".length);

    fireEvent.change(pageInput, { target: { value: "Shipments" } });
    fireEvent.keyDown(pageInput, { key: "Enter" });
    await waitFor(() =>
      expect(within(hostASection).getByTestId("grid-v2-select-page-pg_3mx8k4qp9w2d")).toHaveTextContent(
        "Shipments",
      ),
    );

    const updatesBeforePageEsc = countUpdateRequests();
    fireEvent.doubleClick(within(hostASection).getByTestId("grid-v2-select-page-pg_3mx8k4qp9w2d"));
    const pageEscInput = within(hostASection).getByTestId("grid-v2-rename-page-input-pg_3mx8k4qp9w2d");
    fireEvent.change(pageEscInput, { target: { value: "Discarded Page" } });
    fireEvent.keyDown(pageEscInput, { key: "Escape" });
    expect(countUpdateRequests()).toBe(updatesBeforePageEsc);
    expect(within(hostASection).getByTestId("grid-v2-select-page-pg_3mx8k4qp9w2d")).toHaveTextContent(
      "Shipments",
    );
  });

  it("ignores double-click rename when sidebar is rendered read-only outside GridV2WorkspaceProvider", () => {
    const standaloneData = JSON.parse(
      JSON.stringify(workspaceFixture.with_origin),
    ) as ReconciledWorkspaceV2;
    render(<GridV2Sidebar workspaceData={standaloneData} onSelectPage={vi.fn()} />);

    fireEvent.doubleClick(screen.getByTestId("grid-v2-select-tab-tab_7kf3m9x2qp4d"));
    expect(screen.queryByTestId("grid-v2-rename-input-tab_7kf3m9x2qp4d")).toBeNull();

    fireEvent.doubleClick(screen.getByTestId("grid-v2-select-page-pg_3mx8k4qp9w2d"));
    expect(screen.queryByTestId("grid-v2-rename-page-input-pg_3mx8k4qp9w2d")).toBeNull();
  });
});
