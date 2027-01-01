import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import workspaceFixture from "@configs/fixtures/grid-v2/workspace.json";
import { ToastProvider } from "@/components/toast";
import { GRID_V2_TAB_DRAG_MIME } from "@/lib/grid-v2-tab-drag";
import type { ReconciledWorkspaceV2 } from "@/types/grid-v2";
import { GridV2PaneTabBar } from "./grid-v2-pane-tab-bar";
import { GridV2Stage } from "./grid-v2-stage";
import { GridV2TabToolbar } from "./grid-v2-tab-toolbar";

const copyToClipboardMock = vi.hoisted(() => vi.fn(async (_text: string) => true));
vi.mock("@/lib/clipboard", () => ({
  copyToClipboard: (text: string) => copyToClipboardMock(text),
}));

const withOrigin = workspaceFixture.with_origin as ReconciledWorkspaceV2;
const withoutOrigin = workspaceFixture.without_origin as ReconciledWorkspaceV2;

function makeDataTransfer() {
  const store = new Map<string, string>();
  return {
    effectAllowed: "none" as DataTransfer["effectAllowed"],
    dropEffect: "none" as DataTransfer["dropEffect"],
    get types() {
      return Array.from(store.keys());
    },
    setData(type: string, value: string) {
      store.set(type, value);
    },
    getData(type: string) {
      return store.get(type) ?? "";
    },
    setDragImage: vi.fn(),
  };
}

