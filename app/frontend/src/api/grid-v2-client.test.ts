import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import apiVersionFixture from "@configs/fixtures/grid-v2/api-version.json";
import errorsFixture from "@configs/fixtures/grid-v2/errors.json";
import operationsFixture from "@configs/fixtures/grid-v2/operations.json";
import workspaceFixture from "@configs/fixtures/grid-v2/workspace.json";

import * as gridV2Client from "./grid-v2-client";
import {
  GridV2ClientError,
  awaitGridV2Terminal,
  captureGridV2Terminal,
  closeGridV2Page,
  closeGridV2Tab,
  createGridV2AnchorPaneTab,
  createGridV2FocusedTab,
  createGridV2Page,
  createGridV2SoloTab,
  createGridV2Tab,
  createGridV2TopLeftTab,
  fetchGridV2Health,
  fetchGridV2Tab,
  fetchGridV2Terminals,
  fetchGridV2Workspace,
  killGridV2Terminal,
  lookupGridV2Op,
  moveGridV2Tab,
  newGridV2OpId,
  reorderGridV2Pages,
  resolveGridV2Target,
  respawnGridV2Tab,
  selectGridV2Workspace,
  sendGridV2Terminal,
  setGridV2SplitWeights,
  splitGridV2Tab,
  updateGridV2Page,
  updateGridV2Tab,
  updateGridV2Workspace,
  uploadGridV2TabFile,
} from "./grid-v2-client";
import {
  resetActiveHostConnectionForTest,
  type HostConnection,
} from "@/lib/host-connection";
import { GridV2MockServer } from "@/test-utils/grid-v2-mock-server";
import {
  GRID_V2_API_VERSION_HEADER,
  isValidOpId,
  type GridV2ApiError,
  type SplitDir,
  type SplitSide,
  type TabKind,
} from "@/types/grid-v2";

function makeConn(hostId: string, origin: string, canonicalUrl?: string): HostConnection {
  return {
    hostId,
    durableHostId: hostId,
    name: hostId,
    origin,
    wsOrigin: origin.replace(/^http/, "ws"),
    canonicalUrl: canonicalUrl ?? null,
    mode: "bundled",
    negotiatedApiVersion: 2,
    health: null,
    status: "connected",
    error: null,
    errorCode: null,
  };
}

const HOST_A_CONN = makeConn(
  "host_y8m4k2qx7n3p",
  "https://hk-aws-01.bat-ordinal.ts.net",
  "https://hk-aws-01.bat-ordinal.ts.net",
);

const HOST_B_CONN = makeConn("host_9p3n7xq2k4m8", "http://127.0.0.1:6133");

