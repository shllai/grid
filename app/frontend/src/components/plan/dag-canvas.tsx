import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { PlanBucket } from "@/api/client";
import { controlClass } from "@/components/control";
import { formatPlanTabLabel } from "@/lib/plan-address";
import {
  type DagLayoutResult,
  milestoneSummaryTargetKey,
} from "./dag-layout";
import { BUCKET_META, describePRPill, KIND_BADGE_CLASS } from "./plan-buckets";
import { PlanCardDurationBadge } from "./plan-timing";

export const MIN_SCALE = 0.45;
export const MAX_SCALE = 1.5;

const DEFAULT_VIEWPORT_WIDTH = 760;
const DEFAULT_VIEWPORT_HEIGHT = 540;
const BUTTON_ZOOM_STEP = 0.1;
const DOM_DELTA_LINE = 1;
const DOM_DELTA_PAGE = 2;
const LINE_HEIGHT_PX = 16;
const MAX_WHEEL_DELTA_PX = 80;
const WHEEL_ZOOM_SENSITIVITY = 0.0012;
const PINCH_ZOOM_SENSITIVITY = 0.004;

export interface DagViewportTransform {
  scale: number;
  x: number;
  y: number;
}

export interface DagInitialViewport {
  x?: number;
  y?: number;
  scale?: number;
}

export type DagViewportChangeReason = "pan" | "wheel" | "zoom" | "fit";

export interface DagZoomCommand {
  id: number;
  delta?: number;
  fit?: boolean;
}

function resolveInitialViewport(
  initial?: DagInitialViewport,
): DagViewportTransform | null {
  if (!initial) return null;
  const hasScale =
    typeof initial.scale === "number" &&
    Number.isFinite(initial.scale) &&
    initial.scale > 0;
  const hasX = typeof initial.x === "number" && Number.isFinite(initial.x);
  const hasY = typeof initial.y === "number" && Number.isFinite(initial.y);
  if (!hasScale && !hasX && !hasY) return null;
  return {
    scale: clampScale(hasScale ? initial.scale! : 1),
    x: hasX ? initial.x! : 0,
    y: hasY ? initial.y! : 0,
  };
}

export function clampScale(scale: number): number {
  return Math.min(MAX_SCALE, Math.max(MIN_SCALE, scale));
}

export function normalizeWheelDelta(
  delta: number,
  deltaMode: number,
  pageSize: number = DEFAULT_VIEWPORT_HEIGHT,
): number {
  if (deltaMode === DOM_DELTA_LINE) {
    return delta * LINE_HEIGHT_PX;
  }
  if (deltaMode === DOM_DELTA_PAGE) {
    return delta * (pageSize > 0 ? pageSize : DEFAULT_VIEWPORT_HEIGHT);
  }
  return delta;
}

export function computeWheelZoomScale(
  currentScale: number,
  normalizedDeltaPx: number,
  isPinch: boolean,
): number {
  const clamped = Math.max(
    -MAX_WHEEL_DELTA_PX,
    Math.min(MAX_WHEEL_DELTA_PX, normalizedDeltaPx),
  );
  const sensitivity = isPinch ? PINCH_ZOOM_SENSITIVITY : WHEEL_ZOOM_SENSITIVITY;
  return clampScale(currentScale * Math.exp(-clamped * sensitivity));
}

export function zoomViewportAt(
  view: DagViewportTransform,
  targetScale: number,
  anchorX: number,
  anchorY: number,
): DagViewportTransform {
  const nextScale = clampScale(targetScale);
  if (nextScale === view.scale) return view;
  const worldX = (anchorX - view.x) / view.scale;
  const worldY = (anchorY - view.y) / view.scale;
  return {
    scale: nextScale,
    x: anchorX - worldX * nextScale,
    y: anchorY - worldY * nextScale,
  };
}

