import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { PlanIssue } from "@/api/client";
import {
  computeWheelZoomScale,
  DagCanvas,
  MAX_SCALE,
  MIN_SCALE,
  normalizeWheelDelta,
  zoomViewportAt,
} from "./dag-canvas";
import { computeDagLayout } from "./dag-layout";

function makeIssue(identifier: string, overrides: Partial<PlanIssue> = {}): PlanIssue {
  return {
    identifier,
    title: `Title ${identifier}`,
    url: `https://linear.app/shl/issue/${identifier}`,
    description: `Desc ${identifier}`,
    kind: "build",
    actor: "ai",
    repo: "hexokit",
    canonical_state: "Ready",
    bucket: "AI_READY",
    unlock_count: 0,
    reason: "",
    blocks: [],
    blocked_by: [],
    unmet_blockers: [],
    canceled_blockers: [],
    result: null,
    tabs: [],
    pr: null,
    ...overrides,
  };
}

function makeSampleLayout() {
  const issues: PlanIssue[] = [
    makeIssue("SHL-9", {
      title: "Multi-repo rollout container",
      canonical_state: "In Progress",
      bucket: "CONTAINER",
      has_sub_issues: true,
    }),
    makeIssue("SHL-10", {
      title: "Backend slice",
      parent_key: "SHL-9",
      canonical_state: "Done",
      bucket: "DONE",
    }),
    makeIssue("SHL-11", {
      title: "Frontend slice",
      parent_key: "SHL-9",
      canonical_state: "Ready",
      bucket: "AI_READY",
      blocked_by: ["SHL-10"],
    }),
  ];
  return computeDagLayout(issues, {
    authority: "build",
    merge_mode: "merge-auto",
    review_cap: 2,
  });
}

function parseCanvasTransform(el: HTMLElement): { x: number; y: number; scale: number } {
  const raw = el.style.transform;
  const match = raw.match(
    /translate\(([-\d.eE]+)px,\s*([-\d.eE]+)px\)\s*scale\(([-\d.eE]+)\)/,
  );
  if (!match) {
    throw new Error(`Unexpected canvas transform: ${raw}`);
  }
  return {
    x: Number(match[1]),
    y: Number(match[2]),
    scale: Number(match[3]),
  };
}

function mockViewportRect(vp: HTMLElement, rect: { left: number; top: number; width: number; height: number }) {
  Object.defineProperty(vp, "clientWidth", { configurable: true, value: rect.width });
  Object.defineProperty(vp, "clientHeight", { configurable: true, value: rect.height });
  vi.spyOn(vp, "getBoundingClientRect").mockReturnValue({
    x: rect.left,
    y: rect.top,
    left: rect.left,
    top: rect.top,
    width: rect.width,
    height: rect.height,
    right: rect.left + rect.width,
    bottom: rect.top + rect.height,
    toJSON: () => ({}),
  });
}

describe("DagCanvas zoom math helpers", () => {
  it("normalizes pixel, line, and page wheel deltaMode cleanly", () => {
    expect(normalizeWheelDelta(12, 0, 600)).toBe(12);
    expect(normalizeWheelDelta(3, 1, 600)).toBe(48);
    expect(normalizeWheelDelta(-1, 2, 600)).toBe(-600);
  });

  it("produces gentle, proportional, bounded exponential zoom steps", () => {
    // Small trackpad scroll tick (4px) changes scale by < 1%, far smaller than old 6% jump
    const smallScrollIn = computeWheelZoomScale(1, -4, false);
    expect(smallScrollIn).toBeGreaterThan(1);
    expect(smallScrollIn - 1).toBeLessThan(0.01);

    // Small trackpad pinch tick (4px, ctrlKey) changes scale gently (< 2%)
    const smallPinchIn = computeWheelZoomScale(1, -4, true);
    expect(smallPinchIn).toBeGreaterThan(1);
    expect(smallPinchIn - 1).toBeLessThan(0.02);

    // Huge single event clamps cleanly instead of rocketing across the full range
    const hugeOut = computeWheelZoomScale(1, 5000, false);
    const clampedOut = computeWheelZoomScale(1, 80, false);
    expect(hugeOut).toBeCloseTo(clampedOut, 10);
    expect(hugeOut).toBeGreaterThan(0.85);
  });

  it("preserves the exact world point under the anchor and stays drift-free at scale bounds", () => {
    const before = { scale: 0.9, x: 42, y: 18 };
    const anchorX = 310;
    const anchorY = 220;
    const worldX = (anchorX - before.x) / before.scale;
    const worldY = (anchorY - before.y) / before.scale;

    const after = zoomViewportAt(before, 1.25, anchorX, anchorY);
    expect((anchorX - after.x) / after.scale).toBeCloseTo(worldX, 8);
    expect((anchorY - after.y) / after.scale).toBeCloseTo(worldY, 8);

    const atMax = { scale: MAX_SCALE, x: -30, y: 15 };
    expect(zoomViewportAt(atMax, MAX_SCALE + 0.5, anchorX, anchorY)).toBe(atMax);

    const atMin = { scale: MIN_SCALE, x: 120, y: 40 };
    expect(zoomViewportAt(atMin, MIN_SCALE - 0.5, anchorX, anchorY)).toBe(atMin);
  });
});