describe("GridV2 Pane Tab Bar & Tab Toolbar", () => {
  beforeEach(() => {
    copyToClipboardMock.mockClear();
  });

  afterEach(() => {
    cleanup();
  });

  it("hides Pane Tab Bar for 1-Tab solo Pane and shows solo drag grip, title, Operator badge, usage, Find, Export, and Copy Link", async () => {
    const doc = JSON.parse(JSON.stringify(withOrigin.workspace!)) as NonNullable<
      ReconciledWorkspaceV2["workspace"]
    >;
    const rec = JSON.parse(JSON.stringify(withOrigin.tabs!)) as NonNullable<
      ReconciledWorkspaceV2["tabs"]
    >;
    rec["tab_7kf3m9x2qp4d"].terminal!.agent = {
      state: "active",
      agent_session: "claude:sess-1",
      context_usage:
        "68000|200000|54.2|1797052066|41203|claude:sess-1|claude-opus-4-6|420|high|4|115000|9200|1.18|142000|transcript",
    };

    const scratchPage = doc.pages["pg_6rv2t8yn4h5c"];
    const soloPane = scratchPage.layout!;
    if (soloPane.type !== "pane") throw new Error("expected pane");

    // Test GridV2PaneTabBar returns null for solo pane
    const { container: barContainer } = render(
      <GridV2PaneTabBar
        pane={soloPane}
        workspace={doc}
        reconciledTabs={rec}
        onSelectTab={vi.fn()}
        onCloseTab={vi.fn()}
        onCreateTabInPane={vi.fn()}
      />,
    );
    expect(barContainer.innerHTML).toBe("");

    // Test solo toolbar on Operator terminal
    const onFindTab = vi.fn();
    const onExportTab = vi.fn();
    render(
      <ToastProvider>
        <GridV2TabToolbar
          tab={doc.tabs["tab_7kf3m9x2qp4d"]}
          reconciled={rec["tab_7kf3m9x2qp4d"]}
          workspace={doc}
          selection={withOrigin.selection}
          isSolo
          paneCount={2}
          paneWidth={800}
          isMaximized={false}
          onSplitTab={vi.fn()}
          onCloseTab={vi.fn()}
          onToggleMaximize={vi.fn()}
          onCreateTabInPane={vi.fn()}
          onRenameTab={vi.fn()}
          onMoveTabToPage={vi.fn()}
          onMoveTabToNewPage={vi.fn()}
          onFindTab={onFindTab}
          onExportTab={onExportTab}
        />
      </ToastProvider>,
    );

    const soloGrip = screen.getByTestId("grid-v2-solo-drag-tab_7kf3m9x2qp4d");
    expect(soloGrip).toHaveAttribute("draggable", "true");
    expect(soloGrip).toHaveAttribute("data-drag-source", "solo-grip");
    expect(screen.getByTestId("grid-v2-toolbar-title-tab_7kf3m9x2qp4d")).toHaveTextContent(
      "Operator",
    );
    expect(screen.getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d")).toBeInTheDocument();
    expect(screen.getByTestId("tty-hdr-ctx")).toHaveTextContent("34%");

    // Solo grip drag emits application/x-grid-tab+json
    const dt = makeDataTransfer();
    fireEvent.dragStart(soloGrip, { dataTransfer: dt });
    expect(dt.getData(GRID_V2_TAB_DRAG_MIME)).toBe(
      '{"host_id":"host_y8m4k2qx7n3p","tab_id":"tab_7kf3m9x2qp4d"}',
    );
    expect(dt.getData("text/plain")).toBe("tab_7kf3m9x2qp4d");

    // Find & Export controls work directly from toolbar
    fireEvent.click(screen.getByTestId("grid-v2-find-tab_7kf3m9x2qp4d"));
    expect(onFindTab).toHaveBeenCalledWith("tab_7kf3m9x2qp4d");

    fireEvent.click(screen.getByTestId("grid-v2-export-tab_7kf3m9x2qp4d"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-export-txt-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );
    fireEvent.click(screen.getByTestId("grid-v2-export-txt-tab_7kf3m9x2qp4d"));
    expect(onExportTab).toHaveBeenCalledWith("tab_7kf3m9x2qp4d", "txt");

    // Copy Link copies canonical HTTPS URL
    fireEvent.click(screen.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d"));
    expect(copyToClipboardMock).toHaveBeenCalledWith(
      "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
    );

    // Overflow -> Copy Tab ID copies bare tab_<12> and excludes role assignment
    fireEvent.click(screen.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d"));
    const menu = await screen.findByTestId("grid-v2-overflow-menu-tab_7kf3m9x2qp4d");
    expect(menu.textContent).not.toContain("Assign as Plan Operator");
    fireEvent.click(screen.getByTestId("grid-v2-menu-copy-id-tab_7kf3m9x2qp4d"));
    expect(copyToClipboardMock).toHaveBeenCalledWith("tab_7kf3m9x2qp4d");
  });

  it("renders multi-Tab Pane Tab Bar pills + Pane + chooser and never repeats title in Tab Toolbar", async () => {
    const doc = withOrigin.workspace!;
    const rec = withOrigin.tabs!;
    const releasePage = doc.pages["pg_3mx8k4qp9w2d"];
    if (releasePage.layout?.type !== "split") throw new Error("expected split");
    const leftPane = releasePage.layout.children[0];
    const rightPane = releasePage.layout.children[1];
    if (leftPane.type !== "pane" || rightPane.type !== "pane") throw new Error("expected panes");

    const onCreateTabInPane = vi.fn();
    const onCloseTab = vi.fn();
    const onUpdatePlanMode = vi.fn();

    render(
      <ToastProvider>
        <div>
          <GridV2PaneTabBar
            pane={leftPane}
            workspace={doc}
            reconciledTabs={rec}
            onSelectTab={vi.fn()}
            onCloseTab={onCloseTab}
            onCreateTabInPane={onCreateTabInPane}
          />
          <GridV2TabToolbar
            tab={doc.tabs["tab_7kf3m9x2qp4d"]}
            reconciled={rec["tab_7kf3m9x2qp4d"]}
            workspace={doc}
            selection={withOrigin.selection}
            isSolo={false}
            paneCount={2}
            paneWidth={640}
            isMaximized={false}
            onSplitTab={vi.fn()}
            onCloseTab={onCloseTab}
            onToggleMaximize={vi.fn()}
            onCreateTabInPane={onCreateTabInPane}
            onRenameTab={vi.fn()}
            onMoveTabToPage={vi.fn()}
            onMoveTabToNewPage={vi.fn()}
          />
          <GridV2TabToolbar
            tab={doc.tabs["tab_8cj5t3b7hm2e"]}
            reconciled={rec["tab_8cj5t3b7hm2e"]}
            workspace={doc}
            selection={withOrigin.selection}
            isSolo={false}
            paneCount={2}
            paneWidth={640}
            isMaximized={false}
            onSplitTab={vi.fn()}
            onCloseTab={onCloseTab}
            onToggleMaximize={vi.fn()}
            onCreateTabInPane={onCreateTabInPane}
            onRenameTab={vi.fn()}
            onMoveTabToPage={vi.fn()}
            onMoveTabToNewPage={vi.fn()}
            onUpdatePlanMode={onUpdatePlanMode}
          />
        </div>
      </ToastProvider>,
    );

    // Multi-Tab toolbar for terminal shows cwd and does NOT repeat "Operator" title
    const termToolbar = screen.getByTestId("grid-v2-tab-toolbar-tab_7kf3m9x2qp4d");
    expect(termToolbar).toHaveAttribute("data-toolbar-mode", "multi");
    expect(termToolbar.textContent).not.toContain("Operator");
    expect(screen.getByTestId("grid-v2-toolbar-cwd-tab_7kf3m9x2qp4d")).toHaveTextContent(
      "/home/ubuntu/code/shllai/grid",
    );

    // Multi-Tab toolbar for plan omits title completely and exposes full Plan bar
    const planToolbar = screen.getByTestId("grid-v2-tab-toolbar-tab_8cj5t3b7hm2e");
    expect(planToolbar.textContent).not.toContain("Grid Pages");
    fireEvent.click(screen.getByTestId("grid-v2-plan-mode-tab_8cj5t3b7hm2e-list"));
    expect(onUpdatePlanMode).toHaveBeenCalledWith("tab_8cj5t3b7hm2e", "list");

    // Pill drag emits application/x-grid-tab+json, while pill × does NOT initiate drag
    const pill = screen.getByTestId("grid-v2-pane-pill-tab_4vn8p2w6ry9z");
    expect(pill).toHaveAttribute("data-drag-source", "pane-pill");
    const dt = makeDataTransfer();
    fireEvent.dragStart(pill, { dataTransfer: dt });
    expect(dt.getData(GRID_V2_TAB_DRAG_MIME)).toBe(
      '{"host_id":"host_y8m4k2qx7n3p","tab_id":"tab_4vn8p2w6ry9z"}',
    );

    const pillClose = screen.getByTestId("grid-v2-pane-pill-close-tab_4vn8p2w6ry9z");
    expect(pillClose).toHaveAttribute("draggable", "false");
    const closeDt = makeDataTransfer();
    fireEvent.dragStart(pillClose, { dataTransfer: closeDt });
    expect(closeDt.getData(GRID_V2_TAB_DRAG_MIME)).toBe("");

    fireEvent.click(pillClose);
    expect(onCloseTab).toHaveBeenCalledWith("tab_4vn8p2w6ry9z");

    // Pane + opens kind chooser and creates chosen kind anchored to this Pane
    fireEvent.click(screen.getByTestId("grid-v2-pane-add-tab_7kf3m9x2qp4d"));
    const webChoice = await screen.findByTestId("grid-v2-pane-add-choice-webview");
    fireEvent.click(webChoice);
    expect(onCreateTabInPane).toHaveBeenCalledWith("tab_7kf3m9x2qp4d", "webview");
  });

  it("disables Copy Link with explicit explanation when host has no registered HTTPS origin while keeping Copy Tab ID enabled", async () => {
    const doc = withoutOrigin.workspace!;
    const rec = withoutOrigin.tabs!;

    render(
      <ToastProvider>
        <GridV2TabToolbar
          tab={doc.tabs["tab_7kf3m9x2qp4d"]}
          reconciled={rec["tab_7kf3m9x2qp4d"]}
          workspace={doc}
          selection={withoutOrigin.selection}
          isSolo
          paneCount={1}
          paneWidth={700}
          isMaximized={false}
          onSplitTab={vi.fn()}
          onCloseTab={vi.fn()}
          onToggleMaximize={vi.fn()}
          onCreateTabInPane={vi.fn()}
          onRenameTab={vi.fn()}
          onMoveTabToPage={vi.fn()}
          onMoveTabToNewPage={vi.fn()}
        />
      </ToastProvider>,
    );

    expect(screen.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d")).toBeDisabled();
    expect(screen.queryByTestId("grid-v2-link-unavailable-tab_7kf3m9x2qp4d")).toBeNull();
    expect(screen.queryByText("No HTTPS origin")).toBeNull();

    fireEvent.click(screen.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d"));
    expect(
      await screen.findByTestId("grid-v2-menu-link-unavailable-tab_7kf3m9x2qp4d"),
    ).toHaveTextContent("Copy Link requires a registered HTTPS FQDN origin");
    expect(screen.getByTestId("grid-v2-menu-copy-link-tab_7kf3m9x2qp4d")).toBeDisabled();

    fireEvent.click(screen.getByTestId("grid-v2-menu-copy-id-tab_7kf3m9x2qp4d"));
    expect(copyToClipboardMock).toHaveBeenCalledWith("tab_7kf3m9x2qp4d");
  });

  it("rejects cross-host stage drops without calling move and accepts same-host drops", () => {
    const doc = withOrigin.workspace!;
    const rec = withOrigin.tabs!;
    const onMoveTab = vi.fn();
    const onInvalidDrop = vi.fn();

    render(
      <ToastProvider>
        <GridV2Stage
          page={doc.pages["pg_3mx8k4qp9w2d"]}
          workspace={doc}
          reconciledTabs={rec}
          selection={withOrigin.selection}
          maximizedTabId={null}
          onSelectTab={vi.fn()}
          onSplitTab={vi.fn()}
          onCloseTab={vi.fn()}
          onToggleMaximize={vi.fn()}
          onCreateTabInPane={vi.fn()}
          onRenameTab={vi.fn()}
          onMoveTab={onMoveTab}
          onInvalidDrop={onInvalidDrop}
          onCommitSplitWeights={vi.fn()}
        />
      </ToastProvider>,
    );

    const rightSlot = screen.getByTestId("grid-v2-pane-slot-tab_8cj5t3b7hm2e");

    // Cross-host drop is refused
    const badDt = makeDataTransfer();
    badDt.setData(
      GRID_V2_TAB_DRAG_MIME,
      JSON.stringify({ host_id: "host_9p3n7xq2k4m8", tab_id: "tab_7kf3m9x2qp4d" }),
    );
    fireEvent.drop(rightSlot, { dataTransfer: badDt });
    expect(onMoveTab).not.toHaveBeenCalled();
    expect(onInvalidDrop).toHaveBeenCalledWith(
      expect.objectContaining({ ok: false, reason: "cross_host" }),
    );

    // Same-host drop resolves live state and invokes onMoveTab
    const goodDt = makeDataTransfer();
    goodDt.setData(
      GRID_V2_TAB_DRAG_MIME,
      JSON.stringify({ host_id: "host_y8m4k2qx7n3p", tab_id: "tab_7kf3m9x2qp4d" }),
    );
    fireEvent.drop(rightSlot, { dataTransfer: goodDt });
    expect(onMoveTab).toHaveBeenCalledWith("tab_7kf3m9x2qp4d", {
      mode: "tab_pane",
      target_tab_id: "tab_8cj5t3b7hm2e",
    });
  });

  it("renders role-aware Host OP / Host + Plan OP badges and Tab Toolbar + Plan Tab Toolbar assignment menus", async () => {
    const doc = JSON.parse(JSON.stringify(withOrigin.workspace!)) as NonNullable<
      ReconciledWorkspaceV2["workspace"]
    >;
    doc.host_operator_tab_id = "tab_7kf3m9x2qp4d";
    const rec = JSON.parse(JSON.stringify(withOrigin.tabs!)) as NonNullable<
      ReconciledWorkspaceV2["tabs"]
    >;

    const onAssignHostOperator = vi.fn();
    const onAssignPlanOperator = vi.fn();
    const onClearHostOperator = vi.fn();
    const onSelectTab = vi.fn();

    render(
      <ToastProvider>
        <div>
          <GridV2TabToolbar
            tab={doc.tabs["tab_7kf3m9x2qp4d"]}
            reconciled={rec["tab_7kf3m9x2qp4d"]}
            workspace={doc}
            selection={withOrigin.selection}
            isSolo
            paneCount={1}
            isMaximized={false}
            onSplitTab={vi.fn()}
            onCloseTab={vi.fn()}
            onToggleMaximize={vi.fn()}
            onCreateTabInPane={vi.fn()}
            onRenameTab={vi.fn()}
            onMoveTabToPage={vi.fn()}
            onMoveTabToNewPage={vi.fn()}
            onAssignHostOperator={onAssignHostOperator}
            onClearHostOperator={onClearHostOperator}
            onAssignPlanOperator={onAssignPlanOperator}
            onClearPlanOperator={vi.fn()}
          />
          <GridV2TabToolbar
            tab={doc.tabs["tab_8cj5t3b7hm2e"]}
            reconciled={rec["tab_8cj5t3b7hm2e"]}
            workspace={doc}
            selection={withOrigin.selection}
            isSolo={false}
            paneCount={2}
            isMaximized={false}
            onSelectTab={onSelectTab}
            onSplitTab={vi.fn()}
            onCloseTab={vi.fn()}
            onToggleMaximize={vi.fn()}
            onCreateTabInPane={vi.fn()}
            onRenameTab={vi.fn()}
            onMoveTabToPage={vi.fn()}
            onMoveTabToNewPage={vi.fn()}
            onAssignPlanOperator={onAssignPlanOperator}
            onClearPlanOperator={vi.fn()}
          />
        </div>
      </ToastProvider>,
    );

    const opBadge = screen.getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d");
    expect(opBadge).toHaveAttribute("data-operator-role", "both");
    expect(opBadge).toHaveTextContent("Host + Plan OP");

    // Click badge -> open Operator Role menu and clear Host Operator
    fireEvent.click(opBadge);
    fireEvent.click(await screen.findByTestId("grid-v2-op-menu-clear-host-tab_7kf3m9x2qp4d"));
    expect(onClearHostOperator).toHaveBeenCalledTimes(1);

    // Plan Tab Toolbar pill shows active Plan Operator and allows assigning another terminal Tab
    const planPill = screen.getByTestId("grid-v2-plan-operator-pill-tab_8cj5t3b7hm2e");
    expect(planPill).toHaveTextContent("OP: Operator");
    fireEvent.click(planPill);
    fireEvent.click(await screen.findByTestId("grid-v2-plan-operator-option-tab_9fx2r6m3vw7b"));
    expect(onAssignPlanOperator).toHaveBeenCalledWith("shllai:960a9fcf1722", "tab_9fx2r6m3vw7b");
  });

  it("projects Plan zoom/fit, progress, bucket/canceled filter popover, and canonical 6-tab Settings sections in GridV2TabToolbar", async () => {
    const doc = withOrigin.workspace!;
    const rec = withOrigin.tabs!;
    const onPlanZoomAction = vi.fn();
    const onUpdatePlanViewport = vi.fn();
    const onUpdateSettingsSection = vi.fn();

    render(
      <ToastProvider>
        <div>
          <GridV2TabToolbar
            tab={doc.tabs["tab_8cj5t3b7hm2e"]}
            reconciled={rec["tab_8cj5t3b7hm2e"]}
            workspace={doc}
            selection={withOrigin.selection}
            isSolo={false}
            paneCount={2}
            paneWidth={640}
            isMaximized={false}
            planSummary={{ done: 2, total: 5, zoom: 1.15 }}
            onPlanZoomAction={onPlanZoomAction}
            onUpdatePlanViewport={onUpdatePlanViewport}
            onSplitTab={vi.fn()}
            onCloseTab={vi.fn()}
            onToggleMaximize={vi.fn()}
            onCreateTabInPane={vi.fn()}
            onRenameTab={vi.fn()}
            onMoveTabToPage={vi.fn()}
            onMoveTabToNewPage={vi.fn()}
          />
          <GridV2TabToolbar
            tab={doc.tabs["tab_5dq9g4k8ns3a"]}
            reconciled={rec["tab_5dq9g4k8ns3a"]}
            workspace={doc}
            selection={withOrigin.selection}
            isSolo={false}
            paneCount={2}
            paneWidth={640}
            isMaximized={false}
            onSplitTab={vi.fn()}
            onCloseTab={vi.fn()}
            onToggleMaximize={vi.fn()}
            onCreateTabInPane={vi.fn()}
            onRenameTab={vi.fn()}
            onMoveTabToPage={vi.fn()}
            onMoveTabToNewPage={vi.fn()}
            onUpdateSettingsSection={onUpdateSettingsSection}
          />
        </div>
      </ToastProvider>,
    );

    expect(screen.getByTestId("grid-v2-plan-progress-tab_8cj5t3b7hm2e")).toHaveTextContent("2/5");
    expect(screen.getByTestId("grid-v2-plan-zoom-pct-tab_8cj5t3b7hm2e")).toHaveTextContent("115%");

    fireEvent.click(screen.getByTestId("grid-v2-plan-zoom-in-tab_8cj5t3b7hm2e"));
    expect(onPlanZoomAction).toHaveBeenLastCalledWith({ delta: 0.1 });
    fireEvent.click(screen.getByTestId("grid-v2-plan-zoom-out-tab_8cj5t3b7hm2e"));
    expect(onPlanZoomAction).toHaveBeenLastCalledWith({ delta: -0.1 });
    fireEvent.click(screen.getByTestId("grid-v2-plan-zoom-fit-tab_8cj5t3b7hm2e"));
    expect(onPlanZoomAction).toHaveBeenLastCalledWith({ fit: true });

    // Filter popover updates bucket & Show canceled
    fireEvent.click(screen.getByTestId("grid-v2-plan-filter-btn-tab_8cj5t3b7hm2e"));
    fireEvent.click(
      await screen.findByTestId("grid-v2-plan-filter-bucket-tab_8cj5t3b7hm2e-HITL_ACTIONABLE"),
    );
    expect(onUpdatePlanViewport).toHaveBeenLastCalledWith(
      "tab_8cj5t3b7hm2e",
      expect.objectContaining({
        filters: expect.objectContaining({ bucket: "HITL_ACTIONABLE" }),
      }),
    );
    fireEvent.click(screen.getByTestId("grid-v2-plan-filter-canceled-tab_8cj5t3b7hm2e"));
    expect(onUpdatePlanViewport).toHaveBeenLastCalledWith(
      "tab_8cj5t3b7hm2e",
      expect.objectContaining({
        filters: expect.objectContaining({ show_canceled: "true" }),
      }),
    );

    // Canonical 6-tab Settings buttons
    for (const sec of ["general", "appearance", "agents", "hosts", "shortcuts", "all"]) {
      expect(
        screen.getByTestId(`grid-v2-settings-section-tab_5dq9g4k8ns3a-${sec}`),
      ).toBeInTheDocument();
    }
    fireEvent.click(screen.getByTestId("grid-v2-settings-section-tab_5dq9g4k8ns3a-appearance"));
    expect(onUpdateSettingsSection).toHaveBeenCalledWith("tab_5dq9g4k8ns3a", "appearance");
  });

  it("supports double-click inline rename on Pane Tab Bar pills while isolating close button and disabling drag", () => {
    const doc = withOrigin.workspace!;
    const rec = withOrigin.tabs!;
    const releasePage = doc.pages["pg_3mx8k4qp9w2d"];
    if (releasePage.layout?.type !== "split") throw new Error("expected split");
    const leftPane = releasePage.layout.children[0];
    if (leftPane.type !== "pane") throw new Error("expected pane");

    const onRenameTab = vi.fn();
    const onCloseTab = vi.fn();

    render(
      <GridV2PaneTabBar
        pane={leftPane}
        workspace={doc}
        reconciledTabs={rec}
        onSelectTab={vi.fn()}
        onCloseTab={onCloseTab}
        onCreateTabInPane={vi.fn()}
        onRenameTab={onRenameTab}
      />,
    );

    // Double-clicking the pill's × close button does NOT enter rename mode
    const closeBtn = screen.getByTestId("grid-v2-pane-pill-close-tab_4vn8p2w6ry9z");
    fireEvent.doubleClick(closeBtn);
    expect(screen.queryByTestId("grid-v2-pane-pill-rename-input-tab_4vn8p2w6ry9z")).toBeNull();

    // Double-clicking a Tab pill enters inline rename, focuses/selects text, and disables drag
    const pill = screen.getByTestId("grid-v2-pane-pill-tab_7kf3m9x2qp4d");
    fireEvent.doubleClick(pill);
    const input = screen.getByTestId(
      "grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d",
    ) as HTMLInputElement;
    expect(input).toHaveFocus();
    expect(input.value).toBe("Operator");
    expect(input.selectionStart).toBe(0);
    expect(input.selectionEnd).toBe("Operator".length);
    expect(pill).toHaveAttribute("draggable", "false");

    const dtWhileEditing = makeDataTransfer();
    fireEvent.dragStart(pill, { dataTransfer: dtWhileEditing });
    expect(dtWhileEditing.getData(GRID_V2_TAB_DRAG_MIME)).toBe("");

    // Enter commits rename and re-enables drag
    fireEvent.change(input, { target: { value: "Control Desk" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onRenameTab).toHaveBeenCalledTimes(1);
    expect(onRenameTab).toHaveBeenCalledWith("tab_7kf3m9x2qp4d", "Control Desk");
    expect(screen.queryByTestId("grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d")).toBeNull();
    expect(pill).toHaveAttribute("draggable", "true");

    // Escape cancels without mutating
    onRenameTab.mockClear();
    fireEvent.doubleClick(pill);
    const escInput = screen.getByTestId("grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d");
    fireEvent.change(escInput, { target: { value: "Ignored" } });
    fireEvent.keyDown(escInput, { key: "Escape" });
    expect(onRenameTab).not.toHaveBeenCalled();
    expect(screen.queryByTestId("grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d")).toBeNull();

    // Whitespace-only cancels without mutating; blur commits when changed, skips when unchanged
    fireEvent.doubleClick(pill);
    const blankInput = screen.getByTestId("grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d");
    fireEvent.change(blankInput, { target: { value: "   " } });
    fireEvent.blur(blankInput);
    expect(onRenameTab).not.toHaveBeenCalled();

    fireEvent.doubleClick(pill);
    const unchangedInput = screen.getByTestId("grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d");
    fireEvent.blur(unchangedInput);
    expect(onRenameTab).not.toHaveBeenCalled();

    fireEvent.doubleClick(pill);
    const blurCommitInput = screen.getByTestId("grid-v2-pane-pill-rename-input-tab_7kf3m9x2qp4d");
    fireEvent.change(blurCommitInput, { target: { value: "Blurred Title" } });
    fireEvent.blur(blurCommitInput);
    expect(onRenameTab).toHaveBeenCalledWith("tab_7kf3m9x2qp4d", "Blurred Title");
  });

  it("supports double-click inline rename on solo Tab toolbar title while ignoring drag grip and action buttons", () => {
    const doc = withOrigin.workspace!;
    const rec = withOrigin.tabs!;
    const onRenameTab = vi.fn();

    render(
      <ToastProvider>
        <GridV2TabToolbar
          tab={doc.tabs["tab_7kf3m9x2qp4d"]}
          reconciled={rec["tab_7kf3m9x2qp4d"]}
          workspace={doc}
          selection={withOrigin.selection}
          isSolo
          paneCount={1}
          paneWidth={800}
          isMaximized={false}
          onSplitTab={vi.fn()}
          onCloseTab={vi.fn()}
          onToggleMaximize={vi.fn()}
          onCreateTabInPane={vi.fn()}
          onRenameTab={onRenameTab}
          onMoveTabToPage={vi.fn()}
          onMoveTabToNewPage={vi.fn()}
        />
      </ToastProvider>,
    );

    // Double-clicking drag grip or toolbar action buttons does NOT open rename input
    fireEvent.doubleClick(screen.getByTestId("grid-v2-solo-grip-tab_7kf3m9x2qp4d"));
    expect(screen.queryByTestId("grid-v2-toolbar-rename-input-tab_7kf3m9x2qp4d")).toBeNull();

    fireEvent.doubleClick(screen.getByTestId("grid-v2-split-h-tab_7kf3m9x2qp4d"));
    expect(screen.queryByTestId("grid-v2-toolbar-rename-input-tab_7kf3m9x2qp4d")).toBeNull();

    fireEvent.doubleClick(screen.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d"));
    expect(screen.queryByTestId("grid-v2-toolbar-rename-input-tab_7kf3m9x2qp4d")).toBeNull();

    // Double-clicking solo title enters inline rename, focuses/selects text, and disables drag
    const soloDrag = screen.getByTestId("grid-v2-solo-drag-tab_7kf3m9x2qp4d");
    fireEvent.doubleClick(screen.getByTestId("grid-v2-toolbar-title-tab_7kf3m9x2qp4d"));
    const input = screen.getByTestId(
      "grid-v2-toolbar-rename-input-tab_7kf3m9x2qp4d",
    ) as HTMLInputElement;
    expect(input).toHaveFocus();
    expect(input.value).toBe("Operator");
    expect(input.selectionStart).toBe(0);
    expect(input.selectionEnd).toBe("Operator".length);
    expect(soloDrag).toHaveAttribute("draggable", "false");

    const dtWhileEditing = makeDataTransfer();
    fireEvent.dragStart(soloDrag, { dataTransfer: dtWhileEditing });
    expect(dtWhileEditing.getData(GRID_V2_TAB_DRAG_MIME)).toBe("");

    // Enter commits rename and restores draggable
    fireEvent.change(input, { target: { value: "Solo Terminal" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onRenameTab).toHaveBeenCalledTimes(1);
    expect(onRenameTab).toHaveBeenCalledWith("tab_7kf3m9x2qp4d", "Solo Terminal");
    expect(screen.queryByTestId("grid-v2-toolbar-rename-input-tab_7kf3m9x2qp4d")).toBeNull();
    expect(soloDrag).toHaveAttribute("draggable", "true");

    // Escape cancels without mutating
    onRenameTab.mockClear();
    fireEvent.doubleClick(screen.getByTestId("grid-v2-toolbar-title-tab_7kf3m9x2qp4d"));
    const escInput = screen.getByTestId("grid-v2-toolbar-rename-input-tab_7kf3m9x2qp4d");
    fireEvent.change(escInput, { target: { value: "Never Saved" } });
    fireEvent.keyDown(escInput, { key: "Escape" });
    expect(onRenameTab).not.toHaveBeenCalled();

    // Whitespace-only cancels; blur commits when changed
    fireEvent.doubleClick(screen.getByTestId("grid-v2-toolbar-title-tab_7kf3m9x2qp4d"));
    const blankInput = screen.getByTestId("grid-v2-toolbar-rename-input-tab_7kf3m9x2qp4d");
    fireEvent.change(blankInput, { target: { value: "   " } });
    fireEvent.blur(blankInput);
    expect(onRenameTab).not.toHaveBeenCalled();

    fireEvent.doubleClick(screen.getByTestId("grid-v2-toolbar-title-tab_7kf3m9x2qp4d"));
    const blurInput = screen.getByTestId("grid-v2-toolbar-rename-input-tab_7kf3m9x2qp4d");
    fireEvent.change(blurInput, { target: { value: "Renamed On Blur" } });
    fireEvent.blur(blurInput);
    expect(onRenameTab).toHaveBeenCalledWith("tab_7kf3m9x2qp4d", "Renamed On Blur");
  });
});
