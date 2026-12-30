import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ChromeProvider, useChromeState } from "@/contexts/chrome-context";
import { useSidebarResize } from "./use-sidebar-resize";

function ResizeHarness() {
  const { sidebarWidth } = useChromeState();
  const { isDragging, sidebarResizeHandle } = useSidebarResize();
  return (
    <div>
      <output data-testid="width">{sidebarWidth}</output>
      <output data-testid="dragging">{String(isDragging)}</output>
      {sidebarResizeHandle}
    </div>
  );
}

function renderHarness() {
  return render(
    <ChromeProvider>
      <ResizeHarness />
    </ChromeProvider>,
  );
}

describe("useSidebarResize", () => {
  const origWidth = window.innerWidth;

  beforeEach(() => {
    localStorage.clear();
    Object.defineProperty(window, "innerWidth", {
      configurable: true,
      writable: true,
      value: 1280,
    });
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    document.body.style.cursor = "";
    Object.defineProperty(window, "innerWidth", {
      configurable: true,
      writable: true,
      value: origWidth,
    });
    localStorage.clear();
  });

  it("ignores non-primary mouse buttons on pointerdown", () => {
    renderHarness();
    const sep = screen.getByRole("separator", { name: "Resize sidebar" });

    fireEvent.pointerDown(sep, { button: 2, clientX: 220, pointerId: 1 });
    expect(screen.getByTestId("dragging")).toHaveTextContent("false");
    expect(document.body.style.cursor).toBe("");

    fireEvent.pointerMove(document, { clientX: 300 });
    fireEvent.pointerUp(document);
    expect(screen.getByTestId("width")).toHaveTextContent("220");
    expect(localStorage.getItem("grid-sidebar-width")).toBeNull();

    fireEvent.pointerDown(sep, { button: 1, clientX: 220, pointerId: 2 });
    expect(screen.getByTestId("dragging")).toHaveTextContent("false");
  });

  it("does not persist on a zero-move click", () => {
    const setSpy = vi.spyOn(Storage.prototype, "setItem");
    renderHarness();
    const sep = screen.getByRole("separator", { name: "Resize sidebar" });

    fireEvent.pointerDown(sep, { button: 0, clientX: 220, pointerId: 1 });
    expect(screen.getByTestId("dragging")).toHaveTextContent("true");
    fireEvent.pointerMove(document, { clientX: 220 });
    fireEvent.pointerUp(document);

    expect(screen.getByTestId("dragging")).toHaveTextContent("false");
    expect(screen.getByTestId("width")).toHaveTextContent("220");
    expect(setSpy).not.toHaveBeenCalled();
  });

  it("clamps live drag and persisted width to [160, effectiveMax] and resets on double-click", () => {
    renderHarness();
    const sep = screen.getByRole("separator", { name: "Resize sidebar" });

    // Drag to +300 -> clamps at 480 on 1280px viewport
    fireEvent.pointerDown(sep, { button: 0, clientX: 220, pointerId: 1 });
    fireEvent.pointerMove(document, { clientX: 550 });
    expect(screen.getByTestId("width")).toHaveTextContent("480");
    fireEvent.pointerUp(document);
    expect(localStorage.getItem("grid-sidebar-width")).toBe("480");

    // Shrink viewport to 800px -> effectiveMax becomes floor(800 * 0.45) = 360
    act(() => {
      window.innerWidth = 800;
      window.dispatchEvent(new Event("resize"));
    });
    expect(sep).toHaveAttribute("aria-valuemax", "360");
    expect(screen.getByTestId("width")).toHaveTextContent("360");

    // Double-click resets width to 220 and persists
    fireEvent.doubleClick(sep);
    expect(screen.getByTestId("width")).toHaveTextContent("220");
    expect(localStorage.getItem("grid-sidebar-width")).toBe("220");
  });

  it("renders a focusable separator supporting Arrow, Shift+Arrow, Home, End, Enter, and 0 keys", () => {
    renderHarness();
    const sep = screen.getByRole("separator", { name: "Resize sidebar" });
    expect(sep).toHaveAttribute("tabindex", "0");
    expect(sep).toHaveAttribute("aria-valuemin", "160");
    expect(sep).toHaveAttribute("aria-valuemax", "480");
    expect(sep).toHaveAttribute("aria-valuenow", "220");

    fireEvent.keyDown(sep, { key: "ArrowRight" });
    expect(screen.getByTestId("width")).toHaveTextContent("236");
    expect(localStorage.getItem("grid-sidebar-width")).toBe("236");

    fireEvent.keyDown(sep, { key: "ArrowLeft", shiftKey: true });
    expect(screen.getByTestId("width")).toHaveTextContent("188");

    fireEvent.keyDown(sep, { key: "ArrowRight", shiftKey: true });
    expect(screen.getByTestId("width")).toHaveTextContent("236");

    fireEvent.keyDown(sep, { key: "Home" });
    expect(screen.getByTestId("width")).toHaveTextContent("160");

    fireEvent.keyDown(sep, { key: "End" });
    expect(screen.getByTestId("width")).toHaveTextContent("480");

    fireEvent.keyDown(sep, { key: "Enter" });
    expect(screen.getByTestId("width")).toHaveTextContent("220");

    fireEvent.keyDown(sep, { key: "ArrowRight" });
    expect(screen.getByTestId("width")).toHaveTextContent("236");
    fireEvent.keyDown(sep, { key: "0" });
    expect(screen.getByTestId("width")).toHaveTextContent("220");
  });

  it("cleans up document listeners and body cursor on unmount mid-drag", () => {
    const { unmount } = renderHarness();
    const sep = screen.getByRole("separator", { name: "Resize sidebar" });

    fireEvent.pointerDown(sep, { button: 0, clientX: 220, pointerId: 1 });
    expect(document.body.style.cursor).toBe("col-resize");

    unmount();
    expect(document.body.style.cursor).toBe("");
    fireEvent.pointerMove(document, { clientX: 300 });
    fireEvent.pointerUp(document);
    expect(localStorage.getItem("grid-sidebar-width")).toBeNull();
  });
});
