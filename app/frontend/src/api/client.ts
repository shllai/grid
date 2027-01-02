import type { OperatorNote, ProjectSession } from "@/types";
import type { OpLookupRespV2 } from "@/types/grid-v2";
import { lookupGridV2Op, newGridV2OpId } from "@/api/grid-v2-client";
import { narrowTailscaleSignal, type TailscaleSignal } from "@/lib/tailscale-signal";
import {
  getEffectiveHostConnection,
  hostFetch,
  resolveHostHttpUrl,
  type HostConnection,
} from "@/lib/host-connection";

export type { ProjectSession };

/** Append ?server= to a URL (handles existing query params). */
function withServer(url: string, server: string): string {
  const sep = url.includes("?") ? "&" : "?";
  return `${url}${sep}server=${encodeURIComponent(server)}`;
}

/** In-flight GET request deduplication map. */
const inFlight = new Map<string, Promise<Response>>();

/** Deduplicate concurrent GET requests to the same host-resolved URL. Non-GET requests pass through. */
export async function deduplicatedFetch(
  url: string,
  init?: RequestInit,
  connOverride?: HostConnection,
): Promise<Response> {
  const conn = connOverride ?? getEffectiveHostConnection();
  const method = init?.method?.toUpperCase() ?? "GET";
  if (method !== "GET") return hostFetch(url, init, conn);

  const resolvedUrl = resolveHostHttpUrl(url, conn);
  const cacheKey = conn.hostId ? `${conn.hostId}:${resolvedUrl}` : resolvedUrl;
  const existing = inFlight.get(cacheKey);
  if (existing) return existing.then(r => r.clone());

  const promise = hostFetch(url, init, conn).finally(() => inFlight.delete(cacheKey));
  inFlight.set(cacheKey, promise);
  return promise.then(r => r.clone());
}

