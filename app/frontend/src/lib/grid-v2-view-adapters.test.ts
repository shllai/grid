import { describe, expect, it } from "vitest";
import workspaceFixture from "@configs/fixtures/grid-v2/workspace.json";
import {
  NO_CANONICAL_ORIGIN_REASON,
  adaptGridV2PlanView,
  adaptGridV2SettingsView,
  adaptGridV2TerminalView,
  adaptGridV2WebviewView,
  computeCollapsedPageRollup,
  findPlanBindingForProjectRef,
  gridV2PageToSidebarModel,
  gridV2TabAddressView,
  gridV2TabToWindowInfo,
  parseGridV2ContextUsage,
  parsePlanViewportFilters,
  resolvePlanSlugFromProjectRef,
  serializePlanViewportFilters,
} from "./grid-v2-view-adapters";
import type { ReconciledWorkspaceV2 } from "@/types/grid-v2";

const withOrigin = workspaceFixture.with_origin as ReconciledWorkspaceV2;
const withoutOrigin = workspaceFixture.without_origin as ReconciledWorkspaceV2;

describe("grid-v2-view-adapters", () => {
  it("exposes server-formatted canonical URL when present and falls back to bare Tab ID without origin", () => {
    const withUrl = gridV2TabAddressView(withOrigin.workspace!.tabs["tab_7kf3m9x2qp4d"]);
    expect(withUrl).toEqual({
      tabId: "tab_7kf3m9x2qp4d",
      canonicalUrl: "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
      displayAddress: "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
      canCopyLink: true,
    });

    const withoutUrl = gridV2TabAddressView(withoutOrigin.workspace!.tabs["tab_7kf3m9x2qp4d"]);
    expect(withoutUrl).toEqual({
      tabId: "tab_7kf3m9x2qp4d",
      displayAddress: "tab_7kf3m9x2qp4d",
      canCopyLink: false,
      linkUnavailableReason: NO_CANONICAL_ORIGIN_REASON,
    });

    // Rejects mismatched or non-canonical URLs rather than trusting bad input
    const badUrl = gridV2TabAddressView({
      id: "tab_7kf3m9x2qp4d",
      canonical_url: "http://aws-01/tab_7kf3m9x2qp4d",
    });
    expect(badUrl.canCopyLink).toBe(false);
    expect(badUrl.displayAddress).toBe("tab_7kf3m9x2qp4d");
  });

  it("projects multi-tab and solo Pages into sidebar models without exposing pane_ IDs", () => {
    const doc = withOrigin.workspace!;
    const release = gridV2PageToSidebarModel(
      doc.pages["pg_3mx8k4qp9w2d"],
      doc,
      withOrigin.tabs,
      withOrigin.selection,
    );
    expect(release.isSolo).toBe(false);
    expect(release.isSelected).toBe(true);
    expect(release.hasActiveWork).toBe(true);
    expect(release.tabs.map((t) => t.tabId)).toEqual([
      "tab_7kf3m9x2qp4d",
      "tab_4vn8p2w6ry9z",
      "tab_8cj5t3b7hm2e",
      "tab_5dq9g4k8ns3a",
    ]);
    expect(release.tabs[0].isFocused).toBe(true);
    expect(release.tabs[0].isVisible).toBe(true);
    expect(release.tabs[0].isOperator).toBe(true);
    expect(release.tabs[0].paneTabCount).toBe(2);
    expect(release.tabs[1].isVisible).toBe(false);
    expect(release.tabs[2].isVisible).toBe(true);
    expect(release.tabs[2].isFocused).toBe(false);

    const scratch = gridV2PageToSidebarModel(
      doc.pages["pg_6rv2t8yn4h5c"],
      doc,
      withOrigin.tabs,
      withOrigin.selection,
    );
    expect(scratch.isSolo).toBe(true);
    expect(scratch.isSelected).toBe(false);
    expect(scratch.hasActiveWork).toBe(false);

    expect(JSON.stringify({ release, scratch })).not.toContain("pane_");
  });

  it("adapts all four closed Tab kinds (terminal, webview, plan, settings) cleanly", () => {
    const doc = withOrigin.workspace!;
    const selection = withOrigin.selection;

    const term = adaptGridV2TerminalView(
      doc.tabs["tab_7kf3m9x2qp4d"],
      withOrigin.tabs?.["tab_7kf3m9x2qp4d"],
      doc,
      selection,
    );
    expect(term.streamTarget).toBe("tab_7kf3m9x2qp4d");
    expect(term.liveState).toBe("live");
    expect(term.activeWork).toBe(true);
    expect(term.posture).toEqual({
      visible: true,
      focused: true,
      priority: "high",
      acceptsKeyboardInput: true,
      activeCursor: true,
    });

    const web = adaptGridV2WebviewView(
      doc.tabs["tab_4vn8p2w6ry9z"],
      withOrigin.tabs?.["tab_4vn8p2w6ry9z"],
      doc.host_id,
      selection,
    );
    expect(web.visible).toBe(false);
    expect(web.url).toBe("https://hk-aws-01.bat-ordinal.ts.net/present/grid/mock.html");
    expect(web.desktopGuestIdentity).toBe("grid-v2:host_y8m4k2qx7n3p:tab_4vn8p2w6ry9z");

    const plan = adaptGridV2PlanView(doc.tabs["tab_8cj5t3b7hm2e"], doc, selection);
    expect(plan.visible).toBe(true);
    expect(plan.focused).toBe(false);
    expect(plan.projectRef).toBe("shllai:960a9fcf1722");
    expect(plan.viewport.mode).toBe("dag");
    expect(plan.binding?.operator_tab_id).toBe("tab_7kf3m9x2qp4d");

    const settings = adaptGridV2SettingsView(doc.tabs["tab_5dq9g4k8ns3a"], selection);
    expect(settings.section).toBe("hosts");
    expect(settings.visible).toBe(false);

    const winInfo = gridV2TabToWindowInfo(
      doc.tabs["tab_7kf3m9x2qp4d"],
      withOrigin.tabs?.["tab_7kf3m9x2qp4d"],
      doc,
      true,
    );
    expect(winInfo.windowId).toBe("tab_7kf3m9x2qp4d");
    expect(winInfo.panes?.[0]?.paneId).toBe("tab_7kf3m9x2qp4d");
  });

  it("projects PR metadata and gitBranch from labels and planIssueLookup, and computes collapsed rollup precedence", () => {
    const doc = JSON.parse(JSON.stringify(withOrigin.workspace!)) as NonNullable<
      ReconciledWorkspaceV2["workspace"]
    >;
    const tabs = JSON.parse(JSON.stringify(withOrigin.tabs!)) as NonNullable<
      ReconciledWorkspaceV2["tabs"]
    >;

    tabs["tab_7kf3m9x2qp4d"].terminal!.agent = {
      state: "active",
      agent_session: "codex:ses_1",
    };
    tabs["tab_7kf3m9x2qp4d"].terminal!.labels = {
      git_branch: "main",
    };

    doc.tabs["tab_9fx2r6m3vw7b"].page_id = "pg_3mx8k4qp9w2d";
    doc.tabs["tab_9fx2r6m3vw7b"].plan_issue = "SHL-190";
    if (doc.pages["pg_3mx8k4qp9w2d"].layout?.type === "split") {
      const leftPane = doc.pages["pg_3mx8k4qp9w2d"].layout.children[0];
      if (leftPane.type === "pane") {
        leftPane.tab_ids.push("tab_9fx2r6m3vw7b");
      }
    }
    tabs["tab_9fx2r6m3vw7b"].terminal!.agent = {
      state: "waiting",
      agent_session: "pi:ses_2",
    };
    tabs["tab_9fx2r6m3vw7b"].terminal!.labels = {
      git_branch: "feat/shl-190",
      pr_number: "23",
      pr_url: "https://github.com/shllai/grid/pull/23",
      pr_state: "open",
      pr_checks: "pass",
      unread: "true",
    };

    const model = gridV2PageToSidebarModel(
      doc.pages["pg_3mx8k4qp9w2d"],
      doc,
      tabs,
      withOrigin.selection,
      {
        "SHL-190": { prReview: "approved" },
      },
    );

    const opItem = model.tabs.find((t) => t.tabId === "tab_7kf3m9x2qp4d")!;
    const piItem = model.tabs.find((t) => t.tabId === "tab_9fx2r6m3vw7b")!;
    expect(opItem.execution).toBe("working");
    expect(opItem.gitBranch).toBe("main");
    expect(opItem.hasPr).toBe(false);

    expect(piItem.execution).toBe("waiting");
    expect(piItem.gitBranch).toBe("feat/shl-190");
    expect(piItem.hasPr).toBe(true);
    expect(piItem.windowInfo.prNumber).toBe(23);
    expect(piItem.windowInfo.prReview).toBe("approved");
    expect(piItem.initialUnreadHint).toBe(true);

    const rollup = computeCollapsedPageRollup(model.tabs, (id) => id === "tab_9fx2r6m3vw7b");
    expect(rollup.statusTab?.tabId).toBe("tab_9fx2r6m3vw7b");
    expect(rollup.statusTab?.execution).toBe("waiting");
    expect(rollup.prTab?.tabId).toBe("tab_9fx2r6m3vw7b");
    expect(rollup.tabCount).toBe(5);
    expect(rollup.unread).toBe(true);

    tabs["tab_9fx2r6m3vw7b"].terminal!.agent = {
      state: "failed",
      agent_session: "pi:ses_2",
    };
    const modelFailed = gridV2PageToSidebarModel(
      doc.pages["pg_3mx8k4qp9w2d"],
      doc,
      tabs,
      withOrigin.selection,
    );
    const rollupFailed = computeCollapsedPageRollup(modelFailed.tabs, () => false);
    expect(rollupFailed.statusTab?.execution).toBe("failed");
    expect(rollupFailed.unread).toBe(false);

    tabs["tab_7kf3m9x2qp4d"].terminal!.agent = { state: "idle", agent_session: "codex:ses_1" };
    tabs["tab_9fx2r6m3vw7b"].terminal!.agent = { state: "idle", agent_session: "pi:ses_2" };
    const modelIdle = gridV2PageToSidebarModel(
      doc.pages["pg_3mx8k4qp9w2d"],
      doc,
      tabs,
      withOrigin.selection,
    );
    const rollupIdle = computeCollapsedPageRollup(modelIdle.tabs, () => false);
    expect(rollupIdle.statusTab).toBeNull();
  });

  it("parses JSON and 15-field pipe-delimited agent.context_usage into PaneContextUsage on WindowInfo", () => {
    const doc = withOrigin.workspace!;
    const baseTab = doc.tabs["tab_7kf3m9x2qp4d"];
    const baseRec = withOrigin.tabs!["tab_7kf3m9x2qp4d"];

    const pipeUsage =
      "86136|200000|68.4|1797052066|48213|claude:sess-1|claude-opus-4-6|512|high|4|120000|8500|1.42|185000|transcript";
    const parsedPipe = parseGridV2ContextUsage(pipeUsage);
    expect(parsedPipe).toMatchObject({
      usedTokens: 86136,
      capacityTokens: 200000,
      percent: 43,
      tps: 68.4,
      outputTokens: 512,
      model: "claude-opus-4-6",
      effort: "high",
      agentSession: "claude:sess-1",
      turns: 4,
      sessionInputTokens: 120000,
      sessionOutputTokens: 8500,
      estimatedCostUSD: 1.42,
      sessionDurationMs: 185000,
      costSource: "transcript",
    });

    const pipeWin = gridV2TabToWindowInfo(
      baseTab,
      {
        ...baseRec,
        terminal: {
          ...baseRec.terminal!,
          agent: {
            state: "active",
            agent_session: "claude:sess-1",
            context_usage: pipeUsage,
          },
        },
      },
      doc,
      true,
    );
    expect(pipeWin.contextUsage).toEqual(parsedPipe);
    expect(pipeWin.panes?.[0]?.contextUsage).toEqual(parsedPipe);
    expect(pipeWin.agentProvider).toBe("claude");

    const jsonUsage = JSON.stringify({
      used_tokens: 68000,
      capacity_tokens: 200000,
      tps: 52.3,
      model: "google-vertex/gemini-4-argon",
      effort: "medium",
      agent_session: "pi:sess-2",
      turns: 3,
      estimated_cost_usd: 0.75,
      cost_source: "estimated",
    });
    const jsonWin = gridV2TabToWindowInfo(
      baseTab,
      {
        ...baseRec,
        terminal: {
          ...baseRec.terminal!,
          agent: {
            state: "waiting",
            context_usage: jsonUsage,
          },
        },
      },
      doc,
      true,
    );
    expect(jsonWin.contextUsage).toMatchObject({
      usedTokens: 68000,
      capacityTokens: 200000,
      percent: 34,
      tps: 52.3,
      model: "google-vertex/gemini-4-argon",
      effort: "medium",
      agentSession: "pi:sess-2",
      turns: 3,
      estimatedCostUSD: 0.75,
      costSource: "estimated",
    });
    expect(jsonWin.agentProvider).toBe("pi");
    expect(parseGridV2ContextUsage("invalid|only|3")).toBeUndefined();
    expect(parseGridV2ContextUsage("{bad json")).toBeUndefined();
  });

  it("normalizes Settings sections (including legacy connections/remote) and resolves qualified and bare Plan project_ref values", () => {
    const doc = withOrigin.workspace!;
    const selection = withOrigin.selection;

    expect(
      adaptGridV2SettingsView(
        {
          ...doc.tabs["tab_5dq9g4k8ns3a"],
          settings: { section: "connections" },
        },
        selection,
      ),
    ).toMatchObject({
      section: "hosts",
      address: { tab: "hosts", section: "linear" },
    });

    expect(
      adaptGridV2SettingsView(
        {
          ...doc.tabs["tab_5dq9g4k8ns3a"],
          settings: { section: "remote/other-hosts" },
        },
        selection,
      ),
    ).toMatchObject({
      section: "hosts",
      address: { tab: "hosts", section: "list" },
    });

    expect(
      adaptGridV2SettingsView(
        {
          ...doc.tabs["tab_5dq9g4k8ns3a"],
          settings: undefined,
        },
        selection,
      ),
    ).toMatchObject({
      section: "general",
      address: { tab: "general" },
    });

    expect(resolvePlanSlugFromProjectRef("shllai:960a9fcf1722")).toBe("960a9fcf1722");
    expect(resolvePlanSlugFromProjectRef("960a9fcf1722")).toBe("960a9fcf1722");
    expect(
      findPlanBindingForProjectRef(doc.plan_bindings, "960a9fcf1722")?.plan_key,
    ).toBe("shllai:960a9fcf1722");

    const barePlan = adaptGridV2PlanView(
      {
        ...doc.tabs["tab_8cj5t3b7hm2e"],
        plan: {
          project_ref: "960a9fcf1722",
          viewport: {
            mode: "list",
            filters: { bucket: "HITL_ACTIONABLE", show_canceled: "true" },
          },
        },
      },
      doc,
      selection,
    );
    expect(barePlan.slugId).toBe("960a9fcf1722");
    expect(barePlan.binding?.operator_tab_id).toBe("tab_7kf3m9x2qp4d");
    expect(barePlan.filters).toEqual({ bucket: "HITL_ACTIONABLE", showCanceled: true });

    expect(
      parsePlanViewportFilters({ bucket: "UNKNOWN_BUCKET", show_canceled: "0" }),
    ).toEqual({ bucket: "ALL", showCanceled: false });

    expect(
      serializePlanViewportFilters(
        { bucket: "DONE", showCanceled: true, query: "dag" },
        { state: "active" },
      ),
    ).toEqual({
      state: "active",
      bucket: "DONE",
      show_canceled: "true",
      query: "dag",
    });

    expect(
      parsePlanViewportFilters({ collapsed_milestones: "ms-2, ms-1, ms-2" }),
    ).toEqual({
      bucket: "ALL",
      showCanceled: false,
      collapsedMilestones: ["ms-1", "ms-2"],
    });

    expect(
      serializePlanViewportFilters(
        { bucket: "ALL", showCanceled: false, collapsedMilestones: ["ms-b", "ms-a"] },
        { collapsed_milestones: "old" },
      ),
    ).toEqual({
      collapsed_milestones: "ms-a,ms-b",
    });

    expect(
      serializePlanViewportFilters(
        { bucket: "ALL", showCanceled: false, collapsedMilestones: [] },
        { collapsed_milestones: "ms-a" },
      ),
    ).toEqual({});
  });
});
