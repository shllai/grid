/**
 * Grid Pages API v2 non-plan HTTP client (`SHL-205`).
 *
 * Clean-break client built strictly against `app/frontend/src/types/grid-v2.ts`
 * and `configs/fixtures/grid-v2/`:
 * - Always sends `X-Grid-Api-Version: 2` on non-health `/api/*` requests.
 * - Accepts an explicit `HostConnection` per call so multi-host consumers stay
 *   strictly host-isolated.
 * - Validates public IDs (`pg_<12>`, `tab_<12>`, `op_...`) client-side and
 *   never accepts internal `pane_<ULID>` IDs in any public operation.
 * - Intentionally omits plan-binding client methods (`/api/grid/plan-bindings*`),
 *   which belong to the plan PR (`SHL-203`).
 */

import {
  getActiveHostConnection,
  hostFetch,
  type HostConnection,
} from "@/lib/host-connection";
import {
  GRID_V2_API_VERSION,
  GRID_V2_API_VERSION_HEADER,
  GRID_V2_ERROR_STATUS,
  GRID_V2_PATHS,
  GRID_V2_PREFIX_OP,
  checkApiVersionV2Compatibility,
  isValidHostId,
  isValidOpId,
  isValidPageId,
  isValidTabId,
  type ApiV2CompatibilityResult,
  type ClosePageReqV2,
  type ClosePageRespV2,
  type CloseTabReqV2,
  type CloseTabRespV2,
  type CreatePageReqV2,
  type CreatePageRespV2,
  type CreateTabReqV2,
  type GridV2ApiError,
  type GridV2ErrorCode,
  type HealthApiVersionV2,
  type MoveTabReqV2,
  type MoveTabRespV2,
  type NewTabSpec,
  type OpLookupRespV2,
  type PageMutationRespV2,
  type ReconciledTabV2,
  type ReconciledWorkspaceV2,
  type ReorderPagesReqV2,
  type ResolvedTabV2,
  type RespawnTabReqV2,
  type RespawnTabsBatchReqV2,
  type RespawnTabsBatchRespV2,
  type SelectReqV2,
  type SetHostOperatorReqV2,
  type SetHostOperatorRespV2,
  type SetSplitWeightsReqV2,
  type SplitDir,
  type SplitSide,
  type SplitTabReqV2,
  type TabMutationRespV2,
  type UpdatePageReqV2,
  type UpdateTabReqV2,
  type UpdateWorkspaceReqV2,
  type WorkspaceMutationRespV2,
} from "@/types/grid-v2";

const ULID_ALPHABET = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";

export interface GridV2HealthResponse {
  status: string;
  host_id?: string;
  hostname?: string;
  os?: string;
  version?: string;
  server_mode?: string;
  canonical_url?: string;
  api?: HealthApiVersionV2;
  host?: {
    id?: string;
    hostname?: string;
    os?: string;
    arch?: string;
    instance_name?: string;
    instance_color?: string;
    canonical_url?: string;
  };
}

export interface GridV2TerminalListItem {
  tab_id: string;
  page_id: string;
  title: string;
  canonical_url?: string;
  terminal: NonNullable<ReconciledTabV2["terminal"]>;
}

export interface GridV2TerminalsListResp {
  host_id: string;
  rev: number;
  terminals: GridV2TerminalListItem[];
}

export interface GridV2TerminalCaptureReq {
  tab_id: string;
  lines?: number;
}

export interface GridV2TerminalCaptureResp {
  tab_id: string;
  output: string;
  cols?: number;
  rows?: number;
}

export interface GridV2TerminalSendReq {
  tab_id: string;
  text?: string;
  keys?: string[];
  enter?: boolean;
}

export interface GridV2TerminalSendResp {
  tab_id: string;
  ok: boolean;
}

export interface GridV2TerminalAwaitReq {
  tab_id: string;
  pattern?: string;
  timeout_ms?: number;
}

export interface GridV2TerminalAwaitResp {
  tab_id: string;
  matched: boolean;
  output?: string;
}

