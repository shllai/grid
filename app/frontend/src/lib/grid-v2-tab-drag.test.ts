import { afterEach, describe, expect, it } from "vitest";
import workspaceFixture from "@configs/fixtures/grid-v2/workspace.json";
import type { ReconciledWorkspaceV2 } from "@/types/grid-v2";
import {
  GRID_TAB_DRAG_MIME,
  GRID_V2_TAB_DRAG_MIME,
  clearActiveGridTabDrag,
  formatNewPageDropHint,
  getActiveGridTabDrag,
  hasGridTabDragPayload,
  hasGridV2TabDragType,
  isValidGridV2TabDragPayload,
  parseGridTabDragPayload,
  parseGridV2TabDragPayload,
  readGridTabDragPayload,
  readGridTabDragPreview,
  readGridV2TabDragData,
  resolveCurrentPageForTab,
  resolveGridTabDrop,
  resolveGridV2TabDragMove,
  serializeGridV2TabDragPayload,
  validateGridTabDragPayload,
  writeGridTabDragPayload,
  writeGridV2TabDragData,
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
    const dt = createFakeDataTransfer();
    dt.setData(GRID_TAB_DRAG_MIME, JSON.stringify({ host_id: HOST_A, tab_id: TAB_OP }));
    expect(hasGridTabDragPayload(dt)).toBe(true);
    expect(readGridTabDragPayload(dt)).toEqual({ host_id: HOST_A, tab_id: TAB_OP });

    writeGridTabDragPayload(createFakeDataTransfer(), { host_id: HOST_A, tab_id: TAB_OP });
    const badDt = createFakeDataTransfer();
    badDt.setData(
      GRID_TAB_DRAG_MIME,
      JSON.stringify({ host_id: HOST_A, tab_id: "pane_01JXYZ00000000000000000001" }),
    );
    expect(readGridTabDragPayload(badDt)).toBeNull();
  });

  it("resolves live source Page, enforces cross-host boundary, and computes sidebar move targets", () => {
    const ws = withOrigin.workspace!;
    expect(resolveCurrentPageForTab(ws, TAB_OP)).toBe(PAGE_RELEASE);
    expect(resolveCurrentPageForTab(ws, TAB_SCRATCH)).toBe(PAGE_SCRATCH);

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

    const samePage = resolveGridTabDrop({
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      target: { kind: "page", targetHostId: HOST_A, targetPageId: PAGE_RELEASE },
      targetHostAvailable: true,
      targetWorkspace: ws,
      hostNamesById: { [HOST_A]: "aws-01" },
    });
    expect(samePage.kind).toBe("noop_same_page");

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

  it("serializes, parses, and validates stage move payloads via GridV2 aliases", () => {
    const payload = { host_id: HOST_A, tab_id: TAB_OP };
    expect(isValidGridV2TabDragPayload(payload)).toBe(true);
    expect(GRID_V2_TAB_DRAG_MIME).toBe("application/x-grid-tab+json");

    const raw = serializeGridV2TabDragPayload(payload);
    expect(raw).toBe('{"host_id":"host_y8m4k2qx7n3p","tab_id":"tab_7kf3m9x2qp4d"}');
    expect(parseGridV2TabDragPayload(raw!)).toEqual(payload);

    const dt = createFakeDataTransfer();
    expect(writeGridV2TabDragData(dt, payload)).toBe(true);
    expect(hasGridV2TabDragType(dt)).toBe(true);
    expect(readGridV2TabDragData(dt)).toEqual(payload);

    const doc = withOrigin.workspace!;
    expect(resolveGridV2TabDragMove(doc, payload)).toEqual({
      ok: true,
      hostId: HOST_A,
      tabId: TAB_OP,
      sourcePageId: PAGE_RELEASE,
      tab: doc.tabs[TAB_OP],
    });
    expect(resolveGridV2TabDragMove(doc, { host_id: HOST_B, tab_id: TAB_OP })).toEqual({
      ok: false,
      reason: "cross_host",
      message: "Tabs stay on aws-01",
      hostId: HOST_A,
      payloadHostId: HOST_B,
      tabId: TAB_OP,
    });
    expect(
      resolveGridV2TabDragMove(doc, { host_id: HOST_A, tab_id: "tab_000000000000" }),
    ).toMatchObject({ ok: false, reason: "tab_not_found" });
  });

  it("reads dragover previews across synthetic payloads, active descriptors, opaque drags, and invalid data", () => {
    expect(formatNewPageDropHint("aws-01")).toBe("Move to a new Page on aws-01");

    const emptyDt = createFakeDataTransfer();
    expect(readGridTabDragPreview(emptyDt)).toEqual({ status: "opaque" });

    const synthDt = createFakeDataTransfer();
    synthDt.setData(GRID_TAB_DRAG_MIME, JSON.stringify({ host_id: HOST_A, tab_id: TAB_OP }));
    expect(readGridTabDragPreview(synthDt)).toEqual({
      status: "payload",
      payload: { host_id: HOST_A, tab_id: TAB_OP },
    });

    const badDt = createFakeDataTransfer();
    badDt.setData(
      GRID_TAB_DRAG_MIME,
      JSON.stringify({ host_id: HOST_A, tab_id: "pane_01JXYZ00000000000000000001" }),
    );
    expect(readGridTabDragPreview(badDt)).toEqual({ status: "invalid" });

    writeGridTabDragPayload(createFakeDataTransfer(), { host_id: HOST_A, tab_id: TAB_OP });
    expect(readGridTabDragPreview(createFakeDataTransfer())).toEqual({
      status: "payload",
      payload: { host_id: HOST_A, tab_id: TAB_OP },
    });
  });

  it("refuses stale, offline, mismatched, and cross-host new_page targets", () => {
    const ws = withOrigin.workspace!;

    const crossNewPage = resolveGridTabDrop({
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      target: { kind: "new_page", targetHostId: HOST_B },
      targetHostAvailable: true,
      sourceWorkspace: ws,
      targetWorkspace: ws,
      hostNamesById: { [HOST_A]: "aws-01", [HOST_B]: "MacBook" },
    });
    expect(crossNewPage).toEqual({
      kind: "refuse_cross_host",
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      sourceHostName: "aws-01",
      message: "Tabs stay on aws-01",
    });

    const offlineSameHost = resolveGridTabDrop({
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      target: { kind: "new_page", targetHostId: HOST_A },
      targetHostAvailable: false,
      sourceWorkspace: ws,
      targetWorkspace: ws,
      hostNamesById: { [HOST_A]: "aws-01" },
    });
    expect(offlineSameHost).toEqual({
      kind: "refuse_unavailable",
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      message: "aws-01 is unavailable",
    });

    const mismatchedWs = resolveGridTabDrop({
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      target: { kind: "new_page", targetHostId: HOST_A },
      targetHostAvailable: true,
      sourceWorkspace: ws,
      targetWorkspace: { ...ws, host_id: HOST_B },
      hostNamesById: { [HOST_A]: "aws-01" },
    });
    expect(mismatchedWs).toEqual({
      kind: "refuse_unavailable",
      payload: { host_id: HOST_A, tab_id: TAB_OP },
      message: "aws-01 is unavailable",
    });

    const staleTab = resolveGridTabDrop({
      payload: { host_id: HOST_A, tab_id: "tab_000000000000" },
      target: { kind: "new_page", targetHostId: HOST_A },
      targetHostAvailable: true,
      sourceWorkspace: ws,
      targetWorkspace: ws,
      hostNamesById: { [HOST_A]: "aws-01" },
    });
    expect(staleTab).toEqual({
      kind: "invalid",
      message: "Tab tab_000000000000 no longer exists on aws-01",
    });
  });
});
