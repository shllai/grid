/**
 * Shared Grid Pages API v2 contract types, route paths, ID/address validation,
 * layout helpers, and version negotiation for Grid.app (frontend).
 *
 * Mirrors `app/backend/internal/gridv2/` and is verified against the shared
 * cross-language fixtures under `configs/fixtures/grid-v2/`.
 *
 * Invariants:
 * - Public IDs are `host_`, `pg_`, `tab_` + 12 lowercase Crockford Base32 chars.
 * - Pane IDs (`pane_<ULID>`) are strictly internal to Page layout trees.
 * - The server is the single canonical Tab address formatter and returns
 *   `canonical_url` (omitted when the host has no registered HTTPS FQDN origin).
 * - SHL-187 owns browser/app navigation for `/tab_<id>`.
 */

export const GRID_V2_API_VERSION = 2;
export const GRID_V2_API_MIN = 2;
export const GRID_V2_API_MAX = 2;
export const GRID_V2_SCHEMA_VERSION = 3;
export const GRID_V2_API_VERSION_HEADER = "X-Grid-Api-Version";

export const GRID_V2_PUBLIC_ID_ALPHABET = "0123456789abcdefghjkmnpqrstvwxyz";
export const GRID_V2_PUBLIC_ID_BODY_LEN = 12;

export const GRID_V2_PREFIX_HOST = "host_";
export const GRID_V2_PREFIX_PAGE = "pg_";
export const GRID_V2_PREFIX_TAB = "tab_";
/** Strictly internal to Page layout trees — never a public address. */
export const GRID_V2_PREFIX_PANE = "pane_";
export const GRID_V2_PREFIX_OP = "op_";

// --- Closed Enums ---

export type PublicIdKind = "host" | "page" | "tab";

export type TabKind = "terminal" | "webview" | "plan" | "settings";

export type OperatorRoleV2 = "plan" | "host";

export type LayoutNodeType = "split" | "pane";

export type SplitDir = "h" | "v";

export type SplitSide = "before" | "after";

export type TabPlacementMode = "solo" | "top_left" | "focused" | "tab_pane";

export type TabMoveMode = "new_page" | "page_top_left" | "tab_pane" | "split_tab";

export type PlanViewportMode = "dag" | "list";

export type TerminalLiveState =
  | "live"
  | "exited"
  | "restorable"
  | "missing"
  | "daemon_unavailable";

export type BatchRespawnStatus = "respawned" | "skipped" | "error";

export function isRestorableTerminalState(state?: TerminalLiveState): boolean {
  switch (state) {
    case "exited":
    case "restorable":
    case "missing":
    case "daemon_unavailable":
      return true;
    default:
      return false;
  }
}

export type TabLiveState = "loading" | "ready" | "unreachable" | "blocked";

export type StoreHealth = "ok" | "corrupt";

export type DaemonEngineStatus =
  | "running"
  | "not_started"
  | "engine_lost"
  | "unreachable";

export type OpLookupStatus = "committed" | "in_flight" | "unknown";

export type GridV2ErrorCode =
  | "invalid_request"
  | "invalid_api_version"
  | "unauthorized"
  | "not_found"
  | "rev_conflict"
  | "idempotency_conflict"
  | "active_work_confirmation_required"
  | "plan_already_bound"
  | "stale_target"
  | "cross_host_move_forbidden"
  | "foreign_tab"
  | "incompatible_api_version"
  | "incompatible_schema_version"
  | "store_corrupt"
  | "id_reservation_exhausted"
  | "engine_unavailable";

export const GRID_V2_ERROR_STATUS: Readonly<Record<GridV2ErrorCode, number>> = {
  invalid_request: 400,
  invalid_api_version: 400,
  unauthorized: 401,
  not_found: 404,
  rev_conflict: 409,
  idempotency_conflict: 409,
  active_work_confirmation_required: 409,
  plan_already_bound: 409,
  stale_target: 409,
  cross_host_move_forbidden: 422,
  foreign_tab: 422,
  incompatible_api_version: 426,
  incompatible_schema_version: 426,
  store_corrupt: 500,
  id_reservation_exhausted: 500,
  engine_unavailable: 503,
};

// --- HTTP Paths ---

