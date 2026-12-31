import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  GRID_V2_ACTIVATION_POINT,
  GridV2HarnessPage,
} from "./grid-v2-entry";
import { resetActiveHostConnectionForTest } from "@/lib/host-connection";
import { GridV2MockServer } from "@/test-utils/grid-v2-mock-server";
import { stubMatchMedia } from "@/test-utils/match-media";

describe("GridV2ShellEntry (isolated v2 entry point)", () => {
  let mockServer: GridV2MockServer;

  beforeEach(() => {
    localStorage.clear();
    stubMatchMedia(() => false);
    resetActiveHostConnectionForTest();
    mockServer = new GridV2MockServer({ richHarness: true });
    vi.stubGlobal("fetch", mockServer.createFetchMock());
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    resetActiveHostConnectionForTest();
    localStorage.clear();
  });

  it("renders live split Panes, keeps pane_<ULID> strictly internal, and switches focus cleanly", async () => {
    const { container } = render(<GridV2HarnessPage />);

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );
    expect(screen.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toBeInTheDocument();

    // Zero internal pane_ IDs anywhere in rendered HTML
    expect(container.innerHTML).not.toContain("pane_");

    const opTab = screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d");
    const planTab = screen.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    expect(opTab).toHaveAttribute("data-tab-focused", "true");
    expect(opTab).toHaveAttribute("data-stream-priority", "high");
    expect(opTab).toHaveAttribute("data-accepts-keyboard", "true");
    expect(planTab).toHaveAttribute("data-tab-visible", "true");
    expect(planTab).toHaveAttribute("data-tab-focused", "false");

    // Click right pane to shift focus while keeping left terminal visible at high priority
    fireEvent.mouseDown(planTab);
    await waitFor(() => expect(planTab).toHaveAttribute("data-tab-focused", "true"));
    expect(opTab).toHaveAttribute("data-tab-visible", "true");
    expect(opTab).toHaveAttribute("data-tab-focused", "false");
    expect(opTab).toHaveAttribute("data-stream-priority", "high");
    expect(opTab).toHaveAttribute("data-accepts-keyboard", "false");

    // Split left terminal vertically -> new live visible split terminal appears
    fireEvent.click(screen.getByTestId("grid-v2-split-v-tab_7kf3m9x2qp4d"));
    await waitFor(() => {
      const visibleAttr = screen.getByTestId("grid-v2-shell").getAttribute("data-visible-tab-ids");
      expect(visibleAttr?.split(",").length).toBe(3);
    });
    expect(container.innerHTML).not.toContain("pane_");
    expect(GRID_V2_ACTIVATION_POINT.activateIn).toBe("SHL-206");
  }, 15_000);

  it("isolates hosts, falls back to bare Tab ID without origin, and refuses cross-host moves", async () => {
    render(<GridV2HarnessPage />);
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-focused-address")).toHaveTextContent(
        "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
      ),
    );
    expect(screen.getByTestId("grid-v2-focused-address")).toHaveAttribute(
      "data-can-copy-link",
      "true",
    );

    // Select Scratch page on aws-01
    fireEvent.click(screen.getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_6rv2t8yn4h5c",
      ),
    );

    // Switch to MacBook (no registered origin -> ID-only fallback + unavailable message)
    fireEvent.click(screen.getByTestId("grid-v2-host-btn-host_9p3n7xq2k4m8"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-host-id",
        "host_9p3n7xq2k4m8",
      ),
    );
    expect(screen.getByTestId("grid-v2-focused-address")).toHaveTextContent("tab_7kf3m9x2qp4d");
    expect(screen.getByTestId("grid-v2-focused-address")).toHaveAttribute(
      "data-can-copy-link",
      "false",
    );
    expect(screen.getByTestId("grid-v2-link-unavailable-tab_7kf3m9x2qp4d")).toBeInTheDocument();

    // Attempt cross-host move -> error banner surfaces cross_host_move_forbidden
    fireEvent.click(screen.getByTestId("grid-v2-attempt-cross-host-move"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-error-banner")).toHaveAttribute(
        "data-error-code",
        "cross_host_move_forbidden",
      ),
    );

    // Switch back to aws-01 -> Scratch page selection was preserved and error did not leak
    fireEvent.click(screen.getByTestId("grid-v2-host-btn-host_y8m4k2qx7n3p"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_6rv2t8yn4h5c",
      ),
    );
    expect(screen.queryByTestId("grid-v2-error-banner")).toBeNull();
  }, 15_000);

  it("supports solo creation, top-left creation, and safe close confirmation for active work", async () => {
    render(<GridV2HarnessPage />);
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    // Attempt to close active-work terminal -> confirmation banner appears
    fireEvent.click(screen.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-close-confirm")).toBeInTheDocument(),
    );

    // Cancel keeps it alive
    fireEvent.click(screen.getByTestId("grid-v2-close-cancel"));
    expect(screen.queryByTestId("grid-v2-close-confirm")).toBeNull();
    expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument();

    // Confirm terminates it
    fireEvent.click(screen.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-close-confirm-terminate")).toBeInTheDocument(),
    );
    fireEvent.click(screen.getByTestId("grid-v2-close-confirm-terminate"));
    await waitFor(() =>
      expect(screen.queryByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeNull(),
    );

    // Top-left + on Release page adds a new Tab into the top-left pane (appears in both rail and pane tab bar)
    const hostASection = screen.getByTestId("grid-v2-host-section-host_y8m4k2qx7n3p");
    fireEvent.click(within(hostASection).getByTestId("grid-v2-page-add-top-left-pg_3mx8k4qp9w2d"));
    await waitFor(() =>
      expect(screen.getAllByText(/Top-Left Tab/).length).toBeGreaterThanOrEqual(2),
    );

    // Solo + Page creates a new solo Page and selects it
    fireEvent.click(screen.getByTestId("grid-v2-new-solo-page"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-header")).toHaveTextContent("New Solo"),
    );
  }, 15_000);

  it("wires Shell, resizable sidebar separator, offline host section, and live GridV2Footer", async () => {
    render(<GridV2HarnessPage />);

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-footer-branch")).toHaveTextContent("main"),
    );

    // Resizable sidebar separator is mounted with bounds [160, 480]
    const sep = screen.getByRole("separator", { name: "Resize sidebar" });
    expect(sep).toHaveAttribute("aria-valuemin", "160");
    expect(sep).toHaveAttribute("aria-valuenow", "220");
    fireEvent.keyDown(sep, { key: "ArrowRight" });
    expect(sep).toHaveAttribute("aria-valuenow", "236");

    // Offline host section is identifiable and switching to it shows offline stage without redirecting
    expect(screen.getByTestId("grid-v2-host-status-host_3ab5cd7ef9gh")).toHaveTextContent(
      "Offline",
    );
    fireEvent.click(screen.getByTestId("grid-v2-host-btn-host_3ab5cd7ef9gh"));
    expect(screen.getByTestId("grid-v2-host-offline-stage")).toHaveTextContent(
      "gpu-02 · Offline",
    );
    expect(screen.getByTestId("grid-v2-footer-host-btn")).toHaveTextContent("gpu-02");
  }, 15_000);
});
