/**
 * Existing-view adapters for Grid Pages API v2 (`SHL-205`).
 *
 * Adapts `PageV2`, `TabV2`, and `ReconciledTabV2` onto existing Grid.app
 * primitives (`WindowInfo` for `StatusDot` / `tab-unread`, terminal stream
 * posture, host-scoped webview guest identity, plan viewport, settings
 * section, and server-formatted Tab addresses with ID-only fallback).
 *
 * Invariant: internal `pane_<ULID>` and private engine/terminal IDs never
 * appear in any adapted view model.
 */

import { resolveCliIcon } from "@/components/cli-icons";
import {
  isFailish,
  otherOpenPrSummary,
  prGlyphColor,
  prOwnsGlyph,
  statusDotState,
  type ExecutionStatus,
  type OtherOpenPrSummary,
} from "@/components/pr-status-model";
import {
  computeTerminalStreamPosture,
  paneTabCountForTab,
  tabKindMeta,
  type TerminalStreamPosture,
} from "@/lib/grid-v2-layout";
import type { PaneInfo, PrRef, WindowInfo } from "@/types";
import {
  allTabIds,
  getTabDisplayAddress,
  isSoloPage,
  parseCanonicalTabUrl,
  type PageV2,
  type PlanBinding,
  type PlanTabViewport,
  type ReconciledTabV2,
  type ReconciledTerminalV2,
  type TabKind,
  type TabV2,
  type WorkspaceDocV2,
  type WorkspaceSelection,
} from "@/types/grid-v2";

const SHELL_NAMES = new Set([
  "sh",
  "-sh",
  "bash",
  "-bash",
  "zsh",
  "-zsh",
  "fish",
  "-fish",
  "dash",
  "-dash",
  "ash",
  "-ash",
  "ksh",
  "-ksh",
  "tcsh",
  "-tcsh",
  "csh",
  "-csh",
  "nu",
  "xonsh",
  "elvish",
  "pwsh",
]);

