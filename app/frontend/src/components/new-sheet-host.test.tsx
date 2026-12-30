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

vi.mock("@/api/grid-client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/api/grid-client")>();
  return {
    ...actual,
    fetchGridHost: vi.fn().mockResolvedValue({
      store_state: "ok",
      host: { schema_version: 1, rev: 1, updated_at: "", workspace_order: [], workspaces: {} },
      workspaces: [],
    }),
    createGridWorkspace: vi.fn().mockImplementation(async (req: { slug: string; name: string }) => ({
      host: { schema_version: 1, rev: 2, updated_at: "", workspace_order: ["ws_1"], workspaces: {} },
      workspace: {
        schema_version: 1,
        rev: 1,
        updated_at: "",
        id: "ws_1",
        slug: req.slug,
        name: req.name,
        mux_id: "ws_1",
        tab_order: [],
        tabs: {},
        surfaces: {},
        resources: {},
      },
      idempotent_replay: false,
    })),
    createGridTab: vi.fn().mockResolvedValue({
      workspace: {
        schema_version: 1,
        rev: 2,
        updated_at: "",
        id: "ws_1",
        slug: "billing",
        name: "billing",
        mux_id: "ws_1",
        tab_order: ["tab_1"],
        tabs: {},
        surfaces: {},
        resources: {},
      },
      tab: { id: "tab_1", title: "Terminal", layout: null },
      idempotent_replay: false,
    }),
  };
});
import { createGridWorkspace, createGridTab } from "@/api/grid-client";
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
      expect(createGridWorkspace).toHaveBeenCalledWith({
        expected_rev: 1,
        slug: "billing",
        name: "billing",
        default_cwd: "~/code/billing",
      }),
    );
    await waitFor(() =>
      expect(createGridTab).toHaveBeenCalledWith("ws_1", {
        expected_rev: 1,
        title: "Terminal",
        surface: { kind: "terminal", title: "Terminal", terminal: { cwd: "~/code/billing" } },
      }),
    );
    await waitFor(() =>
      expect(mockNavigate).toHaveBeenCalledWith({
        to: "/workspace/$workspace/$tab",
        params: { workspace: "billing", tab: "tab_1" },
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
      expect(createGridWorkspace).toHaveBeenCalledWith({
        expected_rev: 1,
        slug: "planner",
        name: "planner",
        default_cwd: "~/code/planner",
      }),
    );
  });

  it("Workspace level with bindPlanSlug: auto-binds newly created workspace to the plan", async () => {
    renderHost({ level: "workspace", bindPlanSlug: "9a4f12e01234" });
    const folder = await folderField();
    fireEvent.change(folder, { target: { value: "~/code/billing" } });
    fireEvent.keyDown(folder, { key: "Enter" });

    await waitFor(() =>
      expect(createGridWorkspace).toHaveBeenCalledWith({
        expected_rev: 1,
        slug: "billing",
        name: "billing",
        default_cwd: "~/code/billing",
        plan_project: "9a4f12e01234",
      }),
    );
    await waitFor(() => expect(bindPlan).toHaveBeenCalledWith("9a4f12e01234", "billing"));
  });
});
