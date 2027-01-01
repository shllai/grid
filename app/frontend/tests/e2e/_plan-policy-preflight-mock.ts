import type { Page } from "@playwright/test";
import type {
  PlanDetail,
  PlanIssue,
  PlanPolicyPatch,
  PlanPolicyPreview,
  RetryWorktreeMode,
} from "../../src/api/client";
import { installGridV2RouteMock } from "./_grid-v2-mock";

export const POLICY_PLAN_SLUG = "960a9fcf1722";

export interface PolicyPreflightMockController {
  detail: PlanDetail;
  preflightFixedKeys: Set<string>;
  requests: Array<{ method: string; path: string; body: unknown }>;
}

function buildInitialDetail(): PlanDetail {
  const issues: PlanIssue[] = [
    {
      identifier: "SHL-185",
      title: "Green PR eligible for deliver",
      url: "https://linear.app/shllai/issue/SHL-185",
      description: "Ready to merge once deliver is enabled.",
      kind: "build",
      execution_mode: "code",
      actor: "ai",
      repo: "grid",
      state_name: "In Review",
      canonical_state: "In Review",
      updated_at: "2027-01-01T01:00:00Z",
      bucket: "IN_REVIEW",
      unlock_count: 1,
      dispatched_base: "main",
      blocks: [],
      blocked_by: [],
      unmet_blockers: [],
      canceled_blockers: [],
      result: {
        comment_id: "c185",
        body: "## Result\nImplemented feature and green CI.",
        hash: "h185",
        updated_at: "2027-01-01T01:00:00Z",
      },
      tabs: [],
      pr: {
        number: 23,
        url: "https://github.com/shllai/grid/pull/23",
        state: "open",
        is_draft: false,
        checks: "pass",
        review: "approved",
        base_ref_name: "main",
      },
    },
    {
      identifier: "SHL-186",
      title: "Open PR on older release base",
      url: "https://linear.app/shllai/issue/SHL-186",
      description: "Opened against release/v0.1.",
      kind: "build",
      execution_mode: "code",
      actor: "ai",
      repo: "grid",
      state_name: "In Review",
      canonical_state: "In Review",
      updated_at: "2027-01-01T01:05:00Z",
      bucket: "HITL_ACTIONABLE",
      unlock_count: 0,
      dispatched_base: "release/v0.1",
      reason: "open PR targets an old base_branch",
      blocks: [],
      blocked_by: [],
      unmet_blockers: [],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: {
        number: 24,
        url: "https://github.com/shllai/grid/pull/24",
        state: "open",
        is_draft: false,
        checks: "pass",
        base_ref_name: "release/v0.1",
        base_mismatch: true,
        expected_base_branch: "main",
      },
      base_branch_mismatch: {
        pr_number: 24,
        pr_url: "https://github.com/shllai/grid/pull/24",
        pr_base: "release/v0.1",
        dispatched_base: "release/v0.1",
        policy_base: "main",
        message: "PR #24 targets release/v0.1, while plan base_branch is main.",
        options: [
          "Retarget PR base branch on GitHub to main",
          "Merge PR manually into release/v0.1",
          "Retry with a fresh worktree against main",
        ],
      },
    },
    {
      identifier: "SHL-187",
      title: "Dirty retained worktree + SHL-134 preflight mismatch",
      url: "https://linear.app/shllai/issue/SHL-187",
      description: "Initial wt init exited 7 on non-Fab .envrc.",
      kind: "build",
      execution_mode: "code",
      actor: "ai",
      repo: "plain-app",
      state_name: "Ready",
      canonical_state: "Ready",
      updated_at: "2027-01-01T01:10:00Z",
      bucket: "HITL_ACTIONABLE",
      unlock_count: 1,
      dispatched_base: "main",
      reason: "escalated by Plan Machine",
      blocks: [],
      blocked_by: [],
      unmet_blockers: [],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: null,
      worktree: {
        path: "/tmp/plain-app.worktrees/plan-shl-187",
        name: "plan-shl-187",
        branch: "plan-shl-187",
        exists: true,
        retained: true,
        live_worker: false,
        dirty: true,
        modified_count: 1,
        untracked_count: 1,
        unpushed_commits: 1,
        has_upstream: true,
        sample_dirty_files: ["M src/app.ts", "?? notes.tmp"],
        can_safe_cleanup: false,
        cleanup_blocked_reason: "Protected: 1 modified file, 1 untracked file, 1 unpushed commit",
      },
      preflight: {
        status: "error",
        code: "worktree_init_fab_mismatch",
        message: "Repo /src/plain-app .envrc sets WORKTREE_INIT_SCRIPT=\"fab sync\", but repo has no fab/ directory.",
        remediation: "Remove WORKTREE_INIT_SCRIPT from .envrc or initialize fab/.",
        repo_name: "plain-app",
        repo_path: "/src/plain-app",
        repo_resolved: true,
        base_branch: "main",
        base_source: "policy",
        execution_mode: "code",
        execution_mode_source: "issue",
        has_fab: false,
        worktree_init_script: "fab sync",
        worktree_init_source: "repo_envrc",
        checks: [
          {
            code: "worktree_init_fab_mismatch",
            severity: "error",
            message: "Repo /src/plain-app .envrc sets WORKTREE_INIT_SCRIPT=\"fab sync\", but repo has no fab/ directory.",
            remediation: "Remove WORKTREE_INIT_SCRIPT from .envrc or initialize fab/.",
          },
        ],
      },
      launch_error: {
        code: "worktree_init_failed",
        phase: "worktree_init",
        message: "wt init failed (exit 7): fab: command not found",
        occurred_at: "2027-01-01T00:55:00Z",
        attempt_seq: 1,
      },
      retry_error: {
        code: "worktree_protected",
        phase: "retry",
        message: "Protected: 1 modified file, 1 untracked file, 1 unpushed commit",
        occurred_at: "2027-01-01T01:02:00Z",
        attempt_seq: 1,
        retry_mode: "fresh",
      },
    },
    {
      identifier: "SHL-188",
      title: "Clean retained worktree ready for Safe cleanup",
      url: "https://linear.app/shllai/issue/SHL-188",
      description: "Completed worker left a clean retained worktree.",
      kind: "build",
      execution_mode: "code",
      actor: "ai",
      repo: "grid",
      state_name: "In Review",
      canonical_state: "In Review",
      updated_at: "2027-01-01T01:12:00Z",
      bucket: "IN_REVIEW",
      unlock_count: 0,
      dispatched_base: "main",
      blocks: [],
      blocked_by: [],
      unmet_blockers: [],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: null,
      worktree: {
        path: "/tmp/grid.worktrees/plan-shl-188",
        name: "plan-shl-188",
        branch: "plan-shl-188",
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
      preflight: {
        status: "ok",
        repo_name: "grid",
        repo_path: "/src/grid",
        repo_resolved: true,
        base_branch: "main",
        base_source: "policy",
        execution_mode: "code",
        execution_mode_source: "issue",
        has_fab: true,
        worktree_init_script: "fab sync",
        worktree_init_source: "repo_envrc",
        checks: [],
      },
    },
    {
      identifier: "SHL-189",
      title: "Backlog wave item",
      url: "https://linear.app/shllai/issue/SHL-189",
      description: "Deferred in Backlog.",
      kind: "build",
      execution_mode: "code",
      actor: "ai",
      repo: "grid",
      state_name: "Backlog",
      canonical_state: "Backlog",
      updated_at: "2027-01-01T01:15:00Z",
      bucket: "BACKLOG",
      unlock_count: 0,
      blocks: [],
      blocked_by: [],
      unmet_blockers: [],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: null,
    },
  ];

  return {
    project: {
      slug_id: POLICY_PLAN_SLUG,
      org_slug: "shllai",
      org_name: "Shll AI",
      name: "Grid Pages",
      state: "started",
      paused: false,
      url: `https://linear.app/shllai/project/${POLICY_PLAN_SLUG}`,
      content: "## Goal\nShip policy & preflight.\n\n## Policy\n- **authority:** `build`\n- **merge_mode:** `merge-auto`\n- **base_branch:** `main`\n",
      policy: {
        authority: "build",
        merge_mode: "merge-auto",
        base_branch: "main",
        review_cap: 3,
        default_repo: "grid",
      },
    },
    workspaces: ["host_y8m4k2qx7n3p"],
    issues,
    human_queue: ["SHL-186", "SHL-187"],
    clear_queue: [],
    quiet_summary: {
      state: "quiet",
      why: "1 green PR ready to merge under authority: build.",
      next_action: "Promote authority to deliver (or merge PRs manually).",
      next_action_kind: "promote_authority",
      eligible_deliver_prs: 1,
      old_base_prs: 1,
    },
    hitl_quiescent: false,
    plan_complete: false,
  };
}

function buildPolicyPreview(detail: PlanDetail, patch: PlanPolicyPatch): PlanPolicyPreview {
  const cur = detail.project.policy ?? { authority: "build", merge_mode: "merge-auto", base_branch: "main", review_cap: 3 };
  const proposed = {
    ...cur,
    ...(patch.authority !== undefined ? { authority: patch.authority } : {}),
    ...(patch.base_branch !== undefined ? { base_branch: patch.base_branch } : {}),
  };

  const eligibleImmediateMerges: PlanPolicyPreview["authority_preview"]["eligible_immediate_merges"] = [];
  const ineligibleOpenPRs: PlanPolicyPreview["authority_preview"]["ineligible_open_prs"] = [];
  const oldBaseOpenPRs: PlanPolicyPreview["base_branch_preview"]["old_base_open_prs"] = [];
  let backlogCount = 0;

  for (const iss of detail.issues) {
    if (iss.canonical_state === "Backlog") {
      backlogCount++;
      continue;
    }
    if (!iss.pr || iss.pr.state !== "open") continue;
    const prBase = iss.pr.base_ref_name ?? "";
    const targetBase = proposed.base_branch ?? "";
    if (targetBase && prBase && prBase !== targetBase) {
      oldBaseOpenPRs.push({
        issue_key: iss.identifier,
        title: iss.title,
        pr_number: iss.pr.number,
        pr_url: iss.pr.url,
        pr_base: prBase,
        dispatched_base: iss.dispatched_base,
        proposed_base: targetBase,
      });
      ineligibleOpenPRs.push({
        issue_key: iss.identifier,
        title: iss.title,
        pr_number: iss.pr.number,
        pr_url: iss.pr.url,
        base_ref_name: prBase,
        is_draft: Boolean(iss.pr.is_draft),
        checks: iss.pr.checks,
        reason: `PR targets ${prBase}, expected base_branch ${targetBase}`,
      });
      continue;
    }
    if (proposed.authority === "deliver" && iss.pr.checks === "pass") {
      eligibleImmediateMerges.push({
        issue_key: iss.identifier,
        title: iss.title,
        pr_number: iss.pr.number,
        pr_url: iss.pr.url,
        base_ref_name: prBase,
        is_draft: Boolean(iss.pr.is_draft),
        would_ready_draft: Boolean(iss.pr.is_draft),
        checks: iss.pr.checks,
        merge_mode: proposed.merge_mode,
      });
    }
  }

  return {
    project_slug: detail.project.slug_id,
    current_policy: cur,
    proposed_policy: proposed,
    authority_preview: {
      enabling_deliver: proposed.authority === "deliver" && cur.authority !== "deliver",
      eligible_immediate_merges: eligibleImmediateMerges,
      ineligible_open_prs: ineligibleOpenPRs,
      backlog_unchanged_count: backlogCount,
      release_authorization_note:
        "Enabling deliver authorizes auto-merging eligible green PRs under the plan's merge_mode and base_branch. Release/deploy authorization stays separate.",
    },
    base_branch_preview: {
      changing: patch.base_branch !== undefined && (proposed.base_branch ?? "") !== (cur.base_branch ?? ""),
      previous_base: cur.base_branch ?? "",
      proposed_base: proposed.base_branch ?? "",
      forward_only_note:
        "Edits apply to future dispatches only. In-flight workers keep their snapshotted base; open PRs on the old base are flagged for explicit decision and never silently retargeted or merged.",
      in_flight_workers_unchanged: [],
      old_base_open_prs: oldBaseOpenPRs,
    },
  };
}

export async function installPlanPolicyPreflightMock(
  page: Page,
): Promise<PolicyPreflightMockController> {
  const server = await installGridV2RouteMock(page);
  await page.route("**/api/grid/**", async (route) => {
    const req = route.request();
    const method = req.method().toUpperCase();
    const url = new URL(req.url());
    const hostId = server.resolveHostIdForUrl(req.url());
    const headers = new Headers();
    for (const [k, v] of Object.entries(req.headers())) {
      headers.set(k, v);
    }
    const rawPost = req.postData();
    const body = rawPost ? JSON.parse(rawPost) : undefined;
    const res = server.handleRequest(hostId, method, `${url.pathname}${url.search}`, headers, body);
    await route.fulfill({
      status: res.status,
      contentType: "application/json",
      body: JSON.stringify(res.body),
    });
  });

  const ctrl: PolicyPreflightMockController = {
    detail: buildInitialDetail(),
    preflightFixedKeys: new Set(),
    requests: [],
  };

  await page.route("**/api/plans**", async (route) => {
    const req = route.request();
    const method = req.method().toUpperCase();
    const url = new URL(req.url());
    const path = url.pathname;
    const rawBody = req.postData();
    const body = rawBody ? (JSON.parse(rawBody) as Record<string, unknown>) : undefined;
    ctrl.requests.push({ method, path, body });

    if (path === "/api/plans") {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          configured: true,
          plans: [
            {
              slug_id: POLICY_PLAN_SLUG,
              org_slug: "shllai",
              org_name: "Shll AI",
              workspaces: ctrl.detail.workspaces,
              name: ctrl.detail.project.name,
              url: ctrl.detail.project.url,
              counts: { needs_you: 2, ai_ready: 1, running: 0, in_review: 2, waiting_capacity: 0, blocked: 0, backlog: 1, done: 0 },
              hitl_quiescent: false,
              plan_complete: false,
            },
          ],
        }),
      });
      return;
    }

    if (path === `/api/plans/${POLICY_PLAN_SLUG}` && method === "GET") {
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(ctrl.detail),
      });
      return;
    }

    if (path === `/api/plans/${POLICY_PLAN_SLUG}/policy/preview` && method === "POST") {
      const preview = buildPolicyPreview(ctrl.detail, (body ?? {}) as PlanPolicyPatch);
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(preview),
      });
      return;
    }

    if (path === `/api/plans/${POLICY_PLAN_SLUG}/policy` && method === "POST") {
      const patch = (body ?? {}) as PlanPolicyPatch;
      const prevPolicy = ctrl.detail.project.policy!;
      const nextPolicy = {
        ...prevPolicy,
        ...(patch.authority !== undefined ? { authority: patch.authority } : {}),
        ...(patch.base_branch !== undefined ? { base_branch: patch.base_branch } : {}),
      };
      ctrl.detail.project.policy = nextPolicy;
      if (patch.base_branch !== undefined) {
        const nextBase = patch.base_branch;
        for (const iss of ctrl.detail.issues) {
          if (iss.pr && iss.pr.base_ref_name && nextBase && iss.pr.base_ref_name !== nextBase) {
            iss.pr.base_mismatch = true;
            iss.pr.expected_base_branch = nextBase;
            iss.bucket = "HITL_ACTIONABLE";
            iss.base_branch_mismatch = {
              pr_number: iss.pr.number,
              pr_url: iss.pr.url,
              pr_base: iss.pr.base_ref_name,
              dispatched_base: iss.dispatched_base,
              policy_base: nextBase,
              message: `PR #${iss.pr.number} targets ${iss.pr.base_ref_name}, while plan base_branch is ${nextBase}.`,
            };
          }
        }
        ctrl.detail.quiet_summary = {
          state: "quiet",
          why: `2 open PRs targeting an older base than ${nextBase || "default"}.`,
          next_action: `Review SHL-185 to retarget, merge manually, or retry on ${nextBase || "default"}.`,
          next_action_kind: "review_old_base_prs",
          target_issue_key: "SHL-185",
          old_base_prs: 2,
        };
      } else if (patch.authority === "deliver") {
        ctrl.detail.quiet_summary = {
          state: "quiet",
          why: "1 open PR targeting an older base than main.",
          next_action: "Review SHL-186 to retarget, merge manually, or retry on main.",
          next_action_kind: "review_old_base_prs",
          target_issue_key: "SHL-186",
          old_base_prs: 1,
        };
      }
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          project_slug: POLICY_PLAN_SLUG,
          policy: nextPolicy,
          woke: [],
          unreadable: [],
        }),
      });
      return;
    }

    const cleanupMatch = path.match(
      new RegExp(`^/api/plans/${POLICY_PLAN_SLUG}/issues/([^/]+)/worktree/cleanup$`),
    );
    if (cleanupMatch && method === "POST") {
      const key = cleanupMatch[1];
      const iss = ctrl.detail.issues.find((i) => i.identifier === key);
      if (!iss || !iss.worktree?.exists) {
        await route.fulfill({ status: 404, contentType: "application/json", body: JSON.stringify({ error: "not found" }) });
        return;
      }
      if (!iss.worktree.can_safe_cleanup) {
        await route.fulfill({
          status: 409,
          contentType: "application/json",
          body: JSON.stringify({
            code: "worktree_protected",
            error: iss.worktree.cleanup_blocked_reason || "worktree protected",
            worktree: iss.worktree,
          }),
        });
        return;
      }
      const prevPath = iss.worktree.path;
      const prevName = iss.worktree.name;
      const prevBranch = iss.worktree.branch;
      iss.worktree = {
        ...iss.worktree,
        exists: false,
        retained: false,
        can_safe_cleanup: false,
      };
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          issue: key,
          removed: true,
          path: prevPath,
          name: prevName,
          branch: prevBranch,
          worktree: iss.worktree,
        }),
      });
      return;
    }

    const preflightMatch = path.match(
      new RegExp(`^/api/plans/${POLICY_PLAN_SLUG}/issues/([^/]+)/preflight$`),
    );
    if (preflightMatch && method === "POST") {
      const key = preflightMatch[1];
      const iss = ctrl.detail.issues.find((i) => i.identifier === key);
      if (iss && ctrl.preflightFixedKeys.has(key)) {
        iss.preflight = {
          status: "ok",
          repo_name: "plain-app",
          repo_path: "/src/plain-app",
          repo_resolved: true,
          base_branch: ctrl.detail.project.policy?.base_branch ?? "main",
          base_source: "policy",
          execution_mode: "code",
          execution_mode_source: "issue",
          has_fab: false,
          worktree_init_source: "none",
          checks: [],
        };
      }
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          issue: key,
          preflight: iss?.preflight ?? { status: "ok", repo_resolved: true, has_fab: true, worktree_init_source: "none" },
        }),
      });
      return;
    }

    const retryMatch = path.match(
      new RegExp(`^/api/plans/${POLICY_PLAN_SLUG}/issues/([^/]+)/retry$`),
    );
    if (retryMatch && method === "POST") {
      const key = retryMatch[1];
      const iss = ctrl.detail.issues.find((i) => i.identifier === key);
      const wtMode = ((body?.worktree_mode as RetryWorktreeMode | undefined) ?? "resume");
      if (iss && wtMode === "fresh" && iss.worktree?.exists && !iss.worktree.can_safe_cleanup) {
        await route.fulfill({
          status: 409,
          contentType: "application/json",
          body: JSON.stringify({
            code: "worktree_protected",
            error: iss.worktree.cleanup_blocked_reason || "worktree protected",
            launch_error: iss.launch_error,
            retry_error: iss.retry_error,
          }),
        });
        return;
      }
      if (iss) {
        iss.canonical_state = "Ready";
        iss.state_name = "Ready";
        iss.bucket = "AI_READY";
      }
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          issue: key,
          state: "Ready",
          worktree_mode: wtMode,
          woke: [],
          unreadable: [],
        }),
      });
      return;
    }

    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ woke: [], unreadable: [] }),
    });
  });

  return ctrl;
}