export interface GridV2TerminalKillReq {
  tab_id: string;
  signal?: string;
}

export interface GridV2TerminalKillResp {
  tab_id: string;
  ok: boolean;
}

export interface GridV2TabUploadResp {
  ok: boolean;
  path: string;
}

const KNOWN_ERROR_CODES = new Set<string>(Object.keys(GRID_V2_ERROR_STATUS));

function isKnownErrorCode(value: unknown): value is GridV2ErrorCode {
  return typeof value === "string" && KNOWN_ERROR_CODES.has(value);
}

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

export class GridV2ClientError extends Error {
  public readonly status: number;
  public readonly code: GridV2ErrorCode | "unknown_error";
  public readonly currentRev?: number;
  public readonly api?: HealthApiVersionV2;
  public readonly clientApiVersion?: number;
  public readonly storedSchemaVersion?: number;
  public readonly supportedSchemaVersion?: number;
  public readonly hostId?: string;
  public readonly targetHostId?: string;
  public readonly opId?: string;
  public readonly tabId?: string;
  public readonly planKey?: string;
  public readonly path?: string;
  public readonly retired?: boolean;

  constructor(status: number, envelope: Partial<GridV2ApiError> & { error: string }) {
    super(envelope.error);
    this.name = "GridV2ClientError";
    this.status = status;
    this.code = isKnownErrorCode(envelope.code) ? envelope.code : "unknown_error";
    this.currentRev = envelope.current_rev;
    this.api = envelope.api;
    this.clientApiVersion = envelope.client_api_version;
    this.storedSchemaVersion = envelope.stored_schema_version;
    this.supportedSchemaVersion = envelope.supported_schema_version;
    this.hostId = envelope.host_id;
    this.targetHostId = envelope.target_host_id;
    this.opId = envelope.op_id;
    this.tabId = envelope.tab_id;
    this.planKey = envelope.plan_key;
    this.path = envelope.path;
    this.retired = envelope.retired;
  }

  isRevConflict(): boolean {
    return this.code === "rev_conflict";
  }

  isActiveWorkConfirmationRequired(): boolean {
    return this.code === "active_work_confirmation_required";
  }

  isCrossHostMoveForbidden(): boolean {
    return this.code === "cross_host_move_forbidden";
  }

  isVersionIncompatible(): boolean {
    return (
      this.code === "incompatible_api_version" ||
      this.code === "incompatible_schema_version" ||
      this.code === "invalid_api_version"
    );
  }

  isStoreCorrupt(): boolean {
    return this.code === "store_corrupt";
  }

  isRetiredTab(): boolean {
    return this.code === "not_found" && this.retired === true;
  }
}

/**
 * Generate a valid `op_<ULID>` idempotency key conforming to `isValidOpId`.
 */
export function newGridV2OpId(nowMs: number = Date.now()): string {
  let ts = Math.max(0, Math.floor(nowMs));
  const timeChars = new Array<string>(10);
  for (let i = 9; i >= 0; i--) {
    timeChars[i] = ULID_ALPHABET[ts % 32];
    ts = Math.floor(ts / 32);
  }

  const randBytes = new Uint8Array(16);
  if (typeof crypto !== "undefined" && typeof crypto.getRandomValues === "function") {
    crypto.getRandomValues(randBytes);
  } else {
    for (let i = 0; i < randBytes.length; i++) {
      randBytes[i] = Math.floor(Math.random() * 256);
    }
  }
  const randChars = new Array<string>(16);
  for (let i = 0; i < 16; i++) {
    randChars[i] = ULID_ALPHABET[randBytes[i] & 31];
  }
  return `${GRID_V2_PREFIX_OP}${timeChars.join("")}${randChars.join("")}`;
}

function assertPageId(pageId: string): void {
  if (!isValidPageId(pageId)) {
    throw new GridV2ClientError(400, {
      code: "invalid_request",
      error: `invalid page_id "${pageId}" (expected pg_<12>)`,
    });
  }
}

