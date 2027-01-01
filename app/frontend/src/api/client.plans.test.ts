import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { server as mswServer } from "../../tests/msw/server";
import {
  answerPlanIssue,
  ApiError,
  applyPlanRetarget,
  bindPlan,
  chartPlanIssue,
  cleanupPlanIssueWorktree,
  cloneAndRetryPlanIssue,
  completeLinearOAuth,
  fetchDiscoverPlans,
  getGridOpStatus,
  getLinearAuthStatus,
  getPlan,
  isAmbiguousPlanOpError,
  linkPlan,
  listPlans,
  movePlanIssue,
  newPlanOpId,
  pausePlan,
  preflightPlanIssue,
  previewPlanPolicy,
  previewPlanRetarget,
  refreshPlan,
  rejectPlanIssue,
  removeLinearAccount,
  retryPlanIssue,
  saveLinearAPIKey,
  startLinearOAuth,
  unlinkPlan,
  updatePlanExecutionHost,
  updatePlanPolicy,
} from "./client";

beforeAll(() => mswServer.listen({ onUnhandledFrame: "error" }));
afterEach(() => mswServer.resetHandlers());
afterAll(() => mswServer.close());

describe("plan calls", () => {
  it("reads the list (with optional includeUnbound) and one plan afresh on every call", async () => {
    const requestedUrls: string[] = [];
    mswServer.use(
      http.get("/api/plans", ({ request }) => {
        const url = new URL(request.url);
        requestedUrls.push(`${url.pathname}${url.search}`);
        return HttpResponse.json({ configured: true, plans: [] });
      }),
      http.get("/api/plans/:id", ({ params }) =>
        HttpResponse.json({ project: { slug_id: params.id }, clear_queue: [] }),
      ),
    );
    await Promise.all([listPlans(), listPlans({ includeUnbound: true })]);
    expect(requestedUrls).toEqual(["/api/plans", "/api/plans?include_unbound=1"]);
    expect((await getPlan("abc123")).project.slug_id).toBe("abc123");
  });

  it("posts bindPlan to POST /api/plans/:id/bind", async () => {
    let posted: unknown = null;
    mswServer.use(
      http.post("/api/plans/:id/bind", async ({ request, params }) => {
        posted = { id: params.id, body: await request.json() };
        return HttpResponse.json({
          workspace: "hexokit",
          slug_id: params.id,
          name: "Host-Level Unified Operator",
          previous: "",
        });
      }),
    );
    const res = await bindPlan("7ecdbd410aff", "hexokit");
    expect(res.workspace).toBe("hexokit");
    expect(res.slug_id).toBe("7ecdbd410aff");
    expect(posted).toEqual({ id: "7ecdbd410aff", body: { server: "hexokit" } });
  });

  it("posts each write to its route", async () => {
    const seen: [string, unknown][] = [];
    mswServer.use(
      http.post("/api/plans/:id/issues/:key/:verb", async ({ request, params }) => {
        seen.push([`${params.id}/${params.key}/${params.verb}`, await request.json()]);
        return HttpResponse.json({ woke: [], unreadable: [] });
      }),
    );
    await answerPlanIssue("abc", "SHL-1", { result: "r", gist: "g" });
    await rejectPlanIssue("abc", "SHL-2", "Over budget");
    await movePlanIssue("abc", "SHL-1", "Ready");
    await movePlanIssue("abc", "SHL-1", "Backlog");
    await movePlanIssue("abc", "SHL-1", "Needs Input");
    await chartPlanIssue("abc", "SHL-1", { server: "p2p" });
    expect(seen).toEqual([
      ["abc/SHL-1/answer", { result: "r", gist: "g" }],
      ["abc/SHL-2/reject", { reason: "Over budget" }],
      ["abc/SHL-1/state", { state: "Ready" }],
      ["abc/SHL-1/state", { state: "Backlog" }],
      ["abc/SHL-1/state", { state: "Needs Input" }],
      ["abc/SHL-1/chart", { server: "p2p" }],
    ]);
  });

  it("refreshes a plan and updates policy", async () => {
    const seen: [string, unknown][] = [];
    mswServer.use(
      http.post("/api/plans/:id/refresh", ({ params }) => {
        seen.push([`${params.id}/refresh`, null]);
        return HttpResponse.json({
          project: { slug_id: params.id, name: "Plan", url: "" },
          workspaces: [],
          issues: [],
          clear_queue: [],
          hitl_quiescent: false,
          plan_complete: false,
        });
      }),
      http.post("/api/plans/:id/policy", async ({ request, params }) => {
        const body = await request.json();
        seen.push([`${params.id}/policy`, body]);
        return HttpResponse.json({
          project_slug: params.id,
          policy: { authority: "build", merge_mode: "stacked-prs", review_cap: 3 },
          woke: [{ workspace: "p2p", loop: true }],
          unreadable: [],
        });
      }),
    );

    const refreshed = await refreshPlan("abc");
    expect(refreshed.project.slug_id).toBe("abc");

    const updated = await updatePlanPolicy("abc", { merge_mode: "stacked-prs" });
    expect(updated.policy.merge_mode).toBe("stacked-prs");
    expect(seen).toEqual([
      ["abc/refresh", null],
      ["abc/policy", { merge_mode: "stacked-prs" }],
    ]);
  });

  it("posts updatePlanExecutionHost to POST /api/plans/:id/execution-host and surfaces errors", async () => {
    let posted: unknown = null;
    mswServer.use(
      http.post("/api/plans/:id/execution-host", async ({ request, params }) => {
        posted = { id: params.id, body: await request.json() };
        return HttpResponse.json({
          project_slug: params.id,
          owner_host: "aws-01",
          previous_owner: "mac-mini",
          workspace: "ws-remote",
          policy: {
            authority: "build",
            merge_mode: "merge-auto",
            review_cap: 3,
            owner_host: "aws-01",
          },
          execution_host: {
            current: "aws-01",
            owner_host: "aws-01",
            local_host: "mac-mini",
            is_local: false,
            active_workers: [],
            hosts: [
              { name: "mac-mini", is_local: true, configured: true },
              { name: "aws-01", url: "https://aws-01.tail1234.ts.net", is_local: false, configured: true },
            ],
          },
        });
      }),
    );

    const res = await updatePlanExecutionHost("573761b6c268", { host: "aws-01" });
    expect(res.owner_host).toBe("aws-01");
    expect(res.workspace).toBe("ws-remote");
    expect(res.execution_host.current).toBe("aws-01");
    expect(posted).toEqual({ id: "573761b6c268", body: { host: "aws-01" } });

    mswServer.use(
      http.post("/api/plans/:id/execution-host", () =>
        HttpResponse.json(
          { error: 'destination host "aws-01" is unavailable: connection refused' },
          { status: 502 },
        ),
      ),
    );
    await expect(updatePlanExecutionHost("573761b6c268", { host: "aws-01" })).rejects.toThrow(
      new ApiError('destination host "aws-01" is unavailable: connection refused', 502),
    );
  });

  it("surfaces the server's message", async () => {
    mswServer.use(
      http.post("/api/plans/:id/issues/:key/answer", () =>
        HttpResponse.json({ error: "SHL-1 is already Done" }, { status: 409 }),
      ),
    );
    await expect(answerPlanIssue("abc", "SHL-1", { result: "r", gist: "g" })).rejects.toThrow(
      new ApiError("SHL-1 is already Done", 409),
    );
  });

  it("calls all /api/linear/auth/* endpoints with GET/POST and typed JSON bodies", async () => {
    const seen: [string, unknown][] = [];
    mswServer.use(
      http.get("/api/linear/auth/status", () => {
        seen.push(["GET /api/linear/auth/status", null]);
        return HttpResponse.json({
          configured: true,
          oauth_client_id_configured: true,
          using_default_oauth_app: true,
          oauth_redirect_uri: "https://shll.ai/oauth/linear/callback/",
          accounts: [
            { org_slug: "shllai", org_name: "shll.ai", auth_kind: "oauth", source: "accounts", removable: true },
          ],
        });
      }),
      http.post("/api/linear/auth/key", async ({ request }) => {
        seen.push(["POST /api/linear/auth/key", await request.json()]);
        return HttpResponse.json({
          org_slug: "acme",
          org_name: "Acme Corp",
          auth_kind: "api_key",
          source: "accounts",
          removable: true,
        });
      }),
      http.post("/api/linear/auth/oauth/start", async ({ request }) => {
        seen.push(["POST /api/linear/auth/oauth/start", await request.json()]);
        return HttpResponse.json({
          authorize_url: "https://linear.app/oauth/authorize?state=s1",
          state: "s1",
          redirect_uri: "http://127.0.0.1:6123/api/linear/auth/oauth/callback",
          expires_at: "2026-12-30T10:00:00Z",
        });
      }),
      http.post("/api/linear/auth/oauth/complete", async ({ request }) => {
        seen.push(["POST /api/linear/auth/oauth/complete", await request.json()]);
        return HttpResponse.json({
          org_slug: "shllai",
          org_name: "shll.ai",
          auth_kind: "oauth",
          source: "accounts",
          removable: true,
        });
      }),
      http.post("/api/linear/auth/remove", async ({ request }) => {
        seen.push(["POST /api/linear/auth/remove", await request.json()]);
        return HttpResponse.json({
          configured: false,
          oauth_client_id_configured: true,
          accounts: [],
        });
      }),
    );

    const status = await getLinearAuthStatus();
    expect(status.accounts).toHaveLength(1);
    expect(status.using_default_oauth_app).toBe(true);
    expect(status.oauth_redirect_uri).toBe("https://shll.ai/oauth/linear/callback/");
    const keyMeta = await saveLinearAPIKey("lin_api_test_123456");
    expect(keyMeta.org_slug).toBe("acme");
    const oauthStart = await startLinearOAuth({ client_id: "cid_1", popup: true });
    expect(oauthStart.state).toBe("s1");
    const oauthDone = await completeLinearOAuth({ callback_url: "http://localhost/cb?code=c1&state=s1" });
    expect(oauthDone.org_slug).toBe("shllai");
    const afterRemove = await removeLinearAccount("acme");
    expect(afterRemove.accounts).toEqual([]);

    expect(seen).toEqual([
      ["GET /api/linear/auth/status", null],
      ["POST /api/linear/auth/key", { api_key: "lin_api_test_123456" }],
      ["POST /api/linear/auth/oauth/start", { client_id: "cid_1", popup: true }],
      ["POST /api/linear/auth/oauth/complete", { callback_url: "http://localhost/cb?code=c1&state=s1" }],
      ["POST /api/linear/auth/remove", { org_slug: "acme" }],
    ]);
  });

  it("fetches /api/plans/discover and posts linkPlan / unlinkPlan", async () => {
    const requestedUrls: string[] = [];
    const posted: [string, unknown][] = [];
    mswServer.use(
      http.get("/api/plans/discover", ({ request }) => {
        const url = new URL(request.url);
        requestedUrls.push(`${url.pathname}${url.search}`);
        return HttpResponse.json({
          configured: true,
          projects: [
            {
              slug_id: "111122223333",
              name: "Alpha Plan",
              state: "started",
              url: "https://linear.app/shllai/project/alpha-111122223333",
              org_slug: "shllai",
              org_name: "shll.ai",
              updated_at: "2026-12-30T10:00:00Z",
              linked: false,
            },
          ],
        });
      }),
      http.post("/api/plans/:id/:verb", async ({ request, params }) => {
        const body = await request.json();
        posted.push([`${params.id}/${params.verb}`, body]);
        return HttpResponse.json({
          slug_id: params.id,
          name: "Alpha Plan",
          org_slug: "shllai",
          label: "plan",
          linked: params.verb === "link",
          changed: true,
        });
      }),
    );

    const d1 = await fetchDiscoverPlans();
    const d2 = await fetchDiscoverPlans({ account: "shllai", q: "alpha" });
    expect(d1.configured).toBe(true);
    expect(d2.projects).toHaveLength(1);
    expect(requestedUrls).toEqual([
      "/api/plans/discover",
      "/api/plans/discover?account=shllai&q=alpha",
    ]);

    const linked = await linkPlan("111122223333", { account: "shllai" });
    const unlinked = await unlinkPlan("111122223333");
    expect(linked.linked).toBe(true);
    expect(unlinked.linked).toBe(false);
    expect(posted).toEqual([
      ["111122223333/link", { account: "shllai" }],
      ["111122223333/unlink", {}],
    ]);
  });

  it("posts retryPlanIssue, cloneAndRetryPlanIssue, and getGridOpStatus with op_id and structured errors", async () => {
    const seen: [string, unknown][] = [];
    const opId = newPlanOpId();
    mswServer.use(
      http.post("/api/plans/:id/issues/:key/retry", async ({ request, params }) => {
        seen.push([`${params.id}/${params.key}/retry`, await request.json()]);
        return HttpResponse.json({
          issue: params.key,
          state: "Ready",
          op_id: opId,
          woke: [],
          unreadable: [],
        });
      }),
      http.post("/api/plans/:id/issues/:key/clone-and-retry", async ({ request, params }) => {
        seen.push([`${params.id}/${params.key}/clone-and-retry`, await request.json()]);
        return HttpResponse.json({
          issue: params.key,
          state: "Ready",
          cloned_repo: "payments",
          cloned_path: "/code/payments",
          op_id: opId,
          woke: [],
          unreadable: [],
        });
      }),
      http.get("/api/grid/ops/:opId", ({ params }) =>
        HttpResponse.json({ op_id: params.opId, status: "committed", rev: 7 }),
      ),
    );

    const r1 = await retryPlanIssue("abc", "SHL-9", { hint: "retry", op_id: opId });
    expect(r1.state).toBe("Ready");
    expect(r1.op_id).toBe(opId);

    const r2 = await cloneAndRetryPlanIssue("abc", "SHL-9", { repo: "payments", op_id: opId });
    expect(r2.cloned_repo).toBe("payments");

    const op = await getGridOpStatus(opId);
    expect(op.status).toBe("committed");
    expect(seen).toEqual([
      ["abc/SHL-9/retry", { hint: "retry", op_id: opId }],
      ["abc/SHL-9/clone-and-retry", { repo: "payments", op_id: opId }],
    ]);

    mswServer.use(
      http.post("/api/plans/:id/issues/:key/clone-and-retry", () =>
        HttpResponse.json(
          {
            code: "clone_auth_failed",
            reason: "clone_auth_failed",
            missing: "SSH credentials missing on aws-01",
            remediation: "Add SSH key",
            error: "SSH credentials missing on aws-01 (Add SSH key)",
          },
          { status: 422 },
        ),
      ),
    );
    await expect(cloneAndRetryPlanIssue("abc", "SHL-9", { repo: "payments" })).rejects.toMatchObject({
      status: 422,
      code: "clone_auth_failed",
      reason: "clone_auth_failed",
      missing: "SSH credentials missing on aws-01",
      remediation: "Add SSH key",
    });
    expect(isAmbiguousPlanOpError(new Error("Failed to fetch"))).toBe(true);
    expect(isAmbiguousPlanOpError(new ApiError("bad", 422))).toBe(false);
    expect(isAmbiguousPlanOpError(new ApiError("gateway", 502))).toBe(true);
  });

  it("supports movePlanIssue optimistic concurrency + structured 409/403 errors, pausePlan, and retarget preview/apply", async () => {
    const seen: [string, unknown][] = [];
    const opId = newPlanOpId();
    mswServer.use(
      http.post("/api/plans/:id/issues/:key/state", async ({ request, params }) => {
        const body = (await request.json()) as { state: string; expected_updated_at?: string };
        seen.push([`${params.id}/${params.key}/state`, body]);
        if (body.expected_updated_at === "stale-ts") {
          return HttpResponse.json(
            {
              code: "stale_issue",
              error: `${params.key} was modified in Linear`,
              current_state: "In Progress",
              current_canonical_state: "In Progress",
              current_updated_at: "2027-01-01T01:30:00Z",
            },
            { status: 409 },
          );
        }
        return HttpResponse.json({
          issue: params.key,
          state: body.state,
          state_name: body.state,
          updated_at: "2027-01-01T01:31:00Z",
          worker_still_running: true,
          live_tabs: 1,
          woke: [],
          unreadable: [],
        });
      }),
      http.post("/api/plans/:id/pause", async ({ request, params }) => {
        const body = await request.json();
        seen.push([`${params.id}/pause`, body]);
        return HttpResponse.json({
          project_slug: params.id,
          paused: true,
          project_state: "paused",
          live_workers: 1,
          op_id: opId,
          woke: [],
        });
      }),
      http.post("/api/plans/:id/retarget/preview", async ({ request, params }) => {
        const body = await request.json();
        seen.push([`${params.id}/retarget/preview`, body]);
        return HttpResponse.json({
          project_slug: params.id,
          project_name: "Grid Pages",
          paused: true,
          affected_issues: [],
          downstream_blockers: [],
          summary: {
            live_worker_count: 1,
            open_pr_count: 1,
            dirty_worktree_count: 1,
            unpushed_worktree_count: 1,
            downstream_count: 1,
            later_wave_backlog_count: 1,
            already_paused: true,
          },
        });
      }),
      http.post("/api/plans/:id/retarget", async ({ request, params }) => {
        const body = await request.json();
        seen.push([`${params.id}/retarget`, body]);
        return HttpResponse.json({
          project_slug: params.id,
          paused: true,
          project_state: "paused",
          outcomes: [
            {
              issue_key: "SHL-191",
              strategy: "replace_issue",
              state: "Canceled",
              replacement_key: "SHL-250",
            },
          ],
          deferred_to_backlog: ["SHL-195"],
          live_workers: 1,
          op_id: opId,
        });
      }),
    );

    const moved = await movePlanIssue("abc", "SHL-191", "Backlog", {
      expectedUpdatedAt: "2027-01-01T01:26:00Z",
    });
    expect(moved.worker_still_running).toBe(true);
    expect(moved.live_tabs).toBe(1);

    await expect(
      movePlanIssue("abc", "SHL-191", "Backlog", { expectedUpdatedAt: "stale-ts" }),
    ).rejects.toMatchObject({
      status: 409,
      code: "stale_issue",
      current_state: "In Progress",
      current_canonical_state: "In Progress",
      current_updated_at: "2027-01-01T01:30:00Z",
    });

    const paused = await pausePlan("abc", true, { op_id: opId });
    expect(paused.paused).toBe(true);

    const prev = await previewPlanRetarget("abc", { issue_keys: ["SHL-191"] });
    expect(prev.summary.dirty_worktree_count).toBe(1);

    const applied = await applyPlanRetarget("abc", {
      op_id: opId,
      pause_dispatch: true,
      keep_later_waves_backlog: true,
      targets: [{ issue_key: "SHL-191", strategy: "replace_issue" }],
    });
    expect(applied.outcomes[0]?.replacement_key).toBe("SHL-250");
    expect(seen.map(([k]) => k)).toEqual([
      "abc/SHL-191/state",
      "abc/SHL-191/state",
      "abc/pause",
      "abc/retarget/preview",
      "abc/retarget",
    ]);
  });

  it("posts policy preview, worktree cleanup, preflight, and retry worktree_mode with structured 409 errors", async () => {
    const seen: [string, unknown][] = [];
    mswServer.use(
      http.post("/api/plans/:id/policy/preview", async ({ request, params }) => {
        const body = await request.json();
        seen.push([`${params.id}/policy/preview`, body]);
        return HttpResponse.json({
          project_slug: params.id,
          current_policy: { authority: "build", merge_mode: "merge-auto", base_branch: "main", review_cap: 3 },
          proposed_policy: { authority: "deliver", merge_mode: "merge-auto", base_branch: "main", review_cap: 3 },
          authority_preview: {
            enabling_deliver: true,
            eligible_immediate_merges: [
              {
                issue_key: "SHL-185",
                title: "Ready PR",
                pr_number: 23,
                pr_url: "https://github.com/o/r/pull/23",
                base_ref_name: "main",
                is_draft: false,
                would_ready_draft: false,
                checks: "pass",
                merge_mode: "merge-auto",
              },
            ],
            ineligible_open_prs: [],
            backlog_unchanged_count: 2,
            release_authorization_note: "Release authorization stays separate.",
          },
          base_branch_preview: {
            changing: false,
            previous_base: "main",
            proposed_base: "main",
            forward_only_note: "Forward only.",
            in_flight_workers_unchanged: [],
            old_base_open_prs: [],
          },
        });
      }),
      http.post("/api/plans/:id/issues/:key/worktree/cleanup", async ({ request, params }) => {
        const body = await request.json();
        seen.push([`${params.id}/${params.key}/worktree/cleanup`, body]);
        if (params.key === "SHL-DIRTY") {
          return HttpResponse.json(
            {
              code: "worktree_protected",
              error: "Protected: 1 modified file",
              worktree: {
                path: "/tmp/wt/shl-dirty",
                exists: true,
                retained: true,
                live_worker: false,
                dirty: true,
                modified_count: 1,
                untracked_count: 0,
                unpushed_commits: 0,
                has_upstream: true,
                can_safe_cleanup: false,
                cleanup_blocked_reason: "Protected: 1 modified file",
              },
            },
            { status: 409 },
          );
        }
        return HttpResponse.json({
          issue: params.key,
          removed: true,
          path: "/tmp/wt/shl-clean",
          branch: "plan-shl-clean",
          worktree: { path: "/tmp/wt/shl-clean", exists: false, retained: false, live_worker: false, dirty: false, modified_count: 0, untracked_count: 0, unpushed_commits: 0, has_upstream: false, can_safe_cleanup: false },
        });
      }),
      http.post("/api/plans/:id/issues/:key/preflight", async ({ request, params }) => {
        seen.push([`${params.id}/${params.key}/preflight`, await request.json()]);
        return HttpResponse.json({
          issue: params.key,
          preflight: {
            status: "error",
            code: "worktree_init_fab_mismatch",
            message: "Repo .envrc invokes fab without fab/",
            repo_resolved: true,
            has_fab: false,
            worktree_init_script: "fab sync",
            worktree_init_source: "repo_envrc",
          },
        });
      }),
      http.post("/api/plans/:id/issues/:key/retry", async ({ request, params }) => {
        const body = (await request.json()) as { worktree_mode?: string };
        seen.push([`${params.id}/${params.key}/retry`, body]);
        if (body.worktree_mode === "fresh" && params.key === "SHL-DIRTY") {
          return HttpResponse.json(
            {
              code: "worktree_protected",
              error: "Protected: 1 modified file",
              launch_error: {
                code: "worktree_init_failed",
                phase: "worktree_init",
                message: "wt init failed",
                occurred_at: "2027-01-01T00:00:00Z",
              },
              retry_error: {
                code: "worktree_protected",
                phase: "retry",
                message: "Protected: 1 modified file",
                occurred_at: "2027-01-01T00:05:00Z",
                retry_mode: "fresh",
              },
            },
            { status: 409 },
          );
        }
        return HttpResponse.json({
          issue: params.key,
          state: "Ready",
          worktree_mode: body.worktree_mode ?? "resume",
          woke: [],
          unreadable: [],
        });
      }),
    );

    const preview = await previewPlanPolicy("abc", { authority: "deliver" });
    expect(preview.authority_preview.eligible_immediate_merges[0]?.issue_key).toBe("SHL-185");

    await expect(cleanupPlanIssueWorktree("abc", "SHL-DIRTY")).rejects.toMatchObject({
      status: 409,
      code: "worktree_protected",
      worktree: { modified_count: 1, can_safe_cleanup: false },
    });

    const cleaned = await cleanupPlanIssueWorktree("abc", "SHL-CLEAN");
    expect(cleaned.removed).toBe(true);

    const pf = await preflightPlanIssue("abc", "SHL-134");
    expect(pf.preflight.code).toBe("worktree_init_fab_mismatch");

    await expect(retryPlanIssue("abc", "SHL-DIRTY", { worktree_mode: "fresh" })).rejects.toMatchObject({
      status: 409,
      code: "worktree_protected",
      launch_error: { code: "worktree_init_failed" },
      retry_error: { code: "worktree_protected", retry_mode: "fresh" },
    });

    const retried = await retryPlanIssue("abc", "SHL-134", { worktree_mode: "resume" });
    expect(retried.worktree_mode).toBe("resume");
    expect(seen.map(([k]) => k)).toEqual([
      "abc/policy/preview",
      "abc/SHL-DIRTY/worktree/cleanup",
      "abc/SHL-CLEAN/worktree/cleanup",
      "abc/SHL-134/preflight",
      "abc/SHL-DIRTY/retry",
      "abc/SHL-134/retry",
    ]);
  });
});
