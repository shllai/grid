import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { ApiError, type PlanDetail, type PlanIssue } from "@/api/client";
import { IssueInspector } from "./issue-inspector";

const mocks = vi.hoisted(() => ({
  navigate: vi.fn(),
  retryPlanIssue: vi.fn(),
  cloneAndRetryPlanIssue: vi.fn(),
  cleanupPlanIssueWorktree: vi.fn(),
  preflightPlanIssue: vi.fn(),
  getGridOpStatus: vi.fn(),
  movePlanIssue: vi.fn(),
}));

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => mocks.navigate,
}));

vi.mock("@/api/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/api/client")>()),
  retryPlanIssue: mocks.retryPlanIssue,
  cloneAndRetryPlanIssue: mocks.cloneAndRetryPlanIssue,
  cleanupPlanIssueWorktree: mocks.cleanupPlanIssueWorktree,
  preflightPlanIssue: mocks.preflightPlanIssue,
  getGridOpStatus: mocks.getGridOpStatus,
  movePlanIssue: mocks.movePlanIssue,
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

describe("IssueInspector Milestone, Related links, Superseded & Direct State Controls", () => {
  it("renders Milestone metadata, clickable Related context links, Superseded banner, and Retarget button", () => {
    const issue: PlanIssue = {
      identifier: "SHL-191",
      title: "Old DAG slice",
      url: "https://linear.app/x/issue/SHL-191",
      kind: "build",
      execution_mode: "fab",
      canonical_state: "Canceled",
      state_name: "Canceled",
      milestone_id: "ms-1",
      milestone_name: "M1 · Controls",
      superseded_by: "SHL-250",
      related: ["SHL-179"],
      tabs: [],
      pr: null,
    };
    const relIssue: PlanIssue = {
      identifier: "SHL-179",
      title: "Related design",
      url: "https://linear.app/x/issue/SHL-179",
      kind: "research",
      canonical_state: "Done",
      bucket: "DONE",
      tabs: [],
      pr: null,
    };
    const replIssue: PlanIssue = {
      identifier: "SHL-250",
      title: "New DAG slice",
      url: "https://linear.app/x/issue/SHL-250",
      kind: "build",
      canonical_state: "Backlog",
      bucket: "BACKLOG",
      tabs: [],
      pr: null,
    };
    const detail = makeDetail(issue);
    detail.issues.push(relIssue, replIssue);

    const onSelectIssue = vi.fn();
    render(
      <IssueInspector
        detail={detail}
        issue={issue}
        onSelectIssue={onSelectIssue}
        onOpenClearQueue={vi.fn()}
      />,
    );

    expect(screen.getByTestId("inspector-milestone")).toHaveTextContent("milestone:M1 · Controls");
    expect(screen.getByTestId("inspector-superseded-banner")).toHaveTextContent("Superseded by SHL-250");
    fireEvent.click(screen.getByRole("button", { name: /Inspect SHL-250/ }));
    expect(onSelectIssue).toHaveBeenCalledWith("SHL-250");

    expect(screen.getByTestId("inspector-related-section")).toHaveTextContent("Related (context) (1)");
    fireEvent.click(screen.getByTestId("inspector-related-link-SHL-179"));
    expect(onSelectIssue).toHaveBeenCalledWith("SHL-179");
  });

  it("supports team-native Backlog <-> Todo, non-interrupting In Progress -> Backlog, 409 stale, and 403 permission alerts", async () => {
    const issue: PlanIssue = {
      identifier: "SHL-191",
      title: "Active leaf",
      url: "https://linear.app/x/issue/SHL-191",
      kind: "build",
      execution_mode: "fab",
      canonical_state: "Backlog",
      state_name: "Backlog",
      updated_at: "2027-01-01T01:26:00Z",
      tabs: [],
      pr: null,
    };
    const detail = makeDetail(issue);
    detail.project.org_slug = "shllai";
    detail.team_states = [
      { id: "st-b", name: "Backlog", type: "backlog" },
      { id: "st-t", name: "Todo", type: "unstarted" },
      { id: "st-p", name: "In Progress", type: "started" },
      { id: "st-d", name: "Done", type: "completed" },
    ];

    const onMutated = vi.fn();
    const onRefreshPlan = vi.fn();
    const onOpenRetarget = vi.fn();

    mocks.movePlanIssue.mockResolvedValueOnce({
      issue: "SHL-191",
      state: "Ready",
      state_name: "Todo",
      updated_at: "2027-01-01T01:27:00Z",
      woke: [],
      unreadable: [],
    });

    const { rerender } = render(
      <IssueInspector
        detail={detail}
        issue={issue}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
        onMutated={onMutated}
        onRefreshPlan={onRefreshPlan}
        onOpenRetarget={onOpenRetarget}
      />,
    );

    const toReadyBtn = screen.getByTestId("inspector-state-to-ready");
    expect(toReadyBtn).toHaveTextContent("Move to Todo");
    fireEvent.click(toReadyBtn);
    await waitFor(() =>
      expect(mocks.movePlanIssue).toHaveBeenCalledWith("573761b6c268", "SHL-191", "Todo", {
        expectedUpdatedAt: "2027-01-01T01:26:00Z",
      }),
    );

    // Retarget... button triggers callback
    fireEvent.click(screen.getByTestId("inspector-retarget-btn"));
    expect(onOpenRetarget).toHaveBeenCalledWith("SHL-191");

    // In Progress -> Backlog shows worker_still_running notice and surfaces 409 / 403 cleanly
    const runningIssue: PlanIssue = {
      ...issue,
      canonical_state: "In Progress",
      state_name: "In Progress",
      updated_at: "2027-01-01T01:28:00Z",
    };
    const runningDetail = { ...detail, issues: [runningIssue] };
    mocks.movePlanIssue.mockResolvedValueOnce({
      issue: "SHL-191",
      state: "Backlog",
      state_name: "Backlog",
      updated_at: "2027-01-01T01:29:00Z",
      worker_still_running: true,
      live_tabs: 1,
      woke: [],
      unreadable: [],
    });

    rerender(
      <IssueInspector
        detail={runningDetail}
        issue={runningIssue}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
        onMutated={onMutated}
        onRefreshPlan={onRefreshPlan}
        onOpenRetarget={onOpenRetarget}
      />,
    );

    fireEvent.click(screen.getByTestId("inspector-state-to-backlog"));
    expect(await screen.findByTestId("inspector-worker-still-running-notice")).toHaveTextContent(
      "future dispatch/retries stopped while 1 live worker Tab continues running",
    );

    // 409 stale_issue renders alert + Refresh button
    mocks.movePlanIssue.mockRejectedValueOnce(
      new ApiError(
        "SHL-191 modified",
        409,
        "stale_issue",
        undefined,
        undefined,
        undefined,
        undefined,
        undefined,
        undefined,
        "Done",
        "Done",
        "2027-01-01T01:30:00Z",
      ),
    );
    fireEvent.click(screen.getByTestId("inspector-state-to-backlog"));
    const staleAlert = await screen.findByTestId("inspector-stale-state-alert");
    expect(staleAlert).toHaveTextContent("now Done");
    fireEvent.click(screen.getByTestId("inspector-stale-refresh-btn"));
    expect(onRefreshPlan).toHaveBeenCalledTimes(1);

    // 403 linear_permission_denied renders permission alert naming account
    mocks.movePlanIssue.mockRejectedValueOnce(
      new ApiError("Team write denied", 403, "linear_permission_denied"),
    );
    fireEvent.click(screen.getByTestId("inspector-state-to-backlog"));
    const permAlert = await screen.findByTestId("inspector-permission-alert");
    expect(permAlert).toHaveTextContent("Linear permission denied");
    expect(permAlert).toHaveTextContent("shllai");
  });
});