function assertTabId(tabId: string): void {
  if (!isValidTabId(tabId)) {
    throw new GridV2ClientError(400, {
      code: "invalid_request",
      error: `invalid tab_id "${tabId}" (expected tab_<12>; pane IDs are strictly internal)`,
    });
  }
}

function assertOpId(opId: string): void {
  if (!isValidOpId(opId)) {
    throw new GridV2ClientError(400, {
      code: "invalid_request",
      error: `invalid op_id "${opId}"`,
    });
  }
}

function parseHealthApiVersion(raw: unknown): HealthApiVersionV2 | undefined {
  if (!isObject(raw)) return undefined;
  if (
    typeof raw.current === "number" &&
    typeof raw.min === "number" &&
    typeof raw.max === "number" &&
    typeof raw.header === "string"
  ) {
    return {
      current: raw.current,
      min: raw.min,
      max: raw.max,
      header: raw.header,
    };
  }
  return undefined;
}

async function parseV2ErrorAndThrow(res: Response): Promise<never> {
  const raw: unknown = await res.json().catch(() => null);
  const envelope: Partial<GridV2ApiError> & { error: string } = {
    error: `Grid API v2 request failed (${res.status})`,
  };
  if (isObject(raw)) {
    if (typeof raw.error === "string" && raw.error.length > 0) envelope.error = raw.error;
    if (isKnownErrorCode(raw.code)) envelope.code = raw.code;
    if (typeof raw.current_rev === "number") envelope.current_rev = raw.current_rev;
    const api = parseHealthApiVersion(raw.api);
    if (api) envelope.api = api;
    if (typeof raw.client_api_version === "number") {
      envelope.client_api_version = raw.client_api_version;
    }
    if (typeof raw.stored_schema_version === "number") {
      envelope.stored_schema_version = raw.stored_schema_version;
    }
    if (typeof raw.supported_schema_version === "number") {
      envelope.supported_schema_version = raw.supported_schema_version;
    }
    if (typeof raw.host_id === "string") envelope.host_id = raw.host_id;
    if (typeof raw.target_host_id === "string") envelope.target_host_id = raw.target_host_id;
    if (typeof raw.op_id === "string") envelope.op_id = raw.op_id;
    if (typeof raw.tab_id === "string") envelope.tab_id = raw.tab_id;
    if (typeof raw.plan_key === "string") envelope.plan_key = raw.plan_key;
    if (typeof raw.path === "string") envelope.path = raw.path;
    if (typeof raw.retired === "boolean") envelope.retired = raw.retired;
  }
  throw new GridV2ClientError(res.status, envelope);
}

function v2Headers(includeContentType: boolean): Record<string, string> {
  return includeContentType
    ? {
        "Content-Type": "application/json",
        [GRID_V2_API_VERSION_HEADER]: String(GRID_V2_API_VERSION),
      }
    : {
        [GRID_V2_API_VERSION_HEADER]: String(GRID_V2_API_VERSION),
      };
}

async function v2Get<T>(
  path: string,
  conn?: HostConnection,
  opts?: { exemptVersionHeader?: boolean },
): Promise<T> {
  const res = await hostFetch(
    path,
    {
      method: "GET",
      ...(opts?.exemptVersionHeader ? {} : { headers: v2Headers(false) }),
    },
    conn ?? getActiveHostConnection(),
  );
  if (!res.ok) await parseV2ErrorAndThrow(res);
  return res.json() as Promise<T>;
}

async function v2Post<T, B extends { op_id?: string }>(
  path: string,
  body: B,
  conn?: HostConnection,
): Promise<T> {
  const opId = body.op_id !== undefined ? body.op_id : newGridV2OpId();
  assertOpId(opId);
  const payload = body.op_id !== undefined ? body : { ...body, op_id: opId };
  const res = await hostFetch(
    path,
    {
      method: "POST",
      headers: v2Headers(true),
      body: JSON.stringify(payload),
    },
    conn ?? getActiveHostConnection(),
  );
  if (!res.ok) await parseV2ErrorAndThrow(res);
  return res.json() as Promise<T>;
}

