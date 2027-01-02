import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import {
  GridTerminalMux,
  disposeAllGridTerminalMuxesForTest,
  disposeGridTerminalMux,
  getGridTerminalMux,
} from "./grid-mux";
import {
  GRID_BIN_KIND_SCROLLBACK,
  GRID_BIN_KIND_SNAPSHOT,
  Opcode,
} from "./types";

const TESTDATA_DIR = resolve(
  __dirname,
  "../../../../backend/internal/gmux/testdata",
);

class MockWebSocket {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;
  static instances: MockWebSocket[] = [];

  readonly CONNECTING = 0;
  readonly OPEN = 1;
  readonly CLOSING = 2;
  readonly CLOSED = 3;

  readonly url: string;
  binaryType = "blob";
  readyState = MockWebSocket.CONNECTING;
  sent: Array<Record<string, unknown>> = [];
  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onclose: ((ev: CloseEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;

  constructor(url: string) {
    this.url = url;
    MockWebSocket.instances.push(this);
  }

  send(data: string): void {
    this.sent.push(JSON.parse(data) as Record<string, unknown>);
  }

  close(): void {
    this.readyState = MockWebSocket.CLOSED;
    this.onclose?.(new CloseEvent("close"));
  }

  simulateOpen(): void {
    this.readyState = MockWebSocket.OPEN;
    this.onopen?.(new Event("open"));
  }

  simulateJson(obj: unknown): void {
    this.onmessage?.({ data: JSON.stringify(obj) } as MessageEvent);
  }

  simulateBinary(buf: ArrayBuffer): void {
    this.onmessage?.({ data: buf } as MessageEvent);
  }
}

function loadRawSnapshotPayload(): Uint8Array {
  const bytes = new Uint8Array(
    readFileSync(resolve(TESTDATA_DIR, "normal_screen_basic.hmx")),
  );
  let off = 0;
  while (off < bytes.length) {
    const view = new DataView(bytes.buffer, bytes.byteOffset + off);
    const opcode = view.getUint16(6, true);
    const len = view.getUint32(16, true);
    if (opcode === Opcode.GridSnapshot) {
      return bytes.subarray(off + 20, off + 20 + len);
    }
    off += 20 + len;
  }
  throw new Error("snapshot not found");
}

function wrapWsSnapshot(streamId: number, payload: Uint8Array): ArrayBuffer {
  const buf = new Uint8Array(5 + payload.length);
  new DataView(buf.buffer).setUint32(0, streamId, false);
  buf[4] = GRID_BIN_KIND_SNAPSHOT;
  buf.set(payload, 5);
  return buf.buffer;
}

describe("GridTerminalMux", () => {
  const origWs = globalThis.WebSocket;

  beforeEach(() => {
    MockWebSocket.instances = [];
    globalThis.WebSocket = MockWebSocket as unknown as typeof WebSocket;
    vi.useFakeTimers();
  });

  afterEach(() => {
    disposeAllGridTerminalMuxesForTest();
    vi.useRealTimers();
    globalThis.WebSocket = origWs;
  });

  it("multiplexes independent streams by public target and switches one pane without disturbing another", () => {
    const mux = new GridTerminalMux();
    const onSubA = vi.fn();
    const onSnapA = vi.fn();
    const onSubB = vi.fn();
    const onSnapB = vi.fn();

    const handleA = mux.subscribe(
      { target: "sfc_A" },
      { onSubscribed: onSubA, onSnapshot: onSnapA },
    );
    const handleB = mux.subscribe(
      { target: "sfc_B" },
      { onSubscribed: onSubB, onSnapshot: onSnapB },
    );

    expect(MockWebSocket.instances).toHaveLength(1);
    const ws = MockWebSocket.instances[0];
    expect(ws.url).toContain("/ws/grid/terminals");
    ws.simulateOpen();

    expect(ws.sent.filter((m) => m.op === "subscribe")).toHaveLength(2);
    expect(ws.sent[0]).not.toHaveProperty("muxId");
    expect(ws.sent[0]).not.toHaveProperty("terminalId");

    ws.simulateJson({
      op: "subscribed",
      id: handleA.id,
      target: "sfc_A",
      priority: "high",
      effectiveMaxFps: 60,
      isOwner: true,
    });
    ws.simulateJson({
      op: "subscribed",
      id: handleB.id,
      target: "sfc_B",
      priority: "high",
      effectiveMaxFps: 60,
      isOwner: true,
    });

    // Switch Pane A to sfc_C while Pane B keeps streaming sfc_B
    handleA.unsubscribe();
    const handleA2 = mux.subscribe(
      { target: "sfc_C" },
      { onSubscribed: onSubA, onSnapshot: onSnapA },
    );
    expect(handleA2.id).not.toBe(handleA.id);

    const snap = loadRawSnapshotPayload();
    ws.simulateBinary(wrapWsSnapshot(handleB.id, snap));
    expect(onSnapB).toHaveBeenCalledTimes(1);
    expect(onSnapA).not.toHaveBeenCalled();

    ws.simulateBinary(wrapWsSnapshot(handleA2.id, snap));
    expect(onSnapA).toHaveBeenCalledTimes(1);

    // Focus routing
    handleB.focus();
    expect(ws.sent.at(-1)).toEqual({ op: "focus", id: handleB.id });

    mux.close();
  });

  it("reconnects with backoff and never auto-escalates takeOwnership on reconnect", () => {
    const mux = new GridTerminalMux();
    const handle = mux.subscribe({
      target: "sfc_1",
      takeOwnership: true,
    });

    const ws1 = MockWebSocket.instances[0];
    ws1.simulateOpen();
    expect(ws1.sent[0]).toMatchObject({
      op: "subscribe",
      target: "sfc_1",
      takeOwnership: true,
    });

    ws1.simulateJson({
      op: "subscribed",
      id: handle.id,
      target: "sfc_1",
      priority: "high",
      effectiveMaxFps: 60,
      isOwner: true,
    });

    // Simulate drop -> reconnect
    ws1.close();
    vi.advanceTimersByTime(1000);
    expect(MockWebSocket.instances).toHaveLength(2);
    const ws2 = MockWebSocket.instances[1];
    ws2.simulateOpen();

    expect(ws2.sent[0].op).toBe("subscribe");
    expect(ws2.sent[0].target).toBe("sfc_1");
    expect(ws2.sent[0].takeOwnership).toBeUndefined();
    expect(ws2.sent[0]).not.toHaveProperty("incarnation");

    mux.close();
  });

  it("enforces readOnly guard client-side and resolves scrollbackGet by reqId", async () => {
    const mux = new GridTerminalMux();
    const ro = mux.subscribe({
      target: "sfc_1",
      readOnly: true,
    });
    const ws = MockWebSocket.instances[0];
    ws.simulateOpen();
    ws.simulateJson({
      op: "subscribed",
      id: ro.id,
      target: "sfc_1",
      priority: "normal",
      effectiveMaxFps: 30,
      isOwner: false,
    });

    expect(ro.inputText("hello")).toBe(false);
    expect(ro.resize(80, 24)).toBe(false);
    expect(ws.sent.some((m) => m.op === "inputText" || m.op === "resize")).toBe(false);

    // ScrollbackGet still works for readOnly observers without incarnation
    const sbPromise = ro.scrollbackGet({ kind: "offsetFromBottom", offset: 0 }, 50);
    const reqMsg = ws.sent.find((m) => m.op === "scrollbackGet")!;
    expect(reqMsg).toBeTruthy();
    expect(reqMsg).not.toHaveProperty("incarnation");

    const sbBuf = new ArrayBuffer(9 + 16 + 4 + 4 + 8 + 8 + 8 + 8 + 2 + 2 + 2);
    const view = new DataView(sbBuf);
    view.setUint32(0, ro.id, false);
    new Uint8Array(sbBuf)[4] = GRID_BIN_KIND_SCROLLBACK;
    view.setUint32(5, reqMsg.reqId as number, false);
    let p = 9;
    view.setBigUint64(p, 0n, true); p += 8;
    view.setBigUint64(p, 1n, true); p += 8;
    view.setUint32(p, 0, true); p += 4;
    view.setUint32(p, 0, true); p += 4;
    view.setBigUint64(p, 1n, true); p += 8;
    view.setBigUint64(p, 1n, true); p += 8;
    view.setBigUint64(p, 0n, true); p += 8;
    view.setBigUint64(p, 0n, true); p += 8;
    view.setUint16(p, 0, true); p += 2;
    view.setUint16(p, 80, true); p += 2;
    view.setUint16(p, 0, true); p += 2;
    ws.simulateBinary(sbBuf);

    const page = await sbPromise;
    expect(page.cols).toBe(80);

    mux.close();
  });

  it("pauses streams on page hidden and restores requested priority on visible", () => {
    const mux = new GridTerminalMux();
    mux.subscribe({ target: "sfc_1", priority: "high" });
    const ws = MockWebSocket.instances[0];
    ws.simulateOpen();

    Object.defineProperty(document, "visibilityState", {
      value: "hidden",
      configurable: true,
    });
    document.dispatchEvent(new Event("visibilitychange"));
    expect(ws.sent.at(-1)).toMatchObject({ op: "setPriority", priority: "paused" });

    Object.defineProperty(document, "visibilityState", {
      value: "visible",
      configurable: true,
    });
    document.dispatchEvent(new Event("visibilitychange"));
    expect(ws.sent.some((m) => m.op === "setPriority" && m.priority === "high")).toBe(true);

    mux.close();
  });

  it("subscribes readOnly while hidden on reconnect and upgrades cleanly when visible again", () => {
    const mux = new GridTerminalMux();
    const handle = mux.subscribe({ target: "tab_1", priority: "high" });
    const ws1 = MockWebSocket.instances[0];
    ws1.simulateOpen();

    // Hide the view (e.g. Electron cached background host view) before daemon restart.
    Object.defineProperty(document, "visibilityState", {
      value: "hidden",
      configurable: true,
    });
    document.dispatchEvent(new Event("visibilitychange"));

    ws1.close();
    vi.advanceTimersByTime(1000);
    const ws2 = MockWebSocket.instances[1];
    ws2.simulateOpen();

    // Hidden view must reconnect readOnly so it cannot steal ownership from a foreground window.
    const reconnectSub = ws2.sent.find((m) => m.op === "subscribe");
    expect(reconnectSub).toMatchObject({
      op: "subscribe",
      id: handle.id,
      target: "tab_1",
      priority: "paused",
      readOnly: true,
    });

    // When the view becomes visible again, it unsubscribes and re-subscribes without readOnly.
    ws2.sent.length = 0;
    Object.defineProperty(document, "visibilityState", {
      value: "visible",
      configurable: true,
    });
    document.dispatchEvent(new Event("visibilitychange"));
    expect(ws2.sent.slice(0, 2)).toEqual([
      { op: "unsubscribe", id: handle.id },
      { op: "subscribe", id: handle.id, target: "tab_1", priority: "high" },
    ]);

    mux.close();
  });

  it("reconnects readOnly when stream was an observer before disconnect so it never steals ownership", () => {
    const mux = new GridTerminalMux();
    const handle = mux.subscribe({ target: "tab_obs", priority: "high" });
    const ws1 = MockWebSocket.instances[0];
    ws1.simulateOpen();
    ws1.simulateJson({
      op: "subscribed",
      id: handle.id,
      target: "tab_obs",
      priority: "high",
      effectiveMaxFps: 60,
      isOwner: false,
    });

    ws1.close();
    vi.advanceTimersByTime(1000);
    const ws2 = MockWebSocket.instances[1];
    ws2.simulateOpen();

    expect(ws2.sent[0]).toMatchObject({
      op: "subscribe",
      id: handle.id,
      target: "tab_obs",
      readOnly: true,
    });
    expect(ws2.sent[0].takeOwnership).toBeUndefined();

    mux.close();
  });

  it("blocks resize and input frames after ownershipChanged demotes owner until regained", () => {
    const mux = new GridTerminalMux();
    const handle = mux.subscribe({ target: "sfc_1" });
    const ws = MockWebSocket.instances[0];
    ws.simulateOpen();
    ws.simulateJson({
      op: "subscribed",
      id: handle.id,
      target: "sfc_1",
      priority: "high",
      effectiveMaxFps: 60,
      isOwner: true,
    });

    expect(handle.inputText("ok")).toBe(true);
    expect(handle.resize(80, 24)).toBe(true);

    // Demoted via ownershipChanged
    ws.simulateJson({
      op: "terminalEvent",
      id: handle.id,
      eventSeq: 1,
      event: { type: "ownershipChanged", ownerConnected: true, isOwner: false },
    });
    expect(handle.isOwner).toBe(false);
    expect(handle.inputText("blocked")).toBe(false);
    expect(handle.inputKey("Enter")).toBe(false);
    expect(handle.resize(90, 30)).toBe(false);

    // Regained via ownershipChanged
    ws.simulateJson({
      op: "terminalEvent",
      id: handle.id,
      eventSeq: 2,
      event: { type: "ownershipChanged", ownerConnected: true, isOwner: true },
    });
    expect(handle.isOwner).toBe(true);
    expect(handle.inputText("restored")).toBe(true);
    expect(handle.resize(90, 30)).toBe(true);

    mux.close();
  });

  it("isolates overlapping target streams, resize, resync, and disconnect across two host muxes", () => {
    const muxA = getGridTerminalMux("host-a", "ws://127.0.0.1:21001/ws/grid/terminals");
    const muxB = getGridTerminalMux("host-b", "ws://127.0.0.1:21002/ws/grid/terminals");
    expect(muxA).not.toBe(muxB);

    const connEventsA: boolean[] = [];
    const connEventsB: boolean[] = [];
    muxA.onConnectionChange((c) => connEventsA.push(c));
    muxB.onConnectionChange((c) => connEventsB.push(c));

    const snapA = vi.fn();
    const snapB = vi.fn();

    const hA = muxA.subscribe(
      { target: "sfc_shared", takeOwnership: true },
      { onSnapshot: snapA },
    );
    const hB = muxB.subscribe(
      { target: "sfc_shared", takeOwnership: true },
      { onSnapshot: snapB },
    );

    expect(MockWebSocket.instances).toHaveLength(2);
    const wsA = MockWebSocket.instances[0];
    const wsB = MockWebSocket.instances[1];
    expect(wsA.url).toBe("ws://127.0.0.1:21001/ws/grid/terminals");
    expect(wsB.url).toBe("ws://127.0.0.1:21002/ws/grid/terminals");

    wsA.simulateOpen();
    wsB.simulateOpen();
    expect(connEventsA).toEqual([true]);
    expect(connEventsB).toEqual([true]);

    wsA.simulateJson({
      op: "subscribed",
      id: hA.id,
      target: "sfc_shared",
      priority: "high",
      effectiveMaxFps: 60,
      isOwner: true,
    });
    wsB.simulateJson({
      op: "subscribed",
      id: hB.id,
      target: "sfc_shared",
      priority: "high",
      effectiveMaxFps: 60,
      isOwner: true,
    });

    // Drop Host A while typing and resizing on Host B.
    wsA.close();
    expect(connEventsA).toEqual([true, false]);
    expect(connEventsB).toEqual([true]);
    expect(muxB.socketState).toBe(MockWebSocket.OPEN);

    expect(hB.inputText("still typing into B")).toBe(true);
    expect(hB.resize(120, 40)).toBe(true);
    expect(wsB.sent.some((m) => m.op === "inputText" && m.text === "still typing into B")).toBe(true);
    expect(wsB.sent.some((m) => m.op === "resize" && m.cols === 120 && m.rows === 40)).toBe(true);

    // Host A reconnects and supports explicit resync without touching Host B.
    vi.advanceTimersByTime(1000);
    expect(MockWebSocket.instances).toHaveLength(3);
    const wsA2 = MockWebSocket.instances[2];
    wsA2.simulateOpen();
    hA.resync(42);
    expect(wsA2.sent.some((m) => m.op === "resync" && m.lastSeenSeq === 42)).toBe(true);

    const snap = loadRawSnapshotPayload();
    wsB.simulateBinary(wrapWsSnapshot(hB.id, snap));
    expect(snapB).toHaveBeenCalledTimes(1);
    expect(snapA).not.toHaveBeenCalled();

    disposeGridTerminalMux("host-a");
    expect(muxB.socketState).toBe(MockWebSocket.OPEN);
    disposeGridTerminalMux("host-b");
  });

  it("reconnectNow cycles socket cleanly on local transport rotation without duplicating workers or replaying disconnected input", () => {
    const mux = getGridTerminalMux("host-tailnet", "wss://vm-a.tail1234.ts.net/ws/grid/terminals");
    const h = mux.subscribe({ target: "tab_7kf3m9x2qp4d", takeOwnership: false });

    expect(MockWebSocket.instances).toHaveLength(1);
    const ws1 = MockWebSocket.instances[0];
    ws1.simulateOpen();
    ws1.simulateJson({
      op: "subscribed",
      id: h.id,
      target: "tab_7kf3m9x2qp4d",
      priority: "high",
      effectiveMaxFps: 60,
      isOwner: true,
    });
    expect(h.inputText("before-restart")).toBe(true);

    // Local gridd stops: socket drops, user types while disconnected -> MUST NOT be queued or replayed.
    ws1.close();
    expect(h.inputText("typed-while-disconnected")).toBe(false);
    expect(h.inputKey("Enter")).toBe(false);

    // Local gridd restarts on rotated port/token -> reconnectNow opens ONE replacement socket immediately.
    mux.reconnectNow(true);
    expect(MockWebSocket.instances).toHaveLength(2);
    const ws2 = MockWebSocket.instances[1];
    ws2.simulateOpen();
    ws2.simulateJson({
      op: "subscribed",
      id: h.id,
      target: "tab_7kf3m9x2qp4d",
      priority: "high",
      effectiveMaxFps: 60,
      isOwner: true,
    });

    // Exactly one subscribe for the existing stream (no duplicate workers) and ZERO replayed input!
    const subscribes = ws2.sent.filter((m) => m.op === "subscribe");
    expect(subscribes).toHaveLength(1);
    expect(subscribes[0].id).toBe(h.id);
    expect(subscribes[0].target).toBe("tab_7kf3m9x2qp4d");
    expect(ws2.sent.some((m) => m.op === "inputText" || m.op === "inputKey")).toBe(false);

    // Subsequent live input works cleanly after reconnect.
    expect(h.inputText("after-restart")).toBe(true);
    expect(ws2.sent.some((m) => m.op === "inputText" && m.text === "after-restart")).toBe(true);

    disposeGridTerminalMux("host-tailnet");
  });
});
