import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { ApiError, type PlanDetail, type PlanIssue } from "@/api/client";
import { IssueInspector } from "./issue-inspector";

const mocks = vi.hoisted(() => ({
  navigate: vi.fn(),
  retryPlanIssue: vi.fn(),
  cloneAndRetryPlanIssue: vi.fn(),
  getGridOpStatus: vi.fn(),
}));

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => mocks.navigate,
}));

vi.mock("@/api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/client")>()),
  retryPlanIssue: mocks.retryPlanIssue,
  cloneAndRetryPlanIssue: mocks.cloneAndRetryPlanIssue,
  getGridOpStatus: mocks.getGridOpStatus,
}));

function makeDetail(issue: PlanIssue): PlanDetail {
  return {
    project: {
      slug_id: "573761b6c268",
      name: "Plan Host",
      url: "https://linear.app/shllai/project/p-573761b6c268",
      policy: {
        authority: "build",
        merge_mode: "merge-auto",
        review_cap: 3,
        owner_host: "aws-01",
      },
    },
    workspaces: ["host_abc123def456"],
    issues: [issue],
    clear_queue: [],
    hitl_quiescent: false,
    plan_complete: false,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  cleanup();
});

describe("IssueInspector missing-repo recovery & op_id reconciliation", () => {
  it("shows structured missing-repo/credentials diagnostics and clones registered repo by name", async () => {
    const issue: PlanIssue = {
      identifier: "SHL-42",
      title: "Fix payments webhook",
      url: "https://linear.app/x/issue/SHL-42",
      kind: "build",
      actor: "ai",
      repo: "payments",
      canonical_state: "In Progress",
      bucket: "HITL_ACTIONABLE",
      tabs: [],
      pr: null,
      repo_recovery: {
        reason: "clone_auth_failed",
        repo: "payments",
        host: "aws-01",
        missing: "git SSH/HTTPS credentials failed cloning payments on aws-01",
        remediation: "Configure SSH keys on aws-01 and click Clone & Retry.",
        can_clone_by_name: true,
        needs_url: false,
      },
    };
    const onMutated = vi.fn();
    mocks.cloneAndRetryPlanIssue.mockResolvedValue({
      issue: "SHL-42",
      state: "Ready",
      cloned_repo: "payments",
      cloned_path: "/code/payments",
      op_id: "op_01TEST",
      woke: [],
      unreadable: [],
    });

    render(
      <IssueInspector
        detail={makeDetail(issue)}
        issue={issue}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
        onMutated={onMutated}
      />,
    );

    const box = screen.getByTestId("inspector-repo-recovery");
    expect(box).toHaveTextContent("clone_auth_failed");
    expect(box).toHaveTextContent("host: aws-01");
    expect(box).toHaveTextContent("git SSH/HTTPS credentials failed cloning payments on aws-01");
    expect(screen.queryByTestId("inspector-clone-url-input")).toBeNull();

    fireEvent.click(screen.getByTestId("inspector-clone-retry-btn"));
    await waitFor(() => expect(mocks.cloneAndRetryPlanIssue).toHaveBeenCalledTimes(1));
    expect(mocks.cloneAndRetryPlanIssue).toHaveBeenCalledWith(
      "573761b6c268",
      "SHL-42",
      expect.objectContaining({
        repo: "payments",
        op_id: expect.stringMatching(/^op_/),
      }),
    );
    expect(onMutated).toHaveBeenCalledTimes(1);
  });

  it("prompts for git URL on unregistered repo, reuses exact op_id after ambiguous drop, and reconciles on reconnect", async () => {
    const issue: PlanIssue = {
      identifier: "SHL-43",
      title: "Add billing service",
      url: "https://linear.app/x/issue/SHL-43",
      kind: "build",
      actor: "ai",
      repo: "billing",
      canonical_state: "In Progress",
      bucket: "HITL_ACTIONABLE",
      tabs: [],
      pr: null,
      repo_recovery: {
        reason: "repo_unregistered",
        repo: "billing",
        host: "aws-01",
        missing: 'repo "billing" is not registered in hop on aws-01',
        remediation: "Provide a git URL in Clone & Retry.",
        can_clone_by_name: false,
        needs_url: true,
      },
    };
    const onMutated = vi.fn();
    const detail = makeDetail(issue);

    // 1. First call drops with ambiguous network error; op_id must be retained.
    mocks.cloneAndRetryPlanIssue.mockRejectedValueOnce(new Error("Failed to fetch"));

    const { rerender } = render(
      <IssueInspector
        detail={detail}
        issue={issue}
        isDisconnected={false}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
        onMutated={onMutated}
      />,
    );

    const btn = screen.getByTestId("inspector-clone-retry-btn");
    expect(btn).toBeDisabled();

    fireEvent.change(screen.getByTestId("inspector-clone-url-input"), {
      target: { value: "https://github.com/org/billing.git" },
    });
    expect(btn).not.toBeDisabled();

    fireEvent.click(btn);
    await waitFor(() => expect(mocks.cloneAndRetryPlanIssue).toHaveBeenCalledTimes(1));
    const firstOpId = mocks.cloneAndRetryPlanIssue.mock.calls[0][2].op_id as string;
    expect(firstOpId).toMatch(/^op_/);
    expect(await screen.findByTestId("inspector-retained-op-id")).toHaveTextContent(firstOpId);

    // 2. Simulate disconnect -> reconnect where GET /api/grid/ops/{opId} reports "unknown",
    // then manual retry sends the EXACT same op_id.
    mocks.getGridOpStatus.mockResolvedValueOnce({ op_id: firstOpId, status: "unknown" });
    rerender(
      <IssueInspector
        detail={detail}
        issue={issue}
        isDisconnected={true}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
        onMutated={onMutated}
      />,
    );
    rerender(
      <IssueInspector
        detail={detail}
        issue={issue}
        isDisconnected={false}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
        onMutated={onMutated}
      />,
    );

    await waitFor(() => expect(mocks.getGridOpStatus).toHaveBeenCalledWith(firstOpId));
    expect(screen.getByTestId("inspector-op-reconcile-notice")).toHaveTextContent(firstOpId);

    mocks.cloneAndRetryPlanIssue.mockResolvedValueOnce({
      issue: "SHL-43",
      state: "Ready",
      cloned_repo: "billing",
      op_id: firstOpId,
      idempotent_replay: false,
      woke: [],
      unreadable: [],
    });
    fireEvent.click(screen.getByTestId("inspector-clone-retry-btn"));
    await waitFor(() => expect(mocks.cloneAndRetryPlanIssue).toHaveBeenCalledTimes(2));
    expect(mocks.cloneAndRetryPlanIssue.mock.calls[1][2].op_id).toBe(firstOpId);
    expect(onMutated).toHaveBeenCalledTimes(1);

    // 3. Plain Retry after ambiguous 502 drop reconciles as "committed" on reconnect without re-posting.
    mocks.retryPlanIssue.mockRejectedValueOnce(new ApiError("Bad Gateway", 502));
    fireEvent.click(screen.getByRole("button", { name: "↺ Retry → Ready" }));
    await waitFor(() => expect(mocks.retryPlanIssue).toHaveBeenCalledTimes(1));
    const retryOpId = mocks.retryPlanIssue.mock.calls[0][2].op_id as string;

    mocks.getGridOpStatus.mockResolvedValueOnce({ op_id: retryOpId, status: "committed", rev: 9 });
    rerender(
      <IssueInspector
        detail={detail}
        issue={issue}
        isDisconnected={true}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
        onMutated={onMutated}
      />,
    );
    rerender(
      <IssueInspector
        detail={detail}
        issue={issue}
        isDisconnected={false}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
        onMutated={onMutated}
      />,
    );
    await waitFor(() => expect(mocks.getGridOpStatus).toHaveBeenCalledWith(retryOpId));
    await waitFor(() => expect(onMutated).toHaveBeenCalledTimes(2));
    expect(mocks.retryPlanIssue).toHaveBeenCalledTimes(1);
  });
});