describe("DagCanvas interactions", () => {
  afterEach(() => {
    cleanup();
  });

  it("pans on unmodified two-finger wheel scroll (deltaX + deltaY), prevents default, normalizes deltaMode, and emits pan", () => {
    const layout = makeSampleLayout();
    const onViewportChange = vi.fn();
    render(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="ALL"
        onSelectIssue={vi.fn()}
        onViewportChange={onViewportChange}
      />,
    );

    const vp = screen.getByTestId("dag-viewport");
    const canvas = screen.getByTestId("dag-canvas");
    mockViewportRect(vp, { left: 100, top: 50, width: 800, height: 600 });

    const before = parseCanvasTransform(canvas);

    // Diagonal two-finger trackpad scroll pans by -deltaX / -deltaY without zooming
    const diagEvent = new WheelEvent("wheel", {
      deltaX: 24,
      deltaY: -18,
      deltaMode: 0,
      clientX: 400,
      clientY: 300,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      vp.dispatchEvent(diagEvent);
    });
    expect(diagEvent.defaultPrevented).toBe(true);

    const afterDiag = parseCanvasTransform(canvas);
    expect(afterDiag.scale).toBe(before.scale);
    expect(afterDiag.x).toBeCloseTo(before.x - 24, 5);
    expect(afterDiag.y).toBeCloseTo(before.y + 18, 5);
    expect(onViewportChange).toHaveBeenLastCalledWith(
      { scale: before.scale, x: before.x - 24, y: before.y + 18 },
      "pan",
    );

    // Pure horizontal two-finger swipe pans horizontally and prevents browser back/forward navigation
    const horizEvent = new WheelEvent("wheel", {
      deltaX: -35,
      deltaY: 0,
      deltaMode: 0,
      clientX: 400,
      clientY: 300,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      vp.dispatchEvent(horizEvent);
    });
    expect(horizEvent.defaultPrevented).toBe(true);

    const afterHoriz = parseCanvasTransform(canvas);
    expect(afterHoriz.scale).toBe(before.scale);
    expect(afterHoriz.x).toBeCloseTo(afterDiag.x + 35, 5);
    expect(afterHoriz.y).toBeCloseTo(afterDiag.y, 5);
    expect(onViewportChange).toHaveBeenLastCalledWith(
      { scale: before.scale, x: afterDiag.x + 35, y: afterDiag.y },
      "pan",
    );

    // Line mode (deltaMode = 1) normalizes both axes by LINE_HEIGHT_PX (16px)
    const lineEvent = new WheelEvent("wheel", {
      deltaX: 2,
      deltaY: 3,
      deltaMode: 1,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      vp.dispatchEvent(lineEvent);
    });
    expect(lineEvent.defaultPrevented).toBe(true);
    const afterLine = parseCanvasTransform(canvas);
    expect(afterLine.scale).toBe(before.scale);
    expect(afterLine.x).toBeCloseTo(afterHoriz.x - 32, 5);
    expect(afterLine.y).toBeCloseTo(afterHoriz.y - 48, 5);

    // Page mode (deltaMode = 2) normalizes X by viewport width (800) and Y by viewport height (600)
    const pageEvent = new WheelEvent("wheel", {
      deltaX: -0.25,
      deltaY: 0.5,
      deltaMode: 2,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      vp.dispatchEvent(pageEvent);
    });
    expect(pageEvent.defaultPrevented).toBe(true);
    const afterPage = parseCanvasTransform(canvas);
    expect(afterPage.scale).toBe(before.scale);
    expect(afterPage.x).toBeCloseTo(afterLine.x + 200, 5);
    expect(afterPage.y).toBeCloseTo(afterLine.y - 300, 5);

    // Zero-delta wheel event is a no-op
    onViewportChange.mockClear();
    const zeroEvent = new WheelEvent("wheel", {
      deltaX: 0,
      deltaY: 0,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      vp.dispatchEvent(zeroEvent);
    });
    expect(zeroEvent.defaultPrevented).toBe(false);
    expect(onViewportChange).not.toHaveBeenCalled();
    expect(parseCanvasTransform(canvas)).toEqual(afterPage);
  });

  it("zooms around the mouse cursor on pinch (ctrlKey) and modifier (metaKey) wheel events", () => {
    const layout = makeSampleLayout();
    const onViewportChange = vi.fn();
    render(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="ALL"
        onSelectIssue={vi.fn()}
        onViewportChange={onViewportChange}
      />,
    );

    const vp = screen.getByTestId("dag-viewport");
    const canvas = screen.getByTestId("dag-canvas");
    mockViewportRect(vp, { left: 100, top: 50, width: 800, height: 600 });

    const before = parseCanvasTransform(canvas);
    const clientX = 100 + 520;
    const clientY = 50 + 340;
    const mx = clientX - 100;
    const my = clientY - 50;
    const worldBeforeX = (mx - before.x) / before.scale;
    const worldBeforeY = (my - before.y) / before.scale;

    // Small trackpad pinch-in tick (ctrlKey: true, deltaY = -4)
    const smallPinch = new WheelEvent("wheel", {
      deltaY: -4,
      deltaMode: 0,
      ctrlKey: true,
      clientX,
      clientY,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      vp.dispatchEvent(smallPinch);
    });
    expect(smallPinch.defaultPrevented).toBe(true);

    const afterSmallPinch = parseCanvasTransform(canvas);
    expect(afterSmallPinch.scale).toBeGreaterThan(before.scale);
    expect(afterSmallPinch.scale - before.scale).toBeLessThan(0.02);
    expect((mx - afterSmallPinch.x) / afterSmallPinch.scale).toBeCloseTo(worldBeforeX, 2);
    expect((my - afterSmallPinch.y) / afterSmallPinch.scale).toBeCloseTo(worldBeforeY, 2);
    expect(onViewportChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ scale: expect.closeTo(afterSmallPinch.scale, 4) }),
      "wheel",
    );

    // Stronger ctrlKey pinch-in keeps the same world point pinned
    const bigPinch = new WheelEvent("wheel", {
      deltaY: -80,
      deltaMode: 0,
      ctrlKey: true,
      clientX,
      clientY,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      vp.dispatchEvent(bigPinch);
    });
    expect(bigPinch.defaultPrevented).toBe(true);

    const afterBigPinch = parseCanvasTransform(canvas);
    expect(afterBigPinch.scale).toBeGreaterThan(afterSmallPinch.scale);
    expect(afterBigPinch.x).not.toBeCloseTo(before.x, 1);
    expect((mx - afterBigPinch.x) / afterBigPinch.scale).toBeCloseTo(worldBeforeX, 2);
    expect((my - afterBigPinch.y) / afterBigPinch.scale).toBeCloseTo(worldBeforeY, 2);

    // metaKey (Cmd+wheel) zooms out around the cursor and emits reason="wheel"
    const metaZoomOut = new WheelEvent("wheel", {
      deltaY: 40,
      deltaMode: 0,
      metaKey: true,
      clientX,
      clientY,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      vp.dispatchEvent(metaZoomOut);
    });
    expect(metaZoomOut.defaultPrevented).toBe(true);

    const afterMeta = parseCanvasTransform(canvas);
    expect(afterMeta.scale).toBeLessThan(afterBigPinch.scale);
    expect((mx - afterMeta.x) / afterMeta.scale).toBeCloseTo(worldBeforeX, 2);
    expect((my - afterMeta.y) / afterMeta.scale).toBeCloseTo(worldBeforeY, 2);
    expect(onViewportChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ scale: expect.closeTo(afterMeta.scale, 4) }),
      "wheel",
    );

    // ctrlKey with deltaY === 0 still prevents browser zoom without mutating state
    onViewportChange.mockClear();
    const zeroPinch = new WheelEvent("wheel", {
      deltaX: 10,
      deltaY: 0,
      ctrlKey: true,
      clientX,
      clientY,
      bubbles: true,
      cancelable: true,
    });
    act(() => {
      vp.dispatchEvent(zeroPinch);
    });
    expect(zeroPinch.defaultPrevented).toBe(true);
    expect(onViewportChange).not.toHaveBeenCalled();
    expect(parseCanvasTransform(canvas)).toEqual(afterMeta);
  });

  it("zooms around the cursor on Safari gesturestart/gesturechange/gestureend events", () => {
    const layout = makeSampleLayout();
    const onViewportChange = vi.fn();
    render(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="ALL"
        onSelectIssue={vi.fn()}
        onViewportChange={onViewportChange}
      />,
    );

    const vp = screen.getByTestId("dag-viewport");
    const canvas = screen.getByTestId("dag-canvas");
    mockViewportRect(vp, { left: 100, top: 50, width: 800, height: 600 });

    const before = parseCanvasTransform(canvas);
    const clientX = 100 + 480;
    const clientY = 50 + 300;
    const mx = clientX - 100;
    const my = clientY - 50;
    const worldBeforeX = (mx - before.x) / before.scale;
    const worldBeforeY = (my - before.y) / before.scale;

    const startEvent = new Event("gesturestart", { bubbles: true, cancelable: true });
    Object.assign(startEvent, { scale: 1, clientX, clientY });
    act(() => {
      vp.dispatchEvent(startEvent);
    });
    expect(startEvent.defaultPrevented).toBe(true);

    const changeEvent = new Event("gesturechange", { bubbles: true, cancelable: true });
    Object.assign(changeEvent, { scale: 1.25, clientX, clientY });
    act(() => {
      vp.dispatchEvent(changeEvent);
    });
    expect(changeEvent.defaultPrevented).toBe(true);

    const afterGesture = parseCanvasTransform(canvas);
    expect(afterGesture.scale).toBeCloseTo(Math.min(MAX_SCALE, before.scale * 1.25), 5);
    expect((mx - afterGesture.x) / afterGesture.scale).toBeCloseTo(worldBeforeX, 2);
    expect((my - afterGesture.y) / afterGesture.scale).toBeCloseTo(worldBeforeY, 2);
    expect(onViewportChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ scale: expect.closeTo(afterGesture.scale, 4) }),
      "wheel",
    );

    const endEvent = new Event("gestureend", { bubbles: true, cancelable: true });
    act(() => {
      vp.dispatchEvent(endEvent);
    });
    expect(endEvent.defaultPrevented).toBe(true);
  });

  it("anchors + and - zoom buttons at the viewport center", () => {
    const layout = makeSampleLayout();
    render(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="ALL"
        onSelectIssue={vi.fn()}
      />,
    );

    const vp = screen.getByTestId("dag-viewport");
    const canvas = screen.getByTestId("dag-canvas");
    mockViewportRect(vp, { left: 0, top: 0, width: 800, height: 600 });

    const before = parseCanvasTransform(canvas);
    const cx = 400;
    const cy = 300;
    const worldCenterX = (cx - before.x) / before.scale;
    const worldCenterY = (cy - before.y) / before.scale;

    fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));
    const afterIn = parseCanvasTransform(canvas);
    expect(afterIn.scale).toBeGreaterThan(before.scale);
    expect((cx - afterIn.x) / afterIn.scale).toBeCloseTo(worldCenterX, 5);
    expect((cy - afterIn.y) / afterIn.scale).toBeCloseTo(worldCenterY, 5);

    fireEvent.click(screen.getByRole("button", { name: "Zoom out" }));
    const afterOut = parseCanvasTransform(canvas);
    expect(afterOut.scale).toBeCloseTo(before.scale, 5);
    expect((cx - afterOut.x) / afterOut.scale).toBeCloseTo(worldCenterX, 5);
    expect((cy - afterOut.y) / afterOut.scale).toBeCloseTo(worldCenterY, 5);
  });

  it("allows dragging from container body without selecting it, and restricts selection to the container title bar", () => {
    const layout = makeSampleLayout();
    const onSelectIssue = vi.fn();
    render(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="ALL"
        onSelectIssue={onSelectIssue}
      />,
    );

    const vp = screen.getByTestId("dag-viewport");
    const canvas = screen.getByTestId("dag-canvas");
    const frame = screen.getByTestId("container-frame-SHL-9");
    const header = screen.getByTestId("container-header-SHL-9");

    // Outer frame is non-interactive for pointer drag; header bar carries button semantics
    expect(frame).toHaveClass("pointer-events-none");
    expect(frame).not.toHaveAttribute("data-dag-interactive");
    expect(frame).not.toHaveAttribute("role", "button");
    expect(header).toHaveClass("pointer-events-auto", "cursor-pointer");
    expect(header).toHaveAttribute("data-dag-interactive", "true");
    expect(header).toHaveAttribute("role", "button");
    expect(header).toHaveAttribute("tabindex", "0");

    // Pointer-down and drag originating from the container frame body pans the canvas and never selects
    const before = parseCanvasTransform(canvas);
    fireEvent.pointerDown(frame, { button: 0, clientX: 200, clientY: 200 });
    fireEvent.pointerMove(vp, { clientX: 280, clientY: 245 });
    fireEvent.pointerUp(vp, { clientX: 280, clientY: 245 });
    fireEvent.click(frame);

    const afterPan = parseCanvasTransform(canvas);
    expect(afterPan.x).toBeCloseTo(before.x + 80, 5);
    expect(afterPan.y).toBeCloseTo(before.y + 45, 5);
    expect(onSelectIssue).not.toHaveBeenCalled();

    // Non-primary button does not start a drag
    fireEvent.pointerDown(vp, { button: 2, clientX: 300, clientY: 300 });
    fireEvent.pointerMove(vp, { clientX: 360, clientY: 360 });
    fireEvent.pointerUp(vp, { clientX: 360, clientY: 360 });
    expect(parseCanvasTransform(canvas)).toEqual(afterPan);

    // Dragging on the container header does NOT pan; clicking or Enter/Space selects SHL-9
    fireEvent.pointerDown(header, { button: 0, clientX: 200, clientY: 100 });
    fireEvent.pointerMove(vp, { clientX: 260, clientY: 150 });
    fireEvent.pointerUp(vp, { clientX: 260, clientY: 150 });
    expect(parseCanvasTransform(canvas)).toEqual(afterPan);

    fireEvent.click(header);
    expect(onSelectIssue).toHaveBeenCalledTimes(1);
    expect(onSelectIssue).toHaveBeenLastCalledWith("SHL-9");

    fireEvent.keyDown(header, { key: "Enter" });
    expect(onSelectIssue).toHaveBeenCalledTimes(2);
    fireEvent.keyDown(header, { key: " " });
    expect(onSelectIssue).toHaveBeenCalledTimes(3);
  });

  it("renders Milestones, collapse toggle, bundled ×N edges, Superseded badge, and clickable minimap panning", () => {
    const milestones = [
      { id: "ms-0", name: "M0 · Core", sort_order: 1 },
      { id: "ms-1", name: "M1 · UI", sort_order: 2 },
    ];
    const issues: PlanIssue[] = [
      makeIssue("SHL-1", { milestone_id: "ms-0", canonical_state: "Done", bucket: "DONE" }),
      makeIssue("SHL-2", { milestone_id: "ms-0", canonical_state: "Done", bucket: "DONE" }),
      makeIssue("SHL-3", {
        milestone_id: "ms-1",
        blocked_by: ["SHL-1", "SHL-2"],
        canonical_state: "Ready",
        bucket: "AI_READY",
      }),
      makeIssue("SHL-4", {
        milestone_id: "ms-1",
        canonical_state: "Canceled",
        bucket: "CANCELED",
        superseded_by: "SHL-250",
      }),
    ];

    const layout = computeDagLayout(issues, undefined, {
      milestones,
      collapsedMilestoneIds: new Set(["ms-0"]),
    });
    const onToggleMilestone = vi.fn();
    const onViewportChange = vi.fn();

    render(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="ALL"
        onSelectIssue={vi.fn()}
        onToggleMilestone={onToggleMilestone}
        onViewportChange={onViewportChange}
      />,
    );

    // Collapsed milestone summary card and toggle button
    expect(screen.getByTestId("milestone-card-ms-0")).toBeInTheDocument();
    expect(screen.getByTestId("milestone-frame-ms-1")).toBeInTheDocument();
    expect(screen.getByTestId("dag-edge-bundle-__ms__:ms-0->SHL-3")).toHaveTextContent("×2");
    expect(screen.getByTestId("dag-superseded-badge-SHL-4")).toHaveTextContent("Superseded → SHL-250");

    fireEvent.click(screen.getByTestId("milestone-toggle-ms-0"));
    expect(onToggleMilestone).toHaveBeenCalledWith("ms-0");

    // Clickable minimap pans viewport and notifies onViewportChange(..., "pan")
    const vp = screen.getByTestId("dag-viewport");
    const canvas = screen.getByTestId("dag-canvas");
    const minimapSvg = screen.getByTestId("dag-minimap-svg");
    mockViewportRect(vp, { left: 0, top: 0, width: 800, height: 600 });
    vi.spyOn(minimapSvg, "getBoundingClientRect").mockReturnValue({
      x: 650,
      y: 500,
      left: 650,
      top: 500,
      width: 124,
      height: 68,
      right: 774,
      bottom: 568,
      toJSON: () => ({}),
    });

    const before = parseCanvasTransform(canvas);
    fireEvent.pointerDown(minimapSvg, { button: 0, clientX: 760, clientY: 550 });
    fireEvent.pointerUp(minimapSvg, { clientX: 760, clientY: 550 });
    const after = parseCanvasTransform(canvas);
    expect(after.x).not.toBe(before.x);
    expect(onViewportChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ x: after.x, y: after.y, scale: after.scale }),
      "pan",
    );
  });

  it("hydrates persisted initialViewport without auto-fit overwrite and emits onViewportChange for pan, zoomCommand, and Fit", () => {
    const layout = makeSampleLayout();
    const onViewportChange = vi.fn();
    const { rerender } = render(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="ALL"
        onSelectIssue={vi.fn()}
        initialViewport={{ x: 145, y: -35, scale: 1.25 }}
        onViewportChange={onViewportChange}
      />,
    );

    const vp = screen.getByTestId("dag-viewport");
    const canvas = screen.getByTestId("dag-canvas");
    mockViewportRect(vp, { left: 0, top: 0, width: 800, height: 600 });

    // Initial hydration preserves exact persisted transform without calling onViewportChange
    expect(parseCanvasTransform(canvas)).toEqual({ x: 145, y: -35, scale: 1.25 });
    expect(screen.getByTestId("dag-zoom-pct")).toHaveTextContent("125%");
    expect(onViewportChange).not.toHaveBeenCalled();

    // Panning emits reason="pan"
    fireEvent.pointerDown(vp, { button: 0, clientX: 100, clientY: 100 });
    fireEvent.pointerMove(vp, { clientX: 140, clientY: 120 });
    fireEvent.pointerUp(vp, { clientX: 140, clientY: 120 });
    expect(onViewportChange).toHaveBeenLastCalledWith(
      { x: 185, y: -15, scale: 1.25 },
      "pan",
    );

    // External zoomCommand delta emits reason="zoom"
    rerender(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="ALL"
        onSelectIssue={vi.fn()}
        initialViewport={{ x: 145, y: -35, scale: 1.25 }}
        zoomCommand={{ id: 1, delta: 0.1 }}
        onViewportChange={onViewportChange}
      />,
    );
    expect(onViewportChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ scale: 1.35 }),
      "zoom",
    );

    // External zoomCommand fit emits reason="fit"
    rerender(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="ALL"
        onSelectIssue={vi.fn()}
        initialViewport={{ x: 145, y: -35, scale: 1.25 }}
        zoomCommand={{ id: 2, fit: true }}
        onViewportChange={onViewportChange}
      />,
    );
    expect(onViewportChange).toHaveBeenLastCalledWith(
      expect.objectContaining({ y: 6 }),
      "fit",
    );
  });

  it("keeps collapsed Milestone summary cards un-dimmed when filtering by AI_READY, WAITING_CAPACITY, or CANCELED", () => {
    const milestones = [
      { id: "ms-ready", name: "M0 · Ready", sort_order: 1 },
      { id: "ms-cap", name: "M1 · Capacity", sort_order: 2 },
      { id: "ms-can", name: "M2 · Canceled", sort_order: 3 },
    ];
    const issues: PlanIssue[] = [
      makeIssue("SHL-1", { milestone_id: "ms-ready", canonical_state: "Ready", bucket: "AI_READY" }),
      makeIssue("SHL-2", { milestone_id: "ms-cap", canonical_state: "Ready", bucket: "WAITING_CAPACITY" }),
      makeIssue("SHL-3", { milestone_id: "ms-can", canonical_state: "Canceled", bucket: "CANCELED" }),
    ];
    const layout = computeDagLayout(issues, undefined, {
      milestones,
      collapsedMilestoneIds: new Set(["ms-ready", "ms-cap", "ms-can"]),
    });

    const { rerender } = render(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="AI_READY"
        onSelectIssue={vi.fn()}
      />,
    );
    expect(screen.getByTestId("milestone-card-ms-ready")).toHaveClass("opacity-100");
    expect(screen.getByTestId("milestone-card-ms-cap")).toHaveClass("opacity-25");
    expect(screen.getByTestId("milestone-card-ms-can")).toHaveClass("opacity-25");

    rerender(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="WAITING_CAPACITY"
        onSelectIssue={vi.fn()}
      />,
    );
    expect(screen.getByTestId("milestone-card-ms-ready")).toHaveClass("opacity-25");
    expect(screen.getByTestId("milestone-card-ms-cap")).toHaveClass("opacity-100");
    expect(screen.getByTestId("milestone-card-ms-can")).toHaveClass("opacity-25");

    rerender(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="CANCELED"
        onSelectIssue={vi.fn()}
      />,
    );
    expect(screen.getByTestId("milestone-card-ms-ready")).toHaveClass("opacity-25");
    expect(screen.getByTestId("milestone-card-ms-cap")).toHaveClass("opacity-25");
    expect(screen.getByTestId("milestone-card-ms-can")).toHaveClass("opacity-100");
  });
});