export const GRID_V2_PATHS = {
  health: "/api/health",
  workspace: "/api/grid/workspace",
  workspaceUpdate: "/api/grid/workspace/update",
  workspaceSelect: "/api/grid/workspace/select",
  workspaceOperator: "/api/grid/workspace/operator",
  resolve: "/api/grid/resolve",
  opLookup: (opId: string) => `/api/grid/ops/${encodeURIComponent(opId)}`,
  pages: "/api/grid/pages",
  pagesOrder: "/api/grid/pages/order",
  pageUpdate: (pageId: string) => `/api/grid/pages/${encodeURIComponent(pageId)}/update`,
  pageLayoutWeights: (pageId: string) => `/api/grid/pages/${encodeURIComponent(pageId)}/layout/weights`,
  pageClose: (pageId: string) => `/api/grid/pages/${encodeURIComponent(pageId)}/close`,
  tabs: "/api/grid/tabs",
  tabsRespawnBatch: "/api/grid/tabs/respawn-batch",
  tabGet: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}`,
  tabUpdate: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}/update`,
  tabSplit: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}/split`,
  tabMove: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}/move`,
  tabClose: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}/close`,
  tabRespawn: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}/respawn`,
  tabUpload: (tabId: string) => `/api/grid/tabs/${encodeURIComponent(tabId)}/upload`,
  terminals: "/api/grid/terminals",
  terminalsCapture: "/api/grid/terminals/capture",
  terminalsSend: "/api/grid/terminals/send",
  terminalsAwait: "/api/grid/terminals/await",
  terminalsKill: "/api/grid/terminals/kill",
  planBindings: "/api/grid/plan-bindings",
  planBindingsBind: "/api/grid/plan-bindings/bind",
  planBindingsUnbind: "/api/grid/plan-bindings/unbind",
  planBindingsOperator: "/api/grid/plan-bindings/operator",
} as const;

// --- API Version & Error Envelope ---

export interface HealthApiVersionV2 {
  current: number;
  min: number;
  max: number;
  header: string;
}

export interface GridV2ApiError {
  code: GridV2ErrorCode;
  error: string;
  current_rev?: number;
  api?: HealthApiVersionV2;
  client_api_version?: number;
  stored_schema_version?: number;
  supported_schema_version?: number;
  host_id?: string;
  target_host_id?: string;
  op_id?: string;
  tab_id?: string;
  plan_key?: string;
  path?: string;
  retired?: boolean;
}

// --- Domain Models ---

export interface LayoutSplitNode {
  type: "split";
  dir: SplitDir;
  weights: number[];
  children: LayoutNodeV2[];
}

/**
 * Internal layout-only leaf Pane node. `id` (`pane_<ULID>`) is never exposed as
 * a public user, agent, CLI, or MCP address.
 */
export interface LayoutPaneNode {
  type: "pane";
  id: string;
  active_tab_id: string;
  tab_ids: string[];
}

export type LayoutNodeV2 = LayoutSplitNode | LayoutPaneNode;

export interface TabNoteV2 {
  text: string;
  at: number;
}

export interface TerminalSpawnSpecV2 {
  cwd?: string;
  argv?: string[];
  env?: Record<string, string>;
  cols?: number;
  rows?: number;
}

export interface TerminalTabSpec {
  spawn?: TerminalSpawnSpecV2;
}

export interface WebviewTabSpec {
  url: string;
  present_root?: string;
}

export interface PlanTabViewport {
  mode?: PlanViewportMode;
  pan_x?: number;
  pan_y?: number;
  zoom?: number;
  filters?: Record<string, string>;
}

export interface PlanTabSpec {
  project_ref: string;
  viewport?: PlanTabViewport;
}

export interface SettingsTabSpec {
  section?: string;
}

export interface TabAddress {
  tab_id: string;
  canonical_url?: string;
}

export interface TabV2 {
  id: string;
  page_id: string;
  kind: TabKind;
  title: string;
  /** Server-formatted `https://<fqdn>[:port]/tab_<12>`; omitted when host has no registered HTTPS origin. */
  canonical_url?: string;
  terminal?: TerminalTabSpec;
  webview?: WebviewTabSpec;
  plan?: PlanTabSpec;
  settings?: SettingsTabSpec;
  tags?: string[];
  color?: string;
  marker?: string;
  flair?: string;
  note?: TabNoteV2;
  role?: string;
  owner?: string;
  agent_preset?: string;
  plan_key?: string;
  plan_issue?: string;
  created_at: string;
  updated_at: string;
}

