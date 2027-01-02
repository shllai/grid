/**
 * Isolated in-memory Grid Pages API v2 contract simulator backed by the shared
 * fixtures under `configs/fixtures/grid-v2/`.
 *
 * Used by frontend unit tests, React context/component tests, Playwright E2E
 * specs, and demos to verify Grid.app v2 consumers independently of the Go
 * backend while SHL-204 / SHL-206 are in flight.
 */

import workspaceFixture from "../../../../configs/fixtures/grid-v2/workspace.json" with { type: "json" };
import { resolveTabDisplayTitle } from "../lib/grid-v2-display-name";
import {
  GRID_V2_API_MAX,
  GRID_V2_API_MIN,
  GRID_V2_API_VERSION,
  GRID_V2_API_VERSION_HEADER,
  GRID_V2_PUBLIC_ID_ALPHABET,
  GRID_V2_SCHEMA_VERSION,
  allTabIds,
  deriveWorkspaceSelection,
  findPaneById,
  findPaneByTab,
  isTabRestorable,
  isValidOpId,
  isValidPageId,
  isValidPlanKey,
  isValidTabId,
  parseCanonicalTabUrl,
  parsePlanKey,
  topLeftPane,
  type BindPlanReqV2,
  type ClosePageReqV2,
  type ClosePageRespV2,
  type CloseTabReqV2,
  type CloseTabRespV2,
  type CreatePageReqV2,
  type CreatePageRespV2,
  type CreateTabReqV2,
  type GridV2ApiError,
  type LayoutNodeV2,
  type LayoutPaneNode,
  type ListPlanBindingsRespV2,
  type MoveTabReqV2,
  type MoveTabRespV2,
  type NewTabSpec,
  type OpLookupRespV2,
  type OperatorHandoffSummaryV2,
  type PageMutationRespV2,
  type PageV2,
  type PlanBinding,
  type PlanBindingMutationRespV2,
  type ReconciledTabV2,
  type ReconciledWorkspaceV2,
  type ReorderPagesReqV2,
  type ResolvedTabV2,
  type RespawnTabBatchResultV2,
  type RespawnTabReqV2,
  type RespawnTabsBatchReqV2,
  type RespawnTabsBatchRespV2,
  type ResumableAgentV2,
  type SelectReqV2,
  type SetHostOperatorReqV2,
  type SetHostOperatorRespV2,
  type SetPlanOperatorReqV2,
  type SetSplitWeightsReqV2,
  type SplitDir,
  type SplitSide,
  type SplitTabReqV2,
  type TabBindingCleanupResult,
  type TabKind,
  type TabMutationRespV2,
  type TabV2,
  type TerminalLiveState,
  type UnbindPlanReqV2,
  type UnbindPlanRespV2,
  type UpdatePageReqV2,
  type UpdateTabReqV2,
  type UpdateWorkspaceReqV2,
  type WorkspaceDocV2,
  type WorkspaceMutationRespV2,
} from "../types/grid-v2";

export interface MockV2Response {
  status: number;
  body: unknown;
}

interface RecordedOp {
  digest: string;
  rev: number;
  at: string;
  response: unknown;
}

export interface MockV2HostState {
  snapshot: ReconciledWorkspaceV2;
  retiredIds: Set<string>;
  ops: Map<string, RecordedOp>;
  issueLinks: Array<{ plan_key: string; issue_key: string; tab_id: string }>;
  nextSeq: number;
  failRespawnErrors?: Map<string, string>;
  fault?: {
    status: number;
    body: GridV2ApiError;
    once?: boolean;
  };
}

const CLOSED_TAB_KINDS = new Set<TabKind>(["terminal", "webview", "plan", "settings"]);

function docHostFallback(state: MockV2HostState): string {
  return state.snapshot.workspace?.host_id ?? "host_y8m4k2qx7n3p";
}

function deepClone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}

function encodeBase32Index(seq: number, len: number): string {
  const chars = new Array<string>(len);
  let n = seq;
  for (let i = len - 1; i >= 0; i--) {
    chars[i] = GRID_V2_PUBLIC_ID_ALPHABET[n % 32];
    n = Math.floor(n / 32);
  }
  return chars.join("");
}

function makePublicId(prefix: "pg_" | "tab_", seq: number): string {
  // Deterministic valid 12-char lowercase Crockford Base32 suffix.
  return `${prefix}${encodeBase32Index(seq + 100_000, 12)}`;
}

function makePaneId(seq: number): string {
  const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
  let n = seq + 1000;
  const suffix = new Array<string>(20);
  for (let i = 19; i >= 0; i--) {
    suffix[i] = alphabet[n % 32];
    n = Math.floor(n / 32);
  }
  return `pane_01JXYZ${suffix.join("")}`;
}

function formatServerCanonicalUrl(
  canonicalOrigin: string | undefined,
  tabId: string,
): string | undefined {
  if (!canonicalOrigin) return undefined;
  const candidate = `${canonicalOrigin.replace(/\/$/, "")}/${tabId}`;
  return parseCanonicalTabUrl(candidate) ? candidate : undefined;
}

function replacePaneInTree(
  node: LayoutNodeV2 | null,
  paneId: string,
  replacer: (pane: LayoutPaneNode) => LayoutNodeV2 | null,
): LayoutNodeV2 | null {
  if (!node) return null;
  if (node.type === "pane") {
    return node.id === paneId ? replacer(node) : node;
  }
  const nextChildren: LayoutNodeV2[] = [];
  const nextWeights: number[] = [];
  for (let i = 0; i < node.children.length; i++) {
    const replaced = replacePaneInTree(node.children[i], paneId, replacer);
    if (replaced !== null) {
      nextChildren.push(replaced);
      nextWeights.push(node.weights[i] ?? 1);
    }
  }
  if (nextChildren.length === 0) return null;
  if (nextChildren.length === 1) return nextChildren[0];
  const sum = nextWeights.reduce((acc, w) => acc + w, 0) || nextChildren.length;
  return {
    ...node,
    children: nextChildren,
    weights: nextWeights.map((w) => w / sum),
  };
}

function updateWeightsAtPath(
  node: LayoutNodeV2 | null,
  path: number[],
  weights: number[],
): LayoutNodeV2 | null {
  if (!node) return null;
  if (path.length === 0) {
    if (node.type !== "split" || node.children.length !== weights.length) return null;
    const sum = weights.reduce((a, b) => a + b, 0);
    if (sum <= 0 || weights.some((w) => !Number.isFinite(w) || w <= 0)) return null;
    return { ...node, weights: weights.map((w) => w / sum) };
  }
  if (node.type !== "split") return null;
  const [head, ...rest] = path;
  if (head < 0 || head >= node.children.length) return null;
  const updatedChild = updateWeightsAtPath(node.children[head], rest, weights);
  if (!updatedChild) return null;
  const children = [...node.children];
  children[head] = updatedChild;
  return { ...node, children };
}

function removeTabFromLayout(layout: LayoutNodeV2 | null, tabId: string): LayoutNodeV2 | null {
  const pane = findPaneByTab(layout, tabId);
  if (!pane) return layout;
  return replacePaneInTree(layout, pane.id, (p) => {
    const remaining = p.tab_ids.filter((id) => id !== tabId);
    if (remaining.length === 0) return null;
    const nextActive = p.active_tab_id === tabId ? remaining[0] : p.active_tab_id;
    return { ...p, tab_ids: remaining, active_tab_id: nextActive };
  });
}

function insertTabIntoPane(
  layout: LayoutNodeV2 | null,
  paneId: string,
  tabId: string,
  index?: number,
  activate: boolean = true,
): LayoutNodeV2 | null {
  return replacePaneInTree(layout, paneId, (p) => {
    const nextIds = [...p.tab_ids];
    const insertIdx =
      index !== undefined && index >= 0 && index <= nextIds.length ? index : nextIds.length;
    nextIds.splice(insertIdx, 0, tabId);
    return {
      ...p,
      tab_ids: nextIds,
      active_tab_id: activate ? tabId : p.active_tab_id,
    };
  });
}

function splitPaneWithTab(
  layout: LayoutNodeV2 | null,
  paneId: string,
  newPaneId: string,
  newTabId: string,
  dir: SplitDir,
  side: SplitSide,
  ratio: number,
): LayoutNodeV2 | null {
  const r = ratio > 0 && ratio < 1 ? ratio : 0.5;
  const newPane: LayoutPaneNode = {
    type: "pane",
    id: newPaneId,
    active_tab_id: newTabId,
    tab_ids: [newTabId],
  };
  return replacePaneInTree(layout, paneId, (existing) => ({
    type: "split",
    dir,
    weights: side === "before" ? [r, 1 - r] : [1 - r, r],
    children: side === "before" ? [newPane, existing] : [existing, newPane],
  }));
}

function reconcilePageFocus(page: PageV2): void {
  if (!page.layout) {
    page.focused_pane_id = undefined;
    page.focused_tab_id = undefined;
    return;
  }
  if (page.focused_pane_id) {
    const fp = findPaneById(page.layout, page.focused_pane_id);
    if (fp) {
      page.focused_tab_id = fp.active_tab_id;
      return;
    }
  }
  if (page.focused_tab_id) {
    const p = findPaneByTab(page.layout, page.focused_tab_id);
    if (p) {
      page.focused_pane_id = p.id;
      return;
    }
  }
  const tl = topLeftPane(page.layout);
  page.focused_pane_id = tl?.id;
  page.focused_tab_id = tl?.active_tab_id;
}

function buildTabAndReconciled(
  doc: WorkspaceDocV2,
  pageId: string,
  tabId: string,
  spec: NewTabSpec,
  now: string,
): { tab: TabV2; reconciled: ReconciledTabV2 } {
  const canonicalUrl = formatServerCanonicalUrl(doc.canonical_origin, tabId);
  const explicitTitle = spec.title?.trim() ?? "";
  const title =
    explicitTitle ||
    (spec.kind === "terminal"
      ? ""
      : spec.kind === "webview"
        ? "Webview"
        : spec.kind === "plan"
          ? "Plan"
          : "Settings");

  const resolvedCwd =
    spec.kind === "terminal"
      ? spec.terminal?.spawn?.cwd ?? doc.default_cwd ?? "/tmp"
      : undefined;
  const terminalSpec =
    spec.kind === "terminal"
      ? {
          ...(spec.terminal ? deepClone(spec.terminal) : {}),
          spawn: {
            ...(spec.terminal?.spawn ? deepClone(spec.terminal.spawn) : {}),
            ...(resolvedCwd ? { cwd: resolvedCwd } : {}),
          },
        }
      : undefined;

  const tab: TabV2 = {
    id: tabId,
    page_id: pageId,
    kind: spec.kind,
    title,
    ...(canonicalUrl ? { canonical_url: canonicalUrl } : {}),
    ...(terminalSpec ? { terminal: terminalSpec } : {}),
    ...(spec.webview ? { webview: deepClone(spec.webview) } : {}),
    ...(spec.plan ? { plan: deepClone(spec.plan) } : {}),
    ...(spec.settings ? { settings: deepClone(spec.settings) } : {}),
    ...(spec.tags ? { tags: [...spec.tags] } : {}),
    ...(spec.color ? { color: spec.color } : {}),
    ...(spec.marker ? { marker: spec.marker } : {}),
    ...(spec.flair ? { flair: spec.flair } : {}),
    ...(spec.note ? { note: deepClone(spec.note) } : {}),
    ...(spec.role ? { role: spec.role } : {}),
    ...(spec.owner ? { owner: spec.owner } : {}),
    ...(spec.agent_preset ? { agent_preset: spec.agent_preset } : {}),
    ...(spec.plan_key ? { plan_key: spec.plan_key } : {}),
    ...(spec.plan_issue ? { plan_issue: spec.plan_issue } : {}),
    created_at: now,
    updated_at: now,
  };

  const { terminal: _termSpec, ...rest } = tab;
  const reconciled: ReconciledTabV2 =
    spec.kind === "terminal"
      ? {
          ...rest,
          terminal: {
            state: "live",
            cols: spec.terminal?.spawn?.cols ?? 120,
            rows: spec.terminal?.spawn?.rows ?? 36,
            cwd: resolvedCwd,
            shell_pid: 42000,
            active_work: false,
          },
        }
      : {
          ...rest,
          state: "ready",
        };
  reconciled.title = resolveTabDisplayTitle(tab, reconciled);

  return { tab, reconciled };
}

