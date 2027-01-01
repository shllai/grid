import type { Page, Route } from "@playwright/test";
import type { PlanDetail, PlanIssue, PlanMilestone } from "../../src/api/client";
import { installGridV2RouteMock } from "./_grid-v2-mock";

export const CONTROLS_PLAN_SLUG = "960a9fcf1722";

export interface ControlsMockController {
  forceStaleOnNextStateWrite: boolean;
  forcePermissionDeniedOnNextStateWrite: boolean;
  detail: PlanDetail;
  requests: Array<{ method: string; path: string; body: unknown }>;
}

function buildInitialPlanDetail(): PlanDetail {
  const milestones: PlanMilestone[] = [
    { id: "ms-0", name: "M0 · Foundation", sort_order: 1 },
    { id: "ms-1", name: "M1 · DAG & Controls", sort_order: 2, target_date: "2027-01-15" },
  ];

  const issues: PlanIssue[] = [
    {
      identifier: "SHL-1",
      title: "First-class Plan Tabs",
      url: "https://linear.app/shllai/issue/SHL-1",
      description: "Done foundation tab work.",
      kind: "build",
      execution_mode: "fab",
      actor: "ai",
      repo: "grid",
      milestone_id: "ms-0",
      milestone_name: "M0 · Foundation",
      state_name: "Done",
      canonical_state: "Done",
      updated_at: "2027-01-01T01:10:00Z",
      bucket: "DONE",
      unlock_count: 0,
      blocks: ["SHL-2", "SHL-3"],
      blocked_by: [],
      unmet_blockers: [],
      canceled_blockers: [],
      result: { comment_id: "c1", body: "## Result\nMerged PR #44.", hash: "h1", updated_at: "2027-01-01T01:10:00Z" },
      tabs: [],
      pr: { number: 44, url: "https://github.com/shllai/grid/pull/44", state: "merged" },
    },
    {
      identifier: "SHL-2",
      title: "Milestones & related API",
      url: "https://linear.app/shllai/issue/SHL-2",
      description: "Expose milestones and related links.",
      kind: "build",
      execution_mode: "code",
      actor: "ai",
      repo: "grid",
      milestone_id: "ms-0",
      milestone_name: "M0 · Foundation",
      state_name: "Done",
      canonical_state: "Done",
      updated_at: "2027-01-01T01:15:00Z",
      bucket: "DONE",
      unlock_count: 0,
      blocks: ["SHL-3"],
      blocked_by: ["SHL-1"],
      related: ["SHL-5"],
      unmet_blockers: [],
      canceled_blockers: [],
      result: { comment_id: "c2", body: "## Result\nMerged PR #23.", hash: "h2", updated_at: "2027-01-01T01:15:00Z" },
      tabs: [],
      pr: { number: 23, url: "https://github.com/shllai/grid/pull/23", state: "merged" },
    },
    {
      identifier: "SHL-10",
      title: "Plan DAG & State Controls",
      url: "https://linear.app/shllai/issue/SHL-10",
      description: "Parent container for 3-layer DAG & controls.",
      kind: "build",
      execution_mode: "fab",
      actor: "ai",
      repo: "grid",
      milestone_id: "ms-1",
      milestone_name: "M1 · DAG & Controls",
      has_sub_issues: true,
      state_name: "In Progress",
      canonical_state: "In Progress",
      updated_at: "2027-01-01T01:20:00Z",
      bucket: "CONTAINER",
      unlock_count: 0,
      blocks: [],
      blocked_by: [],
      unmet_blockers: [],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: null,
    },
    {
      identifier: "SHL-3",
      title: "3-layer DAG & Controls",
      url: "https://linear.app/shllai/issue/SHL-3",
      description: "Active worker building 3-layer DAG.",
      kind: "build",
      execution_mode: "fab",
      actor: "ai",
      repo: "grid",
      milestone_id: "ms-1",
      milestone_name: "M1 · DAG & Controls",
      parent_key: "SHL-10",
      state_name: "In Progress",
      canonical_state: "In Progress",
      updated_at: "2027-01-01T01:26:00Z",
      bucket: "AI_RUNNING",
      unlock_count: 1,
      reason: "Active worker executing in workspace",
      blocks: ["SHL-4"],
      blocked_by: ["SHL-1", "SHL-2"],
      related: ["SHL-5"],
      unmet_blockers: [],
      canceled_blockers: [],
      result: { comment_id: "c3", body: "## Result\nDraft layout wired.", hash: "h3", updated_at: "2027-01-01T01:25:00Z" },
      tabs: [
        {
          server: "host_y8m4k2qx7n3p",
          session: "main",
          window_id: "tab_7kf3m9x2qp4d",
          workspace: "host_y8m4k2qx7n3p",
          tab_id: "tab_7kf3m9x2qp4d",
          name: "shl-3-worker",
          agent_state: "active",
        },
      ],
      pr: { number: 99, url: "https://github.com/shllai/grid/pull/99", state: "open" },
    },
    {
      identifier: "SHL-4",
      title: "Later wave polish",
      url: "https://linear.app/shllai/issue/SHL-4",
      description: "Follow-up wave queued in Todo.",
      kind: "build",
      execution_mode: "code",
      actor: "ai",
      repo: "grid",
      milestone_id: "ms-1",
      milestone_name: "M1 · DAG & Controls",
      parent_key: "SHL-10",
      state_name: "Todo",
      canonical_state: "Ready",
      updated_at: "2027-01-01T01:26:00Z",
      bucket: "BLOCKED",
      unlock_count: 0,
      blocks: [],
      blocked_by: ["SHL-3"],
      unmet_blockers: ["SHL-3"],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: null,
    },
    {
      identifier: "SHL-5",
      title: "Deferred backlog item",
      url: "https://linear.app/shllai/issue/SHL-5",
      description: "Backlog task with symmetric related context.",
      kind: "research",
      execution_mode: "agent",
      actor: "ai",
      repo: "grid",
      milestone_id: "ms-1",
      milestone_name: "M1 · DAG & Controls",
      state_name: "Backlog",
      canonical_state: "Backlog",
      updated_at: "2027-01-01T01:26:00Z",
      bucket: "BACKLOG",
      unlock_count: 0,
      blocks: [],
      blocked_by: [],
      related: ["SHL-2", "SHL-3"],
      unmet_blockers: [],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: null,
    },
  ];

  return {
    project: {
      slug_id: CONTROLS_PLAN_SLUG,
      org_slug: "shllai",
      org_name: "Shll AI",
      name: "Grid Pages",
      state: "started",
      paused: false,
      url: `https://linear.app/shllai/project/${CONTROLS_PLAN_SLUG}`,
      content: "## Goal\nShip Grid Pages.\n\n## Policy\n- **authority:** `build`\n- **merge_mode:** `merge-auto`\n",
      policy: {
        authority: "build",
        merge_mode: "merge-auto",
        review_cap: 3,
        default_repo: "grid",
      },
    },
    milestones,
    team_states: [
      { id: "st-backlog", name: "Backlog", type: "backlog" },
      { id: "st-todo", name: "Todo", type: "unstarted" },
      { id: "st-prog", name: "In Progress", type: "started" },
      { id: "st-done", name: "Done", type: "completed" },
      { id: "st-cancel", name: "Canceled", type: "canceled" },
    ],
    workspaces: ["host_y8m4k2qx7n3p"],
    issues,
    human_queue: [],
    clear_queue: [],
    hitl_quiescent: false,
    plan_complete: false,
  };
}

