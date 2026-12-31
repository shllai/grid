import { afterEach, describe, expect, it } from "vitest";
import workspaceFixture from "@configs/fixtures/grid-v2/workspace.json";
import type { ReconciledWorkspaceV2 } from "@/types/grid-v2";
import {
  GRID_TAB_DRAG_MIME,
  clearActiveGridTabDrag,
  getActiveGridTabDrag,
  hasGridTabDragPayload,
  parseGridTabDragPayload,
  readGridTabDragPayload,
  resolveCurrentPageForTab,
  resolveGridTabDrop,
  validateGridTabDragPayload,
  writeGridTabDragPayload,
} from "./grid-v2-tab-drag";

const withOrigin = workspaceFixture.with_origin as ReconciledWorkspaceV2;
const HOST_A = "host_y8m4k2qx7n3p";
const HOST_B = "host_9p3n7xq2k4m8";
const TAB_OP = "tab_7kf3m9x2qp4d";
const TAB_SCRATCH = "tab_9fx2r6m3vw7b";
const PAGE_RELEASE = "pg_3mx8k4qp9w2d";
const PAGE_SCRATCH = "pg_6rv2t8yn4h5c";

function createFakeDataTransfer(): DataTransfer {
  const store = new Map<string, string>();
  const dt = {
    dropEffect: "none" as DataTransfer["dropEffect"],
    effectAllowed: "none" as DataTransfer["effectAllowed"],
    get types() {
      return Array.from(store.keys());
    },
    setData(type: string, data: string) {
      store.set(type, data);
    },
    getData(type: string) {
      return store.get(type) ?? "";
    },
  };
  return dt as unknown as DataTransfer;
}

describe("grid-v2-tab-drag", () => {
  afterEach(() => {
    clearActiveGridTabDrag();
  });

  it("writes and reads valid application/x-grid-tab+json payloads and rejects pane_ IDs", () => {
    const dt = createFakeDataTransfer();
    expect(
      writeGridTabDragPayload(dt, { host_id: HOST_A, tab_id: TAB_OP }, { hostName: "aws-01" }),
    ).toBe(true);

    expect(dt.effectAllowed).toBe("move");
    expect(hasGridTabDragPayload(dt)).toBe(true);
    expect(dt.getData("text/plain")).toBe(TAB_OP);
    expect(JSON.parse(dt.getData(GRID_TAB_DRAG_MIME))).toEqual({
      host_id: HOST_A,
      tab_id: TAB_OP,
    });
    expect(getActiveGridTabDrag()).toEqual({
      host_id: HOST_A,
      tab_id: TAB_OP,
      host_name: "aws-01",
    });

    expect(readGridTabDragPayload(dt)).toEqual({
      host_id: HOST_A,
      tab_id: TAB_OP,
    });

    // Rejects internal pane_<ULID> and invalid IDs
    expect(
      writeGridTabDragPayload(dt, {
        host_id: HOST_A,
        tab_id: "pane_01JXYZ00000000000000000001",
      }),
    ).toBe(false);
    expect(
      validateGridTabDragPayload({
        host_id: HOST_A,
        tab_id: "pane_01JXYZ00000000000000000001",
      }),
    ).toBeNull();
    expect(parseGridTabDragPayload("{not-json")).toBeNull();
    expect(parseGridTabDragPayload(JSON.stringify({ host_id: "bad", tab_id: TAB_OP }))).toBeNull();
  });

  it("reads external synthetic header payloads without prior dragstart and rejects invalid non-empty data", () => {
    // External synthetic drop (like SHL-199 header grip/pill) with no activeDragDescriptor
    const dt = createFakeDataTransfer();
    dt.setData(GRID_TAB_DRAG_MIME, JSON.stringify({ host_id: HOST_A, tab_id: TAB_OP }));
    expect(hasGridTabDragPayload(dt)).toBe(true);
    expect(readGridTabDragPayload(dt)).toEqual({ host_id: HOST_A, tab_id: TAB_OP });

    // If activeDragDescriptor exists, a malformed non-empty MIME payload still fails closed
    writeGridTabDragPayload(createFakeDataTransfer(), { host_id: HOST_A, tab_id: TAB_OP });
    const badDt = createFakeDataTransfer();
    badDt.setData(
      GRID_TAB_DRAG_MIME,
      JSON.stringify({ host_id: HOST_A, tab_id: "pane_01JXYZ00000000000000000001" }),
    );
    expect(readGridTabDragPayload(badDt)).toBeNull();
  });

  it("resolves live source Page, enforces cross-host boundary, and computes move targets", () => {
    const ws = withOrigin.workspace!;
    expect(resolveCurrentPageForTab(ws, TAB_OP)).toBe(PAGE_RELEASE);
    expect(resolveCurrentPageForTab(ws, TAB_SCRATCH)).toBe(PAGE_SCRATCH);

    // Cross-host attempt -> refuse_cross_host with "Tabs stay on <host>"
    const cross = resolveGridTabDrop({
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      target: { kind: "page", targetHostId: HOST_B, targetPageId: "pg_2bc4df6gh8jk" },
      targetHostAvailable: true,
      sourceWorkspace: ws,
      targetWorkspace: ws,
      hostNamesById: { [HOST_A]: "aws-01", [HOST_B]: "MacBook" },
    });
    expect(cross).toEqual({
      kind: "refuse_cross_host",
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      sourceHostName: "aws-01",
      message: "Tabs stay on aws-01",
    });

    // Same host, same Page -> noop
    const samePage = resolveGridTabDrop({
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      target: { kind: "page", targetHostId: HOST_A, targetPageId: PAGE_RELEASE },
      targetHostAvailable: true,
      targetWorkspace: ws,
      hostNamesById: { [HOST_A]: "aws-01" },
    });
    expect(samePage.kind).toBe("noop_same_page");

    // Same host, different Page -> page_top_left
    const toScratch = resolveGridTabDrop({
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      target: { kind: "page", targetHostId: HOST_A, targetPageId: PAGE_SCRATCH },
      targetHostAvailable: true,
      targetWorkspace: ws,
    });
    expect(toScratch).toEqual({
      kind: "move",
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      sourcePageId: PAGE_RELEASE,
      target: { mode: "page_top_left", target_page_id: PAGE_SCRATCH },
      focus: true,
    });

    // Same host, child Tab row -> tab_pane
    const toChildTab = resolveGridTabDrop({
      payload: { host_id: HOST_A, tab_id: TAB_SCRATCH },
      target: {
        kind: "tab",
        targetHostId: HOST_A,
        targetPageId: PAGE_RELEASE,
        targetTabId: TAB_OP,
      },
      targetHostAvailable: true,
      targetWorkspace: ws,
    });
    expect(toChildTab).toEqual({
      kind: "move",
      payload: { host_id: HOST_A, tab_id: TAB_SCRATCH },
      sourcePageId: PAGE_SCRATCH,
      target: { mode: "tab_pane", target_tab_id: TAB_OP },
      focus: true,
    });

    // Same host, + (new Page) -> new_page preserving title
    const toNewPage = resolveGridTabDrop({
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      target: { kind: "new_page", targetHostId: HOST_A },
      targetHostAvailable: true,
      targetWorkspace: ws,
    });
    expect(toNewPage).toEqual({
      kind: "move",
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      sourcePageId: PAGE_RELEASE,
      target: { mode: "new_page", page_title: "Operator" },
      focus: true,
    });
  });
});