function enrichHarnessHostA(snapshot: ReconciledWorkspaceV2): void {
  const doc = snapshot.workspace;
  if (!doc) return;
  const tabs = (snapshot.tabs ??= {});
  const origin = doc.canonical_origin ?? "https://hk-aws-01.bat-ordinal.ts.net";
  const now = "2026-12-31T12:00:00Z";

  // Enrich Operator (Codex working on main)
  const opRec = tabs["tab_7kf3m9x2qp4d"];
  if (opRec?.terminal) {
    opRec.terminal.agent = { state: "active", agent_session: "codex:ses_op" };
    opRec.terminal.labels = { git_branch: "main" };
  }
  const scratchRec = tabs["tab_9fx2r6m3vw7b"];
  if (scratchRec?.terminal) {
    scratchRec.terminal.labels = { git_branch: "feat/scratch" };
  }

  // Add multi-Tab Page "Plan engine" with Claude working + PR #24 draft, and Pi waiting + PR #23 + unread
  const pageId = "pg_4kn9p2xr7m5q";
  const claudeTabId = "tab_2bc8df4gh6jk";
  const piTabId = "tab_6gh3jk9mn2pq";
  const paneLeftId = "pane_01JXYZ00000000000000000004";
  const paneRightId = "pane_01JXYZ00000000000000000005";

  doc.pages[pageId] = {
    id: pageId,
    title: "Plan engine",
    focused_pane_id: paneLeftId,
    focused_tab_id: claudeTabId,
    layout: {
      type: "split",
      dir: "h",
      weights: [0.5, 0.5],
      children: [
        { type: "pane", id: paneLeftId, active_tab_id: claudeTabId, tab_ids: [claudeTabId] },
        { type: "pane", id: paneRightId, active_tab_id: piTabId, tab_ids: [piTabId] },
      ],
    },
    created_at: now,
    updated_at: now,
  };
  doc.page_order.splice(1, 0, pageId);

  doc.tabs[claudeTabId] = {
    id: claudeTabId,
    page_id: pageId,
    kind: "terminal",
    title: "SHL-186",
    canonical_url: `${origin}/${claudeTabId}`,
    terminal: { spawn: { cwd: "/home/ubuntu/code/shllai/grid" } },
    plan_key: "shllai:960a9fcf1722",
    plan_issue: "SHL-186",
    created_at: now,
    updated_at: now,
  };
  doc.tabs[piTabId] = {
    id: piTabId,
    page_id: pageId,
    kind: "terminal",
    title: "SHL-190",
    canonical_url: `${origin}/${piTabId}`,
    terminal: { spawn: { cwd: "/home/ubuntu/code/shllai/grid" } },
    plan_key: "shllai:960a9fcf1722",
    plan_issue: "SHL-190",
    created_at: now,
    updated_at: now,
  };

  tabs[claudeTabId] = {
    ...doc.tabs[claudeTabId],
    terminal: {
      state: "live",
      cols: 120,
      rows: 36,
      cwd: "/home/ubuntu/code/shllai/grid",
      shell_pid: 41301,
      active_work: true,
      agent: { state: "active", agent_session: "claude:ses_186" },
      labels: {
        git_branch: "feat/shl-186",
        pr_number: "24",
        pr_url: "https://github.com/shllai/grid/pull/24",
        pr_state: "open",
        pr_draft: "true",
      },
    },
  };
  tabs[piTabId] = {
    ...doc.tabs[piTabId],
    terminal: {
      state: "live",
      cols: 120,
      rows: 36,
      cwd: "/home/ubuntu/code/shllai/grid",
      shell_pid: 41302,
      active_work: true,
      agent: { state: "waiting", agent_session: "pi:ses_190" },
      labels: {
        git_branch: "feat/shl-190",
        pr_number: "23",
        pr_url: "https://github.com/shllai/grid/pull/23",
        pr_state: "open",
        pr_checks: "pass",
        unread: "true",
      },
    },
  };
}

function enrichHarnessHostB(snapshot: ReconciledWorkspaceV2): void {
  const doc = snapshot.workspace;
  if (!doc) return;
  const tabs = (snapshot.tabs ??= {});
  const now = "2026-12-31T12:00:00Z";

  const pageId = "pg_8st5vw2yz4ab";
  const tabId = "tab_3mn7pq5rs9tv";
  const paneId = "pane_01JXYZ00000000000000000006";

  doc.pages[pageId] = {
    id: pageId,
    title: "Desktop links",
    focused_pane_id: paneId,
    focused_tab_id: tabId,
    layout: { type: "pane", id: paneId, active_tab_id: tabId, tab_ids: [tabId] },
    created_at: now,
    updated_at: now,
  };
  doc.page_order.push(pageId);
  doc.tabs[tabId] = {
    id: tabId,
    page_id: pageId,
    kind: "terminal",
    title: "Desktop links",
    terminal: { spawn: { cwd: "/Users/dev/grid" } },
    created_at: now,
    updated_at: now,
  };
  tabs[tabId] = {
    ...doc.tabs[tabId],
    terminal: {
      state: "live",
      cols: 120,
      rows: 36,
      cwd: "/Users/dev/grid",
      agent: { state: "idle", agent_session: "codex:ses_mac" },
      labels: {
        git_branch: "main",
        pr_number: "14",
        pr_url: "https://github.com/shllai/grid/pull/14",
        pr_state: "merged",
      },
    },
  };
}

export class GridV2MockServer {
  private readonly hosts = new Map<string, MockV2HostState>();
  private readonly originToHostId = new Map<string, string>();
  public readonly requestLog: Array<{
    hostId: string;
    method: string;
    path: string;
    apiVersionHeader: string | null;
    body?: unknown;
  }> = [];
  public readonly sentTerminals: Array<{
    hostId: string;
    tab_id: string;
    text?: string;
    keys?: string[];
    enter?: boolean;
  }> = [];
  public readonly uploadedFiles: Array<{
    hostId: string;
    tab_id: string;
    filename: string;
    path: string;
  }> = [];
  private readonly mockSettings = new Map<string, unknown>([
    ["auto_name", false],
    ["pr_nudge", true],
    ["ssh_host", "aws-01"],
    ["instance_name", null],
    ["instance_color", null],
    ["telemetry.enabled", true],
    ["log_level", "info"],
  ]);

  constructor(opts?: { seedDefaults?: boolean; richHarness?: boolean }) {
    if (opts?.seedDefaults !== false) {
      const hostA = deepClone(workspaceFixture.with_origin as ReconciledWorkspaceV2);
      const hostB = deepClone(workspaceFixture.without_origin as ReconciledWorkspaceV2);
      if (opts?.richHarness) {
        enrichHarnessHostA(hostA);
        enrichHarnessHostB(hostB);
      }
      const opRec = hostA.tabs?.["tab_7kf3m9x2qp4d"]?.terminal;
      if (opRec) {
        opRec.agent = {
          state: "active",
          agent_session: "claude:sess-op-1",
          ...opRec.agent,
          context_usage:
            opRec.agent?.context_usage ??
            "68000|200000|54.2|1797052066|41203|claude:sess-op-1|claude-opus-4-6|420|high|4|115000|9200|1.18|142000|transcript",
        };
      }
      const localRec = hostB.tabs?.["tab_7kf3m9x2qp4d"]?.terminal;
      if (localRec) {
        localRec.agent = {
          state: "idle",
          agent_session: "codex:sess-local-1",
          ...localRec.agent,
          context_usage:
            localRec.agent?.context_usage ??
            JSON.stringify({
              used_tokens: 42000,
              capacity_tokens: 200000,
              tps: 44.5,
              model: "gpt-5",
              effort: "medium",
              agent_session: "codex:sess-local-1",
            }),
        };
      }
      this.addHost(hostA, "https://hk-aws-01.bat-ordinal.ts.net");
      this.addHost(hostB, "http://127.0.0.1:6133");
    }
  }

  addHost(snapshot: ReconciledWorkspaceV2, transportOrigin?: string): string {
    const cloned = deepClone(snapshot);
    const hostId = cloned.workspace?.host_id ?? `host_mock_${this.hosts.size}`;
    const issueLinks: Array<{ plan_key: string; issue_key: string; tab_id: string }> = [];
    if (cloned.workspace) {
      for (const tab of Object.values(cloned.workspace.tabs)) {
        if (tab.plan_key && tab.plan_issue) {
          issueLinks.push({
            plan_key: tab.plan_key,
            issue_key: tab.plan_issue,
            tab_id: tab.id,
          });
        }
      }
      // Match operations.json close_tab fixture: tab_7kf3m9x2qp4d has 1 issue link.
      if (
        hostId === "host_y8m4k2qx7n3p" &&
        cloned.workspace.tabs["tab_7kf3m9x2qp4d"] &&
        issueLinks.length === 0
      ) {
        issueLinks.push({
          plan_key: "shllai:960a9fcf1722",
          issue_key: "SHL-202",
          tab_id: "tab_7kf3m9x2qp4d",
        });
      }
    }
    this.hosts.set(hostId, {
      snapshot: cloned,
      retiredIds: new Set<string>(),
      ops: new Map<string, RecordedOp>(),
      issueLinks,
      nextSeq: 1,
    });
    if (transportOrigin) {
      this.originToHostId.set(new URL(transportOrigin).origin, hostId);
    }
    if (cloned.workspace?.canonical_origin) {
      this.originToHostId.set(new URL(cloned.workspace.canonical_origin).origin, hostId);
    }
    return hostId;
  }

  getHostState(hostId: string): MockV2HostState | undefined {
    return this.hosts.get(hostId);
  }

  setHostFault(
    hostId: string,
    fault: { status: number; body: GridV2ApiError; once?: boolean } | undefined,
  ): void {
    const state = this.hosts.get(hostId);
    if (state) state.fault = fault;
  }

  setTabActiveWork(hostId: string, tabId: string, activeWork: boolean): void {
    const state = this.hosts.get(hostId);
    const rec = state?.snapshot.tabs?.[tabId];
    if (rec?.terminal) {
      rec.terminal.active_work = activeWork;
    }
  }

