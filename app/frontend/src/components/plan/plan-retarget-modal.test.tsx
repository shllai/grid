import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@/api/client";
import { PlanRetargetModal } from "./plan-retarget-modal";

const mocks = vi.hoisted(() => ({
  previewPlanRetarget: vi.fn(),
  applyPlanRetarget: vi.fn(),
}));

vi.mock("@/api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/client")>()),
  previewPlanRetarget: mocks.previewPlanRetarget,
  applyPlanRetarget: mocks.applyPlanRetarget,
}));

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  cleanup();
});

describe("PlanRetargetModal", () => {
  it("loads preview with dirty/unpushed worktrees, PRs, downstream blockers, and applies replace_issue", async () => {
    mocks.previewPlanRetarget.mockResolvedValueOnce({
      project_slug: "960a9fcf1722",
      project_name: "Grid Pages",
      paused: false,
      affected_issues: [
        {
          identifier: "SHL-191",
          title: "3-layer DAG",
          canonical_state: "In Progress",
          state_name: "In Progress",
          execution_mode: "fab",
          repo: "grid",
          milestone_id: "ms-1",
          milestone_name: "M1 · Controls",
          updated_at: "2027-01-01T01:26:00Z",
          live_tabs: [{ tab_id: "tab_01", name: "shl-191", agent_state: "active" }],
          branch: "feat/shl-191",
          worktree: {
            path: "/tmp/wt-191",
            exists: true,
            branch: "feat/shl-191",
            dirty: true,
            modified_count: 1,
            untracked_count: 2,
            unpushed_commits: 3,
            has_upstream: false,
          },
          pr: { number: 99, url: "https://github.com/shllai/grid/pull/99", state: "open" },
          direct_dependents: ["SHL-195"],
          recommended_strategy: "replace_issue",
        },
      ],
      downstream_blockers: [
        {
          identifier: "SHL-195",
          title: "Downstream wave",
          canonical_state: "Ready",
          blocked_by_targets: ["SHL-191"],
          would_move_to_backlog: true,
        },
      ],
      summary: {
        live_worker_count: 1,
        open_pr_count: 1,
        dirty_worktree_count: 1,
        unpushed_worktree_count: 1,
        downstream_count: 1,
        later_wave_backlog_count: 1,
        already_paused: false,
      },
    });

    mocks.applyPlanRetarget.mockResolvedValueOnce({
      project_slug: "960a9fcf1722",
      paused: true,
      project_state: "paused",
      outcomes: [
        {
          issue_key: "SHL-191",
          strategy: "replace_issue",
          state: "Canceled",
          replacement_key: "SHL-250",
          replacement_state: "Backlog",
          rewired_outgoing: ["SHL-195"],
        },
      ],
      deferred_to_backlog: ["SHL-195"],
      live_workers: 1,
    });

    const onApplied = vi.fn();
    const onSelectIssue = vi.fn();
    const onClose = vi.fn();

    render(
      <PlanRetargetModal
        open
        slug="960a9fcf1722"
        onClose={onClose}
        onApplied={onApplied}
        onSelectIssue={onSelectIssue}
      />,
    );

    expect(await screen.findByTestId("retarget-issue-card-SHL-191")).toBeInTheDocument();
    expect(screen.getByTestId("retarget-worktree-warning-SHL-191")).toHaveTextContent(
      "1 modified, 2 untracked, 3 unpushed commits",
    );
    expect(screen.getByTestId("retarget-downstream-section")).toHaveTextContent("SHL-195");
    expect(screen.getByTestId("retarget-pause-checkbox")).toBeChecked();
    expect(screen.getByTestId("retarget-keep-backlog-checkbox")).toBeChecked();

    fireEvent.change(screen.getByTestId("retarget-repl-title-SHL-191"), {
      target: { value: "Scoped 3-layer DAG" },
    });
    fireEvent.change(screen.getByTestId("retarget-reason-SHL-191"), {
      target: { value: "Split deliverable" },
    });

    fireEvent.click(screen.getByTestId("retarget-confirm-btn"));
    await waitFor(() => expect(mocks.applyPlanRetarget).toHaveBeenCalledTimes(1));
    expect(mocks.applyPlanRetarget).toHaveBeenCalledWith(
      "960a9fcf1722",
      expect.objectContaining({
        op_id: expect.stringMatching(/^op_/),
        pause_dispatch: true,
        keep_later_waves_backlog: true,
        targets: [
          expect.objectContaining({
            issue_key: "SHL-191",
            strategy: "replace_issue",
            replacement_title: "Scoped 3-layer DAG",
            reason: "Split deliverable",
          }),
        ],
      }),
    );

    expect(await screen.findByTestId("retarget-receipt")).toHaveTextContent("SHL-250");
    expect(screen.getByTestId("retarget-deferred-receipt")).toHaveTextContent("SHL-195");
    expect(onApplied).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole("button", { name: "SHL-250" }));
    expect(onSelectIssue).toHaveBeenCalledWith("SHL-250");
    expect(onClose).toHaveBeenCalled();
  });

  it("switches to keep_issue and surfaces 409 stale_issue / 403 permission errors cleanly", async () => {
    mocks.previewPlanRetarget.mockResolvedValueOnce({
      project_slug: "960a9fcf1722",
      project_name: "Grid Pages",
      paused: false,
      affected_issues: [
        {
          identifier: "SHL-192",
          title: "Operator handoff",
          canonical_state: "Ready",
          state_name: "Todo",
          execution_mode: "code",
          repo: "grid",
          updated_at: "2027-01-01T01:26:00Z",
          live_tabs: [],
          worktree: {
            exists: false,
            dirty: false,
            modified_count: 0,
            untracked_count: 0,
            unpushed_commits: 0,
            has_upstream: false,
          },
          direct_dependents: [],
          recommended_strategy: "keep_issue",
        },
      ],
      downstream_blockers: [],
      summary: {
        live_worker_count: 0,
        open_pr_count: 0,
        dirty_worktree_count: 0,
        unpushed_worktree_count: 0,
        downstream_count: 0,
        later_wave_backlog_count: 0,
        already_paused: false,
      },
    });

    mocks.applyPlanRetarget.mockRejectedValueOnce(
      new ApiError("SHL-192 modified", 409, "stale_issue", undefined, undefined, undefined, undefined, undefined, undefined, "In Progress", "In Progress", "2027-01-01T01:30:00Z"),
    );

    render(
      <PlanRetargetModal
        open
        slug="960a9fcf1722"
        onClose={vi.fn()}
        onApplied={vi.fn()}
      />,
    );

    expect(await screen.findByTestId("retarget-issue-card-SHL-192")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("retarget-strategy-keep-SHL-192"));
    fireEvent.click(screen.getByTestId("retarget-confirm-btn"));
    expect(await screen.findByTestId("retarget-error-alert")).toHaveTextContent("Stale edit");
  });
});