async function v2PostRaw<T, B>(path: string, body: B, conn?: HostConnection): Promise<T> {
  const res = await hostFetch(
    path,
    {
      method: "POST",
      headers: v2Headers(true),
      body: JSON.stringify(body),
    },
    conn ?? getActiveHostConnection(),
  );
  if (!res.ok) await parseV2ErrorAndThrow(res);
  return res.json() as Promise<T>;
}

// --- Health & Version Negotiation ---

export async function fetchGridV2Health(conn?: HostConnection): Promise<{
  health: GridV2HealthResponse;
  compatibility: ApiV2CompatibilityResult;
}> {
  const health = await v2Get<GridV2HealthResponse>(GRID_V2_PATHS.health, conn, {
    exemptVersionHeader: true,
  });
  return {
    health,
    compatibility: checkApiVersionV2Compatibility(health.api),
  };
}

// --- Singleton Host Workspace Operations ---

export async function fetchGridV2Workspace(
  conn?: HostConnection,
): Promise<ReconciledWorkspaceV2> {
  return v2Get<ReconciledWorkspaceV2>(GRID_V2_PATHS.workspace, conn);
}

export async function updateGridV2Workspace(
  req: UpdateWorkspaceReqV2,
  conn?: HostConnection,
): Promise<WorkspaceMutationRespV2> {
  return v2Post<WorkspaceMutationRespV2, UpdateWorkspaceReqV2>(
    GRID_V2_PATHS.workspaceUpdate,
    req,
    conn,
  );
}

export async function selectGridV2Workspace(
  req: SelectReqV2,
  conn?: HostConnection,
): Promise<WorkspaceMutationRespV2> {
  if (req.page_id !== undefined) assertPageId(req.page_id);
  if (req.tab_id !== undefined) assertTabId(req.tab_id);
  if (req.page_id === undefined && req.tab_id === undefined) {
    throw new GridV2ClientError(400, {
      code: "invalid_request",
      error: "select requires page_id or tab_id",
    });
  }
  return v2Post<WorkspaceMutationRespV2, SelectReqV2>(GRID_V2_PATHS.workspaceSelect, req, conn);
}

export async function setGridV2HostOperator(
  req: SetHostOperatorReqV2,
  conn?: HostConnection,
): Promise<SetHostOperatorRespV2> {
  if (!Number.isInteger(req.expected_rev) || req.expected_rev < 1) {
    throw new GridV2ClientError(400, {
      code: "invalid_request",
      error: `expected_rev must be >= 1 (got ${String(req.expected_rev)})`,
    });
  }
  if (req.operator_tab_id !== "") assertTabId(req.operator_tab_id);
  if (req.expected_operator_tab_id !== undefined && req.expected_operator_tab_id !== "") {
    assertTabId(req.expected_operator_tab_id);
  }
  if (req.target_host_id !== undefined && req.target_host_id !== "" && !isValidHostId(req.target_host_id)) {
    throw new GridV2ClientError(400, {
      code: "invalid_request",
      error: `invalid target_host_id "${req.target_host_id}"`,
    });
  }
  return v2Post<SetHostOperatorRespV2, SetHostOperatorReqV2>(
    GRID_V2_PATHS.workspaceOperator,
    req,
    conn,
  );
}

export async function resolveGridV2Target(
  target: string,
  conn?: HostConnection,
): Promise<ResolvedTabV2> {
  const trimmed = target.trim();
  if (!trimmed) {
    throw new GridV2ClientError(400, {
      code: "invalid_request",
      error: "resolve target is required",
    });
  }
  const q = new URLSearchParams({ target: trimmed });
  return v2Get<ResolvedTabV2>(`${GRID_V2_PATHS.resolve}?${q.toString()}`, conn);
}

export async function lookupGridV2Op(opId: string, conn?: HostConnection): Promise<OpLookupRespV2> {
  assertOpId(opId);
  return v2Get<OpLookupRespV2>(GRID_V2_PATHS.opLookup(opId), conn);
}