  markTerminalsLost(
    hostId: string,
    entries: Array<{
      tabId: string;
      state?: TerminalLiveState;
      lastCwd?: string;
      resumableAgent?: ResumableAgentV2;
    }>,
  ): void {
    const state = this.hosts.get(hostId);
    if (!state?.snapshot.tabs) return;
    for (const item of entries) {
      const rec = state.snapshot.tabs[item.tabId];
      if (!rec?.terminal) continue;
      rec.terminal.state = item.state ?? "restorable";
      rec.terminal.restorable = true;
      if (item.lastCwd !== undefined) {
        rec.terminal.last_cwd = item.lastCwd;
      } else if (!rec.terminal.last_cwd && rec.terminal.cwd) {
        rec.terminal.last_cwd = rec.terminal.cwd;
      }
      if (item.resumableAgent) {
        rec.terminal.resumable_agent = deepClone(item.resumableAgent);
      } else {
        delete rec.terminal.resumable_agent;
      }
    }
  }

  setRespawnTabError(hostId: string, tabId: string, error: string | null): void {
    const state = this.hosts.get(hostId);
    if (!state) return;
    if (!state.failRespawnErrors) state.failRespawnErrors = new Map();
    if (error === null) state.failRespawnErrors.delete(tabId);
    else state.failRespawnErrors.set(tabId, error);
  }

  bumpExternalRev(hostId: string): number {
    const state = this.hosts.get(hostId);
    if (!state?.snapshot.workspace) return 0;
    state.snapshot.workspace.rev += 1;
    return state.snapshot.workspace.rev;
  }

  setCanonicalOrigin(hostId: string, canonicalOrigin: string | null): void {
    const state = this.hosts.get(hostId);
    const ws = state?.snapshot.workspace;
    if (!ws) return;
    if (ws.canonical_origin) {
      this.originToHostId.delete(ws.canonical_origin);
    }
    const next = canonicalOrigin?.trim() || "";
    if (next) {
      ws.canonical_origin = next;
      this.originToHostId.set(new URL(next).origin, hostId);
    } else {
      delete ws.canonical_origin;
    }
    ws.rev += 1;
    for (const tab of Object.values(ws.tabs)) {
      const url = formatServerCanonicalUrl(ws.canonical_origin, tab.id);
      if (url) {
        tab.canonical_url = url;
      } else {
        delete tab.canonical_url;
      }
    }
  }

  resolveHostIdForUrl(rawUrl: string, defaultHostId: string = "host_y8m4k2qx7n3p"): string {
    try {
      const u = new URL(rawUrl);
      const mapped = this.originToHostId.get(u.origin);
      if (mapped) return mapped;
    } catch {
      // root-relative URL uses defaultHostId
    }
    return defaultHostId;
  }

  private error(status: number, body: GridV2ApiError): MockV2Response {
    return { status, body };
  }

  private checkApiVersion(
    method: string,
    pathname: string,
    headers: Headers,
  ): MockV2Response | null {
    if (pathname === "/api/health" || method === "OPTIONS" || method === "HEAD") {
      return null;
    }
    const rawValues = headers.get(GRID_V2_API_VERSION_HEADER);
    const serverApi = {
      current: GRID_V2_API_VERSION,
      min: GRID_V2_API_MIN,
      max: GRID_V2_API_MAX,
      header: GRID_V2_API_VERSION_HEADER,
    };
    if (rawValues === null) {
      if (method === "POST") {
        return this.error(426, {
          code: "incompatible_api_version",
          error: `missing ${GRID_V2_API_VERSION_HEADER} header (server supports 2..2)`,
          api: serverApi,
        });
      }
      return null;
    }
    if (rawValues.includes(",")) {
      return this.error(400, {
        code: "invalid_api_version",
        error: `duplicate ${GRID_V2_API_VERSION_HEADER} header`,
        api: serverApi,
      });
    }
    const trimmed = rawValues.trim();
    if (!/^[1-9]\d*$/.test(trimmed)) {
      return this.error(400, {
        code: "invalid_api_version",
        error: `invalid ${GRID_V2_API_VERSION_HEADER} header "${rawValues}"`,
        api: serverApi,
      });
    }
    const parsed = Number(trimmed);
    if (parsed < GRID_V2_API_MIN || parsed > GRID_V2_API_MAX) {
      return this.error(426, {
        code: "incompatible_api_version",
        error: `incompatible client API version ${parsed} (server supports ${GRID_V2_API_MIN}..${GRID_V2_API_MAX})`,
        client_api_version: parsed,
        api: serverApi,
      });
    }
    return null;
  }

