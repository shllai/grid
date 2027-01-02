import { act, cleanup, render, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  GridV2WorkspaceProvider,
  formatHostStatusLabel,
  isLoopbackHostConnection,
  useGridV2Workspace,
  type GridV2WorkspaceContextValue,
} from "./grid-v2-workspace-context";
import { StandaloneSessionContextProvider } from "@/contexts/session-context";
import { narrowTailscaleSignal, type TailscaleSignal } from "@/lib/tailscale-signal";
import {
  resetActiveHostConnectionForTest,
  type HostConnection,
} from "@/lib/host-connection";
import { GridV2MockServer } from "@/test-utils/grid-v2-mock-server";
import { topLeftPane } from "@/types/grid-v2";

function makeConn(
  hostId: string,
  origin: string,
  canonicalUrl?: string,
  status: HostConnection["status"] = "connected",
  name?: string,
): HostConnection {
  return {
    hostId,
    durableHostId: hostId,
    name: name ?? hostId,
    origin,
    wsOrigin: origin ? origin.replace(/^http/, "ws") : "",
    canonicalUrl: canonicalUrl ?? null,
    mode: "bundled",
    negotiatedApiVersion: status === "connected" ? 2 : null,
    health: null,
    status,
    error: status === "offline" ? "Host offline" : null,
    errorCode: status === "offline" ? "host_offline" : null,
  };
}

const HOST_A = makeConn(
  "host_y8m4k2qx7n3p",
  "https://hk-aws-01.bat-ordinal.ts.net",
  "https://hk-aws-01.bat-ordinal.ts.net",
  "connected",
  "aws-01",
);
const HOST_B = makeConn("host_9p3n7xq2k4m8", "http://127.0.0.1:6133", undefined, "connected", "MacBook");
const HOST_OFFLINE = makeConn("host_3ab5cd7ef9gh", "https://gpu-02.example.org", undefined, "offline", "gpu-02");

function renderProvider(initialConn: HostConnection) {
  let latest!: GridV2WorkspaceContextValue;
  function Probe() {
    latest = useGridV2Workspace();
    return null;
  }
  const utils = render(
    <GridV2WorkspaceProvider connection={initialConn}>
      <Probe />
    </GridV2WorkspaceProvider>,
  );
  return {
    get ctx() {
      return latest;
    },
    switchHost(nextConn: HostConnection) {
      utils.rerender(
        <GridV2WorkspaceProvider connection={nextConn}>
          <Probe />
        </GridV2WorkspaceProvider>,
      );
    },
    unmount: utils.unmount,
  };
}

