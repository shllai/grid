/**
 * Plan host execution, client disconnect stale state, reconnect reconciliation,
 * and Inspector missing-repo recovery (`/plan/$id` on desktop 1280x800 and
 * mobile 375x812).
 *
 * Shared setup: each test installs controllable `/api/plans*`,
 * `/api/grid/ops/*`, `/api/servers`, and `/ws/state` stubs (via `mockPlanDag`
 * plus a toggleable `/ws/state` WebSocket gate) so tests can simulate real
 * client disconnects, dropped retry responses, and reconnect reconciliation
 * deterministically against the throwaway rig SPA.
 */
import { expect, test, type Page } from "@playwright/test";
import { mockPlanDag, PLAN_ID } from "./_plan-dag-mock";

async function installDisconnectGate(page: Page) {
  let dropSockets = false;
  const openSockets = new Set<{ close(): void }>();

  // Route placed AFTER mockPlanDag so Playwright evaluates it first (LIFO).
  await page.routeWebSocket(/\/ws\/state/, (ws) => {
    if (dropSockets) {
      ws.close({ code: 1006, reason: "simulated offline" });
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
            data: { version: "test", boot: "boot-1", brew: false },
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

  return {
    async waitConnected() {
      await expect.poll(() => openSockets.size, { timeout: 15_000 }).toBeGreaterThan(0);
    },
    disconnect() {
      dropSockets = true;
      for (const ws of openSockets) {
        ws.close();
      }
      openSockets.clear();
    },
    reconnect() {
      dropSockets = false;
    },
  };
}

test.describe("Plan host disconnect stale state & missing-repo recovery (Desktop 1280x800)", () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  /**
   * Proves: When `/ws/state` disconnects on `/plan/$id`, the desktop view
   * preserves the last snapshot, renders `plan-disconnected-stale-badge` naming
   * `owner_host`, disables `plan-execution-host-select` without failing over,
   * and automatically refetches and clears the stale indicator on reconnect.
   *
   * Steps:
   * 1. Mock `/api/plans/*` and `/ws/state` with `owner_host: "aws-01"` and open
   *    `/plan/573761b6c268`.
   * 2. Close `/ws/state` and hold reconnects closed; verify `dag-node-SHL-14`
   *    remains visible, `plan-disconnected-stale-badge` shows `Disconnected`
   *    and `aws-01`, and `plan-execution-host-select` is disabled.
   * 3. Allow `/ws/state` to reconnect; verify `GET /api/plans/573761b6c268`
   *    refetches, `plan-disconnected-stale-badge` disappears, and
   *    `plan-execution-host-select` re-enables with `aws-01` still selected.
   */
  test("preserves snapshot, guards offline handoff, and reconciles on reconnect", async ({
    page,
  }) => {
    test.setTimeout(25_000);
    let planGetCount = 0;
    await mockPlanDag(page);
    await page.route(`**/api/plans/${PLAN_ID}`, async (route) => {
      if (route.request().method() !== "GET") {
        await route.fallback();
        return;
      }
      planGetCount++;
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          project: {
            slug_id: PLAN_ID,
            name: planGetCount > 1 ? "Plan to Plan (Reconciled)" : "Plan to Plan",
            url: `https://linear.app/shllai/project/p-${PLAN_ID}`,
            content: "## Goal\nWhole-plan host test.",
            policy: {
              authority: "build",
              merge_mode: "merge-auto",
              review_cap: 2,
              default_repo: "hexokit",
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
              { name: "aws-01", url: "https://aws-01.example", is_local: false, configured: true },
            ],
          },
          issues: [
            {
              identifier: "SHL-14",
              title: "Approve execution host",
              url: "https://linear.app/shllai/issue/SHL-14",
              kind: "decision",
              actor: "human",
              repo: "hexokit",
              canonical_state: "Ready",
              bucket: "HITL_ACTIONABLE",
              unlock_count: 1,
              reason: "unblocked decision",
              blocks: [],
              blocked_by: [],
              unmet_blockers: [],
              canceled_blockers: [],
              tabs: [],
              pr: null,
            },
          ],
          human_queue: ["SHL-14"],
          clear_queue: [
            {
              key: "SHL-14",
              title: "Approve execution host",
              url: "https://linear.app/shllai/issue/SHL-14",
              kind: "decision",
              type: "decision",
              unlock_count: 1,
              reason: "unblocked decision",
              question: "Proceed?",
              options: [],
              upstream: [],
              actions: ["answer", "chart"],
            },
          ],
          hitl_quiescent: false,
          plan_complete: false,
        }),
      });
    });

    const gate = await installDisconnectGate(page);
    await page.goto(`/plan/${PLAN_ID}`);

    await expect(page.getByTestId("dag-node-SHL-14")).toBeVisible({ timeout: 20_000 });
    await gate.waitConnected();
    await expect(page.getByTestId("plan-disconnected-stale-badge")).toHaveCount(0);
    const select = page.getByTestId("plan-execution-host-select");
    await expect(select).toHaveValue("aws-01");
    await expect(select).toBeEnabled();

    const beforeDisconnectGets = planGetCount;
    gate.disconnect();

    const badge = page.getByTestId("plan-disconnected-stale-badge");
    await expect(badge).toBeVisible({ timeout: 10_000 });
    await expect(badge).toContainText("Disconnected");
    await expect(badge).toContainText("aws-01");
    await expect(page.getByTestId("dag-node-SHL-14")).toBeVisible();
    await expect(select).toBeDisabled();
    await expect(select).toHaveValue("aws-01");

    gate.reconnect();
    await expect(badge).toHaveCount(0, { timeout: 15_000 });
    await expect.poll(() => planGetCount).toBeGreaterThan(beforeDisconnectGets);
    await expect(select).toBeEnabled();
    await expect(select).toHaveValue("aws-01");
  });

  /**
   * Proves: Inspector surfaces missing-repo diagnostics (`repo_recovery`),
   * retains the exact `op_id` across a dropped Clone & Retry response, checks
   * `GET /api/grid/ops/{opId}` on reconnect, and reuses the same `op_id` when
   * retrying.
   *
   * Steps:
   * 1. Mock `/api/plans/573761b6c268` with an escalated build issue `SHL-41`
   *    carrying `repo_recovery` (`reason: "repo_unregistered"`, `needs_url: true`).
   * 2. Fill the clone URL, trigger `Clone & Retry`, and abort the first POST
   *    to simulate a dropped launch response; assert `inspector-retained-op-id`
   *    displays the retained `op_id`.
   * 3. Disconnect and reconnect `/ws/state` while `GET /api/grid/ops/{opId}`
   *    returns `status: "unknown"`; assert `inspector-op-reconcile-notice`
   *    appears with the same `op_id`.
   * 4. Click `Clone & Retry` again and assert the second POST sends the exact
   *    same `op_id` and resolves cleanly.
   */
  test("surfaces missing-repo recovery and reuses exact op_id after dropped Clone & Retry response", async ({
    page,
  }) => {
    test.setTimeout(25_000);
    await mockPlanDag(page);
    const postedOpIDs: string[] = [];
    let failFirstClone = true;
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
            name: "Plan to Plan",
            url: `https://linear.app/shllai/project/p-${PLAN_ID}`,
            content: "## Goal\nMissing repo recovery.",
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
            hosts: [{ name: "aws-01", is_local: false, configured: true }],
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
              reason: recovered ? "ready" : "unregistered repo",
              blocks: [],
              blocked_by: [],
              unmet_blockers: [],
              canceled_blockers: [],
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
                  reason: "unregistered repo",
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
      const body = route.request().postDataJSON() as { op_id?: string; url?: string };
      if (body.op_id) postedOpIDs.push(body.op_id);
      if (failFirstClone) {
        failFirstClone = false;
        await route.abort("failed");
        return;
      }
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

    const opLookups: string[] = [];
    await page.route("**/api/grid/ops/*", async (route) => {
      const opId = route.request().url().split("/").pop() ?? "";
      opLookups.push(opId);
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ op_id: opId, status: "unknown" }),
      });
    });

    const gate = await installDisconnectGate(page);
    await page.goto(`/plan/${PLAN_ID}`);

    const recoveryBox = page.getByTestId("inspector-repo-recovery");
    await expect(recoveryBox).toBeVisible({ timeout: 20_000 });
    await gate.waitConnected();
    await expect(recoveryBox).toContainText("repo_unregistered");
    await expect(recoveryBox).toContainText("aws-01");

    const urlInput = page.getByTestId("inspector-clone-url-input");
    await urlInput.fill("https://github.com/org/billing.git");

    const cloneBtn = page.getByTestId("inspector-clone-retry-btn");
    await cloneBtn.click();

    await expect(page.getByTestId("inspector-retained-op-id")).toBeVisible();
    expect(postedOpIDs).toHaveLength(1);
    const retainedOpId = postedOpIDs[0];
    expect(retainedOpId).toMatch(/^op_/);

    gate.disconnect();
    await expect(page.getByTestId("plan-disconnected-stale-badge")).toBeVisible({ timeout: 10_000 });
    gate.reconnect();
    await expect(page.getByTestId("plan-disconnected-stale-badge")).toHaveCount(0, {
      timeout: 15_000,
    });

    await expect.poll(() => opLookups).toContain(retainedOpId);
    await expect(page.getByTestId("inspector-op-reconcile-notice")).toContainText(retainedOpId);

    await cloneBtn.click();
    await expect.poll(() => postedOpIDs.length).toBe(2);
    expect(postedOpIDs[1]).toBe(retainedOpId);
    await expect(page.getByTestId("dag-node-SHL-41")).toContainText("AI Ready");
  });
});

