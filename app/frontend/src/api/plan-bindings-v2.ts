/**
 * Grid Pages API v2 multi-plan host binding client methods.
 *
 * Targets the four API v2 plan-binding routes using qualified <org>:<project>
 * plan keys, optional opaque tab_<12> Operator Tabs, CAS expected_rev,
 * idempotent op_id, and X-Grid-Api-Version: 2.
 */

import {
  getActiveHostConnection,
  hostFetch,
  type HostConnection,
} from "@/lib/host-connection";
import {
  GRID_V2_API_VERSION,
  GRID_V2_API_VERSION_HEADER,
  GRID_V2_PATHS,
  isValidHostId,
  isValidOpId,
  isValidPlanKey,
  isValidTabId,
  type BindPlanReqV2,
  type GridV2ApiError,
  type GridV2ErrorCode,
  type ListPlanBindingsRespV2,
  type PlanBindingMutationRespV2,
  type SetPlanOperatorReqV2,
  type UnbindPlanReqV2,
  type UnbindPlanRespV2,
} from "@/types/grid-v2";

export class PlanBindingsApiError extends Error {
  public readonly status: number;
  public readonly code?: GridV2ErrorCode;
  public readonly currentRev?: number;
  public readonly hostId?: string;
  public readonly targetHostId?: string;
  public readonly opId?: string;
  public readonly tabId?: string;
  public readonly planKey?: string;
  public readonly retired?: boolean;
  public readonly apiError?: GridV2ApiError;

  constructor(message: string, status: number, apiError?: GridV2ApiError) {
    super(message);
    this.name = "PlanBindingsApiError";
    this.status = status;
    this.apiError = apiError;
    this.code = apiError?.code;
    this.currentRev = apiError?.current_rev;
    this.hostId = apiError?.host_id;
    this.targetHostId = apiError?.target_host_id;
    this.opId = apiError?.op_id;
    this.tabId = apiError?.tab_id;
    this.planKey = apiError?.plan_key;
    this.retired = apiError?.retired;
  }
}

export function newPlanBindingOpId(): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
    return `op_${crypto.randomUUID().replace(/-/g, "")}`;
  }
  return `op_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 10)}`;
}

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

async function parseV2ErrorAndThrow(res: Response): Promise<never> {
  const raw: unknown = await res.json().catch(() => null);
  let message = `Plan bindings request failed (${res.status})`;
  let apiError: GridV2ApiError | undefined;

  if (isObject(raw)) {
    if (typeof raw.error === "string" && raw.error.length > 0) {
      message = raw.error;
    }
    if (typeof raw.code === "string") {
      apiError = raw as unknown as GridV2ApiError;
    }
  }
  throw new PlanBindingsApiError(message, res.status, apiError);
}

function v2Headers(withJsonBody: boolean): Record<string, string> {
  const headers: Record<string, string> = {
    Accept: "application/json",
    [GRID_V2_API_VERSION_HEADER]: String(GRID_V2_API_VERSION),
  };
  if (withJsonBody) {
    headers["Content-Type"] = "application/json";
  }
  return headers;
}

function assertValidMutationBase(expectedRev: number, opId?: string): void {
  if (!Number.isInteger(expectedRev) || expectedRev < 1) {
    throw new RangeError(`expected_rev must be an integer >= 1 (got ${String(expectedRev)})`);
  }
  if (opId !== undefined && opId !== "" && !isValidOpId(opId)) {
    throw new RangeError(`invalid op_id ${JSON.stringify(opId)}`);
  }
}

/**
 * Enumerates all host plan_bindings and plan-scoped plan_issue_links via
 * GET /api/grid/plan-bindings.
 */
export async function listPlanBindingsV2(
  conn?: HostConnection,
): Promise<ListPlanBindingsRespV2> {
  const res = await hostFetch(
    GRID_V2_PATHS.planBindings,
    {
      method: "GET",
      headers: v2Headers(false),
    },
    conn ?? getActiveHostConnection(),
  );
  if (!res.ok) await parseV2ErrorAndThrow(res);
  return res.json() as Promise<ListPlanBindingsRespV2>;
}

/**
 * Binds a qualified plan_key (<org_slug>:<project_slug>) to the target host
 * with an optional opaque Operator Tab and operator_root via
 * POST /api/grid/plan-bindings/bind.
 */