// --- Page Operations ---

export async function createGridV2Page(
  req: CreatePageReqV2,
  conn?: HostConnection,
): Promise<CreatePageRespV2> {
  return v2Post<CreatePageRespV2, CreatePageReqV2>(GRID_V2_PATHS.pages, req, conn);
}

export async function reorderGridV2Pages(
  req: ReorderPagesReqV2,
  conn?: HostConnection,
): Promise<WorkspaceMutationRespV2> {
  for (const pageId of req.page_order) {
    assertPageId(pageId);
  }
  return v2Post<WorkspaceMutationRespV2, ReorderPagesReqV2>(GRID_V2_PATHS.pagesOrder, req, conn);
}

export async function updateGridV2Page(
  pageId: string,
  req: UpdatePageReqV2,
  conn?: HostConnection,
): Promise<PageMutationRespV2> {
  assertPageId(pageId);
  return v2Post<PageMutationRespV2, UpdatePageReqV2>(GRID_V2_PATHS.pageUpdate(pageId), req, conn);
}

export async function setGridV2SplitWeights(
  pageId: string,
  req: SetSplitWeightsReqV2,
  conn?: HostConnection,
): Promise<PageMutationRespV2> {
  assertPageId(pageId);
  return v2Post<PageMutationRespV2, SetSplitWeightsReqV2>(
    GRID_V2_PATHS.pageLayoutWeights(pageId),
    req,
    conn,
  );
}

export async function closeGridV2Page(
  pageId: string,
  req: ClosePageReqV2,
  conn?: HostConnection,
): Promise<ClosePageRespV2> {
  assertPageId(pageId);
  return v2Post<ClosePageRespV2, ClosePageReqV2>(GRID_V2_PATHS.pageClose(pageId), req, conn);
}

// --- Tab Operations ---

function validatePlacement(req: CreateTabReqV2): void {
  const { placement } = req;
  if (placement.page_id !== undefined) assertPageId(placement.page_id);
  if (placement.anchor_tab_id !== undefined) assertTabId(placement.anchor_tab_id);
  if (
    (placement.mode === "top_left" || placement.mode === "focused") &&
    placement.page_id === undefined
  ) {
    throw new GridV2ClientError(400, {
      code: "invalid_request",
      error: `placement mode "${placement.mode}" requires page_id`,
    });
  }
  if (placement.mode === "tab_pane" && placement.anchor_tab_id === undefined) {
    throw new GridV2ClientError(400, {
      code: "invalid_request",
      error: 'placement mode "tab_pane" requires anchor_tab_id',
    });
  }
}

export async function createGridV2Tab(
  req: CreateTabReqV2,
  conn?: HostConnection,
): Promise<TabMutationRespV2> {
  validatePlacement(req);
  return v2Post<TabMutationRespV2, CreateTabReqV2>(GRID_V2_PATHS.tabs, req, conn);
}

/** Create a standalone Tab in a new solo Page (`placement.mode = "solo"`). */
export function createGridV2SoloTab(
  expectedRev: number,
  tab: NewTabSpec,
  opts?: { pageTitle?: string; focus?: boolean; opId?: string },
  conn?: HostConnection,
): Promise<TabMutationRespV2> {
  return createGridV2Tab(
    {
      expected_rev: expectedRev,
      ...(opts?.opId ? { op_id: opts.opId } : {}),
      placement: {
        mode: "solo",
        ...(opts?.pageTitle !== undefined ? { page_title: opts.pageTitle } : {}),
        ...(opts?.focus !== undefined ? { focus: opts.focus } : {}),
      },
      tab,
    },
    conn,
  );
}

/**
 * Create a Tab deterministically in the Page's top-left Pane (`placement.mode = "top_left"`).
 * Used by Page-row `+`, CLI, agents, and plan spawns so unrelated focus changes cannot redirect it.
 */