describe("IssueInspector execution modes & human resolution gating", () => {
  it("displays Choose execution mode for unset issues and never exposes manual Done", () => {
    const issue: PlanIssue = {
      identifier: "SHL-70",
      title: "Unlabeled task",
      url: "https://linear.app/x/issue/SHL-70",
      kind: "",
      execution_mode: "",
      execution_mode_source: "unset",
      canonical_state: "Ready",
      bucket: "HITL_ACTIONABLE",
      reason: "Choose execution mode",
      tabs: [],
      pr: null,
    };

    render(
      <IssueInspector
        detail={makeDetail(issue)}
        issue={issue}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
      />,
    );

    expect(screen.getByTestId("inspector-execution-mode")).toHaveTextContent("Choose execution mode");
    expect(screen.queryByTestId("inspector-answer-form")).toBeNull();
    expect(screen.queryByRole("button", { name: /Done/i })).toBeNull();
  });

  it("allows human-mode issues to resolve via answer composer while blocking manual Done for non-human modes", () => {
    const humanIssue: PlanIssue = {
      identifier: "SHL-71",
      title: "Explicit human review",
      url: "https://linear.app/x/issue/SHL-71",
      kind: "",
      execution_mode: "human",
      execution_mode_source: "issue",
      canonical_state: "Ready",
      bucket: "HITL_ACTIONABLE",
      tabs: [],
      pr: null,
    };

    const { rerender } = render(
      <IssueInspector
        detail={makeDetail(humanIssue)}
        issue={humanIssue}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
      />,
    );

    expect(screen.getByTestId("inspector-execution-mode")).toHaveTextContent("mode:human");
    expect(screen.getByTestId("inspector-answer-form")).toBeInTheDocument();

    const opIssue: PlanIssue = {
      identifier: "SHL-72",
      title: "Operator verification",
      url: "https://linear.app/x/issue/SHL-72",
      kind: "",
      execution_mode: "operator",
      execution_mode_source: "issue",
      canonical_state: "In Progress",
      bucket: "AI_RUNNING",
      tabs: [],
      pr: null,
      operator_claim: {
        operator_tab_id: "tab_aaaaaaaaaaaa",
        attempt_seq: 1,
      },
    };

    rerender(
      <IssueInspector
        detail={makeDetail(opIssue)}
        issue={opIssue}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
      />,
    );

    expect(screen.getByTestId("inspector-execution-mode")).toHaveTextContent("mode:operator");
    expect(screen.getByTestId("inspector-operator-claim")).toHaveTextContent("claim:tab_aaaaaaaaaaaa #1");
    expect(screen.queryByTestId("inspector-answer-form")).toBeNull();
    expect(screen.queryByRole("button", { name: /Done/i })).toBeNull();
  });
});