export class ApiError extends Error {
  constructor(
    message: string,
    public readonly status: number,
    public readonly code?: string,
    public readonly windowId?: string,
    public readonly field?: string,
    public readonly reason?: string,
    public readonly missing?: string,
    public readonly remediation?: string,
    public readonly tabId?: string,
    public readonly current_state?: string,
    public readonly current_canonical_state?: string,
    public readonly current_updated_at?: string,
    public readonly worktree?: PlanWorktreeView,
    public readonly launch_error?: PlanAttemptError,
    public readonly retry_error?: PlanAttemptError,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

function isPlanWorktreeView(v: unknown): v is PlanWorktreeView {
  return typeof v === "object" && v !== null && "exists" in v && typeof v.exists === "boolean";
}

function isPlanAttemptError(v: unknown): v is PlanAttemptError {
  return typeof v === "object" && v !== null && "message" in v && typeof v.message === "string" && "occurred_at" in v && typeof v.occurred_at === "string";
}

/** Throw an error from a JSON error response, falling back to status text. */
export async function throwOnError(res: Response): Promise<never> {
  const data: unknown = await res.json().catch(() => null);
  let message = `Request failed: ${res.status}`;
  let code: string | undefined;
  let windowId: string | undefined;
  let field: string | undefined;
  let reason: string | undefined;
  let missing: string | undefined;
  let remediation: string | undefined;
  let tabId: string | undefined;
  let currentState: string | undefined;
  let currentCanonicalState: string | undefined;
  let currentUpdatedAt: string | undefined;
  let worktree: PlanWorktreeView | undefined;
  let launchError: PlanAttemptError | undefined;
  let retryError: PlanAttemptError | undefined;
  if (typeof data === "object" && data !== null) {
    if ("error" in data && typeof data.error === "string") message = data.error;
    if ("code" in data && typeof data.code === "string") code = data.code;
    if ("windowId" in data && typeof data.windowId === "string") windowId = data.windowId;
    if ("field" in data && typeof data.field === "string") field = data.field;
    if ("reason" in data && typeof data.reason === "string") reason = data.reason;
    if ("missing" in data && typeof data.missing === "string") missing = data.missing;
    if ("remediation" in data && typeof data.remediation === "string") remediation = data.remediation;
    if ("tab_id" in data && typeof data.tab_id === "string") tabId = data.tab_id;
    if ("current_state" in data && typeof data.current_state === "string") currentState = data.current_state;
    if ("current_canonical_state" in data && typeof data.current_canonical_state === "string") {
      currentCanonicalState = data.current_canonical_state;
    }
    if ("current_updated_at" in data && typeof data.current_updated_at === "string") {
      currentUpdatedAt = data.current_updated_at;
    }
    if ("worktree" in data && isPlanWorktreeView(data.worktree)) {
      worktree = data.worktree;
    }
    if ("launch_error" in data && isPlanAttemptError(data.launch_error)) {
      launchError = data.launch_error;
    }
    if ("retry_error" in data && isPlanAttemptError(data.retry_error)) {
      retryError = data.retry_error;
    }
  }
  throw new ApiError(
    message,
    res.status,
    code,
    windowId,
    field,
    reason,
    missing,
    remediation,
    tabId,
    currentState,
    currentCanonicalState,
    currentUpdatedAt,
    worktree,
    launchError,
    retryError,
  );
}

export interface HealthGmuxCapability {
  available: boolean;
  version?: string;
  running: number;
}

export interface HealthTmuxCapability {
  available: boolean;
  version?: string;
  optional: boolean;
}

export type HealthServerMode = "headless" | "transition";

export interface HealthAPIVersion {
  current: number;
  min: number;
  max: number;
  header: string;
}

export interface HealthHostIdentity {
  id?: string;
  hostname: string;
  os: string;
  arch: string;
  instanceName?: string;
  instanceColor?: string;
  canonicalUrl?: string;
}

export interface HealthCapabilities {
  headless: boolean;
  ui: boolean;
  gridStore: boolean;
  soleWriter?: boolean;
  gmux: boolean;
  tmux: boolean;
  mcp: boolean;
  tunnel: boolean;
  codeBridge: boolean;
  apiNegotiation: boolean;
  hop?: boolean;
  git?: boolean;
  gh?: boolean;
  wt?: boolean;
  fab?: boolean;
  linearAuth?: boolean;
}

export interface HealthResponse {
  status: string;
  hostname: string;
  /** Optional SSH alias (the ssh_host setting) remote clients use to reach this
   *  host. Feeds the Open button's editor ssh-remote deeplinks (used verbatim
   *  when set); absent when unset (remote clients then derive
   *  `${sshUser}@${location.hostname}`). */
  sshHost?: string;
  /** The username the daemon runs as (os/user.Current, derived server-side).
   *  Composes the derived deeplink host when ssh_host is unset; absent
   *  when the lookup failed (the `user@` prefix is omitted then). */
  sshUser?: string;
  /** The daemon's operating system (`runtime.GOOS`: darwin, linux, windows),
   *  derived server-side; absent on older daemons. */
  os?: string;
  /** Optional instance display-name override (settings.yaml `instance_name`).
   *  Display surfaces prefer it over `hostname`; absent when unset. The real
   *  hostname stays authoritative for the accent hash and SSH deeplinks. */
  instanceName?: string;
  /** Optional canonical HTTPS URL (tsnet ready URL or host tailscale serve URL). */
  canonicalUrl?: string;
  /** Daemon version string when reported. */
  version?: string;
  /** Configured host color (`instance_color` setting) when set. */
  instanceColor?: string;
  /** Product identity reported by the daemon (always "Grid"). */
  product?: string;
  /** The daemon's startup-bound listen port. */
  tunnel?: number;
  /** Request-derived gmuxd runtime capability summary. */
  gmux?: HealthGmuxCapability;
  /** Request-derived tmux capability summary (optional on Grid). */
  tmux?: HealthTmuxCapability;
  /** Server runtime mode ("headless" for gridd, "transition" for grid serve). */
  serverMode?: HealthServerMode;
  /** Supported HTTP API version range and negotiation header. */
  api?: HealthAPIVersion;
  /** Durable host identity and platform metadata. */
  host?: HealthHostIdentity;
  /** Runtime capabilities derived from server wiring and probes. */
  capabilities?: HealthCapabilities;
}

export async function getHealth(conn?: HostConnection): Promise<HealthResponse> {
  const res = await deduplicatedFetch("/api/health", undefined, conn);
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/** The backend's autostart report (`autostart.Status`, snake_case JSON tags),
 *  narrowed to the fields clients read. */
export interface DaemonAutostartStatus {
  /** `linux` / `darwin` — the backend that answered. */
  platform?: string;
  name?: string;
  registered: boolean;
  enabled: boolean;
  starts_at: string;
  linger?: boolean;
  stale: boolean;
  hints?: string[];
}

/** GET/POST /api/daemon/autostart. `summary` is the daemon's one-line state
 *  string (the same text `xk doctor` prints); `supported: false` carries
 *  `error` instead of `status`. */
export interface DaemonAutostartResponse {
  supported: boolean;
  summary: string;
  status?: DaemonAutostartStatus;
  error?: string;
}

export async function getDaemonAutostart(conn?: HostConnection): Promise<DaemonAutostartResponse> {
  const res = await deduplicatedFetch("/api/daemon/autostart", undefined, conn);
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export async function setDaemonAutostart(enabled: boolean): Promise<DaemonAutostartResponse> {
  const res = await hostFetch("/api/daemon/autostart", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ enabled }),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export type WindowSendMode = "submit" | "insert-line" | "raw" | "enter";

/**
 * Carries compose intent only: `mode` selects the server-side injection
 * strategy, and the server re-resolves the window's active pane per request —
 * or, with `target: "agent"` (selection broadcast / quake operator compose),
 * the window's AGENT pane via the @rk_pane_agent_session rollup, failing
 * closed (404) when no pane carries an agent session. `opts.append` allows
 * `target: "agent"` interactive human compose (quake drawer) to append onto
 * existing composer drafts while default active-pane compose always allows
 * appending. Non-OK responses become `ApiError`s whose `code` separates
 * staged-but-unsent text from an unconfirmed submit because those outcomes
 * require opposite resend advice.
 */
export async function sendToWindow(
  server: string,
  windowId: string,
  text: string,
  mode: WindowSendMode,
  target?: "agent",
  opts?: { append?: boolean },
): Promise<{ ok: boolean }> {
  const body: {
    text: string;
    mode: WindowSendMode;
    target?: "agent";
    append?: boolean;
  } = { text, mode };
  if (target === "agent") body.target = target;
  if (opts?.append) body.append = true;
  const res = await hostFetch(
    withServer(`/api/windows/${encodeURIComponent(windowId)}/send`, server),
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    },
  );
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/**
 * Hand the server's operator window a templated work item ABOUT the subject
 * window (`windowId`) — the operator actuation seam's one consumer-facing
 * call. The body carries the closed-set
 * template id plus, when non-empty, the user's `text` (admitted only on
 * templates the backend declares acceptsText — e.g. the user-message chat
 * template, which wraps it in a server-derived source envelope; chat templates
 * also skip the busy gate and the queue, so they never resolve a queued
 * outcome). Every other prompt fact is derived server-side; busy non-chat
 * requests resolve as a queued outcome; `throwOnError` keeps structured
 * validation, queue-full, and delivery errors on the throwing path. The
 * eventual result (e.g. a rename) arrives via the normal SSE derive tick.
 */
export async function sendOperatorRequest(
  server: string,
  windowId: string,
  template: string,
  text?: string,
): Promise<OperatorRequestResult> {
  const res = await hostFetch(
    withServer(`/api/windows/${encodeURIComponent(windowId)}/operator-request`, server),
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(text ? { template, text } : { template }),
    },
  );
  if (!res.ok) await throwOnError(res);
  return parseOperatorRequestResult(res);
}

export type OperatorRequestResult =
  | { outcome: "delivered" }
  | { outcome: "queued" };

function isQueuedOperatorResponse(value: unknown): value is { queued: true } {
  return typeof value === "object" && value !== null && "queued" in value && value.queued === true;
}

function isDeliveredOperatorResponse(value: unknown): value is { ok: true } {
  return typeof value === "object" && value !== null && "ok" in value && value.ok === true;
}

async function parseOperatorRequestResult(res: Response): Promise<OperatorRequestResult> {
  const body: unknown = await res.json();
  if (res.status === 202 && isQueuedOperatorResponse(body)) {
    return { outcome: "queued" };
  }
  if (res.status === 200 && isDeliveredOperatorResponse(body)) {
    return { outcome: "delivered" };
  }
  throw new Error("Invalid operator-request response");
}

/**
 * Start the server's operator via POST /api/operator/start — the daemon
 * execs its own binary as `rk operator -L <server> --json` and answers once
 * the receipt line parses. The optional `windowId` names the window the user
 * is viewing; the daemon derives its pane cwd server-side and passes it as
 * `--dir`, so the operator starts where the user is. A 409 with code
 * `operator_exists` (an operator appeared between the UI's pre-check and the
 * launch) rejects as an ApiError carrying `code` and `windowId` so callers
 * can treat it as success and navigate to the reported window.
 */
export type OperatorStartResult = { windowId: string; server: string };

export async function startOperator(
  server: string,
  target?: string | { window?: string; dir?: string },
): Promise<OperatorStartResult> {
  const body: Record<string, string> = {};
  if (typeof target === "string") {
    if (target) body.window = target;
  } else if (target) {
    if (target.window) body.window = target.window;
    if (target.dir) body.dir = target.dir;
  }
  const res = await hostFetch(withServer("/api/operator/start", server), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/** The typed result of the code-bridge status GET. `unavailable` covers any
 *  non-2xx (including an old backend's 404) and any thrown fetch/parse error —
 *  the first-boot rescue reads it as "not installed" and fails closed. */
export type CodeBridgeResult =
  | { status: "ok"; installed: boolean; startedAt: string; emptyBootAt: string }
  | { status: "unavailable" };

/**
 * The shared gui status document (`GET /api/gui/{id}`) — the same shape
 * `rk gui status --json` emits. Host-global (no server param, the
 * `/api/settings` precedent). `reason` carries the not-running explanation
 * the empty state renders verbatim; `apps` + `uptime_seconds` feed the
 * off-confirm dialog. `wm` is the window-manager stamp (`""` when bare or
 * disabled); `wm_hint` is the package-manager-aware install line, present
 * only when enabled ∧ reachable ∧ bare (the backend's omitempty) — the
 * frontend never hardcodes a package name. `locked` is the host-side
 * resolution pin (`rk gui lock`); `geometry` is the host's `gui.geometry`
 * setting — a fixed `WxH` desktop size or `auto` (follow the focused
 * viewer's tile), `""` when disabled. `human_input_ago_ms` is the age of
 * the last relayed human input, omitted when none was seen (omitempty).
 */
/** One window-manager/desktop candidate the server derived from PATH (`kind`
 *  is `session` for session starters, `wm` for bare window managers).
 *  `installed: false` marks a known-but-missing desktop (Linux only), with
 *  `hint` carrying its install line — wording only, never executed. */
export type GuiWMCandidate = {
  name: string;
  label: string;
  kind: "wm" | "session";
  installed: boolean;
  hint?: string;
};

export type GuiStatus = {
  id: string;
  enabled: boolean;
  backend: string;
  reachable: boolean;
  display: string;
  width: number;
  height: number;
  viewers: number;
  wm: string;
  locked: boolean;
  geometry: string;
  human_input_ago_ms?: number;
  wm_hint?: string;
  /** WM/desktop candidates, derived from PATH on every read and never stored;
   *  the server always serializes an array (`[]`, never null). Installed rows
   *  come first, then the known-but-missing desktops with their install hints
   *  (Linux only). Optional here only for old daemons that predate the field. */
  wm_candidates?: GuiWMCandidate[];
  socket: string;
  session: string;
  reason: string;
  apps: { name: string; count: number }[];
  uptime_seconds: number;
};

/**
 * GET /api/gui/{id} — the one-shot status read. Fires only on transitions
 * (the gui tile's unreachable flip) and dialog opens — never polled; the
 * state socket is the reachability authority.
 */
export async function fetchGuiStatus(id = "host"): Promise<GuiStatus> {
  const res = await deduplicatedFetch(`/api/gui/${encodeURIComponent(id)}`);
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/**
 * POST /api/gui/{id}/restart (kill + ensure). Resolves `{ ok: true }` on 200;
 * a 409 (`gui disabled`) resolves `{ ok: false, disabled: true }` — the empty
 * state renders "gui turned off" rather than an error toast. Every other
 * non-ok response throws as usual.
 */
export async function restartGui(
  id = "host",
): Promise<{ ok: true } | { ok: false; disabled: true }> {
  const res = await deduplicatedFetch(`/api/gui/${encodeURIComponent(id)}/restart`, {
    method: "POST",
  });
  if (res.status === 409) return { ok: false, disabled: true };
  if (!res.ok) await throwOnError(res);
  return { ok: true };
}

/**
 * POST /api/code-server/restart — the code lens empty state's restart: kill +
 * re-ensure the daemon-managed code-server (the binary is re-resolved, a
 * missing one spawns the install job). Resolves the outcome on 200; any
 * non-ok response throws with the server's error text.
 */
export type CodeServerRestartResult = { status: "started" | "installing" | "external" };

export async function restartCodeServer(): Promise<CodeServerRestartResult> {
  const res = await deduplicatedFetch("/api/code-server/restart", { method: "POST" });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/**
 * POST /api/openai-mcp/key: save (non-empty) or clear ("") the ChatGPT
 * connector's runtime API key (docs/specs/openai-mcp.md § Settings). Resolves
 * `keySet` only: the daemon never returns the key. A malformed key throws
 * with the server's validation message.
 */
export async function saveOpenAIMCPKey(key: string): Promise<{ keySet: boolean }> {
  const res = await hostFetch("/api/openai-mcp/key", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ key }),
  });
  if (!res.ok) await throwOnError(res);
  const body = (await res.json()) as { keySet?: unknown };
  return { keySet: body.keySet === true };
}

/**
 * POST /api/openai-mcp/restart: kill and re-ensure the connector's
 * tunnel-client. A 409 (connector off) resolves `{ok: false, off: true}`;
 * other non-ok responses throw with the server's error text.
 */
export async function restartOpenAIMCP(): Promise<{ ok: true } | { ok: false; off: true }> {
  const res = await deduplicatedFetch("/api/openai-mcp/restart", { method: "POST" });
  if (res.status === 409) return { ok: false, off: true };
  if (!res.ok) await throwOnError(res);
  return { ok: true };
}

/**
 * POST /api/gui/{id}/ping with an empty body — a no-op timing endpoint: the
 * gui stats overlay times this round trip as its RTT sample. Resolves on any
 * 2xx; non-2xx throws via the shared `throwOnError` path.
 */
export async function pingGui(id = "host"): Promise<void> {
  const res = await deduplicatedFetch(`/api/gui/${encodeURIComponent(id)}/ping`, {
    method: "POST",
  });
  if (!res.ok) await throwOnError(res);
}

/** The GET /api/frame-check response — the backend probe's derived verdict
 *  on whether an absolute external URL can be framed. */
export interface FrameCheckResult {
  reachable: boolean;
  embeddable: boolean;
  status: number;
  reason: string;
}

/**
 * Probe an absolute external URL for frame-refusal headers. Host-global read
 * — no `server` param (the probe targets external hosts, never a tmux
 * server). Fail-silent: a network error resolves to the unreachable shape so
 * the tile renders its connection-error state instead of throwing.
 */
export async function checkFrame(url: string): Promise<FrameCheckResult> {
  try {
    const res = await deduplicatedFetch(`/api/frame-check?url=${encodeURIComponent(url)}`);
    if (!res.ok) throw new Error(`frame-check failed: ${res.status}`);
    return res.json();
  } catch (e) {
    return {
      reachable: false,
      embeddable: false,
      status: 0,
      reason: e instanceof Error ? e.message : "frame-check request failed",
    };
  }
}

export async function getDirectories(prefix: string): Promise<string[]> {
  const res = await deduplicatedFetch(`/api/directories?prefix=${encodeURIComponent(prefix)}`);
  if (!res.ok) return [];
  const data = await res.json();
  return data.directories ?? [];
}

export type WorktreeEntry = { path: string; branch: string };
export type WorktreesResponse = { repo: string; worktrees: WorktreeEntry[] };

/** The git worktrees of `path`'s repo. A non-repo folder, an invalid path, or a
 *  failed request all read as "no worktrees" — the New sheet just omits the
 *  section. */
export async function getWorktrees(path: string): Promise<WorktreesResponse> {
  const empty: WorktreesResponse = { repo: "", worktrees: [] };
  if (!path) return empty;
  const res = await deduplicatedFetch(`/api/worktrees?path=${encodeURIComponent(path)}`);
  if (!res.ok) return empty;
  const data = await res.json();
  return { repo: data.repo ?? "", worktrees: data.worktrees ?? [] };
}

/** Where a daemon-managed job window lives: the `watch` key of
 *  the POST /api/update and /api/restart responses. `window_id` is the tmux
 *  `@N` id — the terminal route param the client navigates to. */
export type UpdateWatchTarget = { server: string; session: string; window: string; window_id: string };

/** The resolved result of an update/restart trigger. `status` is the server's
 *  verbatim status string (`"updating"` / `"restarting"` on a fresh spawn,
 *  `"already-running"` when a live job window exists — a RESOLVED result, not
 *  an error). `watch` is absent against an old daemon that predates the
 *  job-window mechanism (tolerant parse). */
export type UpdateTriggerResult = { status: string; watch?: UpdateWatchTarget };

/** Tolerant parse of the trigger response body: a missing/malformed `watch`
 *  key resolves with `watch: undefined` (old-daemon compat); a missing status
 *  resolves as "". */
function parseUpdateTriggerResult(body: unknown): UpdateTriggerResult {
  const b = (typeof body === "object" && body !== null ? body : {}) as Record<string, unknown>;
  const w = (typeof b.watch === "object" && b.watch !== null ? b.watch : {}) as Record<string, unknown>;
  const watch: UpdateWatchTarget | undefined =
    typeof w.server === "string" &&
    typeof w.session === "string" &&
    typeof w.window === "string" &&
    typeof w.window_id === "string"
      ? { server: w.server, session: w.session, window: w.window, window_id: w.window_id }
      : undefined;
  return { status: typeof b.status === "string" ? b.status : "", watch };
}

export type UpdateTriggerOptions = { allowMajor?: boolean };

/** Trigger a one-click self-upgrade of the daemon: POST /api/update. The server
 *  runs the update in a managed job window on the rk-daemon tmux server
 *  and answers 202 with a `watch` target (200 already-running
 *  when a job window is live). Best-effort from the caller's view — the ensuing
 *  daemon restart drops the SSE connection, and the reconnect's differing
 *  `version` event drives the tab reload. Rejects on a non-2xx (e.g. 409
 *  daemon-down / not-brew / no-update / major-gate) so the chip can surface
 *  the failure. Server-independent (the daemon is one process). */
export async function triggerUpdate(opts?: UpdateTriggerOptions): Promise<UpdateTriggerResult> {
  const res = await hostFetch("/api/update", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(opts?.allowMajor ? { allowMajor: true } : {}),
  });
  if (!res.ok) await throwOnError(res);
  return parseUpdateTriggerResult(await res.json().catch(() => ({})));
}

/** One tool's verdict from an on-demand update check: `updateAvailable` =
 *  installed < latest; `notable` = the bump crosses the tool's notify
 *  threshold. The endpoint lists only tools with a pending update. */
export type UpdateCheckTool = {
  tool: string;
  current: string;
  latest: string;
  updateAvailable: boolean;
  notable: boolean;
};

/** The parsed POST /api/updates/check response: the full per-tool verdict list,
 *  the composite dismissal key over the notable set, and the backend `source`
 *  the report self-identified (`"released"`/`"github"`; defensively `""` on an
 *  old daemon that omits it). */
export type UpdateCheckResult = { tools: UpdateCheckTool[]; key: string; source: string };

/** A validated wire row from POST /api/updates/check: the three identifying
 *  fields are verified present; the verdict flags are still optional (an old
 *  daemon omits them) and are normalized to booleans by the caller. */
type UpdateCheckWireTool = {
  tool: string;
  current: string;
  latest: string;
  updateAvailable?: boolean;
  notable?: boolean;
};

/** Run an on-demand update check: POST /api/updates/check. The default
 *  (source-less) call runs one inline `shll check-updates` pass against the
 *  released manifest (also converging the cached verdict + SSE slot the chip
 *  reads); passing `"github"` requests shll's GitHub release-tags backend
 *  (POST body `{"source":"github"}`) — a side-channel query the daemon answers
 *  without touching the cached verdict. Returns the fresh verdict synchronously
 *  (~1-2s) with the echoed report `source`. Rejects on a non-2xx (502 when the
 *  check itself fails — e.g. shll missing, or an older shll without `--source`
 *  support — or 409 on a dev build) with the server's error message, so the
 *  palette check commands can raise an honest error toast. */
export async function checkForUpdates(source?: "github"): Promise<UpdateCheckResult> {
  const res = await hostFetch("/api/updates/check", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(source ? { source } : {}),
  });
  if (!res.ok) await throwOnError(res);
  const body = (await res.json()) as {
    tools?: {
      tool?: string;
      current?: string;
      latest?: string;
      updateAvailable?: boolean;
      notable?: boolean;
    }[];
    key?: string;
    source?: string;
  };
  const tools: UpdateCheckTool[] = (Array.isArray(body.tools) ? body.tools : [])
    .filter(
      (t): t is UpdateCheckWireTool =>
        typeof t.tool === "string" && typeof t.current === "string" && typeof t.latest === "string",
    )
    .map((t) => ({
      tool: t.tool,
      current: t.current,
      latest: t.latest,
      updateAvailable: t.updateAvailable === true,
      notable: t.notable === true,
    }));
  return {
    tools,
    key: typeof body.key === "string" ? body.key : "",
    source: typeof body.source === "string" ? body.source : "",
  };
}

/** Force a self-upgrade regardless of the update checker's qualifying snapshot:
 *  POST /api/update with `{"force":true}`. The server skips the qualify check
 *  (but still requires a brew install) and runs the update in the managed job
 *  window, so a patch release — unreachable via the qualifying-gated
 *  `triggerUpdate()` — is installable from the web. Same result contract as
 *  `triggerUpdate()` (watch target; already-running is a resolved result).
 *  Rejects on a non-2xx (e.g. 409 not-brew). */
export async function triggerForceUpdate(opts?: UpdateTriggerOptions): Promise<UpdateTriggerResult> {
  const res = await hostFetch("/api/update", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(opts?.allowMajor ? { force: true, allowMajor: true } : { force: true }),
  });
  if (!res.ok) await throwOnError(res);
  return parseUpdateTriggerResult(await res.json().catch(() => ({})));
}

/** Restart the daemon: POST /api/restart. The server runs `rk daemon restart`
 *  in the managed `restart` job window (no brew requirement).
 *  Best-effort — the restart drops the SSE connection, and the reconnect's
 *  differing `boot` id drives the reload guard even when the version is
 *  unchanged. Same result contract as `triggerUpdate()`. Rejects on a non-2xx
 *  (e.g. 409 on a dev build or a down daemon). Server-independent (the daemon
 *  is one process). */
export async function triggerRestart(): Promise<UpdateTriggerResult> {
  const res = await hostFetch("/api/restart", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({}),
  });
  if (!res.ok) await throwOnError(res);
  return parseUpdateTriggerResult(await res.json().catch(() => ({})));
}

