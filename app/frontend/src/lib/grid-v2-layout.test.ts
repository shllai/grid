import { describe, expect, it } from "vitest";
import workspaceFixture from "@configs/fixtures/grid-v2/workspace.json";
import {
  PAGE_MIN_TILE_H,
  PAGE_MIN_TILE_W,
  applyOptimisticSelectTabV2,
  applyOptimisticSplitWeightsV2,
  clampPageSplitWeightsDrag,
  computePageGeometry,
  computeTerminalStreamPosture,
  equalizePageWeights,
  focusedTabIdForPage,
  getAdjacentTabInPane,
  getAdjacentVisibleTabId,
  paneTabCountForTab,
  resolvePageDropTarget,
  tabKindMeta,
} from "./grid-v2-layout";
import type { ReconciledWorkspaceV2 } from "@/types/grid-v2";

const ws = workspaceFixture.with_origin as ReconciledWorkspaceV2;
const releasePage = ws.workspace!.pages["pg_3mx8k4qp9w2d"];
const scratchPage = ws.workspace!.pages["pg_6rv2t8yn4h5c"];

describe("grid-v2-layout", () => {
  it("computes pane geometry and sashes without exposing pane_<ULID> IDs", () => {
    const geom = computePageGeometry(releasePage.layout, { x: 0, y: 0, w: 1006, h: 600 });
    expect(geom.panes).toHaveLength(2);
    expect(geom.sashes).toHaveLength(1);

    // Pane boxes expose only activeTabId, tabIds, path, and rect — zero pane_ IDs.
    expect(JSON.stringify(geom)).not.toContain("pane_");
    expect(geom.panes[0].activeTabId).toBe("tab_7kf3m9x2qp4d");
    expect(geom.panes[1].activeTabId).toBe("tab_8cj5t3b7hm2e");
    expect(geom.panes[0].rect.w).toBeCloseTo(550, 1);
    expect(geom.panes[1].rect.w).toBeCloseTo(450, 1);
    expect(geom.sashes[0].path).toEqual([]);
    expect(geom.sashes[0].dir).toBe("h");
  });

  it("clamps sash drags against minimum tile dimensions", () => {
    const clampedLeft = clampPageSplitWeightsDrag([0.5, 0.5], 0, -500, 1000, "h");
    expect(clampedLeft[0] * 1000).toBeGreaterThanOrEqual(PAGE_MIN_TILE_W - 0.1);
    expect(clampedLeft[0] + clampedLeft[1]).toBeCloseTo(1, 5);

    const clampedTop = clampPageSplitWeightsDrag([0.5, 0.5], 0, -500, 400, "v");
    expect(clampedTop[0] * 400).toBeGreaterThanOrEqual(PAGE_MIN_TILE_H - 0.1);

    expect(equalizePageWeights(2)).toEqual([0.5, 0.5]);
  });

  it("resolves drop targets strictly by targetTabId (never pane_ ID)", () => {
    const stageRect = { x: 0, y: 0, w: 1006, h: 600 };
    const geom = computePageGeometry(releasePage.layout, stageRect);

    // Center of right pane -> stack into tab_8cj5t3b7hm2e's pane
    const centerDrop = resolvePageDropTarget(
      stageRect,
      geom.panes,
      { x: 780, y: 300 },
      "tab_7kf3m9x2qp4d",
    );
    expect(centerDrop).toMatchObject({
      mode: "tab_pane",
      targetTabId: "tab_8cj5t3b7hm2e",
      valid: true,
    });

    // Bottom edge of right pane -> vertical split after tab_8cj5t3b7hm2e
    const splitDrop = resolvePageDropTarget(
      stageRect,
      geom.panes,
      { x: 780, y: 580 },
      "tab_7kf3m9x2qp4d",
    );
    expect(splitDrop).toMatchObject({
      mode: "split_tab",
      targetTabId: "tab_8cj5t3b7hm2e",
      dir: "v",
      splitSide: "after",
      valid: true,
    });

    // Solo page cannot split with itself
    const soloGeom = computePageGeometry(scratchPage.layout, stageRect);
    const soloSelfSplit = resolvePageDropTarget(
      stageRect,
      soloGeom.panes,
      { x: 990, y: 300 },
      "tab_9fx2r6m3vw7b",
    );
    expect(soloSelfSplit?.valid).toBe(false);
    expect(JSON.stringify({ centerDrop, splitDrop, soloSelfSplit })).not.toContain("pane_");
  });

  it("traverses adjacent visible Tabs and stacked sibling Tabs using Tab IDs", () => {
    expect(getAdjacentVisibleTabId(releasePage.layout, "tab_7kf3m9x2qp4d", 1)).toBe(
      "tab_8cj5t3b7hm2e",
    );
    expect(getAdjacentVisibleTabId(releasePage.layout, "tab_8cj5t3b7hm2e", 1)).toBe(
      "tab_7kf3m9x2qp4d",
    );
    expect(getAdjacentTabInPane(releasePage.layout, "tab_7kf3m9x2qp4d", 1)).toBe(
      "tab_4vn8p2w6ry9z",
    );
    expect(focusedTabIdForPage(releasePage)).toBe("tab_7kf3m9x2qp4d");
    expect(paneTabCountForTab(releasePage, "tab_7kf3m9x2qp4d")).toBe(2);
    expect(paneTabCountForTab(scratchPage, "tab_9fx2r6m3vw7b")).toBe(1);
  });

  it("applies optimistic split weights and tab activation cleanly", () => {
    const weighted = applyOptimisticSplitWeightsV2(releasePage.layout, [], [0.7, 0.3]);
    expect(weighted?.type === "split" && weighted.weights).toEqual([0.7, 0.3]);

    const selected = applyOptimisticSelectTabV2(releasePage.layout, "tab_4vn8p2w6ry9z");
    expect(
      selected?.type === "split" &&
        selected.children[0].type === "pane" &&
        selected.children[0].active_tab_id,
    ).toBe("tab_4vn8p2w6ry9z");
  });

  it("computes live split stream posture: all visible writable splits at high priority, only focused Tab takes keyboard/cursor", () => {
    const visible = ["tab_7kf3m9x2qp4d", "tab_8cj5t3b7hm2e"];
    const focusedId = "tab_7kf3m9x2qp4d";

    const focusedPosture = computeTerminalStreamPosture({
      tabId: "tab_7kf3m9x2qp4d",
      visibleTabIds: visible,
      focusedTabId: focusedId,
    });
    expect(focusedPosture).toEqual({
      visible: true,
      focused: true,
      priority: "high",
      acceptsKeyboardInput: true,
      activeCursor: true,
    });

    const visibleUnfocusedSplit = computeTerminalStreamPosture({
      tabId: "tab_8cj5t3b7hm2e",
      visibleTabIds: visible,
      focusedTabId: focusedId,
    });
    expect(visibleUnfocusedSplit).toEqual({
      visible: true,
      focused: false,
      priority: "high",
      acceptsKeyboardInput: false,
      activeCursor: false,
    });

    const readOnlyVisible = computeTerminalStreamPosture({
      tabId: "tab_8cj5t3b7hm2e",
      visibleTabIds: visible,
      focusedTabId: focusedId,
      readOnly: true,
    });
    expect(readOnlyVisible.priority).toBe("normal");
    expect(readOnlyVisible.acceptsKeyboardInput).toBe(false);

    const hiddenTab = computeTerminalStreamPosture({
      tabId: "tab_4vn8p2w6ry9z",
      visibleTabIds: visible,
      focusedTabId: focusedId,
    });
    expect(hiddenTab).toEqual({
      visible: false,
      focused: false,
      priority: "paused",
      acceptsKeyboardInput: false,
      activeCursor: false,
    });

    expect(tabKindMeta("terminal").label).toBe("Terminal");
    expect(tabKindMeta("webview").label).toBe("Web");
    expect(tabKindMeta("plan").label).toBe("Plan");
    expect(tabKindMeta("settings").label).toBe("Settings");
  });
});
