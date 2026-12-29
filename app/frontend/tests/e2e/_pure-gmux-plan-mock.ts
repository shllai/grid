import http from "node:http";
import type { APIRequestContext, Page } from "@playwright/test";
import type { PlanIssue } from "../../src/api/client";

export const PURE_PLAN_ID = "573761b6c268";
export const UNBOUND_PLAN_ID = "9a4f12e01234";

export const WEBVIEW_STUB_HTML = `<!doctype html>
<html>
  <head><title>Grid Pure-gmux Stub</title></head>
  <body style="margin:0;background:#111827;color:#e5e7eb;display:flex;align-items:center;justify-content:center;height:100vh;font:700 28px/1.3 monospace;text-align:center">
    <main data-testid="pure-gmux-webview-stub">PURE GMUX WEBVIEW</main>
  </body>
</html>`;

export async function startWebviewStub(): Promise<{
  server: http.Server;
  url: string;
  close: () => Promise<void>;
}> {
  const server = http.createServer((_req, res) => {
    res.setHeader("Content-Type", "text/html; charset=utf-8");
    res.end(WEBVIEW_STUB_HTML);
  });
  await new Promise<void>((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => resolve());
  });
  const addr = server.address();
  if (!addr || typeof addr === "string") {
    server.close();
    throw new Error("webview stub failed to bind port");
  }
  return {
    server,
    url: `http://127.0.0.1:${addr.port}/`,
    close: () =>
      new Promise<void>((resolve) => {
        server.close(() => resolve());
        server.closeAllConnections?.();
      }),
  };
}

export async function cleanGridWorkspaces(
  request: APIRequestContext,
  origin = "",
): Promise<void> {
  const hostRes = await request.get(`${origin}/api/grid/host`);
  if (!hostRes.ok()) return;
  const hostBody = (await hostRes.json()) as {
    host?: { rev: number; workspace_order?: string[] };
  };
  let rev = hostBody.host?.rev ?? 0;
  for (const wsId of hostBody.host?.workspace_order ?? []) {
    const delRes = await request.post(`${origin}/api/grid/workspaces/${wsId}/delete`, {
      data: { expected_rev: rev, force: true },
    });
    if (delRes.ok()) {
      const delBody = (await delRes.json()) as { host?: { rev: number } };
      rev = delBody.host?.rev ?? rev + 1;
    }
  }
}

/**
 * Stub only `/api/plans*` for pure-gmux qualification specs while keeping
 * `/api/health`, `/api/grid/*`, `/ws/state`, and `/ws/grid/terminals` completely
 * live against the Go backend and real `gmuxd`.
 */