export async function uploadFile(
  server: string,
  session: string,
  file: File,
  window?: string,
): Promise<{ ok: boolean; path: string }> {
  const formData = new FormData();
  formData.append("file", file);
  if (window) formData.append("window", window);

  const res = await hostFetch(withServer(`/api/sessions/${encodeURIComponent(session)}/upload`, server), {
    method: "POST",
    body: formData,
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

// --- Server management ---

export type ServerInfo = {
  name: string;
  sessionCount: number;
  /** Total window count across the server's sessions (summed server-side from
   *  `#{session_windows}`; group copies excluded). Optional mirroring `rank` —
   *  the backend always sends it, but test fixtures may omit it. */
  windowCount?: number;
  /** User-defined display rank (@rk_srv_rank). null/undefined when unset —
   *  unranked servers sort after ranked ones within the regular class. */
  rank?: number | null;
  /** True when the server carries the @rk_srv_ephemeral scratch mark. Optional
   *  mirroring `rank`/`windowCount` — the backend always sends it, but test
   *  fixtures may omit it. Within the regular class, ephemeral servers sort
   *  after non-ephemeral ones as a tie-break below rank. */
  ephemeral?: boolean;
  /** True when the server is kill-guarded: rk-daemon by derivation, or any
   *  server carrying the @rk_srv_protected mark. Optional mirroring `ephemeral` —
   *  the backend always sends it, but test fixtures may omit it. */
  protected?: boolean;
  /** True when the server is rk-managed: rk-daemon by derivation, or any
   *  server carrying the @rk_srv_managed provenance mark (rk-born or adopted).
   *  Optional mirroring `protected` — an old backend omitting the field must
   *  render NO external treatment, so consumers gate on `managed === false`,
   *  never on absence. */
  managed?: boolean;
  /** The workspace's agent preset (@rk_srv_agent_preset); absent when unset. */
  agent_preset?: string;
  /** Active tmux window ID ("@N") of the server's first visible session,
   *  derived server-side from ListSessions so cold switches land in a tab. */
  defaultWindowId?: string;
  /** Working directory (#{session_path}) of the server's first visible session. */
  path?: string;
};

/** The tmux server socket hosting the run-kit daemon itself (infrastructure,
 *  not a workspace). Mirrors the backend `ServerSocket` constant
 *  (app/backend/internal/daemon/daemon.go). */
export const DAEMON_SERVER = "grid-daemon";
// Mirrors backend IsTestServerName (app/backend/internal/tmux/tmux.go:1342) —
// the one frontend home of the "grid-test-" literal.
const TEST_SERVER_PREFIX = "grid-test-";

/** True for infrastructure servers (the daemon socket and any test socket),
 *  which are de-emphasized and sorted last in every server list. */
export function isInfraServer(name: string): boolean {
  return name === DAEMON_SERVER || name.startsWith(TEST_SERVER_PREFIX);
}

/** Sort comparator: regular servers first (alphabetical), then infrastructure
 *  servers (alphabetical within their class). Plain lexicographic (not
 *  localeCompare) to mirror the backend's `sort.Strings` byte order within each
 *  class, keeping the regular-server segment byte-identical to today. */
export function compareServers(a: ServerInfo, b: ServerInfo): number {
  const ai = isInfraServer(a.name);
  const bi = isInfraServer(b.name);
  if (ai !== bi) return ai ? 1 : -1;
  return a.name < b.name ? -1 : a.name > b.name ? 1 : 0;
}

/** Rank-aware sort comparator. Effective key: (infra-class, rank, ephemeral, name).
 *
 *  Infra servers (`isInfraServer`) stay pinned last as a class and IGNORE rank
 *  and ephemeral entirely (their intra-class order is byte-alphabetical,
 *  unchanged). Within the regular class: ranked servers sort by rank
 *  ascending; a ranked server sorts before any unranked one; at equal rank
 *  (or both unranked), ephemeral servers sink below non-ephemeral ones, then
 *  byte-order name. Rank outranks ephemeral — a deliberately dragged
 *  ephemeral tile keeps its placement; scratch servers are agent-created and
 *  unranked in practice, so they still sink. This wraps `compareServers` so
 *  the infra-last + byte-order semantics (and their tests) are preserved
 *  verbatim — rank and ephemeral are secondary keys inserted only inside the
 *  regular class. An all-regular-unranked-unmarked list is byte-alphabetical,
 *  identical to `compareServers`. */
export function compareServersRanked(a: ServerInfo, b: ServerInfo): number {
  const ai = isInfraServer(a.name);
  const bi = isInfraServer(b.name);
  // Cross-class or both-infra: defer entirely to compareServers (infra ignore
  // rank/ephemeral; the class pin and byte-order intra-infra ordering are
  // unchanged).
  if (ai !== bi || (ai && bi)) return compareServers(a, b);
  // Both regular: rank is the primary key.
  const ar = a.rank ?? null;
  const br = b.rank ?? null;
  if (ar !== br) {
    if (ar === null) return 1; // unranked sorts after ranked
    if (br === null) return -1;
    return ar - br;
  }
  // Same rank (both null, or an unlikely duplicate rank): ephemeral sinks.
  const ae = a.ephemeral ?? false;
  const be = b.ephemeral ?? false;
  if (ae !== be) return ae ? 1 : -1;
  // Byte-order name.
  return a.name < b.name ? -1 : a.name > b.name ? 1 : 0;
}

export async function listServers(): Promise<ServerInfo[]> {
  const res = await deduplicatedFetch("/api/servers");
  if (!res.ok) await throwOnError(res);
  return res.json();
}

// --- Settings (global, not per-server) ---
// One registry-driven endpoint pair serves every settings key: GET returns
// registry metadata + current values, POST is a partial merge (present keys
// set, null unsets). All getters share one deduplicated GET so the mount-time
// burst collapses into a single request; setters post only the keys they own.

/** One registry row as served by GET /api/settings. `options` is present only
 *  on enum kinds (the entry's legal values, in display order). */
export interface SettingsEntry {
  key: string;
  kind: string;
  default: string;
  description: string;
  category: string;
  ui: boolean;
  live: boolean;
  options?: string[];
  value: unknown;
}

export async function getSettingsEntries(): Promise<SettingsEntry[]> {
  const res = await deduplicatedFetch("/api/settings");
  if (!res.ok) await throwOnError(res);
  const data: { settings: SettingsEntry[] } = await res.json();
  return data.settings;
}

function settingValue(entries: SettingsEntry[], key: string): unknown {
  return entries.find((e) => e.key === key)?.value;
}

function nullableStringSetting(value: unknown): string | null {
  return typeof value === "string" ? value : null;
}

export async function markAnnouncement(id: string, action: "shown" | "dismiss" | "read"): Promise<void> {
  const segment = encodeURIComponent(id);
  const path = action === "read" ? `posts/${segment}/read` : `${segment}/${action}`;
  const res = await hostFetch(`/api/announcements/${path}`, { method: "POST" });
  if (!res.ok) await throwOnError(res);
}

export async function postSettings(patch: Record<string, unknown>): Promise<void> {
  const res = await hostFetch("/api/settings", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(patch),
  });
  if (!res.ok) await throwOnError(res);
}

// --- fab-kit system config (the Settings dialog's Agents tab: Dispatch) ---

/** Provenance tier of a fab config value. `project` never occurs (the daemon
 *  runs fab from $HOME) but renders as a read-only chip if it ever does. */
export type FabOrigin = "default" | "env" | "system" | "project";

export type FabField = {
  value: string | number | boolean | null;
  origin: FabOrigin;
  originDetail?: string;
  /** The system-tier value hidden behind an env winner. */
  systemValue?: string | number | boolean | null;
  description?: string;
};

/** fab's machine config as the Dispatch section sees it: the `dispatch.*`
 *  fields only. Agent presets, roles and CLIs belong to gig. */
export type FabConfigDocument =
  | { installed: false }
  | {
      installed: true;
      systemPath: string;
      fields: Record<string, FabField>;
      /** fab stderr warning lines: on every read, plus write warnings on a POST. */
      warnings?: string[];
    };

/** Re-reads fab on every call (never deduplicated: the tab's freshness rule). */
export async function getFabConfig(): Promise<FabConfigDocument> {
  const res = await hostFetch("/api/fab-config");
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/** Partial merge: present keys set, `null` unsets. Resolves to the fresh document. */
export async function postFabConfig(
  patch: Record<string, string | number | boolean | null>,
): Promise<FabConfigDocument> {
  const res = await hostFetch("/api/fab-config", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(patch),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

// --- gig agent presets (the Settings dialog's Agents tab: Use a preset, Presets) ---

/** Resolved CLI, model, and effort for a single gig role. */
export type GigApplied = {
  cli: string;
  model: string;
  effort: string;
};

/** One row of `gig preset ls`. `repo` rows cannot appear from the daemon's
 *  $HOME view but are read-only if they do. */
export type GigPresetRow = {
  name: string;
  source: "shipped" | "user" | "repo" | (string & {});
  description?: string;
  extends?: string;
  default: boolean;
  builtin?: boolean;
  session?: GigApplied;
};

/** A preset as the choosers, the spawn dialog and the palette list it. */
export type FabAgentPreset = {
  name: string;
  description?: string;
  /** shipped | user | repo — gig's source, as `gig preset ls` reports it. */
  source: string;
  session?: GigApplied;
};

export type GigRole = { name: string; source: string; by: string[]; about: string };

export type GigCli = {
  name: string;
  source: string;
  description?: string;
  /** `effort` lists the efforts the CLI accepts; absent when it takes none. */
  can: {
    run: boolean;
    effort?: string[];
    approval?: string[];
    resume: boolean;
    fork?: boolean;
    export?: boolean;
    import?: boolean;
    acp?: boolean;
    native: boolean;
  };
};

export type GigAuthStatusValue = "ready" | "unauthenticated" | "not_installed" | "unknown";

export type GigCliAuthStatus = {
  status: GigAuthStatusValue;
  method?: string;
  login?: string[];
};

export type GigCliInstallMethod = {
  manager: string;
  install?: string[];
  upgrade?: string[];
};

export type GigCliAcpAdapter = {
  binary?: string;
  installed: boolean;
  methods?: GigCliInstallMethod[];
};

export type GigCliStatusRow = {
  name: string;
  display_name: string;
  homepage?: string;
  icon: string;
  installed: boolean;
  verified?: string;
  auth: GigCliAuthStatus;
  install: {
    methods: GigCliInstallMethod[];
    acp_adapter?: GigCliAcpAdapter;
  };
  can: {
    run: boolean;
    effort?: string[];
    approval?: string[];
    resume: boolean;
    fork?: boolean;
    export?: boolean;
    import?: boolean;
    acp?: boolean;
    native: boolean;
  };
};

export type GigClisStatusDocument =
  | { installed: false }
  | {
      installed: true;
      clis: GigCliStatusRow[];
      /** CLI operator runs use unless a workspace preset overrides it. */
      operator_cli?: string;
      warnings?: string[];
    };

export type GigQuotaWindow = {
  name: string;
  used_percent: number;
  window_minutes?: number;
  reset_at?: string;
};

export type GigQuotaRow = {
  cli: string;
  available: boolean;
  windows: GigQuotaWindow[];
  reset_at?: string;
  note?: string;
};

export type GigQuotaDocument =
  | { installed: false }
  | {
      installed: true;
      quotas: GigQuotaRow[];
      warnings?: string[];
    };

export type GigMcpServerSummary = {
  name: string;
  transport: string;
  owner: string;
  command?: string[];
  url?: string;
  env_keys?: string[];
  header_keys?: string[];
};

export type GigMcpCliRow = {
  cli: string;
  installed: boolean;
  installer: string;
  path: string;
  project?: string;
  key: string;
  found: boolean;
  servers: GigMcpServerSummary[];
};

export type GigMcpStatusState =
  | "current"
  | "stale"
  | "dangling"
  | "missing"
  | "unreadable"
  | "unknown";

export type GigMcpStatusRow = {
  cli: string;
  tool: string;
  server: string;
  path?: string;
  present: boolean;
  current: boolean;
  runnable: boolean | null;
  state: GigMcpStatusState;
  detail?: string;
};

export type GigMcpDocument =
  | { installed: false }
  | {
      installed: true;
      clis: GigMcpCliRow[];
      status: GigMcpStatusRow[];
      warnings?: string[];
    };

export type GigMcpCliAction = {
  cli: string;
  path?: string;
  action: string;
  server?: string;
  detail?: string;
  error?: string;
};

export type GigMcpInstallSpec = {
  transport: string;
  argv?: string[];
  url?: string;
  env?: Record<string, string>;
};

export type GigMcpInstallRequest = {
  by?: string;
  name: string;
  clis?: string[];
  dry_run?: boolean;
  argv?: string[];
  url?: string;
  env?: Record<string, string>;
};

export type GigMcpInstallResult = {
  by: string;
  name: string;
  spec: GigMcpInstallSpec;
  dry_run: boolean;
  record?: string;
  clis: GigMcpCliAction[];
  warnings?: string[];
};

export type GigMcpRemoveRequest = {
  by?: string;
  name?: string;
  clis?: string[];
  dry_run?: boolean;
};

export type GigMcpRemoveResult = {
  by: string;
  name?: string;
  dry_run: boolean;
  record?: string;
  record_removed: boolean;
  clis: GigMcpCliAction[];
  warnings?: string[];
};

export type GigCliActionRequest = {
  cli: string;
  method?: string;
  acp?: boolean;
  dry_run?: boolean;
};

export type GigCliActionResult = {
  cli: string;
  target: "cli" | "acp";
  binary?: string;
  action: "install" | "upgrade";
  manager: string;
  argv: string[];
  dry_run: boolean;
  exit_code?: number;
  error?: string;
  warnings?: string[];
};

export type GigPresetsDocument =
  | { installed: false }
  | {
      installed: true;
      presets: GigPresetRow[];
      /** The preset gig's config.yaml names; "" when none. */
      machine_default: string;
      roles: GigRole[];
      clis: GigCli[];
      warnings?: string[];
    };

/** One role's own settings in a preset; every field is optional. */
export type GigRoleSetting = { cli?: string; model?: string; effort?: string };

/** What `gig preset put` takes (and replaces the whole preset with). */
export type GigPresetBody = {
  description?: string;
  extends?: string;
  roles?: Record<string, GigRoleSetting>;
};

/** Gig's preset document. Unresolved roles are absent from applies and options. */
export type GigPresetDefinition = {
  name: string;
  source: string;
  path?: string;
  default: boolean;
  editable: boolean;
  description?: string;
  extends?: string;
  roles: Record<string, GigRoleSetting>;
  applies: Record<string, { cli: string; model: string; effort: string }>;
  options: Record<string, { efforts: string[] }>;
  warnings?: string[];
};

export type GigPresetWrite = {
  presets: GigPresetRow[];
  machine_default: string;
  preset?: GigPresetDefinition;
  warnings?: string[];
};

export type GigModel = { id: string; label?: string; efforts?: string[]; default?: boolean; source?: string };

export type GigCliModels = { cli: string; discovery?: string; from?: string; fetched_at?: string; models: GigModel[] };

export type GigModelsDocument = { models: GigCliModels[]; warnings?: string[] };

async function gigRequest<T>(path: string, init?: RequestInit): Promise<T> {
  const res = init ? await hostFetch(path, init) : await hostFetch(path);
  if (!res.ok) await throwOnError(res);
  return res.json();
}

function gigPost(path: string, body: Record<string, unknown>): Promise<GigPresetWrite> {
  return gigRequest(`/api/gig/presets/${path}`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
}

/** `gig preset ls`, `role ls` and `clis`, re-read on every call: gig's files
 *  are the only copy. `{installed:false}` when gig is not on PATH. */
export function getGigPresets(): Promise<GigPresetsDocument> {
  return gigRequest("/api/gig/presets");
}

/** One preset's definition and what applies per role. */
export function showGigPreset(name: string): Promise<GigPresetDefinition> {
  return gigRequest(`/api/gig/presets/show?name=${encodeURIComponent(name)}`);
}

/** Read gig's cached models or CLI definitions without running discovery. */
export function getGigModels(): Promise<GigModelsDocument> {
  return gigRequest("/api/gig/models");
}

/** Run gig model discovery and return the updated list with any warnings. */
export function refreshGigModels(): Promise<GigModelsDocument> {
  return gigRequest("/api/gig/models/refresh", { method: "POST" });
}

/** Replace the whole preset `name` (creating it when new). A refusal rejects
 *  with gig's message. */
export function putGigPreset(name: string, preset: GigPresetBody): Promise<GigPresetWrite> {
  return gigPost("put", { name, preset });
}

/** Copy any preset (shipped included) to a new user preset. */
export function duplicateGigPreset(from: string, to: string, description: string): Promise<GigPresetWrite> {
  return gigPost("duplicate", { from, to, description });
}

/** Rename a user preset; tab, group and workspace options naming it follow. */
export function renameGigPreset(from: string, to: string): Promise<GigPresetWrite> {
  return gigPost("rename", { from, to });
}

/** Delete a user preset; tab, group and workspace options naming it are cleared. */
export function deleteGigPreset(name: string): Promise<GigPresetWrite> {
  return gigPost("delete", { name });
}

/** Set the machine default; `null` clears it (gig's built-in applies). */
export function setGigMachineDefault(name: string | null): Promise<GigPresetWrite> {
  return gigPost("use", { name });
}

/** Read CLI metadata, non-secret auth readiness, and install/upgrade methods. */
export function getGigClisStatus(): Promise<GigClisStatusDocument> {
  return gigRequest("/api/gig/clis/status");
}

/** Read local non-secret rate-limit quota windows via `gig quota --json`. */
export function getGigQuota(): Promise<GigQuotaDocument> {
  return gigRequest("/api/gig/quota");
}

/** Install a CLI or its separate ACP adapter via `gig clis install`. */
export function installGigCli(req: GigCliActionRequest): Promise<GigCliActionResult> {
  return gigRequest("/api/gig/clis/install", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  });
}

/** Upgrade a CLI or its separate ACP adapter via `gig clis upgrade`. */
export function upgradeGigCli(req: GigCliActionRequest): Promise<GigCliActionResult> {
  return gigRequest("/api/gig/clis/upgrade", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  });
}

/** Read MCP server listings and verification status across installed CLIs. */
export function getGigMcp(): Promise<GigMcpDocument> {
  return gigRequest("/api/gig/mcp");
}

/** Install a tool-owned MCP server across installed or targeted CLIs. */
export function installGigMcp(req: GigMcpInstallRequest): Promise<GigMcpInstallResult> {
  return gigRequest("/api/gig/mcp/install", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  });
}

/** Remove tool-owned MCP server entries across installed or targeted CLIs. */
export function removeGigMcp(req: GigMcpRemoveRequest): Promise<GigMcpRemoveResult> {
  return gigRequest("/api/gig/mcp/remove", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  });
}

// --- Instance accent color (per-instance "host color", scalar) ---

/** The explicit fixed cell or legacy host-color alias, or null when unset.
 *  Shell-only initial assignment is handled by InstanceAccentProvider. */
export async function getInstanceColor(): Promise<string | null> {
  const entries = await getSettingsEntries();
  return nullableStringSetting(settingValue(entries, "instance_color"));
}

export async function setInstanceColor(color: string | null): Promise<void> {
  await postSettings({ instance_color: color });
}

export async function initInstanceColor(color: string): Promise<string> {
  const res = await hostFetch("/api/settings/instance-color/init", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ value: color }),
  });
  if (!res.ok) await throwOnError(res);
  const body: { value: string } = await res.json();
  return body.value;
}