describe("IssueInspector worktree retention, preflight, error separation & old-base PR", () => {
  it("renders dirty worktree protection, separated launch vs retry errors, old-base PR callout, and preflight re-check", async () => {
    const issue: PlanIssue = {
      identifier: "SHL-194",
      title: "Harden preflight",
      url: "https://linear.app/shllai/issue/SHL-194",
      kind: "build",
      execution_mode: "code",
      actor: "ai",
      repo: "plain-repo",
      canonical_state: "In Review",
      bucket: "HITL_ACTIONABLE",
      dispatched_base: "main",
      tabs: [],
      pr: {
        number: 80,
        url: "https://github.com/o/r/pull/80",
        state: "open",
        checks: "pass",
        base_ref_name: "main",
        base_mismatch: true,
        expected_base_branch: "release/v0.2",
      },
      worktree: {
        path: "/tmp/wt/plan-shl-194",
        name: "plan-shl-194",
        branch: "plan-shl-194",
        exists: true,
        retained: true,
        live_worker: false,
        dirty: true,
        modified_count: 1,
        untracked_count: 1,
        unpushed_commits: 2,
        has_upstream: true,
        sample_dirty_files: ["M foo.ts", "?? temp.txt"],
        can_safe_cleanup: false,
        cleanup_blocked_reason: "Protected: 1 modified file, 1 untracked file, 2 unpushed commits",
      },
      preflight: {
        status: "error",
        code: "worktree_init_fab_mismatch",
        message: "Repo .envrc invokes fab without fab/",
        repo_name: "plain-repo",
        repo_path: "/src/plain-repo",
        repo_resolved: true,
        base_branch: "release/v0.2",
        execution_mode: "code",
        has_fab: false,
        worktree_init_script: "fab sync",
        worktree_init_source: "repo_envrc",
        checks: [
          {
            code: "worktree_init_fab_mismatch",
            severity: "error",
            message: "Repo .envrc invokes fab without fab/",
            remediation: "Remove WORKTREE_INIT_SCRIPT from .envrc",
          },
        ],
      },
      launch_error: {
        code: "worktree_init_failed",
        phase: "worktree_init",
        message: "wt init exited 7",
        occurred_at: "2027-01-01T00:00:00Z",
      },
      retry_error: {
        code: "worktree_protected",
        phase: "retry",
        message: "Protected: 1 modified file",
        occurred_at: "2027-01-01T00:05:00Z",
        retry_mode: "fresh",
      },
    };
    const detail = makeDetail(issue);
    detail.project.policy!.base_branch = "release/v0.2";

    mocks.preflightPlanIssue.mockResolvedValueOnce({
      issue: "SHL-194",
      preflight: {
        status: "ok",
        repo_name: "plain-repo",
        repo_path: "/src/plain-repo",
        repo_resolved: true,
        base_branch: "release/v0.2",
        execution_mode: "code",
        has_fab: false,
        worktree_init_source: "none",
        checks: [],
      },
    });
    mocks.retryPlanIssue.mockResolvedValue({
      issue: "SHL-194",
      state: "Ready",
      worktree_mode: "resume",
      woke: [],
      unreadable: [],
    });

    render(
      <IssueInspector
        detail={detail}
        issue={issue}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
        onMutated={vi.fn()}
      />,
    );

    // 1. Old-base PR callout
    const oldBase = screen.getByTestId("inspector-old-base-callout");
    expect(oldBase).toHaveTextContent("base: main ≠ release/v0.2");
    expect(oldBase).toHaveTextContent("Dispatched base snapshot: main");

    // 2. Separated launch_error vs retry_error
    expect(screen.getByTestId("inspector-launch-error")).toHaveTextContent("wt init exited 7");
    expect(screen.getByTestId("inspector-retry-error")).toHaveTextContent("Protected: 1 modified file");

    // 3. Worktree & Recovery section (dirty -> Fresh & Safe cleanup disabled, Resume enabled)
    expect(screen.getByTestId("inspector-worktree-blocked-reason")).toHaveTextContent(
      "1 modified file, 1 untracked file, 2 unpushed commits",
    );
    expect(screen.getByTestId("inspector-worktree-fresh-btn")).toBeDisabled();
    expect(screen.getByTestId("inspector-worktree-cleanup-btn")).toBeDisabled();
    fireEvent.click(screen.getByTestId("inspector-worktree-resume-btn"));
    await waitFor(() =>
      expect(mocks.retryPlanIssue).toHaveBeenCalledWith(
        "573761b6c268",
        "SHL-194",
        expect.objectContaining({ worktree_mode: "resume" }),
      ),
    );

    // 4. Preflight mismatch & Re-check preflight button
    expect(screen.getByTestId("inspector-preflight-status")).toHaveTextContent("error");
    expect(screen.getByTestId("inspector-preflight-check-worktree_init_fab_mismatch")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("inspector-preflight-recheck-btn"));
    await waitFor(() =>
      expect(screen.getByTestId("inspector-preflight-status")).toHaveTextContent("ok"),
    );
  });

  it("enables Safe cleanup and Fresh worktree on clean retained worktree", async () => {
    const issue: PlanIssue = {
      identifier: "SHL-195",
      title: "Clean worktree",
      url: "https://linear.app/shllai/issue/SHL-195",
      kind: "build",
      execution_mode: "code",
      actor: "ai",
      repo: "grid",
      canonical_state: "In Review",
      bucket: "IN_REVIEW",
      tabs: [],
      pr: null,
      worktree: {
        path: "/tmp/wt/plan-shl-195",
        name: "plan-shl-195",
        branch: "plan-shl-195",
        exists: true,
        retained: true,
        live_worker: false,
        dirty: false,
        modified_count: 0,
        untracked_count: 0,
        unpushed_commits: 0,
        has_upstream: true,
        can_safe_cleanup: true,
      },
    };
    mocks.cleanupPlanIssueWorktree.mockResolvedValueOnce({
      issue: "SHL-195",
      removed: true,
      path: "/tmp/wt/plan-shl-195",
      name: "plan-shl-195",
      branch: "plan-shl-195",
      worktree: { ...issue.worktree!, exists: false, can_safe_cleanup: false },
    });
    mocks.retryPlanIssue.mockResolvedValueOnce({
      issue: "SHL-195",
      state: "Ready",
      worktree_mode: "fresh",
      woke: [],
      unreadable: [],
    });

    const onMutated = vi.fn();
    render(
      <IssueInspector
        detail={makeDetail(issue)}
        issue={issue}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
        onMutated={onMutated}
      />,
    );

    fireEvent.click(screen.getByTestId("inspector-worktree-fresh-btn"));
    await waitFor(() =>
      expect(mocks.retryPlanIssue).toHaveBeenCalledWith(
        "573761b6c268",
        "SHL-195",
        expect.objectContaining({ worktree_mode: "fresh" }),
      ),
    );

    fireEvent.click(screen.getByTestId("inspector-worktree-cleanup-btn"));
    await waitFor(() =>
      expect(mocks.cleanupPlanIssueWorktree).toHaveBeenCalledWith(
        "573761b6c268",
        "SHL-195",
        expect.objectContaining({ op_id: expect.any(String) }),
      ),
    );
  });
});