describe("DagCanvas issue duration badges", () => {
  afterEach(() => {
    vi.useRealTimers();
    cleanup();
  });

  it("renders ticking elapsed for In Progress (started_at, dispatched_at fallback, retried), In Review, static took X for Done, and omits instant-Done / Backlog / Ready / Blocked / Canceled", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-30T12:00:00Z"));

    const issues: PlanIssue[] = [
      // In Progress with started_at (14m elapsed)
      makeIssue("SHL-10", {
        canonical_state: "In Progress",
        bucket: "AI_RUNNING",
        created_at: "2026-12-30T10:00:00Z",
        started_at: "2026-12-30T11:46:00Z",
        dispatched_at: "2026-12-30T11:46:00Z",
      }),
      // Retried / multi-attempt In Progress: total wall-clock elapsed uses started_at (2h 10m), not dispatched_at (5m)
      makeIssue("SHL-11", {
        canonical_state: "In Progress",
        bucket: "AI_RUNNING",
        created_at: "2026-12-30T09:00:00Z",
        started_at: "2026-12-30T09:50:00Z",
        dispatched_at: "2026-12-30T11:55:00Z",
      }),
      // In Progress without started_at: falls back to dispatched_at (45s)
      makeIssue("SHL-12", {
        canonical_state: "In Progress",
        bucket: "AI_RUNNING",
        dispatched_at: "2026-12-30T11:59:15Z",
      }),
      // In Review: continues showing elapsed since started_at (32m)
      makeIssue("SHL-13", {
        canonical_state: "In Review",
        bucket: "IN_REVIEW",
        started_at: "2026-12-30T11:28:00Z",
        updated_at: "2026-12-30T11:50:00Z",
      }),
      // Done with started_at & completed_at: took 23m
      makeIssue("SHL-14", {
        canonical_state: "Done",
        bucket: "DONE",
        created_at: "2026-12-30T08:00:00Z",
        started_at: "2026-12-30T10:00:00Z",
        completed_at: "2026-12-30T10:23:00Z",
      }),
      // Instant-Done (null started_at): MUST omit took X (never falls back to completed_at - created_at)
      makeIssue("SHL-15", {
        canonical_state: "Done",
        bucket: "DONE",
        created_at: "2026-12-30T08:00:00Z",
        completed_at: "2026-12-30T10:23:00Z",
      }),
      // Backlog / Ready / Blocked / Canceled: MUST omit duration badge
      makeIssue("SHL-16", {
        canonical_state: "Backlog",
        bucket: "BACKLOG",
        created_at: "2026-12-30T08:00:00Z",
      }),
      makeIssue("SHL-17", {
        canonical_state: "Ready",
        bucket: "AI_READY",
        created_at: "2026-12-30T08:00:00Z",
      }),
      makeIssue("SHL-18", {
        canonical_state: "Ready",
        bucket: "BLOCKED",
        created_at: "2026-12-30T08:00:00Z",
        blocked_by: ["SHL-10"],
        unmet_blockers: ["SHL-10"],
      }),
      makeIssue("SHL-19", {
        canonical_state: "Canceled",
        bucket: "CANCELED",
        created_at: "2026-12-30T08:00:00Z",
        started_at: "2026-12-30T09:00:00Z",
        completed_at: "2026-12-30T09:30:00Z",
      }),
    ];

    const layout = computeDagLayout(issues);
    render(
      <DagCanvas
        layout={layout}
        selectedKey={null}
        filterBucket="ALL"
        onSelectIssue={vi.fn()}
      />,
    );

    expect(screen.getByTestId("dag-duration-badge-SHL-10")).toHaveTextContent("14m");
    expect(screen.getByTestId("dag-duration-badge-SHL-11")).toHaveTextContent("2h 10m");
    expect(screen.getByTestId("dag-duration-badge-SHL-12")).toHaveTextContent("45s");
    expect(screen.getByTestId("dag-duration-badge-SHL-13")).toHaveTextContent("32m");
    expect(screen.getByTestId("dag-duration-badge-SHL-14")).toHaveTextContent("took 23m");

    expect(screen.queryByTestId("dag-duration-badge-SHL-15")).not.toBeInTheDocument();
    expect(screen.queryByTestId("dag-duration-badge-SHL-16")).not.toBeInTheDocument();
    expect(screen.queryByTestId("dag-duration-badge-SHL-17")).not.toBeInTheDocument();
    expect(screen.queryByTestId("dag-duration-badge-SHL-18")).not.toBeInTheDocument();
    expect(screen.queryByTestId("dag-duration-badge-SHL-19")).not.toBeInTheDocument();

    // Advance clock by 20s -> ticking badges update via useNow while static Done badge stays fixed.
    act(() => {
      vi.advanceTimersByTime(20_000);
    });
    expect(screen.getByTestId("dag-duration-badge-SHL-12")).toHaveTextContent("1m");
    expect(screen.getByTestId("dag-duration-badge-SHL-14")).toHaveTextContent("took 23m");
  });
});
