import { describe, expect, it } from "vitest";
import workspaceFixture from "@configs/fixtures/grid-v2/workspace.json";
import {
  NO_CANONICAL_ORIGIN_REASON,
  adaptGridV2PlanView,
  adaptGridV2SettingsView,
  adaptGridV2TerminalView,
  adaptGridV2WebviewView,
  gridV2PageToSidebarModel,
  gridV2TabAddressView,
  gridV2TabToWindowInfo,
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
});
