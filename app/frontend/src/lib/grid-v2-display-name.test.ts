import { describe, expect, it } from "vitest";
import type { PageV2, ReconciledTabV2, TabV2, WorkspaceDocV2 } from "@/types/grid-v2";
import {
  hasCustomPageTitle,
  hasCustomTabTitle,
  resolvePageDisplayTitle,
  resolvePageSelectedTabId,
  resolveTabDisplayTitle,
} from "./grid-v2-display-name";

const NOW = "2026-12-31T12:00:00Z";

function makeTerminalTab(overrides: Partial<TabV2> = {}): TabV2 {
  return {
    id: "tab_7kf3m9x2qp4d",
    page_id: "pg_3mx8k4qp9w2d",
    kind: "terminal",
    title: "",
    terminal: { spawn: { cwd: "/home/ubuntu/code/shllai/grid" } },
    created_at: NOW,
    updated_at: NOW,
    ...overrides,
  };
}

describe("grid-v2-display-name", () => {
  it("resolves automatic terminal Tab priority: agent > foreground_comm > cwd > Terminal", () => {
    const tab = makeTerminalTab();

    // Agent wins over node runtime comm and cwd
    expect(
      resolveTabDisplayTitle(tab, {
        state: "live",
        foreground_comm: "node",
        cwd: "/home/ubuntu/code/shllai/grid",
        agent: { state: "active", agent_session: "claude:sess-1" },
      }),
    ).toBe("Claude");

    // Idle agent still wins under Claude Linux semver comm
    expect(
      resolveTabDisplayTitle(tab, {
        state: "live",
        foreground_comm: "2.1.76",
        cwd: "/home/ubuntu/code/shllai/grid",
        agent: { state: "idle", agent_session: "claude:sess-1" },
      }),
    ).toBe("Claude");

    // Known CLI comm without sidecar
    expect(
      resolveTabDisplayTitle(tab, {
        state: "live",
        foreground_comm: "/usr/local/bin/pi",
        cwd: "/home/ubuntu/code/shllai/grid",
      }),
    ).toBe("Pi");

    // Non-shell foreground executable wins over cwd
    expect(
      resolveTabDisplayTitle(tab, {
        state: "live",
        foreground_comm: "vim",
        cwd: "/home/ubuntu/code/shllai/grid",
      }),
    ).toBe("vim");

    // Stale idle agent sidecar does not mask vim
    expect(
      resolveTabDisplayTitle(tab, {
        state: "live",
        foreground_comm: "vim",
        shell_pid: 100,
        foreground_pid: 200,
        cwd: "/home/ubuntu/code/shllai/grid",
        agent: { state: "idle", pid: 150, agent_session: "claude:old" },
      }),
    ).toBe("vim");

    // Shell back in foreground ignores stale idle agent sidecar -> current folder
    expect(
      resolveTabDisplayTitle(tab, {
        state: "live",
        foreground_comm: "-zsh",
        shell_pid: 100,
        foreground_pid: 100,
        cwd: "/home/ubuntu/code/api/",
        agent: { state: "idle", pid: 150, agent_session: "claude:old" },
      }),
    ).toBe("api");

    // Root and tilde folders
    expect(
      resolveTabDisplayTitle(makeTerminalTab({ terminal: undefined }), {
        state: "live",
        foreground_comm: "bash",
        cwd: "/",
      }),
    ).toBe("/");
    expect(
      resolveTabDisplayTitle(makeTerminalTab({ terminal: undefined }), {
        state: "live",
        foreground_comm: "zsh",
        cwd: "~",
      }),
    ).toBe("~");

    // Spawn cwd fallback before live reconcile arrives
    expect(resolveTabDisplayTitle(tab, undefined)).toBe("grid");

    // Neutral fallback when metadata is unavailable
    expect(
      resolveTabDisplayTitle(makeTerminalTab({ terminal: undefined }), {
        state: "missing",
      }),
    ).toBe("Terminal");
  });

  it("never exposes command arguments or secrets", () => {
    const tab = makeTerminalTab();
    expect(
      resolveTabDisplayTitle(tab, {
        state: "live",
        foreground_comm: "/usr/bin/curl -H 'Authorization: Bearer secret-tok' https://x.test",
        cwd: "/home/ubuntu/code/shllai/grid",
      }),
    ).toBe("curl");

    expect(
      resolveTabDisplayTitle(tab, {
        state: "live",
        foreground_comm: "SECRET_TOKEN=abcd1234",
        cwd: "/home/ubuntu/code/shllai/grid",
      }),
    ).toBe("grid");

    expect(
      resolveTabDisplayTitle(tab, {
        state: "live",
        argv: ["/bin/sh", "-lc", "API_KEY=xyz secret-cmd"],
        cwd: "/home/ubuntu/code/worker",
      }),
    ).toBe("worker");
  });

  it("preserves explicit/manual titles even when matching defaults, and preserves other Tab kinds", () => {
    const renamedDefault = makeTerminalTab({ title: "Terminal" });
    expect(hasCustomTabTitle(renamedDefault)).toBe(true);
    expect(
      resolveTabDisplayTitle(renamedDefault, {
        state: "live",
        foreground_comm: "vim",
        cwd: "/home/ubuntu/code/shllai/grid",
      }),
    ).toBe("Terminal");

    expect(hasCustomTabTitle(makeTerminalTab({ title: "" }))).toBe(false);

    const planTab: TabV2 = {
      id: "tab_8cj5t3b7hm2e",
      page_id: "pg_3mx8k4qp9w2d",
      kind: "plan",
      title: "Grid Pages",
      plan: { project_ref: "shllai:960a9fcf1722" },
      created_at: NOW,
      updated_at: NOW,
    };
    expect(resolveTabDisplayTitle(planTab)).toBe("Grid Pages");
  });

  it("resolves automatic Page names from focused split pane and respects manual Page/Tab names", () => {
    const tabA = makeTerminalTab({
      id: "tab_aaaaaaaaaaaa",
      page_id: "pg_aaaaaaaaaaaa",
      title: "",
      terminal: { spawn: { cwd: "/code/frontend" } },
    });
    const tabB = makeTerminalTab({
      id: "tab_bbbbbbbbbbbb",
      page_id: "pg_aaaaaaaaaaaa",
      title: "Backend Server",
    });

    const autoPage: PageV2 = {
      id: "pg_aaaaaaaaaaaa",
      title: "",
      focused_pane_id: "pane_01JXYZ00000000000000000001",
      focused_tab_id: tabA.id,
      layout: {
        type: "split",
        dir: "h",
        weights: [0.5, 0.5],
        children: [
          {
            type: "pane",
            id: "pane_01JXYZ00000000000000000001",
            active_tab_id: tabA.id,
            tab_ids: [tabA.id],
          },
          {
            type: "pane",
            id: "pane_01JXYZ00000000000000000002",
            active_tab_id: tabB.id,
            tab_ids: [tabB.id],
          },
        ],
      },
      created_at: NOW,
      updated_at: NOW,
    };

    const ws: WorkspaceDocV2 = {
      schema_version: 3,
      host_id: "host_y8m4k2qx7n3p",
      rev: 1,
      updated_at: NOW,
      selected_page_id: "pg_other0000000",
      page_order: [autoPage.id],
      pages: { [autoPage.id]: autoPage },
      tabs: { [tabA.id]: tabA, [tabB.id]: tabB },
      plan_bindings: [],
    };
    const rec: Record<string, ReconciledTabV2> = {
      [tabA.id]: {
        ...tabA,
        terminal: {
          state: "live",
          foreground_comm: "pytest",
          cwd: "/code/frontend",
        },
      },
    };

    expect(hasCustomPageTitle(autoPage)).toBe(false);
    expect(resolvePageSelectedTabId(autoPage)).toBe(tabA.id);
    // Works even while autoPage is inactive (selected_page_id points elsewhere).
    expect(resolvePageDisplayTitle(autoPage, ws, rec)).toBe("pytest");

    // Switching focus to right split pane supplies manually renamed tabB's title.
    const focusedRight: PageV2 = {
      ...autoPage,
      focused_pane_id: "pane_01JXYZ00000000000000000002",
      focused_tab_id: tabB.id,
    };
    expect(resolvePageDisplayTitle(focusedRight, ws, rec)).toBe("Backend Server");

    // Manually renamed Page stays fixed regardless of selected Tab or command.
    const manualPage: PageV2 = { ...autoPage, title: "Release" };
    expect(hasCustomPageTitle(manualPage)).toBe(true);
    expect(resolvePageDisplayTitle(manualPage, ws, rec)).toBe("Release");
  });
});