// --- Instance name (host-scoped scalar setting) ---

export async function setInstanceName(name: string | null): Promise<void> {
  await postSettings({ instance_name: name });
}

// --- Web Push ---

/** Fetch the server's VAPID public key (base64url) for pushManager.subscribe. */
export async function getVapidPublicKey(): Promise<string> {
  const res = await deduplicatedFetch("/api/push/vapid-public-key");
  if (!res.ok) await throwOnError(res);
  const data: { key: string } = await res.json();
  return data.key;
}

/** POST a browser PushSubscription (its JSON form) to the server's store. */
export async function subscribePush(subscription: PushSubscriptionJSON): Promise<void> {
  const res = await hostFetch("/api/push/subscribe", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(subscription),
  });
  if (!res.ok) await throwOnError(res);
}

// --- Riff (web-UI agent spawn) ---

/** A riff preset summary for the spawn dialog's dropdown, mirroring the backend
 *  `GET /api/riff/presets` shape. `layout` is the empty string when unset. */
export type RiffPreset = {
  name: string;
  layout: string;
  paneCount: number;
};

export type WorktreeLaunchOpts = {
  worktreeBase?: string;
  worktreeFetch?: boolean;
  worktreeBranch?: string;
  checkoutBranch?: string;
  worktreePr?: string;
  worktreeTemp?: string;
  worktreeNoInit?: boolean;
  worktreeInit?: boolean;
  cwd?: string;
};

export interface WtHeadInfo {
  branch: string;
  sha: string;
  detached: boolean;
  ahead: number;
  behind: number;
}

export interface WtWorktreeRef {
  name: string;
  path: string;
}

export interface WtBranchEntry {
  name: string;
  kind: "local" | "remote";
  sha: string;
  subject?: string;
  worktree?: WtWorktreeRef;
}

export interface WtTagEntry {
  name: string;
  sha: string;
  subject?: string;
}

export interface WtPrEntry {
  number: number;
  title?: string;
  branch: string;
  state: string;
  ci?: string;
  isFork?: boolean;
}

export type WtTargetsResponse =
  | { inGitRepo: false }
  | {
      inGitRepo: true;
      repoRoot: string;
      head: WtHeadInfo;
      defaultBase: string;
      branches: WtBranchEntry[];
      tags: WtTagEntry[];
      prs: WtPrEntry[];
    };

export type ForkWhere = "checkout" | "worktree";

export type RiffPreflight = {
  riffPresets: RiffPreset[];
  roles: string[];
  agentPresets?: FabAgentPreset[];
  agentPresetInherited?: { name: string; from: "group" | "workspace" };
};

/** Fetch the riff presets and gig roles for `session`'s repo. */
export async function getRiffPresets(
  server: string,
  session: string,
): Promise<RiffPreflight> {
  const res = await deduplicatedFetch(
    withServer(`/api/riff/presets?session=${encodeURIComponent(session)}`, server),
  );
  if (!res.ok) await throwOnError(res);
  const data: {
    riff_presets?: RiffPreset[];
    roles?: string[];
    agent_presets?: FabAgentPreset[];
    agent_preset_inherited?: { name: string; from: "group" | "workspace" };
  } = await res.json();
  return {
    riffPresets: data.riff_presets ?? [],
    roles: data.roles ?? [],
    agentPresets: data.agent_presets,
    agentPresetInherited: data.agent_preset_inherited,
  };
}

// --- Cron (the operator clock: entries + derived fire facts + delivery log) ---

/** One cron schedule on the wire (the on-disk YAML's kind + params, camelCase).
 *  Which param fields are populated depends on `kind`: every → `interval`,
 *  backoff → `min`/`max`, cron → `expr`, once → `at`. */
export interface CronSchedule {
  kind: string;
  interval?: string;
  min?: string;
  max?: string;
  expr?: string;
  /** The one-shot's fire time (unix seconds). Read shape always carries it for
   *  kind `once`; a create/edit body sends it OR `in`, never both. */
  at?: number;
  /** Request-only: a Go duration ("20m") the server resolves to `at` against
   *  its own clock. Never present on a read. */
  in?: string;
}

/** Optional wake-on-event clause (`wake_on` in the entry file). */
export interface CronWakeOn {
  event: string;
  group?: string;
  scope?: string;
  debounce?: string;
}

/** One cron entry as GET /api/cron serves it: the intent fields plus the
 *  derived facts. `lastFired` is unix seconds, 0 = never; `nextFire` is
 *  present only when the evaluator computed one (absent = "unknown"). On a
 *  timed one-shot `nextFire` equals `schedule.at` until the fire is logged,
 *  then it is absent. */
export interface CronEntry {
  server?: string;
  id: string;
  name?: string;
  /** Present (`"operator-loop"`) on the target-less operator-loop entry: it
   *  fires a daemon function rather than typing `payload` into a `target`, so
   *  both are empty on it. */
  run?: string;
  schedule: CronSchedule;
  wakeOn?: CronWakeOn;
  target: { kind: string; role?: string; session?: string; pane?: string; server?: string };
  payload: string;
  deliver?: string;
  ifAbsent?: string;
  /** Respawn argv for `ifAbsent: "respawn"` — present only when stored. */
  respawn?: string[];
  pinned?: boolean;
  /** Effective mute state — the stored flag OR an unexpired lease, resolved
   *  server-side. Consumers key dimming on this without knowing about leases. */
  muted?: boolean;
  /** Mute-lease expiry (unix seconds), present only while a lease is stored —
   *  check it against the fetch time: an expired value means the entry is
   *  already unmuted (the server reports `muted: false` then). */
  mutedUntil?: number;
  lastFired: number;
  nextFire?: number;
  rung?: number;
  orphaned?: boolean;
  /** Orphan facts, present only while `orphaned` is true and the evaluator
   *  derived them: `orphanedSince` is when the target went absent (unix
   *  seconds), `expiresAt` is when the orphan TTL reaps the entry. */
  orphanedSince?: number;
  expiresAt?: number;
}