export async function mockPureGmuxPlans(
  page: Page,
  workspaceSlug: string,
  origin = "",
  opts: { includeUnbound?: boolean } = {},
): Promise<{
  chartedKeys: string[];
  binds: Array<{ slug: string; workspace: string }>;
}> {
  const chartedKeys: string[] = [];
  const binds: Array<{ slug: string; workspace: string }> = [];
  const workspaces = [workspaceSlug];
  const unboundWorkspaces: string[] = [];

  const issues: PlanIssue[] = [
    {
      identifier: "SHL-6",
      title: "Pure gmux runtime & store",
      url: "https://linear.app/shllai/issue/SHL-6",
      description: "Core gmuxd runtime integration.",
      kind: "build",
      actor: "ai",
      repo: "grid",
      canonical_state: "Done",
      bucket: "DONE",
      unlock_count: 0,
      reason: "",
      explanation: { why: "terminal state Done", next_to_run: "completed" },
      blocks: ["SHL-14", "SHL-21"],
      blocked_by: [],
      unmet_blockers: [],
      canceled_blockers: [],
      result: {
        comment_id: "c-shl6",
        body: "## Result\ngmuxd runtime verified.",
        hash: "4a19d0e1",
        updated_at: "2026-12-28T10:00:00Z",
      },
      tabs: [],
      pr: null,
    },
    {
      identifier: "SHL-14",
      title: "Qualify Grid mixed-surface DAG flow",
      url: "https://linear.app/shllai/issue/SHL-14",
      description: "Needs human decision before charting in Grid tab.",
      kind: "decision",
      actor: "human",
      repo: "grid",
      canonical_state: "Needs You",
      bucket: "HITL_ACTIONABLE",
      unlock_count: 1,
      reason: "decision required",
      explanation: { why: "human decision gate", next_to_run: "answer or chart in tab" },
      blocks: ["SHL-21"],
      blocked_by: ["SHL-6"],
      unmet_blockers: [],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: null,
    },
    {
      identifier: "SHL-21",
      title: "Ship pure-gmux workspace verification",
      url: "https://linear.app/shllai/issue/SHL-21",
      description: "AI-ready downstream build task.",
      kind: "build",
      actor: "ai",
      repo: "grid",
      canonical_state: "Ready",
      bucket: "AI_READY",
      unlock_count: 0,
      reason: "",
      explanation: { why: "ready for agent dispatch", next_to_run: "chart in tab" },
      blocks: [],
      blocked_by: ["SHL-6", "SHL-14"],
      unmet_blockers: ["SHL-14"],
      canceled_blockers: [],
      result: null,
      tabs: [],
      pr: null,
    },
  ];

  const counts = {
    needs_you: 1,
    ai_ready: 1,
    running: 0,
    in_review: 0,
    waiting_capacity: 0,
    blocked: 0,
    backlog: 0,
    done: 1,
  };

  const clearQueue = [
    {
      key: "SHL-14",
      title: "Qualify Grid mixed-surface DAG flow",
      url: "https://linear.app/shllai/issue/SHL-14",
      kind: "decision",
      type: "decision",
      unlock_count: 1,
      reason: "decision required",
      explanation: { why: "human decision gate", next_to_run: "answer or chart in tab" },
      question: "Proceed with pure gmux Chart in Tab?",
      options: [
        {
          label: "Option A: Chart into Grid tab",
          detail: "Open a live terminal tab in the bound Grid workspace",
          recommended: true,
          source: "SHL-14",
        },
      ],
      upstream: [],
      actions: ["answer", "chart"],
    },
  ];

  const detailPayload = () => ({
    project: {
      slug_id: PURE_PLAN_ID,
      name: "Pure gmux Qualification",
      url: `https://linear.app/shllai/project/p-${PURE_PLAN_ID}`,
      content: "## Goal\nVerify end-to-end pure gmux Grid workflow.",
      policy: {
        authority: "build",
        merge_mode: "merge-auto",
        review_cap: 1,
        default_repo: "grid",
      },
    },
    workspaces,
    issues,
    human_queue: ["SHL-14"],
    clear_queue: clearQueue,
    counts,
    hitl_quiescent: false,
    plan_complete: false,
    fetched_at: "2026-12-29T12:00:00Z",
  });

  await page.route(/\/api\/plans(\?.*)?$/, (route) => {
    const plans = [
      {
        slug_id: PURE_PLAN_ID,
        workspaces,
        name: "Pure gmux Qualification",
        url: `https://linear.app/shllai/project/p-${PURE_PLAN_ID}`,
        counts,
        hitl_quiescent: false,
        plan_complete: false,
      },
    ];
    if (opts.includeUnbound) {
      plans.push({
        slug_id: UNBOUND_PLAN_ID,
        workspaces: unboundWorkspaces,
        name: "Pure gmux Unbound Plan",
        url: `https://linear.app/shllai/project/p-${UNBOUND_PLAN_ID}`,
        counts: {
          needs_you: 0,
          ai_ready: 1,
          running: 0,
          in_review: 0,
          waiting_capacity: 0,
          blocked: 0,
          backlog: 0,
          done: 0,
        },
        hitl_quiescent: true,
        plan_complete: false,
      });
    }
    return route.fulfill({ json: { configured: true, plans } });
  });

  await page.route(`**/api/plans/${PURE_PLAN_ID}`, (route) =>
    route.fulfill({ json: detailPayload() }),
  );

  await page.route(`**/api/plans/*/bind`, async (route) => {
    const slug = new URL(route.request().url()).pathname.split("/").at(-2) ?? "";
    const reqBody = route.request().postDataJSON() as { server?: string } | null;
    const target = reqBody?.server ?? "";
    binds.push({ slug, workspace: target });
    if (slug === UNBOUND_PLAN_ID && target && !unboundWorkspaces.includes(target)) {
      unboundWorkspaces.push(target);
    }
    await route.fulfill({
      json: {
        workspace: target,
        slug_id: slug,
        name: slug === UNBOUND_PLAN_ID ? "Pure gmux Unbound Plan" : "Pure gmux Qualification",
        previous: "",
      },
    });
  });

  await page.route(`**/api/plans/${PURE_PLAN_ID}/issues/*/chart`, async (route) => {
    const key = new URL(route.request().url()).pathname.split("/").at(-2) ?? "";
    chartedKeys.push(key);

    const hostRes = await page.request.get(`${origin}/api/grid/host`);
    const hostBody = (await hostRes.json()) as {
      workspaces: Array<{ id: string; slug: string }>;
    };
    const ws = hostBody.workspaces.find((w) => w.slug === workspaceSlug);
    if (!ws) {
      await route.fulfill({ status: 404, json: { error: `workspace ${workspaceSlug} not found` } });
      return;
    }
    const wsGet = await page.request.get(`${origin}/api/grid/workspaces/${ws.id}`);
    const wsGetBody = (await wsGet.json()) as { workspace: { rev: number } };

    const tabRes = await page.request.post(`${origin}/api/grid/workspaces/${ws.id}/tabs`, {
      data: {
        expected_rev: wsGetBody.workspace.rev,
        title: `${key}`,
        surface: {
          kind: "terminal",
          title: key,
          terminal: { cwd: "/tmp" },
        },
      },
    });
    const tabBody = (await tabRes.json()) as {
      tab: { id: string; layout: { active_surface_id: string } };
    };
    const tabId = tabBody.tab.id;
    const surfaceId = tabBody.tab.layout.active_surface_id;
    const targetUrl = `/workspace/${ws.slug}/${tabId}#${surfaceId}`;

    const iss = issues.find((i) => i.identifier === key);
    if (iss) {
      iss.tabs = [
        {
          server: ws.slug,
          session: ws.slug,
          window_id: tabId,
          workspace: ws.slug,
          tab_id: tabId,
          surface_id: surfaceId,
          url: targetUrl,
          name: key,
          agent_state: "idle",
        },
      ];
    }

    await route.fulfill({
      json: {
        server: ws.slug,
        session: ws.slug,
        window_id: tabId,
        workspace: ws.slug,
        tab_id: tabId,
        surface_id: surfaceId,
        url: targetUrl,
        created: true,
      },
    });
  });

  return { chartedKeys, binds };
}
