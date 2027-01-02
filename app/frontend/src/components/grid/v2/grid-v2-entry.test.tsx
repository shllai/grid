import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { PaletteAction } from "@/components/command-palette";
import {
  PaletteActionsProvider,
  usePaletteActions,
} from "@/contexts/palette-actions-context";
import { GRID_V2_TAB_DRAG_MIME } from "@/lib/grid-v2-tab-drag";
import {
  resetActiveHostConnectionForTest,
  setActiveHostConnection,
  type HostConnection,
} from "@/lib/host-connection";
import { GridV2MockServer } from "@/test-utils/grid-v2-mock-server";
import { stubMatchMedia } from "@/test-utils/match-media";
import {
  DEFAULT_HARNESS_HOSTS,
  GRID_V2_ACTIVATION_POINT,
  GridV2HarnessPage,
  GridV2ShellEntry,
} from "./grid-v2-entry";

const navigateMock = vi.hoisted(() => vi.fn());
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigateMock,
  useMatches: () => [],
}));

const copyToClipboardMock = vi.hoisted(() => vi.fn(async (_text: string) => true));
vi.mock("@/lib/clipboard", () => ({
  copyToClipboard: (text: string) => copyToClipboardMock(text),
}));

vi.setConfig({ testTimeout: 15_000 });