export interface PageV2 {
  id: string;
  title: string;
  focused_pane_id?: string;
  focused_tab_id?: string;
  layout: LayoutNodeV2 | null;
  created_at: string;
  updated_at: string;
}

export interface PlanBinding {
  plan_key: string;
  org_slug: string;
  project_slug: string;
  operator_tab_id?: string;
  operator_root?: string;
  bound_at: string;
  updated_at: string;
}

export interface PlanIssueLink {
  plan_key: string;
  issue_key: string;
  tab_id: string;
  role?: string;
  linked_at: string;
}

export interface WorkspaceDocV2 {
  schema_version: number;
  host_id: string;
  rev: number;
  updated_at: string;
  name?: string;
  canonical_origin?: string;
  default_cwd?: string;
  agent_preset?: string;
  operator_root?: string;
  host_operator_tab_id?: string;
  selected_page_id?: string;
  page_order: string[];
  pages: Record<string, PageV2>;
  tabs: Record<string, TabV2>;
  plan_bindings: PlanBinding[];
}

export interface WorkspaceSelection {
  selected_page_id?: string;
  focused_tab_id?: string;
  visible_tab_ids: string[];
}

export interface ViewerSummaryV2 {
  client_id: string;
  target_tab_id: string;
  is_owner: boolean;
  priority: string;
  device?: string;
  peer?: string;
  connected_at: string;
  last_active_at: string;
}

export interface AgentStateSidecarV2 {
  pid?: number;
  state?: string;
  state_at?: number;
  agent_session?: string;
  agent_result?: string;
  agent_turn?: string;
  context_usage?: string;
  step_start?: string;
  updated_at?: number;
}

export interface DaemonHealthV2 {
  reachable: boolean;
  status?: DaemonEngineStatus;
  pid?: number;
  pid_alive?: boolean;
  socket_present?: boolean;
  spawn_mode?: string;
  unit?: string;
  error?: string;
}

export interface ResumableAgentV2 {
  agent: string;
  session_id: string;
  session_ref: string;
}

export interface ReconciledTerminalV2 {
  state: TerminalLiveState;
  cols?: number;
  rows?: number;
  title?: string;
  exit_code?: number;
  signal?: number;
  cwd?: string;
  last_cwd?: string;
  argv?: string[];
  shell_pid?: number;
  foreground_pid?: number;
  foreground_comm?: string;
  labels?: Record<string, string>;
  owner_connected?: boolean;
  subscriber_count?: number;
  viewers?: ViewerSummaryV2[];
  agent?: AgentStateSidecarV2;
  active_work?: boolean;
  restorable?: boolean;
  resumable_agent?: ResumableAgentV2;
}

export interface ReconciledTabV2 extends Omit<TabV2, "terminal"> {
  state?: TabLiveState;
  reason?: string;
  terminal?: ReconciledTerminalV2;
}

export interface ReconciledWorkspaceV2 {
  store_state: StoreHealth;
  error?: string;
  workspace?: WorkspaceDocV2;
  selection: WorkspaceSelection;
  tabs?: Record<string, ReconciledTabV2>;
  engine?: DaemonHealthV2;
  lost_terminal_count?: number;
}

export function isTabRestorable(rec?: ReconciledTabV2 | null): boolean {
  if (!rec || rec.kind !== "terminal" || !rec.terminal) return false;
  if (typeof rec.terminal.restorable === "boolean") return rec.terminal.restorable;
  return isRestorableTerminalState(rec.terminal.state);
}

export function countLostTerminals(data?: ReconciledWorkspaceV2 | null): number {
  if (!data) return 0;
  if (typeof data.lost_terminal_count === "number" && Number.isFinite(data.lost_terminal_count)) {
    return Math.max(0, data.lost_terminal_count);
  }
  if (!data.tabs) return 0;
  let count = 0;
  for (const rec of Object.values(data.tabs)) {
    if (isTabRestorable(rec)) count++;
  }
  return count;
}

export interface ResolvedTabV2 {
  host_id: string;
  page_id: string;
  tab_id: string;
  kind: TabKind;
  title: string;
  canonical_url?: string;
}

export interface TabBindingCleanupResult {
  cleared_host_operator?: boolean;
  cleared_operator_plan_keys?: string[];
  deleted_issue_links?: number;
}