/** One delivery-log line from GET /api/cron's `deliveries` array
 *  (most-recent-first, capped server-side). `name` is joined from the entry
 *  when it still exists, else it is the name the log line itself recorded (a
 *  fired `once` entry is removed, and its line keeps the name) — empty for
 *  any other since-deleted entry. */
export interface CronDelivery {
  server?: string;
  ts: number;
  entry: string;
  name?: string;
  target: string;
  targetServer?: string;
  reason: string;
  outcome: string;
  /** Whole seconds between a `once` entry's scheduled time and the tick that
   *  wrote this line; present only when positive. */
  late?: number;
  event?: string;
  /** Operator-loop run id behind a `ran`/`run-failed`/`run-lost` outcome;
   *  `runLog` is that run's log file path and `transcript` the provider
   *  transcript path — each present only while the run record still exists. */
  run?: string;
  runLog?: string;
  transcript?: string;
}

export interface CronListResponse {
  entries: CronEntry[];
  deliveries: CronDelivery[];
}

/** GET /api/cron?server=<slug> — the one read endpoint for everything cron on
 *  a server (entries + derived fire facts + recent deliveries). Tolerant
 *  parse: absent arrays read as empty. */
export async function getCron(server: string): Promise<CronListResponse> {
  const res = await deduplicatedFetch(withServer("/api/cron", server));
  if (!res.ok) await throwOnError(res);
  const data = (await res.json()) as { entries?: CronEntry[]; deliveries?: CronDelivery[] };
  return { entries: data.entries ?? [], deliveries: data.deliveries ?? [] };
}

function isOperatorNote(v: unknown): v is OperatorNote {
  return (
    typeof v === "object" &&
    v !== null &&
    "at" in v &&
    typeof v.at === "number" &&
    "by" in v &&
    typeof v.by === "string" &&
    "text" in v &&
    typeof v.text === "string"
  );
}

/** GET /api/operator/notes?server=<slug>&id=<item-id> — every note of one
 *  tracked item, oldest → newest. Rejects with an ApiError on 400/404 (an
 *  unknown item or no operator state file); malformed notes are dropped. */
export async function getOperatorNotes(server: string, id: string): Promise<OperatorNote[]> {
  const res = await deduplicatedFetch(
    `${withServer("/api/operator/notes", server)}&id=${encodeURIComponent(id)}`,
  );
  if (!res.ok) await throwOnError(res);
  const data: unknown = await res.json();
  const notes = typeof data === "object" && data !== null && "notes" in data ? data.notes : null;
  return Array.isArray(notes) ? notes.filter(isOperatorNote) : [];
}

/** POST /api/operator/notes {server, id, text} — append a `by: user` note to
 *  one tracked item of rk's operator state file. Resolves with the stored note
 *  (trimmed text); a validation failure (empty, over the cap), an unknown item
 *  or a server without an rk state file rejects with the server's message. */
export async function postOperatorNote(
  server: string,
  id: string,
  text: string,
): Promise<OperatorNote> {
  const res = await hostFetch("/api/operator/notes", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ server, id, text }),
  });
  if (!res.ok) await throwOnError(res);
  const data: unknown = await res.json();
  const note = typeof data === "object" && data !== null && "note" in data ? data.note : null;
  if (!isOperatorNote(note)) throw new Error("malformed note receipt");
  return note;
}

/** One condition or event a fire's check reported, keyed by item id. `kind`
 *  selects which of the optional fields the check set (the backend emits
 *  exactly that set per kind). */
export interface OperatorCheckDelta {
  kind: string;
  id: string;
  pane?: string;
  age?: string;
  from?: string | null;
  to?: string | null;
  duration?: string | null;
  dep?: string;
  error?: string;
  command?: string | null;
  found?: string | null;
  instruction?: string;
  at?: string;
  fields?: Record<string, { from: unknown; to: unknown }>;
}

/** A non-gating check observation (e.g. a paused item's failure streak). */
export interface OperatorCheckNotice {
  id: string;
  kind: string;
  error: string;
  failures: number;
}

/** The check record joined to an Activity row; `items` counts distinct item
 *  ids across `changes` and `open`. */
export interface OperatorActivityCheck {
  checked_at: string;
  changed: boolean;
  changes: OperatorCheckDelta[];
  open: OperatorCheckDelta[];
  notices: OperatorCheckNotice[];
  items: number;
}

/** A reason the fire's judgment set dropped because its kind had gone quiet on
 *  the item; `quiet` is the consecutive quiet-run count that tripped it. */
export interface OperatorSuppression {
  id: string;
  kind: string;
  reason: string;
  quiet: number;
}

/** The run record joined to an Activity row. `pass.actions` > 0 with no
 *  `outcome` is a mechanical-only pass. */
export interface OperatorActivityRun {
  id: string;
  pass?: { actions: number; escalations?: string[]; busy?: boolean; error?: string };
  suppressed?: OperatorSuppression[];
  outcome?: string;
  lost?: string;
  exit_code?: number;
  started_at?: string;
  ended_at?: string;
  duration_s: number;
  has_brief: boolean;
  has_log: boolean;
}

/** One fire. `reason` is the raw fire reason (`schedule`, `wake`,
 *  `trigger:<why>`), `outcome` the raw loop-line outcome ("" while the run is
 *  in flight), `rung` the backoff-ladder position at the line. */
export interface OperatorActivityRow {
  server?: string;
  ts: number;
  entry: string;
  reason: string;
  outcome: string;
  rung: number;
  fire?: string;
  running?: boolean;
  check?: OperatorActivityCheck;
  run?: OperatorActivityRun;
}

export interface OperatorActivityResponse {
  server: string;
  in_flight: { id: string; started_at: string } | null;
  rows: OperatorActivityRow[];
}

/** GET /api/operator/activity?server=<slug> — the operator loop's fires,
 *  newest first, each joined with its check and run records. Tolerant parse:
 *  absent rows read as empty. */
export async function getOperatorActivity(server: string): Promise<OperatorActivityResponse> {
  const res = await deduplicatedFetch(withServer("/api/operator/activity", server));
  if (!res.ok) await throwOnError(res);
  const data = (await res.json()) as Partial<OperatorActivityResponse>;
  return { server: data.server ?? server, in_flight: data.in_flight ?? null, rows: data.rows ?? [] };
}

/** One run file's text and whether the server cut it at its cap. */
export interface OperatorRunFile {
  text: string;
  truncated: boolean;
}

/** GET /api/operator/runs/<server>/<id>/brief|log — the raw contents (a brief's
 *  head, a log's tail) with `X-Rk-Truncated` read into `truncated`. Rejects
 *  with an ApiError on 404 (a pruned run) or 400. */
export async function getOperatorRunFile(
  server: string,
  id: string,
  kind: "brief" | "log",
): Promise<OperatorRunFile> {
  const res = await hostFetch(
    `/api/operator/runs/${encodeURIComponent(server)}/${encodeURIComponent(id)}/${kind}`,
  );
  if (!res.ok) await throwOnError(res);
  return { text: await res.text(), truncated: res.headers.get("X-Rk-Truncated") === "true" };
}

/** POST /api/operator/wake {server[, reason]} — the trigger door: the next cron
 *  tick runs one check (and a run only if something changed). An omitted
 *  reason is `manual` server-side. */
export async function postOperatorWake(server: string, reason?: string): Promise<void> {
  const res = await hostFetch("/api/operator/wake", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(reason ? { server, reason } : { server }),
  });
  if (!res.ok) await throwOnError(res);
}

/** Body for POST /api/cron/create — the `rk cron add` schema fields in
 *  camelCase. `target` defaults server-side only through validation, so the
 *  caller always sends one (the dialog targets role "operator"). A `once`
 *  schedule carries exactly one of `in` / `at`, and an absent `deliver` on it
 *  is stored as `when-idle` (`immediate` for every other kind). */
export interface CronCreateBody {
  name?: string;
  schedule: CronSchedule;
  target: CronEntry["target"];
  payload: string;
  deliver?: string;
  ifAbsent?: string;
  pinned?: boolean;
}

/** POST /api/cron/create — 201 with the created entry (assigned id included);
 *  a validation failure rejects with the server's 400 error text. */