describe("GridV2ShellEntry (Pane headers, compose, close modal, sidebar & footer)", () => {
  let mockServer: GridV2MockServer;

  beforeEach(() => {
    localStorage.clear();
    stubMatchMedia(() => false);
    copyToClipboardMock.mockClear();
    resetActiveHostConnectionForTest();
    mockServer = new GridV2MockServer({ richHarness: true });
    vi.stubGlobal("fetch", mockServer.createFetchMock());
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    delete window.gridShell;
    resetActiveHostConnectionForTest();
    localStorage.clear();
  });

  it("renders adaptive multi-Tab headers, zero inner utility bars, zero pane_<ULID> leakage, and one Page-level ComposeStrip", async () => {
    const { container } = render(<GridV2HarnessPage />);

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );
    expect(screen.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toBeInTheDocument();

    expect(screen.queryByTestId("grid-v2-header")).toBeNull();
    expect(screen.queryByTestId("grid-terminal-utility-bar")).toBeNull();
    expect(container.innerHTML).not.toContain("pane_");

    expect(screen.getByTestId("grid-v2-pane-tab-bar-tab_7kf3m9x2qp4d")).toBeInTheDocument();
    expect(screen.getByTestId("grid-v2-tab-toolbar-tab_7kf3m9x2qp4d")).toHaveAttribute(
      "data-toolbar-mode",
      "multi",
    );
    expect(screen.getByTestId("grid-v2-toolbar-cwd-tab_7kf3m9x2qp4d")).toBeInTheDocument();
    expect(screen.getAllByTestId("grid-v2-page-compose")).toHaveLength(1);
    expect(GRID_V2_ACTIVATION_POINT.activateIn).toBe("SHL-206");
  });

  it("preserves terminal high stream priority and Page ComposeStrip on sibling Plan focus, and supports vertical split", async () => {
    const { container } = render(<GridV2HarnessPage />);
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    const opTab = screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d");
    const planTab = screen.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e");
    fireEvent.mouseDown(planTab);
    await waitFor(() => expect(planTab).toHaveAttribute("data-tab-focused", "true"));
    expect(opTab).toHaveAttribute("data-tab-visible", "true");
    expect(opTab).toHaveAttribute("data-tab-focused", "false");
    expect(opTab).toHaveAttribute("data-stream-priority", "high");
    expect(screen.getByTestId("grid-v2-page-compose")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("grid-v2-split-v-tab_7kf3m9x2qp4d"));
    await waitFor(() => {
      const visibleAttr = screen.getByTestId("grid-v2-shell").getAttribute("data-visible-tab-ids");
      expect(visibleAttr?.split(",").length).toBe(3);
    });
    expect(container.innerHTML).not.toContain("pane_");
  });

  it("copies canonical Tab Link and bare Tab ID identically before and after a same-host Page move", async () => {
    render(<GridV2HarnessPage />);
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d")).toBeEnabled(),
    );

    fireEvent.click(screen.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d"));
    expect(copyToClipboardMock).toHaveBeenLastCalledWith(
      "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
    );

    fireEvent.click(screen.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d"));
    fireEvent.click(await screen.findByTestId("grid-v2-menu-copy-id-tab_7kf3m9x2qp4d"));
    expect(copyToClipboardMock).toHaveBeenLastCalledWith("tab_7kf3m9x2qp4d");

    fireEvent.click(screen.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d"));
    fireEvent.click(await screen.findByTestId("grid-v2-menu-move-tab_7kf3m9x2qp4d"));
    fireEvent.click(await screen.findByTestId("grid-v2-menu-move-page-pg_6rv2t8yn4h5c"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_6rv2t8yn4h5c",
      ),
    );

    fireEvent.click(screen.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d"));
    expect(copyToClipboardMock).toHaveBeenLastCalledWith(
      "https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d",
    );
    fireEvent.click(screen.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d"));
    fireEvent.click(await screen.findByTestId("grid-v2-menu-copy-id-tab_7kf3m9x2qp4d"));
    expect(copyToClipboardMock).toHaveBeenLastCalledWith("tab_7kf3m9x2qp4d");
  });

  it("disables Copy Link on a no-origin host, refuses cross-host drops, and preserves per-host Page selection", async () => {
    render(<GridV2HarnessPage />);
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    const hostASection = screen.getByTestId("grid-v2-host-section-host_y8m4k2qx7n3p");
    fireEvent.click(within(hostASection).getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_6rv2t8yn4h5c",
      ),
    );

    fireEvent.click(screen.getByTestId("grid-v2-host-btn-host_9p3n7xq2k4m8"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-host-id",
        "host_9p3n7xq2k4m8",
      ),
    );
    expect(screen.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d")).toBeDisabled();
    expect(screen.queryByTestId("grid-v2-link-unavailable-tab_7kf3m9x2qp4d")).toBeNull();
    fireEvent.click(screen.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d"));
    expect(
      await screen.findByTestId("grid-v2-menu-link-unavailable-tab_7kf3m9x2qp4d"),
    ).toHaveTextContent("Copy Link requires a registered HTTPS FQDN origin");
    expect(screen.getByTestId("grid-v2-menu-copy-link-tab_7kf3m9x2qp4d")).toBeDisabled();
    fireEvent.click(screen.getByTestId("grid-v2-menu-copy-id-tab_7kf3m9x2qp4d"));
    expect(copyToClipboardMock).toHaveBeenLastCalledWith("tab_7kf3m9x2qp4d");

    fireEvent.drop(screen.getByTestId("grid-v2-stage"), {
      dataTransfer: {
        types: [GRID_V2_TAB_DRAG_MIME],
        getData: (type: string) =>
          type === GRID_V2_TAB_DRAG_MIME
            ? JSON.stringify({ host_id: "host_y8m4k2qx7n3p", tab_id: "tab_7kf3m9x2qp4d" })
            : "",
      },
    });
    expect(await screen.findByText(/Tabs stay on MacBook/i)).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("grid-v2-host-btn-host_y8m4k2qx7n3p"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_6rv2t8yn4h5c",
      ),
    );
    expect(screen.queryByTestId("grid-v2-error-banner")).toBeNull();
  });

  it("registers v2 Tab Toolbar and Pane actions in Command Palette and targets focused Pane on ⌘T", async () => {
    window.gridShell = { version: "4.1.0", platform: "linux" };
    let registeredActions: PaletteAction[] = [];
    function PaletteProbe() {
      registeredActions = usePaletteActions();
      return null;
    }

    render(
      <PaletteActionsProvider globalActions={[]}>
        <PaletteProbe />
        <GridV2HarnessPage />
      </PaletteActionsProvider>,
    );

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    await waitFor(() =>
      expect(registeredActions.map((a) => a.id)).toEqual(
        expect.arrayContaining([
          "grid-v2-new-tab",
          "grid-v2-split-right",
          "grid-v2-split-below",
          "grid-v2-toggle-maximize",
          "grid-v2-copy-tab-id",
          "grid-v2-copy-link",
          "grid-v2-find-terminal",
          "grid-v2-export-txt",
          "grid-v2-export-md",
          "grid-v2-focus-next-pane",
          "grid-v2-focus-prev-pane",
          "grid-v2-close-tab",
        ]),
      ),
    );

    fireEvent.mouseDown(screen.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        "tab_8cj5t3b7hm2e",
      ),
    );
    fireEvent.keyDown(window, { code: "KeyT", key: "T", ctrlKey: true, shiftKey: true });
    await waitFor(() => {
      const focused = screen.getByTestId("grid-v2-shell").getAttribute("data-focused-tab-id");
      expect(focused).toBeTruthy();
      expect(focused).not.toBe("tab_8cj5t3b7hm2e");
      expect(screen.getByTestId(`grid-v2-pane-slot-${focused}`)).toHaveAttribute(
        "data-pane-tab-count",
        "3",
      );
      expect(screen.getByTestId("grid-v2-pane-pill-tab_8cj5t3b7hm2e")).toBeInTheDocument();
    });
  });

  it("cycles Pages with window-next/prev and stacked Pane Tabs with grid-next/prev-surface", async () => {
    window.gridShell = { version: "4.1.0", platform: "linux" };
    render(<GridV2HarnessPage />);

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_3mx8k4qp9w2d",
      ),
    );

    fireEvent.keyDown(window, { code: "BracketRight", key: "}", ctrlKey: true, shiftKey: true });
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        "tab_4vn8p2w6ry9z",
      ),
    );

    fireEvent.keyDown(window, { code: "ArrowDown", key: "ArrowDown", ctrlKey: true, shiftKey: true });
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_4kn9p2xr7m5q",
      ),
    );

    fireEvent.keyDown(window, { code: "ArrowUp", key: "ArrowUp", ctrlKey: true, shiftKey: true });
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_3mx8k4qp9w2d",
      ),
    );
  });

  it("routes toolbar ×, pill ×, and sidebar row Close through unified Cancel modal", async () => {
    render(<GridV2HarnessPage />);

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    fireEvent.click(screen.getByTestId("grid-v2-close-tab-tab_7kf3m9x2qp4d"));
    expect(await screen.findByTestId("grid-v2-close-confirm")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("grid-v2-close-cancel"));
    expect(screen.queryByTestId("grid-v2-close-confirm")).toBeNull();

    fireEvent.click(screen.getByTestId("grid-v2-pane-pill-close-tab_7kf3m9x2qp4d"));
    expect(await screen.findByTestId("grid-v2-close-confirm")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("grid-v2-close-cancel"));

    const hostASection = screen.getByTestId("grid-v2-host-section-host_y8m4k2qx7n3p");
    fireEvent.click(within(hostASection).getByTestId("grid-v2-row-actions-btn-tab_7kf3m9x2qp4d"));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Close" }));
    expect(await screen.findByTestId("grid-v2-close-confirm")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("grid-v2-close-cancel"));
    expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument();
  });

  it("routes overflow Close Tab and ⌘W through unified Cancel/Terminate modal", async () => {
    window.gridShell = { version: "4.1.0", platform: "linux" };
    render(<GridV2HarnessPage />);

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    fireEvent.click(screen.getByTestId("grid-v2-overflow-tab_7kf3m9x2qp4d"));
    fireEvent.click(await screen.findByTestId("grid-v2-menu-close-tab_7kf3m9x2qp4d"));
    expect(await screen.findByTestId("grid-v2-close-confirm")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("grid-v2-close-cancel"));

    fireEvent.keyDown(window, { code: "KeyW", key: "W", ctrlKey: true, shiftKey: true });
    expect(await screen.findByTestId("grid-v2-close-confirm-terminate")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("grid-v2-close-confirm-terminate"));
    await waitFor(() =>
      expect(screen.queryByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeNull(),
    );
  });

  it("creates a solo Page with solo Tab Toolbar via host + in the sidebar", async () => {
    render(<GridV2HarnessPage />);
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-host-add-page-host_y8m4k2qx7n3p")).toBeInTheDocument(),
    );

    fireEvent.click(screen.getByTestId("grid-v2-host-add-page-host_y8m4k2qx7n3p"));
    await waitFor(() => {
      const focused = screen.getByTestId("grid-v2-shell").getAttribute("data-focused-tab-id");
      expect(focused).toBeTruthy();
      expect(screen.getByTestId(`grid-v2-toolbar-title-${focused}`)).toHaveTextContent(
        "grid",
      );
    });
  });

  it("wires Shell, resizable sidebar separator, offline host section, and live GridV2Footer", async () => {
    render(<GridV2HarnessPage />);

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-footer-branch")).toHaveTextContent("main"),
    );

    const sep = screen.getByRole("separator", { name: "Resize sidebar" });
    expect(sep).toHaveAttribute("aria-valuemin", "160");
    expect(sep).toHaveAttribute("aria-valuenow", "220");
    fireEvent.keyDown(sep, { key: "ArrowRight" });
    expect(sep).toHaveAttribute("aria-valuenow", "236");

    expect(screen.getByTestId("grid-v2-host-status-host_3ab5cd7ef9gh")).toHaveTextContent(
      "Offline",
    );
    fireEvent.click(screen.getByTestId("grid-v2-host-btn-host_3ab5cd7ef9gh"));
    expect(screen.getByTestId("grid-v2-host-offline-stage")).toHaveTextContent(
      "gpu-02 · Offline",
    );
    expect(screen.getByTestId("grid-v2-footer-host-btn")).toHaveTextContent("gpu-02");
  });

  it("focuses initialTabId on its current Page and Pane, and survives a same-host Tab move + remount", async () => {
    const { unmount } = render(
      <GridV2ShellEntry hosts={DEFAULT_HARNESS_HOSTS} initialTabId="tab_9fx2r6m3vw7b" />,
    );

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_6rv2t8yn4h5c",
      ),
    );
    expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      "tab_9fx2r6m3vw7b",
    );

    // Move tab_9fx2r6m3vw7b onto pg_3mx8k4qp9w2d, then remount a fresh shell (simulating restart)
    // with the exact same initialTabId.
    fireEvent.click(screen.getByTestId("grid-v2-overflow-tab_9fx2r6m3vw7b"));
    fireEvent.click(await screen.findByTestId("grid-v2-menu-move-tab_9fx2r6m3vw7b"));
    fireEvent.click(await screen.findByTestId("grid-v2-menu-move-page-pg_3mx8k4qp9w2d"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_3mx8k4qp9w2d",
      ),
    );

    unmount();

    render(
      <GridV2ShellEntry hosts={DEFAULT_HARNESS_HOSTS} initialTabId="tab_9fx2r6m3vw7b" />,
    );
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        "tab_9fx2r6m3vw7b",
      ),
    );
    expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-selected-page-id",
      "pg_3mx8k4qp9w2d",
    );
  });

  it("renders visible non-fallback error states for missing/retired Tabs, offline hosts, unregistered origins, and deeplink:error", async () => {
    const deeplinkListener: { cb: ((payload: unknown) => void) | null } = { cb: null };
    window.gridShell = {
      version: "4.1.0",
      platform: "linux",
      deeplink: {
        onError: (cb: (payload: unknown) => void) => {
          deeplinkListener.cb = cb;
          return () => {};
        },
      },
    };

    const { rerender } = render(
      <GridV2ShellEntry hosts={DEFAULT_HARNESS_HOSTS} initialTabId="tab_000000000000" />,
    );

    const errStage = await screen.findByTestId("grid-v2-tab-resolve-error");
    expect(errStage).toHaveAttribute("data-error-reason", "missing_tab");
    expect(screen.queryByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeNull();

    // Emit deeplink:error IPC event -> visible diagnostic banner without mutating active host.
    deeplinkListener.cb?.({
      reason: "unregistered_origin",
      message: "Unregistered Grid host origin: https://unknown.example.org",
      origin: "https://unknown.example.org",
      rawUrl: "grid://open?url=https%3A%2F%2Funknown.example.org%2Ftab_7kf3m9x2qp4d",
    });
    expect(await screen.findByTestId("grid-v2-deeplink-error")).toHaveTextContent(
      "https://unknown.example.org",
    );

    // Unregistered canonical URL fails visibly without falling back to active Host A.
    rerender(
      <GridV2ShellEntry
        hosts={DEFAULT_HARNESS_HOSTS}
        initialTargetUrl="https://unregistered.example.org/tab_7kf3m9x2qp4d"
      />,
    );
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-resolve-error")).toHaveAttribute(
        "data-error-reason",
        "unregistered_origin",
      ),
    );
    expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-host-id",
      "host_y8m4k2qx7n3p",
    );

    // Offline host target fails visibly without falling back to Host A.
    rerender(
      <GridV2ShellEntry
        hosts={DEFAULT_HARNESS_HOSTS}
        initialHostId="host_3ab5cd7ef9gh"
        initialTabId="tab_7kf3m9x2qp4d"
      />,
    );
    const offlineStage = await screen.findByTestId("grid-v2-host-offline-stage");
    expect(offlineStage).toHaveTextContent("gpu-02 · Offline");
    expect(offlineStage).toHaveTextContent("tab_7kf3m9x2qp4d");
  });

  it("switches cross-host via canonical HTTPS URL while preserving the previous host's layout", async () => {
    const hosts = [
      DEFAULT_HARNESS_HOSTS[0],
      {
        ...DEFAULT_HARNESS_HOSTS[1],
        canonicalUrl: "https://macbook.example.org",
      },
      DEFAULT_HARNESS_HOSTS[2],
    ];
    const { rerender } = render(<GridV2ShellEntry hosts={hosts} />);
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    // Select Scratch on Host A first.
    const hostASection = screen.getByTestId("grid-v2-host-section-host_y8m4k2qx7n3p");
    fireEvent.click(within(hostASection).getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_6rv2t8yn4h5c",
      ),
    );

    // Jump via canonical HTTPS URL for Host B.
    rerender(
      <GridV2ShellEntry
        hosts={hosts}
        initialTargetUrl="https://macbook.example.org/tab_3mn7pq5rs9tv"
      />,
    );
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-host-id",
        "host_9p3n7xq2k4m8",
      ),
    );
    expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      "tab_3mn7pq5rs9tv",
    );

    // Switching back to Host A confirms Host A's Scratch selection was preserved.
    fireEvent.click(screen.getByTestId("grid-v2-host-btn-host_y8m4k2qx7n3p"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-host-id",
        "host_y8m4k2qx7n3p",
      ),
    );
    expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-selected-page-id",
      "pg_6rv2t8yn4h5c",
    );
  });

  it("opens read-many Plan Tabs via sidebar & Plan Picker, keeps viewports isolated, and closes all Plan Tabs without stopping binding/operator", async () => {
    render(<GridV2HarnessPage />);
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toBeInTheDocument(),
    );

    // Pane + -> Plan opens Plan Picker (never sending empty project_ref)
    fireEvent.click(screen.getByTestId("grid-v2-pane-add-tab_8cj5t3b7hm2e"));
    fireEvent.click(await screen.findByTestId("grid-v2-pane-add-choice-plan"));
    expect(await screen.findByTestId("grid-v2-plan-picker")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("grid-v2-plan-picker-option-960a9fcf1722"));

    await waitFor(() => {
      const focused = screen.getByTestId("grid-v2-shell").getAttribute("data-focused-tab-id");
      expect(focused).toBeTruthy();
      expect(focused).not.toBe("tab_8cj5t3b7hm2e");
      expect(screen.getByTestId(`grid-v2-tab-view-${focused}`)).toHaveAttribute(
        "data-tab-kind",
        "plan",
      );
    });

    const secondPlanTabId = screen
      .getByTestId("grid-v2-shell")
      .getAttribute("data-focused-tab-id")!;

    // Switch second Plan Tab to list mode while first stays dag mode
    fireEvent.click(screen.getByTestId(`grid-v2-plan-mode-${secondPlanTabId}-list`));
    await waitFor(() =>
      expect(screen.getByTestId(`grid-v2-tab-view-${secondPlanTabId}`)).toHaveAttribute(
        "data-plan-mode",
        "list",
      ),
    );
    fireEvent.click(screen.getByTestId("grid-v2-pane-pill-tab_8cj5t3b7hm2e"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toHaveAttribute(
        "data-plan-mode",
        "dag",
      ),
    );

    // Close BOTH Plan Tabs -> immediate close (no active-work modal), Operator & Plan binding intact
    fireEvent.click(screen.getByTestId("grid-v2-close-tab-tab_8cj5t3b7hm2e"));
    await waitFor(() =>
      expect(screen.queryByTestId("grid-v2-tab-view-tab_8cj5t3b7hm2e")).toBeNull(),
    );
    expect(screen.queryByTestId("grid-v2-close-confirm")).toBeNull();

    fireEvent.click(screen.getByTestId(`grid-v2-pane-pill-close-${secondPlanTabId}`));
    await waitFor(() =>
      expect(screen.queryByTestId(`grid-v2-pane-pill-${secondPlanTabId}`)).toBeNull(),
    );
    expect(screen.queryByTestId("grid-v2-close-confirm")).toBeNull();

    // Bound Plan Operator badge on Operator terminal remains intact
    expect(screen.getByTestId("grid-v2-toolbar-operator-tab_7kf3m9x2qp4d")).toBeInTheDocument();
    const hostState = mockServer.getHostState("host_y8m4k2qx7n3p")!;
    expect(hostState.snapshot.workspace?.plan_bindings[0]?.operator_tab_id).toBe(
      "tab_7kf3m9x2qp4d",
    );

    // Sidebar plan click opens a fresh kind:plan Tab without navigating away
    fireEvent.click(within(screen.getByTestId("sidebar-plan-item-960a9fcf1722")).getByRole("link"));
    await waitFor(() => {
      const focused = screen.getByTestId("grid-v2-shell").getAttribute("data-focused-tab-id");
      expect(focused).toBeTruthy();
      expect(screen.getByTestId(`grid-v2-tab-view-${focused}`)).toHaveAttribute(
        "data-tab-kind",
        "plan",
      );
    });
  });

  it("opens ephemeral client-local Settings tab via Sidebar Settings, ⌘,, and Pane + with zero POST /api/grid/tabs and still renders/closes legacy persisted kind:settings tabs", async () => {
    window.gridShell = { version: "4.1.0", platform: "linux" };
    render(<GridV2HarnessPage />);
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    const createSettingsPostsBefore = mockServer.requestLog.filter(
      (r) =>
        r.method === "POST" &&
        r.path === "/api/grid/tabs" &&
        (r.body as { tab?: { kind?: string } })?.tab?.kind === "settings",
    ).length;

    // 1. Sidebar Settings opens ephemeral client-local Settings tab (not a persisted host tab)
    fireEvent.click(screen.getByTestId("grid-v2-nav-settings"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-client-view-settings")).toBeInTheDocument(),
    );
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-active-client-tab-id",
      "client:settings",
    );
    expect(screen.getByTestId("settings-surface")).toHaveAttribute("data-settings-mode", "tab");

    // Switch canonical sections inside the client-local Settings tab
    fireEvent.click(screen.getByTestId("grid-v2-client-settings-section-appearance"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-client-view-settings")).toHaveAttribute(
        "data-settings-section",
        "appearance",
      ),
    );
    expect(screen.getByRole("group", { name: "Theme mode" })).toBeInTheDocument();

    // Close client-local Settings tab and open via Pane + -> Settings
    fireEvent.click(screen.getByTestId("grid-v2-client-toolbar-close-client:settings"));
    await waitFor(() =>
      expect(screen.queryByTestId("grid-v2-client-view-settings")).toBeNull(),
    );
    fireEvent.click(screen.getByTestId("grid-v2-pane-add-tab_8cj5t3b7hm2e"));
    fireEvent.click(await screen.findByTestId("grid-v2-pane-add-choice-settings"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-client-view-settings")).toBeInTheDocument(),
    );
    fireEvent.click(screen.getByTestId("grid-v2-client-toolbar-close-client:settings"));

    // 2. Legacy persisted kind:settings tab (tab_5dq9g4k8ns3a) still renders & closes gracefully
    fireEvent.click(screen.getByTestId("grid-v2-pane-pill-tab_5dq9g4k8ns3a"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_5dq9g4k8ns3a")).toBeInTheDocument(),
    );
    fireEvent.click(screen.getByTestId("grid-v2-pane-pill-close-tab_5dq9g4k8ns3a"));
    await waitFor(() =>
      expect(screen.queryByTestId("grid-v2-pane-pill-tab_5dq9g4k8ns3a")).toBeNull(),
    );

    // 3. Switch to Scratch Page and trigger ⌘, -> opens ephemeral client-local Settings tab on "general"
    const hostASection = screen.getByTestId("grid-v2-host-section-host_y8m4k2qx7n3p");
    fireEvent.click(within(hostASection).getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_6rv2t8yn4h5c",
      ),
    );

    fireEvent.keyDown(window, { code: "Comma", key: ",", ctrlKey: true, shiftKey: true });
    await waitFor(() => {
      expect(screen.getByTestId("grid-v2-client-view-settings")).toHaveAttribute(
        "data-settings-section",
        "general",
      );
    });

    const createSettingsPostsAfter = mockServer.requestLog.filter(
      (r) =>
        r.method === "POST" &&
        r.path === "/api/grid/tabs" &&
        (r.body as { tab?: { kind?: string } })?.tab?.kind === "settings",
    ).length;
    expect(createSettingsPostsAfter).toBe(createSettingsPostsBefore);
  });

  it("follows terminal activity, split focus, inactive-page focus, and independent manual renames for automatic Tabs and Pages", async () => {
    render(<GridV2HarnessPage />);
    const hostASection = await screen.findByTestId("grid-v2-host-section-host_y8m4k2qx7n3p");

    // 1. Workspace + creates an automatic solo Page & terminal Tab (folder "grid", zero placement terms).
    fireEvent.click(screen.getByTestId("grid-v2-host-add-page-host_y8m4k2qx7n3p"));
    let pageId = "";
    let tab1Id = "";
    await waitFor(() => {
      const shell = screen.getByTestId("grid-v2-shell");
      pageId = shell.getAttribute("data-selected-page-id") ?? "";
      tab1Id = shell.getAttribute("data-focused-tab-id") ?? "";
      expect(pageId).toMatch(/^pg_/);
      expect(tab1Id).toMatch(/^tab_/);
      expect(screen.getByTestId(`grid-v2-toolbar-title-${tab1Id}`)).toHaveTextContent("grid");
    });

    const hostState = mockServer.getHostState("host_y8m4k2qx7n3p")!;
    expect(hostState.snapshot.workspace?.pages[pageId]?.title).toBe("");
    expect(hostState.snapshot.workspace?.tabs[tab1Id]?.title).toBe("");

    // 2. Split right -> 2nd automatic terminal Tab created and focused.
    fireEvent.click(screen.getByTestId(`grid-v2-split-h-${tab1Id}`));
    let tab2Id = "";
    await waitFor(() => {
      tab2Id = screen.getByTestId("grid-v2-shell").getAttribute("data-focused-tab-id") ?? "";
      expect(tab2Id).toMatch(/^tab_/);
      expect(tab2Id).not.toBe(tab1Id);
    });
    expect(hostState.snapshot.workspace?.tabs[tab2Id]?.title).toBe("");

    // Simulate live process updates on both Tabs without changing stored titles or rev.
    const revBeforeProcess = hostState.snapshot.workspace!.rev;
    hostState.snapshot.tabs![tab1Id].terminal!.foreground_comm = "vim";
    hostState.snapshot.tabs![tab2Id].terminal!.foreground_comm = "node";
    hostState.snapshot.tabs![tab2Id].terminal!.agent = {
      state: "active",
      agent_session: "claude:sess-live",
    };

    // Wait for the background reconcile poll to pick up live command & agent changes
    // WITHOUT rewriting stored titles or changing workspace.rev!
    await waitFor(
      () => {
        expect(screen.getByTestId(`grid-v2-toolbar-title-${tab1Id}`)).toHaveTextContent("vim");
        expect(screen.getByTestId(`grid-v2-toolbar-title-${tab2Id}`)).toHaveTextContent("Claude");
        expect(within(hostASection).getByTestId(`grid-v2-select-page-${pageId}`)).toHaveTextContent(
          "Claude",
        );
      },
      { timeout: 4500 },
    );
    expect(hostState.snapshot.workspace!.rev).toBe(revBeforeProcess);
    expect(hostState.snapshot.workspace?.pages[pageId]?.title).toBe("");
    expect(hostState.snapshot.workspace?.tabs[tab1Id]?.title).toBe("");
    expect(hostState.snapshot.workspace?.tabs[tab2Id]?.title).toBe("");

    // Focus tab1 -> automatic Page follows left split pane ("vim").
    fireEvent.mouseDown(screen.getByTestId(`grid-v2-tab-view-${tab1Id}`));
    await waitFor(() => {
      expect(within(hostASection).getByTestId(`grid-v2-select-page-${pageId}`)).toHaveTextContent(
        "vim",
      );
    });

    // Focus tab2 -> automatic Page follows right split pane ("Claude").
    fireEvent.mouseDown(screen.getByTestId(`grid-v2-tab-view-${tab2Id}`));
    await waitFor(() => {
      expect(within(hostASection).getByTestId(`grid-v2-select-page-${pageId}`)).toHaveTextContent(
        "Claude",
      );
    });

    // Switch to Scratch Page -> inactive auto Page remembers its own focus ("Claude")!
    fireEvent.click(within(hostASection).getByTestId("grid-v2-select-page-pg_6rv2t8yn4h5c"));
    await waitFor(() => {
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-selected-page-id",
        "pg_6rv2t8yn4h5c",
      );
    });
    expect(within(hostASection).getByTestId(`grid-v2-select-page-${pageId}`)).toHaveTextContent(
      "Claude",
    );

    // Switch back to auto Page and rename tab2 to "Terminal" (matches fallback!) via sidebar menu.
    fireEvent.click(within(hostASection).getByTestId(`grid-v2-select-page-${pageId}`));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute("data-selected-page-id", pageId),
    );
    fireEvent.click(within(hostASection).getByTestId(`grid-v2-row-actions-btn-${tab2Id}`));
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename" }));
    const tabRenameInput = within(hostASection).getByTestId(`grid-v2-rename-input-${tab2Id}`);
    fireEvent.change(tabRenameInput, { target: { value: "Terminal" } });
    fireEvent.keyDown(tabRenameInput, { key: "Enter" });

    // Manually renamed Tab supplies its name to the automatic Page and ignores live agent/command.
    await waitFor(() => {
      expect(hostState.snapshot.workspace?.tabs[tab2Id]?.title).toBe("Terminal");
      expect(hostState.snapshot.workspace?.pages[pageId]?.title).toBe("");
      expect(screen.getByTestId(`grid-v2-toolbar-title-${tab2Id}`)).toHaveTextContent("Terminal");
      expect(within(hostASection).getByTestId(`grid-v2-select-page-${pageId}`)).toHaveTextContent(
        "Terminal",
      );
    });

    // Manually rename the Page -> stays fixed when switching back to tab1 ("vim").
    fireEvent.click(within(hostASection).getByTestId(`grid-v2-page-actions-btn-${pageId}`));
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename Page" }));
    const pageRenameInput = within(hostASection).getByTestId(`grid-v2-rename-page-input-${pageId}`);
    fireEvent.change(pageRenameInput, { target: { value: "Fixed Work" } });
    fireEvent.keyDown(pageRenameInput, { key: "Enter" });
    await waitFor(() => {
      expect(hostState.snapshot.workspace?.pages[pageId]?.title).toBe("Fixed Work");
    });

    fireEvent.mouseDown(screen.getByTestId(`grid-v2-tab-view-${tab1Id}`));
    await waitFor(() => {
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute("data-focused-tab-id", tab1Id);
    });
    expect(within(hostASection).getByTestId(`grid-v2-select-page-${pageId}`)).toHaveTextContent(
      "Fixed Work",
    );
    expect(revBeforeProcess).toBeGreaterThan(0);
  });

  it("renders ONE single local transport failure banner without unmounting active Tab or losing focus, then clears on ready", async () => {
    const statusListener: { cb: ((p: unknown) => void) | null } = { cb: null };
    const refreshMock = vi.fn().mockResolvedValue({
      phase: "ready",
      available: true,
      canReachHosts: true,
      canReceiveLinks: false,
      tailscaleState: "ready",
      generation: 2,
      affectedHostCount: 0,
      hosts: {},
    });
    (window as { gridShell?: unknown }).gridShell = {
      version: "1.0.0",
      platform: "linux",
      transport: {
        getStatus: vi.fn().mockResolvedValue({
          phase: "ready",
          available: true,
          canReachHosts: true,
          canReceiveLinks: false,
          tailscaleState: "ready",
          generation: 1,
          affectedHostCount: 0,
          hosts: {},
        }),
        refresh: refreshMock,
        onStatusChanged: (cb: (p: unknown) => void) => {
          statusListener.cb = cb;
          return () => { statusListener.cb = null; };
        },
        onReconnect: () => () => {},
      },
    };

    render(<GridV2ShellEntry hosts={[DEFAULT_HARNESS_HOSTS[0]]} liveViews={false} />);
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        "tab_7kf3m9x2qp4d",
      ),
    );
    expect(screen.queryByTestId("grid-local-transport-banner")).toBeNull();

    // Local gridd stops/restarts -> ONE single banner reports 2 affected tailnet hosts, active Tab & focus stay mounted!
    statusListener.cb?.({
      phase: "restarting",
      available: true,
      canReachHosts: false,
      canReceiveLinks: false,
      tailscaleState: "starting",
      generation: 2,
      affectedHostCount: 2,
      hosts: {},
    });

    const banner = await screen.findByTestId("grid-local-transport-banner");
    expect(banner).toHaveAttribute("data-transport-phase", "restarting");
    expect(banner).toHaveAttribute("data-affected-hosts", "2");
    expect(screen.getAllByTestId("grid-local-transport-banner")).toHaveLength(1);
    expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      "tab_7kf3m9x2qp4d",
    );

    // Local gridd recovers -> banner clears cleanly while active Tab stays intact.
    statusListener.cb?.({
      phase: "ready",
      available: true,
      canReachHosts: true,
      canReceiveLinks: false,
      tailscaleState: "ready",
      generation: 2,
      affectedHostCount: 0,
      hosts: {},
    });

    await waitFor(() =>
      expect(screen.queryByTestId("grid-local-transport-banner")).toBeNull(),
    );
    expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-focused-tab-id",
      "tab_7kf3m9x2qp4d",
    );
  });

  it("mounts an always-live zero-host shell with sidebar, footer, and ephemeral Welcome/Settings tabs with zero API writes", async () => {
    const fetchSpy = vi.fn((_input?: RequestInfo | URL, _init?: RequestInit) =>
      Promise.reject(new Error("unexpected network call")),
    );
    vi.stubGlobal("fetch", fetchSpy);

    let registeredActions: PaletteAction[] = [];
    function PaletteProbe() {
      registeredActions = usePaletteActions();
      return null;
    }

    render(
      <PaletteActionsProvider globalActions={[]}>
        <PaletteProbe />
        <GridV2ShellEntry hosts={[]} liveViews={false} />
      </PaletteActionsProvider>,
    );

    // <Shell>, GridV2Sidebar, stage (ephemeral Welcome tab), and GridV2Footer all mount live
    expect(await screen.findByTestId("grid-v2-shell")).toBeInTheDocument();
    expect(screen.getByTestId("grid-sidebar")).toBeInTheDocument();
    expect(screen.getByTestId("grid-v2-sidebar-zero-hosts")).toHaveTextContent("No hosts connected");
    expect(screen.getByTestId("grid-v2-footer")).toBeInTheDocument();
    expect(screen.getByTestId("grid-v2-footer-host-btn")).toHaveTextContent("No hosts");

    // Ephemeral Welcome tab opens strictly in memory (client:welcome, never tab_<12>)
    const welcomePill = await screen.findByTestId("grid-v2-client-pill-client:welcome");
    expect(welcomePill).toHaveAttribute("data-client-tab", "true");
    expect(welcomePill).toHaveAttribute("data-client-tab-kind", "welcome");
    expect(welcomePill).toHaveAttribute("draggable", "false");
    expect(screen.getByTestId("grid-v2-client-view-welcome")).toBeInTheDocument();
    expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-active-client-tab-id",
      "client:welcome",
    );
    expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute("data-focused-tab-id", "");

    // Open link in Grid is NOT promoted as a startup hero button on Welcome
    expect(screen.queryByRole("button", { name: "Open link in Grid" })).toBeNull();
    // Strictly available via Cmd+K palette actions
    expect(registeredActions.some((a) => a.id === "grid-v2-open-link")).toBe(true);
    expect(registeredActions.map((a) => a.id)).toEqual(
      expect.arrayContaining([
        "client-tab-open-welcome",
        "grid-v2-open-settings-tab",
        "client-tab-open-host-overview",
        "client-tab-close-active",
      ]),
    );
    // No Copy Link / Copy Tab ID host actions on client-local tabs
    expect(registeredActions.some((a) => a.id === "grid-v2-copy-link")).toBe(false);
    expect(registeredActions.some((a) => a.id === "grid-v2-copy-tab-id")).toBe(false);

    // Zero fetches before opening SettingsSurface
    expect(fetchSpy).not.toHaveBeenCalled();

    // Sidebar footer Settings opens ephemeral client-local Settings tab while offline
    fireEvent.click(screen.getByTestId("grid-v2-nav-settings"));
    expect(await screen.findByTestId("grid-v2-client-view-settings")).toBeInTheDocument();
    expect(screen.getByTestId("grid-v2-client-pill-client:settings")).toHaveAttribute(
      "data-active",
      "true",
    );
    expect(screen.getByTestId("grid-v2-client-toolbar-badge")).toHaveTextContent("Client-local");

    // Close both client-local tabs via × buttons -> shell stays mounted & interactive
    fireEvent.click(screen.getByTestId("grid-v2-client-pill-close-client:settings"));
    expect(screen.queryByTestId("grid-v2-client-pill-client:settings")).toBeNull();
    expect(screen.getByTestId("grid-v2-client-view-welcome")).toBeInTheDocument();

    fireEvent.click(screen.getByTestId("grid-v2-client-pill-close-client:welcome"));
    expect(await screen.findByTestId("grid-v2-zero-hosts-empty")).toBeInTheDocument();

    // Sidebar Welcome footer button reopens Welcome cleanly
    fireEvent.click(screen.getByTestId("grid-v2-nav-welcome"));
    expect(await screen.findByTestId("grid-v2-client-view-welcome")).toBeInTheDocument();

    // Strictly zero /api/grid/* calls and zero POST mutations across the entire zero-host lifecycle
    const gridOrWriteCalls = fetchSpy.mock.calls.filter(([input, init]) => {
      const url = String(input);
      const method = ((init as RequestInit | undefined)?.method ?? "GET").toUpperCase();
      return url.includes("/api/grid/") || method !== "GET";
    });
    expect(gridOrWriteCalls).toEqual([]);
  });

  it("opens, docks, splits beside active pane, and closes client-local tabs alongside persisted host panes with zero state.db writes", async () => {
    let registeredActions: PaletteAction[] = [];
    function PaletteProbe() {
      registeredActions = usePaletteActions();
      return null;
    }

    render(
      <PaletteActionsProvider globalActions={[]}>
        <PaletteProbe />
        <GridV2HarnessPage />
      </PaletteActionsProvider>,
    );

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    const hostStateBefore = mockServer.getHostState("host_y8m4k2qx7n3p")!;
    const revBefore = hostStateBefore.snapshot.workspace!.rev;
    const writeRequestsBefore = mockServer.requestLog.filter(
      (r) => r.method === "POST",
    ).length;

    // Open Welcome via sidebar footer -> docks into active pane's tab bar with Local badge
    fireEvent.click(screen.getByTestId("grid-v2-nav-welcome"));
    expect(await screen.findByTestId("grid-v2-client-view-welcome")).toBeInTheDocument();
    expect(screen.getByTestId("grid-v2-client-pill-client:welcome")).toHaveAttribute(
      "data-client-tab",
      "true",
    );
    expect(screen.getByTestId("grid-v2-client-pill-badge-client:welcome")).toHaveTextContent(
      "Local",
    );
    // While client-local tab is focused solo/docked, Copy Link / Copy Tab ID are omitted
    expect(screen.queryByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d")).toBeNull();
    expect(registeredActions.some((a) => a.id === "grid-v2-copy-link")).toBe(false);
    expect(registeredActions.some((a) => a.id === "grid-v2-copy-tab-id")).toBe(false);

    // Open client-local Settings and Host Overview via Cmd+K palette actions
    registeredActions.find((a) => a.id === "grid-v2-open-settings-tab")?.onSelect();
    expect(await screen.findByTestId("grid-v2-client-view-settings")).toBeInTheDocument();

    registeredActions.find((a) => a.id === "client-tab-open-host-overview")?.onSelect();
    expect(await screen.findByTestId("grid-v2-client-view-host-overview")).toBeInTheDocument();
    expect(
      screen.getByTestId("grid-v2-client-pill-client:host-overview:host_y8m4k2qx7n3p"),
    ).toHaveTextContent("aws-01 · Host");

    // Toggle Split beside active pane -> live persisted Terminal + ComposeStrip sit beside client pane!
    fireEvent.click(screen.getByTestId("grid-v2-client-toggle-split"));
    expect(await screen.findByTestId("grid-v2-client-split-layout")).toBeInTheDocument();
    expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument();
    expect(screen.getByTestId("grid-v2-client-pane")).toBeInTheDocument();
    expect(screen.getByTestId("grid-v2-page-compose")).toBeInTheDocument();

    // Close all client tabs cleanly via × and palette action
    fireEvent.click(
      screen.getByTestId("grid-v2-client-pill-close-client:host-overview:host_y8m4k2qx7n3p"),
    );
    fireEvent.click(screen.getByTestId("grid-v2-client-pill-close-client:settings"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-client-view-welcome")).toBeInTheDocument(),
    );
    registeredActions.find((a) => a.id === "client-tab-close-active")?.onSelect();

    await waitFor(() => expect(screen.queryByTestId("grid-v2-client-pane")).toBeNull());
    expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument();

    // Strictly ZERO POST /api/grid/* mutations and unchanged workspace.rev
    const writeRequestsAfter = mockServer.requestLog.filter(
      (r) => r.method === "POST",
    ).length;
    expect(writeRequestsAfter).toBe(writeRequestsBefore);
    expect(hostStateBefore.snapshot.workspace!.rev).toBe(revBefore);
  });

  it("clears auto-opened bundled bootstrap Welcome/Recovery tabs across offline -> auth_required -> connected transitions and resolves initialTabId", async () => {
    setActiveHostConnection({
      hostId: null,
      durableHostId: null,
      name: null,
      origin: "",
      wsOrigin: "",
      canonicalUrl: null,
      mode: "bundled",
      negotiatedApiVersion: null,
      health: null,
      status: "offline",
      error: null,
      errorCode: null,
    });

    render(<GridV2ShellEntry initialTabId="tab_7kf3m9x2qp4d" liveViews={false} />);

    // Frame 1: pre-bootstrap bundled offline opens client:welcome without premature tabResolveError
    expect(await screen.findByTestId("grid-v2-client-view-welcome")).toBeInTheDocument();
    expect(screen.queryByTestId("grid-v2-tab-resolve-error")).toBeNull();

    // Frame 2: bootstrap resolves to auth_required -> replaces client:welcome with host-recovery showing host-recovery-auth-form
    act(() => {
      setActiveHostConnection({
        ...DEFAULT_HARNESS_HOSTS[0],
        status: "auth_required",
        error: "HTTP 401",
        errorCode: "auth_required",
      });
    });

    expect(await screen.findByTestId("host-recovery-auth-form")).toBeInTheDocument();
    expect(screen.queryByTestId("grid-v2-client-pill-client:welcome")).toBeNull();
    expect(screen.queryByTestId("grid-v2-tab-resolve-error")).toBeNull();

    // Frame 3: auth succeeds -> status transitions to connected -> auto-opened recovery closes, zero lingering Welcome tab, initialTabId resolves!
    act(() => {
      setActiveHostConnection({
        ...DEFAULT_HARNESS_HOSTS[0],
        status: "connected",
        error: null,
        errorCode: null,
      });
    });

    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );
    expect(screen.getByTestId("grid-v2-shell")).toHaveAttribute(
      "data-active-client-tab-id",
      "",
    );
    expect(screen.queryByTestId("grid-v2-client-pane")).toBeNull();
    expect(screen.queryByTestId("grid-v2-client-pill-client:welcome")).toBeNull();
    expect(screen.getByTestId("grid-v2-copy-link-tab_7kf3m9x2qp4d")).toBeEnabled();
  });

  it("auto-opens Welcome State C on a connected host with 0 Pages, allows closing without reopen loop, and yields when creating a Tab", async () => {
    const hostA = mockServer.getHostState("host_y8m4k2qx7n3p")!;
    hostA.snapshot = {
      ...hostA.snapshot,
      workspace: {
        ...hostA.snapshot.workspace!,
        page_order: [],
        pages: {},
        tabs: {},
        selected_page_id: undefined,
      },
      selection: { visible_tab_ids: [] },
      tabs: {},
    };

    render(<GridV2ShellEntry hosts={[DEFAULT_HARNESS_HOSTS[0]]} liveViews={false} />);

    expect(await screen.findByTestId("welcome-get-started-title")).toBeInTheDocument();
    expect(screen.getByTestId("welcome-tab")).toHaveAttribute(
      "data-welcome-state",
      "connected",
    );

    // Closable anytime without triggering a reopen loop
    fireEvent.click(screen.getByTestId("grid-v2-client-pill-close-client:welcome"));
    expect(await screen.findByTestId("grid-v2-empty")).toBeInTheDocument();
    expect(screen.queryByTestId("welcome-tab")).toBeNull();

    // Reopen Welcome and click "New Terminal or Agent" -> yields Welcome and renders the new Tab
    fireEvent.click(screen.getByTestId("grid-v2-nav-welcome"));
    expect(await screen.findByTestId("welcome-action-new-terminal")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("welcome-action-new-terminal"));

    await waitFor(() => {
      expect(screen.queryByTestId("welcome-tab")).toBeNull();
      expect(screen.getByTestId("grid-v2-shell")).not.toHaveAttribute(
        "data-selected-page-id",
        "",
      );
    });
  });

  it("renders non-blocking Per-Host Recovery inside the stage for auth_required/cert_error hosts while keeping healthy hosts clickable in GridV2Sidebar", async () => {
    const hostsWithErrors: HostConnection[] = [
      DEFAULT_HARNESS_HOSTS[0],
      {
        ...DEFAULT_HARNESS_HOSTS[2],
        hostId: "host_auth_err",
        durableHostId: "host_auth_err",
        name: "auth-box",
        origin: "https://auth-box.example.org",
        status: "auth_required",
        error: "HTTP 401 Unauthorized",
        errorCode: "unauthorized",
      },
      {
        ...DEFAULT_HARNESS_HOSTS[2],
        hostId: "host_tls_err",
        durableHostId: "host_tls_err",
        name: "tls-box",
        origin: "https://tls-box.example.org",
        status: "cert_error",
        error: "ERR_CERT_AUTHORITY_INVALID",
        errorCode: "ERR_CERT_AUTHORITY_INVALID",
      },
    ];

    render(<GridV2ShellEntry hosts={hostsWithErrors} liveViews={false} />);

    // Healthy Host A starts live
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );

    // Click auth-gated host in sidebar -> renders Per-Host Recovery strictly inside stage; sidebar stays live!
    fireEvent.click(screen.getByTestId("grid-v2-host-btn-host_auth_err"));
    expect(await screen.findByTestId("host-recovery-auth-form")).toBeInTheDocument();
    expect(screen.getByTestId("grid-sidebar")).toBeVisible();

    // Switch directly to TLS cert_error host via live sidebar
    fireEvent.click(screen.getByTestId("grid-v2-host-btn-host_tls_err"));
    await waitFor(() =>
      expect(screen.getByTestId("host-recovery-tab")).toHaveAttribute(
        "data-status",
        "cert_error",
      ),
    );
    expect(screen.queryByRole("button", { name: /bypass|proceed/i })).toBeNull();

    // Click healthy Host A back -> auto-opened recovery yields immediately, Host A workspace renders
    fireEvent.click(screen.getByTestId("grid-v2-host-btn-host_y8m4k2qx7n3p"));
    await waitFor(() =>
      expect(screen.getByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d")).toBeInTheDocument(),
    );
    expect(screen.queryByTestId("host-recovery-tab")).toBeNull();
  });
});