// --- Mutation Requests & Responses ---

export interface NewTabSpec {
  kind: TabKind;
  title?: string;
  terminal?: TerminalTabSpec;
  webview?: WebviewTabSpec;
  plan?: PlanTabSpec;
  settings?: SettingsTabSpec;
  tags?: string[];
  color?: string;
  marker?: string;
  flair?: string;
  note?: TabNoteV2;
  role?: string;
  owner?: string;
  agent_preset?: string;
  plan_key?: string;
  plan_issue?: string;
}

export interface TabPlacement {
  mode: TabPlacementMode;
  page_id?: string;
  anchor_tab_id?: string;
  index?: number;
  page_title?: string;
  focus?: boolean;
}

export interface TabMoveTarget {
  mode: TabMoveMode;
  target_page_id?: string;
  target_tab_id?: string;
  index?: number;
  dir?: SplitDir;
  side?: SplitSide;
  ratio?: number;
  page_title?: string;
}

export interface UpdateWorkspaceReqV2 {
  expected_rev: number;
  op_id?: string;
  name?: string;
  default_cwd?: string;
  agent_preset?: string;
  operator_root?: string;
}

export interface WorkspaceMutationRespV2 {
  workspace: WorkspaceDocV2;
  selection: WorkspaceSelection;
  idempotent_replay: boolean;
}

export interface SelectReqV2 {
  expected_rev: number;
  op_id?: string;
  page_id?: string;
  tab_id?: string;
}

export interface OpLookupRespV2 {
  op_id: string;
  status: OpLookupStatus;
  rev?: number;
  result?: unknown;
  at?: string;
}

export interface CreatePageReqV2 {
  expected_rev: number;
  op_id?: string;
  title?: string;
  select?: boolean;
  tab: NewTabSpec;
}

export interface CreatePageRespV2 {
  workspace: WorkspaceDocV2;
  page: PageV2;
  tab: TabV2;
  selection: WorkspaceSelection;
  idempotent_replay: boolean;
}

export interface ReorderPagesReqV2 {
  expected_rev: number;
  op_id?: string;
  page_order: string[];
}

export interface UpdatePageReqV2 {
  expected_rev: number;
  op_id?: string;
  title?: string;
}

export interface PageMutationRespV2 {
  workspace: WorkspaceDocV2;
  page: PageV2;
  selection: WorkspaceSelection;
  idempotent_replay: boolean;
}

export interface SetSplitWeightsReqV2 {
  expected_rev: number;
  op_id?: string;
  path: number[];
  weights: number[];
}

export interface ClosePageReqV2 {
  expected_rev: number;
  op_id?: string;
  confirm_active_work?: boolean;
}

export interface ClosePageRespV2 {
  workspace: WorkspaceDocV2;
  closed_page_id: string;
  closed_tab_ids: string[];
  binding_cleanup: TabBindingCleanupResult;
  selection: WorkspaceSelection;
  idempotent_replay: boolean;
}

export interface CreateTabReqV2 {
  expected_rev: number;
  op_id?: string;
  placement: TabPlacement;
  tab: NewTabSpec;
}

export interface TabMutationRespV2 {
  workspace: WorkspaceDocV2;
  page: PageV2;
  tab: TabV2;
  selection: WorkspaceSelection;
  idempotent_replay: boolean;
}

export interface UpdateTabReqV2 {
  expected_rev: number;
  op_id?: string;
  title?: string;
  tags?: string[];
  color?: string;
  marker?: string;
  flair?: string;
  note?: TabNoteV2;
  clear_note?: boolean;
  webview_url?: string;
  viewport?: PlanTabViewport;
  section?: string;
}

export interface SplitTabReqV2 {
  expected_rev: number;
  op_id?: string;
  dir: SplitDir;
  side?: SplitSide;
  ratio?: number;
  focus?: boolean;
  tab: NewTabSpec;
}

export interface MoveTabReqV2 {
  expected_rev: number;
  op_id?: string;
  target_host_id?: string;
  target: TabMoveTarget;
  focus?: boolean;
}

export interface MoveTabRespV2 {
  workspace: WorkspaceDocV2;
  source_page_id: string;
  source_page_removed: boolean;
  target_page_id: string;
  tab: TabV2;
  selection: WorkspaceSelection;
  idempotent_replay: boolean;
}