export function createGridV2TopLeftTab(
  expectedRev: number,
  pageId: string,
  tab: NewTabSpec,
  opts?: { index?: number; focus?: boolean; opId?: string },
  conn?: HostConnection,
): Promise<TabMutationRespV2> {
  return createGridV2Tab(
    {
      expected_rev: expectedRev,
      ...(opts?.opId ? { op_id: opts.opId } : {}),
      placement: {
        mode: "top_left",
        page_id: pageId,
        ...(opts?.index !== undefined ? { index: opts.index } : {}),
        ...(opts?.focus !== undefined ? { focus: opts.focus } : {}),
      },
      tab,
    },
    conn,
  );
}

/** Create a Tab in the Page's focused Pane with top-left fallback (`placement.mode = "focused"`). */
export function createGridV2FocusedTab(
  expectedRev: number,
  pageId: string,
  tab: NewTabSpec,
  opts?: { index?: number; focus?: boolean; opId?: string },
  conn?: HostConnection,
): Promise<TabMutationRespV2> {
  return createGridV2Tab(
    {
      expected_rev: expectedRev,
      ...(opts?.opId ? { op_id: opts.opId } : {}),
      placement: {
        mode: "focused",
        page_id: pageId,
        ...(opts?.index !== undefined ? { index: opts.index } : {}),
        ...(opts?.focus !== undefined ? { focus: opts.focus } : {}),
      },
      tab,
    },
    conn,
  );
}

/** Create a Tab alongside `anchorTabId` in the same Pane (`placement.mode = "tab_pane"`). */
export function createGridV2AnchorPaneTab(
  expectedRev: number,
  anchorTabId: string,
  tab: NewTabSpec,
  opts?: { index?: number; focus?: boolean; opId?: string },
  conn?: HostConnection,
): Promise<TabMutationRespV2> {
  return createGridV2Tab(
    {
      expected_rev: expectedRev,
      ...(opts?.opId ? { op_id: opts.opId } : {}),
      placement: {
        mode: "tab_pane",
        anchor_tab_id: anchorTabId,
        ...(opts?.index !== undefined ? { index: opts.index } : {}),
        ...(opts?.focus !== undefined ? { focus: opts.focus } : {}),
      },
      tab,
    },
    conn,
  );
}

export async function fetchGridV2Tab(
  tabId: string,
  conn?: HostConnection,
): Promise<ReconciledTabV2> {
  assertTabId(tabId);
  return v2Get<ReconciledTabV2>(GRID_V2_PATHS.tabGet(tabId), conn);
}

export async function updateGridV2Tab(
  tabId: string,
  req: UpdateTabReqV2,
  conn?: HostConnection,
): Promise<TabMutationRespV2> {
  assertTabId(tabId);
  return v2Post<TabMutationRespV2, UpdateTabReqV2>(GRID_V2_PATHS.tabUpdate(tabId), req, conn);
}

export async function splitGridV2Tab(
  tabId: string,
  req: SplitTabReqV2,
  conn?: HostConnection,
): Promise<TabMutationRespV2> {
  assertTabId(tabId);
  return v2Post<TabMutationRespV2, SplitTabReqV2>(GRID_V2_PATHS.tabSplit(tabId), req, conn);
}

export async function moveGridV2Tab(
  tabId: string,
  req: MoveTabReqV2,
  conn?: HostConnection,
): Promise<MoveTabRespV2> {
  assertTabId(tabId);
  const { target } = req;
  if (target.target_page_id !== undefined) assertPageId(target.target_page_id);
  if (target.target_tab_id !== undefined) assertTabId(target.target_tab_id);
  if (target.mode === "page_top_left" && !target.target_page_id) {
    throw new GridV2ClientError(400, {
      code: "invalid_request",
      error: 'move mode "page_top_left" requires target_page_id',
    });
  }
  if ((target.mode === "tab_pane" || target.mode === "split_tab") && !target.target_tab_id) {
    throw new GridV2ClientError(400, {
      code: "invalid_request",
      error: `move mode "${target.mode}" requires target_tab_id`,
    });
  }
  return v2Post<MoveTabRespV2, MoveTabReqV2>(GRID_V2_PATHS.tabMove(tabId), req, conn);
}

