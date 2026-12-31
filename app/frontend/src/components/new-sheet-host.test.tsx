import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, fireEvent, cleanup, waitFor } from "@testing-library/react";
import { NewSheetHost } from "./new-sheet-host";
import { NewSheetProvider, useNewSheet } from "@/contexts/new-sheet-context";
import { StandaloneSessionContextProvider } from "@/contexts/session-context";
import { ToastProvider } from "@/components/toast";
import * as client from "@/api/client";
import type { NewSheetRequest } from "@/lib/new-sheet";
import type { ProjectSession, WindowInfo } from "@/types";

const mockNavigate = vi.fn();
let mockMatches: Array<{ params: Record<string, string> }> = [];

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => mockNavigate,
  useMatches: () => mockMatches,
}));

vi.mock("@/api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/api/client")>();
  return {
    ...actual,
    bindPlan: vi.fn(),
    getWorktrees: vi.fn(),
    getDirectories: vi.fn(),
    getHopRepos: vi.fn(),
    cloneHopRepo: vi.fn(),
  };
});

vi.mock("@/api/grid-v2-client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/api/grid-v2-client")>();
  return {
    ...actual,
    fetchGridV2Workspace: vi.fn().mockResolvedValue({
      store_state: "ok",
      workspace: {
        schema_version: 3,
        host_id: "host_y8m4k2qx7n3p",
        rev: 1,
        updated_at: "",
        name: "dev-host",
        page_order: [],
        pages: {},
        tabs: {},
        plan_bindings: [],
      },
      selection: { selected_page_id: "", focused_tab_id: "", visible_tab_ids: [] },
      tabs: {},
      engine: { reachable: true, status: "running" },
    }),
    createGridV2Page: vi.fn().mockImplementation(async (req: { title?: string }) => ({
      workspace: {
        schema_version: 3,
        host_id: "host_y8m4k2qx7n3p",
        rev: 2,
        updated_at: "",
        name: "dev-host",
        page_order: ["pg_3mx8k4qp9w2d"],
        pages: {},
        tabs: {},
        plan_bindings: [],
      },
      page: {
        id: "pg_3mx8k4qp9w2d",
        title: req.title ?? "Page",
        focused_pane_id: "pane_01",
        focused_tab_id: "tab_7kf3m9x2qp4d",
        layout: { type: "pane", id: "pane_01", active_tab_id: "tab_7kf3m9x2qp4d", tab_ids: ["tab_7kf3m9x2qp4d"] },
        created_at: "",
        updated_at: "",
      },
      tab: {
        id: "tab_7kf3m9x2qp4d",
        page_id: "pg_3mx8k4qp9w2d",
        kind: "terminal",
        title: "Terminal",
        created_at: "",
        updated_at: "",
      },
      selection: {
        selected_page_id: "pg_3mx8k4qp9w2d",
        focused_tab_id: "tab_7kf3m9x2qp4d",
        visible_tab_ids: ["tab_7kf3m9x2qp4d"],
      },
      idempotent_replay: false,
    })),
  };
});
import { createGridV2Page } from "@/api/grid-v2-client";
const bindPlan = client.bindPlan as unknown as ReturnType<typeof vi.fn>;
const getWorktrees = client.getWorktrees as unknown as ReturnType<typeof vi.fn>;
const getDirectories = client.getDirectories as unknown as ReturnType<typeof vi.fn>;
const getHopRepos = client.getHopRepos as unknown as ReturnType<typeof vi.fn>;
const cloneHopRepo = client.cloneHopRepo as unknown as ReturnType<typeof vi.fn>;

function win(id: string, path: string, active = false): WindowInfo {
  return {
    windowId: id,
    index: 0,
    name: id,
    worktreePath: path,
    activity: "idle",
    isActiveWindow: active,
    activityTimestamp: 0,
  } as WindowInfo;
}

const sessions = [
  { name: "hexokit", windows: [win("@1", "/home/u/code/hexokit", true)] },
  { name: "docs", windows: [win("@2", "/home/u/code/docs", true)] },
] as ProjectSession[];

function Opener({ request }: { request: NewSheetRequest }) {
  const { openNewSheet } = useNewSheet();
  return <button onClick={() => openNewSheet(request)}>open</button>;
}

function renderHost(request: NewSheetRequest, opts?: { currentServer?: string | null; sessionsByServer?: Map<string, ProjectSession[]>; markServerPending?: (n: string) => void }) {
  render(hostTree(request, opts));
  fireEvent.click(screen.getByText("open"));
}

