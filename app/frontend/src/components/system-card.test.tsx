import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, cleanup, fireEvent, waitFor } from "@testing-library/react";
import type { ProjectSession } from "@/types";
import type { SessionContextType } from "@/contexts/session-context";
import { StandaloneSessionContextProvider } from "@/contexts/session-context";
import { ToastProvider } from "@/components/toast";

// --- Router mock: capture navigate calls. ---
const navigateMock = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigateMock,
}));

// Partial mock: autostart and health getters are replaced so DAEMON_SERVER and
// the rest of the client keep their real values.
const getDaemonAutostartMock = vi.fn();
const getHealthMock = vi.fn();
vi.mock("@/api/client", async (importActual) => ({
  ...(await importActual<typeof import("@/api/client")>()),
  getDaemonAutostart: () => getDaemonAutostartMock(),
  getHealth: () => getHealthMock(),
}));

import type { ReconciledWorkspaceV2 } from "@/types/grid-v2";
import { SystemCard } from "./system-card";

function daemonWindow(windowId: string, name: string, isActiveWindow = false) {
  return {
    windowId,
    index: 0,
    name,
    worktreePath: "/tmp",
    activity: "idle" as const,
    isActiveWindow,
    activityTimestamp: 0,
  };
}

function renderCard(
  overrides: Partial<SessionContextType> = {},
  hostData?: ReconciledWorkspaceV2 | null,
) {
  return render(
    <ToastProvider>
      <StandaloneSessionContextProvider
        value={{
          daemonVersion: "3.9.1",
          daemonStarted: Math.floor(Date.now() / 1000) - 90000, // 1d 1h ago
          daemonPort: 3000,
          sessionsByServer: new Map(),
          ...overrides,
        }}
      >
        <SystemCard hostData={hostData} />
      </StandaloneSessionContextProvider>
    </ToastProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  getDaemonAutostartMock.mockRejectedValue(new Error("404"));
  getHealthMock.mockResolvedValue({
    status: "ok",
    hostname: "test-host",
    product: "Grid",
    gmux: { available: true, version: "gmuxd version v0.1.3", running: 2 },
    tmux: { available: true, version: "tmux 3.8a-hk4", optional: true },
  });
});

afterEach(() => {
  cleanup();
});

describe("SystemCard — daemon line", () => {
  it("renders version, uptime, and port from the context fields", () => {
    renderCard();
    const card = screen.getByLabelText("Grid system");
    expect(card).toHaveTextContent("v3.9.1");
    expect(card).toHaveTextContent("up 1d 1h");
    expect(card).toHaveTextContent(":3000");
  });

  it("omits the uptime and port segments when the fields are null (older daemon) — no NaN/0 garbage", () => {
    renderCard({ daemonStarted: null, daemonPort: null });
    const card = screen.getByLabelText("Grid system");
    expect(card).toHaveTextContent("v3.9.1");
    expect(card).not.toHaveTextContent("up");
    expect(card).not.toHaveTextContent(":3000");
    expect(card).not.toHaveTextContent("NaN");
  });

  it("Restart invokes the context's restartNow()", () => {
    const restartNow = vi.fn().mockResolvedValue({ status: "ok" });
    renderCard({ restartNow });
    fireEvent.click(screen.getByRole("button", { name: "Restart" }));
    expect(restartNow).toHaveBeenCalledTimes(1);
  });

  it("a rejected restartNow surfaces a toast (not an unhandled rejection)", async () => {
    const restartNow = vi.fn().mockRejectedValue(new Error("409 dev build"));
    renderCard({ restartNow });
    fireEvent.click(screen.getByRole("button", { name: "Restart" }));
    expect(restartNow).toHaveBeenCalledTimes(1);
    expect(await screen.findByText("409 dev build")).toBeInTheDocument();
  });
});