export interface CloseTabReqV2 {
  expected_rev: number;
  op_id?: string;
  confirm_active_work?: boolean;
}

export interface CloseTabRespV2 {
  workspace: WorkspaceDocV2;
  closed_tab_id: string;
  closed_page_id?: string;
  binding_cleanup: TabBindingCleanupResult;
  selection: WorkspaceSelection;
  idempotent_replay: boolean;
}

export interface RespawnTabReqV2 {
  expected_rev: number;
  op_id?: string;
  cols?: number;
  rows?: number;
}

export interface RespawnTabsBatchReqV2 {
  expected_rev: number;
  op_id?: string;
  tab_ids: string[];
  resume_agents?: boolean;
  cols?: number;
  rows?: number;
}

export interface RespawnTabBatchResultV2 {
  tab_id: string;
  status: BatchRespawnStatus;
  reason?: string;
  error?: string;
  cwd?: string;
  resumed_agent?: ResumableAgentV2;
  resume_skipped?: string;
}

export interface RespawnTabsBatchRespV2 {
  workspace: WorkspaceDocV2;
  selection: WorkspaceSelection;
  results: RespawnTabBatchResultV2[];
  idempotent_replay: boolean;
}

export interface ListPlanBindingsRespV2 {
  host_id: string;
  rev: number;
  bindings: PlanBinding[];
  issue_links: PlanIssueLink[];
}

export interface BindPlanReqV2 {
  expected_rev: number;
  op_id?: string;
  plan_key: string;
  operator_tab_id?: string;
  operator_root?: string;
}

export interface UnbindPlanReqV2 {
  expected_rev: number;
  op_id?: string;
  plan_key: string;
}

export interface OperatorHandoffAttemptV2 {
  issue_key?: string;
  plan_key?: string;
  tab_id?: string;
  stage?: string;
  pr_number?: number;
  status?: string;
}

export interface OperatorHandoffSummaryV2 {
  role: OperatorRoleV2;
  plan_key?: string;
  from_tab_id?: string;
  from_tab_title?: string;
  to_tab_id?: string;
  to_tab_title?: string;
  bound_plans?: string[];
  active_attempts?: OperatorHandoffAttemptV2[];
  open_claims?: number;
  needs_you_count?: number;
  needs_you_keys?: string[];
  note?: string;
  text: string;
  delivered: boolean;
}

export interface SetHostOperatorReqV2 {
  expected_rev: number;
  op_id?: string;
  operator_tab_id: string;
  expected_operator_tab_id?: string;
  target_host_id?: string;
  handoff_note?: string;
  deliver_handoff?: boolean;
}

export interface SetHostOperatorRespV2 {
  workspace: WorkspaceDocV2;
  selection: WorkspaceSelection;
  previous_operator_tab_id?: string;
  handoff_summary?: OperatorHandoffSummaryV2;
  idempotent_replay: boolean;
}

export interface SetPlanOperatorReqV2 {
  expected_rev: number;
  op_id?: string;
  plan_key: string;
  operator_tab_id: string;
  expected_operator_tab_id?: string;
  target_host_id?: string;
  handoff_note?: string;
  deliver_handoff?: boolean;
}

export interface PlanBindingMutationRespV2 {
  host_id: string;
  rev: number;
  binding: PlanBinding;
  bindings: PlanBinding[];
  previous_operator_tab_id?: string;
  handoff_summary?: OperatorHandoffSummaryV2;
  idempotent_replay: boolean;
}

export interface UnbindPlanRespV2 {
  host_id: string;
  rev: number;
  unbound_plan_key: string;
  bindings: PlanBinding[];
  idempotent_replay: boolean;
}

// --- Pure Contract Validators & Layout Helpers ---

const HOST_ID_RE = /^host_[0123456789abcdefghjkmnpqrstvwxyz]{12}$/;
const PAGE_ID_RE = /^pg_[0123456789abcdefghjkmnpqrstvwxyz]{12}$/;
const TAB_ID_RE = /^tab_[0123456789abcdefghjkmnpqrstvwxyz]{12}$/;
const PANE_ID_RE = /^pane_[0-7][0123456789ABCDEFGHJKMNPQRSTVWXYZ]{25}$/;
const OP_ID_RE = /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/;
const ORG_SLUG_RE = /^[a-z0-9][a-z0-9-]{0,62}$/;
const PROJECT_SLUG_RE = /^[A-Za-z0-9-]{1,64}$/;
const IPV4_RE = /^\d{1,3}(\.\d{1,3}){3}$/;
const DNS_LABEL_RE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;
const ALL_DIGITS_RE = /^\d+$/;