describe("GridV2WorkspaceProvider", () => {
  let mockServer: GridV2MockServer;

  beforeEach(() => {
    resetActiveHostConnectionForTest();
    mockServer = new GridV2MockServer();
    vi.stubGlobal("fetch", mockServer.createFetchMock());
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    delete window.gridShell;
    resetActiveHostConnectionForTest();
  });

  it("isolates Page/Tab selection across hosts, preserves state on switch, and refuses cross-host moves", async () => {
    const bridgeSetState = vi.fn().mockResolvedValue({ ok: true });
    const bridgeSetTabAddress = vi.fn().mockResolvedValue({ ok: true });
    window.gridShell = {
      version: "4.1.0",
      platform: "linux",
      gridV2: { setState: bridgeSetState, setTabAddress: bridgeSetTabAddress },
    };

    const h = renderProvider(HOST_A);
    await waitFor(() => expect(h.ctx.workspace?.host_id).toBe("host_y8m4k2qx7n3p"));

    // Select a different Page on Host A
    await act(async () => {
      expect(await h.ctx.selectPage("pg_6rv2t8yn4h5c")).toBe(true);
    });
    expect(h.ctx.selection.selected_page_id).toBe("pg_6rv2t8yn4h5c");
    expect(h.ctx.selection.focused_tab_id).toBe("tab_9fx2r6m3vw7b");

    // Server-formatted address on Host A (has registered HTTPS FQDN origin)
    const addrA = h.ctx.getTabAddress("tab_9fx2r6m3vw7b");
    expect(addrA?.canCopyLink).toBe(true);
    expect(addrA?.displayAddress).toBe(
      "https://hk-aws-01.bat-ordinal.ts.net/tab_9fx2r6m3vw7b",
    );

    // Switch to Host B (no registered origin -> ID-only fallback)
    h.switchHost(HOST_B);
    await waitFor(() => expect(h.ctx.workspace?.host_id).toBe("host_9p3n7xq2k4m8"));
    expect(h.ctx.selection.selected_page_id).toBe("pg_2bc4df6gh8jk");
    expect(h.ctx.selection.focused_tab_id).toBe("tab_7kf3m9x2qp4d");

    const addrB = h.ctx.getTabAddress("tab_7kf3m9x2qp4d");
    expect(addrB?.canCopyLink).toBe(false);
    expect(addrB?.displayAddress).toBe("tab_7kf3m9x2qp4d");

    // Cross-host move from Host B -> Host A is refused without mutating either host
    const moveRes = await act(async () =>
      h.ctx.moveTab(
        "tab_7kf3m9x2qp4d",
        { mode: "page_top_left", target_page_id: "pg_3mx8k4qp9w2d" },
        { targetHostId: "host_y8m4k2qx7n3p" },
      ),
    );
    expect(moveRes.ok).toBe(false);
    if (!moveRes.ok) {
      expect(moveRes.error.kind).toBe("host_boundary");
      expect(moveRes.error.code).toBe("cross_host_move_forbidden");
    }

    // Switch back to Host A -> Host A's selected Page (`pg_6rv2t8yn4h5c`) was preserved!
    h.switchHost(HOST_A);
    await waitFor(() => expect(h.ctx.workspace?.host_id).toBe("host_y8m4k2qx7n3p"));
    expect(h.ctx.selection.selected_page_id).toBe("pg_6rv2t8yn4h5c");
    expect(h.ctx.selection.focused_tab_id).toBe("tab_9fx2r6m3vw7b");

    // Desktop bridge sync never received any pane_ IDs
    for (const call of bridgeSetState.mock.calls) {
      expect(JSON.stringify(call)).not.toContain("pane_");
    }
  });

  it("supports solo and top-left creation (top-left ignores focused Pane), live split focus, and same-host moves", async () => {
    const h = renderProvider(HOST_A);
    await waitFor(() => expect(h.ctx.workspace?.host_id).toBe("host_y8m4k2qx7n3p"));

    // Focus the right pane (`tab_8cj5t3b7hm2e`) while both split tabs remain visible
    await act(async () => {
      expect(await h.ctx.selectTab("tab_8cj5t3b7hm2e")).toBe(true);
    });
    expect(h.ctx.selection.focused_tab_id).toBe("tab_8cj5t3b7hm2e");
    expect(h.ctx.selection.visible_tab_ids).toEqual(["tab_7kf3m9x2qp4d", "tab_8cj5t3b7hm2e"]);

    // Top-left creation MUST land in the top-left pane even though the right pane is focused!
    const tlTab = await act(async () =>
      h.ctx.createTopLeftTab(
        "pg_3mx8k4qp9w2d",
        { kind: "terminal", title: "Agent Worker" },
        { focus: false },
      ),
    );
    expect(tlTab).not.toBeNull();
    const releasePage = h.ctx.workspace!.pages["pg_3mx8k4qp9w2d"];
    expect(topLeftPane(releasePage.layout)?.tab_ids).toContain(tlTab!.id);
    // Focus remained on the right pane because focus: false
    expect(h.ctx.selection.focused_tab_id).toBe("tab_8cj5t3b7hm2e");

    // Live split from `tab_7kf3m9x2qp4d` adds a 3rd visible split Pane simultaneously
    const splitTab = await act(async () =>
      h.ctx.splitTab("tab_7kf3m9x2qp4d", "v", { kind: "terminal", title: "Logs" }, { focus: true }),
    );
    expect(splitTab).not.toBeNull();
    expect(h.ctx.selection.visible_tab_ids).toContain("tab_7kf3m9x2qp4d");
    expect(h.ctx.selection.visible_tab_ids).toContain("tab_8cj5t3b7hm2e");
    expect(h.ctx.selection.visible_tab_ids).toContain(splitTab!.id);
    expect(h.ctx.selection.focused_tab_id).toBe(splitTab!.id);

    // Solo creation creates a brand-new solo Page and selects it
    const soloTab = await act(async () =>
      h.ctx.createSoloTab(
        { kind: "webview", title: "Docs", webview: { url: "https://grid.example.org/docs" } },
        { pageTitle: "Docs", focus: true },
      ),
    );
    expect(soloTab).not.toBeNull();
    expect(h.ctx.selection.selected_page_id).toBe(soloTab!.page_id);
    expect(h.ctx.selection.visible_tab_ids).toEqual([soloTab!.id]);

    // Move the solo Tab onto Scratch (`pg_6rv2t8yn4h5c`), removing the now-empty source Page
    const moveRes = await act(async () =>
      h.ctx.moveTab(soloTab!.id, {
        mode: "page_top_left",
        target_page_id: "pg_6rv2t8yn4h5c",
      }),
    );
    expect(moveRes.ok).toBe(true);
    if (moveRes.ok) {
      expect(moveRes.response.source_page_removed).toBe(true);
      expect(moveRes.response.target_page_id).toBe("pg_6rv2t8yn4h5c");
    }
    expect(h.ctx.workspace!.pages[soloTab!.page_id]).toBeUndefined();
  });

  it("enforces safe close with active-work confirmation, binding cleanup, and plan-tab preservation", async () => {
    const h = renderProvider(HOST_A);
    await waitFor(() => expect(h.ctx.workspace?.host_id).toBe("host_y8m4k2qx7n3p"));

    // 1. Closing a Plan Tab removes only the view without confirmation and keeps the plan binding intact
    const closePlan = await act(async () => h.ctx.closeTab("tab_8cj5t3b7hm2e"));
    expect(closePlan.status).toBe("closed");
    expect(h.ctx.workspace!.tabs["tab_8cj5t3b7hm2e"]).toBeUndefined();
    expect(
      h.ctx.workspace!.plan_bindings.find((b) => b.plan_key === "shllai:960a9fcf1722")
        ?.operator_tab_id,
    ).toBe("tab_7kf3m9x2qp4d");

    // 2. Closing an active-work terminal (`tab_7kf3m9x2qp4d`) requires confirmation
    const firstAttempt = await act(async () => h.ctx.closeTab("tab_7kf3m9x2qp4d"));
    expect(firstAttempt.status).toBe("confirmation_required");
    expect(h.ctx.pendingCloseConfirmation?.kind).toBe("tab");
    expect(h.ctx.workspace!.tabs["tab_7kf3m9x2qp4d"]).toBeDefined();

    // Cancel preserves the terminal
    act(() => h.ctx.cancelPendingClose());
    expect(h.ctx.pendingCloseConfirmation).toBeNull();
    expect(h.ctx.workspace!.tabs["tab_7kf3m9x2qp4d"]).toBeDefined();

    // Trigger confirmation again and confirm -> closes, clears operator binding, retires ID
    await act(async () => {
      await h.ctx.closeTab("tab_7kf3m9x2qp4d");
    });
    const confirmed = await act(async () => h.ctx.confirmPendingClose());
    expect(confirmed?.status).toBe("closed");
    if (confirmed?.status === "closed" && "bindingCleanup" in confirmed) {
      expect(confirmed.bindingCleanup.cleared_operator_plan_keys).toEqual([
        "shllai:960a9fcf1722",
      ]);
      expect(confirmed.bindingCleanup.deleted_issue_links).toBe(1);
    }
    expect(h.ctx.workspace!.tabs["tab_7kf3m9x2qp4d"]).toBeUndefined();
    expect(
      h.ctx.workspace!.plan_bindings.find((b) => b.plan_key === "shllai:960a9fcf1722")
        ?.operator_tab_id,
    ).toBeUndefined();

    // Attempting to select the retired Tab ID reports `retired_tab` without substituting another Tab
    const selectRetired = await act(async () => h.ctx.selectTab("tab_7kf3m9x2qp4d"));
    expect(selectRetired).toBe(false);
    expect(h.ctx.error?.kind).toBe("retired_tab");
    expect(h.ctx.error?.retired).toBe(true);
  });

  it("handles rev_conflict resync, store_corrupt, incompatible_api_version, and server-side active-work 409", async () => {
    const h = renderProvider(HOST_A);
    await waitFor(() => expect(h.ctx.workspace?.host_id).toBe("host_y8m4k2qx7n3p"));

    // 1. Simulate external rev bump -> rev_conflict refreshes without replaying mutation
    const bumpedRev = mockServer.bumpExternalRev("host_y8m4k2qx7n3p");
    const renameRes = await act(async () => h.ctx.renamePage("pg_3mx8k4qp9w2d", "Stale Rename"));
    expect(renameRes).toBe(false);
    expect(h.ctx.error?.kind).toBe("rev_conflict");
    expect(h.ctx.lastSyncNotice).toContain(`rev ${bumpedRev}`);
    // Workspace was synced to the new rev and the stale rename was NOT replayed
    expect(h.ctx.workspace!.rev).toBe(bumpedRev);
    expect(h.ctx.workspace!.pages["pg_3mx8k4qp9w2d"].title).toBe("Release");

    // 2. Server-side 409 active_work_confirmation_required (when local snapshot didn't know yet)
    mockServer.setTabActiveWork("host_y8m4k2qx7n3p", "tab_9fx2r6m3vw7b", true);
    const closeScratch = await act(async () => h.ctx.closePage("pg_6rv2t8yn4h5c"));
    expect(closeScratch.status).toBe("confirmation_required");
    expect(h.ctx.pendingCloseConfirmation?.kind).toBe("page");
    act(() => h.ctx.cancelPendingClose());

    // 3. Incompatible API version (426)
    mockServer.setHostFault("host_y8m4k2qx7n3p", {
      status: 426,
      body: {
        code: "incompatible_api_version",
        error: "incompatible client API version 1 (server supports 2..2)",
        client_api_version: 1,
      },
      once: true,
    });
    await act(async () => {
      await h.ctx.refreshWorkspace();
    });
    expect(h.ctx.error?.kind).toBe("incompatible_version");

    // 4. Store corrupt (500)
    mockServer.setHostFault("host_y8m4k2qx7n3p", {
      status: 500,
      body: {
        code: "store_corrupt",
        error: "corrupt store state",
        path: "/var/lib/grid/state.db",
      },
      once: true,
    });
    await act(async () => {
      await h.ctx.refreshWorkspace();
    });
    expect(h.ctx.error?.kind).toBe("store_corrupt");
    expect(h.ctx.error?.path).toBe("/var/lib/grid/state.db");
  });

  it("ignores stale slow in-flight host fetches so an older Host A response cannot overwrite newer Host A state", async () => {
    vi.stubGlobal(
      "fetch",
      mockServer.createFetchMock({
        delayByHostMs: { host_y8m4k2qx7n3p: 40, host_9p3n7xq2k4m8: 0 },
      }),
    );

    const h = renderProvider(HOST_A);
    // Immediately switch to Host B before Host A's slow fetch resolves
    h.switchHost(HOST_B);
    await waitFor(() => expect(h.ctx.workspace?.host_id).toBe("host_9p3n7xq2k4m8"));

    // Wait past Host A's 40ms delay -> Host B remains cleanly active with zero leakage
    await new Promise((r) => setTimeout(r, 80));
    expect(h.ctx.workspace?.host_id).toBe("host_9p3n7xq2k4m8");
    expect(h.ctx.selection.selected_page_id).toBe("pg_2bc4df6gh8jk");
  });

  it("prefetches multi-host slices, classifies Local vs latency vs Offline, and executes one-action cross-host navigation without redirecting unavailable hosts", async () => {
    let latest!: GridV2WorkspaceContextValue;
    function Probe() {
      latest = useGridV2Workspace();
      return null;
    }

    render(
      <GridV2WorkspaceProvider hosts={[HOST_A, HOST_B, HOST_OFFLINE]}>
        <Probe />
      </GridV2WorkspaceProvider>,
    );

    await waitFor(() => {
      const entryA = latest.hosts.find((e) => e.hostKey === HOST_A.hostId);
      const entryB = latest.hosts.find((e) => e.hostKey === HOST_B.hostId);
      return Boolean(entryA?.workspace && entryB?.workspace);
    });

    const entryA = latest.hosts.find((e) => e.hostKey === HOST_A.hostId)!;
    const entryB = latest.hosts.find((e) => e.hostKey === HOST_B.hostId)!;
    const entryC = latest.hosts.find((e) => e.hostKey === HOST_OFFLINE.hostId)!;

    expect(entryA.available).toBe(true);
    expect(entryA.isLocal).toBe(false);
    expect(entryA.latencyMs).toBeGreaterThanOrEqual(1);
    expect(formatHostStatusLabel(entryA)).toMatch(/^\d+ ms$/);

    expect(entryB.available).toBe(true);
    expect(entryB.isLocal).toBe(true);
    expect(entryB.latencyMs).toBeNull();
    expect(formatHostStatusLabel(entryB)).toBe("Local");
    expect(isLoopbackHostConnection(HOST_B)).toBe(true);
    expect(isLoopbackHostConnection(HOST_A)).toBe(false);

    expect(entryC.available).toBe(false);
    expect(entryC.status).toBe("offline");
    expect(formatHostStatusLabel(entryC)).toBe("Offline");

    // Select Scratch on aws-01
    await act(async () => {
      expect(await latest.selectPage("pg_6rv2t8yn4h5c")).toBe(true);
    });
    expect(latest.selection.selected_page_id).toBe("pg_6rv2t8yn4h5c");

    // Unavailable host operations fail closed and never mutate or redirect to aws-01
    const prevLogLen = mockServer.requestLog.length;
    await act(async () => {
      expect(
        await latest.createSoloPageOnHost(HOST_OFFLINE.hostId!, { kind: "terminal", title: "Nope" }),
      ).toBeNull();
      expect(await latest.selectHostPage(HOST_OFFLINE.hostId!, "pg_6rv2t8yn4h5c")).toBe(false);
    });
    expect(mockServer.requestLog.length).toBe(prevLogLen);
    expect(latest.hostId).toBe(HOST_A.hostId);

    // One-action cross-host navigation to MacBook's Tab
    await act(async () => {
      expect(await latest.selectHostTab(HOST_B.hostId!, "tab_7kf3m9x2qp4d")).toBe(true);
    });
    expect(latest.hostId).toBe(HOST_B.hostId);
    expect(latest.selection.focused_tab_id).toBe("tab_7kf3m9x2qp4d");

    // Switching back to aws-01 preserves Scratch Page selection
    act(() => {
      expect(latest.selectHost(HOST_A.hostId!)).toBe(true);
    });
    expect(latest.hostId).toBe(HOST_A.hostId);
    expect(latest.selection.selected_page_id).toBe("pg_6rv2t8yn4h5c");

    // Cross-host moveOnHost refuses client-side with zero move HTTP calls
    const moveCountBefore = mockServer.requestLog.filter((r) => r.path.endsWith("/move")).length;
    const crossRes = await act(async () =>
      latest.moveTabOnHost(HOST_A.hostId!, "tab_9fx2r6m3vw7b", HOST_B.hostId!, {
        mode: "new_page",
      }),
    );
    expect(crossRes.ok).toBe(false);
    if (!crossRes.ok) {
      expect(crossRes.error.code).toBe("cross_host_move_forbidden");
      expect(crossRes.error.message).toBe("Tabs stay on aws-01");
    }
    const moveCountAfter = mockServer.requestLog.filter((r) => r.path.endsWith("/move")).length;
    expect(moveCountAfter).toBe(moveCountBefore);
  });

  it("supports Host & Plan Operator assignment, atomic takeover, close cleanup, and 409 rev_conflict sync", async () => {
    const h = renderProvider(HOST_A);

    await waitFor(() => expect(h.ctx.loading).toBe(false));

    // Initial roles on tab_7kf3m9x2qp4d: Plan OP only
    expect(h.ctx.getTabOperatorRoles("tab_7kf3m9x2qp4d")).toEqual({
      isHostOperator: false,
      operatorPlanKeys: ["shllai:960a9fcf1722"],
      isOperator: true,
    });

    // Assign tab_7kf3m9x2qp4d as Host Operator -> now holds both roles
    await act(async () => {
      const res = await h.ctx.setHostOperator("tab_7kf3m9x2qp4d");
      expect(res?.workspace.host_operator_tab_id).toBe("tab_7kf3m9x2qp4d");
    });
    expect(h.ctx.getTabOperatorRoles("tab_7kf3m9x2qp4d").isHostOperator).toBe(true);

    // Atomic takeover of Plan Operator to tab_9fx2r6m3vw7b
    await act(async () => {
      const res = await h.ctx.setPlanOperator("shllai:960a9fcf1722", "tab_9fx2r6m3vw7b", {
        expectedOperatorTabId: "tab_7kf3m9x2qp4d",
        handoffNote: "Takeover via context",
        deliverHandoff: true,
      });
      expect(res?.previous_operator_tab_id).toBe("tab_7kf3m9x2qp4d");
      expect(res?.handoff_summary?.text).toContain("Takeover via context");
    });
    expect(h.ctx.getTabOperatorRoles("tab_9fx2r6m3vw7b").operatorPlanKeys).toEqual([
      "shllai:960a9fcf1722",
    ]);

    // Simulated 409 rev_conflict on stale expectedOperatorTabId refreshes state without overwriting
    await act(async () => {
      const failed = await h.ctx.setPlanOperator("shllai:960a9fcf1722", "tab_7kf3m9x2qp4d", {
        expectedOperatorTabId: "tab_7kf3m9x2qp4d",
      });
      expect(failed).toBeNull();
    });
    expect(h.ctx.error?.kind).toBe("rev_conflict");

    // Closing Host Operator tab clears host_operator_tab_id cleanly
    await act(async () => {
      const closed = await h.ctx.closeTab("tab_7kf3m9x2qp4d", { confirmActiveWork: true });
      expect(closed.status).toBe("closed");
      if (closed.status === "closed") {
        expect(closed.bindingCleanup.cleared_host_operator).toBe(true);
      }
    });
    expect(h.ctx.workspace?.host_operator_tab_id).toBeUndefined();
  });

  it("refreshes workspace canonical_origin and Tab Copy Link addresses live without restart on event: tailscale transitions", async () => {
    const server = new GridV2MockServer();
    vi.stubGlobal("fetch", server.createFetchMock({ defaultHostId: HOST_B.hostId ?? "host_9p3n7xq2k4m8" }));

    const holder: { ctx: GridV2WorkspaceContextValue | null } = { ctx: null };
    function Capture() {
      holder.ctx = useGridV2Workspace();
      return null;
    }

    const renderWithTailscale = (ts: TailscaleSignal | null) => (
      <StandaloneSessionContextProvider value={{}} tailscale={ts}>
        <GridV2WorkspaceProvider connection={HOST_B}>
          <Capture />
        </GridV2WorkspaceProvider>
      </StandaloneSessionContextProvider>
    );

    const view = render(
      renderWithTailscale(narrowTailscaleSignal({ state: "off", enabled: false, canonicalUrl: "" })),
    );

    // 1. Fresh host with no origin -> ID-only, Copy Link disabled.
    await waitFor(() => expect(holder.ctx?.workspace).not.toBeNull());
    const tabId = holder.ctx!.focusedTab!.id;
    expect(holder.ctx!.workspace?.canonical_origin).toBeUndefined();
    expect(holder.ctx!.getTabAddress(tabId)?.canCopyLink).toBe(false);
    expect(holder.ctx!.getTabAddress(tabId)?.canonicalUrl).toBeUndefined();

    // 2. Origin becomes available (delayed Tailscale readiness or explicit canonical_origin) -> refreshes automatically!
    server.setCanonicalOrigin(HOST_B.hostId!, "https://grid-live.example.org:8443");
    view.rerender(
      renderWithTailscale(
        narrowTailscaleSignal({
          state: "ready",
          enabled: true,
          url: "https://grid-live.example.org:8443",
          canonicalUrl: "https://grid-live.example.org:8443",
        }),
      ),
    );
    await waitFor(() =>
      expect(holder.ctx!.workspace?.canonical_origin).toBe("https://grid-live.example.org:8443"),
    );
    expect(holder.ctx!.getTabAddress(tabId)?.canCopyLink).toBe(true);
    expect(holder.ctx!.getTabAddress(tabId)?.canonicalUrl).toBe(
      `https://grid-live.example.org:8443/${tabId}`,
    );

    // 3. Origin renames -> refreshes automatically to new origin!
    server.setCanonicalOrigin(HOST_B.hostId!, "https://grid-renamed.example.org");
    view.rerender(
      renderWithTailscale(
        narrowTailscaleSignal({
          state: "ready",
          enabled: true,
          url: "https://grid-renamed.example.org",
          canonicalUrl: "https://grid-renamed.example.org",
        }),
      ),
    );
    await waitFor(() =>
      expect(holder.ctx!.workspace?.canonical_origin).toBe("https://grid-renamed.example.org"),
    );
    expect(holder.ctx!.getTabAddress(tabId)?.canonicalUrl).toBe(
      `https://grid-renamed.example.org/${tabId}`,
    );

    // 4. Origin clears -> refreshes automatically back to ID-only (Copy Link disabled)!
    server.setCanonicalOrigin(HOST_B.hostId!, null);
    view.rerender(
      renderWithTailscale(
        narrowTailscaleSignal({ state: "off", enabled: false, canonicalUrl: "" }),
      ),
    );
    await waitFor(() => expect(holder.ctx!.workspace?.canonical_origin).toBeUndefined());
    expect(holder.ctx!.getTabAddress(tabId)?.canCopyLink).toBe(false);
    expect(holder.ctx!.getTabAddress(tabId)?.canonicalUrl).toBeUndefined();
  });

  it("routes inactive bundled-host terminal Page creation through gridShell.hosts.createPage while keeping current-host direct", async () => {
    const originalGridShell = (window as unknown as { gridShell?: unknown }).gridShell;
    const createPageCalls: unknown[] = [];
    const switchCalls: string[] = [];

    const hostBInitial = mockServer.getHostState(HOST_B.hostId!)!.snapshot.workspace!;
    const createdPageId = "pg_9k2m7xp4q8wn";
    const createdTabId = "tab_9k2m7xp4q8wn";
    const createdPage = {
      id: createdPageId,
      title: "",
      focused_pane_id: "pane_01ARZ3NDEKTSV4RRFFQ69G5FAV",
      focused_tab_id: createdTabId,
      layout: {
        type: "pane" as const,
        id: "pane_01ARZ3NDEKTSV4RRFFQ69G5FAV",
        active_tab_id: createdTabId,
        tab_ids: [createdTabId],
      },
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    };
    const createdTab = {
      id: createdTabId,
      page_id: createdPageId,
      kind: "terminal" as const,
      title: "",
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    };
    const nextHostBWorkspace = {
      ...hostBInitial,
      rev: hostBInitial.rev + 1,
      selected_page_id: createdPageId,
      page_order: [...hostBInitial.page_order, createdPageId],
      pages: { ...hostBInitial.pages, [createdPageId]: createdPage },
      tabs: { ...hostBInitial.tabs, [createdTabId]: createdTab },
    };

    let nextCreatePageResult: unknown = {
      ok: true,
      page: createdPage,
      tab: createdTab,
      workspace: nextHostBWorkspace,
      selection: {
        selected_page_id: createdPageId,
        focused_pane_id: createdPage.focused_pane_id,
        focused_tab_id: createdTabId,
        visible_tab_ids: [createdTabId],
      },
      switched: true,
    };

    (window as unknown as { gridShell?: unknown }).gridShell = {
      version: "0.2.0",
      platform: "darwin",
      hosts: {
        prefetch: async (hostId: string) => ({
          ok: true,
          workspaceData: mockServer.getHostState(hostId)?.snapshot,
          latencyMs: 5,
        }),
        createPage: async (payload: unknown) => {
          createPageCalls.push(payload);
          return nextCreatePageResult;
        },
        switch: async (id: string) => {
          switchCalls.push(id);
          return { ok: true };
        },
      },
    };

    try {
      let latest!: GridV2WorkspaceContextValue;
      function Probe() {
        latest = useGridV2Workspace();
        return null;
      }

      render(
        <GridV2WorkspaceProvider hosts={[HOST_A, HOST_B]}>
          <Probe />
        </GridV2WorkspaceProvider>,
      );

      await waitFor(() => {
        const entryA = latest.hosts.find((e) => e.hostKey === HOST_A.hostId);
        const entryB = latest.hosts.find((e) => e.hostKey === HOST_B.hostId);
        return Boolean(entryA?.workspace && entryB?.workspace);
      });

      const hostAPageCountBefore = latest.workspace!.page_order.length;
      const pagesPostBefore = mockServer.requestLog.filter(
        (r) => r.method === "POST" && r.path === "/api/grid/pages",
      ).length;

      // 1. Inactive bundled host B routes via trusted desktop createPage (zero cross-host POST).
      let created: { page: unknown; tab: unknown } | null = null;
      await act(async () => {
        created = await latest.createSoloPageOnHost(HOST_B.hostId!, { kind: "terminal" });
      });
      expect(created).not.toBeNull();
      expect(createPageCalls).toEqual([
        { hostId: HOST_B.hostId, tab: { kind: "terminal" } },
      ]);
      expect(
        mockServer.requestLog.filter(
          (r) => r.method === "POST" && r.path === "/api/grid/pages",
        ).length,
      ).toBe(pagesPostBefore);
      // Host A was untouched and no redundant switchShellHostEntry occurred because main switched.
      expect(latest.workspace!.page_order.length).toBe(hostAPageCountBefore);
      expect(switchCalls).toEqual([]);
      expect(
        latest.hosts.find((e) => e.hostKey === HOST_B.hostId)?.workspace?.page_order,
      ).toContain(createdPageId);

      // 2. Failure on stale/unavailable target host B reports actionable error and never mutates Host A.
      nextCreatePageResult = {
        ok: false,
        status: 404,
        errorCode: "host_not_found",
        error: "Host is no longer registered (host_9p3n7xq2k4m8)",
      };
      let failed: unknown = "unset";
      await act(async () => {
        failed = await latest.createSoloPageOnHost(HOST_B.hostId!, { kind: "terminal" });
      });
      expect(failed).toBeNull();
      expect(latest.hosts.find((e) => e.hostKey === HOST_B.hostId)?.error?.message).toContain(
        "Host is no longer registered",
      );
      expect(latest.hostId).toBe(HOST_A.hostId);
      expect(latest.workspace!.page_order.length).toBe(hostAPageCountBefore);

      // 3. Current host A still uses direct createGridV2Page (never createShellHostPage).
      const bridgeCallsBeforeSelf = createPageCalls.length;
      await act(async () => {
        const selfCreated = await latest.createSoloPageOnHost(HOST_A.hostId!, {
          kind: "terminal",
        });
        expect(selfCreated).not.toBeNull();
      });
      expect(createPageCalls.length).toBe(bridgeCallsBeforeSelf);
      expect(latest.workspace!.page_order.length).toBe(hostAPageCountBefore + 1);
    } finally {
      if (originalGridShell === undefined) {
        delete (window as unknown as { gridShell?: unknown }).gridShell;
      } else {
        (window as unknown as { gridShell?: unknown }).gridShell = originalGridShell;
      }
    }
  });
});