test.describe("Plan host disconnect stale state (Mobile 375x812)", () => {
  test.use({ viewport: { width: 375, height: 812 } });

  /**
   * Proves: On 375px mobile, disconnecting `/ws/state` keeps the mobile frontier
   * view readable, shows `mobile-plan-disconnected-stale-badge`, disables
   * `mobile-plan-execution-host-select`, and clears on reconnect.
   *
   * Steps:
   * 1. Open `/plan/573761b6c268` at 375x812 with `owner_host: "aws-01"`.
   * 2. Disconnect `/ws/state`; assert `mobile-plan-disconnected-stale-badge`
   *    renders with `Disconnected` and `aws-01`, `mobile-plan-view` stays
   *    readable, and `mobile-plan-execution-host-select` is disabled.
   * 3. Reconnect `/ws/state`; assert the stale badge clears and the selector
   *    re-enables.
   */
  test("shows mobile disconnected stale badge, disables handoff offline, and recovers on reconnect", async ({
    page,
  }) => {
    test.setTimeout(25_000);
    await mockPlanDag(page);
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
            name: "Plan to Plan",
            url: `https://linear.app/shllai/project/p-${PLAN_ID}`,
            policy: {
              authority: "build",
              merge_mode: "merge-auto",
              review_cap: 2,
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
              identifier: "SHL-14",
              title: "Approve execution host",
              url: "https://linear.app/shllai/issue/SHL-14",
              kind: "decision",
              actor: "human",
              repo: "hexokit",
              canonical_state: "Ready",
              bucket: "HITL_ACTIONABLE",
              unlock_count: 1,
              reason: "unblocked decision",
              tabs: [],
              pr: null,
            },
          ],
          human_queue: ["SHL-14"],
          clear_queue: [],
          hitl_quiescent: false,
          plan_complete: false,
        }),
      });
    });

    const gate = await installDisconnectGate(page);
    await page.goto(`/plan/${PLAN_ID}`);

    await expect(page.getByTestId("mobile-plan-view")).toBeVisible({ timeout: 20_000 });
    await gate.waitConnected();
    const mobileSelect = page.getByTestId("mobile-plan-execution-host-select");
    await expect(mobileSelect).toHaveValue("aws-01");
    await expect(mobileSelect).toBeEnabled();

    gate.disconnect();
    const mobileBadge = page.getByTestId("mobile-plan-disconnected-stale-badge");
    await expect(mobileBadge).toBeVisible({ timeout: 10_000 });
    await expect(mobileBadge).toContainText("Disconnected");
    await expect(mobileBadge).toContainText("aws-01");
    await expect(mobileSelect).toBeDisabled();

    gate.reconnect();
    await expect(mobileBadge).toHaveCount(0, { timeout: 15_000 });
    await expect(mobileSelect).toBeEnabled();
  });
});