describe("grid-v2-client (non-plan API v2 HTTP client)", () => {
  let mockServer: GridV2MockServer;

  beforeEach(() => {
    resetActiveHostConnectionForTest();
    mockServer = new GridV2MockServer();
    vi.stubGlobal("fetch", mockServer.createFetchMock());
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    resetActiveHostConnectionForTest();
  });

  it("intentionally omits plan-binding client methods (owned by the plan PR)", () => {
    const exportedNames = Object.keys(gridV2Client);
    for (const name of exportedNames) {
      expect(name.toLowerCase()).not.toContain("planbinding");
      expect(name.toLowerCase()).not.toContain("bindplan");
      expect(name.toLowerCase()).not.toContain("unbindplan");
      expect(name.toLowerCase()).not.toContain("planoperator");
    }
  });

  it("generates valid op_<ULID> keys", () => {
    const op1 = newGridV2OpId();
    const op2 = newGridV2OpId();
    expect(op1.startsWith("op_")).toBe(true);
    expect(isValidOpId(op1)).toBe(true);
    expect(isValidOpId(op2)).toBe(true);
    expect(op1).not.toBe(op2);
  });

  it("negotiates v2 health without requiring X-Grid-Api-Version and sends version 2 on all grid endpoints", async () => {
    const { health, compatibility } = await fetchGridV2Health(HOST_A_CONN);
    expect(health.host_id).toBe("host_y8m4k2qx7n3p");
    expect(compatibility).toEqual({ ok: true, negotiated: 2 });
    expect(mockServer.requestLog[0].apiVersionHeader).toBeNull();

    const ws = await fetchGridV2Workspace(HOST_A_CONN);
    expect(ws.workspace?.host_id).toBe("host_y8m4k2qx7n3p");
    expect(mockServer.requestLog[1].apiVersionHeader).toBe("2");
  });

  it("executes all non-plan workspace, page, tab, and terminal operations against shared fixtures", async () => {
    // 1. Update workspace
    const updWs = await updateGridV2Workspace(operationsFixture.update_workspace.request, HOST_A_CONN);
    expect(updWs.workspace.name).toBe("aws-01-prod");
    expect(updWs.workspace.rev).toBe(8);
    expect(updWs.idempotent_replay).toBe(false);

    // Idempotent replay with same op_id returns idempotent_replay: true
    const replay = await updateGridV2Workspace(
      operationsFixture.update_workspace.request,
      HOST_A_CONN,
    );
    expect(replay.idempotent_replay).toBe(true);

    // Lookup committed op
    const opRes = await lookupGridV2Op(operationsFixture.update_workspace.request.op_id, HOST_A_CONN);
    expect(opRes.status).toBe("committed");
    expect(opRes.rev).toBe(8);

    // 2. Select Tab & Page
    const selTab = await selectGridV2Workspace(
      { expected_rev: 8, tab_id: "tab_8cj5t3b7hm2e" },
      HOST_A_CONN,
    );
    expect(selTab.selection.focused_tab_id).toBe("tab_8cj5t3b7hm2e");
    expect(selTab.selection.visible_tab_ids).toEqual(["tab_7kf3m9x2qp4d", "tab_8cj5t3b7hm2e"]);

    const selPage = await selectGridV2Workspace(
      { expected_rev: selTab.workspace.rev, page_id: "pg_6rv2t8yn4h5c" },
      HOST_A_CONN,
    );
    expect(selPage.selection.selected_page_id).toBe("pg_6rv2t8yn4h5c");
    expect(selPage.selection.focused_tab_id).toBe("tab_9fx2r6m3vw7b");

    // 3. Create Page, Reorder Pages, Update Page, Set Split Weights
    const createdPage = await createGridV2Page(
      {
        ...operationsFixture.create_page_solo.request,
        expected_rev: selPage.workspace.rev,
        tab: {
          ...operationsFixture.create_page_solo.request.tab,
          kind: operationsFixture.create_page_solo.request.tab.kind as TabKind,
        },
      },
      HOST_A_CONN,
    );
    expect(createdPage.page.title).toBe("Build");
    expect(createdPage.tab.canonical_url).toBe(
      `https://hk-aws-01.bat-ordinal.ts.net/${createdPage.tab.id}`,
    );

    const reordered = await reorderGridV2Pages(
      {
        expected_rev: createdPage.workspace.rev,
        page_order: [...createdPage.workspace.page_order].reverse(),
      },
      HOST_A_CONN,
    );
    expect(reordered.workspace.page_order[0]).toBe(createdPage.page.id);

    const renamedPage = await updateGridV2Page(
      "pg_3mx8k4qp9w2d",
      { expected_rev: reordered.workspace.rev, title: "Release v2" },
      HOST_A_CONN,
    );
    expect(renamedPage.page.title).toBe("Release v2");

    const weighted = await setGridV2SplitWeights(
      "pg_3mx8k4qp9w2d",
      { expected_rev: renamedPage.workspace.rev, path: [], weights: [0.6, 0.4] },
      HOST_A_CONN,
    );
    expect(weighted.page.layout?.type).toBe("split");

    // 4. Tab creation modes: solo, top_left, focused, tab_pane
    const soloTab = await createGridV2SoloTab(
      weighted.workspace.rev,
      { kind: "webview", title: "Docs", webview: { url: "https://grid.example.org/docs" } },
      { pageTitle: "Docs", focus: true },
      HOST_A_CONN,
    );
    expect(soloTab.tab.kind).toBe("webview");

    const topLeftTab = await createGridV2TopLeftTab(
      soloTab.workspace.rev,
      "pg_3mx8k4qp9w2d",
      { kind: "terminal", title: "TopLeft", terminal: { spawn: { cwd: "/tmp" } } },
      { focus: false },
      HOST_A_CONN,
    );
    expect(topLeftTab.page.id).toBe("pg_3mx8k4qp9w2d");

    const focusedTab = await createGridV2FocusedTab(
      topLeftTab.workspace.rev,
      "pg_3mx8k4qp9w2d",
      { kind: "plan", title: "List", plan: { project_ref: "shllai:960a9fcf1722" } },
      { focus: true },
      HOST_A_CONN,
    );
    expect(focusedTab.selection.focused_tab_id).toBe(focusedTab.tab.id);

    const anchorTab = await createGridV2AnchorPaneTab(
      focusedTab.workspace.rev,
      "tab_8cj5t3b7hm2e",
      { kind: "settings", title: "Connections", settings: { section: "connections" } },
      { index: 1, focus: true },
      HOST_A_CONN,
    );
    expect(anchorTab.tab.settings?.section).toBe("connections");

    // 5. Fetch & Update Tab
    const fetchedTab = await fetchGridV2Tab(anchorTab.tab.id, HOST_A_CONN);
    expect(fetchedTab.id).toBe(anchorTab.tab.id);

    const updatedTab = await updateGridV2Tab(
      "tab_8cj5t3b7hm2e",
      {
        expected_rev: anchorTab.workspace.rev,
        title: "Grid Pages DAG",
        viewport: { mode: "dag", pan_x: 200, pan_y: -10, zoom: 1.25 },
      },
      HOST_A_CONN,
    );
    expect(updatedTab.tab.title).toBe("Grid Pages DAG");

    // 6. Split Tab & Move Tab
    const split = await splitGridV2Tab(
      "tab_7kf3m9x2qp4d",
      {
        expected_rev: updatedTab.workspace.rev,
        dir: operationsFixture.split_tab.request.dir as SplitDir,
        side: operationsFixture.split_tab.request.side as SplitSide,
        ratio: 0.5,
        focus: true,
        tab: { kind: "terminal", title: "Logs" },
      },
      HOST_A_CONN,
    );
    expect(split.selection.visible_tab_ids).toContain(split.tab.id);

    const moved = await moveGridV2Tab(
      split.tab.id,
      {
        expected_rev: split.workspace.rev,
        target_host_id: "host_y8m4k2qx7n3p",
        target: { mode: "new_page", page_title: "Logs Page" },
        focus: true,
      },
      HOST_A_CONN,
    );
    expect(moved.tab.id).toBe(split.tab.id);
    expect(moved.target_page_id).not.toBe("pg_3mx8k4qp9w2d");

    // 7. Resolve & Respawn & Close Tab / Page
    const resolved = await resolveGridV2Target("tab_7kf3m9x2qp4d", HOST_A_CONN);
    expect(resolved.canonical_url).toBe("https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d");

    const respawned = await respawnGridV2Tab(
      "tab_9fx2r6m3vw7b",
      { expected_rev: moved.workspace.rev, cols: 140, rows: 42 },
      HOST_A_CONN,
    );
    expect(respawned.tab.id).toBe("tab_9fx2r6m3vw7b");

    const closedTab = await closeGridV2Tab(
      "tab_7kf3m9x2qp4d",
      { expected_rev: respawned.workspace.rev, confirm_active_work: true },
      HOST_A_CONN,
    );
    expect(closedTab.closed_tab_id).toBe("tab_7kf3m9x2qp4d");
    expect(closedTab.binding_cleanup.cleared_operator_plan_keys).toEqual(["shllai:960a9fcf1722"]);

    const closedPage = await closeGridV2Page(
      moved.target_page_id,
      { expected_rev: closedTab.workspace.rev, confirm_active_work: true },
      HOST_A_CONN,
    );
    expect(closedPage.closed_page_id).toBe(moved.target_page_id);

    // 8. Terminals API (strictly Tab-ID addressed)
    const termList = await fetchGridV2Terminals(HOST_A_CONN);
    expect(termList.terminals.length).toBeGreaterThan(0);
    const cap = await captureGridV2Terminal({ tab_id: "tab_9fx2r6m3vw7b", lines: 20 }, HOST_A_CONN);
    expect(cap.tab_id).toBe("tab_9fx2r6m3vw7b");
    const sent = await sendGridV2Terminal(
      { tab_id: "tab_9fx2r6m3vw7b", text: "echo hi", enter: true },
      HOST_A_CONN,
    );
    expect(sent.ok).toBe(true);
    const awaited = await awaitGridV2Terminal(
      { tab_id: "tab_9fx2r6m3vw7b", pattern: "hi" },
      HOST_A_CONN,
    );
    expect(awaited.matched).toBe(true);
    const killed = await killGridV2Terminal({ tab_id: "tab_9fx2r6m3vw7b" }, HOST_A_CONN);
    expect(killed.ok).toBe(true);

    // Every non-health request carried X-Grid-Api-Version: 2
    for (const entry of mockServer.requestLog) {
      if (entry.path !== "/api/health") {
        expect(entry.apiVersionHeader).toBe("2");
      }
    }
  });

  it("rejects internal pane_<ULID> IDs and invalid public IDs client-side without hitting the network", async () => {
    const paneId = "pane_01JXYZ00000000000000000001";
    const initialCalls = mockServer.requestLog.length;

    await expect(fetchGridV2Tab(paneId, HOST_A_CONN)).rejects.toMatchObject({
      code: "invalid_request",
      status: 400,
    });
    await expect(
      selectGridV2Workspace({ expected_rev: 7, tab_id: paneId }, HOST_A_CONN),
    ).rejects.toMatchObject({ code: "invalid_request" });
    await expect(
      createGridV2Tab(
        {
          expected_rev: 7,
          placement: { mode: "tab_pane", anchor_tab_id: paneId },
          tab: { kind: "terminal" },
        },
        HOST_A_CONN,
      ),
    ).rejects.toMatchObject({ code: "invalid_request" });
    await expect(
      updateGridV2Page("stk_3mx8k4qp9w2d", { expected_rev: 7, title: "Bad" }, HOST_A_CONN),
    ).rejects.toMatchObject({ code: "invalid_request" });

    expect(mockServer.requestLog.length).toBe(initialCalls);
  });

  it("parses all 16 closed GridV2ApiError fixture envelopes into structured GridV2ClientError", async () => {
    for (const tc of errorsFixture.cases) {
      const body = tc.body as GridV2ApiError;
      mockServer.setHostFault("host_y8m4k2qx7n3p", {
        status: tc.http_status,
        body,
        once: true,
      });

      let caught: unknown;
      try {
        await fetchGridV2Workspace(HOST_A_CONN);
      } catch (err) {
        caught = err;
      }

      expect(caught).toBeInstanceOf(GridV2ClientError);
      const err = caught as GridV2ClientError;
      expect(err.status).toBe(tc.http_status);
      expect(err.code).toBe(body.code);
      expect(err.message).toBe(body.error);
      expect(err.currentRev).toBe(body.current_rev);
      expect(err.hostId).toBe(body.host_id);
      expect(err.targetHostId).toBe(body.target_host_id);
      expect(err.retired).toBe(body.retired);
      expect(err.path).toBe(body.path);
      expect(err.opId).toBe(body.op_id);
      expect(err.tabId).toBe(body.tab_id);
      expect(err.isRevConflict()).toBe(body.code === "rev_conflict");
      expect(err.isActiveWorkConfirmationRequired()).toBe(
        body.code === "active_work_confirmation_required",
      );
      expect(err.isCrossHostMoveForbidden()).toBe(body.code === "cross_host_move_forbidden");
      expect(err.isStoreCorrupt()).toBe(body.code === "store_corrupt");
      expect(err.isRetiredTab()).toBe(body.code === "not_found" && body.retired === true);
    }
  });

  it("enforces host isolation and no-origin ID-only addresses across concurrent hosts", async () => {
    const [wsA, wsB] = await Promise.all([
      fetchGridV2Workspace(HOST_A_CONN),
      fetchGridV2Workspace(HOST_B_CONN),
    ]);

    expect(wsA.workspace?.host_id).toBe("host_y8m4k2qx7n3p");
    expect(wsA.workspace?.tabs["tab_7kf3m9x2qp4d"].canonical_url).toBe(
      "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
    );

    expect(wsB.workspace?.host_id).toBe("host_9p3n7xq2k4m8");
    expect(wsB.workspace?.tabs["tab_7kf3m9x2qp4d"].canonical_url).toBeUndefined();

    // Cross-host move fails with 422 cross_host_move_forbidden
    await expect(
      moveGridV2Tab(
        "tab_7kf3m9x2qp4d",
        {
          expected_rev: wsA.workspace!.rev,
          target_host_id: "host_9p3n7xq2k4m8",
          target: { mode: "page_top_left", target_page_id: "pg_2bc4df6gh8jk" },
        },
        HOST_A_CONN,
      ),
    ).rejects.toMatchObject({
      status: 422,
      code: "cross_host_move_forbidden",
      hostId: "host_y8m4k2qx7n3p",
      targetHostId: "host_9p3n7xq2k4m8",
    });

    // Verify mock server version guard mirrors api-version.json request cases
    for (const tc of apiVersionFixture.request_cases) {
      const headers = new Headers();
      if (tc.headers.length === 1) {
        headers.set(GRID_V2_API_VERSION_HEADER, tc.headers[0]);
      } else if (tc.headers.length > 1) {
        headers.set(GRID_V2_API_VERSION_HEADER, tc.headers.join(", "));
      }
      const res = mockServer.handleRequest("host_y8m4k2qx7n3p", tc.method, tc.path, headers, {});
      if (tc.expected_status > 0) {
        expect(res.status, tc.name).toBe(tc.expected_status);
        expect((res.body as GridV2ApiError).code, tc.name).toBe(tc.expected_code);
      } else if (tc.method === "GET") {
        expect(res.status, tc.name).toBe(200);
      }
    }

    // Verify zero forbidden private keys in mock responses
    const serialized = JSON.stringify({ wsA, wsB });
    for (const forbidden of workspaceFixture.forbidden_private_keys) {
      expect(serialized).not.toContain(`"${forbidden}"`);
    }
  });

  it("uploads files via POST /api/grid/tabs/{tabId}/upload with X-Grid-Api-Version: 2 and rejects pane_ IDs", async () => {
    const file = new File(["hello world"], "report.txt", { type: "text/plain" });
    const res = await uploadGridV2TabFile("tab_7kf3m9x2qp4d", file, HOST_A_CONN);
    expect(res.ok).toBe(true);
    expect(res.path).toMatch(/report\.txt$/);

    expect(mockServer.uploadedFiles).toHaveLength(1);
    expect(mockServer.uploadedFiles[0]).toMatchObject({
      hostId: "host_y8m4k2qx7n3p",
      tab_id: "tab_7kf3m9x2qp4d",
      filename: "report.txt",
    });

    const uploadReq = mockServer.requestLog.find((r) => r.path.endsWith("/upload"));
    expect(uploadReq?.method).toBe("POST");
    expect(uploadReq?.apiVersionHeader).toBe("2");

    // Client-side validation rejects internal pane_ IDs before network
    await expect(
      uploadGridV2TabFile("pane_01ARZ3NDEKTSV4RRFFQ69G5FAV", file, HOST_A_CONN),
    ).rejects.toMatchObject({
      status: 400,
      code: "invalid_request",
    });

    // Server rejects non-terminal tabs with 400
    await expect(
      uploadGridV2TabFile("tab_8cj5t3b7hm2e", file, HOST_A_CONN),
    ).rejects.toMatchObject({
      status: 400,
      code: "invalid_request",
    });
  });
});