export async function bindPlanV2(
  req: BindPlanReqV2,
  conn?: HostConnection,
): Promise<PlanBindingMutationRespV2> {
  assertValidMutationBase(req.expected_rev, req.op_id);
  if (!isValidPlanKey(req.plan_key)) {
    throw new RangeError(`invalid qualified plan_key ${JSON.stringify(req.plan_key)}`);
  }
  if (req.operator_tab_id !== undefined && req.operator_tab_id !== "" && !isValidTabId(req.operator_tab_id)) {
    throw new RangeError(`invalid operator_tab_id ${JSON.stringify(req.operator_tab_id)}`);
  }

  const payload: BindPlanReqV2 = {
    ...req,
    op_id: req.op_id && req.op_id.length > 0 ? req.op_id : newPlanBindingOpId(),
  };
  const res = await hostFetch(
    GRID_V2_PATHS.planBindingsBind,
    {
      method: "POST",
      headers: v2Headers(true),
      body: JSON.stringify(payload),
    },
    conn ?? getActiveHostConnection(),
  );
  if (!res.ok) await parseV2ErrorAndThrow(res);
  return res.json() as Promise<PlanBindingMutationRespV2>;
}

/**
 * Removes a single qualified plan_key binding and its plan-scoped issue links
 * from the target host via POST /api/grid/plan-bindings/unbind while leaving
 * sibling plans and Tabs intact.
 */
export async function unbindPlanV2(
  req: UnbindPlanReqV2,
  conn?: HostConnection,
): Promise<UnbindPlanRespV2> {
  assertValidMutationBase(req.expected_rev, req.op_id);
  if (!isValidPlanKey(req.plan_key)) {
    throw new RangeError(`invalid qualified plan_key ${JSON.stringify(req.plan_key)}`);
  }

  const payload: UnbindPlanReqV2 = {
    ...req,
    op_id: req.op_id && req.op_id.length > 0 ? req.op_id : newPlanBindingOpId(),
  };
  const res = await hostFetch(
    GRID_V2_PATHS.planBindingsUnbind,
    {
      method: "POST",
      headers: v2Headers(true),
      body: JSON.stringify(payload),
    },
    conn ?? getActiveHostConnection(),
  );
  if (!res.ok) await parseV2ErrorAndThrow(res);
  return res.json() as Promise<UnbindPlanRespV2>;
}

/**
 * Assigns an opaque Tab ID (or clears it when operator_tab_id === "") as
 * Operator Tab for an existing plan binding via
 * POST /api/grid/plan-bindings/operator.
 */
export async function setPlanOperatorV2(
  req: SetPlanOperatorReqV2,
  conn?: HostConnection,
): Promise<PlanBindingMutationRespV2> {
  assertValidMutationBase(req.expected_rev, req.op_id);
  if (!isValidPlanKey(req.plan_key)) {
    throw new RangeError(`invalid qualified plan_key ${JSON.stringify(req.plan_key)}`);
  }
  if (req.operator_tab_id !== "" && !isValidTabId(req.operator_tab_id)) {
    throw new RangeError(`invalid operator_tab_id ${JSON.stringify(req.operator_tab_id)}`);
  }
  if (req.expected_operator_tab_id !== undefined && req.expected_operator_tab_id !== "" && !isValidTabId(req.expected_operator_tab_id)) {
    throw new RangeError(`invalid expected_operator_tab_id ${JSON.stringify(req.expected_operator_tab_id)}`);
  }
  if (req.target_host_id !== undefined && req.target_host_id !== "" && !isValidHostId(req.target_host_id)) {
    throw new RangeError(`invalid target_host_id ${JSON.stringify(req.target_host_id)}`);
  }

  const payload: SetPlanOperatorReqV2 = {
    ...req,
    op_id: req.op_id && req.op_id.length > 0 ? req.op_id : newPlanBindingOpId(),
  };
  const res = await hostFetch(
    GRID_V2_PATHS.planBindingsOperator,
    {
      method: "POST",
      headers: v2Headers(true),
      body: JSON.stringify(payload),
    },
    conn ?? getActiveHostConnection(),
  );
  if (!res.ok) await parseV2ErrorAndThrow(res);
  return res.json() as Promise<PlanBindingMutationRespV2>;
}

/**
 * Clears operator_tab_id ("") for a bound plan while preserving the binding.
 */
export function clearPlanOperatorV2(
  req: Omit<SetPlanOperatorReqV2, "operator_tab_id">,
  conn?: HostConnection,
): Promise<PlanBindingMutationRespV2> {
  return setPlanOperatorV2({ ...req, operator_tab_id: "" }, conn);
}