function hasUnsafePathOrControl(s: string): boolean {
  if (s.includes("..") || s.includes("/") || s.includes("\\") || s.includes("\0")) {
    return true;
  }
  for (let i = 0; i < s.length; i++) {
    const code = s.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) return true;
  }
  return false;
}

export function isValidHostId(id: string): boolean {
  return !hasUnsafePathOrControl(id) && HOST_ID_RE.test(id);
}

export function isValidPageId(id: string): boolean {
  return !hasUnsafePathOrControl(id) && PAGE_ID_RE.test(id);
}

export function isValidTabId(id: string): boolean {
  return !hasUnsafePathOrControl(id) && TAB_ID_RE.test(id);
}

export function isValidPublicId(kind: PublicIdKind, id: string): boolean {
  switch (kind) {
    case "host":
      return isValidHostId(id);
    case "page":
      return isValidPageId(id);
    case "tab":
      return isValidTabId(id);
  }
}

export function isValidPaneId(id: string): boolean {
  return !hasUnsafePathOrControl(id) && PANE_ID_RE.test(id);
}

export function isValidOpId(opId: string): boolean {
  return !hasUnsafePathOrControl(opId) && OP_ID_RE.test(opId);
}

export function parsePlanKey(key: string): { org_slug: string; project_slug: string } | null {
  const firstColon = key.indexOf(":");
  if (firstColon <= 0 || key.indexOf(":", firstColon + 1) !== -1) {
    return null;
  }
  const org_slug = key.slice(0, firstColon);
  const project_slug = key.slice(firstColon + 1);
  if (!ORG_SLUG_RE.test(org_slug) || !PROJECT_SLUG_RE.test(project_slug)) {
    return null;
  }
  return { org_slug, project_slug };
}

export function isValidPlanKey(key: string): boolean {
  return parsePlanKey(key) !== null;
}

export function isCanonicalTabPath(path: string): boolean {
  return path.startsWith("/") && isValidTabId(path.slice(1));
}

function isValidFqdn(host: string): boolean {
  if (host.length === 0 || host.length > 253) return false;
  if (host.startsWith(".") || host.endsWith(".")) return false;
  if (IPV4_RE.test(host) || host.includes(":")) return false;
  const labels = host.split(".");
  if (labels.length < 2) return false;
  for (const label of labels) {
    if (!DNS_LABEL_RE.test(label)) return false;
  }
  if (ALL_DIGITS_RE.test(labels[labels.length - 1])) return false;
  return true;
}

export function validateHttpsFqdnOrigin(rawOrigin: string): string | null {
  if (!rawOrigin || rawOrigin !== rawOrigin.trim()) return null;
  if (rawOrigin.includes("?") || rawOrigin.includes("#") || rawOrigin.includes("@")) return null;
  for (let i = 0; i < rawOrigin.length; i++) {
    const c = rawOrigin.charCodeAt(i);
    if (c <= 0x20 || c >= 0x7f) return null;
  }
  const lowerScheme = rawOrigin.slice(0, 8).toLowerCase();
  if (lowerScheme !== "https://") return null;

  const afterScheme = rawOrigin.slice(8);
  if (!afterScheme || afterScheme.includes("/") || afterScheme.includes("\\")) return null;
  if (afterScheme.includes("[") || afterScheme.includes("]")) return null;

  let u: URL;
  try {
    u = new URL(rawOrigin);
  } catch {
    return null;
  }
  if (u.protocol !== "https:" || u.username !== "" || u.password !== "") return null;
  if (u.pathname !== "/" && u.pathname !== "") return null;
  if (u.search !== "" || u.hash !== "") return null;

  const colonIdx = afterScheme.indexOf(":");
  const rawHost = (colonIdx === -1 ? afterScheme : afterScheme.slice(0, colonIdx)).toLowerCase();
  const rawPort = colonIdx === -1 ? "" : afterScheme.slice(colonIdx + 1);

  if (!isValidFqdn(rawHost)) return null;
  let normPort = "";
  if (colonIdx !== -1) {
    if (!ALL_DIGITS_RE.test(rawPort) || (rawPort.length > 1 && rawPort.startsWith("0"))) {
      return null;
    }
    const portNum = Number(rawPort);
    if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
      return null;
    }
    if (portNum !== 443) {
      normPort = `:${portNum}`;
    }
  }
  return `https://${rawHost}${normPort}`;
}