export async function createCron(server: string, body: CronCreateBody): Promise<CronEntry> {
  const res = await hostFetch(withServer("/api/cron/create", server), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/** POST /api/cron/mute — `{id, muted}`, plus `for` when `forDuration` is
 *  given: a Go duration string setting a mute lease that expires on its own.
 *  Absent keeps the flag-only behavior (also the shape for unmute, which
 *  clears any stored lease server-side). 404 on an unknown id. */
export async function muteCron(
  server: string,
  id: string,
  muted: boolean,
  forDuration?: string,
): Promise<{ ok: boolean }> {
  const body: { id: string; muted: boolean; for?: string } = { id, muted };
  if (forDuration !== undefined) body.for = forDuration;
  const res = await hostFetch(withServer("/api/cron/mute", server), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/** Body for POST /api/cron/edit — only the fields being changed, alongside
 *  `id`. `respawn: []` clears the stored argv. A `once` schedule here re-arms
 *  the entry (same `in` / `at` rule as create); omit `schedule` to keep the
 *  stored time. */
export interface CronEditBody {
  id: string;
  name?: string;
  schedule?: CronSchedule;
  deliver?: string;
  ifAbsent?: string;
  respawn?: string[];
}

/** POST /api/cron/edit — 200 with the updated entry; 400 carries the server's
 *  validation text; 409 when a cron tick is in progress (retryable). */
export async function editCron(server: string, body: CronEditBody): Promise<CronEntry> {
  const res = await hostFetch(withServer("/api/cron/edit", server), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/** POST /api/cron/pin — `{id, pinned}`, mirroring mute's contract exactly.
 *  404 on an unknown id. */
export async function pinCron(
  server: string,
  id: string,
  pinned: boolean,
): Promise<{ ok: boolean }> {
  const res = await hostFetch(withServer("/api/cron/pin", server), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ id, pinned }),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/** POST /api/cron/delete — `{id}`. 404 on an unknown id. */
export async function deleteCron(server: string, id: string): Promise<{ ok: boolean }> {
  const res = await hostFetch(withServer("/api/cron/delete", server), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ id }),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

// --- Embedded Tailscale (tsnet) ---

export async function getTailscaleStatus(): Promise<TailscaleSignal> {
  const res = await hostFetch("/api/tailscale/status");
  if (!res.ok) await throwOnError(res);
  return narrowTailscaleSignal(await res.json());
}

export async function postTailscaleLogout(): Promise<TailscaleSignal> {
  const res = await hostFetch("/api/tailscale/logout", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({}),
  });
  if (!res.ok) await throwOnError(res);
  return narrowTailscaleSignal(await res.json());
}

export async function postTailscaleRename(hostname: string | null): Promise<TailscaleSignal> {
  const res = await hostFetch("/api/tailscale/rename", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ hostname }),
  });
  if (!res.ok) await throwOnError(res);
  return narrowTailscaleSignal(await res.json());
}

export async function postTailscaleRetry(): Promise<TailscaleSignal> {
  const res = await hostFetch("/api/tailscale/retry", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({}),
  });
  if (!res.ok) await throwOnError(res);
  return narrowTailscaleSignal(await res.json());
}

// --- Unified Remote Hosts (~/.config/hexokit/hosts.yaml) ---

export type HostTransport = "tailnet" | "https" | "http";

export interface HostSelfInfo {
  hostname: string;
  instanceName?: string;
  canonicalUrl?: string;
  version?: string;
  os: string;
}

export interface HostListEntry {
  hostId?: string;
  name: string;
  instanceColor?: string;
  url: string;
  canonicalUrl?: string;
  transport: HostTransport;
  verified?: boolean;
  default?: boolean;
}

export interface HostsListResponse {
  self: HostSelfInfo;
  hosts: HostListEntry[];
}

export interface HostAddRequest {
  url: string;
  name?: string;
  noProbe?: boolean;
  offline?: boolean;
}

export interface HostAddResponse {
  host: HostListEntry;
  probed: boolean;
  existing: boolean;
  warning?: string;
}

export interface HostCheckResult {
  name: string;
  url: string;
  transport: HostTransport;
  reachable: boolean;
  version?: string;
  canonicalUrl?: string;
  storedCanonicalUrl?: string;
  drift: boolean;
  autoSwitched?: boolean;
  previousUrl?: string;
  latencyMs?: number;
  error?: string;
}

function isObjectRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function parseHostTransport(value: unknown): HostTransport | null {
  switch (value) {
    case "tailnet":
    case "https":
    case "http":
      return value;
    default:
      return null;
  }
}

function parseHostSelfInfo(value: unknown): HostSelfInfo {
  if (!isObjectRecord(value)) return { hostname: "", os: "" };
  return {
    hostname: typeof value.hostname === "string" ? value.hostname : "",
    ...(typeof value.instanceName === "string" ? { instanceName: value.instanceName } : {}),
    ...(typeof value.canonicalUrl === "string" ? { canonicalUrl: value.canonicalUrl } : {}),
    ...(typeof value.version === "string" ? { version: value.version } : {}),
    os: typeof value.os === "string" ? value.os : "",
  };
}

function parseHostListEntry(value: unknown): HostListEntry | null {
  if (!isObjectRecord(value)) return null;
  const transport = parseHostTransport(value.transport);
  if (typeof value.name !== "string" || typeof value.url !== "string" || transport === null) {
    return null;
  }
  return {
    ...(typeof value.hostId === "string" && value.hostId !== "" ? { hostId: value.hostId } : {}),
    name: value.name,
    ...(typeof value.instanceColor === "string" && value.instanceColor !== ""
      ? { instanceColor: value.instanceColor }
      : {}),
    url: value.url,
    ...(typeof value.canonicalUrl === "string" ? { canonicalUrl: value.canonicalUrl } : {}),
    transport,
    ...(typeof value.verified === "boolean" ? { verified: value.verified } : {}),
    ...(value.default === true ? { default: true } : {}),
  };
}

function parseHostCheckResult(value: unknown): HostCheckResult | null {
  if (!isObjectRecord(value)) return null;
  const transport = parseHostTransport(value.transport);
  if (typeof value.name !== "string" || typeof value.url !== "string" || transport === null) {
    return null;
  }
  return {
    name: value.name,
    url: value.url,
    transport,
    reachable: value.reachable === true,
    ...(typeof value.version === "string" ? { version: value.version } : {}),
    ...(typeof value.canonicalUrl === "string" ? { canonicalUrl: value.canonicalUrl } : {}),
    ...(typeof value.storedCanonicalUrl === "string" ? { storedCanonicalUrl: value.storedCanonicalUrl } : {}),
    drift: value.drift === true,
    ...(value.autoSwitched === true ? { autoSwitched: true } : {}),
    ...(typeof value.previousUrl === "string" ? { previousUrl: value.previousUrl } : {}),
    ...(typeof value.latencyMs === "number" && Number.isFinite(value.latencyMs) ? { latencyMs: value.latencyMs } : {}),
    ...(typeof value.error === "string" ? { error: value.error } : {}),
  };
}

export async function getHosts(): Promise<HostsListResponse> {
  const res = await hostFetch("/api/hosts");
  if (!res.ok) await throwOnError(res);
  const data: unknown = await res.json();
  if (!isObjectRecord(data)) return { self: { hostname: "", os: "" }, hosts: [] };
  const rawHosts = Array.isArray(data.hosts) ? data.hosts : [];
  return {
    self: parseHostSelfInfo(data.self),
    hosts: rawHosts.map(parseHostListEntry).filter((entry): entry is HostListEntry => entry !== null),
  };
}

export async function addHost(req: HostAddRequest): Promise<HostAddResponse> {
  const res = await hostFetch("/api/hosts/add", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export async function removeHost(name: string): Promise<{ removed: boolean; name: string }> {
  const res = await hostFetch("/api/hosts/remove", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name }),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export async function checkHosts(req?: {
  name?: string;
  names?: string[];
}): Promise<{ results: HostCheckResult[] }> {
  const res = await hostFetch("/api/hosts/check", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req ?? {}),
  });
  if (!res.ok) await throwOnError(res);
  const data: unknown = await res.json();
  const rawResults = isObjectRecord(data) && Array.isArray(data.results) ? data.results : [];
  return {
    results: rawResults
      .map(parseHostCheckResult)
      .filter((entry): entry is HostCheckResult => entry !== null),
  };
}

export async function updateHostUrl(req: {
  name: string;
  url: string;
}): Promise<{ host: HostListEntry }> {
  const res = await hostFetch("/api/hosts/update-url", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

const REMOTE_HEALTH_PROBE_TIMEOUT_MS = 5000;

/** Normalize a user-supplied URL to a safe HTTP(S) origin without credentials. */
export function normalizeRemoteOrigin(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) throw new Error("Enter a host URL");
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error("Enter a valid http:// or https:// URL");
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error("Host URL must use http:// or https://");
  }
  if (parsed.username !== "" || parsed.password !== "") {
    throw new Error("Host URL must not include credentials");
  }
  if (parsed.origin === "null") {
    throw new Error("Enter a valid http:// or https:// URL");
  }
  return parsed.origin;
}

/** Validate an external URL for safe http/https navigation (blocks javascript: etc). */
export function safeHttpUrl(raw: string): string | null {
  if (!raw) return null;
  try {
    const parsed = new URL(raw);
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return null;
    if (parsed.pathname === "/" && !parsed.search && !parsed.hash) return parsed.origin;
    return parsed.toString();
  } catch {
    return null;
  }
}

function isHealthResponseBody(data: unknown): data is HealthResponse {
  return (
    typeof data === "object" &&
    data !== null &&
    "status" in data &&
    data.status === "ok" &&
    "hostname" in data &&
    typeof data.hostname === "string"
  );
}

/**
 * Probe `GET <origin>/api/health` directly from the browser for live `+ Add host`
 * preview. Normalizes the origin, enforces a 5 s timeout + optional AbortSignal,
 * and requires HTTP 200 with `status === "ok"`.
 */
export async function probeRemoteHealth(
  origin: string,
  signal?: AbortSignal,
): Promise<HealthResponse> {
  const normalized = normalizeRemoteOrigin(origin);
  if (signal?.aborted) {
    throw new DOMException("Aborted", "AbortError");
  }
  const controller = new AbortController();
  const onAbort = () => controller.abort(signal?.reason);
  signal?.addEventListener("abort", onAbort, { once: true });
  const timer = setTimeout(() => controller.abort(new Error("Health probe timed out")), REMOTE_HEALTH_PROBE_TIMEOUT_MS);
  try {
    const res = await fetch(`${normalized}/api/health`, {
      headers: { Accept: "application/json" },
      signal: controller.signal,
    });
    if (!res.ok) {
      throw new Error(`Health probe returned HTTP ${res.status}`);
    }
    const data: unknown = await res.json();
    if (!isHealthResponseBody(data)) {
      throw new Error("Unexpected /api/health response");
    }
    return data;
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener("abort", onAbort);
  }
}

// --- hop personal repo registry (Constitution III) ---

export type HopStatus = "missing" | "unconfigured" | "ready";

export interface HopWorktree {
  name: string;
  path: string;
  dirty: boolean;
  unpushed: number;
}

export interface HopRepo {
  name: string;
  path: string;
  url: string;
  group: string;
  cloned: boolean;
  worktrees?: HopWorktree[];
}

export interface HopReposResponse {
  status: HopStatus;
  configPath?: string;
  repos: HopRepo[];
}

export interface HopScanOptions {
  depth?: number;
  group?: string;
  dryRun?: boolean;
}

export interface HopScanResponse extends HopReposResponse {
  output?: string;
  dryRun?: boolean;
}

export interface HopCloneResponse {
  ok: boolean;
  repo: HopRepo;
}

export type CloneHopTarget =
  | string
  | { name: string }
  | { url: string; group?: string; overrideName?: string };

function isHopStatus(value: unknown): value is HopStatus {
  return value === "missing" || value === "unconfigured" || value === "ready";
}

function parseHopWorktree(raw: unknown): HopWorktree | null {
  if (!isObjectRecord(raw)) return null;
  if (typeof raw.name !== "string" || typeof raw.path !== "string") {
    return null;
  }
  return {
    name: raw.name,
    path: raw.path,
    dirty: raw.dirty === true,
    unpushed: typeof raw.unpushed === "number" ? raw.unpushed : 0,
  };
}

function parseHopRepo(raw: unknown): HopRepo | null {
  if (!isObjectRecord(raw)) return null;
  if (
    typeof raw.name !== "string" ||
    typeof raw.path !== "string" ||
    typeof raw.group !== "string"
  ) {
    return null;
  }
  let worktrees: HopWorktree[] | undefined;
  if (Array.isArray(raw.worktrees)) {
    const parsed: HopWorktree[] = [];
    for (const item of raw.worktrees) {
      const wt = parseHopWorktree(item);
      if (wt) parsed.push(wt);
    }
    if (parsed.length > 0) {
      worktrees = parsed;
    }
  }
  return {
    name: raw.name,
    path: raw.path,
    url: typeof raw.url === "string" ? raw.url : "",
    group: raw.group,
    cloned: raw.cloned === true,
    ...(worktrees ? { worktrees } : {}),
  };
}

function parseHopReposResponse(raw: unknown): HopReposResponse {
  if (!isObjectRecord(raw) || !isHopStatus(raw.status)) {
    return { status: "missing", repos: [] };
  }
  const repos: HopRepo[] = [];
  if (Array.isArray(raw.repos)) {
    for (const item of raw.repos) {
      const repo = parseHopRepo(item);
      if (repo) repos.push(repo);
    }
  }
  return {
    status: raw.status,
    ...(typeof raw.configPath === "string" && raw.configPath !== ""
      ? { configPath: raw.configPath }
      : {}),
    repos,
  };
}

/**
 * Fetch the local `hop` registry status & repo list via GET /api/hop/repos.
 * Degrades cleanly to `{ status: "missing", repos: [] }` on 404/network error
 * so older daemons or offline states never break workspace creation sheets.
 */
export async function getHopRepos(
  opts?: { trees?: boolean },
  conn?: HostConnection,
): Promise<HopReposResponse> {
  try {
    const url = opts?.trees ? "/api/hop/repos?trees=1" : "/api/hop/repos";
    const res = await deduplicatedFetch(url, undefined, conn);
    if (!res.ok) return { status: "missing", repos: [] };
    const body: unknown = await res.json();
    return parseHopReposResponse(body);
  } catch {
    return { status: "missing", repos: [] };
  }
}

export async function scanHopRepos(
  dir: string,
  depthOrOpts?: number | HopScanOptions,
  conn?: HostConnection,
): Promise<HopScanResponse> {
  const opts: HopScanOptions =
    typeof depthOrOpts === "number" ? { depth: depthOrOpts } : (depthOrOpts ?? {});
  const payload: { dir: string; depth?: number; group?: string; dryRun?: boolean } = { dir };
  if (opts.depth !== undefined) payload.depth = opts.depth;
  if (opts.group) payload.group = opts.group;
  if (opts.dryRun !== undefined) payload.dryRun = opts.dryRun;
  const res = await hostFetch(
    "/api/hop/scan",
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    },
    conn,
  );
  if (!res.ok) await throwOnError(res);
  const raw: unknown = await res.json();
  const parsed = parseHopReposResponse(raw);
  const output = isObjectRecord(raw) && typeof raw.output === "string" ? raw.output : undefined;
  const dryRun = isObjectRecord(raw) && raw.dryRun === true ? true : undefined;
  return {
    ...parsed,
    ...(output !== undefined ? { output } : {}),
    ...(dryRun !== undefined ? { dryRun } : {}),
  };
}

export async function addHopRepo(dir: string, group?: string): Promise<HopScanResponse> {
  const payload: { dir: string; group?: string } = { dir };
  if (group) payload.group = group;
  const res = await hostFetch("/api/hop/add", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  if (!res.ok) await throwOnError(res);
  const raw: unknown = await res.json();
  const parsed = parseHopReposResponse(raw);
  const output = isObjectRecord(raw) && typeof raw.output === "string" ? raw.output : undefined;
  return output !== undefined ? { ...parsed, output } : parsed;
}

export async function cloneHopRepo(target: CloneHopTarget): Promise<HopCloneResponse> {
  const payload = typeof target === "string" ? { name: target } : target;
  const res = await hostFetch("/api/hop/clone", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  if (!res.ok) await throwOnError(res);
  const raw: unknown = await res.json();
  if (!isObjectRecord(raw) || raw.ok !== true) {
    throw new Error("Invalid /api/hop/clone response");
  }
  const repo = parseHopRepo(raw.repo);
  if (!repo) {
    throw new Error("Invalid /api/hop/clone repo payload");
  }
  return { ok: true, repo };
}

export async function removeHopRepo(name: string): Promise<HopReposResponse> {
  const res = await hostFetch("/api/hop/rm", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name }),
  });
  if (!res.ok) await throwOnError(res);
  const raw: unknown = await res.json();
  return parseHopReposResponse(raw);
}

// ---- Plans -----------------------------------------------------------------

export type BlockerType =
  | "decision"
  | "gate"
  | "stuck_agent"
  | "upstream_drift"
  | "canceled_edge"
  | "scope_exception"
  | "choose_execution_mode"
  | "operator_hold"
  | "base_branch_mismatch";

export interface PlanBaseBranchMismatch {
  pr_number?: number;
  pr_url?: string;
  pr_base: string;
  dispatched_base?: string;
  policy_base: string;
  message: string;
  options?: string[];
}