describe("IssueInspector timing summary", () => {
  afterEach(() => {
    vi.useRealTimers();
    cleanup();
  });

  it("shows total elapsed, current attempt elapsed, and Created/Started timestamps for retried In Progress issues and ticks via useNow", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-30T12:00:00Z"));

    const issue: PlanIssue = {
      identifier: "SHL-238",
      title: "Show elapsed duration",
      url: "https://linear.app/shllai/issue/SHL-238",
      kind: "build",
      execution_mode: "code",
      canonical_state: "In Progress",
      bucket: "AI_RUNNING",
      created_at: "2026-12-30T08:00:00Z",
      started_at: "2026-12-30T09:50:00Z",
      dispatched_at: "2026-12-30T11:59:30Z",
      updated_at: "2026-12-30T11:59:30Z",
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

    expect(screen.getByTestId("inspector-timing-summary")).toBeInTheDocument();
    expect(screen.getByTestId("inspector-timing-elapsed")).toHaveTextContent("Elapsed2h 10m");
    expect(screen.getByTestId("inspector-timing-attempt")).toHaveTextContent("Current attempt30s");
    expect(screen.getByTestId("inspector-timing-created")).toHaveTextContent("Created 4h ago");
    expect(screen.getByTestId("inspector-timing-created")).toHaveAttribute("title", expect.stringMatching(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/));
    expect(screen.getByTestId("inspector-timing-started")).toHaveTextContent("Started 2h 10m ago");
    expect(screen.getByTestId("inspector-timing-started")).toHaveAttribute("title", expect.stringMatching(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/));
    expect(screen.queryByTestId("inspector-timing-completed-at")).not.toBeInTheDocument();

    act(() => {
      vi.advanceTimersByTime(35_000);
    });
    expect(screen.getByTestId("inspector-timing-attempt")).toHaveTextContent("Current attempt1m");
  });

  it("shows elapsed and In review since … for IN_REVIEW issues", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-30T12:00:00Z"));

    const issue: PlanIssue = {
      identifier: "SHL-239",
      title: "Review PR",
      url: "https://linear.app/shllai/issue/SHL-239",
      kind: "build",
      execution_mode: "code",
      canonical_state: "In Review",
      bucket: "IN_REVIEW",
      created_at: "2026-12-30T10:00:00Z",
      started_at: "2026-12-30T11:15:00Z",
      updated_at: "2026-12-30T11:48:00Z",
      tabs: [],
      pr: { number: 42, url: "https://github.com/shllai/grid/pull/42", state: "open" },
    };

    render(
      <IssueInspector
        detail={makeDetail(issue)}
        issue={issue}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
      />,
    );

    expect(screen.getByTestId("inspector-timing-elapsed")).toHaveTextContent("Elapsed45m");
    expect(screen.getByTestId("inspector-timing-in-review")).toHaveTextContent("In review since 12m ago");
    expect(screen.getByTestId("inspector-timing-in-review")).toHaveAttribute(
      "title",
      expect.stringMatching(/^In review since \d{4}-\d{2}-\d{2} \d{2}:\d{2}$/),
    );
  });

  it("shows took X for Done issues with started_at & completed_at, and done X ago without took for instant-Done", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-30T12:00:00Z"));

    const normalDone: PlanIssue = {
      identifier: "SHL-240",
      title: "Completed normally",
      url: "https://linear.app/shllai/issue/SHL-240",
      kind: "build",
      execution_mode: "code",
      canonical_state: "Done",
      bucket: "DONE",
      created_at: "2026-12-30T08:00:00Z",
      started_at: "2026-12-30T10:00:00Z",
      completed_at: "2026-12-30T10:23:00Z",
      updated_at: "2026-12-30T10:23:00Z",
      tabs: [],
      pr: null,
    };

    const { rerender } = render(
      <IssueInspector
        detail={makeDetail(normalDone)}
        issue={normalDone}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
      />,
    );

    expect(screen.getByTestId("inspector-timing-completed")).toHaveTextContent("took 23m");
    expect(screen.getByTestId("inspector-timing-created")).toHaveTextContent("Created 4h ago");
    expect(screen.getByTestId("inspector-timing-started")).toHaveTextContent("Started 2h ago");
    expect(screen.getByTestId("inspector-timing-completed-at")).toHaveTextContent("Completed 1h 37m ago");
    expect(screen.queryByTestId("inspector-timing-elapsed")).not.toBeInTheDocument();

    const instantDone: PlanIssue = {
      identifier: "SHL-241",
      title: "Instant done decision",
      url: "https://linear.app/shllai/issue/SHL-241",
      kind: "decision",
      execution_mode: "human",
      canonical_state: "Done",
      bucket: "DONE",
      created_at: "2026-12-30T08:00:00Z",
      completed_at: "2026-12-30T10:00:00Z",
      updated_at: "2026-12-30T10:00:00Z",
      tabs: [],
      pr: null,
    };

    rerender(
      <IssueInspector
        detail={makeDetail(instantDone)}
        issue={instantDone}
        onSelectIssue={vi.fn()}
        onOpenClearQueue={vi.fn()}
      />,
    );

    const badge = screen.getByTestId("inspector-timing-completed");
    expect(badge).toHaveTextContent("done 2h ago");
    expect(badge.textContent).not.toContain("took");
    expect(screen.queryByTestId("inspector-timing-started")).not.toBeInTheDocument();
    expect(screen.getByTestId("inspector-timing-completed-at")).toHaveTextContent("Completed 2h ago");
  });
});