export function formatTabAddress(registeredHttpsOrigin: string, tabId: string): TabAddress | null {
  if (!isValidTabId(tabId)) return null;
  if (registeredHttpsOrigin === "") {
    return { tab_id: tabId };
  }
  const normOrigin = validateHttpsFqdnOrigin(registeredHttpsOrigin);
  if (!normOrigin) return null;
  return {
    tab_id: tabId,
    canonical_url: `${normOrigin}/${tabId}`,
  };
}

/**
 * Strictly parse a canonical Tab URL (`https://<fqdn>[:port]/tab_<12>`).
 * Rejects HTTP, short names, IP literals, non-canonical `:443`, uppercase host,
 * extra path prefixes, relay URLs, trailing slash, query, fragment, and userinfo.
 */
export function parseCanonicalTabUrl(
  rawUrl: string,
): { origin: string; tab_id: string } | null {
  if (!rawUrl || rawUrl !== rawUrl.trim()) return null;
  if (rawUrl.includes("?") || rawUrl.includes("#")) return null;
  for (let i = 0; i < rawUrl.length; i++) {
    const c = rawUrl.charCodeAt(i);
    if (c <= 0x20 || c >= 0x7f) return null;
  }
  if (!rawUrl.startsWith("https://")) return null;

  let u: URL;
  try {
    u = new URL(rawUrl);
  } catch {
    return null;
  }
  if (u.protocol !== "https:" || u.username !== "" || u.password !== "") return null;
  if (u.search !== "" || u.hash !== "") return null;
  if (!isCanonicalTabPath(u.pathname)) return null;

  // Reject IPv6 brackets, explicit :443, leading-zero ports, or uppercase hostname.
  const afterScheme = rawUrl.slice("https://".length);
  const slashIdx = afterScheme.indexOf("/");
  if (slashIdx <= 0) return null;
  const rawHostPort = afterScheme.slice(0, slashIdx);
  if (rawHostPort.includes("[") || rawHostPort.includes("]")) return null;

  const colonIdx = rawHostPort.indexOf(":");
  const rawHost = colonIdx === -1 ? rawHostPort : rawHostPort.slice(0, colonIdx);
  const rawPort = colonIdx === -1 ? "" : rawHostPort.slice(colonIdx + 1);

  if (rawHost !== rawHost.toLowerCase() || !isValidFqdn(rawHost)) return null;
  if (colonIdx !== -1) {
    if (!ALL_DIGITS_RE.test(rawPort) || (rawPort.length > 1 && rawPort.startsWith("0"))) {
      return null;
    }
    const portNum = Number(rawPort);
    if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535 || portNum === 443) {
      return null;
    }
  }

  const origin = rawPort ? `https://${rawHost}:${rawPort}` : `https://${rawHost}`;
  const tab_id = u.pathname.slice(1);
  if (rawUrl !== `${origin}/${tab_id}`) return null;
  return { origin, tab_id };
}

/**
 * Returns the server-formatted canonical URL when present, falling back to the
 * bare Tab ID when the host has no registered HTTPS FQDN origin.
 */
export function getTabDisplayAddress(tab: Pick<TabV2, "id" | "canonical_url">): string {
  return tab.canonical_url && tab.canonical_url.length > 0 ? tab.canonical_url : tab.id;
}

export function topLeftPane(root: LayoutNodeV2 | null): LayoutPaneNode | null {
  let cur = root;
  while (cur) {
    if (cur.type === "pane") return cur;
    if (cur.children.length === 0) return null;
    cur = cur.children[0];
  }
  return null;
}

export function visibleTabIds(root: LayoutNodeV2 | null): string[] {
  const out: string[] = [];
  const walk = (n: LayoutNodeV2 | null) => {
    if (!n) return;
    if (n.type === "pane") {
      if (n.active_tab_id) out.push(n.active_tab_id);
      return;
    }
    for (const child of n.children) walk(child);
  };
  walk(root);
  return out;
}