export async function closeGridV2Tab(
  tabId: string,
  req: CloseTabReqV2,
  conn?: HostConnection,
): Promise<CloseTabRespV2> {
  assertTabId(tabId);
  return v2Post<CloseTabRespV2, CloseTabReqV2>(GRID_V2_PATHS.tabClose(tabId), req, conn);
}

export async function respawnGridV2Tab(
  tabId: string,
  req: RespawnTabReqV2,
  conn?: HostConnection,
): Promise<TabMutationRespV2> {
  assertTabId(tabId);
  return v2Post<TabMutationRespV2, RespawnTabReqV2>(GRID_V2_PATHS.tabRespawn(tabId), req, conn);
}

export async function respawnGridV2TabsBatch(
  req: RespawnTabsBatchReqV2,
  conn?: HostConnection,
): Promise<RespawnTabsBatchRespV2> {
  if (!Array.isArray(req.tab_ids) || req.tab_ids.length === 0) {
    throw new GridV2ClientError(400, {
      code: "invalid_request",
      error: "respawn-batch requires at least one tab_id",
    });
  }
  for (const tabId of req.tab_ids) {
    assertTabId(tabId);
  }
  return v2Post<RespawnTabsBatchRespV2, RespawnTabsBatchReqV2>(
    GRID_V2_PATHS.tabsRespawnBatch,
    req,
    conn,
  );
}

export async function uploadGridV2TabFile(
  tabId: string,
  file: File,
  conn?: HostConnection,
): Promise<GridV2TabUploadResp> {
  assertTabId(tabId);
  const form = new FormData();
  form.append("file", file);
  const res = await hostFetch(
    GRID_V2_PATHS.tabUpload(tabId),
    {
      method: "POST",
      headers: v2Headers(false),
      body: form,
    },
    conn ?? getActiveHostConnection(),
  );
  if (!res.ok) await parseV2ErrorAndThrow(res);
  return res.json() as Promise<GridV2TabUploadResp>;
}

// --- Terminal Operations (strictly Tab-ID addressed) ---

export async function fetchGridV2Terminals(
  conn?: HostConnection,
): Promise<GridV2TerminalsListResp> {
  return v2Get<GridV2TerminalsListResp>(GRID_V2_PATHS.terminals, conn);
}

export async function captureGridV2Terminal(
  req: GridV2TerminalCaptureReq,
  conn?: HostConnection,
): Promise<GridV2TerminalCaptureResp> {
  assertTabId(req.tab_id);
  return v2PostRaw<GridV2TerminalCaptureResp, GridV2TerminalCaptureReq>(
    GRID_V2_PATHS.terminalsCapture,
    req,
    conn,
  );
}

export async function sendGridV2Terminal(
  req: GridV2TerminalSendReq,
  conn?: HostConnection,
): Promise<GridV2TerminalSendResp> {
  assertTabId(req.tab_id);
  return v2PostRaw<GridV2TerminalSendResp, GridV2TerminalSendReq>(
    GRID_V2_PATHS.terminalsSend,
    req,
    conn,
  );
}

export async function awaitGridV2Terminal(
  req: GridV2TerminalAwaitReq,
  conn?: HostConnection,
): Promise<GridV2TerminalAwaitResp> {
  assertTabId(req.tab_id);
  return v2PostRaw<GridV2TerminalAwaitResp, GridV2TerminalAwaitReq>(
    GRID_V2_PATHS.terminalsAwait,
    req,
    conn,
  );
}

export async function killGridV2Terminal(
  req: GridV2TerminalKillReq,
  conn?: HostConnection,
): Promise<GridV2TerminalKillResp> {
  assertTabId(req.tab_id);
  return v2PostRaw<GridV2TerminalKillResp, GridV2TerminalKillReq>(
    GRID_V2_PATHS.terminalsKill,
    req,
    conn,
  );
}

export type { SplitDir, SplitSide };