export function DagCanvas({
  layout,
  selectedKey,
  filterBucket,
  onSelectIssue,
  onToggleMilestone,
  fitSignal = 0,
  hiddenCanceledCount = 0,
  initialViewport,
  zoomCommand = null,
  onViewportChange,
  compact = false,
}: {
  layout: DagLayoutResult;
  selectedKey: string | null;
  filterBucket: PlanBucket | "ALL";
  onSelectIssue: (key: string) => void;
  onToggleMilestone?: (milestoneId: string) => void;
  fitSignal?: number;
  hiddenCanceledCount?: number;
  initialViewport?: DagInitialViewport;
  zoomCommand?: DagZoomCommand | null;
  onViewportChange?: (next: DagViewportTransform, reason: DagViewportChangeReason) => void;
  compact?: boolean;
}) {
  const viewportRef = useRef<HTMLDivElement>(null);
  const hydratedInitial = useMemo(
    () => resolveInitialViewport(initialViewport),
    // Hydrate from mount-time persisted viewport; subsequent changes flow via view state / zoomCommand.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [],
  );
  const [view, setView] = useState<DagViewportTransform>(
    () => hydratedInitial ?? { scale: 1, x: 0, y: 0 },
  );
  const viewRef = useRef<DagViewportTransform>(view);
  viewRef.current = view;
  const onViewportChangeRef = useRef(onViewportChange);
  onViewportChangeRef.current = onViewportChange;
  const dragRef = useRef<{ active: boolean; sx: number; sy: number; px: number; py: number }>({
    active: false,
    sx: 0,
    sy: 0,
    px: 0,
    py: 0,
  });
  const didInitialFitRef = useRef(hydratedInitial !== null);

  const fitDag = useCallback(
    (notify: boolean = true) => {
      const vp = viewportRef.current;
      const w = vp?.clientWidth || DEFAULT_VIEWPORT_WIDTH;
      const h = vp?.clientHeight || DEFAULT_VIEWPORT_HEIGHT;
      const gw = Math.max(layout.width, 320);
      const gh = Math.max(layout.height, 260);
      const nextScale = Number(
        Math.min(1, Math.max(0.55, Math.min((w - 20) / gw, (h - 32) / gh))).toFixed(2),
      );
      const nextX = Math.max(6, Math.round((w - gw * nextScale) / 2));
      const next: DagViewportTransform = { scale: nextScale, x: nextX, y: 6 };
      viewRef.current = next;
      setView(next);
      if (notify) {
        onViewportChangeRef.current?.(next, "fit");
      }
    },
    [layout.height, layout.width],
  );

  const zoomByButton = useCallback((delta: number) => {
    const vp = viewportRef.current;
    const rect = vp?.getBoundingClientRect();
    const width = rect && rect.width > 0 ? rect.width : vp?.clientWidth || DEFAULT_VIEWPORT_WIDTH;
    const height =
      rect && rect.height > 0 ? rect.height : vp?.clientHeight || DEFAULT_VIEWPORT_HEIGHT;
    const cx = width / 2;
    const cy = height / 2;
    const prev = viewRef.current;
    const next = zoomViewportAt(prev, Number((prev.scale + delta).toFixed(2)), cx, cy);
    if (next !== prev) {
      viewRef.current = next;
      setView(next);
      onViewportChangeRef.current?.(next, "zoom");
    }
  }, []);

  useEffect(() => {
    if (layout.width <= 0) return;
    if (!didInitialFitRef.current) {
      didInitialFitRef.current = true;
      fitDag(false);
    }
  }, [fitDag, layout.width]);

  const lastFitSignalRef = useRef(fitSignal);
  useEffect(() => {
    if (fitSignal > 0 && fitSignal !== lastFitSignalRef.current && layout.width > 0) {
      lastFitSignalRef.current = fitSignal;
      fitDag(true);
    }
  }, [fitDag, fitSignal, layout.width]);

  const lastZoomCommandIdRef = useRef<number>(0);
  useEffect(() => {
    if (!zoomCommand || zoomCommand.id === lastZoomCommandIdRef.current) return;
    lastZoomCommandIdRef.current = zoomCommand.id;
    if (zoomCommand.fit) {
      if (layout.width > 0) fitDag(true);
      return;
    }
    if (typeof zoomCommand.delta === "number") {
      zoomByButton(zoomCommand.delta);
    }
  }, [fitDag, layout.width, zoomByButton, zoomCommand]);

  // Native non-passive listeners so preventDefault() blocks browser scroll,
  // horizontal swipe back/forward navigation, and native page pinch-zoom.
  useEffect(() => {
    const vp = viewportRef.current;
    if (!vp) return;

    const onWheel = (e: WheelEvent) => {
      const rect = vp.getBoundingClientRect();
      const pageWidth =
        rect.width > 0 ? rect.width : vp.clientWidth || DEFAULT_VIEWPORT_WIDTH;
      const pageHeight =
        rect.height > 0 ? rect.height : vp.clientHeight || DEFAULT_VIEWPORT_HEIGHT;

      if (e.ctrlKey || e.metaKey) {
        const normalizedDeltaY = normalizeWheelDelta(e.deltaY, e.deltaMode, pageHeight);
        e.preventDefault();
        if (normalizedDeltaY === 0) return;

        const mx = e.clientX - rect.left;
        const my = e.clientY - rect.top;
        const prev = viewRef.current;
        const nextScale = computeWheelZoomScale(prev.scale, normalizedDeltaY, true);
        const next = zoomViewportAt(prev, nextScale, mx, my);
        if (next !== prev) {
          viewRef.current = next;
          setView(next);
          onViewportChangeRef.current?.(next, "wheel");
        }
        return;
      }

      const normalizedDeltaX = normalizeWheelDelta(e.deltaX, e.deltaMode, pageWidth);
      const normalizedDeltaY = normalizeWheelDelta(e.deltaY, e.deltaMode, pageHeight);
      if (normalizedDeltaX === 0 && normalizedDeltaY === 0) return;

      e.preventDefault();
      const prev = viewRef.current;
      const next: DagViewportTransform = {
        scale: prev.scale,
        x: prev.x - normalizedDeltaX,
        y: prev.y - normalizedDeltaY,
      };
      viewRef.current = next;
      setView(next);
      onViewportChangeRef.current?.(next, "pan");
    };

    // Safari reports trackpad pinch via non-standard gesture* events carrying
    // a cumulative `scale` from gesturestart (Chromium/Electron/Firefox never
    // emit these and use `wheel` with `ctrlKey: true` above).
    let gestureBaseScale: number | null = null;

    const onGestureStart = (rawEvent: Event) => {
      rawEvent.preventDefault();
      gestureBaseScale = viewRef.current.scale;
    };

    const onGestureChange = (rawEvent: Event) => {
      rawEvent.preventDefault();
      const ge = rawEvent as Event & { scale?: number; clientX?: number; clientY?: number };
      if (typeof ge.scale !== "number" || !Number.isFinite(ge.scale) || ge.scale <= 0) {
        return;
      }
      const baseScale = gestureBaseScale ?? viewRef.current.scale;
      const rect = vp.getBoundingClientRect();
      const width = rect.width > 0 ? rect.width : vp.clientWidth || DEFAULT_VIEWPORT_WIDTH;
      const height = rect.height > 0 ? rect.height : vp.clientHeight || DEFAULT_VIEWPORT_HEIGHT;
      const mx =
        typeof ge.clientX === "number" && Number.isFinite(ge.clientX)
          ? ge.clientX - rect.left
          : width / 2;
      const my =
        typeof ge.clientY === "number" && Number.isFinite(ge.clientY)
          ? ge.clientY - rect.top
          : height / 2;
      const prev = viewRef.current;
      const next = zoomViewportAt(prev, baseScale * ge.scale, mx, my);
      if (next !== prev) {
        viewRef.current = next;
        setView(next);
        onViewportChangeRef.current?.(next, "wheel");
      }
    };

    const onGestureEnd = (rawEvent: Event) => {
      rawEvent.preventDefault();
      gestureBaseScale = null;
    };

    vp.addEventListener("wheel", onWheel, { passive: false });
    vp.addEventListener("gesturestart", onGestureStart, { passive: false });
    vp.addEventListener("gesturechange", onGestureChange, { passive: false });
    vp.addEventListener("gestureend", onGestureEnd, { passive: false });
    return () => {
      vp.removeEventListener("wheel", onWheel);
      vp.removeEventListener("gesturestart", onGestureStart);
      vp.removeEventListener("gesturechange", onGestureChange);
      vp.removeEventListener("gestureend", onGestureEnd);
    };
  }, []);

  const visibleKeys = useMemo(() => {
    const vis = new Set<string>();
    for (const node of layout.nodes) {
      if (filterBucket === "ALL" || node.bucket === filterBucket) {
        vis.add(node.issue.identifier);
        if (node.parentKey) vis.add(node.parentKey);
        if (node.milestoneId) vis.add(milestoneSummaryTargetKey(node.milestoneId));
      }
    }
    for (const cont of layout.containers) {
      if (filterBucket === "ALL" || cont.bucket === filterBucket) {
        vis.add(cont.issue.identifier);
        if (cont.milestoneId) vis.add(milestoneSummaryTargetKey(cont.milestoneId));
      }
    }
    for (const ms of layout.milestones) {
      if (ms.collapsed) {
        if (filterBucket === "ALL") {
          vis.add(milestoneSummaryTargetKey(ms.id));
        } else if (
          (filterBucket === "DONE" && ms.progress.doneCount > 0) ||
          (filterBucket === "AI_READY" && ms.progress.readyCount > 0) ||
          (filterBucket === "AI_RUNNING" && ms.progress.runningCount > 0) ||
          (filterBucket === "IN_REVIEW" && ms.progress.inReviewCount > 0) ||
          (filterBucket === "WAITING_CAPACITY" && ms.progress.waitingCapacityCount > 0) ||
          (filterBucket === "HITL_ACTIONABLE" && ms.progress.needsYouCount > 0) ||
          (filterBucket === "BACKLOG" && ms.progress.backlogCount > 0) ||
          (filterBucket === "BLOCKED" && ms.progress.blockedCount > 0) ||
          (filterBucket === "CANCELED" && ms.progress.canceledCount > 0)
        ) {
          vis.add(milestoneSummaryTargetKey(ms.id));
        }
      }
    }
    return vis;
  }, [filterBucket, layout.containers, layout.milestones, layout.nodes]);

  const minimapRef = useRef<SVGSVGElement | null>(null);
  const minimapDragRef = useRef(false);

  const panToMinimapClientPoint = useCallback(
    (clientX: number, clientY: number) => {
      const svg = minimapRef.current;
      const vp = viewportRef.current;
      if (!svg || layout.width <= 0 || layout.height <= 0) return;
      const svgRect = svg.getBoundingClientRect();
      if (svgRect.width <= 0 || svgRect.height <= 0) return;
      const nx = Math.min(1, Math.max(0, (clientX - svgRect.left) / svgRect.width));
      const ny = Math.min(1, Math.max(0, (clientY - svgRect.top) / svgRect.height));
      const worldX = nx * layout.width;
      const worldY = ny * layout.height;
      const vpW = vp?.clientWidth || DEFAULT_VIEWPORT_WIDTH;
      const vpH = vp?.clientHeight || DEFAULT_VIEWPORT_HEIGHT;
      const cur = viewRef.current;
      const next: DagViewportTransform = {
        scale: cur.scale,
        x: Math.round(vpW / 2 - worldX * cur.scale),
        y: Math.round(vpH / 2 - worldY * cur.scale),
      };
      viewRef.current = next;
      setView(next);
      onViewportChangeRef.current?.(next, "pan");
    },
    [layout.height, layout.width],
  );

  const handlePointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    const target = e.target instanceof Element ? e.target : null;
    if (target?.closest("[data-dag-interactive]")) return;
    dragRef.current = {
      active: true,
      sx: e.clientX,
      sy: e.clientY,
      px: view.x,
      py: view.y,
    };
  };

  const handlePointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    if (!dragRef.current.active) return;
    const nextX = dragRef.current.px + (e.clientX - dragRef.current.sx);
    const nextY = dragRef.current.py + (e.clientY - dragRef.current.sy);
    const next: DagViewportTransform = { ...viewRef.current, x: nextX, y: nextY };
    viewRef.current = next;
    setView(next);
    onViewportChangeRef.current?.(next, "pan");
  };

  const stopDrag = () => {
    dragRef.current.active = false;
  };

  return (
    <div
      ref={viewportRef}
      data-testid="dag-viewport"
      onPointerDown={handlePointerDown}
      onPointerMove={handlePointerMove}
      onPointerUp={stopDrag}
      onPointerCancel={stopDrag}
      onPointerLeave={stopDrag}
      className={`relative ${compact ? "min-h-[200px]" : "min-h-[520px]"} flex-1 cursor-grab select-none overflow-hidden overscroll-none bg-bg-primary active:cursor-grabbing`}
      style={{
        backgroundImage:
          "radial-gradient(circle at 1px 1px, color-mix(in srgb, var(--color-border) 42%, transparent) 1px, transparent 0)",
        backgroundSize: "20px 20px",
      }}
    >
      {layout.nodes.length === 0 &&
      layout.containers.length === 0 &&
      layout.milestones.length === 0 ? (
        <div className="flex h-full min-h-[420px] items-center justify-center p-6 text-xs text-text-secondary">
          {hiddenCanceledCount > 0
            ? "All issues in this plan are canceled. Enable Show canceled to view them."
            : "No issues found in this plan."}
        </div>
      ) : (
        <div
          data-testid="dag-canvas"
          className="absolute left-0 top-0 origin-top-left"
          style={{
            width: `${layout.width}px`,
            height: `${layout.height}px`,
            transform: `translate(${view.x}px, ${view.y}px) scale(${view.scale})`,
          }}
        >
          {/* Wave column headers */}
          {layout.waves.map((col) => (
            <div
              key={col.wave}
              className="absolute top-2.5 font-mono text-[10px] font-bold uppercase tracking-wider text-text-secondary"
              style={{ left: `${col.x}px` }}
            >
              Wave {col.wave}
            </div>
          ))}

          {/* Native Linear Milestones (expanded frames + collapsed summary cards) */}
          {layout.milestones.map((ms) => {
            const msTargetKey = milestoneSummaryTargetKey(ms.id);
            const allDone =
              ms.progress.totalCount > 0 &&
              ms.progress.doneCount === ms.progress.totalCount;
            const dimmed = filterBucket !== "ALL" && !visibleKeys.has(msTargetKey);
            const pct =
              ms.progress.totalCount > 0
                ? Math.round((ms.progress.doneCount / ms.progress.totalCount) * 100)
                : 0;

            if (ms.collapsed) {
              return (
                <div
                  key={ms.id}
                  data-testid={`milestone-card-${ms.id}`}
                  data-milestone-collapsed="true"
                  data-dag-interactive="true"
                  className={`absolute z-[2] flex flex-col justify-between rounded-[10px] border border-border bg-bg-card/95 px-3 py-2 shadow-xs transition-all hover:border-accent ${
                    allDone ? "border-accent-green/50" : ""
                  } ${dimmed ? "opacity-25" : "opacity-100"}`}
                  style={{
                    left: `${ms.x}px`,
                    top: `${ms.y}px`,
                    width: `${ms.width}px`,
                    height: `${ms.height}px`,
                  }}
                >
                  <div className="flex items-center gap-2 font-mono">
                    <button
                      type="button"
                      data-dag-interactive="true"
                      data-testid={`milestone-toggle-${ms.id}`}
                      aria-expanded={false}
                      aria-label={`Expand milestone ${ms.name}`}
                      onClick={(e) => {
                        e.stopPropagation();
                        onToggleMilestone?.(ms.id);
                      }}
                      className="inline-flex h-5 w-5 items-center justify-center rounded border border-border bg-bg-primary text-[10px] text-text-secondary hover:border-accent hover:text-text-primary shrink-0"
                    >
                      ▸
                    </button>
                    <span className="truncate text-[11.5px] font-bold text-text-primary">
                      {ms.name}
                    </span>
                    <span className="ml-auto shrink-0 font-mono text-[10px] text-text-secondary tabular-nums">
                      {ms.progress.doneCount}/{ms.progress.totalCount}
                      {allDone ? " ✓" : ""}
                    </span>
                  </div>

                  <div className="h-[3px] w-full overflow-hidden rounded-sm bg-bg-inset">
                    <div
                      className={`h-full transition-all ${
                        allDone ? "bg-accent-green" : "bg-accent"
                      }`}
                      style={{ width: `${pct}%` }}
                    />
                  </div>

                  <div className="flex items-center gap-1.5 font-mono text-[9.5px] text-text-secondary">
                    <span className="rounded border border-border bg-bg-inset px-1 py-0.5 text-[9px] uppercase">
                      Collapsed
                    </span>
                    {(ms.incomingBlockerCount ?? 0) > 0 && (
                      <span
                        data-testid={`milestone-in-count-${ms.id}`}
                        className="rounded border border-border bg-bg-primary px-1 py-0.5 text-[9px]"
                      >
                        ← {ms.incomingBlockerCount}
                      </span>
                    )}
                    {(ms.outgoingBlockedCount ?? 0) > 0 && (
                      <span
                        data-testid={`milestone-out-count-${ms.id}`}
                        className="rounded border border-border bg-bg-primary px-1 py-0.5 text-[9px]"
                      >
                        {ms.outgoingBlockedCount} →
                      </span>
                    )}
                    {ms.progress.needsYouCount > 0 && (
                      <span className="ml-auto text-signal-yellow">
                        {ms.progress.needsYouCount} needs you
                      </span>
                    )}
                    {ms.progress.runningCount > 0 && ms.progress.needsYouCount === 0 && (
                      <span className="ml-auto text-accent">
                        {ms.progress.runningCount} running
                      </span>
                    )}
                  </div>
                </div>
              );
            }

            return (
              <div
                key={ms.id}
                data-testid={`milestone-frame-${ms.id}`}
                data-milestone-collapsed="false"
                className={`pointer-events-none absolute z-0 rounded-[12px] border border-border/80 transition-opacity ${
                  allDone ? "border-accent-green/45" : ""
                } ${dimmed ? "opacity-25" : "opacity-100"}`}
                style={{
                  left: `${ms.x}px`,
                  top: `${ms.y}px`,
                  width: `${ms.width}px`,
                  height: `${ms.height}px`,
                  background: "color-mix(in srgb, var(--color-bg-card) 45%, transparent)",
                }}
              >
                <div className="pointer-events-auto flex items-center gap-2 rounded-t-[11px] border-b border-border/70 bg-bg-card/85 px-3 py-2 font-mono">
                  {onToggleMilestone && (
                    <button
                      type="button"
                      data-dag-interactive="true"
                      data-testid={`milestone-toggle-${ms.id}`}
                      aria-expanded={true}
                      aria-label={`Collapse milestone ${ms.name}`}
                      onClick={(e) => {
                        e.stopPropagation();
                        onToggleMilestone(ms.id);
                      }}
                      className="inline-flex h-5 w-5 items-center justify-center rounded border border-border bg-bg-primary text-[10px] text-text-secondary hover:border-accent hover:text-text-primary shrink-0"
                    >
                      ▾
                    </button>
                  )}
                  <span className="truncate text-[11.5px] font-bold text-text-primary">
                    {ms.name}
                  </span>
                  {ms.targetDate && (
                    <span className="rounded border border-border px-1.5 py-0.5 text-[9.5px] text-text-muted shrink-0">
                      {ms.targetDate}
                    </span>
                  )}
                  <span className="ml-auto flex items-center gap-2 text-[10px] text-text-secondary shrink-0 tabular-nums">
                    {ms.progress.runningCount > 0 && (
                      <span className="text-accent">{ms.progress.runningCount} running</span>
                    )}
                    {ms.progress.needsYouCount > 0 && (
                      <span className="text-signal-yellow">{ms.progress.needsYouCount} needs you</span>
                    )}
                    <span className={allDone ? "font-semibold text-accent-green" : ""}>
                      {ms.progress.doneCount}/{ms.progress.totalCount} done{allDone ? " ✓" : ""}
                    </span>
                  </span>
                </div>
              </div>
            );
          })}

          {/* Parent -> Sub-Issue CONTAINER frames */}
          {layout.containers.map((cont) => {
            const key = cont.issue.identifier;
            const selected = key === selectedKey;
            const dimmed = filterBucket !== "ALL" && !visibleKeys.has(key);
            const pct =
              cont.totalCount > 0 ? Math.round((cont.doneCount / cont.totalCount) * 100) : 0;
            return (
              <div
                key={key}
                data-testid={`container-frame-${key}`}
                className={`pointer-events-none absolute z-[1] rounded-[10px] border-[1.5px] transition-opacity ${
                  selected
                    ? "border-solid border-signal-purple ring-2 ring-signal-purple/30"
                    : "border-dashed border-signal-purple/65"
                } ${dimmed ? "opacity-25" : "opacity-100"}`}
                style={{
                  left: `${cont.x}px`,
                  top: `${cont.y}px`,
                  width: `${cont.width}px`,
                  height: `${cont.height}px`,
                  background: "color-mix(in srgb, var(--color-signal-purple) 6%, var(--color-bg-card))",
                }}
              >
                <div
                  role="button"
                  tabIndex={0}
                  data-dag-interactive="true"
                  data-testid={`container-header-${key}`}
                  aria-label={`Container ${key}: ${cont.issue.title} (${cont.doneCount}/${cont.totalCount} sub-issues Done)`}
                  onClick={(e) => {
                    e.stopPropagation();
                    onSelectIssue(key);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      onSelectIssue(key);
                    }
                  }}
                  className="pointer-events-auto cursor-pointer rounded-t-[8.5px] pb-1.5 transition-colors hover:bg-signal-purple/10 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-signal-purple/60"
                >
                  <div className="flex items-center justify-between gap-2 border-b border-dashed border-signal-purple/35 px-3 py-1.5 font-mono">
                    <span className="text-[11px] font-bold text-signal-purple">▭ {key}</span>
                    <span
                      className={`rounded-full border px-1.5 py-0.5 text-[9px] font-semibold leading-none ${BUCKET_META[cont.bucket].chipClass}`}
                    >
                      {cont.bucket}
                    </span>
                    <span className="ml-auto text-[10px] text-text-secondary">
                      {cont.doneCount}/{cont.totalCount} sub-issues Done
                    </span>
                  </div>
                  <div className="truncate px-3 pt-1 text-[11.5px] font-semibold text-text-primary">
                    {cont.issue.title}
                  </div>
                  <div className="mx-3 mt-1.5 h-[3px] overflow-hidden rounded-sm bg-bg-inset">
                    <div
                      className="h-full bg-signal-purple transition-all"
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                </div>
              </div>
            );
          })}

          {/* SVG cubic Bézier dependency edges */}
          <svg
            aria-hidden="true"
            className="pointer-events-none absolute inset-0 z-[3]"
            width={layout.width}
            height={layout.height}
          >
            <defs>
              <marker id="dag-m-pending" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
                <path d="M0 1 L10 5 L0 9z" fill="var(--color-border)" />
              </marker>
              <marker id="dag-m-satisfied" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
                <path d="M0 1 L10 5 L0 9z" fill="var(--color-accent-green)" />
              </marker>
              <marker id="dag-m-stacked" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
                <path d="M0 1 L10 5 L0 9z" fill="#22d3ee" />
              </marker>
              <marker id="dag-m-canceled" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
                <path d="M0 1 L10 5 L0 9z" fill="var(--color-signal-red)" />
              </marker>
              <marker id="dag-m-hi" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
                <path d="M0 1 L10 5 L0 9z" fill="var(--color-accent-bright)" />
              </marker>
            </defs>
            {layout.edges.map((edge) => {
              const highlighted = edge.fromKey === selectedKey || edge.toKey === selectedKey;
              const dimmed =
                filterBucket !== "ALL" &&
                !visibleKeys.has(edge.fromKey) &&
                !visibleKeys.has(edge.toKey);

              let stroke = "var(--color-border)";
              let dash: string | undefined;
              let marker = "url(#dag-m-pending)";
              if (edge.status === "satisfied") {
                stroke = "color-mix(in srgb, var(--color-accent-green) 72%, var(--color-border))";
                marker = "url(#dag-m-satisfied)";
              } else if (edge.status === "stacked") {
                stroke = "#22d3ee";
                dash = "5 3";
                marker = "url(#dag-m-stacked)";
              } else if (edge.status === "canceled") {
                stroke = "var(--color-signal-red)";
                dash = "3 3";
                marker = "url(#dag-m-canceled)";
              }
              if (highlighted) {
                stroke = "var(--color-accent-bright)";
                marker = "url(#dag-m-hi)";
              }

              return (
                <g key={edge.id}>
                  <path
                    data-edge-id={edge.id}
                    data-edge-status={edge.status}
                    data-bundled-count={edge.bundledCount ?? 1}
                    d={edge.d}
                    fill="none"
                    stroke={stroke}
                    strokeWidth={highlighted ? 2.5 : (edge.bundledCount ?? 1) > 1 ? 2.2 : edge.status === "canceled" ? 2 : 1.7}
                    strokeDasharray={dash}
                    opacity={dimmed ? 0.14 : 1}
                    markerEnd={marker}
                  />
                  {(edge.bundledCount ?? 1) > 1 && (
                    <g
                      data-testid={`dag-edge-bundle-${edge.id}`}
                      opacity={dimmed ? 0.25 : 1}
                    >
                      <title>
                        {(edge.bundledPairs ?? [])
                          .map((p) => `${p.fromKey} -> ${p.toKey}`)
                          .join(", ")}
                      </title>
                      <rect
                        x={edge.midX - 13}
                        y={edge.midY - 9}
                        width={26}
                        height={18}
                        rx={9}
                        fill="var(--color-bg-card)"
                        stroke={stroke}
                        strokeWidth={1.2}
                      />
                      <text
                        x={edge.midX}
                        y={edge.midY + 3.5}
                        textAnchor="middle"
                        fill="var(--color-text-primary)"
                        fontSize={10}
                        fontFamily="monospace"
                        fontWeight={700}
                      >
                        ×{edge.bundledCount}
                      </text>
                    </g>
                  )}
                </g>
              );
            })}
          </svg>

          {/* Leaf issue cards */}
          {layout.nodes.map((node) => {
            const iss = node.issue;
            const bm = BUCKET_META[node.bucket];
            const selected = iss.identifier === selectedKey;
            const dimmed = filterBucket !== "ALL" && !visibleKeys.has(iss.identifier);
            const tab = iss.tabs[0];
            const prInfo = describePRPill(iss.pr);
            const kindCls = KIND_BADGE_CLASS[iss.kind] ?? "text-text-secondary border-border bg-bg-inset";
            const supersededBy = iss.superseded_by?.trim();

            return (
              <button
                key={iss.identifier}
                type="button"
                data-dag-interactive="true"
                data-testid={`dag-node-${iss.identifier}`}
                data-superseded-by={supersededBy || undefined}
                aria-pressed={selected}
                onClick={(e) => {
                  e.stopPropagation();
                  onSelectIssue(iss.identifier);
                }}
                className={`absolute z-[4] flex flex-col justify-between rounded-[7px] border-[1.5px] bg-bg-card px-2.5 py-1.5 text-left transition-all hover:border-accent ${
                  supersededBy ? "border-l-[3px] border-l-amber-400/80" : bm.nodeAccentClass
                } ${
                  selected
                    ? "border-accent-bright ring-2 ring-accent/35"
                    : "border-border"
                } ${dimmed ? "opacity-22" : ""}`}
                style={{
                  left: `${node.x}px`,
                  top: `${node.y}px`,
                  width: `${node.width}px`,
                  height: `${node.height}px`,
                }}
              >
                <div className="flex w-full items-center justify-between gap-1 font-mono text-[10.5px] font-bold">
                  <span className="truncate text-text-secondary">
                    {iss.identifier}
                    {node.parentKey && (
                      <span className="ml-1 font-medium text-signal-purple">
                        ⊂{node.parentKey}
                      </span>
                    )}
                  </span>
                  {supersededBy ? (
                    <span
                      data-testid={`dag-superseded-badge-${iss.identifier}`}
                      className="shrink-0 rounded-full border border-amber-400/50 bg-amber-400/10 px-1.5 py-0.5 text-[9px] font-semibold leading-none text-amber-300"
                    >
                      Superseded → {supersededBy}
                    </span>
                  ) : (
                    <span className="flex shrink-0 items-center gap-1">
                      <PlanCardDurationBadge
                        issue={iss}
                        bucket={node.bucket}
                        testId={`dag-duration-badge-${iss.identifier}`}
                      />
                      <span
                        className={`shrink-0 rounded-full border px-1.5 py-0.5 text-[9px] font-semibold leading-none ${bm.chipClass}`}
                      >
                        {bm.short}
                      </span>
                    </span>
                  )}
                </div>

                <div
                  className={`line-clamp-2 text-[11.5px] font-semibold leading-snug ${
                    supersededBy
                      ? "text-text-secondary italic"
                      : node.bucket === "CANCELED"
                        ? "text-text-secondary line-through"
                        : "text-text-primary"
                  }`}
                >
                  {iss.title}
                </div>

                <div className="flex w-full flex-wrap items-center gap-1">
                  {iss.kind && (
                    <span
                      className={`rounded-full border px-1.5 py-0.5 font-mono text-[9px] font-semibold leading-none ${kindCls}`}
                    >
                      {iss.kind}
                    </span>
                  )}
                  {iss.repo && (
                    <span className="rounded-full border border-border bg-bg-card px-1.5 py-0.5 font-mono text-[9px] font-semibold leading-none text-text-secondary">
                      {iss.repo}
                    </span>
                  )}
                  {tab && (
                    <span className="inline-flex items-center gap-1 rounded border border-cyan-400/40 bg-bg-inset px-1 py-0.5 font-mono text-[9px] font-semibold leading-none text-cyan-400">
                      <span className="h-1.5 w-1.5 rounded-full bg-current" />
                      {formatPlanTabLabel(tab)} {tab.agent_state ?? "live"}
                    </span>
                  )}
                  {prInfo && (
                    <span
                      className={`inline-flex items-center rounded border px-1 py-0.5 font-mono text-[9px] font-semibold leading-none ${prInfo.toneClass}`}
                    >
                      {prInfo.text}
                    </span>
                  )}
                  {(iss.pr?.base_mismatch || iss.base_branch_mismatch) && (
                    <span
                      data-testid={`dag-old-base-badge-${iss.identifier}`}
                      className="inline-flex items-center rounded border border-signal-yellow/60 bg-signal-yellow/15 px-1 py-0.5 font-mono text-[9px] font-semibold leading-none text-signal-yellow"
                    >
                      Old base
                    </span>
                  )}
                  {node.bucket === "HITL_ACTIONABLE" && (iss.unlock_count ?? 0) > 0 && (
                    <span className="ml-auto font-mono text-[9.5px] font-bold text-signal-yellow">
                      ⚡{iss.unlock_count}
                    </span>
                  )}
                </div>
              </button>
            );
          })}
        </div>
      )}

      {/* Zoom controls */}
      <div
        data-dag-interactive="true"
        className="absolute bottom-2.5 left-2.5 z-15 flex items-center gap-1 rounded-md border border-border bg-bg-card/90 p-1 backdrop-blur-xs"
      >
        <button
          type="button"
          aria-label="Zoom out"
          onClick={() => zoomByButton(-BUTTON_ZOOM_STEP)}
          className={controlClass({ variant: "icon" })}
        >
          −
        </button>
        <button
          type="button"
          aria-label="Fit DAG"
          onClick={() => fitDag(true)}
          className={`${controlClass({ variant: "wide" })} px-2 text-[11px]`}
        >
          Fit
        </button>
        <button
          type="button"
          aria-label="Zoom in"
          onClick={() => zoomByButton(BUTTON_ZOOM_STEP)}
          className={controlClass({ variant: "icon" })}
        >
          +
        </button>
        <span
          data-testid="dag-zoom-pct"
          className="px-1.5 font-mono text-[10px] text-text-secondary"
        >
          {Math.round(view.scale * 100)}%
        </span>
      </div>

      {/* Clickable Minimap + Edge & container legend */}
      {layout.width > 0 && layout.height > 0 && (
        <div
          data-dag-interactive="true"
          data-testid="dag-minimap"
          title="Click or drag minimap to pan DAG"
          className="absolute bottom-2.5 right-2.5 z-15 flex flex-col items-end gap-1.5"
        >
          <div className="rounded-md border border-border bg-bg-card/90 p-1 backdrop-blur-xs shadow-sm">
            <svg
              ref={minimapRef}
              role="img"
              aria-label="Plan DAG minimap"
              data-testid="dag-minimap-svg"
              viewBox={`0 0 ${layout.width} ${layout.height}`}
              preserveAspectRatio="xMidYMid meet"
              onPointerDown={(e) => {
                e.stopPropagation();
                minimapDragRef.current = true;
                panToMinimapClientPoint(e.clientX, e.clientY);
              }}
              onPointerMove={(e) => {
                if (!minimapDragRef.current) return;
                e.stopPropagation();
                panToMinimapClientPoint(e.clientX, e.clientY);
              }}
              onPointerUp={() => {
                minimapDragRef.current = false;
              }}
              onPointerLeave={() => {
                minimapDragRef.current = false;
              }}
              className="h-[68px] w-[124px] cursor-crosshair block"
            >
              {layout.milestones.map((ms) => (
                <rect
                  key={ms.id}
                  x={ms.x}
                  y={ms.y}
                  width={ms.width}
                  height={ms.height}
                  rx={12}
                  fill="color-mix(in srgb, var(--color-border) 28%, transparent)"
                  stroke="var(--color-border)"
                  strokeWidth={6}
                />
              ))}
              {layout.nodes.map((n) => (
                <rect
                  key={n.issue.identifier}
                  x={n.x}
                  y={n.y}
                  width={n.width}
                  height={n.height}
                  rx={8}
                  fill={BUCKET_META[n.bucket].color}
                  opacity={0.75}
                />
              ))}
              <rect
                data-testid="dag-minimap-viewport"
                x={Math.max(0, -view.x / view.scale)}
                y={Math.max(0, -view.y / view.scale)}
                width={Math.min(
                  layout.width,
                  (viewportRef.current?.clientWidth || DEFAULT_VIEWPORT_WIDTH) / view.scale,
                )}
                height={Math.min(
                  layout.height,
                  (viewportRef.current?.clientHeight || DEFAULT_VIEWPORT_HEIGHT) / view.scale,
                )}
                fill="color-mix(in srgb, var(--color-accent) 14%, transparent)"
                stroke="var(--color-accent-bright)"
                strokeWidth={Math.max(8, layout.width * 0.012)}
              />
            </svg>
          </div>
          <div className="pointer-events-none hidden flex-wrap gap-2.5 rounded-md border border-border bg-bg-card/90 px-2.5 py-1 font-mono text-[10px] text-text-secondary backdrop-blur-xs sm:flex">
            <span className="text-accent-green">━━ Done</span>
            <span className="text-cyan-400">┅┅ Stacked (In Review)</span>
            <span className="text-signal-red">┄┄ Canceled (Fail-Closed)</span>
            <span className="text-signal-purple">▭ CONTAINER</span>
          </div>
        </div>
      )}
    </div>
  );
}
