import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { renderHook, act, waitFor, cleanup } from "@testing-library/react";
import type { ReactNode } from "react";
import { ToastProvider } from "@/components/toast";
import { useCloneHopWorkspace, useCreateWorkspace } from "./use-create-workspace";

const mockNavigate = vi.fn();

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => mockNavigate,
}));

vi.mock("@/api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/api/client")>();
  return {
    ...actual,
    bindPlan: vi.fn(),
  };
});

vi.mock("@/api/grid-v2-client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/api/grid-v2-client")>();
  return {
    ...actual,
    fetchGridV2Workspace: vi.fn(),
    createGridV2Page: vi.fn(),
  };
});

import * as client from "@/api/client";
import * as gridV2Client from "@/api/grid-v2-client";

const bindPlan = vi.mocked(client.bindPlan);
const fetchGridV2Workspace = vi.mocked(gridV2Client.fetchGridV2Workspace);
const createGridV2Page = vi.mocked(gridV2Client.createGridV2Page);

const HOST_ID = "host_y8m4k2qx7n3p";
const PAGE_ID = "pg_3mx8k4qp9w2d";
const TAB_ID = "tab_7kf3m9x2qp4d";

describe("useCreateWorkspace (Grid Pages v2)", () => {
  function Wrapper({ children }: { children: ReactNode }) {
    return <ToastProvider>{children}</ToastProvider>;
  }

  beforeEach(() => {
    vi.clearAllMocks();
    fetchGridV2Workspace.mockResolvedValue({
      store_state: "ok",
      workspace: {
        schema_version: 3,
        host_id: HOST_ID,
        rev: 3,
        updated_at: "2026-12-31T00:00:00Z",
        name: "dev-host",
        page_order: [],
        pages: {},
        tabs: {},
        plan_bindings: [],
      },
      selection: { selected_page_id: "", focused_tab_id: "", visible_tab_ids: [] },
      tabs: {},
      engine: { reachable: true, status: "running" },
    });
  });

  afterEach(() => {
    cleanup();
  });

  it("shell mode: creates Grid v2 solo Page with terminal Tab and navigates", async () => {
    createGridV2Page.mockResolvedValue({
      workspace: {
        schema_version: 3,
        host_id: HOST_ID,
        rev: 4,
        updated_at: "",
        name: "dev-host",
        page_order: [PAGE_ID],
        pages: {},
        tabs: {},
        plan_bindings: [],
      },
      page: {
        id: PAGE_ID,
        title: "api",
        focused_pane_id: "pane_01",
        focused_tab_id: TAB_ID,
        layout: { type: "pane", id: "pane_01", active_tab_id: TAB_ID, tab_ids: [TAB_ID] },
        created_at: "",
        updated_at: "",
      },
      tab: {
        id: TAB_ID,
        page_id: PAGE_ID,
        kind: "terminal",
        title: "Terminal",
        created_at: "",
        updated_at: "",
      },
      selection: { selected_page_id: PAGE_ID, focused_tab_id: TAB_ID, visible_tab_ids: [TAB_ID] },
      idempotent_replay: false,
    });

    const { result } = renderHook(() => useCreateWorkspace(), { wrapper: Wrapper });

    act(() => {
      result.current("api", "~/code/api");
    });

    await waitFor(() =>
      expect(mockNavigate).toHaveBeenCalledWith({
        to: "/workspace/$workspace/$tab",
        params: { workspace: HOST_ID, tab: TAB_ID },
      }),
    );
    expect(createGridV2Page).toHaveBeenCalledWith({
      expected_rev: 3,
      title: "api",
      tab: {
        kind: "terminal",
        title: "Terminal",
        terminal: { spawn: { cwd: "~/code/api" } },
      },
    });
  });

  it("binds plan to host_id when bindPlanSlug is provided", async () => {
    bindPlan.mockResolvedValue({
      workspace: HOST_ID,
      slug_id: "9a4f12e01234",
      name: "Grid Pages",
      previous: "",
    });
    createGridV2Page.mockResolvedValue({
      workspace: {
        schema_version: 3,
        host_id: HOST_ID,
        rev: 4,
        updated_at: "",
        name: "dev-host",
        page_order: [PAGE_ID],
        pages: {},
        tabs: {},
        plan_bindings: [],
      },
      page: {
        id: PAGE_ID,
        title: "api",
        focused_pane_id: "pane_01",
        focused_tab_id: TAB_ID,
        layout: { type: "pane", id: "pane_01", active_tab_id: TAB_ID, tab_ids: [TAB_ID] },
        created_at: "",
        updated_at: "",
      },
      tab: {
        id: TAB_ID,
        page_id: PAGE_ID,
        kind: "terminal",
        title: "Agent",
        created_at: "",
        updated_at: "",
      },
      selection: { selected_page_id: PAGE_ID, focused_tab_id: TAB_ID, visible_tab_ids: [TAB_ID] },
      idempotent_replay: false,
    });

    const { result } = renderHook(() => useCreateWorkspace(), { wrapper: Wrapper });
    act(() => {
      result.current("api", "~/code/api", "agent", { bindPlanSlug: "9a4f12e01234" });
    });

    await waitFor(() => expect(bindPlan).toHaveBeenCalledWith("9a4f12e01234", HOST_ID));
  });

  it("useCloneHopWorkspace creates a solo Page running hop clone", async () => {
    createGridV2Page.mockResolvedValue({
      workspace: {
        schema_version: 3,
        host_id: HOST_ID,
        rev: 4,
        updated_at: "",
        name: "dev-host",
        page_order: [PAGE_ID],
        pages: {},
        tabs: {},
        plan_bindings: [],
      },
      page: {
        id: PAGE_ID,
        title: "planner",
        focused_pane_id: "pane_01",
        focused_tab_id: TAB_ID,
        layout: { type: "pane", id: "pane_01", active_tab_id: TAB_ID, tab_ids: [TAB_ID] },
        created_at: "",
        updated_at: "",
      },
      tab: {
        id: TAB_ID,
        page_id: PAGE_ID,
        kind: "terminal",
        title: "planner",
        created_at: "",
        updated_at: "",
      },
      selection: { selected_page_id: PAGE_ID, focused_tab_id: TAB_ID, visible_tab_ids: [TAB_ID] },
      idempotent_replay: false,
    });

    const { result } = renderHook(() => useCloneHopWorkspace(), { wrapper: Wrapper });
    act(() => {
      result.current({ server: "planner", name: "planner" });
    });

    await waitFor(() =>
      expect(mockNavigate).toHaveBeenCalledWith({
        to: "/workspace/$workspace/$tab",
        params: { workspace: HOST_ID, tab: TAB_ID },
      }),
    );
  });
});
