/**
 * Unit tests for the ephemeral `<host> · Host` client-local tab
 * (`HostOverviewTab`) and `GridV2Sidebar` Restore pill + host info button.
 *
 * Covers:
 * - Host Overview rendering (Host Health + SystemCard + HostMetrics, Listening
 *   Services, Repos via hop) and omission of redundant Pages / Plans grids.
 * - Post-Reboot Restore card: grouped by Page, checkboxes, cwd, resumable-agent
 *   vs. fresh-shell badges, agent-resume toggle, Dismiss & reopen, `Respawn
 *   Selected` (`POST /api/grid/tabs/respawn-batch`), and inline partial-failure
 *   reporting without losing successful respawns.
 * - Sidebar `Restore N` pill & host info button opening `<host> · Host`.
 * - Listening Services 1-click `Open Webview Tab` (`/proxy/:port/`) on target host.
 * - `hop` Repos: filter, `Scan with hop` (with `-p` preview + apply), `+ New Page`
 *   in cloned repo, and `Clone & new` for uncloned repo.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  DEFAULT_HARNESS_HOSTS,
  GridV2ShellEntry,
} from "@/components/grid/v2/grid-v2-entry";
import {
  GridV2MockServer,
} from "@/test-utils/grid-v2-mock-server";
import { stubMatchMedia } from "@/test-utils/match-media";
import type { MetricsSnapshot, Service } from "@/types";
import type { HopReposResponse, HopScanResponse } from "@/api/client";

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => vi.fn(),
  useMatches: () => [],
}));

const mockGetHopRepos = vi.fn<() => Promise<HopReposResponse>>();
const mockScanHopRepos = vi.fn<
  (dir: string, opts?: number | { dryRun?: boolean }) => Promise<HopScanResponse>
>();
const mockGetHealth = vi.fn();
const mockGetDaemonAutostart = vi.fn();

vi.mock("@/api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/api/client")>();
  return {
    ...actual,
    getHopRepos: (...args: unknown[]) => mockGetHopRepos(...(args as [])),
    scanHopRepos: (dir: string, opts?: number | { dryRun?: boolean }) =>
      mockScanHopRepos(dir, opts),
    getHealth: (...args: unknown[]) => mockGetHealth(...(args as [])),
    getDaemonAutostart: (...args: unknown[]) =>
      mockGetDaemonAutostart(...(args as [])),
  };
});

let mockHostMetrics: MetricsSnapshot | null = null;
let mockHostServices: Service[] = [];

vi.mock("@/contexts/session-context", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/contexts/session-context")>();
  return {
    ...actual,
    useTailscale: () => null,
    useOptionalSessionContext: () => ({
      daemonVersion: "0.2.0",
      daemonStarted: Math.floor(Date.now() / 1000) - 3600,
      daemonPort: 6133,
      sessionsByServer: new Map(),
      restartNow: vi.fn().mockResolvedValue(undefined),
    }),
    useOptionalHostMetrics: () => mockHostMetrics,
    useOptionalHostServices: () => mockHostServices,
  };
});

vi.mock("@/contexts/plan-context", () => ({
  usePlanQueue: () => null,
}));

const HOST_A_ID = "host_y8m4k2qx7n3p";

const SAMPLE_METRICS: MetricsSnapshot = {
  hostname: "aws-01.internal",
  cpu: { samples: [18, 22, 24], current: 24, cores: 8 },
  memory: { used: 4 * 1024 ** 3, total: 16 * 1024 ** 3 },
  disk: { used: 40 * 1024 ** 3, total: 200 * 1024 ** 3 },
  load: { avg1: 0.42, avg5: 0.38, avg15: 0.31, cpus: 8 },
  uptime: 86400,
};

const SAMPLE_HOP_READY: HopReposResponse = {
  status: "ready",
  configPath: "/home/dev/.config/hop/hop.yaml",
  repos: [
    {
      name: "grid",
      group: "shllai",
      path: "/home/dev/code/shllai/grid",
      url: "git@github.com:shllai/grid.git",
      cloned: true,
    },
    {
      name: "planner",
      group: "acme",
      path: "/home/dev/code/acme/planner",
      url: "git@github.com:acme/planner.git",
      cloned: false,
    },
  ],
};

describe("HostOverviewTab & Sidebar Restore Pill (SHL-250)", () => {
  let mockServer: GridV2MockServer;

  beforeEach(() => {
    localStorage.clear();
    stubMatchMedia(() => false);
    mockServer = new GridV2MockServer({ richHarness: true });
    vi.stubGlobal("fetch", mockServer.createFetchMock());
    mockHostMetrics = SAMPLE_METRICS;
    mockHostServices = [
      { port: 80, process: "nginx" },
      { port: 5173, process: "vite" },
      { port: 3000, process: "node" },
    ];
    mockGetHopRepos.mockResolvedValue(SAMPLE_HOP_READY);
    mockScanHopRepos.mockResolvedValue({
      status: "ready",
      repos: SAMPLE_HOP_READY.repos,
      output: "+ would add: acme/rocket",
    });
    mockGetHealth.mockResolvedValue({
      status: "ok",
      version: "0.2.0",
      gmux: { available: true, version: "gmuxd version 0.4.1", running: 2 },
      tmux: { available: true, version: "tmux 3.4" },
    });
    mockGetDaemonAutostart.mockResolvedValue({
      supported: true,
      summary: "on (systemd user unit)",
    });
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    vi.clearAllMocks();
  });

  it("opens <host> · Host via sidebar host info button, renders Health/Services/Repos without Pages or Plans grids, and issues zero POST writes", async () => {
    render(
      <GridV2ShellEntry hosts={DEFAULT_HARNESS_HOSTS} liveViews={false} />,
    );

    // Wait for host A to load
    await screen.findByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d");
    const postCountBefore = mockServer.requestLog.filter(
      (r) => r.method === "POST",
    ).length;

    // No Restore pill when lost_terminal_count === 0
    expect(
      screen.queryByTestId(`grid-v2-host-restore-pill-${HOST_A_ID}`),
    ).toBeNull();

    // Click host info button on aws-01
    fireEvent.click(screen.getByTestId(`grid-v2-host-info-btn-${HOST_A_ID}`));

    const overview = await screen.findByTestId(
      "grid-v2-client-view-host-overview",
    );
    expect(overview).toBeInTheDocument();
    expect(
      screen.getByTestId(
        `grid-v2-client-pill-client:host-overview:${HOST_A_ID}`,
      ),
    ).toHaveTextContent("aws-01 · Host");

    // No Restore card when lost_terminal_count === 0
    expect(screen.queryByTestId("host-restore-card")).toBeNull();

    // Host Health: SystemCard + HostMetrics
    const healthSection = screen.getByTestId("host-overview-health-section");
    expect(within(healthSection).getByTestId("system-card-gmux")).toHaveTextContent(
      "gmuxd",
    );
    expect(within(healthSection).getByText("cpu")).toBeInTheDocument();
    expect(within(healthSection).getByText("mem")).toBeInTheDocument();

    // Listening Services: non-well-known ports ordered before well-known (<1024)
    const servicesSection = screen.getByTestId("host-overview-services-section");
    const serviceRows = within(servicesSection).getAllByTestId(
      /^host-service-row-/,
    );
    expect(serviceRows.map((el) => el.getAttribute("data-testid"))).toEqual([
      "host-service-row-3000",
      "host-service-row-5173",
      "host-service-row-80",
    ]);

    // Repos (hop)
    expect(await screen.findByTestId("host-hop-repo-grid")).toBeInTheDocument();
    expect(screen.getByTestId("host-hop-repo-planner")).toBeInTheDocument();

    // Dropped sections: zero Pages grid and zero Plans grid
    expect(screen.queryByTestId("host-plans-section")).toBeNull();
    expect(screen.queryByTestId(/^grid-page-card-/)).toBeNull();
    expect(screen.queryByTestId(/^client-host-overview-page-/)).toBeNull();

    // Strictly zero POST /api/grid/* writes on open
    const postCountAfter = mockServer.requestLog.filter(
      (r) => r.method === "POST",
    ).length;
    expect(postCountAfter).toBe(postCountBefore);
  });

  it("shows Restore N sidebar pill, opens directly to Post-Reboot Restore card, handles partial failures inline, and clears pill on full restore", async () => {
    // Mark 2 terminals as lost on aws-01: one resumable Claude agent, one fresh shell
    mockServer.markTerminalsLost(HOST_A_ID, [
      {
        tabId: "tab_7kf3m9x2qp4d",
        state: "restorable",
        lastCwd: "/home/dev/code/shllai/grid",
        resumableAgent: {
          agent: "claude",
          session_id: "sess_abc123",
          session_ref: "claude:sess_abc123",
        },
      },
      {
        tabId: "tab_9fx2r6m3vw7b",
        state: "exited",
        lastCwd: "/home/dev/scratch",
      },
    ]);
    // Inject a partial failure on the second terminal for the first batch call
    mockServer.setRespawnTabError(
      HOST_A_ID,
      "tab_9fx2r6m3vw7b",
      "gmuxd refused spawn: cwd unavailable",
    );

    render(
      <GridV2ShellEntry hosts={DEFAULT_HARNESS_HOSTS} liveViews={false} />,
    );

    // Sidebar displays Restore 2 pill for aws-01
    const restorePill = await screen.findByTestId(
      `grid-v2-host-restore-pill-${HOST_A_ID}`,
    );
    expect(restorePill).toHaveTextContent("Restore 2");

    // Click Restore 2 pill -> opens aws-01 · Host directly to Restore card
    fireEvent.click(restorePill);
    const card = await screen.findByTestId("host-restore-card");
    expect(card).toBeInTheDocument();
    expect(screen.getByTestId("host-restore-count")).toHaveTextContent(
      "2 lost terminals",
    );

    // Grouped by Page with badges & cwd
    expect(
      screen.getByTestId("host-restore-page-group-pg_3mx8k4qp9w2d"),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId("host-restore-page-group-pg_6rv2t8yn4h5c"),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId("host-restore-badge-tab_7kf3m9x2qp4d"),
    ).toHaveTextContent("Resume claude");
    expect(
      screen.getByTestId("host-restore-badge-tab_9fx2r6m3vw7b"),
    ).toHaveTextContent("Fresh shell");
    const cwdEl = screen.getByTestId("host-restore-cwd-tab_7kf3m9x2qp4d");
    expect(cwdEl).toHaveTextContent("~/code/shllai/grid");
    expect(cwdEl).toHaveAttribute("title", "/home/dev/code/shllai/grid");

    // Toggle label matches spec and defaults to checked
    const resumeToggle = screen.getByTestId(
      "host-restore-resume-toggle",
    ) as HTMLInputElement;
    expect(resumeToggle.checked).toBe(true);
    expect(
      screen.getByText(
        "Resume AI agent conversations at composer (no auto-send)",
      ),
    ).toBeInTheDocument();

    // Dismiss hides card, clicking sidebar Restore 2 pill re-opens it
    fireEvent.click(screen.getByTestId("host-restore-dismiss-btn"));
    expect(screen.queryByTestId("host-restore-card")).toBeNull();
    fireEvent.click(
      screen.getByTestId(`grid-v2-host-restore-pill-${HOST_A_ID}`),
    );
    expect(await screen.findByTestId("host-restore-card")).toBeInTheDocument();

    // Submit Respawn Selected -> partial failure: tab_7kf3m9x2qp4d succeeds, tab_9fx2r6m3vw7b fails inline
    fireEvent.click(screen.getByTestId("host-restore-respawn-btn"));

    await waitFor(() => {
      expect(
        screen.getByTestId("host-restore-error-tab_9fx2r6m3vw7b"),
      ).toHaveTextContent("gmuxd refused spawn: cwd unavailable");
    });

    // Successful respawn is preserved (tab_7kf3m9x2qp4d removed from lost list, pill decrements to Restore 1)
    expect(
      screen.queryByTestId("host-restore-tab-row-tab_7kf3m9x2qp4d"),
    ).toBeNull();
    expect(screen.getByTestId("host-restore-summary")).toHaveTextContent(
      "Respawned 1 terminal · 1 failed",
    );
    expect(
      screen.getByTestId(`grid-v2-host-restore-pill-${HOST_A_ID}`),
    ).toHaveTextContent("Restore 1");

    // Verify POST /api/grid/tabs/respawn-batch payload
    const batchReq = mockServer.requestLog.find(
      (r) =>
        r.method === "POST" && r.path === "/api/grid/tabs/respawn-batch",
    );
    expect(batchReq).toBeDefined();
    expect(batchReq!.body).toMatchObject({
      tab_ids: ["tab_7kf3m9x2qp4d", "tab_9fx2r6m3vw7b"],
      resume_agents: true,
    });

    // Clear injected error, toggle resume off, test Deselect all disables Respawn Selected, re-select, and retry -> pill & Restore card clear!
    mockServer.setRespawnTabError(HOST_A_ID, "tab_9fx2r6m3vw7b", null);
    fireEvent.click(screen.getByTestId("host-restore-select-all"));
    expect(screen.getByTestId("host-restore-respawn-btn")).toBeDisabled();
    fireEvent.click(screen.getByTestId("host-restore-checkbox-tab_9fx2r6m3vw7b"));
    expect(screen.getByTestId("host-restore-respawn-btn")).toBeEnabled();
    const activeResumeToggle = screen.getByTestId(
      "host-restore-resume-toggle",
    ) as HTMLInputElement;
    fireEvent.click(activeResumeToggle);
    expect(activeResumeToggle.checked).toBe(false);
    fireEvent.click(screen.getByTestId("host-restore-respawn-btn"));

    await waitFor(() => {
      expect(screen.queryByTestId("host-restore-card")).toBeNull();
      expect(
        screen.queryByTestId(`grid-v2-host-restore-pill-${HOST_A_ID}`),
      ).toBeNull();
    });

    const secondBatchReq = mockServer.requestLog
      .filter(
        (r) =>
          r.method === "POST" && r.path === "/api/grid/tabs/respawn-batch",
      )
      .at(-1);
    expect(secondBatchReq!.body).toMatchObject({
      tab_ids: ["tab_9fx2r6m3vw7b"],
      resume_agents: false,
    });
  });

  it("creates a Webview Tab (/proxy/:port/) on the target host in 1 click from Listening Services", async () => {
    render(
      <GridV2ShellEntry hosts={DEFAULT_HARNESS_HOSTS} liveViews={false} />,
    );
    await screen.findByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d");

    fireEvent.click(screen.getByTestId(`grid-v2-host-info-btn-${HOST_A_ID}`));
    await screen.findByTestId("host-overview-services-section");

    fireEvent.click(screen.getByTestId("host-service-open-webview-5173"));

    await waitFor(() => {
      const createReq = mockServer.requestLog.find(
        (r) =>
          r.method === "POST" &&
          r.path === "/api/grid/tabs" &&
          (r.body as { tab?: { kind?: string } })?.tab?.kind === "webview",
      );
      expect(createReq).toBeDefined();
      expect(createReq!.hostId).toBe(HOST_A_ID);
      expect(createReq!.body).toMatchObject({
        tab: {
          kind: "webview",
          title: "port-5173",
          webview: { url: "/proxy/5173/" },
        },
      });
    });

    // Client tab unfocuses so user sees their newly created Webview Tab in stage
    await waitFor(() => {
      expect(
        screen.queryByTestId("grid-v2-client-view-host-overview"),
      ).toBeNull();
    });
  });

  it("filters hop repos, previews & applies Scan with hop, and launches + New Page and Clone & new on the target host", async () => {
    render(
      <GridV2ShellEntry hosts={DEFAULT_HARNESS_HOSTS} liveViews={false} />,
    );
    await screen.findByTestId("grid-v2-tab-view-tab_7kf3m9x2qp4d");

    fireEvent.click(screen.getByTestId(`grid-v2-host-info-btn-${HOST_A_ID}`));
    await screen.findByTestId("host-hop-repo-grid");

    // Filter repos
    const filterInput = screen.getByTestId("host-hop-filter");
    fireEvent.change(filterInput, { target: { value: "plan" } });
    expect(screen.queryByTestId("host-hop-repo-grid")).toBeNull();
    expect(screen.getByTestId("host-hop-repo-planner")).toBeInTheDocument();
    fireEvent.change(filterInput, { target: { value: "" } });
    expect(screen.getByTestId("host-hop-repo-grid")).toBeInTheDocument();

    // Scan with hop -> Preview (-p) -> Apply now
    fireEvent.click(screen.getByTestId("host-hop-scan-toggle"));
    const scanBar = screen.getByTestId("host-hop-scan-bar");
    fireEvent.click(within(scanBar).getByRole("button", { name: "Preview (-p)" }));
    expect(await within(scanBar).findByText("+ would add: acme/rocket")).toBeInTheDocument();
    expect(mockScanHopRepos).toHaveBeenCalledWith("~/code", { dryRun: true });

    fireEvent.click(within(scanBar).getByRole("button", { name: "Apply now" }));
    await waitFor(() => {
      expect(mockScanHopRepos).toHaveBeenCalledWith("~/code", undefined);
    });

    // + New Page in cloned repo (`grid`)
    expect(screen.getByTestId("host-hop-launch-grid")).toHaveTextContent(
      "+ New Page",
    );
    fireEvent.click(screen.getByTestId("host-hop-launch-grid"));

    await waitFor(() => {
      const pageReq = mockServer.requestLog.find(
        (r) =>
          r.method === "POST" &&
          r.path === "/api/grid/pages" &&
          (r.body as { tab?: { terminal?: { spawn?: { cwd?: string } } } })?.tab
            ?.terminal?.spawn?.cwd === "/home/dev/code/shllai/grid",
      );
      expect(pageReq).toBeDefined();
      expect(pageReq!.hostId).toBe(HOST_A_ID);
    });

    // Reopen Host Overview and trigger Clone & new on uncloned repo (`planner`)
    fireEvent.click(screen.getByTestId(`grid-v2-host-info-btn-${HOST_A_ID}`));
    await screen.findByTestId("host-hop-launch-planner");
    expect(screen.getByTestId("host-hop-launch-planner")).toHaveTextContent(
      "Clone & new",
    );
    fireEvent.click(screen.getByTestId("host-hop-launch-planner"));

    await waitFor(() => {
      const cloneReq = mockServer.requestLog.find(
        (r) =>
          r.method === "POST" &&
          r.path === "/api/grid/pages" &&
          Array.isArray(
            (r.body as { tab?: { terminal?: { spawn?: { argv?: string[] } } } })
              ?.tab?.terminal?.spawn?.argv,
          ),
      );
      expect(cloneReq).toBeDefined();
      const argv = (
        cloneReq!.body as { tab: { terminal: { spawn: { argv: string[] } } } }
      ).tab.terminal.spawn.argv;
      expect(argv.join(" ")).toContain("hop clone 'planner'");
    });
  });
});