  handleRequest(
    hostId: string,
    method: string,
    pathWithQuery: string,
    headers: Headers,
    rawBody?: unknown,
  ): MockV2Response {
    const upperMethod = method.toUpperCase();
    const u = new URL(pathWithQuery, "http://grid.local");
    const pathname = u.pathname;

    if (pathname === "/api/health" || pathname.startsWith("/api/grid/")) {
      this.requestLog.push({
        hostId,
        method: upperMethod,
        path: pathWithQuery,
        apiVersionHeader: headers.get(GRID_V2_API_VERSION_HEADER),
        body: rawBody,
      });
    }

    const state = this.hosts.get(hostId);
    if (!state) {
      return this.error(404, { code: "not_found", error: `unknown host ${hostId}` });
    }

    if (state.fault && pathname !== "/api/health") {
      const f = state.fault;
      if (f.once) state.fault = undefined;
      return this.error(f.status, f.body);
    }

    const versionErr = this.checkApiVersion(upperMethod, pathname, headers);
    if (versionErr) return versionErr;

    // GET /api/health
    if (upperMethod === "GET" && pathname === "/api/health") {
      const ws = state.snapshot.workspace;
      return {
        status: 200,
        body: {
          status: "ok",
          host_id: ws?.host_id ?? hostId,
          hostname: ws?.name ?? hostId,
          os: "linux",
          version: "4.1.0-v2-mock",
          server_mode: "grid-v2",
          ...(ws?.canonical_origin ? { canonical_url: ws.canonical_origin } : {}),
          api: {
            current: GRID_V2_API_VERSION,
            min: GRID_V2_API_MIN,
            max: GRID_V2_API_MAX,
            header: GRID_V2_API_VERSION_HEADER,
          },
        },
      };
    }

    // Supporting Settings & Plans mock endpoints for /__grid-v2 & E2E
    if (upperMethod === "GET" && pathname === "/api/plans") {
      const bindings = state.snapshot.workspace?.plan_bindings ?? [];
      const plans = bindings.map((b) => ({
        slug_id: b.project_slug,
        name: b.project_slug === "960a9fcf1722" ? "Grid Pages" : b.project_slug,
        url: `https://linear.app/${b.org_slug}/project/${b.project_slug}`,
        org_slug: b.org_slug,
        org_name: b.org_slug,
        workspaces: [docHostFallback(state)],
        counts: {
          needs_you: 1,
          ai_ready: 1,
          running: 1,
          in_review: 1,
          waiting_capacity: 0,
          blocked: 1,
          backlog: 0,
          done: 1,
        },
        plan_complete: false,
      }));
      return { status: 200, body: { configured: true, plans } };
    }

    const planDetailMatch = pathname.match(/^\/api\/plans\/([^/]+)$/);
    if (upperMethod === "GET" && planDetailMatch) {
      const slugId = decodeURIComponent(planDetailMatch[1]);
      const binding = state.snapshot.workspace?.plan_bindings.find(
        (b) => b.project_slug === slugId || b.plan_key === slugId,
      );
      const orgSlug = binding?.org_slug ?? "shllai";
      const projectName =
        slugId === "960a9fcf1722"
          ? "Grid Pages"
          : slugId === "plan-alpha-2026"
            ? "Plan Alpha"
            : `Plan ${slugId}`;
      const issues = [
        {
          identifier: "SHL-188",
          title: "First-class Plan & Settings Tabs",
          url: `https://linear.app/${orgSlug}/issue/SHL-188`,
          description: "Render Plan DAG and Settings inside first-class Tabs.",
          kind: "build",
          actor: "ai",
          repo: "grid",
          canonical_state: "In Progress",
          bucket: "AI_RUNNING",
          unlock_count: 1,
          reason: "Active worker executing",
          blocks: ["SHL-192"],
          blocked_by: [],
          unmet_blockers: [],
          canceled_blockers: [],
          result: null,
          tabs: [],
          pr: null,
        },
        {
          identifier: "SHL-192",
          title: "Role-based Operator handoff",
          url: `https://linear.app/${orgSlug}/issue/SHL-192`,
          description: "Bind Host and Plan Operators cleanly.",
          kind: "build",
          actor: "ai",
          repo: "grid",
          canonical_state: "Done",
          bucket: "DONE",
          unlock_count: 0,
          reason: "",
          blocks: [],
          blocked_by: ["SHL-188"],
          unmet_blockers: [],
          canceled_blockers: [],
          result: null,
          tabs: [],
          pr: null,
        },
        {
          identifier: "SHL-199",
          title: "Adaptive Pane Tab Bar & Toolbar",
          url: `https://linear.app/${orgSlug}/issue/SHL-199`,
          description: "Decide toolbar overflow folding thresholds.",
          kind: "decision",
          actor: "human",
          repo: "grid",
          canonical_state: "Needs Input",
          bucket: "HITL_ACTIONABLE",
          unlock_count: 2,
          reason: "Needs confirmation on narrow breakpoints",
          blocks: [],
          blocked_by: [],
          unmet_blockers: [],
          canceled_blockers: [],
          result: null,
          tabs: [],
          pr: null,
        },
        {
          identifier: "SHL-159",
          title: "Deprecated onboarding detour",
          url: `https://linear.app/${orgSlug}/issue/SHL-159`,
          description: "Superseded by workspace Tabs.",
          kind: "research",
          actor: "ai",
          repo: "grid",
          canonical_state: "Canceled",
          bucket: "CANCELED",
          unlock_count: 0,
          reason: "Canceled",
          blocks: [],
          blocked_by: [],
          unmet_blockers: [],
          canceled_blockers: [],
          result: null,
          tabs: [],
          pr: null,
        },
      ];
      return {
        status: 200,
        body: {
          project: {
            id: slugId,
            slug_id: slugId,
            name: projectName,
            url: `https://linear.app/${orgSlug}/project/${slugId}`,
            org_slug: orgSlug,
            org_name: orgSlug,
            policy: {
              authority: "build",
              merge_mode: "cherry-pick-ladder",
              review_cap: 3,
            },
          },
          workspaces: [docHostFallback(state)],
          issues,
          human_queue: ["SHL-199"],
          clear_queue: [],
          hitl_quiescent: false,
          plan_complete: false,
        },
      };
    }

    if (upperMethod === "GET" && pathname === "/api/settings") {
      return {
        status: 200,
        body: {
          settings: [
            {
              key: "auto_name",
              kind: "bool",
              default: "false",
              description: "Name tabs from the running command",
              category: "behavior",
              ui: true,
              live: true,
              value: this.mockSettings.get("auto_name") ?? false,
            },
            {
              key: "pr_nudge",
              kind: "bool",
              default: "true",
              description: "Send automatic CI failure nudges",
              category: "behavior",
              ui: true,
              live: true,
              value: this.mockSettings.get("pr_nudge") ?? true,
            },
            {
              key: "ssh_host",
              kind: "string",
              default: "",
              description: "SSH host for deeplinks",
              category: "connectivity",
              ui: true,
              live: true,
              value: this.mockSettings.get("ssh_host") ?? null,
            },
            {
              key: "instance_name",
              kind: "string",
              default: "",
              description: "Display name",
              category: "identity",
              ui: true,
              live: true,
              value: this.mockSettings.get("instance_name") ?? null,
            },
            {
              key: "instance_color",
              kind: "color",
              default: "",
              description: "Host accent color",
              category: "appearance",
              ui: true,
              live: true,
              value: this.mockSettings.get("instance_color") ?? null,
            },
            {
              key: "telemetry.enabled",
              kind: "bool",
              default: "true",
              description: "Anonymous usage telemetry",
              category: "behavior",
              ui: true,
              live: true,
              value: this.mockSettings.get("telemetry.enabled") ?? true,
            },
            {
              key: "log_level",
              kind: "enum",
              default: "info",
              description: "Log verbosity",
              category: "advanced",
              ui: true,
              live: false,
              options: ["info", "debug"],
              value: this.mockSettings.get("log_level") ?? "info",
            },
          ],
        },
      };
    }

    if (upperMethod === "POST" && pathname === "/api/settings") {
      if (rawBody && typeof rawBody === "object" && !Array.isArray(rawBody)) {
        for (const [k, v] of Object.entries(rawBody as Record<string, unknown>)) {
          this.mockSettings.set(k, v);
        }
      }
      return { status: 200, body: { ok: true } };
    }

    if (upperMethod === "GET" && pathname === "/api/daemon/autostart") {
      return {
        status: 200,
        body: {
          supported: true,
          summary: "off",
          status: {
            platform: "linux",
            registered: false,
            enabled: false,
            starts_at: "",
            stale: false,
          },
        },
      };
    }

    if (upperMethod === "GET" && pathname === "/api/linear/auth/status") {
      return {
        status: 200,
        body: { configured: true, oauth_client_id_configured: true, accounts: [] },
      };
    }

    if (upperMethod === "GET" && pathname === "/api/tailscale/status") {
      return {
        status: 200,
        body: {
          state: "off",
          enabled: false,
          desiredHostname: "hk-aws-01",
          assignedHostname: "",
          hostnameSuffixed: false,
          fqdn: "",
          url: "",
          authUrl: "",
          lockCommand: "",
          account: "",
          tailnet: "",
          allowTailnetMembers: false,
          tagged: false,
          hostTailscaleServeUrl: "",
          canonicalUrl: state.snapshot.workspace?.canonical_origin ?? "",
          error: "",
          hint: "",
          docsUrl: "",
        },
      };
    }

    if (upperMethod === "GET" && pathname === "/api/hosts") {
      return {
        status: 200,
        body: { self: { hostname: state.snapshot.workspace?.name ?? hostId, os: "linux" }, hosts: [] },
      };
    }

    if ((upperMethod === "GET" || upperMethod === "POST") && pathname === "/api/hosts/check") {
      return { status: 200, body: { results: [] } };
    }

    if (upperMethod === "GET" && (pathname.startsWith("/api/gig/") || pathname === "/api/fab-config")) {
      return { status: 200, body: { installed: false } };
    }

    // GET /api/grid/workspace
    if (upperMethod === "GET" && pathname === "/api/grid/workspace") {
      if (state.snapshot.workspace) {
        state.snapshot.selection = deriveWorkspaceSelection(state.snapshot.workspace);
        let lostCount = 0;
        if (state.snapshot.tabs) {
          for (const [tid, rec] of Object.entries(state.snapshot.tabs)) {
            const tab = state.snapshot.workspace.tabs[tid];
            if (tab) {
              rec.title = resolveTabDisplayTitle(tab, rec);
            }
            if (isTabRestorable(rec)) {
              lostCount++;
            }
          }
        }
        state.snapshot.lost_terminal_count = lostCount;
      }
      return { status: 200, body: deepClone(state.snapshot) };
    }

    const doc = state.snapshot.workspace;
    if (!doc || state.snapshot.store_state === "corrupt") {
      return this.error(500, {
        code: "store_corrupt",
        error: state.snapshot.error ?? "corrupt store state",
        path: "/var/lib/grid/state.db",
      });
    }

    if (doc.schema_version !== GRID_V2_SCHEMA_VERSION) {
      return this.error(426, {
        code: "incompatible_schema_version",
        error: `store schema version ${doc.schema_version} is incompatible with supported version ${GRID_V2_SCHEMA_VERSION}`,
        stored_schema_version: doc.schema_version,
        supported_schema_version: GRID_V2_SCHEMA_VERSION,
      });
    }

    // GET /api/grid/resolve
    if (upperMethod === "GET" && pathname === "/api/grid/resolve") {
      const target = u.searchParams.get("target") ?? "";
      let tabId = target;
      if (target.startsWith("https://")) {
        const parsed = parseCanonicalTabUrl(target);
        if (!parsed) {
          return this.error(400, {
            code: "invalid_request",
            error: `invalid canonical tab URL "${target}"`,
          });
        }
        if (doc.canonical_origin && parsed.origin !== doc.canonical_origin) {
          return this.error(404, {
            code: "not_found",
            error: `origin ${parsed.origin} does not match host ${doc.host_id}`,
          });
        }
        tabId = parsed.tab_id;
      }
      if (!isValidTabId(tabId)) {
        return this.error(400, { code: "invalid_request", error: `invalid tab id "${tabId}"` });
      }
      if (state.retiredIds.has(tabId)) {
        return this.error(404, {
          code: "not_found",
          error: `tab ${tabId} not found (retired)`,
          tab_id: tabId,
          retired: true,
        });
      }
      const tab = doc.tabs[tabId];
      if (!tab) {
        return this.error(404, {
          code: "not_found",
          error: `tab ${tabId} not found`,
          tab_id: tabId,
        });
      }
      const resolved: ResolvedTabV2 = {
        host_id: doc.host_id,
        page_id: tab.page_id,
        tab_id: tab.id,
        kind: tab.kind,
        title: tab.title,
        ...(tab.canonical_url ? { canonical_url: tab.canonical_url } : {}),
      };
      return { status: 200, body: resolved };
    }

    // GET /api/grid/ops/{opId}
    const opMatch = pathname.match(/^\/api\/grid\/ops\/([^/]+)$/);
    if (upperMethod === "GET" && opMatch) {
      const opId = decodeURIComponent(opMatch[1]);
      if (!isValidOpId(opId)) {
        return this.error(400, { code: "invalid_request", error: `invalid op_id "${opId}"` });
      }
      const rec = state.ops.get(opId);
      const body: OpLookupRespV2 = rec
        ? { op_id: opId, status: "committed", rev: rec.rev, at: rec.at }
        : { op_id: opId, status: "unknown" };
      return { status: 200, body };
    }

    // GET /api/grid/tabs/{tabId}
    const tabGetMatch = pathname.match(/^\/api\/grid\/tabs\/([^/]+)$/);
    if (upperMethod === "GET" && tabGetMatch) {
      const tabId = decodeURIComponent(tabGetMatch[1]);
      if (!isValidTabId(tabId)) {
        return this.error(400, { code: "invalid_request", error: `invalid tab_id "${tabId}"` });
      }
      if (state.retiredIds.has(tabId)) {
        return this.error(404, {
          code: "not_found",
          error: `tab ${tabId} not found (retired)`,
          tab_id: tabId,
          retired: true,
        });
      }
      const rec = state.snapshot.tabs?.[tabId];
      if (!rec) {
        return this.error(404, {
          code: "not_found",
          error: `tab ${tabId} not found`,
          tab_id: tabId,
        });
      }
      return { status: 200, body: deepClone(rec) };
    }

    // GET /api/grid/terminals
    if (upperMethod === "GET" && pathname === "/api/grid/terminals") {
      const terminals = Object.values(state.snapshot.tabs ?? {})
        .filter((t) => t.kind === "terminal" && t.terminal)
        .map((t) => ({
          tab_id: t.id,
          page_id: t.page_id,
          title: t.title,
          ...(t.canonical_url ? { canonical_url: t.canonical_url } : {}),
          terminal: deepClone(t.terminal!),
        }));
      return {
        status: 200,
        body: { host_id: doc.host_id, rev: doc.rev, terminals },
      };
    }

    // GET /api/grid/plan-bindings
    if (upperMethod === "GET" && pathname === "/api/grid/plan-bindings") {
      const resp: ListPlanBindingsRespV2 = {
        host_id: doc.host_id,
        rev: doc.rev,
        bindings: deepClone(doc.plan_bindings),
        issue_links: state.issueLinks.map((l) => ({
          ...l,
          linked_at: doc.updated_at,
        })),
      };
      return { status: 200, body: resp };
    }

    if (upperMethod !== "POST") {
      return this.error(404, { code: "not_found", error: `unknown route ${upperMethod} ${pathname}` });
    }

    // Non-CAS terminal action routes
    if (pathname.startsWith("/api/grid/terminals/")) {
      const body = (rawBody ?? {}) as { tab_id?: string };
      if (!body.tab_id || !isValidTabId(body.tab_id)) {
        return this.error(400, { code: "invalid_request", error: "invalid tab_id" });
      }
      if (state.retiredIds.has(body.tab_id)) {
        return this.error(404, {
          code: "not_found",
          error: `tab ${body.tab_id} not found (retired)`,
          tab_id: body.tab_id,
          retired: true,
        });
      }
      const tab = state.snapshot.tabs?.[body.tab_id];
      if (!tab || tab.kind !== "terminal") {
        return this.error(404, {
          code: "not_found",
          error: `terminal tab ${body.tab_id} not found`,
          tab_id: body.tab_id,
        });
      }
      if (pathname === "/api/grid/terminals/capture") {
        return {
          status: 200,
          body: { tab_id: body.tab_id, output: `$ ready (${tab.title})\n`, cols: 120, rows: 36 },
        };
      }
      if (pathname === "/api/grid/terminals/send") {
        if (tab.terminal?.state !== "live") {
          return this.error(409, {
            code: "stale_target",
            error: `terminal tab ${body.tab_id} is ${tab.terminal?.state ?? "not live"}`,
            tab_id: body.tab_id,
          });
        }
        const sendBody = rawBody as {
          tab_id: string;
          text?: string;
          keys?: string[];
          enter?: boolean;
        };
        this.sentTerminals.push({
          hostId,
          tab_id: sendBody.tab_id,
          ...(sendBody.text !== undefined ? { text: sendBody.text } : {}),
          ...(sendBody.keys !== undefined ? { keys: [...sendBody.keys] } : {}),
          ...(sendBody.enter !== undefined ? { enter: sendBody.enter } : {}),
        });
        return { status: 200, body: { tab_id: body.tab_id, ok: true } };
      }
      if (pathname === "/api/grid/terminals/await") {
        return { status: 200, body: { tab_id: body.tab_id, matched: true, output: "matched" } };
      }
      if (pathname === "/api/grid/terminals/kill") {
        if (tab.terminal) tab.terminal.state = "exited";
        return { status: 200, body: { tab_id: body.tab_id, ok: true } };
      }
    }

    // POST /api/grid/tabs/{tabId}/upload (multipart upload, non-CAS)
    const tabUploadMatch = pathname.match(/^\/api\/grid\/tabs\/([^/]+)\/upload$/);
    if (tabUploadMatch) {
      const tabId = decodeURIComponent(tabUploadMatch[1]);
      if (!isValidTabId(tabId)) {
        return this.error(400, { code: "invalid_request", error: `invalid tab_id "${tabId}"` });
      }
      if (state.retiredIds.has(tabId)) {
        return this.error(404, {
          code: "not_found",
          error: `tab ${tabId} not found (retired)`,
          tab_id: tabId,
          retired: true,
        });
      }
      const tab = doc.tabs[tabId];
      if (!tab) {
        return this.error(404, {
          code: "not_found",
          error: `tab ${tabId} not found`,
          tab_id: tabId,
        });
      }
      if (tab.kind !== "terminal") {
        return this.error(400, {
          code: "invalid_request",
          error: `tab ${tabId} is a ${tab.kind} tab, not a terminal tab`,
        });
      }
      const uploadMeta = (rawBody ?? {}) as { filename?: string; size?: number };
      const filename =
        typeof uploadMeta.filename === "string" && uploadMeta.filename.trim() !== ""
          ? uploadMeta.filename.trim()
          : "upload";
      if (typeof uploadMeta.size === "number" && uploadMeta.size > 50 * 1024 * 1024) {
        return this.error(413, {
          code: "invalid_request",
          error: "File exceeds 50MB limit",
        });
      }
      const sanitized = filename
        .replace(/\0/g, "")
        .replace(/[/\\]/g, "-")
        .replace(/^\.+/, "")
        .replace(/\.{2,}/g, "")
        .replace(/-{2,}/g, "-")
        .replace(/^-+|-+$/g, "")
        .trim() || "upload";
      const path = `/tmp/grid-state/grid/uploads/270101000000-${sanitized}`;
      this.uploadedFiles.push({ hostId, tab_id: tabId, filename, path });
      return { status: 200, body: { ok: true, path } };
    }

    // CAS + idempotency guard for workspace/page/tab mutations
    const reqObj = (rawBody ?? {}) as { expected_rev?: number; op_id?: string };
    const opId = reqObj.op_id;
    const digest = JSON.stringify({ pathname, body: { ...reqObj, op_id: undefined } });
    if (opId !== undefined) {
      if (!isValidOpId(opId)) {
        return this.error(400, { code: "invalid_request", error: `invalid op_id "${opId}"` });
      }
      const existing = state.ops.get(opId);
      if (existing) {
        if (existing.digest !== digest) {
          return this.error(409, {
            code: "idempotency_conflict",
            error: `op_id ${opId} was already used with a different payload`,
            op_id: opId,
          });
        }
        const replayed = deepClone(existing.response as Record<string, unknown>);
        replayed.idempotent_replay = true;
        return { status: 200, body: replayed };
      }
    }

    if (typeof reqObj.expected_rev !== "number" || reqObj.expected_rev !== doc.rev) {
      return this.error(409, {
        code: "rev_conflict",
        error: `workspace revision conflict: expected ${String(reqObj.expected_rev)}, current is ${doc.rev}`,
        current_rev: doc.rev,
      });
    }

    const commit = <T extends { idempotent_replay: boolean }>(resp: T): MockV2Response => {
      doc.rev += 1;
      const now = new Date().toISOString();
      doc.updated_at = now;
      state.snapshot.selection = deriveWorkspaceSelection(doc);
      if ("workspace" in resp) {
        (resp as unknown as { workspace: WorkspaceDocV2 }).workspace = deepClone(doc);
      }
      if ("selection" in resp) {
        (resp as unknown as { selection: typeof state.snapshot.selection }).selection = deepClone(
          state.snapshot.selection,
        );
      }
      if (opId) {
        state.ops.set(opId, { digest, rev: doc.rev, at: now, response: deepClone(resp) });
      }
      return { status: 200, body: deepClone(resp) };
    };

    // POST /api/grid/workspace/update
    if (pathname === "/api/grid/workspace/update") {
      const req = rawBody as UpdateWorkspaceReqV2;
      if (req.name !== undefined) doc.name = req.name;
      if (req.default_cwd !== undefined) doc.default_cwd = req.default_cwd;
      if (req.agent_preset !== undefined) doc.agent_preset = req.agent_preset;
      if (req.operator_root !== undefined) doc.operator_root = req.operator_root;
      const resp: WorkspaceMutationRespV2 = {
        workspace: doc,
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/workspace/operator
    if (pathname === "/api/grid/workspace/operator") {
      const req = rawBody as SetHostOperatorReqV2;
      if (req.target_host_id && req.target_host_id !== doc.host_id) {
        return this.error(422, {
          code: "foreign_tab",
          error: `target host ${req.target_host_id} does not match host ${doc.host_id}`,
          host_id: doc.host_id,
          target_host_id: req.target_host_id,
          tab_id: req.operator_tab_id,
        });
      }
      const curOp = doc.host_operator_tab_id ?? "";
      if (req.expected_operator_tab_id !== undefined && req.expected_operator_tab_id !== curOp) {
        return this.error(409, {
          code: "rev_conflict",
          error: `host operator_tab_id conflict: expected "${req.expected_operator_tab_id}", current is "${curOp}"`,
          current_rev: doc.rev,
        });
      }
      if (req.operator_tab_id !== "") {
        const ownershipErr = this.validateOperatorTab(state, doc, req.operator_tab_id);
        if (ownershipErr) return ownershipErr;
      }
      const previousOperatorTabId = curOp && curOp !== req.operator_tab_id ? curOp : undefined;
      doc.host_operator_tab_id = req.operator_tab_id || undefined;
      const handoffSummary =
        req.operator_tab_id !== "" &&
        (previousOperatorTabId || req.deliver_handoff || (req.handoff_note ?? "").trim() !== "")
          ? this.buildMockHandoff(state, doc, {
              role: "host",
              fromTabId: previousOperatorTabId,
              toTabId: req.operator_tab_id,
              note: req.handoff_note,
              deliver: Boolean(req.deliver_handoff),
            })
          : undefined;
      const resp: SetHostOperatorRespV2 = {
        workspace: doc,
        selection: deriveWorkspaceSelection(doc),
        ...(previousOperatorTabId ? { previous_operator_tab_id: previousOperatorTabId } : {}),
        ...(handoffSummary ? { handoff_summary: handoffSummary } : {}),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/plan-bindings/bind
    if (pathname === "/api/grid/plan-bindings/bind") {
      const req = rawBody as BindPlanReqV2;
      const parsed = parsePlanKey(req.plan_key);
      if (!parsed) {
        return this.error(400, { code: "invalid_request", error: `invalid plan_key "${req.plan_key}"` });
      }
      if (doc.plan_bindings.some((b) => b.plan_key === req.plan_key)) {
        return this.error(409, {
          code: "plan_already_bound",
          error: `plan ${req.plan_key} is already bound on this host`,
          plan_key: req.plan_key,
        });
      }
      if (req.operator_tab_id) {
        const ownershipErr = this.validateOperatorTab(state, doc, req.operator_tab_id);
        if (ownershipErr) return ownershipErr;
      }
      const now = new Date().toISOString();
      const binding: PlanBinding = {
        plan_key: req.plan_key,
        org_slug: parsed.org_slug,
        project_slug: parsed.project_slug,
        ...(req.operator_tab_id ? { operator_tab_id: req.operator_tab_id } : {}),
        ...(req.operator_root ? { operator_root: req.operator_root } : {}),
        bound_at: now,
        updated_at: now,
      };
      doc.plan_bindings.push(binding);
      doc.plan_bindings.sort((a, b) => a.plan_key.localeCompare(b.plan_key));
      const resp: PlanBindingMutationRespV2 = {
        host_id: doc.host_id,
        rev: doc.rev + 1,
        binding: deepClone(binding),
        bindings: deepClone(doc.plan_bindings),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/plan-bindings/unbind
    if (pathname === "/api/grid/plan-bindings/unbind") {
      const req = rawBody as UnbindPlanReqV2;
      if (!isValidPlanKey(req.plan_key)) {
        return this.error(400, { code: "invalid_request", error: `invalid plan_key "${req.plan_key}"` });
      }
      const idx = doc.plan_bindings.findIndex((b) => b.plan_key === req.plan_key);
      if (idx < 0) {
        return this.error(404, {
          code: "not_found",
          error: `plan ${req.plan_key} is not bound on this host`,
          plan_key: req.plan_key,
        });
      }
      doc.plan_bindings.splice(idx, 1);
      state.issueLinks = state.issueLinks.filter((l) => l.plan_key !== req.plan_key);
      const resp: UnbindPlanRespV2 = {
        host_id: doc.host_id,
        rev: doc.rev + 1,
        unbound_plan_key: req.plan_key,
        bindings: deepClone(doc.plan_bindings),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/plan-bindings/operator
    if (pathname === "/api/grid/plan-bindings/operator") {
      const req = rawBody as SetPlanOperatorReqV2;
      if (!isValidPlanKey(req.plan_key)) {
        return this.error(400, { code: "invalid_request", error: `invalid plan_key "${req.plan_key}"` });
      }
      if (req.target_host_id && req.target_host_id !== doc.host_id) {
        return this.error(422, {
          code: "foreign_tab",
          error: `target host ${req.target_host_id} does not match host ${doc.host_id}`,
          host_id: doc.host_id,
          target_host_id: req.target_host_id,
          tab_id: req.operator_tab_id,
        });
      }
      const binding = doc.plan_bindings.find((b) => b.plan_key === req.plan_key);
      if (!binding) {
        return this.error(404, {
          code: "not_found",
          error: `plan ${req.plan_key} is not bound on this host`,
          plan_key: req.plan_key,
        });
      }
      const curOp = binding.operator_tab_id ?? "";
      if (req.expected_operator_tab_id !== undefined && req.expected_operator_tab_id !== curOp) {
        return this.error(409, {
          code: "rev_conflict",
          error: `operator_tab_id conflict on ${req.plan_key}: expected "${req.expected_operator_tab_id}", current is "${curOp}"`,
          current_rev: doc.rev,
        });
      }
      if (req.operator_tab_id !== "") {
        const ownershipErr = this.validateOperatorTab(state, doc, req.operator_tab_id);
        if (ownershipErr) return ownershipErr;
      }
      const previousOperatorTabId = curOp && curOp !== req.operator_tab_id ? curOp : undefined;
      binding.operator_tab_id = req.operator_tab_id || undefined;
      binding.updated_at = new Date().toISOString();
      const handoffSummary =
        req.operator_tab_id !== "" &&
        (previousOperatorTabId || req.deliver_handoff || (req.handoff_note ?? "").trim() !== "")
          ? this.buildMockHandoff(state, doc, {
              role: "plan",
              planKey: req.plan_key,
              fromTabId: previousOperatorTabId,
              toTabId: req.operator_tab_id,
              note: req.handoff_note,
              deliver: Boolean(req.deliver_handoff),
            })
          : undefined;
      const resp: PlanBindingMutationRespV2 = {
        host_id: doc.host_id,
        rev: doc.rev + 1,
        binding: deepClone(binding),
        bindings: deepClone(doc.plan_bindings),
        ...(previousOperatorTabId ? { previous_operator_tab_id: previousOperatorTabId } : {}),
        ...(handoffSummary ? { handoff_summary: handoffSummary } : {}),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/workspace/select
    if (pathname === "/api/grid/workspace/select") {
      const req = rawBody as SelectReqV2;
      if (req.tab_id !== undefined) {
        if (!isValidTabId(req.tab_id)) {
          return this.error(400, { code: "invalid_request", error: `invalid tab_id "${req.tab_id}"` });
        }
        if (state.retiredIds.has(req.tab_id)) {
          return this.error(404, {
            code: "not_found",
            error: `tab ${req.tab_id} not found (retired)`,
            tab_id: req.tab_id,
            retired: true,
          });
        }
        const tab = doc.tabs[req.tab_id];
        if (!tab) {
          return this.error(404, {
            code: "not_found",
            error: `tab ${req.tab_id} not found`,
            tab_id: req.tab_id,
          });
        }
        const page = doc.pages[tab.page_id];
        if (!page) {
          return this.error(404, { code: "not_found", error: `page ${tab.page_id} not found` });
        }
        const pane = findPaneByTab(page.layout, tab.id);
        if (pane) {
          page.layout = replacePaneInTree(page.layout, pane.id, (p) => ({
            ...p,
            active_tab_id: tab.id,
          }));
          page.focused_pane_id = pane.id;
          page.focused_tab_id = tab.id;
        }
        doc.selected_page_id = page.id;
        const recLabels = state.snapshot.tabs?.[tab.id]?.terminal?.labels;
        if (recLabels && "unread" in recLabels) {
          delete recLabels.unread;
        }
      } else if (req.page_id !== undefined) {
        if (!isValidPageId(req.page_id)) {
          return this.error(400, { code: "invalid_request", error: `invalid page_id "${req.page_id}"` });
        }
        if (!doc.pages[req.page_id]) {
          return this.error(404, { code: "not_found", error: `page ${req.page_id} not found` });
        }
        doc.selected_page_id = req.page_id;
        reconcilePageFocus(doc.pages[req.page_id]);
        const focusedId = doc.pages[req.page_id].focused_tab_id;
        const recLabels = focusedId ? state.snapshot.tabs?.[focusedId]?.terminal?.labels : undefined;
        if (recLabels && "unread" in recLabels) {
          delete recLabels.unread;
        }
      } else {
        return this.error(400, { code: "invalid_request", error: "select requires page_id or tab_id" });
      }
      const resp: WorkspaceMutationRespV2 = {
        workspace: doc,
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/pages
    if (pathname === "/api/grid/pages") {
      const req = rawBody as CreatePageReqV2;
      if (!req.tab || !CLOSED_TAB_KINDS.has(req.tab.kind)) {
        return this.error(400, {
          code: "invalid_request",
          error: `unknown tab kind "${String(req.tab?.kind)}"`,
        });
      }
      const now = new Date().toISOString();
      const pageId = makePublicId("pg_", state.nextSeq++);
      const tabId = makePublicId("tab_", state.nextSeq++);
      const paneId = makePaneId(state.nextSeq++);
      const { tab, reconciled } = buildTabAndReconciled(doc, pageId, tabId, req.tab, now);
      const page: PageV2 = {
        id: pageId,
        title: req.title?.trim() ?? "",
        focused_pane_id: paneId,
        focused_tab_id: tabId,
        layout: { type: "pane", id: paneId, active_tab_id: tabId, tab_ids: [tabId] },
        created_at: now,
        updated_at: now,
      };
      doc.page_order.push(pageId);
      doc.pages[pageId] = page;
      doc.tabs[tabId] = tab;
      state.snapshot.tabs = { ...(state.snapshot.tabs ?? {}), [tabId]: reconciled };
      if (req.select !== false) {
        doc.selected_page_id = pageId;
      }
      const resp: CreatePageRespV2 = {
        workspace: doc,
        page: deepClone(page),
        tab: deepClone(tab),
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/pages/order
    if (pathname === "/api/grid/pages/order") {
      const req = rawBody as ReorderPagesReqV2;
      if (
        !Array.isArray(req.page_order) ||
        req.page_order.length !== doc.page_order.length ||
        req.page_order.some((id) => !doc.pages[id])
      ) {
        return this.error(400, { code: "invalid_request", error: "invalid page_order" });
      }
      doc.page_order = [...req.page_order];
      const resp: WorkspaceMutationRespV2 = {
        workspace: doc,
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/pages/{pageId}/update
    const pageUpdateMatch = pathname.match(/^\/api\/grid\/pages\/([^/]+)\/update$/);
    if (pageUpdateMatch) {
      const pageId = decodeURIComponent(pageUpdateMatch[1]);
      const page = doc.pages[pageId];
      if (!page) {
        return this.error(404, { code: "not_found", error: `page ${pageId} not found` });
      }
      const req = rawBody as UpdatePageReqV2;
      if (req.title !== undefined) page.title = req.title.trim();
      page.updated_at = new Date().toISOString();
      const resp: PageMutationRespV2 = {
        workspace: doc,
        page: deepClone(page),
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/pages/{pageId}/layout/weights
    const pageWeightsMatch = pathname.match(/^\/api\/grid\/pages\/([^/]+)\/layout\/weights$/);
    if (pageWeightsMatch) {
      const pageId = decodeURIComponent(pageWeightsMatch[1]);
      const page = doc.pages[pageId];
      if (!page) {
        return this.error(404, { code: "not_found", error: `page ${pageId} not found` });
      }
      const req = rawBody as SetSplitWeightsReqV2;
      const updated = updateWeightsAtPath(page.layout, req.path ?? [], req.weights ?? []);
      if (!updated) {
        return this.error(400, { code: "invalid_request", error: "invalid split weight path or values" });
      }
      page.layout = updated;
      page.updated_at = new Date().toISOString();
      const resp: PageMutationRespV2 = {
        workspace: doc,
        page: deepClone(page),
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/pages/{pageId}/close
    const pageCloseMatch = pathname.match(/^\/api\/grid\/pages\/([^/]+)\/close$/);
    if (pageCloseMatch) {
      const pageId = decodeURIComponent(pageCloseMatch[1]);
      const page = doc.pages[pageId];
      if (!page) {
        return this.error(404, { code: "not_found", error: `page ${pageId} not found` });
      }
      const req = rawBody as ClosePageReqV2;
      const tabIds = allTabIds(page.layout);
      const activeWorkTab = tabIds.find(
        (id) => state.snapshot.tabs?.[id]?.terminal?.active_work === true,
      );
      if (activeWorkTab && !req.confirm_active_work) {
        return this.error(409, {
          code: "active_work_confirmation_required",
          error: `tab ${activeWorkTab} has active work; pass confirm_active_work=true to terminate`,
          tab_id: activeWorkTab,
        });
      }
      const cleanup = this.cleanupBindingsForTabs(state, doc, tabIds);
      for (const tid of tabIds) {
        delete doc.tabs[tid];
        if (state.snapshot.tabs) delete state.snapshot.tabs[tid];
        state.retiredIds.add(tid);
      }
      delete doc.pages[pageId];
      doc.page_order = doc.page_order.filter((id) => id !== pageId);
      state.retiredIds.add(pageId);
      if (doc.selected_page_id === pageId) {
        doc.selected_page_id = doc.page_order[0];
      }
      const resp: ClosePageRespV2 = {
        workspace: doc,
        closed_page_id: pageId,
        closed_tab_ids: tabIds,
        binding_cleanup: cleanup,
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/tabs
    if (pathname === "/api/grid/tabs") {
      const req = rawBody as CreateTabReqV2;
      if (!req.tab || !CLOSED_TAB_KINDS.has(req.tab.kind)) {
        return this.error(400, {
          code: "invalid_request",
          error: `unknown tab kind "${String(req.tab?.kind)}"`,
        });
      }
      const now = new Date().toISOString();
      const tabId = makePublicId("tab_", state.nextSeq++);
      const placement = req.placement;
      if (!placement) {
        return this.error(400, { code: "invalid_request", error: "placement is required" });
      }

      if (placement.mode === "solo") {
        const pageId = makePublicId("pg_", state.nextSeq++);
        const paneId = makePaneId(state.nextSeq++);
        const { tab, reconciled } = buildTabAndReconciled(doc, pageId, tabId, req.tab, now);
        const page: PageV2 = {
          id: pageId,
          title: placement.page_title?.trim() ?? "",
          focused_pane_id: paneId,
          focused_tab_id: tabId,
          layout: { type: "pane", id: paneId, active_tab_id: tabId, tab_ids: [tabId] },
          created_at: now,
          updated_at: now,
        };
        doc.page_order.push(pageId);
        doc.pages[pageId] = page;
        doc.tabs[tabId] = tab;
        state.snapshot.tabs = { ...(state.snapshot.tabs ?? {}), [tabId]: reconciled };
        if (placement.focus !== false) {
          doc.selected_page_id = pageId;
        }
        const resp: TabMutationRespV2 = {
          workspace: doc,
          page: deepClone(page),
          tab: deepClone(tab),
          selection: deriveWorkspaceSelection(doc),
          idempotent_replay: false,
        };
        return commit(resp);
      }

      let targetPage: PageV2 | undefined;
      let targetPane: LayoutPaneNode | null = null;
      if (placement.mode === "top_left") {
        targetPage = placement.page_id ? doc.pages[placement.page_id] : undefined;
        if (!targetPage) {
          return this.error(404, { code: "not_found", error: "target page not found" });
        }
        targetPane = topLeftPane(targetPage.layout);
      } else if (placement.mode === "focused") {
        targetPage = placement.page_id ? doc.pages[placement.page_id] : undefined;
        if (!targetPage) {
          return this.error(404, { code: "not_found", error: "target page not found" });
        }
        targetPane =
          (targetPage.focused_tab_id
            ? findPaneByTab(targetPage.layout, targetPage.focused_tab_id)
            : null) ?? topLeftPane(targetPage.layout);
      } else if (placement.mode === "tab_pane") {
        const anchor = placement.anchor_tab_id ? doc.tabs[placement.anchor_tab_id] : undefined;
        if (!anchor) {
          return this.error(404, { code: "not_found", error: "anchor tab not found" });
        }
        targetPage = doc.pages[anchor.page_id];
        targetPane = targetPage ? findPaneByTab(targetPage.layout, anchor.id) : null;
      }

      if (!targetPage || !targetPane) {
        return this.error(400, { code: "invalid_request", error: "could not resolve target pane" });
      }

      const { tab, reconciled } = buildTabAndReconciled(doc, targetPage.id, tabId, req.tab, now);
      const shouldFocus = placement.focus !== false;
      targetPage.layout = insertTabIntoPane(
        targetPage.layout,
        targetPane.id,
        tabId,
        placement.index,
        shouldFocus,
      );
      doc.tabs[tabId] = tab;
      state.snapshot.tabs = { ...(state.snapshot.tabs ?? {}), [tabId]: reconciled };
      if (shouldFocus) {
        targetPage.focused_pane_id = targetPane.id;
        targetPage.focused_tab_id = tabId;
        doc.selected_page_id = targetPage.id;
      }
      targetPage.updated_at = now;
      const resp: TabMutationRespV2 = {
        workspace: doc,
        page: deepClone(targetPage),
        tab: deepClone(tab),
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/tabs/{tabId}/update
    const tabUpdateMatch = pathname.match(/^\/api\/grid\/tabs\/([^/]+)\/update$/);
    if (tabUpdateMatch) {
      const tabId = decodeURIComponent(tabUpdateMatch[1]);
      if (state.retiredIds.has(tabId)) {
        return this.error(404, {
          code: "not_found",
          error: `tab ${tabId} not found (retired)`,
          tab_id: tabId,
          retired: true,
        });
      }
      const tab = doc.tabs[tabId];
      if (!tab) {
        return this.error(404, { code: "not_found", error: `tab ${tabId} not found`, tab_id: tabId });
      }
      const req = rawBody as UpdateTabReqV2;
      if (req.title !== undefined) tab.title = req.title.trim();
      if (req.tags !== undefined) tab.tags = [...req.tags];
      if (req.color !== undefined) tab.color = req.color;
      if (req.marker !== undefined) tab.marker = req.marker;
      if (req.flair !== undefined) tab.flair = req.flair;
      if (req.clear_note) delete tab.note;
      else if (req.note !== undefined) tab.note = deepClone(req.note);
      if (req.webview_url !== undefined && tab.kind === "webview") {
        tab.webview = { ...(tab.webview ?? { url: "" }), url: req.webview_url };
      }
      if (req.viewport !== undefined && tab.kind === "plan" && tab.plan) {
        tab.plan = { ...tab.plan, viewport: deepClone(req.viewport) };
      }
      if (req.section !== undefined && tab.kind === "settings") {
        tab.settings = { section: req.section };
      }
      tab.updated_at = new Date().toISOString();
      const rec = state.snapshot.tabs?.[tabId];
      if (rec) {
        rec.title = tab.title;
        if (tab.webview) rec.webview = deepClone(tab.webview);
        if (tab.plan) rec.plan = deepClone(tab.plan);
        if (tab.settings) rec.settings = deepClone(tab.settings);
      }
      const page = doc.pages[tab.page_id];
      const resp: TabMutationRespV2 = {
        workspace: doc,
        page: deepClone(page),
        tab: deepClone(tab),
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/tabs/{tabId}/split
    const tabSplitMatch = pathname.match(/^\/api\/grid\/tabs\/([^/]+)\/split$/);
    if (tabSplitMatch) {
      const anchorTabId = decodeURIComponent(tabSplitMatch[1]);
      const anchorTab = doc.tabs[anchorTabId];
      if (!anchorTab) {
        return this.error(404, {
          code: "not_found",
          error: `tab ${anchorTabId} not found`,
          tab_id: anchorTabId,
        });
      }
      const req = rawBody as SplitTabReqV2;
      if (!req.tab || !CLOSED_TAB_KINDS.has(req.tab.kind)) {
        return this.error(400, {
          code: "invalid_request",
          error: `unknown tab kind "${String(req.tab?.kind)}"`,
        });
      }
      const page = doc.pages[anchorTab.page_id];
      const pane = findPaneByTab(page.layout, anchorTabId);
      if (!pane) {
        return this.error(404, { code: "not_found", error: "anchor pane not found" });
      }
      const now = new Date().toISOString();
      const newTabId = makePublicId("tab_", state.nextSeq++);
      const newPaneId = makePaneId(state.nextSeq++);
      const { tab, reconciled } = buildTabAndReconciled(doc, page.id, newTabId, req.tab, now);
      page.layout = splitPaneWithTab(
        page.layout,
        pane.id,
        newPaneId,
        newTabId,
        req.dir,
        req.side ?? "after",
        req.ratio ?? 0.5,
      );
      doc.tabs[newTabId] = tab;
      state.snapshot.tabs = { ...(state.snapshot.tabs ?? {}), [newTabId]: reconciled };
      if (req.focus !== false) {
        page.focused_pane_id = newPaneId;
        page.focused_tab_id = newTabId;
        doc.selected_page_id = page.id;
      }
      page.updated_at = now;
      const resp: TabMutationRespV2 = {
        workspace: doc,
        page: deepClone(page),
        tab: deepClone(tab),
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/tabs/{tabId}/move
    const tabMoveMatch = pathname.match(/^\/api\/grid\/tabs\/([^/]+)\/move$/);
    if (tabMoveMatch) {
      const tabId = decodeURIComponent(tabMoveMatch[1]);
      const req = rawBody as MoveTabReqV2;
      if (req.target_host_id && req.target_host_id !== doc.host_id) {
        return this.error(422, {
          code: "cross_host_move_forbidden",
          error: `cannot move tab ${tabId} from ${doc.host_id} to ${req.target_host_id}`,
          host_id: doc.host_id,
          target_host_id: req.target_host_id,
          tab_id: tabId,
        });
      }
      const tab = doc.tabs[tabId];
      if (!tab) {
        return this.error(404, { code: "not_found", error: `tab ${tabId} not found`, tab_id: tabId });
      }
      const sourcePageId = tab.page_id;
      const sourcePage = doc.pages[sourcePageId];
      if (!sourcePage) {
        return this.error(404, { code: "not_found", error: `page ${sourcePageId} not found` });
      }

      const now = new Date().toISOString();
      const target = req.target;
      let targetPage: PageV2;
      let targetPaneId: string;

      if (target.mode === "new_page") {
        sourcePage.layout = removeTabFromLayout(sourcePage.layout, tabId);
        const newPageId = makePublicId("pg_", state.nextSeq++);
        const newPaneId = makePaneId(state.nextSeq++);
        targetPage = {
          id: newPageId,
          title: target.page_title?.trim() ?? "",
          focused_pane_id: newPaneId,
          focused_tab_id: tabId,
          layout: { type: "pane", id: newPaneId, active_tab_id: tabId, tab_ids: [tabId] },
          created_at: now,
          updated_at: now,
        };
        doc.page_order.push(newPageId);
        doc.pages[newPageId] = targetPage;
        targetPaneId = newPaneId;
      } else if (target.mode === "page_top_left") {
        const dst = target.target_page_id ? doc.pages[target.target_page_id] : undefined;
        if (!dst) {
          return this.error(404, { code: "not_found", error: "target page not found" });
        }
        sourcePage.layout = removeTabFromLayout(sourcePage.layout, tabId);
        const tl = topLeftPane(dst.layout);
        if (!tl) {
          const newPaneId = makePaneId(state.nextSeq++);
          dst.layout = { type: "pane", id: newPaneId, active_tab_id: tabId, tab_ids: [tabId] };
          targetPaneId = newPaneId;
        } else {
          dst.layout = insertTabIntoPane(dst.layout, tl.id, tabId, target.index, true);
          targetPaneId = tl.id;
        }
        targetPage = dst;
      } else if (target.mode === "tab_pane") {
        const anchor = target.target_tab_id ? doc.tabs[target.target_tab_id] : undefined;
        if (!anchor || anchor.id === tabId) {
          return this.error(400, { code: "invalid_request", error: "invalid target_tab_id" });
        }
        const dst = doc.pages[anchor.page_id];
        sourcePage.layout = removeTabFromLayout(sourcePage.layout, tabId);
        const pane = findPaneByTab(dst.layout, anchor.id);
        if (!pane) {
          return this.error(404, { code: "not_found", error: "target pane not found" });
        }
        dst.layout = insertTabIntoPane(dst.layout, pane.id, tabId, target.index, true);
        targetPage = dst;
        targetPaneId = pane.id;
      } else if (target.mode === "split_tab") {
        const anchor = target.target_tab_id ? doc.tabs[target.target_tab_id] : undefined;
        if (!anchor || anchor.id === tabId) {
          return this.error(400, { code: "invalid_request", error: "invalid target_tab_id" });
        }
        const dst = doc.pages[anchor.page_id];
        sourcePage.layout = removeTabFromLayout(sourcePage.layout, tabId);
        const pane = findPaneByTab(dst.layout, anchor.id);
        if (!pane) {
          return this.error(404, { code: "not_found", error: "target pane not found" });
        }
        const newPaneId = makePaneId(state.nextSeq++);
        dst.layout = splitPaneWithTab(
          dst.layout,
          pane.id,
          newPaneId,
          tabId,
          target.dir ?? "h",
          target.side ?? "after",
          target.ratio ?? 0.5,
        );
        targetPage = dst;
        targetPaneId = newPaneId;
      } else {
        return this.error(400, { code: "invalid_request", error: "unknown move mode" });
      }

      tab.page_id = targetPage.id;
      tab.updated_at = now;
      if (state.snapshot.tabs?.[tabId]) {
        state.snapshot.tabs[tabId].page_id = targetPage.id;
      }

      let sourcePageRemoved = false;
      if (sourcePage.id !== targetPage.id && sourcePage.layout === null) {
        delete doc.pages[sourcePageId];
        doc.page_order = doc.page_order.filter((id) => id !== sourcePageId);
        state.retiredIds.add(sourcePageId);
        sourcePageRemoved = true;
      } else {
        reconcilePageFocus(sourcePage);
      }

      if (req.focus !== false) {
        targetPage.focused_pane_id = targetPaneId;
        targetPage.focused_tab_id = tabId;
        doc.selected_page_id = targetPage.id;
      } else {
        reconcilePageFocus(targetPage);
      }

      const resp: MoveTabRespV2 = {
        workspace: doc,
        source_page_id: sourcePageId,
        source_page_removed: sourcePageRemoved,
        target_page_id: targetPage.id,
        tab: deepClone(tab),
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/tabs/{tabId}/close
    const tabCloseMatch = pathname.match(/^\/api\/grid\/tabs\/([^/]+)\/close$/);
    if (tabCloseMatch) {
      const tabId = decodeURIComponent(tabCloseMatch[1]);
      if (state.retiredIds.has(tabId)) {
        return this.error(404, {
          code: "not_found",
          error: `tab ${tabId} not found (retired)`,
          tab_id: tabId,
          retired: true,
        });
      }
      const tab = doc.tabs[tabId];
      if (!tab) {
        return this.error(404, { code: "not_found", error: `tab ${tabId} not found`, tab_id: tabId });
      }
      const req = rawBody as CloseTabReqV2;
      const rec = state.snapshot.tabs?.[tabId];
      if (tab.kind === "terminal" && rec?.terminal?.active_work && !req.confirm_active_work) {
        return this.error(409, {
          code: "active_work_confirmation_required",
          error: `tab ${tabId} has active work; pass confirm_active_work=true to terminate`,
          tab_id: tabId,
        });
      }

      // Closing a `plan` Tab removes only that view while keeping bindings intact.
      const cleanup: TabBindingCleanupResult =
        tab.kind === "plan"
          ? { cleared_operator_plan_keys: [], deleted_issue_links: 0 }
          : this.cleanupBindingsForTabs(state, doc, [tabId]);

      const pageId = tab.page_id;
      const page = doc.pages[pageId];
      delete doc.tabs[tabId];
      if (state.snapshot.tabs) delete state.snapshot.tabs[tabId];
      state.retiredIds.add(tabId);

      let closedPageId: string | undefined;
      if (page) {
        page.layout = removeTabFromLayout(page.layout, tabId);
        if (page.layout === null) {
          delete doc.pages[pageId];
          doc.page_order = doc.page_order.filter((id) => id !== pageId);
          state.retiredIds.add(pageId);
          closedPageId = pageId;
          if (doc.selected_page_id === pageId) {
            doc.selected_page_id = doc.page_order[0];
          }
        } else {
          reconcilePageFocus(page);
        }
      }

      const resp: CloseTabRespV2 = {
        workspace: doc,
        closed_tab_id: tabId,
        ...(closedPageId ? { closed_page_id: closedPageId } : {}),
        binding_cleanup: cleanup,
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    // POST /api/grid/tabs/respawn-batch
    if (pathname === "/api/grid/tabs/respawn-batch") {
      const req = rawBody as RespawnTabsBatchReqV2;
      if (!Array.isArray(req.tab_ids) || req.tab_ids.length === 0) {
        return this.error(400, {
          code: "invalid_request",
          error: "tab_ids must be a non-empty array",
        });
      }
      const results: RespawnTabBatchResultV2[] = [];
      let anyRespawned = false;
      for (const tabId of req.tab_ids) {
        const tab = doc.tabs[tabId];
        if (!tab || tab.kind !== "terminal") {
          results.push({
            tab_id: tabId,
            status: "error",
            error: `terminal tab ${tabId} not found`,
          });
          continue;
        }
        const injectedErr = state.failRespawnErrors?.get(tabId);
        if (injectedErr) {
          results.push({
            tab_id: tabId,
            status: "error",
            error: injectedErr,
          });
          continue;
        }
        const rec = state.snapshot.tabs?.[tabId];
        if (rec?.terminal && !isTabRestorable(rec)) {
          results.push({
            tab_id: tabId,
            status: "skipped",
            reason: "already_live",
            cwd: rec.terminal.cwd,
          });
          continue;
        }
        const resolvedCwd =
          rec?.terminal?.last_cwd ||
          rec?.terminal?.cwd ||
          tab.terminal?.spawn?.cwd ||
          doc.default_cwd;
        const resumedAgent =
          req.resume_agents && rec?.terminal?.resumable_agent
            ? deepClone(rec.terminal.resumable_agent)
            : undefined;
        if (rec?.terminal) {
          rec.terminal.state = "live";
          rec.terminal.restorable = false;
          if (resolvedCwd) rec.terminal.cwd = resolvedCwd;
          delete rec.terminal.resumable_agent;
          if (req.cols) rec.terminal.cols = req.cols;
          if (req.rows) rec.terminal.rows = req.rows;
        }
        anyRespawned = true;
        results.push({
          tab_id: tabId,
          status: "respawned",
          ...(resolvedCwd ? { cwd: resolvedCwd } : {}),
          ...(resumedAgent ? { resumed_agent: resumedAgent } : {}),
        });
      }
      const resp: RespawnTabsBatchRespV2 = {
        workspace: doc,
        selection: deriveWorkspaceSelection(doc),
        results,
        idempotent_replay: false,
      };
      if (!anyRespawned) {
        return { status: 200, body: deepClone(resp) };
      }
      return commit(resp);
    }

    // POST /api/grid/tabs/{tabId}/respawn
    const tabRespawnMatch = pathname.match(/^\/api\/grid\/tabs\/([^/]+)\/respawn$/);
    if (tabRespawnMatch) {
      const tabId = decodeURIComponent(tabRespawnMatch[1]);
      const tab = doc.tabs[tabId];
      if (!tab || tab.kind !== "terminal") {
        return this.error(404, {
          code: "not_found",
          error: `terminal tab ${tabId} not found`,
          tab_id: tabId,
        });
      }
      const req = rawBody as RespawnTabReqV2;
      const rec = state.snapshot.tabs?.[tabId];
      if (rec?.terminal) {
        rec.terminal.state = "live";
        rec.terminal.restorable = false;
        delete rec.terminal.resumable_agent;
        if (req.cols) rec.terminal.cols = req.cols;
        if (req.rows) rec.terminal.rows = req.rows;
      }
      const resp: TabMutationRespV2 = {
        workspace: doc,
        page: deepClone(doc.pages[tab.page_id]),
        tab: deepClone(tab),
        selection: deriveWorkspaceSelection(doc),
        idempotent_replay: false,
      };
      return commit(resp);
    }

    return this.error(404, { code: "not_found", error: `unknown route ${upperMethod} ${pathname}` });
  }

  private validateOperatorTab(
    state: MockV2HostState,
    doc: WorkspaceDocV2,
    tabId: string,
  ): MockV2Response | null {
    if (!isValidTabId(tabId)) {
      return this.error(400, { code: "invalid_request", error: `invalid tab_id "${tabId}"` });
    }
    if (state.retiredIds.has(tabId)) {
      return this.error(404, {
        code: "not_found",
        error: `tab ${tabId} not found (retired)`,
        tab_id: tabId,
        retired: true,
      });
    }
    const tab = doc.tabs[tabId];
    if (!tab) {
      for (const [otherHostId, otherState] of this.hosts.entries()) {
        if (otherHostId !== doc.host_id && otherState.snapshot.workspace?.tabs[tabId]) {
          return this.error(422, {
            code: "foreign_tab",
            error: `tab ${tabId} belongs to host ${otherHostId}, not ${doc.host_id}`,
            host_id: doc.host_id,
            target_host_id: otherHostId,
            tab_id: tabId,
          });
        }
      }
      return this.error(404, {
        code: "not_found",
        error: `tab ${tabId} not found`,
        tab_id: tabId,
      });
    }
    if (tab.kind !== "terminal") {
      return this.error(400, {
        code: "invalid_request",
        error: `operator tab ${tabId} must be kind terminal, got ${tab.kind}`,
        tab_id: tabId,
      });
    }
    return null;
  }

  private buildMockHandoff(
    state: MockV2HostState,
    doc: WorkspaceDocV2,
    opts: {
      role: "plan" | "host";
      planKey?: string;
      fromTabId?: string;
      toTabId: string;
      note?: string;
      deliver: boolean;
    },
  ): OperatorHandoffSummaryV2 {
    const fromTab = opts.fromTabId ? doc.tabs[opts.fromTabId] : undefined;
    const toTab = doc.tabs[opts.toTabId];
    const recTo = state.snapshot.tabs?.[opts.toTabId];
    const agentState = recTo?.terminal?.agent?.state;
    const isIdle =
      recTo?.kind === "terminal" &&
      recTo.terminal?.state === "live" &&
      (agentState === "idle" || (!agentState && !recTo.terminal.active_work));
    const delivered = opts.deliver && isIdle;
    const note = opts.note?.trim() || undefined;
    const header =
      opts.role === "plan"
        ? `[grid handoff] Plan Operator (${opts.planKey ?? ""})`
        : "[grid handoff] Host Operator";
    const text = [
      `${header}: ${opts.fromTabId ? `${opts.fromTabId} -> ${opts.toTabId} (prior tab demoted, kept alive)` : `assigned ${opts.toTabId}`}`,
      note ? `Note: ${note}` : "",
    ]
      .filter(Boolean)
      .join("\n");
    if (delivered) {
      this.sentTerminals.push({
        hostId: doc.host_id,
        tab_id: opts.toTabId,
        text,
        enter: true,
      });
    }
    return {
      role: opts.role,
      ...(opts.planKey ? { plan_key: opts.planKey } : {}),
      ...(opts.fromTabId ? { from_tab_id: opts.fromTabId } : {}),
      ...(fromTab?.title ? { from_tab_title: fromTab.title } : {}),
      to_tab_id: opts.toTabId,
      ...(toTab?.title ? { to_tab_title: toTab.title } : {}),
      ...(opts.role === "host"
        ? { bound_plans: doc.plan_bindings.map((b) => b.plan_key).sort() }
        : {}),
      ...(note ? { note } : {}),
      text,
      delivered,
    };
  }

  private cleanupBindingsForTabs(
    state: MockV2HostState,
    doc: WorkspaceDocV2,
    tabIds: string[],
  ): TabBindingCleanupResult {
    const idSet = new Set(tabIds);
    let clearedHostOperator = false;
    if (doc.host_operator_tab_id && idSet.has(doc.host_operator_tab_id)) {
      doc.host_operator_tab_id = undefined;
      clearedHostOperator = true;
    }
    const clearedOperatorPlanKeys: string[] = [];
    for (const binding of doc.plan_bindings) {
      if (binding.operator_tab_id && idSet.has(binding.operator_tab_id)) {
        clearedOperatorPlanKeys.push(binding.plan_key);
        binding.operator_tab_id = undefined;
      }
    }
    const before = state.issueLinks.length;
    state.issueLinks = state.issueLinks.filter((link) => !idSet.has(link.tab_id));
    const deletedIssueLinks = before - state.issueLinks.length;
    return {
      ...(clearedHostOperator ? { cleared_host_operator: true } : {}),
      ...(clearedOperatorPlanKeys.length > 0
        ? { cleared_operator_plan_keys: clearedOperatorPlanKeys }
        : {}),
      ...(deletedIssueLinks > 0 ? { deleted_issue_links: deletedIssueLinks } : {}),
    };
  }

  /**
   * Build a `fetch`-compatible handler for Vitest tests so `hostFetch` routes
   * directly into the isolated in-memory v2 simulator without real sockets.
   */
  createFetchMock(opts?: {
    defaultHostId?: string;
    delayByHostMs?: Record<string, number>;
  }): typeof fetch {
    return (async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const urlStr =
        typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      const method = (init?.method ?? "GET").toUpperCase();
      const headers = new Headers(init?.headers);
      const hostId = this.resolveHostIdForUrl(urlStr, opts?.defaultHostId);

      const delay = opts?.delayByHostMs?.[hostId] ?? 0;
      if (delay > 0) {
        await new Promise((resolve) => setTimeout(resolve, delay));
      }

      let pathWithQuery = urlStr;
      try {
        const parsed = new URL(urlStr);
        pathWithQuery = `${parsed.pathname}${parsed.search}`;
      } catch {
        // already root-relative
      }

      let body: unknown;
      if (typeof FormData !== "undefined" && init?.body instanceof FormData) {
        const file = init.body.get("file");
        if (file && typeof file === "object" && "name" in file && "size" in file) {
          body = { filename: (file as File).name, size: (file as File).size };
        }
      } else if (typeof init?.body === "string" && init.body.length > 0) {
        try {
          body = JSON.parse(init.body);
        } catch {
          return new Response(
            JSON.stringify({ code: "invalid_request", error: "malformed JSON" }),
            { status: 400, headers: { "Content-Type": "application/json" } },
          );
        }
      }

      const res = this.handleRequest(hostId, method, pathWithQuery, headers, body);
      return new Response(JSON.stringify(res.body), {
        status: res.status,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch;
  }
}