function hostTree(request: NewSheetRequest, opts?: { currentServer?: string | null; sessionsByServer?: Map<string, ProjectSession[]>; markServerPending?: (n: string) => void }) {
  return (
    <ToastProvider>
      <StandaloneSessionContextProvider
        value={{
          currentServer: opts?.currentServer === undefined ? "rk-dev" : opts.currentServer,
          sessionsByServer: opts?.sessionsByServer ?? new Map([["rk-dev", sessions]]),
          servers: [{ name: "rk-dev" } as client.ServerInfo, { name: "api" } as client.ServerInfo],
          markServerPending: opts?.markServerPending ?? vi.fn(),
          refreshServers: vi.fn(),
        }}
      >
        <NewSheetProvider>
          <Opener request={request} />
          <NewSheetHost />
        </NewSheetProvider>
      </StandaloneSessionContextProvider>
    </ToastProvider>
  );
}

async function folderField() {
  return (await screen.findByRole("combobox", { name: "Folder" })) as HTMLInputElement;
}

describe("NewSheetHost", () => {
  beforeEach(() => {
    mockNavigate.mockReset();
    mockMatches = [];
    bindPlan.mockReset().mockResolvedValue({
      workspace: "billing",
      slug_id: "9a4f12e01234",
      name: "Multi-Host Sync",
      previous: "",
    });
    getWorktrees.mockReset().mockResolvedValue({ repo: "", worktrees: [] });
    getDirectories.mockReset().mockResolvedValue([]);
    getHopRepos.mockReset().mockResolvedValue({ status: "missing", repos: [] });
    cloneHopRepo.mockReset().mockResolvedValue({
      ok: true,
      repo: { name: "planner", path: "/home/u/code/planner", url: "", group: "sahil87", cloned: true },
    });
    Element.prototype.scrollIntoView = vi.fn();
  });
  afterEach(cleanup);

  it("renders nothing until opened", () => {
    render(
      <ToastProvider>
        <StandaloneSessionContextProvider value={{}}>
          <NewSheetProvider>
            <NewSheetHost />
          </NewSheetProvider>
        </StandaloneSessionContextProvider>
      </ToastProvider>,
    );
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("Workspace level: creates Grid workspace + terminal tab and navigates directly to /workspace/$workspace/$tab", async () => {
    mockMatches = [{ params: { window: "@1" } }];
    renderHost({ level: "workspace" });
    const folder = await folderField();
    fireEvent.change(folder, { target: { value: "~/code/billing" } });
    fireEvent.keyDown(folder, { key: "Enter" });

    await waitFor(() =>
      expect(createGridV2Page).toHaveBeenCalledWith({
        expected_rev: 1,
        title: "billing",
        tab: { kind: "terminal", title: "Terminal", terminal: { spawn: { cwd: "~/code/billing" } } },
      }),
    );
    await waitFor(() =>
      expect(mockNavigate).toHaveBeenCalledWith({
        to: "/workspace/$workspace/$tab",
        params: { workspace: "host_y8m4k2qx7n3p", tab: "tab_7kf3m9x2qp4d" },
      }),
    );
  });

  it("an existing workspace name from the live server list blocks Create", async () => {
    renderHost({ level: "workspace" });
    const folder = await folderField();
    fireEvent.change(folder, { target: { value: "~/code/api" } });
    expect(screen.getByLabelText("Preview").textContent).toContain("New workspace api-2");
    fireEvent.keyDown(folder, { key: "Enter", ctrlKey: true });
    fireEvent.change(screen.getByRole("textbox", { name: "Workspace name" }), { target: { value: "api" } });
    expect(screen.getByText("A workspace named api already exists")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Create workspace/ })).toBeDisabled();
  });

  it("clones an uncloned hop repo before creating the workspace", async () => {
    getHopRepos.mockResolvedValue({
      status: "ready",
      repos: [{ name: "planner", path: "/home/u/code/planner", url: "", group: "sahil87", cloned: false }],
    });
    renderHost({ level: "workspace" });
    const row = await screen.findByRole("option", { name: /~\/code\/planner/ });
    fireEvent.click(row);
    fireEvent.click(screen.getByRole("button", { name: /Create workspace/ }));

    await waitFor(() => expect(cloneHopRepo).toHaveBeenCalledWith("planner"));
    await waitFor(() =>
      expect(createGridV2Page).toHaveBeenCalledWith({
        expected_rev: 1,
        title: "planner",
        tab: { kind: "terminal", title: "Terminal", terminal: { spawn: { cwd: "~/code/planner" } } },
      }),
    );
  });

  it("Workspace level with bindPlanSlug: auto-binds newly created workspace to the plan", async () => {
    renderHost({ level: "workspace", bindPlanSlug: "9a4f12e01234" });
    const folder = await folderField();
    fireEvent.change(folder, { target: { value: "~/code/billing" } });
    fireEvent.keyDown(folder, { key: "Enter" });

    await waitFor(() =>
      expect(createGridV2Page).toHaveBeenCalledWith({
        expected_rev: 1,
        title: "billing",
        tab: { kind: "terminal", title: "Terminal", terminal: { spawn: { cwd: "~/code/billing" } } },
      }),
    );
    await waitFor(() => expect(bindPlan).toHaveBeenCalledWith("9a4f12e01234", "host_y8m4k2qx7n3p"));
  });
});
