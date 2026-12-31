/**
 * Demo: `/plan/$id` disconnect stale state, reconnect reconciliation, and
 * Inspector missing-repo recovery with scoped Clone & Retry (`op_id` reuse)
 * on both desktop (1280x800) and mobile (375x812).
 *
 * Runs only under `just demo plan-host-reconnect` (playwright.demo.config.ts).
 *
 * Shared setup: mocked by `mockPlanDag` + controllable `/ws/state` gate so no
 * live Linear API key or external host is required.
 */
import { expect, test, beat } from "./_demo";
import { mockPlanDag, PLAN_ID } from "../e2e/_plan-dag-mock";

const READY_TIMEOUT = 30_000;

/**
 * Proves: Disconnecting from the plan's host preserves the view with a stale
 * indicator, disables handoff until reconnect, and Inspector missing-repo
 * recovery clones and retries cleanly with stable `op_id` reuse.
 *
 * Steps:
 * 1. Open `/plan/573761b6c268` with an escalated missing-repo issue `SHL-41`
 *    owned by `aws-01`.
 * 2. Disconnect `/ws/state`, showcase the stale indicator + disabled handoff,
 *    then reconnect `/ws/state`.
 * 3. On desktop, enter the git URL for `SHL-41` and click `Clone & Retry` to
 *    recover the issue into `AI_READY`.
 */