export type LaunchErrorPhase =
  | "preflight"
  | "worktree_create"
  | "worktree_init"
  | "spawn"
  | "retry";

export interface PlanAttemptError {
  code?: string;
  phase?: LaunchErrorPhase | string;
  message: string;
  occurred_at: string;
  attempt_seq?: number;
  worktree_path?: string;
  retry_mode?: string;
}

export interface PlanWorktreeView {
  path?: string;
  name?: string;
  branch?: string;
  exists: boolean;
  retained: boolean;
  live_worker: boolean;
  dirty: boolean;
  modified_count: number;
  untracked_count: number;
  unpushed_commits: number;
  has_upstream: boolean;
  sample_dirty_files?: string[];
  can_safe_cleanup: boolean;
  cleanup_blocked_reason?: string;
  error?: string;
}

export type PreflightStatus = "ok" | "warning" | "error";
export type WorktreeInitSource = "none" | "repo_envrc" | "host_env";

export interface PreflightCheck {
  code: string;
  severity: PreflightStatus;
  message: string;
  remediation?: string;
}

export interface PlanLaunchPreflightView {
  status: PreflightStatus;
  code?: string;
  message?: string;
  remediation?: string;
  repo_name?: string;
  repo_path?: string;
  repo_resolved: boolean;
  repo_recovery?: RepoRecoveryView;
  base_branch?: string;
  base_source?: string;
  execution_mode?: string;
  execution_mode_source?: string;
  has_fab: boolean;
  worktree_init_script?: string;
  worktree_init_source: WorktreeInitSource;
  host_env_sanitized?: boolean;
  checks?: PreflightCheck[];
}

export type QuietPlanState = "complete" | "paused" | "active" | "quiet";
export type QuietActionKind =
  | "none"
  | "resume_dispatch"
  | "open_needs_you"
  | "promote_authority"
  | "review_old_base_prs"
  | "assign_operator"
  | "bind_host"
  | "promote_backlog"
  | "inspect_issue";

export interface PlanQuietSummary {
  state: QuietPlanState;
  why: string;
  next_action: string;
  next_action_kind: QuietActionKind;
  target_issue_key?: string;
  eligible_deliver_prs?: number;
  old_base_prs?: number;
}

export type RetryWorktreeMode = "resume" | "fresh";

export type PlanExecutionMode = "fab" | "code" | "agent" | "operator" | "human";

export type PlanExecutionModeSource = "issue" | "plan_default" | "unset";

export interface PlanOperatorClaimView {
  operator_tab_id?: string;
  attempt_seq?: number;
  claimed_at?: string;
  released_at?: string;
  released_reason?: string;
  report_status?: "pass" | "hold";
  report_evidence?: string;
  missing_checks?: string[];
  reported_at?: string;
}

export type BlockerAction = "answer" | "reject" | "retry" | "cancel" | "chart";

export interface PlanExplanation {
  why: string;
  next_to_run: string;
}

export interface BlockerOption {
  label: string;
  detail: string;
  recommended: boolean;
  source: string;
}

export interface UpstreamResult {
  key: string;
  title: string;
  url: string;
  result: string;
}

export type RepoMissingReason =
  | "hop_missing"
  | "hop_unconfigured"
  | "repo_unregistered"
  | "repo_not_cloned"
  | "clone_auth_failed"
  | "clone_failed"
  | "no_repo_configured";

export interface RepoRecoveryView {
  reason: RepoMissingReason | string;
  repo?: string;
  host?: string;
  missing: string;
  remediation?: string;
  clone_url?: string;
  can_clone_by_name: boolean;
  needs_url: boolean;
}

/** One human blocker with everything needed to clear it (`clear_queue`). */
export interface BlockerCard {
  key: string;
  title: string;
  url: string;
  kind: string;
  type: BlockerType;
  unlock_count: number;
  reason: string;
  explanation?: PlanExplanation;
  question: string;
  options: BlockerOption[];
  upstream: UpstreamResult[];
  actions: BlockerAction[];
  repo_recovery?: RepoRecoveryView;
  base_branch_mismatch?: PlanBaseBranchMismatch;
}

export interface PlanCounts {
  needs_you: number;
  ai_ready: number;
  running: number;
  in_review: number;
  waiting_capacity: number;
  blocked: number;
  backlog: number;
  done: number;
}

/** One bound plan. The summary fields are absent when the plan could not be
 *  read: no Linear key, or `error` says why. */
export interface PlanRow {
  slug_id: string;
  org_slug?: string;
  org_name?: string;
  workspaces: string[];
  name?: string;
  url?: string;
  counts?: PlanCounts;
  hitl_quiescent?: boolean;
  plan_complete?: boolean;
  fetched_at?: string;
  stale?: boolean;
  stale_reason?: string;
  rate_limited_until?: string;
  error?: string;
}

export interface PlanList {
  configured: boolean;
  plans: PlanRow[];
}

export type PlanBucket =
  | "HITL_ACTIONABLE"
  | "AI_READY"
  | "AI_RUNNING"
  | "IN_REVIEW"
  | "WAITING_CAPACITY"
  | "BLOCKED"
  | "CONTAINER"
  | "BACKLOG"
  | "DONE"
  | "CANCELED";

export type PlanMergeMode =
  | "merge-auto"
  | "stacked-prs"
  | "cherry-pick-ladder"
  | "integration-branch"
  | "plain";

export type PlanAuthority = "explore" | "build" | "deliver";

export interface PlanProjectPolicy {
  authority: PlanAuthority | string;
  merge_mode: PlanMergeMode | string;
  review_cap: number;
  default_repo?: string;
  owner_host?: string;
  base_branch?: string;
  default_mode?: PlanExecutionMode | string;
  paused?: boolean;
}

export interface PlanPolicyPatch {
  authority?: PlanAuthority;
  merge_mode?: PlanMergeMode;
  review_cap?: number;
  default_repo?: string;
  owner_host?: string;
  base_branch?: string;
  default_mode?: PlanExecutionMode | "";
  paused?: boolean;
}

export interface PlanWorkflowState {
  id: string;
  name: string;
  type: string;
  color?: string;
}

export interface PlanMilestone {
  id: string;
  name: string;
  description?: string;
  target_date?: string;
  sort_order?: number;
}

export interface PlanExecutionHostOption {
  name: string;
  url?: string;
  canonical_url?: string;
  is_local: boolean;
  configured: boolean;
}

export interface PlanExecutionHost {
  current: string;
  owner_host?: string;
  local_host: string;
  is_local: boolean;
  active_workers: string[];
  local_active_attempts?: string[];
  hosts: PlanExecutionHostOption[];
}

export interface PlanExecutionHostResponse {
  project_slug: string;
  owner_host: string;
  previous_owner?: string;
  workspace: string;
  policy: PlanProjectPolicy;
  execution_host: PlanExecutionHost;
  op_id?: string;
  idempotent_replay?: boolean;
}

export interface PlanResultRecord {
  comment_id: string;
  body: string;
  hash: string;
  updated_at: string;
}

export interface PlanPR {
  number: number;
  url: string;
  state: string;
  is_draft?: boolean;
  checks?: string;
  review?: string;
  base_ref_name?: string;
  base_mismatch?: boolean;
  expected_base_branch?: string;
}

export interface PlanTab {
  server: string;
  session: string;
  window_id: string;
  workspace?: string;
  tab_id?: string;
  surface_id?: string;
  url?: string;
  name: string;
  agent_state?: string;
  idle_duration?: string;
  pane_tail?: string;
}

export interface PlanIssue {
  identifier: string;
  title: string;
  url: string;
  description?: string;
  kind: string;
  execution_mode?: PlanExecutionMode | "";
  execution_mode_source?: PlanExecutionModeSource;
  actor?: string;
  repo?: string;
  mode?: string;
  milestone_id?: string;
  milestone_name?: string;
  parent_key?: string;
  has_sub_issues?: boolean;
  state_name?: string;
  canonical_state: string;
  superseded_by?: string;
  created_at?: string;
  started_at?: string;
  completed_at?: string;
  updated_at?: string;
  dispatched_at?: string;
  bucket?: PlanBucket | string;
  unlock_count?: number;
  reason?: string;
  explanation?: PlanExplanation;
  blocks?: string[];
  blocked_by?: string[];
  related?: string[];
  unmet_blockers?: string[];
  canceled_blockers?: string[];
  result?: PlanResultRecord | null;
  tabs: PlanTab[];
  pr: PlanPR | null;
  operator_claim?: PlanOperatorClaimView;
  repo_recovery?: RepoRecoveryView;
  dispatched_base?: string;
  base_branch_mismatch?: PlanBaseBranchMismatch;
  worktree?: PlanWorktreeView;
  preflight?: PlanLaunchPreflightView;
  launch_error?: PlanAttemptError;
  retry_error?: PlanAttemptError;
}

export interface PlanDetail {
  project: {
    slug_id: string;
    org_slug?: string;
    org_name?: string;
    name: string;
    state?: string;
    paused?: boolean;
    url: string;
    content?: string;
    policy?: PlanProjectPolicy;
  };
  milestones?: PlanMilestone[];
  team_states?: PlanWorkflowState[];
  workspaces: string[];
  execution_host?: PlanExecutionHost;
  max_workers?: number;
  issues: PlanIssue[];
  human_queue?: string[];
  clear_queue: BlockerCard[];
  quiet_summary?: PlanQuietSummary;
  hitl_quiescent: boolean;
  plan_complete: boolean;
  fetched_at?: string;
  stale?: boolean;
  stale_reason?: string;
  rate_limited_until?: string;
}

/** Who a write woke. `loop: false` means nothing will consume the wake. */
export interface PlanWakes {
  woke: { workspace: string; loop: boolean }[];
  unreadable: string[];
}

export interface PlanPolicyResponse extends PlanWakes {
  project_slug: string;
  policy: PlanProjectPolicy;
}

export interface PlanChartTab {
  server: string;
  session: string;
  window_id: string;
  workspace?: string;
  tab_id?: string;
  surface_id?: string;
  url?: string;
  created: boolean;
}

/** Plain `fetch`, not the deduplicated one: a refetch after a `plans` event
 *  must not be handed the response of a request sent before the change. */
