import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useChromeDispatch, useChromeState } from "@/contexts/chrome-context";
import { clampViewerNumber, effectiveSidebarMaxWidth, SIDEBAR_WIDTH_BOUNDS } from "@/lib/viewer-prefs";
import { useOccludes } from "./use-occludes";

const { min: SIDEBAR_MIN_WIDTH, default: SIDEBAR_DEFAULT_WIDTH } = SIDEBAR_WIDTH_BOUNDS;
const SIDEBAR_KEYBOARD_STEP_PX = 16;
const SIDEBAR_KEYBOARD_SHIFT_STEP_PX = 48;

export interface SidebarResizeState {
  isDragging: boolean;
  handleDragStart: (startX: number, capture?: { el: HTMLElement; pointerId: number }) => void;
  handleCornerResizeStart: (e: React.PointerEvent<HTMLDivElement>) => void;
  sidebarResizeHandle: ReactNode;
}

/**
 * Shared desktop sidebar drag-resize state and handle for `Shell`,
 * `GridWorkspacePage`, `HostOverviewPage`, and `PlanPage`. Captures the
 * pointer on the divider element and registers transient overlay occlusion
 * while dragging so neither `<iframe>` tiles nor native Electron
 * `WebContentsView` web tiles can swallow pointer events mid-gesture.
 */
export function useSidebarResize(): SidebarResizeState {
  const { sidebarWidth } = useChromeState();
  const { setSidebarWidth, persistSidebarWidth } = useChromeDispatch();
  const [isDragging, setIsDragging] = useState(false);
  const [viewportWidth, setViewportWidth] = useState<number>(() =>
    typeof window !== "undefined" ? window.innerWidth : SIDEBAR_WIDTH_BOUNDS.max,
  );
  const dragLastWidthRef = useRef<number>(sidebarWidth);
  const cleanupRef = useRef<(() => void) | null>(null);

  useOccludes("transient", isDragging);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onResize = () => setViewportWidth(window.innerWidth);
    onResize();
    window.addEventListener("resize", onResize);
    return () => window.removeEventListener("resize", onResize);
  }, []);

  const effectiveMax = effectiveSidebarMaxWidth(viewportWidth);

  const handleDragStart = useCallback(
    (startX: number, capture?: { el: HTMLElement; pointerId: number }) => {
      cleanupRef.current?.();
      setIsDragging(true);
      document.body.style.cursor = "col-resize";
      const startWidth = sidebarWidth;
      dragLastWidthRef.current = startWidth;
      let moved = false;

      const handlePointerMove = (e: PointerEvent) => {
        if (!moved && e.clientX === startX) return;
        moved = true;
        const cap = effectiveSidebarMaxWidth(
          typeof window !== "undefined" ? window.innerWidth : undefined,
        );
        const next = clampViewerNumber(startWidth + (e.clientX - startX), {
          min: SIDEBAR_MIN_WIDTH,
          max: cap,
        });
        dragLastWidthRef.current = next;
        setSidebarWidth(next);
      };

      const releaseListeners = () => {
        if (capture && capture.el.hasPointerCapture?.(capture.pointerId)) {
          capture.el.releasePointerCapture(capture.pointerId);
        }
        document.body.style.cursor = "";
        document.removeEventListener("pointermove", handlePointerMove);
        document.removeEventListener("pointerup", handleEnd);
        document.removeEventListener("pointercancel", handleEnd);
        cleanupRef.current = null;
      };

      const handleEnd = () => {
        releaseListeners();
        setIsDragging(false);
        if (moved) {
          persistSidebarWidth(dragLastWidthRef.current);
        }
      };

      cleanupRef.current = releaseListeners;
      document.addEventListener("pointermove", handlePointerMove);
      document.addEventListener("pointerup", handleEnd);
      document.addEventListener("pointercancel", handleEnd);
    },
    [sidebarWidth, setSidebarWidth, persistSidebarWidth],
  );

  useEffect(() => {
    return () => {
      cleanupRef.current?.();
    };
  }, []);

  const handleDragHandlePointerDown = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      if (e.button !== 0) return;
      e.preventDefault();
      e.currentTarget.setPointerCapture?.(e.pointerId);
      handleDragStart(e.clientX, { el: e.currentTarget, pointerId: e.pointerId });
    },
    [handleDragStart],
  );

  const handleCornerResizeStart = useCallback(
    (e: React.PointerEvent<HTMLDivElement>) => {
      if (e.button !== 0) return;
      handleDragStart(e.clientX);
    },
    [handleDragStart],
  );

  const handleDoubleClick = useCallback(() => {
    const cap = effectiveSidebarMaxWidth(
      typeof window !== "undefined" ? window.innerWidth : undefined,
    );
    persistSidebarWidth(
      clampViewerNumber(SIDEBAR_DEFAULT_WIDTH, { min: SIDEBAR_MIN_WIDTH, max: cap }),
    );
  }, [persistSidebarWidth]);

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent<HTMLDivElement>) => {
      const cap = effectiveSidebarMaxWidth(
        typeof window !== "undefined" ? window.innerWidth : undefined,
      );
      const step = e.shiftKey ? SIDEBAR_KEYBOARD_SHIFT_STEP_PX : SIDEBAR_KEYBOARD_STEP_PX;
      let next: number | null = null;
      switch (e.key) {
        case "ArrowLeft":
          next = clampViewerNumber(sidebarWidth - step, { min: SIDEBAR_MIN_WIDTH, max: cap });
          break;
        case "ArrowRight":
          next = clampViewerNumber(sidebarWidth + step, { min: SIDEBAR_MIN_WIDTH, max: cap });
          break;
        case "Home":
          next = SIDEBAR_MIN_WIDTH;
          break;
        case "End":
          next = cap;
          break;
        case "Enter":
        case "0":
          next = clampViewerNumber(SIDEBAR_DEFAULT_WIDTH, { min: SIDEBAR_MIN_WIDTH, max: cap });
          break;
        default:
          return;
      }
      e.preventDefault();
      e.stopPropagation();
      persistSidebarWidth(next);
    },
    [sidebarWidth, persistSidebarWidth],
  );

  const sidebarResizeHandle = useMemo(
    () => (
      <div
        className={`rk-divider absolute top-0 bottom-0 left-[3px] w-3.5 -translate-x-1/2 cursor-col-resize focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent-green ${isDragging ? "rk-sash-lit" : ""}`}
        onPointerDown={handleDragHandlePointerDown}
        onDoubleClick={handleDoubleClick}
        onKeyDown={handleKeyDown}
        tabIndex={0}
        style={{ touchAction: "none" }}
        role="separator"
        aria-orientation="vertical"
        aria-label="Resize sidebar"
        aria-valuenow={sidebarWidth}
        aria-valuemin={SIDEBAR_MIN_WIDTH}
        aria-valuemax={effectiveMax}
      >
        <span aria-hidden="true" className="rk-sash rk-sash-v pointer-events-none" />
        <span aria-hidden="true" className="rk-grips rk-grips-v pointer-events-none">
          <i />
          <i />
          <i />
        </span>
      </div>
    ),
    [
      isDragging,
      handleDragHandlePointerDown,
      handleDoubleClick,
      handleKeyDown,
      sidebarWidth,
      effectiveMax,
    ],
  );

  return {
    isDragging,
    handleDragStart,
    handleCornerResizeStart,
    sidebarResizeHandle,
  };
}
