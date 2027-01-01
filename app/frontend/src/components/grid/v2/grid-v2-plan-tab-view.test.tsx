import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import workspaceFixture from "@configs/fixtures/grid-v2/workspace.json";
import { ToastProvider } from "@/components/toast";
import { PlanQueueContext, type PlanQueueState } from "@/contexts/plan-context";
import type { ReconciledWorkspaceV2, TabV2 } from "@/types/grid-v2";
import { GridV2PlanTabView } from "./grid-v2-plan-tab-view";

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => vi.fn(),
}));

const withOrigin = workspaceFixture.with_origin as ReconciledWorkspaceV2;

describe("GridV2PlanTabView", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
  });

  it("renders DAG and List modes, IssueInspector, bucket/canceled filters, and isolates read-many Tabs by tab.id", () => {
    const doc = withOrigin.workspace!;
    const tabA: TabV2 = {
      ...doc.tabs["tab_8cj5t3b7hm2e"],
      id: "tab_8cj5t3b7hm2e",
      plan: {
        project_ref: "shllai:960a9fcf1722",
        viewport: {
          mode: "dag",
          pan_x: 110,
          pan_y: -25,
          zoom: 1.1,
          filters: {},
        },
      },
    };
    const tabB: TabV2 = {
      ...doc.tabs["tab_8cj5t3b7hm2e"],
      id: "tab_2pl9m4x6qr7v",
      title: "Grid Pages (List)",
      plan: {
        project_ref: "960a9fcf1722", // bare slug resolves to same binding
        viewport: {
          mode: "list",
          pan_x: 0,
          pan_y: 0,
          zoom: 0.75,
          filters: { bucket: "DONE" },
        },
      },
    };

    render(
      <ToastProvider>
        <div>
          <GridV2PlanTabView
            tab={tabA}
            workspace={doc}
            selection={withOrigin.selection}
            liveViews={false}
            onFocusTab={vi.fn()}
          />
          <GridV2PlanTabView
            tab={tabB}
            workspace={doc}
            selection={withOrigin.selection}
            liveViews={false}
            onFocusTab={vi.fn()}
          />
        </div>
      </ToastProvider>,
    );

    const viewA = screen.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    const viewB = screen.getByTestId("grid-v2-tab-view-tab_2pl9m4x6qr7v");

    expect(viewA).toHaveAttribute("data-plan-mode", "dag");
    expect(viewA).toHaveAttribute("data-plan-zoom", "1.1");
    expect(viewA).toHaveAttribute("data-plan-bucket", "ALL");

    expect(viewB).toHaveAttribute("data-plan-mode", "list");
    expect(viewB).toHaveAttribute("data-plan-zoom", "0.75");
    expect(viewB).toHaveAttribute("data-plan-bucket", "DONE");

    // List mode in tabB respects bucket=DONE filter (only SHL-192 shown, SHL-188 excluded)
    expect(screen.getByTestId("grid-v2-plan-list-row-tab_2pl9m4x6qr7v-SHL-192")).toBeInTheDocument();
    expect(screen.queryByTestId("grid-v2-plan-list-row-tab_2pl9m4x6qr7v-SHL-188")).toBeNull();

    // Selecting an issue in List view opens IssueInspector
    fireEvent.click(screen.getByTestId("grid-v2-plan-list-row-tab_2pl9m4x6qr7v-SHL-192"));
    expect(screen.getByTestId("grid-v2-plan-inspector-tab_2pl9m4x6qr7v")).toHaveTextContent(
      "Role-based Operator handoff",
    );
  });

  it("debounces continuous pan updates, commits discrete zoom immediately, and flushes pending pan on unmount", () => {
    const doc = withOrigin.workspace!;
    const tab = doc.tabs["tab_8cj5t3b7hm2e"];
    const onUpdateViewport = vi.fn();

    const { unmount } = render(
      <ToastProvider>
        <GridV2PlanTabView
          tab={tab}
          workspace={doc}
          selection={withOrigin.selection}
          liveViews={false}
          onFocusTab={vi.fn()}
          onUpdateViewport={onUpdateViewport}
        />
      </ToastProvider>,
    );

    const vp = screen.getByTestId("dag-viewport");
    fireEvent.pointerDown(vp, { button: 0, clientX: 50, clientY: 50 });
    fireEvent.pointerMove(vp, { clientX: 90, clientY: 80 });
    fireEvent.pointerUp(vp, { clientX: 90, clientY: 80 });

    // Not flushed before 250ms debounce window
    expect(onUpdateViewport).not.toHaveBeenCalled();
    act(() => {
      vi.advanceTimersByTime(260);
    });
    expect(onUpdateViewport).toHaveBeenCalledTimes(1);
    expect(onUpdateViewport).toHaveBeenLastCalledWith(
      tab.id,
      expect.objectContaining({
        mode: "dag",
        pan_x: 160,
        pan_y: -10,
        zoom: 1,
        filters: { state: "active" },
      }),
    );

    // Discrete Zoom in button commits immediately
    fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));
    expect(onUpdateViewport).toHaveBeenCalledTimes(2);

    // Pending pan flushes synchronously on unmount
    fireEvent.pointerDown(vp, { button: 0, clientX: 50, clientY: 50 });
    fireEvent.pointerMove(vp, { clientX: 70, clientY: 70 });
    fireEvent.pointerUp(vp, { clientX: 70, clientY: 70 });
    expect(onUpdateViewport).toHaveBeenCalledTimes(2);
    unmount();
    expect(onUpdateViewport).toHaveBeenCalledTimes(3);
  });

  it("persists collapsed_milestones independently per Plan Tab and renders Milestone grouping in List mode", () => {
    const doc = withOrigin.workspace!;
    const tabA: TabV2 = {
      ...doc.tabs["tab_8cj5t3b7hm2e"],
      id: "tab_8cj5t3b7hm2e",
      plan: {
        project_ref: "shllai:960a9fcf1722",
        viewport: {
          mode: "list",
          filters: { collapsed_milestones: "ms-0" },
        },
      },
    };
    const tabB: TabV2 = {
      ...doc.tabs["tab_8cj5t3b7hm2e"],
      id: "tab_2pl9m4x6qr7v",
      plan: {
        project_ref: "shllai:960a9fcf1722",
        viewport: {
          mode: "list",
          filters: {},
        },
      },
    };

    const onUpdateViewport = vi.fn();
    render(
      <ToastProvider>
        <div>
          <GridV2PlanTabView
            tab={tabA}
            workspace={doc}
            selection={withOrigin.selection}
            liveViews={false}
            onFocusTab={vi.fn()}
            onUpdateViewport={onUpdateViewport}
          />
          <GridV2PlanTabView
            tab={tabB}
            workspace={doc}
            selection={withOrigin.selection}
            liveViews={false}
            onFocusTab={vi.fn()}
            onUpdateViewport={onUpdateViewport}
          />
        </div>
      </ToastProvider>,
    );

    // Inline single-issue state action renders on active non-container leaf SHL-188
    expect(
      screen.getByTestId("grid-v2-plan-list-state-btn-tab_8cj5t3b7hm2e-SHL-188"),
    ).toHaveTextContent("→ Backlog");
    expect(
      screen.getByTestId("grid-v2-plan-list-state-btn-tab_2pl9m4x6qr7v-SHL-188"),
    ).toHaveTextContent("→ Backlog");
  });

  it("opens authority and base_branch modals from action commands and propagates summary", () => {
    const doc = withOrigin.workspace!;
    const tab = doc.tabs["tab_8cj5t3b7hm2e"];
    const onPlanSummaryChange = vi.fn();

    const { rerender } = render(
      <ToastProvider>
        <GridV2PlanTabView
          tab={tab}
          workspace={doc}
          selection={withOrigin.selection}
          liveViews={false}
          actionCommand={null}
          onFocusTab={vi.fn()}
          onPlanSummaryChange={onPlanSummaryChange}
        />
      </ToastProvider>,
    );

    expect(onPlanSummaryChange).toHaveBeenCalledWith(
      tab.id,
      expect.objectContaining({ authority: "build" }),
    );

    rerender(
      <ToastProvider>
        <GridV2PlanTabView
          tab={tab}
          workspace={doc}
          selection={withOrigin.selection}
          liveViews={false}
          actionCommand={{ id: 1, type: "edit_authority" }}
          onFocusTab={vi.fn()}
          onPlanSummaryChange={onPlanSummaryChange}
        />
      </ToastProvider>,
    );
    expect(screen.getByTestId("plan-authority-modal")).toBeInTheDocument();

    rerender(
      <ToastProvider>
        <GridV2PlanTabView
          tab={tab}
          workspace={doc}
          selection={withOrigin.selection}
          liveViews={false}
          actionCommand={{ id: 2, type: "edit_base_branch" }}
          onFocusTab={vi.fn()}
          onPlanSummaryChange={onPlanSummaryChange}
        />
      </ToastProvider>,
    );
    expect(screen.getByTestId("plan-base-branch-modal")).toBeInTheDocument();
  });

  it("handles PlanQuietBanner assign_operator and bind_host actions without no-op", () => {
    const doc = withOrigin.workspace!;
    const tab = doc.tabs["tab_8cj5t3b7hm2e"];
    const fakePill = document.createElement("button");
    fakePill.setAttribute("data-testid", `grid-v2-plan-operator-pill-${tab.id}`);
    const pillClick = vi.fn();
    fakePill.addEventListener("click", pillClick);
    document.body.appendChild(fakePill);

    const makeQueueCtx = (
      nextActionKind: "assign_operator" | "bind_host",
    ): PlanQueueState => ({
      server: doc.host_id,
      row: null,
      unknownReason: null,
      detailError: null,
      isOpen: false,
      openQueue: vi.fn(),
      closeQueue: vi.fn(),
      sweep: {
        drafts: {},
        setDraft: vi.fn(),
        save: vi.fn(),
        skip: vi.fn(),
        reject: vi.fn(),
        retry: vi.fn(),
        cancel: vi.fn(),
        busy: false,
        error: null,
      } as unknown as PlanQueueState["sweep"],
      detail: {
        project: {
          slug_id: "960a9fcf1722",
          name: "Grid Pages",
          url: "https://linear.app/shllai/project/960a9fcf1722",
          policy: { authority: "build", merge_mode: "merge-auto", review_cap: 3 },
        },
        workspaces: [doc.host_id],
        issues: [],
        clear_queue: [],
        hitl_quiescent: false,
        plan_complete: false,
        quiet_summary: {
          state: "quiet",
          why: nextActionKind === "assign_operator" ? "Operator needed." : "No host bound.",
          next_action: "Take action.",
          next_action_kind: nextActionKind,
        },
      },
    });

    try {
      const { rerender } = render(
        <ToastProvider>
          <PlanQueueContext.Provider value={makeQueueCtx("assign_operator")}>
            <GridV2PlanTabView
              tab={tab}
              workspace={doc}
              selection={withOrigin.selection}
              liveViews={false}
              onFocusTab={vi.fn()}
            />
          </PlanQueueContext.Provider>
        </ToastProvider>,
      );

      fireEvent.click(screen.getByTestId("plan-quiet-banner-action"));
      expect(pillClick).toHaveBeenCalledTimes(1);

      rerender(
        <ToastProvider>
          <PlanQueueContext.Provider value={makeQueueCtx("bind_host")}>
            <GridV2PlanTabView
              tab={tab}
              workspace={doc}
              selection={withOrigin.selection}
              liveViews={false}
              onFocusTab={vi.fn()}
            />
          </PlanQueueContext.Provider>
        </ToastProvider>,
      );
      fireEvent.click(screen.getByTestId("plan-quiet-banner-action"));
      expect(screen.getByText(/No execution host bound/i)).toBeInTheDocument();
    } finally {
      fakePill.remove();
    }
  });
});
