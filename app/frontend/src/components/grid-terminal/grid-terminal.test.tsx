import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { Profiler } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ChromeProvider, useChromeState } from "@/contexts/chrome-context";
import { ThemeProvider } from "@/contexts/theme-context";
import { COARSE_POINTER_QUERY } from "@/hooks/use-coarse-pointer";
import type {
  GridStreamCallbacks,
  GridStreamHandle,
  GridTerminalMux,
  SubscribeStreamOpts,
} from "@/lib/gmux/grid-mux";
import {
  CellContentKind,
  CellWidth,
  DEFAULT_CELL_STYLE,
  DEFAULT_COLOR,
  Opcode,
  RowFlag,
  TerminalMode,
  type GridCell,
  type GridRow,
  type GridSnapshotMsg,
  type GridUpdateMsg,
  type StreamPriority,
} from "@/lib/gmux/types";
import { GridRendererEngine } from "@/lib/gmux/renderer/engine";
import type { PaneRenderFrame } from "@/lib/gmux/renderer/types-renderer";
import {
  TERMINAL_LINK_EVENT,
  TERMINAL_LINK_HOVER_CLOSE_GRACE_MS,
  TERMINAL_LINK_HOVER_OPEN_DELAY_MS,
  TERMINAL_LINK_HOVER_RETARGET_DELAY_MS,
  isTerminalLinkOpenDetail,
  type TerminalLinkOpenDetail,
} from "@/lib/terminal-links";
import { ACCESSIBLE_SYNC_INTERVAL_MS } from "./accessible-layer";
import { GridTerminal } from "./grid-terminal";

function makeRow(
  text: string,
  cols = 20,
  hyperlinkId = 0,
  flags: number = RowFlag.None,
): GridRow {
  const cells: GridCell[] = [];
  for (let i = 0; i < cols; i++) {
    const ch = i < text.length ? text.charCodeAt(i) : 0;
    cells.push({
      contentKind: ch ? CellContentKind.ASCII : CellContentKind.Empty,
      charCode: ch,
      grapheme: "",
      width: CellWidth.Normal,
      style: hyperlinkId
        ? { ...DEFAULT_CELL_STYLE, fg: DEFAULT_COLOR, hyperlinkId }
        : DEFAULT_CELL_STYLE,
    });
  }
  return { flags, cells };
}

function makeSnapshot(
  lines: string[],
  cols = 20,
  rows = 4,
  hyperlinkId = 0,
  opts?: {
    wrappedRows?: ReadonlySet<number>;
    modes?: number;
    scrollbackLines?: number;
  },
): GridSnapshotMsg {
  const rowsData: GridRow[] = [];
  for (let r = 0; r < rows; r++) {
    rowsData.push(
      makeRow(
        lines[r] ?? "",
        cols,
        r === 0 ? hyperlinkId : 0,
        opts?.wrappedRows?.has(r) ? RowFlag.Wrapped : RowFlag.None,
      ),
    );
  }
  return {
    opcode: Opcode.GridSnapshot,
    ref: { terminalId: 1n, incarnation: 5n },
    frameSeq: 1n,
    cols,
    rows,
    screen: "normal",
    cursor: { col: 0, row: 0, visible: true, shape: "block", blinking: false },
    modes: opts?.modes ?? 0,
    title: "test-term",
    scrollbackLines: opts?.scrollbackLines ?? 0,
    rowsData,
  };
}

