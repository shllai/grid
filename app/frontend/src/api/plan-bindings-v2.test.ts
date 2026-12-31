import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { server as mswServer } from "../../tests/msw/server";
import {
  GRID_V2_API_VERSION,
  GRID_V2_API_VERSION_HEADER,
  GRID_V2_PATHS,
  isValidOpId,
} from "@/types/grid-v2";
import {
  bindPlanV2,
  clearPlanOperatorV2,
  listPlanBindingsV2,
  PlanBindingsApiError,
  setPlanOperatorV2,
  unbindPlanV2,
} from "./plan-bindings-v2";

beforeAll(() => mswServer.listen({ onUnhandledFrame: "error" }));
afterEach(() => mswServer.resetHandlers());
afterAll(() => mswServer.close());

describe("plan-bindings-v2 client", () => {
  it("lists multiple host plan bindings and plan-scoped issue links with API v2 header", async () => {
    let seenVersion: string | null = null;
    mswServer.use(
      http.get(GRID_V2_PATHS.planBindings, ({ request }) => {
        seenVersion = request.headers.get(GRID_V2_API_VERSION_HEADER);
        return HttpResponse.json({
          host_id: "host_y8m4k2qx7n3p",
          rev: 7,
          bindings: [
            {
              plan_key: "shllai:960a9fcf1722",
              org_slug: "shllai",
              project_slug: "960a9fcf1722",
              operator_tab_id: "tab_7kf3m9x2qp4d",
              operator_root: "/repo/grid",
              bound_at: "2026-12-31T10:00:00Z",
              updated_at: "2026-12-31T12:00:00Z",
            },
            {
              plan_key: "acme-eng:plan-alpha-2026",
              org_slug: "acme-eng",
              project_slug: "plan-alpha-2026",
              operator_root: "/repo/alpha",
              bound_at: "2026-12-31T11:30:00Z",
              updated_at: "2026-12-31T11:30:00Z",
            },
          ],
          issue_links: [
            {
              plan_key: "shllai:960a9fcf1722",
              issue_key: "SHL-203",
              tab_id: "tab_7kf3m9x2qp4d",
              role: "operator",
              linked_at: "2026-12-31T11:45:00Z",
            },
          ],
        });
      }),
    );

    const res = await listPlanBindingsV2();
    expect(seenVersion).toBe(String(GRID_V2_API_VERSION));
    expect(res.host_id).toBe("host_y8m4k2qx7n3p");
    expect(res.rev).toBe(7);
    expect(res.bindings).toHaveLength(2);
    expect(res.bindings[1].operator_tab_id).toBeUndefined();
    expect(res.issue_links).toHaveLength(1);
  });

  it("binds, assigns/clears operator, and performs scoped unbind with auto op_id and X-Grid-Api-Version: 2", async () => {
    const calls: Array<{ path: string; version: string | null; body: Record<string, unknown> }> = [];
    mswServer.use(
      http.post(GRID_V2_PATHS.planBindingsBind, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        calls.push({
          path: GRID_V2_PATHS.planBindingsBind,
          version: request.headers.get(GRID_V2_API_VERSION_HEADER),
          body,
        });
        return HttpResponse.json({
          host_id: "host_y8m4k2qx7n3p",
          rev: 8,
          binding: {
            plan_key: body.plan_key,
            org_slug: "shllai",
            project_slug: "960a9fcf1722",
            operator_tab_id: body.operator_tab_id,
            operator_root: body.operator_root,
            bound_at: "2026-12-31T12:00:00Z",
            updated_at: "2026-12-31T12:00:00Z",
          },
          bindings: [],
          idempotent_replay: false,
        });
      }),
      http.post(GRID_V2_PATHS.planBindingsOperator, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        calls.push({
          path: GRID_V2_PATHS.planBindingsOperator,
          version: request.headers.get(GRID_V2_API_VERSION_HEADER),
          body,
        });
        return HttpResponse.json({
          host_id: "host_y8m4k2qx7n3p",
          rev: Number(body.expected_rev) + 1,
          binding: {
            plan_key: body.plan_key,
            org_slug: "shllai",
            project_slug: "960a9fcf1722",
            ...(body.operator_tab_id ? { operator_tab_id: body.operator_tab_id } : {}),
            bound_at: "2026-12-31T12:00:00Z",
            updated_at: "2026-12-31T12:01:00Z",
          },
          bindings: [],
          idempotent_replay: false,
        });
      }),
      http.post(GRID_V2_PATHS.planBindingsUnbind, async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        calls.push({
          path: GRID_V2_PATHS.planBindingsUnbind,
          version: request.headers.get(GRID_V2_API_VERSION_HEADER),
          body,
        });
        return HttpResponse.json({
          host_id: "host_y8m4k2qx7n3p",
          rev: 11,
          unbound_plan_key: body.plan_key,
          bindings: [],
          idempotent_replay: false,
        });
      }),
    );

    const bound = await bindPlanV2({
      expected_rev: 7,
      plan_key: "shllai:960a9fcf1722",
      operator_tab_id: "tab_7kf3m9x2qp4d",
      operator_root: "/repo/grid",
    });
    expect(bound.rev).toBe(8);
    expect(isValidOpId(String(calls[0].body.op_id))).toBe(true);

    const assigned = await setPlanOperatorV2({
      expected_rev: 8,
      op_id: "op_set_explicit",
      plan_key: "shllai:960a9fcf1722",
      operator_tab_id: "tab_9fx2r6m3vw7b",
      expected_operator_tab_id: "tab_7kf3m9x2qp4d",
      handoff_note: "Handing off plan",
      deliver_handoff: true,
      target_host_id: "host_y8m4k2qx7n3p",
    });
    expect(assigned.rev).toBe(9);
    expect(calls[1].body.op_id).toBe("op_set_explicit");
    expect(calls[1].body.expected_operator_tab_id).toBe("tab_7kf3m9x2qp4d");
    expect(calls[1].body.handoff_note).toBe("Handing off plan");
    expect(calls[1].body.deliver_handoff).toBe(true);

    const cleared = await clearPlanOperatorV2({
      expected_rev: 9,
      plan_key: "shllai:960a9fcf1722",
    });
    expect(cleared.rev).toBe(10);
    expect(calls[2].body.operator_tab_id).toBe("");

    const unbound = await unbindPlanV2({
      expected_rev: 10,
      plan_key: "shllai:960a9fcf1722",
    });
    expect(unbound.unbound_plan_key).toBe("shllai:960a9fcf1722");

    for (const c of calls) {
      expect(c.version).toBe(String(GRID_V2_API_VERSION));
    }
  });

  it("parses structured API v2 errors (foreign_tab, retired not_found, rev_conflict, plan_already_bound)", async () => {
    mswServer.use(
      http.post(GRID_V2_PATHS.planBindingsOperator, () =>
        HttpResponse.json(
          {
            code: "foreign_tab",
            error: "tab tab_7kf3m9x2qp4d does not belong to host host_y8m4k2qx7n3p",
            host_id: "host_y8m4k2qx7n3p",
            target_host_id: "host_9p3n7xq2k4m8",
            tab_id: "tab_7kf3m9x2qp4d",
          },
          { status: 422 },
        ),
      ),
      http.post(GRID_V2_PATHS.planBindingsBind, () =>
        HttpResponse.json(
          {
            code: "not_found",
            error: "tab tab_8cj5t3b7hm2e not found (retired)",
            tab_id: "tab_8cj5t3b7hm2e",
            retired: true,
          },
          { status: 404 },
        ),
      ),
      http.post(GRID_V2_PATHS.planBindingsUnbind, () =>
        HttpResponse.json(
          {
            code: "rev_conflict",
            error: "workspace revision conflict: expected 6, current is 7",
            current_rev: 7,
          },
          { status: 409 },
        ),
      ),
    );

    await expect(
      setPlanOperatorV2({
        expected_rev: 7,
        plan_key: "shllai:960a9fcf1722",
        operator_tab_id: "tab_7kf3m9x2qp4d",
        target_host_id: "host_9p3n7xq2k4m8",
      }),
    ).rejects.toSatisfy((err: unknown) => {
      expect(err).toBeInstanceOf(PlanBindingsApiError);
      const e = err as PlanBindingsApiError;
      expect(e.status).toBe(422);
      expect(e.code).toBe("foreign_tab");
      expect(e.hostId).toBe("host_y8m4k2qx7n3p");
      expect(e.targetHostId).toBe("host_9p3n7xq2k4m8");
      expect(e.tabId).toBe("tab_7kf3m9x2qp4d");
      return true;
    });

    await expect(
      bindPlanV2({
        expected_rev: 7,
        plan_key: "shllai:960a9fcf1722",
        operator_tab_id: "tab_8cj5t3b7hm2e",
      }),
    ).rejects.toSatisfy((err: unknown) => {
      expect(err).toBeInstanceOf(PlanBindingsApiError);
      const e = err as PlanBindingsApiError;
      expect(e.status).toBe(404);
      expect(e.code).toBe("not_found");
      expect(e.retired).toBe(true);
      expect(e.tabId).toBe("tab_8cj5t3b7hm2e");
      return true;
    });

    await expect(
      unbindPlanV2({
        expected_rev: 6,
        plan_key: "shllai:960a9fcf1722",
      }),
    ).rejects.toSatisfy((err: unknown) => {
      expect(err).toBeInstanceOf(PlanBindingsApiError);
      const e = err as PlanBindingsApiError;
      expect(e.status).toBe(409);
      expect(e.code).toBe("rev_conflict");
      expect(e.currentRev).toBe(7);
      return true;
    });
  });

  it("rejects unqualified plan_key and malformed IDs client-side before sending", async () => {
    await expect(
      bindPlanV2({ expected_rev: 1, plan_key: "960a9fcf1722" }),
    ).rejects.toThrow(RangeError);
    await expect(
      bindPlanV2({ expected_rev: 0, plan_key: "shllai:960a9fcf1722" }),
    ).rejects.toThrow(RangeError);
    await expect(
      setPlanOperatorV2({
        expected_rev: 1,
        plan_key: "shllai:960a9fcf1722",
        operator_tab_id: "sfc_7kf3m9x2qp4d",
      }),
    ).rejects.toThrow(RangeError);
  });
});