function commandBasename(raw: string | undefined): string {
  if (!raw) return "";
  const trimmed = raw.trim().replace(/^["']|["']$/g, "");
  if (!trimmed) return "";
  const firstWord = trimmed.split(/\s+/)[0] ?? "";
  const slashIdx = firstWord.lastIndexOf("/");
  return (slashIdx >= 0 ? firstWord.slice(slashIdx + 1) : firstWord).toLowerCase();
}

function isNonShellCommand(raw: string | undefined): boolean {
  const base = commandBasename(raw);
  return base.length > 0 && !SHELL_NAMES.has(base);
}

function parseAgentProvider(agentSession: string | undefined): string | undefined {
  if (!agentSession) return undefined;
  const trimmed = agentSession.trim();
  if (!trimmed) return undefined;
  const colonIdx = trimmed.indexOf(":");
  if (colonIdx > 0) {
    return trimmed.slice(0, colonIdx).trim().toLowerCase() || undefined;
  }
  if (resolveCliIcon(trimmed) !== "agent") {
    return trimmed.toLowerCase();
  }
  return undefined;
}

function isTerminalFailed(term: ReconciledTerminalV2 | undefined): boolean {
  if (!term) return false;
  if (term.agent?.state === "failed") return true;
  if (term.state === "exited") {
    if (term.exit_code !== undefined && term.exit_code !== 0) return true;
    if (term.signal !== undefined && term.signal !== 0) return true;
  }
  return false;
}

function isTerminalCommandRunning(
  term: ReconciledTerminalV2 | undefined,
  command: string,
): boolean {
  if (!term || term.state !== "live") return false;
  if (
    term.foreground_pid !== undefined &&
    term.shell_pid !== undefined &&
    term.foreground_pid !== term.shell_pid
  ) {
    return true;
  }
  return isNonShellCommand(command);
}

// --- Server-Formatted Tab Address View ---

export const NO_CANONICAL_ORIGIN_REASON =
  "Copy Link requires a registered HTTPS FQDN origin on this host; Copy Tab ID is still available.";

export interface GridV2TabAddressView {
  tabId: string;
  canonicalUrl?: string;
  displayAddress: string;
  canCopyLink: boolean;
  linkUnavailableReason?: string;
}

/**
 * Derive Copy Tab ID / Copy Link view state from a server-supplied `TabV2`.
 * Never fabricates a canonical URL client-side; validates any server-supplied
 * `canonical_url` with `parseCanonicalTabUrl` and falls back to bare `tab_<12>`.
 */
export function gridV2TabAddressView(
  tab: Pick<TabV2, "id" | "canonical_url">,
): GridV2TabAddressView {
  const parsed = tab.canonical_url ? parseCanonicalTabUrl(tab.canonical_url) : null;
  const validCanonicalUrl =
    parsed && parsed.tab_id === tab.id ? tab.canonical_url : undefined;

  if (validCanonicalUrl) {
    return {
      tabId: tab.id,
      canonicalUrl: validCanonicalUrl,
      displayAddress: getTabDisplayAddress({ id: tab.id, canonical_url: validCanonicalUrl }),
      canCopyLink: true,
    };
  }
  return {
    tabId: tab.id,
    displayAddress: tab.id,
    canCopyLink: false,
    linkUnavailableReason: NO_CANONICAL_ORIGIN_REASON,
  };
}

// --- Labels & Plan Issue PR/Branch Projection ---

export interface GridV2IssuePrMeta {
  gitBranch?: string;
  prUrl?: string;
  prNumber?: number;
  prState?: "open" | "merged" | "closed";
  prChecks?: "pass" | "fail" | "pending" | "none";
  prReview?: "approved" | "changes_requested" | "review_required" | "none";
  prIsDraft?: boolean;
  prs?: PrRef[];
}

export type GridV2PlanIssueLookup = Readonly<Record<string, GridV2IssuePrMeta>>;

function narrowPrState(raw: string | undefined): WindowInfo["prState"] | undefined {
  if (raw === "open" || raw === "merged" || raw === "closed") return raw;
  return undefined;
}

function narrowPrChecks(raw: string | undefined): WindowInfo["prChecks"] | undefined {
  if (raw === "pass" || raw === "fail" || raw === "pending" || raw === "none") return raw;
  return undefined;
}

function narrowPrReview(raw: string | undefined): WindowInfo["prReview"] | undefined {
  if (
    raw === "approved" ||
    raw === "changes_requested" ||
    raw === "review_required" ||
    raw === "none"
  ) {
    return raw;
  }
  return undefined;
}

function parsePositiveInt(raw: string | undefined): number | undefined {
  if (!raw) return undefined;
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) return undefined;
  const num = Number(trimmed);
  return Number.isSafeInteger(num) && num > 0 ? num : undefined;
}

function isSafeHttpUrl(raw: string | undefined): string | undefined {
  if (!raw) return undefined;
  const trimmed = raw.trim();
  if (trimmed.startsWith("https://") || trimmed.startsWith("http://")) {
    return trimmed;
  }
  return undefined;
}

export function extractTabPrAndBranch(
  tab: TabV2,
  reconciled: ReconciledTabV2 | undefined,
  planIssueLookup?: GridV2PlanIssueLookup,
): GridV2IssuePrMeta {
  const labels = reconciled?.terminal?.labels;
  const issueMeta = tab.plan_issue ? planIssueLookup?.[tab.plan_issue] : undefined;

  const gitBranch =
    labels?.git_branch?.trim() ||
    labels?.branch?.trim() ||
    issueMeta?.gitBranch?.trim() ||
    undefined;

  const prNumber = parsePositiveInt(labels?.pr_number) ?? issueMeta?.prNumber;
  const prUrl = isSafeHttpUrl(labels?.pr_url) ?? issueMeta?.prUrl;
  const prIsDraft =
    labels?.pr_draft !== undefined
      ? labels.pr_draft === "true" || labels.pr_draft === "1"
      : issueMeta?.prIsDraft;
  const rawState = narrowPrState(labels?.pr_state) ?? issueMeta?.prState;
  const prState = rawState ?? (prNumber ? "open" : undefined);
  const prChecks = narrowPrChecks(labels?.pr_checks) ?? issueMeta?.prChecks;
  const prReview = narrowPrReview(labels?.pr_review) ?? issueMeta?.prReview;

  let prs = issueMeta?.prs;
  if (!prs && prNumber && prState) {
    prs = [
      {
        number: prNumber,
        url: prUrl ?? "",
        state: prState,
        isDraft: prIsDraft,
        checks: prChecks,
        review: prReview,
      },
    ];
  }

  return {
    ...(gitBranch ? { gitBranch } : {}),
    ...(prUrl ? { prUrl } : {}),
    ...(prNumber ? { prNumber } : {}),
    ...(prState ? { prState } : {}),
    ...(prChecks ? { prChecks } : {}),
    ...(prReview ? { prReview } : {}),
    ...(prIsDraft !== undefined ? { prIsDraft } : {}),
    ...(prs ? { prs } : {}),
  };
}

// --- WindowInfo Projection for Existing StatusDot / Unread Consumers ---

export function gridV2TabToWindowInfo(
  tab: TabV2,
  reconciled: ReconciledTabV2 | undefined,
  workspace: WorkspaceDocV2,
  isFocused: boolean,
  index: number = 0,
  planIssueLookup?: GridV2PlanIssueLookup,
): WindowInfo {
  if (tab.kind !== "terminal") {
    return {
      windowId: tab.id,
      index,
      name: tab.title,
      worktreePath: workspace.default_cwd ?? "",
      activity: "idle",
      isActiveWindow: isFocused,
      activityTimestamp: 0,
      panes: [],
    };
  }

  const term = reconciled?.terminal;
  const agent = term?.agent;
  const labels = term?.labels;
  const cwd = term?.cwd ?? tab.terminal?.spawn?.cwd ?? workspace.default_cwd ?? "";
  const command = term?.foreground_comm ?? term?.argv?.[0] ?? tab.terminal?.spawn?.argv?.[0] ?? "";
  const parsedProvider =
    parseAgentProvider(agent?.agent_session) ??
    parseAgentProvider(labels?.agent_cli ?? labels?.cli);
  const cmdBase = commandBasename(command);
  const hasKnownCli = cmdBase.length > 0 && resolveCliIcon(cmdBase) !== "agent";
  const hasSidecar = Boolean(
    agent && (agent.state || agent.agent_session || agent.agent_result),
  );
  const agentProvider =
    parsedProvider ?? (hasKnownCli ? cmdBase : hasSidecar ? "agent" : undefined);
  const hasAgent = agentProvider !== undefined;
  const failed = isTerminalFailed(term);
  const commandRunning = isTerminalCommandRunning(term, command);
  const prAndBranch = extractTabPrAndBranch(tab, reconciled, planIssueLookup);

  const pane: PaneInfo = {
    paneId: tab.id,
    paneIndex: 0,
    cwd,
    command,
    isActive: true,
    commandRunning,
    agentState: agent?.state,
    agentSessionRef: agent?.agent_session || (agent?.agent_result ? `grid:${tab.id}` : undefined),
    agentResultId: agent?.agent_result || undefined,
    agentFailed: failed || undefined,
    agentProvider,
    ...(prAndBranch.gitBranch ? { gitBranch: prAndBranch.gitBranch } : {}),
  };

  const active =
    agent?.state === "waiting" ||
    (hasAgent ? agent?.state === "active" : commandRunning);

  return {
    windowId: tab.id,
    index,
    name: tab.title,
    worktreePath: cwd,
    activity: active ? "active" : "idle",
    isActiveWindow: isFocused,
    activityTimestamp: agent?.updated_at ?? 0,
    paneCommand: command || undefined,
    agentProvider,
    agentSessionRef: pane.agentSessionRef,
    statusPaneId: hasAgent ? tab.id : undefined,
    agentState: agent?.state,
    agentFailed: failed || undefined,
    ...(prAndBranch.prUrl ? { prUrl: prAndBranch.prUrl } : {}),
    ...(prAndBranch.prNumber ? { prNumber: prAndBranch.prNumber } : {}),
    ...(prAndBranch.prState ? { prState: prAndBranch.prState } : {}),
    ...(prAndBranch.prChecks ? { prChecks: prAndBranch.prChecks } : {}),
    ...(prAndBranch.prReview ? { prReview: prAndBranch.prReview } : {}),
    ...(prAndBranch.prIsDraft !== undefined ? { prIsDraft: prAndBranch.prIsDraft } : {}),
    ...(prAndBranch.prs ? { prs: prAndBranch.prs } : {}),
    panes: [pane],
  };
}

// --- Page & Tab Sidebar Adapter ---

export interface GridV2SidebarTabItem {
  tabId: string;
  pageId: string;
  kind: TabKind;
  kindGlyph: string;
  title: string;
  address: GridV2TabAddressView;
  isVisible: boolean;
  isFocused: boolean;
  activeWork: boolean;
  isOperator: boolean;
  paneTabCount: number;
  windowInfo: WindowInfo;
  gitBranch?: string;
  execution: ExecutionStatus;
  hasPr: boolean;
  prColorClass: string;
  prOtherOpen: OtherOpenPrSummary;
  initialUnreadHint: boolean;
}

export interface GridV2SidebarPageModel {
  pageId: string;
  title: string;
  isSolo: boolean;
  isSelected: boolean;
  hasActiveWork: boolean;
  tabs: GridV2SidebarTabItem[];
}

export interface CollapsedPageRollup {
  /** Highest-priority active/attention child (`waiting` > `failed` > `working`), or null when all idle/non-terminal. */
  statusTab: GridV2SidebarTabItem | null;
  /** Linked PR owner to promote onto the collapsed Page row (fail-ish open PR > open PR > first PR). */
  prTab: GridV2SidebarTabItem | null;
  tabCount: number;
  unread: boolean;
}

const COLLAPSED_EXECUTION_RANK: Readonly<Record<ExecutionStatus, number>> = {
  waiting: 3,
  failed: 2,
  working: 1,
  idle: 0,
  unknown: 0,
};

/**
 * Compute the collapsed-only multi-Tab Page rollup (`docs/specs/status-pyramid.md`):
 * - Execution precedence strictly `waiting` > `failed` > `working`.
 * - PR rollup picks the highest-priority child owning a PR (fail-ish open > open > merged/closed).
 * - Unread rollup is true when any child Tab is unread.
 * Callers MUST render this rollup only while the Page is collapsed and stop
 * repeating it on the parent row when expanded.
 */
export function computeCollapsedPageRollup(
  tabs: readonly GridV2SidebarTabItem[],
  isTabUnread: (tabId: string) => boolean,
): CollapsedPageRollup {
  let statusTab: GridV2SidebarTabItem | null = null;
  let bestRank = 0;

  let prTab: GridV2SidebarTabItem | null = null;
  let bestPrRank = 0;

  let unread = false;

  for (const t of tabs) {
    const rank = COLLAPSED_EXECUTION_RANK[t.execution];
    if (rank > bestRank) {
      bestRank = rank;
      statusTab = t;
    }

    if (t.hasPr) {
      const prRank =
        t.windowInfo.prState === "open" && isFailish(t.windowInfo)
          ? 4
          : t.windowInfo.prState === "open" && !t.windowInfo.prIsDraft
            ? 3
            : t.windowInfo.prState === "open"
              ? 2
              : 1;
      if (prRank > bestPrRank) {
        bestPrRank = prRank;
        prTab = t;
      }
    }

    if (!unread && isTabUnread(t.tabId)) {
      unread = true;
    }
  }

  return {
    statusTab,
    prTab,
    tabCount: tabs.length,
    unread,
  };
}

export function gridV2PageToSidebarModel(
  page: PageV2,
  workspace: WorkspaceDocV2,
  reconciledTabs: Record<string, ReconciledTabV2> | undefined,
  selection: WorkspaceSelection,
  planIssueLookup?: GridV2PlanIssueLookup,
): GridV2SidebarPageModel {
  const isSelected = selection.selected_page_id === page.id;
  const visibleSet = new Set(isSelected ? selection.visible_tab_ids : []);
  const operatorTabIds = new Set(
    workspace.plan_bindings
      .map((b) => b.operator_tab_id)
      .filter((id): id is string => Boolean(id)),
  );

  const orderedIds = allTabIds(page.layout);
  const tabs: GridV2SidebarTabItem[] = [];
  let hasActiveWork = false;

  for (let i = 0; i < orderedIds.length; i++) {
    const tabId = orderedIds[i];
    const tab = workspace.tabs[tabId];
    if (!tab) continue;
    const rec = reconciledTabs?.[tabId];
    const isFocused = isSelected && selection.focused_tab_id === tabId;
    const isVisible = visibleSet.has(tabId);
    const activeWork = Boolean(tab.kind === "terminal" && rec?.terminal?.active_work);
    if (activeWork) hasActiveWork = true;

    const windowInfo = gridV2TabToWindowInfo(
      tab,
      rec,
      workspace,
      isFocused,
      i,
      planIssueLookup,
    );
    const dotState = statusDotState(windowInfo);
    const hasPr = tab.kind === "terminal" && prOwnsGlyph(windowInfo);
    const gitBranch = windowInfo.panes?.[0]?.gitBranch;

    tabs.push({
      tabId,
      pageId: page.id,
      kind: tab.kind,
      kindGlyph: tabKindMeta(tab.kind).glyph,
      title: tab.title,
      address: gridV2TabAddressView(tab),
      isVisible,
      isFocused,
      activeWork,
      isOperator: operatorTabIds.has(tabId) || tab.role === "operator",
      paneTabCount: paneTabCountForTab(page, tabId),
      windowInfo,
      ...(gitBranch ? { gitBranch } : {}),
      execution: tab.kind === "terminal" ? dotState.execution : "idle",
      hasPr,
      prColorClass: hasPr ? prGlyphColor(windowInfo) : "",
      prOtherOpen: hasPr ? otherOpenPrSummary(windowInfo) : { count: 0, failing: false },
      initialUnreadHint: rec?.terminal?.labels?.unread === "true",
    });
  }

  return {
    pageId: page.id,
    title: page.title,
    isSolo: isSoloPage(page),
    isSelected,
    hasActiveWork,
    tabs,
  };
}

// --- Kind-Specific Existing View Adapters ---

export interface GridV2TerminalViewAdapter {
  tabId: string;
  streamTarget: string;
  title: string;
  liveState: ReconciledTerminalV2["state"] | "loading";
  cwd: string;
  activeWork: boolean;
  posture: TerminalStreamPosture;
  windowInfo: WindowInfo;
}

export function adaptGridV2TerminalView(
  tab: TabV2,
  reconciled: ReconciledTabV2 | undefined,
  workspace: WorkspaceDocV2,
  selection: WorkspaceSelection,
  readOnly: boolean = false,
): GridV2TerminalViewAdapter {
  const posture = computeTerminalStreamPosture({
    tabId: tab.id,
    visibleTabIds: selection.visible_tab_ids,
    focusedTabId: selection.focused_tab_id,
    readOnly,
  });
  const term = reconciled?.terminal;
  return {
    tabId: tab.id,
    // Strictly addressed by public tab_<12> ID — never private mux_id / terminal_id.
    streamTarget: tab.id,
    title: tab.title,
    liveState: term?.state ?? "loading",
    cwd: term?.cwd ?? tab.terminal?.spawn?.cwd ?? workspace.default_cwd ?? "",
    activeWork: Boolean(term?.active_work),
    posture,
    windowInfo: gridV2TabToWindowInfo(tab, reconciled, workspace, posture.focused),
  };
}

export interface GridV2WebviewViewAdapter {
  tabId: string;
  title: string;
  url: string;
  isEmptyUrl: boolean;
  liveState: ReconciledTabV2["state"] | "ready";
  reason?: string;
  visible: boolean;
  focused: boolean;
  /** Host-scoped guest retention identity for Electron native WebContentsView. */
  desktopGuestIdentity: string;
}

export function adaptGridV2WebviewView(
  tab: TabV2,
  reconciled: ReconciledTabV2 | undefined,
  hostId: string,
  selection: WorkspaceSelection,
): GridV2WebviewViewAdapter {
  const url = reconciled?.webview?.url ?? tab.webview?.url ?? "";
  const visible = selection.visible_tab_ids.includes(tab.id);
  const focused = visible && selection.focused_tab_id === tab.id;
  return {
    tabId: tab.id,
    title: tab.title,
    url,
    isEmptyUrl: url.trim() === "",
    liveState: reconciled?.state ?? "ready",
    reason: reconciled?.reason,
    visible,
    focused,
    desktopGuestIdentity: `grid-v2:${hostId}:${tab.id}`,
  };
}

export interface GridV2PlanViewAdapter {
  tabId: string;
  title: string;
  projectRef: string;
  viewport: PlanTabViewport;
  binding: PlanBinding | null;
  visible: boolean;
  focused: boolean;
}

export function adaptGridV2PlanView(
  tab: TabV2,
  workspace: WorkspaceDocV2,
  selection: WorkspaceSelection,
): GridV2PlanViewAdapter {
  const projectRef = tab.plan?.project_ref ?? "";
  const visible = selection.visible_tab_ids.includes(tab.id);
  const focused = visible && selection.focused_tab_id === tab.id;
  const binding = workspace.plan_bindings.find((b) => b.plan_key === projectRef) ?? null;
  return {
    tabId: tab.id,
    title: tab.title,
    projectRef,
    viewport: tab.plan?.viewport ?? { mode: "dag", zoom: 1 },
    binding,
    visible,
    focused,
  };
}

export interface GridV2SettingsViewAdapter {
  tabId: string;
  title: string;
  section: string;
  visible: boolean;
  focused: boolean;
}

export function adaptGridV2SettingsView(
  tab: TabV2,
  selection: WorkspaceSelection,
): GridV2SettingsViewAdapter {
  const visible = selection.visible_tab_ids.includes(tab.id);
  const focused = visible && selection.focused_tab_id === tab.id;
  return {
    tabId: tab.id,
    title: tab.title,
    section: tab.settings?.section ?? "hosts",
    visible,
    focused,
  };
}