export function allTabIds(root: LayoutNodeV2 | null): string[] {
  const out: string[] = [];
  const walk = (n: LayoutNodeV2 | null) => {
    if (!n) return;
    if (n.type === "pane") {
      out.push(...n.tab_ids);
      return;
    }
    for (const child of n.children) walk(child);
  };
  walk(root);
  return out;
}

export function findPaneByTab(root: LayoutNodeV2 | null, tabId: string): LayoutPaneNode | null {
  if (!root || !tabId) return null;
  if (root.type === "pane") {
    return root.tab_ids.includes(tabId) ? root : null;
  }
  for (const child of root.children) {
    const found = findPaneByTab(child, tabId);
    if (found) return found;
  }
  return null;
}

export function findPaneById(root: LayoutNodeV2 | null, paneId: string): LayoutPaneNode | null {
  if (!root || !paneId) return null;
  if (root.type === "pane") {
    return root.id === paneId ? root : null;
  }
  for (const child of root.children) {
    const found = findPaneById(child, paneId);
    if (found) return found;
  }
  return null;
}

export function isSoloPage(page: PageV2): boolean {
  return page.layout !== null && page.layout.type === "pane" && page.layout.tab_ids.length === 1;
}

export function deriveWorkspaceSelection(doc: WorkspaceDocV2): WorkspaceSelection {
  const selected_page_id = doc.selected_page_id;
  if (!selected_page_id) {
    return { visible_tab_ids: [] };
  }
  const page = doc.pages[selected_page_id];
  if (!page || !page.layout) {
    return { selected_page_id, visible_tab_ids: [] };
  }
  const visible = visibleTabIds(page.layout);
  let focused_tab_id = page.focused_tab_id;
  if (!focused_tab_id) {
    const tl = topLeftPane(page.layout);
    focused_tab_id = tl?.active_tab_id;
  }
  return {
    selected_page_id,
    ...(focused_tab_id ? { focused_tab_id } : {}),
    visible_tab_ids: visible,
  };
}

export type ApiV2CompatibilityResult =
  | { ok: true; negotiated: number }
  | { ok: false; negotiated: null; error: string };

export function checkApiVersionV2Compatibility(
  serverApi: Partial<HealthApiVersionV2> | null | undefined,
  clientMin: number = GRID_V2_API_MIN,
  clientMax: number = GRID_V2_API_MAX,
): ApiV2CompatibilityResult {
  if (
    !Number.isInteger(clientMin) ||
    !Number.isInteger(clientMax) ||
    clientMin <= 0 ||
    clientMax < clientMin
  ) {
    return {
      ok: false,
      negotiated: null,
      error: `Invalid client API version range ${clientMin}..${clientMax}`,
    };
  }
  if (!serverApi || ((serverApi.min ?? 0) === 0 && (serverApi.max ?? 0) === 0)) {
    if (clientMin <= 1 && 1 <= clientMax) {
      return { ok: true, negotiated: 1 };
    }
    return {
      ok: false,
      negotiated: null,
      error: `Incompatible API version: client supports ${clientMin}..${clientMax}, legacy server assumes 1`,
    };
  }
  const sMin = serverApi.min;
  const sMax = serverApi.max;
  if (
    typeof sMin !== "number" ||
    typeof sMax !== "number" ||
    !Number.isInteger(sMin) ||
    !Number.isInteger(sMax) ||
    sMin <= 0 ||
    sMax < sMin
  ) {
    return {
      ok: false,
      negotiated: null,
      error: `Invalid server API version range ${String(sMin)}..${String(sMax)}`,
    };
  }
  if (clientMax < sMin || clientMin > sMax) {
    return {
      ok: false,
      negotiated: null,
      error: `Incompatible API version: client supports ${clientMin}..${clientMax}, server supports ${sMin}..${sMax}`,
    };
  }
  const overlapMin = Math.max(clientMin, sMin);
  const overlapMax = Math.min(clientMax, sMax);
  const preferred = serverApi.current;
  const negotiated =
    typeof preferred === "number" &&
    Number.isInteger(preferred) &&
    preferred >= overlapMin &&
    preferred <= overlapMax
      ? preferred
      : overlapMax;
  return { ok: true, negotiated };
}