export async function installPlanDagControlsMock(page: Page): Promise<ControlsMockController> {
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
  const ctrl: ControlsMockController = {
    forceStaleOnNextStateWrite: false,
    forcePermissionDeniedOnNextStateWrite: false,
    detail: buildInitialPlanDetail(),
    requests: [],
  };

  let nextReplacementSeq = 250;

  const fulfillJson = (route: Route, status: number, payload: unknown) =>
    route.fulfill({
      status,
      contentType: "application/json",
      body: JSON.stringify(payload),
    });

  // Register after installGridV2RouteMock so Playwright gives this handler priority for /api/plans/*.
  await page.route(`**/api/plans/${CONTROLS_PLAN_SLUG}**`, async (route) => {
    const req = route.request();
    const method = req.method().toUpperCase();
    const url = new URL(req.url());
    const pathname = url.pathname;
    const rawBody = req.postData();
    const body = rawBody ? (JSON.parse(rawBody) as Record<string, unknown>) : {};
    ctrl.requests.push({ method, path: pathname, body });

    if (
      (method === "GET" && pathname === `/api/plans/${CONTROLS_PLAN_SLUG}`) ||
      (method === "POST" && pathname === `/api/plans/${CONTROLS_PLAN_SLUG}/refresh`)
    ) {
      await fulfillJson(route, 200, ctrl.detail);
      return;
    }

    if (method === "POST" && pathname === `/api/plans/${CONTROLS_PLAN_SLUG}/pause`) {
      const paused = Boolean(body.paused);
      ctrl.detail.project.paused = paused;
      ctrl.detail.project.state = paused ? "paused" : "started";
      await fulfillJson(route, 200, {
        project_slug: CONTROLS_PLAN_SLUG,
        paused,
        project_state: ctrl.detail.project.state,
        live_workers: 1,
        woke: paused ? [] : [{ workspace: "host_y8m4k2qx7n3p", loop: true }],
      });
      return;
    }

    const stateMatch = pathname.match(
      new RegExp(`^/api/plans/${CONTROLS_PLAN_SLUG}/issues/([^/]+)/state$`),
    );
    if (method === "POST" && stateMatch) {
      const key = decodeURIComponent(stateMatch[1]);
      if (ctrl.forceStaleOnNextStateWrite) {
        ctrl.forceStaleOnNextStateWrite = false;
        await fulfillJson(route, 409, {
          code: "stale_issue",
          error: `${key} was modified in Linear`,
          issue: key,
          current_state: "In Progress",
          current_canonical_state: "In Progress",
          current_updated_at: "2027-01-01T01:35:00Z",
        });
        return;
      }
      if (ctrl.forcePermissionDeniedOnNextStateWrite) {
        ctrl.forcePermissionDeniedOnNextStateWrite = false;
        await fulfillJson(route, 403, {
          code: "linear_permission_denied",
          error: "Permission denied for team SHL",
        });
        return;
      }
      const iss = ctrl.detail.issues.find((i) => i.identifier === key);
      if (!iss) {
        await fulfillJson(route, 404, { error: `Unknown issue ${key}` });
        return;
      }
      const nextState = String(body.state || "");
      const wasRunning = iss.canonical_state === "In Progress" && iss.tabs.length > 0;
      if (nextState === "Todo" || nextState === "Ready") {
        iss.canonical_state = "Ready";
        iss.state_name = "Todo";
        iss.bucket = (iss.unmet_blockers?.length ?? 0) > 0 ? "BLOCKED" : "AI_READY";
      } else if (nextState === "Backlog") {
        iss.canonical_state = "Backlog";
        iss.state_name = "Backlog";
        iss.bucket = "BACKLOG";
      } else if (nextState === "Canceled") {
        iss.canonical_state = "Canceled";
        iss.state_name = "Canceled";
        iss.bucket = "CANCELED";
      }
      iss.updated_at = "2027-01-01T01:40:00Z";
      await fulfillJson(route, 200, {
        issue: key,
        state: iss.canonical_state,
        state_name: iss.state_name,
        updated_at: iss.updated_at,
        worker_still_running: wasRunning && iss.canonical_state === "Backlog",
        live_tabs: iss.tabs.length,
        woke: [],
        unreadable: [],
      });
      return;
    }

    if (method === "POST" && pathname === `/api/plans/${CONTROLS_PLAN_SLUG}/retarget/preview`) {
      const keepLater = body.keep_later_waves_backlog !== false;
      const shl3 = ctrl.detail.issues.find((i) => i.identifier === "SHL-3");
      const shl4 = ctrl.detail.issues.find((i) => i.identifier === "SHL-4");
      const affected = shl3
        ? [
            {
              identifier: shl3.identifier,
              title: shl3.title,
              canonical_state: shl3.canonical_state,
              state_name: shl3.state_name || shl3.canonical_state,
              execution_mode: shl3.execution_mode || "fab",
              repo: shl3.repo || "grid",
              milestone_id: shl3.milestone_id,
              milestone_name: shl3.milestone_name,
              updated_at: shl3.updated_at || "2027-01-01T01:26:00Z",
              live_tabs: [{ tab_id: "tab_7kf3m9x2qp4d", name: "shl-3-worker", agent_state: "active" }],
              branch: "feat/shl-3",
              worktree: {
                path: "/tmp/wt-shl-3",
                exists: true,
                branch: "feat/shl-3",
                dirty: true,
                modified_count: 1,
                untracked_count: 1,
                unpushed_commits: 2,
                has_upstream: false,
              },
              pr: { number: 99, url: "https://github.com/shllai/grid/pull/99", state: "open" },
              direct_dependents: ["SHL-4"],
              recommended_strategy: "replace_issue",
            },
          ]
        : [];
      const downstream = shl4
        ? [
            {
              identifier: shl4.identifier,
              title: shl4.title,
              canonical_state: shl4.canonical_state,
              milestone_name: shl4.milestone_name,
              blocked_by_targets: ["SHL-3"],
              would_move_to_backlog: keepLater && shl4.canonical_state === "Ready",
            },
          ]
        : [];
      await fulfillJson(route, 200, {
        project_slug: CONTROLS_PLAN_SLUG,
        project_name: ctrl.detail.project.name,
        paused: Boolean(ctrl.detail.project.paused),
        affected_issues: affected,
        downstream_blockers: downstream,
        summary: {
          live_worker_count: affected.length,
          open_pr_count: affected.length,
          dirty_worktree_count: affected.length,
          unpushed_worktree_count: affected.length,
          downstream_count: downstream.length,
          later_wave_backlog_count: downstream.filter((d) => d.would_move_to_backlog).length,
          already_paused: Boolean(ctrl.detail.project.paused),
        },
      });
      return;
    }

    if (method === "POST" && pathname === `/api/plans/${CONTROLS_PLAN_SLUG}/retarget`) {
      const pauseDispatch = body.pause_dispatch !== false;
      const keepLater = body.keep_later_waves_backlog !== false;
      const targets = (body.targets as Array<Record<string, unknown>>) || [];
      if (pauseDispatch) {
        ctrl.detail.project.paused = true;
        ctrl.detail.project.state = "paused";
      }
      const outcomes: Array<Record<string, unknown>> = [];
      const deferred: string[] = [];

      for (const t of targets) {
        const key = String(t.issue_key);
        const strategy = String(t.strategy);
        const iss = ctrl.detail.issues.find((i) => i.identifier === key);
        if (!iss) continue;
        if (strategy === "keep_issue") {
          const dest = String(t.target_state || "Backlog");
          iss.canonical_state = dest === "Todo" ? "Ready" : "Backlog";
          iss.state_name = dest;
          iss.bucket = dest === "Todo" ? "AI_READY" : "BACKLOG";
          outcomes.push({ issue_key: key, strategy, state: iss.canonical_state });
        } else {
          const replKey = `SHL-${nextReplacementSeq++}`;
          const replTitle = String(t.replacement_title || iss.title);
          const replMode = String(t.replacement_mode || iss.execution_mode || "code");
          const replIssue: PlanIssue = {
            identifier: replKey,
            title: replTitle,
            url: `https://linear.app/shllai/issue/${replKey}`,
            description: iss.description,
            kind: "build",
            execution_mode: replMode as PlanIssue["execution_mode"],
            actor: "ai",
            repo: String(t.replacement_repo || iss.repo || "grid"),
            milestone_id: iss.milestone_id,
            milestone_name: iss.milestone_name,
            parent_key: iss.parent_key,
            state_name: "Backlog",
            canonical_state: "Backlog",
            bucket: "BACKLOG",
            blocks: [...(iss.blocks ?? [])],
            blocked_by: [...(iss.blocked_by ?? [])],
            related: [iss.identifier],
            tabs: [],
            pr: null,
          };
          ctrl.detail.issues.push(replIssue);
          for (const depKey of iss.blocks ?? []) {
            const dep = ctrl.detail.issues.find((i) => i.identifier === depKey);
            if (dep) {
              dep.blocked_by = (dep.blocked_by ?? []).map((b) => (b === key ? replKey : b));
              dep.unmet_blockers = (dep.unmet_blockers ?? []).map((b) => (b === key ? replKey : b));
            }
          }
          iss.blocks = [];
          iss.canonical_state = "Canceled";
          iss.state_name = "Canceled";
          iss.bucket = "CANCELED";
          iss.superseded_by = replKey;
          iss.related = [...(iss.related ?? []), replKey];
          outcomes.push({
            issue_key: key,
            strategy,
            state: "Canceled",
            replacement_key: replKey,
            replacement_state: "Backlog",
            rewired_outgoing: replIssue.blocks,
          });
        }
      }

      if (keepLater) {
        const shl4 = ctrl.detail.issues.find((i) => i.identifier === "SHL-4");
        if (shl4 && shl4.canonical_state === "Ready") {
          shl4.canonical_state = "Backlog";
          shl4.state_name = "Backlog";
          shl4.bucket = "BACKLOG";
          deferred.push("SHL-4");
        }
      }

      await fulfillJson(route, 200, {
        project_slug: CONTROLS_PLAN_SLUG,
        paused: Boolean(ctrl.detail.project.paused),
        project_state: ctrl.detail.project.state,
        outcomes,
        deferred_to_backlog: deferred,
        live_workers: 1,
      });
      return;
    }

    await fulfillJson(route, 200, { ok: true });
  });

  return ctrl;
}