async function getPlanJSON<T>(url: string): Promise<T> {
  const res = await hostFetch(url);
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export interface PlanBindResponse {
  workspace: string;
  slug_id: string;
  name: string;
  previous: string;
}

export interface PlanDiscoverRow {
  slug_id: string;
  name: string;
  state: string;
  url: string;
  org_slug?: string;
  org_name?: string;
  updated_at: string;
  linked: boolean;
  bound_workspaces?: string[];
}

export interface PlanDiscoverResponse {
  configured: boolean;
  projects: PlanDiscoverRow[];
}

export interface PlanLinkResponse {
  slug_id: string;
  name: string;
  org_slug?: string;
  org_name?: string;
  label: string;
  linked: boolean;
  changed: boolean;
}

export function listPlans(opts?: { includeUnbound?: boolean }): Promise<PlanList> {
  const url = opts?.includeUnbound ? "/api/plans?include_unbound=1" : "/api/plans";
  return getPlanJSON<PlanList>(url);
}

export function fetchDiscoverPlans(opts?: {
  account?: string;
  q?: string;
}): Promise<PlanDiscoverResponse> {
  const params = new URLSearchParams();
  if (opts?.account) params.set("account", opts.account);
  if (opts?.q) params.set("q", opts.q);
  const qs = params.toString();
  return getPlanJSON<PlanDiscoverResponse>(qs ? `/api/plans/discover?${qs}` : "/api/plans/discover");
}

export async function linkPlan(
  slug: string,
  opts?: { account?: string },
): Promise<PlanLinkResponse> {
  const res = await hostFetch(`/api/plans/${encodeURIComponent(slug)}/link`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(opts?.account ? { account: opts.account } : {}),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export async function unlinkPlan(
  slug: string,
  opts?: { account?: string },
): Promise<PlanLinkResponse> {
  const res = await hostFetch(`/api/plans/${encodeURIComponent(slug)}/unlink`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(opts?.account ? { account: opts.account } : {}),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export async function bindPlan(slug: string, server: string): Promise<PlanBindResponse> {
  const res = await hostFetch(`/api/plans/${encodeURIComponent(slug)}/bind`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ server }),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export function getPlan(slug: string): Promise<PlanDetail> {
  return getPlanJSON<PlanDetail>(`/api/plans/${encodeURIComponent(slug)}`);
}

export async function refreshPlan(slug: string): Promise<PlanDetail> {
  const res = await hostFetch(`/api/plans/${encodeURIComponent(slug)}/refresh`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({}),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export interface PlanMergePreviewItem {
  issue_key: string;
  title: string;
  pr_number: number;
  pr_url: string;
  base_ref_name?: string;
  is_draft: boolean;
  would_ready_draft: boolean;
  checks?: string;
  merge_mode: string;
}

export interface PlanIneligibleOpenPRPreview {
  issue_key: string;
  title?: string;
  pr_number: number;
  pr_url: string;
  base_ref_name?: string;
  is_draft?: boolean;
  checks?: string;
  reason: string;
}

export interface PlanInFlightWorkerPreview {
  issue_key: string;
  title: string;
  dispatched_base?: string;
  branch?: string;
}

export interface PlanOldBasePRPreview {
  issue_key: string;
  title: string;
  pr_number: number;
  pr_url: string;
  pr_base: string;
  dispatched_base?: string;
  proposed_base: string;
}

export interface PlanPolicyPreview {
  project_slug: string;
  current_policy: PlanProjectPolicy;
  proposed_policy: PlanProjectPolicy;
  authority_preview: {
    enabling_deliver: boolean;
    eligible_immediate_merges: PlanMergePreviewItem[];
    ineligible_open_prs: PlanIneligibleOpenPRPreview[];
    backlog_unchanged_count: number;
    release_authorization_note: string;
  };
  base_branch_preview: {
    changing: boolean;
    previous_base?: string;
    proposed_base?: string;
    forward_only_note: string;
    in_flight_workers_unchanged: PlanInFlightWorkerPreview[];
    old_base_open_prs: PlanOldBasePRPreview[];
  };
}

export async function previewPlanPolicy(
  slug: string,
  patch: PlanPolicyPatch,
): Promise<PlanPolicyPreview> {
  const res = await hostFetch(`/api/plans/${encodeURIComponent(slug)}/policy/preview`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(patch),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export interface PlanWorktreeCleanupResponse {
  issue: string;
  removed: boolean;
  path?: string;
  name?: string;
  branch?: string;
  worktree: PlanWorktreeView;
  op_id?: string;
  idempotent_replay?: boolean;
}

export function cleanupPlanIssueWorktree(
  slug: string,
  key: string,
  opts?: { op_id?: string },
): Promise<PlanWorktreeCleanupResponse> {
  return postPlanIssue<PlanWorktreeCleanupResponse>(slug, key, "worktree/cleanup", opts ?? {});
}

export interface PlanPreflightResponse {
  issue: string;
  preflight: PlanLaunchPreflightView;
}

export function preflightPlanIssue(slug: string, key: string): Promise<PlanPreflightResponse> {
  return postPlanIssue<PlanPreflightResponse>(slug, key, "preflight", {});
}

export async function updatePlanPolicy(
  slug: string,
  patch: PlanPolicyPatch,
): Promise<PlanPolicyResponse> {
  const res = await hostFetch(`/api/plans/${encodeURIComponent(slug)}/policy`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(patch),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export async function updatePlanExecutionHost(
  slug: string,
  req: { host: string; workspace?: string; op_id?: string },
): Promise<PlanExecutionHostResponse> {
  const res = await hostFetch(`/api/plans/${encodeURIComponent(slug)}/execution-host`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export interface PlanRetryResponse extends PlanWakes {
  issue: string;
  state: string;
  worktree_mode?: RetryWorktreeMode | string;
  hint_comment_id?: string;
  op_id?: string;
  idempotent_replay?: boolean;
}

export interface PlanCloneAndRetryRequest {
  repo?: string;
  url?: string;
  group?: string;
  hint?: string;
  op_id?: string;
}

export interface PlanCloneAndRetryResponse extends PlanWakes {
  issue: string;
  state: string;
  cloned_repo: string;
  cloned_path?: string;
  hint_comment_id?: string;
  op_id?: string;
  idempotent_replay?: boolean;
}

/** Generate a stable `op_<ULID>` operation ID for idempotent plan retries. */
export function newPlanOpId(nowMs?: number): string {
  return newGridV2OpId(nowMs);
}

/** True when an error represents an ambiguous transport/timeout drop where the
 *  server may have committed the mutation under `op_id`. */
export function isAmbiguousPlanOpError(err: unknown): boolean {
  if (!(err instanceof ApiError)) return true;
  return err.status === 408 || err.status >= 502;
}

export function getGridOpStatus(opId: string): Promise<OpLookupRespV2> {
  return lookupGridV2Op(opId);
}

export function retryPlanIssue(
  slug: string,
  key: string,
  opts?: { hint?: string; worktree_mode?: RetryWorktreeMode; op_id?: string },
): Promise<PlanRetryResponse> {
  return postPlanIssue<PlanRetryResponse>(slug, key, "retry", opts ?? {});
}

export function cloneAndRetryPlanIssue(
  slug: string,
  key: string,
  req: PlanCloneAndRetryRequest,
): Promise<PlanCloneAndRetryResponse> {
  return postPlanIssue<PlanCloneAndRetryResponse>(slug, key, "clone-and-retry", req);
}

async function postPlanIssue<T>(slug: string, key: string, verb: string, body: object): Promise<T> {
  const res = await hostFetch(
    `/api/plans/${encodeURIComponent(slug)}/issues/${encodeURIComponent(key)}/${verb}`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    },
  );
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export function answerPlanIssue(
  slug: string,
  key: string,
  answer: { result: string; gist: string },
): Promise<PlanWakes> {
  return postPlanIssue<PlanWakes>(slug, key, "answer", answer);
}

export function rejectPlanIssue(
  slug: string,
  key: string,
  reason: string,
): Promise<PlanWakes> {
  return postPlanIssue<PlanWakes>(slug, key, "reject", { reason });
}

export type PlanTargetState = "Backlog" | "Ready" | "Todo" | "Needs Input" | "Canceled";

export interface PlanStateResponse extends PlanWakes {
  issue: string;
  state: string;
  state_name?: string;
  updated_at?: string;
  worker_still_running?: boolean;
  live_tabs?: number;
}

export function movePlanIssue(
  slug: string,
  key: string,
  state: PlanTargetState,
  opts?: { expectedUpdatedAt?: string },
): Promise<PlanStateResponse> {
  const body: { state: PlanTargetState; expected_updated_at?: string } = { state };
  if (opts?.expectedUpdatedAt) {
    body.expected_updated_at = opts.expectedUpdatedAt;
  }
  return postPlanIssue<PlanStateResponse>(slug, key, "state", body);
}

export interface PlanPauseResponse extends PlanWakes {
  project_slug: string;
  paused: boolean;
  project_state: string;
  live_workers: number;
  op_id?: string;
  idempotent_replay?: boolean;
}

export async function pausePlan(
  slug: string,
  paused: boolean,
  opts?: { op_id?: string },
): Promise<PlanPauseResponse> {
  const res = await hostFetch(`/api/plans/${encodeURIComponent(slug)}/pause`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ paused, ...(opts?.op_id ? { op_id: opts.op_id } : {}) }),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export type RetargetStrategy = "keep_issue" | "replace_issue";

export interface RetargetLiveTab {
  tab_id?: string;
  name: string;
  agent_state?: string;
  url?: string;
}

export interface RetargetPRInfo {
  number: number;
  url: string;
  state: string;
  is_draft?: boolean;
  checks?: string;
  review?: string;
}

export interface RetargetWorktreeStatus {
  path?: string;
  exists: boolean;
  branch?: string;
  dirty: boolean;
  modified_count: number;
  untracked_count: number;
  unpushed_commits: number;
  has_upstream: boolean;
  sample_dirty_files?: string[];
  error?: string;
}

export interface RetargetIssuePreview {
  identifier: string;
  title: string;
  canonical_state: string;
  state_name: string;
  execution_mode?: string;
  repo?: string;
  milestone_id?: string;
  milestone_name?: string;
  updated_at: string;
  live_tabs: RetargetLiveTab[];
  branch?: string;
  worktree: RetargetWorktreeStatus;
  pr?: RetargetPRInfo;
  direct_dependents: string[];
  recommended_strategy: RetargetStrategy;
}

export interface RetargetDownstreamIssue {
  identifier: string;
  title: string;
  canonical_state: string;
  milestone_name?: string;
  blocked_by_targets: string[];
  would_move_to_backlog: boolean;
}

export interface RetargetPreviewSummary {
  live_worker_count: number;
  open_pr_count: number;
  dirty_worktree_count: number;
  unpushed_worktree_count: number;
  downstream_count: number;
  later_wave_backlog_count: number;
  already_paused: boolean;
}

export interface PlanRetargetPreviewResponse {
  project_slug: string;
  project_name: string;
  paused: boolean;
  affected_issues: RetargetIssuePreview[];
  downstream_blockers: RetargetDownstreamIssue[];
  summary: RetargetPreviewSummary;
}

export async function previewPlanRetarget(
  slug: string,
  req?: { issue_keys?: string[]; keep_later_waves_backlog?: boolean },
): Promise<PlanRetargetPreviewResponse> {
  const res = await hostFetch(`/api/plans/${encodeURIComponent(slug)}/retarget/preview`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req ?? {}),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export interface PlanRetargetTargetInput {
  issue_key: string;
  strategy: RetargetStrategy;
  expected_updated_at?: string;
  target_state?: "Backlog" | "Ready" | "Todo";
  reason?: string;
  replacement_title?: string;
  replacement_description?: string;
  replacement_repo?: string;
  replacement_mode?: PlanExecutionMode;
  replacement_state?: "Backlog" | "Ready" | "Todo";
}

export interface PlanRetargetApplyRequest {
  op_id?: string;
  pause_dispatch?: boolean;
  keep_later_waves_backlog?: boolean;
  targets: PlanRetargetTargetInput[];
}

export interface PlanRetargetOutcome {
  issue_key: string;
  strategy: RetargetStrategy;
  state: string;
  replacement_key?: string;
  replacement_url?: string;
  replacement_state?: string;
  rewired_incoming?: string[];
  rewired_outgoing?: string[];
  preserved_link_count?: number;
}

export interface PlanRetargetApplyResponse {
  project_slug: string;
  paused: boolean;
  project_state: string;
  outcomes: PlanRetargetOutcome[];
  deferred_to_backlog: string[];
  live_workers: number;
  op_id?: string;
  idempotent_replay?: boolean;
  woke?: { workspace: string; loop: boolean }[];
}

export async function applyPlanRetarget(
  slug: string,
  req: PlanRetargetApplyRequest,
): Promise<PlanRetargetApplyResponse> {
  const res = await hostFetch(`/api/plans/${encodeURIComponent(slug)}/retarget`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

export function chartPlanIssue(
  slug: string,
  key: string,
  target: { server?: string; workspace?: string; session?: string; agent_preset?: string },
): Promise<PlanChartTab> {
  return postPlanIssue<PlanChartTab>(slug, key, "chart", target);
}

// ─── Linear multi-account auth ────────────────────────────────────────────────

export type LinearAccountAuthKind = "oauth" | "api_key";

export type LinearAccountSource = "accounts" | "legacy_oauth" | "legacy_key";

export interface LinearRateLimitState {
  limit?: number;
  remaining?: number;
  has_quota?: boolean;
  reset_at?: string;
  paused_until?: string;
  updated_at?: string;
}

export interface LinearAccountMetadata {
  org_id?: string;
  org_slug: string;
  org_name?: string;
  viewer_id?: string;
  viewer_name?: string;
  viewer_email?: string;
  auth_kind: LinearAccountAuthKind;
  source: LinearAccountSource;
  removable: boolean;
  client_id?: string;
  expires_at?: string;
  has_refresh_token?: boolean;
  expired?: boolean;
  added_at?: string;
  updated_at?: string;
  rate_limit?: LinearRateLimitState;
}

export interface LinearAuthStatus {
  configured: boolean;
  oauth_client_id_configured: boolean;
  using_default_oauth_app?: boolean;
  oauth_redirect_uri?: string;
  accounts: LinearAccountMetadata[];
}

export interface LinearOAuthStartOptions {
  client_id?: string;
  redirect_uri?: string;
  scope?: string;
  popup?: boolean;
}

export interface LinearOAuthStartResponse {
  authorize_url: string;
  state: string;
  redirect_uri: string;
  expires_at: string;
}

export interface LinearOAuthCompleteBody {
  state?: string;
  code?: string;
  callback_url?: string;
}

/** GET /api/linear/auth/status: connected Linear accounts + live rate-limit headroom. */
export function getLinearAuthStatus(): Promise<LinearAuthStatus> {
  return getPlanJSON<LinearAuthStatus>("/api/linear/auth/status");
}

/** POST /api/linear/auth/key: verify and persist a write-only Personal API key. */
export async function saveLinearAPIKey(apiKey: string): Promise<LinearAccountMetadata> {
  const res = await hostFetch("/api/linear/auth/key", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ api_key: apiKey }),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/** POST /api/linear/auth/oauth/start: initiate PKCE OAuth flow and return authorize URL. */
export async function startLinearOAuth(
  opts: LinearOAuthStartOptions = {},
): Promise<LinearOAuthStartResponse> {
  const res = await hostFetch("/api/linear/auth/oauth/start", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(opts),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/** POST /api/linear/auth/oauth/complete: manual paste-callback fallback for restricted orgs. */
export async function completeLinearOAuth(
  body: LinearOAuthCompleteBody,
): Promise<LinearAccountMetadata> {
  const res = await hostFetch("/api/linear/auth/oauth/complete", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}

/** POST /api/linear/auth/remove: disconnect one Linear organization account. */
export async function removeLinearAccount(orgSlug: string): Promise<LinearAuthStatus> {
  const res = await hostFetch("/api/linear/auth/remove", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ org_slug: orgSlug }),
  });
  if (!res.ok) await throwOnError(res);
  return res.json();
}