describe("SystemCard — service rows", () => {
  it("derives running statuses from the daemon server's sessions without dead View links", () => {
    const sessions: ProjectSession[] = [
      { name: "grid-jobs", windows: [daemonWindow("@7", "job-a", true)] },
      { name: "grid-code-server", windows: [daemonWindow("@9", "code")] },
    ];
    renderCard({ sessionsByServer: new Map([["grid-daemon", sessions]]) });

    expect(screen.getByText("jobs")).toBeInTheDocument();
    expect(screen.getByText("1 job")).toBeInTheDocument();
    expect(screen.getByText("up")).toBeInTheDocument();
    expect(screen.queryByText("remotes")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "View" })).not.toBeInTheDocument();
  });

  it("renders absent sibling sessions as not-running", () => {
    renderCard({ sessionsByServer: new Map([["grid-daemon", []]]) });

    expect(screen.getAllByText("not running")).toHaveLength(2);
    expect(screen.queryByRole("button", { name: "View" })).not.toBeInTheDocument();
  });

  it("renders all rows not-running when the daemon server is unattached (no session data)", () => {
    renderCard({ sessionsByServer: new Map() });

    expect(screen.getAllByText("not running")).toHaveLength(2);
  });

  it("mixes running and not-running rows independently", () => {
    const sessions: ProjectSession[] = [
      { name: "grid-jobs", windows: [daemonWindow("@7", "job-a", true)] },
    ];
    renderCard({ sessionsByServer: new Map([["grid-daemon", sessions]]) });

    expect(screen.getByText("1 job")).toBeInTheDocument();
    expect(screen.getAllByText("not running")).toHaveLength(1);
  });

  it("renders gmuxd primary row above jobs/code-server and tmux (optional) below, and handles degraded status", async () => {
    const okHost: ReconciledWorkspaceV2 = {
      store_state: "ok",
      workspace: {
        schema_version: 3,
        host_id: "host_y8m4k2qx7n3p",
        rev: 1,
        updated_at: "",
        name: "test-host",
        page_order: [],
        pages: {},
        tabs: {},
        plan_bindings: [],
      },
      selection: { selected_page_id: "", focused_tab_id: "", visible_tab_ids: [] },
      tabs: {},
      engine: { reachable: true, status: "running" },
    };
    renderCard({}, okHost);

    const gm = await screen.findByTestId("system-card-gmux");
    expect(gm).toHaveTextContent("gmuxd");
    expect(gm).toHaveTextContent("v0.1.3 · 2 active · store ok");

    const tm = screen.getByTestId("system-card-tmux");
    expect(tm).toHaveTextContent("tmux (optional)");
    expect(tm).toHaveTextContent("tmux 3.8a-hk4 · internal services");

    const jobsLabel = screen.getByText("jobs");
    expect(gm.compareDocumentPosition(jobsLabel) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(jobsLabel.compareDocumentPosition(tm) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    cleanup();
    getHealthMock.mockResolvedValueOnce({
      status: "ok",
      hostname: "test-host",
      product: "Grid",
      gmux: { available: false, running: 0 },
      tmux: { available: false, optional: true },
    });
    const degradedHost: ReconciledWorkspaceV2 = {
      store_state: "corrupt",
      selection: { selected_page_id: "", focused_tab_id: "", visible_tab_ids: [] },
      tabs: {},
      engine: { reachable: false, status: "engine_lost" },
    };
    renderCard({}, degradedHost);

    const gmDegraded = await screen.findByTestId("system-card-gmux");
    expect(gmDegraded).toHaveTextContent("unavailable · store corrupt");
    expect(gmDegraded.querySelector("span:last-child")?.className).toContain("text-signal-yellow");
    expect(screen.getByTestId("system-card-tmux")).toHaveTextContent("not installed · optional");
  });
});

describe("SystemCard — autostart row", () => {
  it("renders the daemon's summary for an on (boot) state", async () => {
    getDaemonAutostartMock.mockResolvedValue({ supported: true, summary: "on (boot)" });
    renderCard();
    const row = await screen.findByTestId("system-card-autostart");
    expect(row).toHaveTextContent("autostart");
    expect(row).toHaveTextContent("on (boot)");
  });

  it("renders the macOS login-only summary verbatim", async () => {
    getDaemonAutostartMock.mockResolvedValue({
      supported: true,
      summary: "login only (not boot)",
    });
    renderCard();
    const row = await screen.findByTestId("system-card-autostart");
    expect(row).toHaveTextContent("autostart");
    expect(row).toHaveTextContent("login only (not boot)");
    expect(row).not.toHaveTextContent("grid daemon supervise on");
  });

  it.each([
    "off",
    "off (lingering is off)",
    "off (lingering unknown)",
    "off (registered but disabled)",
  ])("appends the enable command to %s", async (summary) => {
    getDaemonAutostartMock.mockResolvedValue({ supported: true, summary });
    renderCard();
    expect(await screen.findByTestId("system-card-autostart")).toHaveTextContent(
      `${summary} — grid daemon supervise on`,
    );
  });

  it("renders 'unavailable' with the reason inline when the platform has no backend", async () => {
    getDaemonAutostartMock.mockResolvedValue({
      supported: false,
      summary: "unavailable",
      error: "daemon autostart is not supported on darwin (supported: linux)",
    });
    renderCard();
    expect(await screen.findByTestId("system-card-autostart")).toHaveTextContent(
      "unavailable — daemon autostart is not supported on darwin (supported: linux)",
    );
  });

  it("renders bare 'unavailable' when the daemon sent no reason", async () => {
    getDaemonAutostartMock.mockResolvedValue({ supported: false, summary: "unavailable" });
    renderCard();
    const row = await screen.findByTestId("system-card-autostart");
    expect(row).toHaveTextContent(/autostart\s*unavailable$/);
  });

  it("has no control: no button or link inside the row", async () => {
    getDaemonAutostartMock.mockResolvedValue({ supported: true, summary: "off" });
    renderCard();
    const row = await screen.findByTestId("system-card-autostart");
    expect(row.querySelector("button, a")).toBeNull();
  });

  it("hides the row when the fetch rejects and leaves the rest of the card intact", async () => {
    renderCard({ sessionsByServer: new Map([["grid-daemon", []]]) });
    await waitFor(() => expect(getDaemonAutostartMock).toHaveBeenCalledTimes(1));
    expect(screen.queryByTestId("system-card-autostart")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Grid system")).toHaveTextContent("v3.9.1");
    expect(screen.getAllByText("not running")).toHaveLength(2);
  });

  it("fetches the autostart state exactly once on mount, with no polling", async () => {
    getDaemonAutostartMock.mockResolvedValue({ supported: true, summary: "on (boot)" });
    const { rerender } = renderCard();
    await screen.findByTestId("system-card-autostart");
    rerender(
      <ToastProvider>
        <StandaloneSessionContextProvider value={{ daemonVersion: "3.9.1", sessionsByServer: new Map() }}>
          <SystemCard />
        </StandaloneSessionContextProvider>
      </ToastProvider>,
    );
    expect(getDaemonAutostartMock).toHaveBeenCalledTimes(1);
  });
});