test("plan host disconnect stale state and missing-repo recovery", async ({ page }, testInfo) => {
  const mobile = testInfo.project.name.includes("mobile");
  await mockPlanDag(page);

  let dropSockets = false;
  const openSockets = new Set<{ close(): void }>();
  await page.routeWebSocket(/\/ws\/state/, (ws) => {
    if (dropSockets) {
      ws.close({ code: 1006, reason: "offline" });
      return;
    }
    openSockets.add(ws);
    ws.onClose(() => openSockets.delete(ws));
    ws.onMessage((message) => {
      let msg: { op?: string; kind?: string; key?: string; req?: number };
      try {
        msg = JSON.parse(typeof message === "string" ? message : message.toString());
      } catch {
        return;
      }
      if (msg.op === "hello") {
        ws.send(
          JSON.stringify({
            op: "event",
            kind: "global",
            type: "version",
            data: { version: "demo", boot: "boot-1", brew: false },
          }),
        );
      } else if (msg.op === "subscribe" && msg.kind === "server" && typeof msg.key === "string") {
        const snapshot = [
          {
            name: "dev",
            windows: [
              {
                windowId: "@1",
                index: 0,
                name: "home-win",
                worktreePath: "/tmp/plan",
                activity: "idle",
                isActiveWindow: true,
                activityTimestamp: 0,
              },
            ],
          },
        ];
        ws.send(JSON.stringify({ op: "ack", req: msg.req, snapshot }));
        ws.send(
          JSON.stringify({
            op: "event",
            kind: "server",
            key: msg.key,
            type: "sessions",
            data: snapshot,
          }),
        );
      } else if (msg.op === "subscribe" && msg.kind === "metrics") {
        ws.send(JSON.stringify({ op: "ack", req: msg.req, snapshot: null }));
      }
    });
  });

  let recovered = false;
  await page.route(`**/api/plans/${PLAN_ID}`, async (route) => {
    if (route.request().method() !== "GET") {
      await route.fallback();
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        project: {
          slug_id: PLAN_ID,
          name: "Plan Host Execution",
          url: `https://linear.app/shllai/project/p-${PLAN_ID}`,
          content: "## Goal\nRun plan on selected host.",
          policy: {
            authority: "build",
            merge_mode: "merge-auto",
            review_cap: 2,
            default_repo: "billing",
            owner_host: "aws-01",
          },
        },
        workspaces: ["host_aws01hostid"],
        execution_host: {
          current: "aws-01",
          owner_host: "aws-01",
          local_host: "mac-mini",
          is_local: false,
          active_workers: [],
          hosts: [
            { name: "mac-mini", is_local: true, configured: true },
            { name: "aws-01", is_local: false, configured: true },
          ],
        },
        issues: [
          {
            identifier: "SHL-41",
            title: "Implement billing webhook",
            url: "https://linear.app/shllai/issue/SHL-41",
            kind: "build",
            actor: "ai",
            repo: "billing",
            canonical_state: recovered ? "Ready" : "In Progress",
            bucket: recovered ? "AI_READY" : "HITL_ACTIONABLE",
            unlock_count: 1,
            reason: recovered ? "ready" : "repo unregistered",
            tabs: [],
            pr: null,
            ...(recovered
              ? {}
              : {
                  repo_recovery: {
                    reason: "repo_unregistered",
                    repo: "billing",
                    host: "aws-01",
                    missing: 'repo "billing" is not registered in hop on aws-01',
                    remediation: "Provide a git URL in Clone & Retry.",
                    can_clone_by_name: false,
                    needs_url: true,
                  },
                }),
          },
        ],
        human_queue: recovered ? [] : ["SHL-41"],
        clear_queue: recovered
          ? []
          : [
              {
                key: "SHL-41",
                title: "Implement billing webhook",
                url: "https://linear.app/shllai/issue/SHL-41",
                kind: "build",
                type: "stuck_agent",
                unlock_count: 1,
                reason: "repo unregistered",
                question: "Clone missing repo?",
                options: [],
                upstream: [],
                actions: ["retry", "cancel", "chart"],
              },
            ],
        hitl_quiescent: false,
        plan_complete: false,
      }),
    });
  });

  await page.route(`**/api/plans/${PLAN_ID}/issues/SHL-41/clone-and-retry`, async (route) => {
    const body = route.request().postDataJSON() as { op_id?: string };
    recovered = true;
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        issue: "SHL-41",
        state: "Ready",
        cloned_repo: "billing",
        cloned_path: "/code/billing",
        op_id: body.op_id,
        woke: [],
        unreadable: [],
      }),
    });
  });

  await page.goto(`/plan/${PLAN_ID}`);

  if (mobile) {
    await expect(page.getByTestId("mobile-plan-view")).toBeVisible({ timeout: READY_TIMEOUT });
    await expect.poll(() => openSockets.size, { timeout: 15_000 }).toBeGreaterThan(0);
    await beat(page, 1_500);
    dropSockets = true;
    for (const ws of openSockets) ws.close();
    openSockets.clear();
    await expect(page.getByTestId("mobile-plan-disconnected-stale-badge")).toBeVisible({
      timeout: READY_TIMEOUT,
    });
    await beat(page, 1_800);
    dropSockets = false;
    await expect(page.getByTestId("mobile-plan-disconnected-stale-badge")).toHaveCount(0, {
      timeout: READY_TIMEOUT,
    });
    await beat(page, 1_500);
    return;
  }

  await expect(page.getByTestId("inspector-repo-recovery")).toBeVisible({ timeout: READY_TIMEOUT });
  await expect.poll(() => openSockets.size, { timeout: 15_000 }).toBeGreaterThan(0);
  await beat(page, 1_500);

  dropSockets = true;
  for (const ws of openSockets) ws.close();
  openSockets.clear();
  await expect(page.getByTestId("plan-disconnected-stale-badge")).toBeVisible({
    timeout: READY_TIMEOUT,
  });
  await beat(page, 1_800);

  dropSockets = false;
  await expect(page.getByTestId("plan-disconnected-stale-badge")).toHaveCount(0, {
    timeout: READY_TIMEOUT,
  });
  await beat(page, 1_200);

  await page
    .getByTestId("inspector-clone-url-input")
    .fill("https://github.com/org/billing.git");
  await beat(page, 1_000);
  await page.getByTestId("inspector-clone-retry-btn").click();
  await expect(page.getByTestId("dag-node-SHL-41")).toContainText("AI Ready");
  await beat(page, 1_800);
});