function stubCoarsePointer(coarse: boolean) {
  vi.stubGlobal(
    "matchMedia",
    vi.fn().mockImplementation((query: string) => ({
      matches: query === COARSE_POINTER_QUERY ? coarse : false,
      media: query,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  );
}

function mockViewportRect(vp: HTMLElement, width = 400, height = 200) {
  vi.spyOn(vp, "getBoundingClientRect").mockReturnValue({
    left: 0,
    top: 0,
    right: width,
    bottom: height,
    width,
    height,
    x: 0,
    y: 0,
    toJSON: () => {},
  });
}

class FakeGridMux {
  readonly subscriptions: Array<{
    opts: SubscribeStreamOpts;
    callbacks: GridStreamCallbacks;
    handle: GridStreamHandle;
    inputs: Array<{ op: string; args: unknown[] }>;
  }> = [];
  private readonly connListeners = new Set<(connected: boolean) => void>();

  onConnectionChange(cb: (connected: boolean) => void): () => void {
    this.connListeners.add(cb);
    return () => {
      this.connListeners.delete(cb);
    };
  }

  emitConnectionChange(connected: boolean): void {
    for (const cb of this.connListeners) {
      cb(connected);
    }
  }

  subscribe(opts: SubscribeStreamOpts, callbacks: GridStreamCallbacks = {}): GridStreamHandle {
    const inputs: Array<{ op: string; args: unknown[] }> = [];
    const sub = {
      opts,
      callbacks,
      inputs,
      handle: {
        id: this.subscriptions.length + 1,
        target: opts.target,
        subscribed: true,
        readOnly: Boolean(opts.readOnly),
        isOwner: !opts.readOnly,
        setCallbacks: (next: GridStreamCallbacks) => {
          sub.callbacks = next;
        },
        focus: () => inputs.push({ op: "focus", args: [] }),
        resync: (seq: number | bigint) => inputs.push({ op: "resync", args: [seq] }),
        setPriority: (priority: StreamPriority, maxFps?: number) =>
          inputs.push({ op: "setPriority", args: [priority, maxFps] }),
        setOffscreenPaused: () => {},
        inputText: (text: string) => {
          inputs.push({ op: "inputText", args: [text] });
          return true;
        },
        inputKey: (key: string, mods = 0, kind = "press") => {
          inputs.push({ op: "inputKey", args: [key, mods, kind] });
          return true;
        },
        inputPaste: (data: string, encoding = "utf8") => {
          inputs.push({ op: "inputPaste", args: [data, encoding] });
          return true;
        },
        inputRaw: () => true,
        inputMouse: (kind: string, btn: string, col: number, row: number) => {
          inputs.push({ op: "inputMouse", args: [kind, btn, col, row] });
          return true;
        },
        inputFocus: () => true,
        resize: (cols: number, rows: number) => {
          inputs.push({ op: "resize", args: [cols, rows] });
          return true;
        },
        scrollbackGet: async () => {
          throw new Error("no scrollback");
        },
        unsubscribe: () => inputs.push({ op: "unsubscribe", args: [] }),
      } as GridStreamHandle,
    };
    this.subscriptions.push(sub);
    return sub.handle;
  }
}

describe("<GridTerminal>", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("gates observer inputs and supports explicit Take control handoff", () => {
    const fakeMux = new FakeGridMux();
    render(
      <ThemeProvider>
        <GridTerminal
          target="sfc_1"
          readOnly={true}
          mux={fakeMux as unknown as GridTerminalMux}
        />
      </ThemeProvider>,
    );

    const sub1 = fakeMux.subscriptions[0];
    expect(sub1.opts.readOnly).toBe(true);

    act(() => {
      sub1.callbacks.onSubscribed?.({
        op: "subscribed",
        id: sub1.handle.id,
        target: "sfc_1",
        priority: "normal",
        effectiveMaxFps: 30,
        isOwner: false,
      });
      sub1.callbacks.onSnapshot?.(makeSnapshot(["observer-line"]));
    });
    act(() => {
      vi.advanceTimersByTime(32);
    });

    expect(screen.getByTestId("grid-observer-pill")).toBeInTheDocument();
    expect(screen.getByTestId("grid-accessible-layer").textContent).toContain("observer-line");

    // Typing as observer sends zero inputs
    const ime = screen.getByTestId("grid-ime-input");
    fireEvent.keyDown(ime, { key: "a", code: "KeyA" });
    expect(sub1.inputs.some((i) => i.op === "inputText" || i.op === "resize")).toBe(false);

    // Click Take control -> re-subscribes with takeOwnership: true
    fireEvent.click(screen.getByTestId("grid-take-control"));
    expect(fakeMux.subscriptions).toHaveLength(2);
    const sub2 = fakeMux.subscriptions[1];
    expect(sub2.opts.readOnly).toBe(false);
    expect(sub2.opts.takeOwnership).toBe(true);

    act(() => {
      sub2.callbacks.onSubscribed?.({
        op: "subscribed",
        id: sub2.handle.id,
        target: "sfc_1",
        priority: "high",
        effectiveMaxFps: 60,
        isOwner: true,
      });
    });

    expect(screen.queryByTestId("grid-observer-pill")).not.toBeInTheDocument();
    fireEvent.keyDown(ime, { key: "z", code: "KeyZ" });
    expect(sub2.inputs.some((i) => i.op === "inputText" && i.args[0] === "z")).toBe(true);
  });

  it("deduplicates ordered events, prompts for OSC 52 consent, drives OSC 9;4 progress, and blocks unsafe OSC 8 URLs", async () => {
    const fakeMux = new FakeGridMux();
    const onBell = vi.fn();
    const writeTextSpy = vi.fn(async () => {});
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: writeTextSpy },
    });
    const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);
    let capturedProvider: (() => PaneRenderFrame | null) | null = null;
    vi.spyOn(GridRendererEngine.prototype, "registerPane").mockImplementation((_id, provider) => {
      capturedProvider = provider;
      return () => {};
    });

    render(
      <ThemeProvider>
        <GridTerminal
          target="sfc_1"
          findOpen={true}
          onBell={onBell}
          mux={fakeMux as unknown as GridTerminalMux}
        />
      </ThemeProvider>,
    );

    const sub = fakeMux.subscriptions[0];
    act(() => {
      sub.callbacks.onSubscribed?.({
        op: "subscribed",
        id: sub.handle.id,
        target: "sfc_1",
        priority: "high",
        effectiveMaxFps: 60,
        isOwner: true,
      });
      sub.callbacks.onSnapshot?.(makeSnapshot(["ClickEvilLink", "find-target"], 20, 4, 77));
      // Bell event seq=1 and duplicate seq=1
      sub.callbacks.onTerminalEvent?.({
        op: "terminalEvent",
        id: sub.handle.id,
        eventSeq: 1,
        event: { type: "bell" },
      });
      sub.callbacks.onTerminalEvent?.({
        op: "terminalEvent",
        id: sub.handle.id,
        eventSeq: 1,
        event: { type: "bell" },
      });
      // Progress seq=2
      sub.callbacks.onTerminalEvent?.({
        op: "terminalEvent",
        id: sub.handle.id,
        eventSeq: 2,
        event: { type: "progress", state: "normal", percent: 65 },
      });
      // Unsafe OSC 8 hyperlink seq=3
      sub.callbacks.onTerminalEvent?.({
        op: "terminalEvent",
        id: sub.handle.id,
        eventSeq: 3,
        event: { type: "hyperlinkDefine", hyperlinkId: 77, uri: "javascript:alert(1)" },
      });
      // OSC 52 clipboardSet seq=4
      sub.callbacks.onTerminalEvent?.({
        op: "terminalEvent",
        id: sub.handle.id,
        eventSeq: 4,
        event: {
          type: "clipboardSet",
          target: "clipboard",
          dataBase64: btoa("copied-secret"),
        },
      });
      vi.advanceTimersByTime(32);
    });

    expect(onBell).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("grid-terminal-progress")).toHaveAttribute("data-progress-value", "65");

    // Clipboard consent bar shown; clipboard not written yet
    expect(screen.getByTestId("grid-clipboard-consent-bar")).toBeInTheDocument();
    expect(writeTextSpy).not.toHaveBeenCalled();

    // Allow once writes clipboard
    await act(async () => {
      fireEvent.click(screen.getByTestId("grid-clipboard-allow-once"));
    });
    expect(writeTextSpy).toHaveBeenCalledWith("copied-secret");

    // Hover and click unsafe OSC 8 link -> blocked, window.open never called
    const vp = screen.getByTestId("grid-terminal-viewport");
    mockViewportRect(vp, 400, 200);
    fireEvent.mouseMove(vp, { clientX: 4, clientY: 4 });
    expect((capturedProvider as (() => PaneRenderFrame | null) | null)?.()?.hoveredHyperlinkId).toBe(77);
    expect(screen.queryByTestId("grid-blocked-link-badge")).not.toBeInTheDocument();
    act(() => {
      vi.advanceTimersByTime(TERMINAL_LINK_HOVER_OPEN_DELAY_MS);
    });
    expect(screen.getByTestId("grid-blocked-link-badge")).toBeInTheDocument();
    // Activation happens on mouseup, not mousedown
    fireEvent.mouseDown(vp, { button: 0, clientX: 4, clientY: 4 });
    expect(screen.queryByTestId("grid-blocked-link-toast")).not.toBeInTheDocument();
    fireEvent.mouseUp(vp, { button: 0, clientX: 4, clientY: 4 });
    expect(screen.getByTestId("grid-blocked-link-toast")).toBeInTheDocument();
    expect(openSpy).not.toHaveBeenCalled();

    // Find bar matches live grid row
    const findInput = screen.getByLabelText("Find query");
    await act(async () => {
      fireEvent.change(findInput, { target: { value: "find-target" } });
    });
    expect(screen.getByLabelText("Match count").textContent).toBe("1/1");
  });

  it("incurs zero React re-renders on live GRID_UPDATE ticks while painting canvas and updating IME position imperatively", () => {
    const fakeMux = new FakeGridMux();
    const requestRenderSpy = vi.spyOn(GridRendererEngine.prototype, "requestRender");
    const onRender = vi.fn();

    render(
      <ThemeProvider>
        <Profiler id="grid-term" onRender={onRender}>
          <GridTerminal
            target="sfc_1"
            priority="high"
            focused={true}
            mux={fakeMux as unknown as GridTerminalMux}
          />
        </Profiler>
      </ThemeProvider>,
    );

    const sub = fakeMux.subscriptions[0];
    act(() => {
      sub.callbacks.onSubscribed?.({
        op: "subscribed",
        id: sub.handle.id,
        target: "sfc_1",
        priority: "high",
        effectiveMaxFps: 60,
        isOwner: true,
      });
      sub.callbacks.onSnapshot?.(makeSnapshot(["boot-line"]));
    });

    // Clear initial mount/subscription render counts
    onRender.mockClear();
    requestRenderSpy.mockClear();

    // Send 20 consecutive GRID_UPDATE ticks (moving cursor each tick)
    act(() => {
      for (let seq = 2; seq <= 21; seq++) {
        const upd: GridUpdateMsg = {
          opcode: Opcode.GridUpdate,
          ref: { terminalId: 1n, incarnation: 5n },
          baseSeq: BigInt(seq - 1),
          frameSeq: BigInt(seq),
          cols: 20,
          rows: 4,
          screen: "normal",
          cursor: { col: seq - 1, row: 1, visible: true, shape: "block", blinking: false },
          modes: 0,
          title: null,
          scrollbackLines: 0,
          dirtyRows: [{ rowIndex: 1, row: makeRow(`tick-${seq}`) }],
        };
        sub.callbacks.onUpdate?.(upd);
      }
    });

    // Zero React reconciliations during live stream ticks
    expect(onRender).not.toHaveBeenCalled();
    // Shared renderer was scheduled for every frame
    expect(requestRenderSpy).toHaveBeenCalledTimes(20);
    // Hidden IME textarea anchor updated imperatively without React re-render
    const ime = screen.getByTestId("grid-ime-input");
    expect(ime.style.left).not.toBe("0px");
    expect(ime.style.top).not.toBe("0px");

    // After >=250ms trailing debounce, accessible layer catches up to tick-21
    act(() => {
      vi.advanceTimersByTime(ACCESSIBLE_SYNC_INTERVAL_MS + 10);
    });
    expect(screen.getByTestId("grid-accessible-layer").textContent).toContain("tick-21");
  });

  it("updates priority and focus dynamically via stream handle without re-subscribing", () => {
    const fakeMux = new FakeGridMux();
    const { rerender } = render(
      <ThemeProvider>
        <GridTerminal
          target="sfc_1"
          priority="normal"
          focused={false}
          mux={fakeMux as unknown as GridTerminalMux}
        />
      </ThemeProvider>,
    );

    expect(fakeMux.subscriptions).toHaveLength(1);
    const sub = fakeMux.subscriptions[0];
    expect(sub.opts.priority).toBe("normal");

    rerender(
      <ThemeProvider>
        <GridTerminal
          target="sfc_1"
          priority="high"
          focused={true}
          mux={fakeMux as unknown as GridTerminalMux}
        />
      </ThemeProvider>,
    );

    // Must not unsubscribe or open a second subscription
    expect(fakeMux.subscriptions).toHaveLength(1);
    expect(sub.inputs.some((i) => i.op === "unsubscribe")).toBe(false);
    expect(sub.inputs).toContainEqual({ op: "setPriority", args: ["high", undefined] });
    expect(sub.inputs).toContainEqual({ op: "focus", args: [] });
  });

  it("uses 1:1 top-left canvas (no w-full/h-full), overflow-auto for read-only observers, canvas-anchored pointer coords, and exact cellWidthPx/dpr owner resize", () => {
    const origDpr = window.devicePixelRatio;
    Object.defineProperty(window, "devicePixelRatio", { configurable: true, value: 1.5 });
    const fakeMux = new FakeGridMux();
    const { rerender } = render(
      <ThemeProvider>
        <GridTerminal
          target="sfc_1"
          fontSize={11}
          readOnly={true}
          mux={fakeMux as unknown as GridTerminalMux}
        />
      </ThemeProvider>,
    );

    const canvas = screen.getByTestId("grid-terminal-canvas");
    expect(canvas.className).not.toContain("w-full");
    expect(canvas.className).not.toContain("h-full");
    expect(canvas.className).toContain("block");
    expect(canvas.className).toContain("shrink-0");

    const vp = screen.getByTestId("grid-terminal-viewport");
    expect(vp.className).toContain("overflow-auto");

    const subObs = fakeMux.subscriptions[0];
    act(() => {
      subObs.callbacks.onSubscribed?.({
        op: "subscribed",
        id: subObs.handle.id,
        target: "sfc_1",
        priority: "normal",
        effectiveMaxFps: 30,
        isOwner: false,
      });
      subObs.callbacks.onSnapshot?.(
        makeSnapshot(["row0word", "row1word", "row2word", "row3word"], 20, 4),
      );
    });

    // Anchor pointer hit-testing to canvas bounding rect (e.g. observer viewport scrolled)
    vi.spyOn(vp, "getBoundingClientRect").mockReturnValue({
      left: 0,
      top: 0,
      right: 100,
      bottom: 60,
      width: 100,
      height: 60,
      x: 0,
      y: 0,
      toJSON: () => {},
    });
    vi.spyOn(canvas, "getBoundingClientRect").mockReturnValue({
      left: -40,
      top: -30,
      right: 160,
      bottom: 90,
      width: 200,
      height: 120,
      x: -40,
      y: -30,
      toJSON: () => {},
    });
    const copySpy = vi.fn(async () => {});
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: copySpy },
    });
    // Click at clientX=-25, clientY=10 -> canvas-relative x=15 (col 2), y=40 (row 2)
    fireEvent.mouseDown(vp, { button: 0, clientX: -25, clientY: 10, detail: 2 });
    fireEvent.keyDown(screen.getByTestId("grid-ime-input"), {
      key: "c",
      code: "KeyC",
      ctrlKey: true,
    });
    expect(copySpy).toHaveBeenCalledWith("row2word");

    // Flip to interactive owner: viewport switches to overflow-hidden and owner resize uses cellWidthPx/dpr
    vi.spyOn(vp, "getBoundingClientRect").mockReturnValue({
      left: 0,
      top: 0,
      right: 140,
      bottom: 90,
      width: 140,
      height: 90,
      x: 0,
      y: 0,
      toJSON: () => {},
    });
    rerender(
      <ThemeProvider>
        <GridTerminal
          target="sfc_1"
          fontSize={11}
          readOnly={false}
          mux={fakeMux as unknown as GridTerminalMux}
        />
      </ThemeProvider>,
    );
    const subOwner = fakeMux.subscriptions[1];
    act(() => {
      subOwner.callbacks.onSubscribed?.({
        op: "subscribed",
        id: subOwner.handle.id,
        target: "sfc_1",
        priority: "high",
        effectiveMaxFps: 60,
        isOwner: true,
      });
    });

    expect(vp.className).toContain("overflow-hidden");
    expect(vp.className).not.toContain("overflow-auto");
    // At fontSize=11, dpr=1.5: fallbackWidthCss=7, cellWidthPx=round(7*1.5)=11, rendered cellW=11/1.5=7.333px.
    // Floor(140 / 7.333) = 19 cols (not 20), so 19 * 7.333 <= 140.
    const resizeCall = subOwner.inputs.find((i) => i.op === "resize");
    expect(resizeCall).toEqual({ op: "resize", args: [19, 5] });
    Object.defineProperty(window, "devicePixelRatio", { configurable: true, value: origDpr });
  });

  it("resets resize deduplication across disconnect and resubscribe with unchanged viewport", () => {
    const fakeMux = new FakeGridMux();
    render(
      <ThemeProvider>
        <GridTerminal
          target="sfc_1"
          readOnly={false}
          mux={fakeMux as unknown as GridTerminalMux}
        />
      </ThemeProvider>,
    );

    const vp = screen.getByTestId("grid-terminal-viewport");
    vi.spyOn(vp, "getBoundingClientRect").mockReturnValue({
      left: 0,
      top: 0,
      right: 160,
      bottom: 80,
      width: 160,
      height: 80,
      x: 0,
      y: 0,
      toJSON: () => {},
    });

    const sub = fakeMux.subscriptions[0];
    act(() => {
      sub.callbacks.onSubscribed?.({
        op: "subscribed",
        id: sub.handle.id,
        target: "sfc_1",
        priority: "high",
        effectiveMaxFps: 60,
        isOwner: true,
      });
    });

    const resizesBefore = sub.inputs.filter((i) => i.op === "resize");
    expect(resizesBefore.length).toBe(1);

    act(() => {
      fakeMux.emitConnectionChange(false);
    });
    act(() => {
      fakeMux.emitConnectionChange(true);
      sub.callbacks.onSubscribed?.({
        op: "subscribed",
        id: sub.handle.id,
        target: "sfc_1",
        priority: "high",
        effectiveMaxFps: 60,
        isOwner: true,
      });
    });

    const resizesAfter = sub.inputs.filter((i) => i.op === "resize");
    expect(resizesAfter.length).toBe(2);
    expect(resizesAfter[1]).toEqual(resizesAfter[0]);
  });

  it("detects bare URLs (single-line and wrapped) and file paths, routes via dispatchTerminalLink, and enforces drag-cancel", () => {
    stubCoarsePointer(false);
    const fakeMux = new FakeGridMux();
    const received: TerminalLinkOpenDetail[] = [];
    const listener = (e: Event) => {
      if (e instanceof CustomEvent && isTerminalLinkOpenDetail(e.detail)) {
        received.push(e.detail);
        e.preventDefault();
      }
    };
    window.addEventListener(TERMINAL_LINK_EVENT, listener);

    let capturedProvider: (() => PaneRenderFrame | null) | null = null;
    vi.spyOn(GridRendererEngine.prototype, "registerPane").mockImplementation((_id, provider) => {
      capturedProvider = provider;
      return () => {};
    });
    const copySpy = vi.fn(async () => {});
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: copySpy },
    });

    try {
      render(
        <ThemeProvider>
          <GridTerminal
            target="sfc_links"
            fontSize={13}
            mux={fakeMux as unknown as GridTerminalMux}
          />
        </ThemeProvider>,
      );

      const sub = fakeMux.subscriptions[0];
      // Default fontSize=13 fallback metrics in jsdom: cellWidthCss=8, cellHeightCss=18
      // Row 0: y=0..17, Row 1: y=18..35, Row 2: y=36..53, Row 3: y=54..71
      act(() => {
        sub.callbacks.onSubscribed?.({
          op: "subscribed",
          id: sub.handle.id,
          target: "sfc_links",
          priority: "high",
          effectiveMaxFps: 60,
          isOwner: true,
        });
        sub.callbacks.onSnapshot?.(
          makeSnapshot(
            [
              "https://example.com/single",
              "see https://example.com/wrapped/path/one",
              "/two/three done",
              "err src/foo.ts:42:10 ok",
            ],
            40,
            4,
            0,
            { wrappedRows: new Set([1]) },
          ),
        );
      });

      const vp = screen.getByTestId("grid-terminal-viewport");
      mockViewportRect(vp, 640, 200);

      // 1. Single-line bare URL: hover sets canvas underline span + opens card after delay
      fireEvent.mouseMove(vp, { clientX: 20, clientY: 4 });
      const frame = (capturedProvider as (() => PaneRenderFrame | null) | null)?.();
      expect(frame?.getHoveredLinkForRow?.(0)).toEqual({ startCol: 0, endCol: 25 });
      expect(screen.queryByTestId("terminal-link-card")).not.toBeInTheDocument();
      act(() => {
        vi.advanceTimersByTime(TERMINAL_LINK_HOVER_OPEN_DELAY_MS);
      });
      expect(screen.getByTestId("terminal-link-card")).toBeInTheDocument();
      expect(screen.getByTestId("terminal-link-open-internal").textContent).toBe("Web tile");

      // Plain click activates on mouseup via TERMINAL_LINK_EVENT (internal mode)
      fireEvent.mouseDown(vp, { button: 0, clientX: 20, clientY: 4 });
      expect(received).toHaveLength(0);
      fireEvent.mouseUp(vp, { button: 0, clientX: 21, clientY: 4 });
      expect(received).toEqual([
        {
          kind: "url",
          uri: "https://example.com/single",
          mode: "internal",
          server: "",
          windowId: "sfc_links",
        },
      ]);

      // 2. Wrapped bare URL clicked on row 2 (continuation row) with external modifier
      const isMac = /mac/i.test(navigator.platform || navigator.userAgent);
      fireEvent.mouseDown(vp, {
        button: 0,
        clientX: 16,
        clientY: 42,
        metaKey: isMac,
        ctrlKey: !isMac,
      });
      fireEvent.mouseUp(vp, { button: 0, clientX: 16, clientY: 42 });
      expect(received[1]).toEqual({
        kind: "url",
        uri: "https://example.com/wrapped/path/one/two/three",
        mode: "external",
        server: "",
        windowId: "sfc_links",
      });

      // 3. File-path link (row 3): hover shows "Open in Code" without external button, click dispatches file detail
      fireEvent.mouseMove(vp, { clientX: 50, clientY: 60 });
      act(() => {
        vi.advanceTimersByTime(TERMINAL_LINK_HOVER_OPEN_DELAY_MS);
      });
      expect(screen.getByTestId("terminal-link-open-internal").textContent).toBe("Open in Code");
      expect(screen.queryByTestId("terminal-link-open-external")).toBeNull();
      fireEvent.mouseDown(vp, { button: 0, clientX: 50, clientY: 60 });
      fireEvent.mouseUp(vp, { button: 0, clientX: 50, clientY: 60 });
      expect(received[2]).toEqual({
        kind: "file",
        uri: "src/foo.ts:42:10",
        path: "src/foo.ts",
        line: 42,
        col: 10,
        server: "",
        windowId: "sfc_links",
      });

      // 4. Drag > TERMINAL_LINK_DRAG_THRESHOLD_PX over a link cancels activation and selects text instead
      const countBeforeDrag = received.length;
      fireEvent.mouseDown(vp, { button: 0, clientX: 4, clientY: 4 });
      fireEvent.mouseMove(vp, { clientX: 60, clientY: 4 });
      fireEvent.mouseUp(vp, { button: 0, clientX: 60, clientY: 4 });
      expect(received).toHaveLength(countBeforeDrag);
      fireEvent.keyDown(screen.getByTestId("grid-ime-input"), {
        key: "c",
        code: "KeyC",
        ctrlKey: true,
      });
      expect(copySpy).toHaveBeenCalledWith("https://");
    } finally {
      window.removeEventListener(TERMINAL_LINK_EVENT, listener);
      vi.unstubAllGlobals();
    }
  });

  it("bridges hover card close-grace and retarget hysteresis, and dismisses on wheel or Escape", () => {
    stubCoarsePointer(false);
    const fakeMux = new FakeGridMux();
    try {
      render(
        <ThemeProvider>
          <GridTerminal
            target="sfc_hover"
            fontSize={13}
            mux={fakeMux as unknown as GridTerminalMux}
          />
        </ThemeProvider>,
      );

      const sub = fakeMux.subscriptions[0];
      act(() => {
        sub.callbacks.onSubscribed?.({
          op: "subscribed",
          id: sub.handle.id,
          target: "sfc_hover",
          priority: "high",
          effectiveMaxFps: 60,
          isOwner: true,
        });
        sub.callbacks.onSnapshot?.(
          makeSnapshot(
            ["https://one.example.com/a", "https://two.example.com/b", "plain text"],
            40,
            4,
          ),
        );
      });

      const vp = screen.getByTestId("grid-terminal-viewport");
      mockViewportRect(vp, 640, 200);

      // Hover Link 1 -> opens after TERMINAL_LINK_HOVER_OPEN_DELAY_MS
      fireEvent.mouseMove(vp, { clientX: 16, clientY: 4 });
      expect(screen.queryByTestId("terminal-link-card")).toBeNull();
      act(() => {
        vi.advanceTimersByTime(TERMINAL_LINK_HOVER_OPEN_DELAY_MS);
      });
      expect(screen.getByTestId("terminal-link-card")).toBeInTheDocument();

      // Leaving Link 1 to plain text keeps card alive during close-grace so pointer can enter card
      fireEvent.mouseMove(vp, { clientX: 16, clientY: 36 });
      act(() => {
        vi.advanceTimersByTime(TERMINAL_LINK_HOVER_CLOSE_GRACE_MS - 30);
      });
      expect(screen.getByTestId("terminal-link-card")).toBeInTheDocument();

      // Entering card cancels close timer
      fireEvent.mouseEnter(screen.getByTestId("terminal-link-card"));
      act(() => {
        vi.advanceTimersByTime(TERMINAL_LINK_HOVER_CLOSE_GRACE_MS + 50);
      });
      expect(screen.getByTestId("terminal-link-card")).toBeInTheDocument();

      // Crossing Link 2 briefly does not immediately hijack open card; entering card keeps Link 1 open
      fireEvent.mouseLeave(screen.getByTestId("terminal-link-card"));
      fireEvent.mouseMove(vp, { clientX: 16, clientY: 24 });
      act(() => {
        vi.advanceTimersByTime(TERMINAL_LINK_HOVER_RETARGET_DELAY_MS - 30);
      });
      fireEvent.mouseEnter(screen.getByTestId("terminal-link-card"));
      act(() => {
        vi.advanceTimersByTime(TERMINAL_LINK_HOVER_RETARGET_DELAY_MS + 50);
      });
      expect(screen.getByTestId("terminal-link-card")).toBeInTheDocument();

      // Dwelling on Link 2 for TERMINAL_LINK_HOVER_RETARGET_DELAY_MS retargets the card to Link 2
      const received: TerminalLinkOpenDetail[] = [];
      const linkListener = (ev: Event) => {
        if (ev instanceof CustomEvent && isTerminalLinkOpenDetail(ev.detail)) {
          received.push(ev.detail);
          ev.preventDefault();
        }
      };
      window.addEventListener(TERMINAL_LINK_EVENT, linkListener);
      try {
        fireEvent.mouseLeave(screen.getByTestId("terminal-link-card"));
        fireEvent.mouseMove(vp, { clientX: 20, clientY: 24 });
        act(() => {
          vi.advanceTimersByTime(TERMINAL_LINK_HOVER_RETARGET_DELAY_MS);
        });
        expect(screen.getByTestId("terminal-link-card")).toBeInTheDocument();
        fireEvent.click(screen.getByTestId("terminal-link-open-external"));
        expect(screen.queryByTestId("terminal-link-card")).toBeNull();
        expect(received).toEqual([
          {
            kind: "url",
            uri: "https://two.example.com/b",
            mode: "external",
            server: "",
            windowId: "sfc_hover",
          },
        ]);
      } finally {
        window.removeEventListener(TERMINAL_LINK_EVENT, linkListener);
      }

      // Hover Link 1 again -> modifier key keeps card open; wheel dismisses it
      fireEvent.mouseMove(vp, { clientX: 16, clientY: 4 });
      act(() => {
        vi.advanceTimersByTime(TERMINAL_LINK_HOVER_OPEN_DELAY_MS);
      });
      expect(screen.getByTestId("terminal-link-card")).toBeInTheDocument();
      act(() => {
        window.dispatchEvent(new KeyboardEvent("keydown", { key: "Control", bubbles: true }));
      });
      expect(screen.getByTestId("terminal-link-card")).toBeInTheDocument();
      act(() => {
        vp.dispatchEvent(new WheelEvent("wheel", { deltaY: 20, bubbles: true, cancelable: true }));
      });
      expect(screen.queryByTestId("terminal-link-card")).toBeNull();

      // Re-hover Link 1 -> Escape dismisses it
      fireEvent.mouseMove(vp, { clientX: 16, clientY: 4 });
      act(() => {
        vi.advanceTimersByTime(TERMINAL_LINK_HOVER_OPEN_DELAY_MS);
      });
      expect(screen.getByTestId("terminal-link-card")).toBeInTheDocument();
      act(() => {
        window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
      });
      expect(screen.queryByTestId("terminal-link-card")).toBeNull();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("opens TerminalLinkBar on coarse-pointer tap and suppresses coarse contextmenu in capture phase", () => {
    stubCoarsePointer(true);
    const fakeMux = new FakeGridMux();
    const received: TerminalLinkOpenDetail[] = [];
    const listener = (e: Event) => {
      if (e instanceof CustomEvent && isTerminalLinkOpenDetail(e.detail)) {
        received.push(e.detail);
        e.preventDefault();
      }
    };
    window.addEventListener(TERMINAL_LINK_EVENT, listener);

    try {
      render(
        <ThemeProvider>
          <GridTerminal
            target="sfc_mobile"
            fontSize={13}
            mux={fakeMux as unknown as GridTerminalMux}
          />
        </ThemeProvider>,
      );

      const sub = fakeMux.subscriptions[0];
      act(() => {
        sub.callbacks.onSubscribed?.({
          op: "subscribed",
          id: sub.handle.id,
          target: "sfc_mobile",
          priority: "high",
          effectiveMaxFps: 60,
          isOwner: true,
        });
        sub.callbacks.onSnapshot?.(
          makeSnapshot(["https://mobile.example.com", "src/mobile.ts:9"], 40, 4),
        );
      });

      const vp = screen.getByTestId("grid-terminal-viewport");
      mockViewportRect(vp, 400, 200);

      // Coarse pointer hover does NOT show desktop TerminalLinkCard
      fireEvent.mouseMove(vp, { clientX: 16, clientY: 4 });
      act(() => {
        vi.advanceTimersByTime(TERMINAL_LINK_HOVER_OPEN_DELAY_MS + 50);
      });
      expect(screen.queryByTestId("terminal-link-card")).toBeNull();

      // Tapping bare URL opens TerminalLinkBar without immediately dispatching
      fireEvent.mouseDown(vp, { button: 0, clientX: 16, clientY: 4 });
      fireEvent.mouseUp(vp, { button: 0, clientX: 16, clientY: 4 });
      expect(received).toHaveLength(0);
      expect(screen.getByTestId("terminal-link-bar")).toBeInTheDocument();
      expect(screen.getByTestId("terminal-link-bar-uri").textContent).toBe(
        "https://mobile.example.com",
      );

      // Clicking primary button dispatches and dismisses bar
      fireEvent.click(screen.getByTestId("terminal-link-bar-internal"));
      expect(screen.queryByTestId("terminal-link-bar")).toBeNull();
      expect(received).toEqual([
        {
          kind: "url",
          uri: "https://mobile.example.com/",
          mode: "internal",
          server: "",
          windowId: "sfc_mobile",
        },
      ]);

      // Tapping file link directly (no prior mouseMove) opens TerminalLinkBar with "Open in Code"
      fireEvent.mouseDown(vp, { button: 0, clientX: 20, clientY: 20 });
      fireEvent.mouseUp(vp, { button: 0, clientX: 20, clientY: 20 });
      expect(screen.getByTestId("terminal-link-bar-internal").textContent).toBe("Open in Code");
      expect(screen.queryByTestId("terminal-link-bar-external")).toBeNull();

      // Coarse-pointer contextmenu is suppressed in capture phase before reaching children
      const child = document.createElement("div");
      vp.appendChild(child);
      const childCtx = vi.fn();
      child.addEventListener("contextmenu", childCtx);
      const ctxEv = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
      act(() => {
        child.dispatchEvent(ctxEv);
      });
      expect(childCtx).not.toHaveBeenCalled();
      expect(ctxEv.defaultPrevented).toBe(true);

      // On fine pointer, capture-phase contextmenu gate lets the event reach children
      stubCoarsePointer(false);
      const fineEv = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
      act(() => {
        child.dispatchEvent(fineEv);
      });
      expect(childCtx).toHaveBeenCalledTimes(1);
    } finally {
      window.removeEventListener(TERMINAL_LINK_EVENT, listener);
      vi.unstubAllGlobals();
    }
  });

  it("steps global terminalFontSize on Ctrl/Cmd+wheel and Safari pinch gesturechange, and translates mobile touch-to-scroll", () => {
    localStorage.clear();
    stubCoarsePointer(true);
    const fakeMux = new FakeGridMux();

    function FontProbe() {
      const { terminalFontSize } = useChromeState();
      return <div data-testid="probe-font-size">{terminalFontSize}</div>;
    }

    try {
      render(
        <ThemeProvider>
          <ChromeProvider>
            <FontProbe />
            <GridTerminal
              target="sfc_gestures"
              mux={fakeMux as unknown as GridTerminalMux}
            />
          </ChromeProvider>
        </ThemeProvider>,
      );

      const sub = fakeMux.subscriptions[0];
      act(() => {
        sub.callbacks.onSubscribed?.({
          op: "subscribed",
          id: sub.handle.id,
          target: "sfc_gestures",
          priority: "high",
          effectiveMaxFps: 60,
          isOwner: true,
        });
        sub.callbacks.onSnapshot?.(
          makeSnapshot(["line0", "line1", "line2", "line3"], 40, 4, 0, {
            scrollbackLines: 50,
          }),
        );
      });

      const vp = screen.getByTestId("grid-terminal-viewport");
      mockViewportRect(vp, 400, 200);

      const before = Number(screen.getByTestId("probe-font-size").textContent);

      // Ctrl+wheel zooms in and out; plain wheel does not change font size
      const wheelIn = new WheelEvent("wheel", {
        deltaY: -60,
        ctrlKey: true,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        vp.dispatchEvent(wheelIn);
      });
      expect(wheelIn.defaultPrevented).toBe(true);
      expect(Number(screen.getByTestId("probe-font-size").textContent)).toBe(before + 1);

      const wheelOut = new WheelEvent("wheel", {
        deltaY: 60,
        metaKey: true,
        bubbles: true,
        cancelable: true,
      });
      act(() => {
        vp.dispatchEvent(wheelOut);
      });
      expect(wheelOut.defaultPrevented).toBe(true);
      expect(Number(screen.getByTestId("probe-font-size").textContent)).toBe(before);

      act(() => {
        vp.dispatchEvent(
          new WheelEvent("wheel", { deltaY: -120, bubbles: true, cancelable: true }),
        );
      });
      expect(Number(screen.getByTestId("probe-font-size").textContent)).toBe(before);

      // Safari gesturestart / gesturechange pinch zooms font size
      act(() => {
        vp.dispatchEvent(new Event("gesturestart", { bubbles: true, cancelable: true }));
        const gIn = new Event("gesturechange", { bubbles: true, cancelable: true });
        Object.defineProperty(gIn, "scale", { value: 1.25 });
        vp.dispatchEvent(gIn);
      });
      expect(Number(screen.getByTestId("probe-font-size").textContent)).toBe(before + 2);

      // Mobile single-finger touch-to-scroll into scrollback (swipe down = older)
      const makeTouchEvent = (type: string, y: number) => {
        const ev = new Event(type, { bubbles: true, cancelable: true });
        Object.defineProperty(ev, "touches", { value: [{ clientY: y }] });
        return ev;
      };
      act(() => {
        vp.dispatchEvent(makeTouchEvent("touchstart", 100));
        vp.dispatchEvent(makeTouchEvent("touchmove", 180));
        vp.dispatchEvent(new Event("touchend", { bubbles: true }));
      });
      expect(screen.getByTestId("grid-jump-to-bottom")).toBeInTheDocument();

      // When mouse tracking is enabled and at live bottom, touch-to-scroll emits inputMouse scrollUp/scrollDown
      fireEvent.click(screen.getByTestId("grid-jump-to-bottom"));
      act(() => {
        sub.callbacks.onSnapshot?.(
          makeSnapshot(["tui-row0", "tui-row1"], 40, 4, 0, {
            modes: TerminalMode.MouseButtonEvent | TerminalMode.MouseSGRExt,
            scrollbackLines: 0,
          }),
        );
      });
      sub.inputs.length = 0;
      act(() => {
        vp.dispatchEvent(makeTouchEvent("touchstart", 200));
        vp.dispatchEvent(makeTouchEvent("touchmove", 140));
        vp.dispatchEvent(new Event("touchend", { bubbles: true }));
      });
      expect(sub.inputs.some((i) => i.op === "inputMouse" && i.args[0] === "scrollDown")).toBe(
        true,
      );
    } finally {
      vi.unstubAllGlobals();
      localStorage.clear();
    }
  });

  it("handles Files drag-over/leave/drop with highlight and does not interfere with application/x-grid-tab+json drags", () => {
    const fakeMux = new FakeGridMux();
    const onAttachFiles = vi.fn();
    const parentDragOver = vi.fn();
    const parentDrop = vi.fn();

    render(
      <ThemeProvider>
        <div onDragOver={parentDragOver} onDrop={parentDrop}>
          <GridTerminal
            target="sfc_1"
            readOnly={false}
            onAttachFiles={onAttachFiles}
            mux={fakeMux as unknown as GridTerminalMux}
          />
        </div>
      </ThemeProvider>,
    );

    const terminalEl = screen.getByTestId("grid-terminal");

    // 1. Internal pane-rearrange drag (`application/x-grid-tab+json`) must NOT highlight or stop propagation.
    const tabDt = {
      types: ["application/x-grid-tab+json"],
      files: [],
      dropEffect: "none",
      getData: () => JSON.stringify({ host_id: "host_111111111111", tab_id: "tab_111111111111" }),
    };
    fireEvent.dragOver(terminalEl, { dataTransfer: tabDt });
    expect(terminalEl).not.toHaveAttribute("data-file-drag-over");
    expect(screen.queryByTestId("grid-terminal-drop-overlay")).toBeNull();
    expect(parentDragOver).toHaveBeenCalledTimes(1);

    fireEvent.drop(terminalEl, { dataTransfer: tabDt });
    expect(onAttachFiles).not.toHaveBeenCalled();
    expect(parentDrop).toHaveBeenCalledTimes(1);

    // 2. External Files drag highlights terminal, clears on leave, and invokes onAttachFiles on drop.
    const shot = new File(["png-bytes"], "shot.png", { type: "image/png" });
    const fileDt = {
      types: ["Files"],
      files: [shot],
      dropEffect: "none",
    };

    fireEvent.dragOver(terminalEl, { dataTransfer: fileDt });
    expect(terminalEl).toHaveAttribute("data-file-drag-over", "true");
    expect(screen.getByTestId("grid-terminal-drop-overlay")).toBeInTheDocument();
    expect(parentDragOver).toHaveBeenCalledTimes(1); // stopped propagation

    fireEvent.dragLeave(terminalEl, { relatedTarget: null });
    expect(terminalEl).not.toHaveAttribute("data-file-drag-over");
    expect(screen.queryByTestId("grid-terminal-drop-overlay")).toBeNull();

    fireEvent.dragOver(terminalEl, { dataTransfer: fileDt });
    fireEvent.drop(terminalEl, { dataTransfer: fileDt });
    expect(terminalEl).not.toHaveAttribute("data-file-drag-over");
    expect(onAttachFiles).toHaveBeenCalledTimes(1);
    expect(onAttachFiles).toHaveBeenCalledWith([shot]);
    expect(parentDrop).toHaveBeenCalledTimes(1); // stopped propagation
  });

  it("intercepts clipboardData.files in handlePaste while keeping plain-text paste on the terminal stream", () => {
    const fakeMux = new FakeGridMux();
    const onAttachFiles = vi.fn();

    render(
      <ThemeProvider>
        <GridTerminal
          target="sfc_1"
          readOnly={false}
          focused={true}
          onAttachFiles={onAttachFiles}
          mux={fakeMux as unknown as GridTerminalMux}
        />
      </ThemeProvider>,
    );

    const sub = fakeMux.subscriptions[0];
    act(() => {
      sub.callbacks.onSubscribed?.({
        op: "subscribed",
        id: sub.handle.id,
        target: "sfc_1",
        priority: "high",
        effectiveMaxFps: 60,
        isOwner: true,
      });
    });

    const imeInput = screen.getByTestId("grid-ime-input");
    const pastedShot = new File(["img"], "clipboard.png", { type: "image/png" });

    // Pasting a screenshot/file invokes onAttachFiles instead of sending text bytes
    fireEvent.paste(imeInput, {
      clipboardData: {
        files: [pastedShot],
        items: [],
        getData: () => "clipboard.png",
      },
    });
    expect(onAttachFiles).toHaveBeenCalledTimes(1);
    expect(onAttachFiles).toHaveBeenCalledWith([pastedShot]);
    expect(sub.inputs.filter((i) => i.op === "inputPaste")).toHaveLength(0);

    // Pasting plain text without files still transmits to the terminal stream
    fireEvent.paste(imeInput, {
      clipboardData: {
        files: [],
        items: [],
        getData: (type: string) => (type === "text/plain" ? "echo hello" : ""),
      },
    });
    expect(onAttachFiles).toHaveBeenCalledTimes(1);
    expect(sub.inputs.filter((i) => i.op === "inputPaste")).toHaveLength(1);
  });
});
