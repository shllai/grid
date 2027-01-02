import { test, expect, type Page } from "@playwright/test";
import { openPalette, seedComposeStrip } from "./_ready";
import { mockStateSocket } from "./_state-socket-mock";

// Workspace & `hop` Repo Launcher v2 (`⌘N` H2 tap-vs-hold progressive
// disclosure, live measured `<aside aria-label="Sidebar">` spatial overlay,
// `Shell / Agent` boot modes, pure `1–9` quick-launch with `/` filter focus,
// Smart Filter git URL / path detection, always-on `↻ Scan` with `-p` preview,
// inline `×` registry removal, lazy worktree expansion, C1 terminal-first clone,
// and Host Overview `REPOS (HOP)` parity).
//
// Shared setup: fully mocked — no live tmux or host `hop.yaml` required.
// `mockBackend(page, hopStatus)` intercepts `/api/grid/*`, `/api/servers` (GET),
// `/api/hop/repos` (supporting `?trees=1`), `/api/hop/scan`, `/api/hop/add`,
// `/api/hop/clone`, `/api/hop/rm`, `/api/directories`, `/api/worktrees`,
// `/ws/terminals`, `/ws/grid/terminals`, and `/ws/state`
// (serving workspace `hexokit` at `/home/u/code/sahil87/hexokit.worktrees/sunny-merlin`).
// `spoofMacShell(page)` sets `Navigator.prototype.platform = "MacIntel"` and
// `window.gridShell` so `⌘N` (`create-server`) resolves live in Chromium.

const SERVER = "hexokit";

const SAMPLE_REPOS = [
  {
    name: "hexokit",
    path: "/home/u/code/sahil87/hexokit",
    url: "git@github.com:sahil87/hexokit.git",
    group: "sahil87",
    cloned: true,
    worktrees: [
      { name: "main", path: "/home/u/code/sahil87/hexokit", dirty: false, unpushed: 0 },
      {
        name: "bright-lagoon",
        path: "/home/u/code/sahil87/hexokit.worktrees/bright-lagoon",
        dirty: true,
        unpushed: 1,
      },
    ],
  },
  {
    name: "fab-kit",
    path: "/home/u/code/sahil87/fab-kit",
    url: "git@github.com:sahil87/fab-kit.git",
    group: "sahil87",
    cloned: true,
  },
  {
    name: "planner",
    path: "/home/u/code/sahil87/planner",
    url: "git@github.com:sahil87/planner.git",
    group: "sahil87",
    cloned: false,
  },
  {
    name: "loom",
    path: "/home/u/code/wvrdz/loom",
    url: "git@github.com:wvrdz/loom.git",
    group: "wvrdz",
    cloned: true,
  },
];

function sessionsPayload() {
  return JSON.stringify([
    {
      name: "dev",
      windows: [
        {
          windowId: "@1",
          index: 0,
          name: "sunny-merlin",
          worktreePath: "/home/u/code/sahil87/hexokit.worktrees/sunny-merlin",
          gitRoot: "/home/u/code/sahil87/hexokit",
          activity: "active",
          isActiveWindow: true,
          activityTimestamp: 0,
        },
      ],
    },
  ]);
}

async function spoofMacShell(page: Page) {
  await page.addInitScript(() => {
    Object.defineProperty(Navigator.prototype, "platform", {
      get: () => "MacIntel",
      configurable: true,
    });
    window.gridShell = { version: "1", platform: "darwin" };
  });
}

async function mockBackend(
  page: Page,
  initialHopStatus: "ready" | "unconfigured" | "missing" = "ready",
) {
  let hopStatus = initialHopStatus;
  let repos = initialHopStatus === "ready" ? [...SAMPLE_REPOS] : [];
  const createdServers: Array<{ name: string; cwd?: string }> = [];
  const createdGridTabs: Array<{ wsId: string; title: string; argv?: string[] }> = [];
  const scanBodies: Array<Record<string, unknown>> = [];
  const rmBodies: Array<Record<string, unknown>> = [];

  await page.routeWebSocket(/\/ws\/terminals/, () => {});
  await page.routeWebSocket(/\/ws\/grid\/terminals/, () => {});
  await page.route("**/api/grid/workspace", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        store_state: "ok",
        workspace: {
          schema_version: 3,
          host_id: "host_y8m4k2qx7n3p",
          rev: 1,
          updated_at: "",
          name: SERVER,
          default_cwd: "/home/u/code/sahil87/hexokit",
          selected_page_id: "pg_3mx8k4qp9w2d",
          page_order: ["pg_3mx8k4qp9w2d"],
          pages: {
            pg_3mx8k4qp9w2d: {
              id: "pg_3mx8k4qp9w2d",
              title: SERVER,
              focused_pane_id: "pane_01",
              focused_tab_id: "tab_7kf3m9x2qp4d",
              layout: {
                type: "pane",
                id: "pane_01",
                active_tab_id: "tab_7kf3m9x2qp4d",
                tab_ids: ["tab_7kf3m9x2qp4d"],
              },
              created_at: "",
              updated_at: "",
            },
          },
          tabs: {
            tab_7kf3m9x2qp4d: {
              id: "tab_7kf3m9x2qp4d",
              page_id: "pg_3mx8k4qp9w2d",
              kind: "webview",
              title: "sunny-merlin",
              webview: { url: "about:blank" },
              created_at: "",
              updated_at: "",
            },
          },
          plan_bindings: [],
        },
        selection: {
          selected_page_id: "pg_3mx8k4qp9w2d",
          focused_tab_id: "tab_7kf3m9x2qp4d",
          visible_tab_ids: ["tab_7kf3m9x2qp4d"],
        },
        tabs: {
          tab_7kf3m9x2qp4d: { id: "tab_7kf3m9x2qp4d", kind: "webview", state: "ready" },
        },
        engine: { reachable: false, status: "stopped" },
      }),
    }),
  );
  await page.route("**/api/grid/pages", async (route) => {
    const body = JSON.parse(route.request().postData() ?? "{}") as {
      title: string;
      tab?: { title?: string; terminal?: { spawn?: { cwd?: string; argv?: string[] } } };
    };
    createdServers.push({ name: body.title, cwd: body.tab?.terminal?.spawn?.cwd });
    createdGridTabs.push({
      wsId: "host_y8m4k2qx7n3p",
      title: body.tab?.title ?? body.title,
      argv: body.tab?.terminal?.spawn?.argv,
    });
    return route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        workspace: {
          schema_version: 3,
          host_id: "host_y8m4k2qx7n3p",
          rev: 2,
          updated_at: "",
          name: SERVER,
          selected_page_id: "pg_4nx9m5rq8x3e",
          page_order: ["pg_3mx8k4qp9w2d", "pg_4nx9m5rq8x3e"],
          pages: {},
          tabs: {},
          plan_bindings: [],
        },
        page: {
          id: "pg_4nx9m5rq8x3e",
          title: body.title,
          focused_pane_id: "pane_02",
          focused_tab_id: "tab_8mg4n8y3rq5e",
          layout: {
            type: "pane",
            id: "pane_02",
            active_tab_id: "tab_8mg4n8y3rq5e",
            tab_ids: ["tab_8mg4n8y3rq5e"],
          },
          created_at: "",
          updated_at: "",
        },
        tab: {
          id: "tab_8mg4n8y3rq5e",
          page_id: "pg_4nx9m5rq8x3e",
          kind: "terminal",
          title: body.tab?.title ?? body.title,
          created_at: "",
          updated_at: "",
        },
        selection: {
          selected_page_id: "pg_4nx9m5rq8x3e",
          focused_tab_id: "tab_8mg4n8y3rq5e",
          visible_tab_ids: ["tab_8mg4n8y3rq5e"],
        },
        idempotent_replay: false,
      }),
    });
  });
  await page.route("**/api/worktrees*", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ repo: "", worktrees: [] }),
    }),
  );
  await page.route("**/api/directories*", (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ directories: ["/home/u/scratch/demo"] }),
    }),
  );
  await page.route("**/api/servers", async (route) =>
    route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify([{ name: SERVER, sessionCount: 1, defaultWindowId: "@1" }]),
    }),
  );
  await page.route("**/api/hop/repos*", (route) => {
    const reqUrl = new URL(route.request().url());
    const withTrees = reqUrl.searchParams.get("trees") === "1";
    const list = repos.map((r) =>
      withTrees ? r : { name: r.name, path: r.path, url: r.url, group: r.group, cloned: r.cloned },
    );
    return route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        status: hopStatus,
        repos: hopStatus === "ready" ? list : [],
      }),
    });
  });
  await page.route("**/api/hop/scan*", async (route) => {
    const body = JSON.parse(route.request().postData() ?? "{}") as Record<string, unknown>;
    scanBodies.push(body);
    if (body.dryRun) {
      return route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({
          status: hopStatus,
          repos,
          output: "+ would add: acme/rocket",
          dryRun: true,
        }),
      });
    }
    hopStatus = "ready";
    repos = [...SAMPLE_REPOS];
    return route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        status: "ready",
        repos,
        output: "registered 4",
      }),
    });
  });
  await page.route("**/api/hop/rm*", async (route) => {
    const body = JSON.parse(route.request().postData() ?? "{}") as { name: string };
    rmBodies.push(body);
    repos = repos.filter((r) => r.name !== body.name);
    return route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        status: repos.length > 0 ? "ready" : "unconfigured",
        repos,
      }),
    });
  });

  await mockStateSocket(page, { sessions: sessionsPayload() });
  return { createdServers, createdGridTabs, scanBodies, rmBodies };
}

test.beforeEach(async ({ page }) => {
  await seedComposeStrip(page, false);
});

test.describe("workspace & hop launcher v2", () => {
  /**
   * Proves: H2 tap-vs-hold restoration on desktop `⌘N`: quick tap (< 180 ms)
   * opens `NewSheet`, while holding `⌘N` past 180 ms shows the radial dial
   * inside a live-measured `<aside aria-label="Sidebar">` spatial highlight
   * and blooms at 700 ms (or on `ArrowDown`).
   *
   * Steps:
   * 1. Spoof macOS shell; mock backend with `hop` ready; navigate to `/workspace/hexokit/tab_1`.
   * 2. Quick-press `Meta+KeyN` → assert `New` sheet dialog opens (not `WorkspaceLauncherOverlay`).
   * 3. Dismiss `New` sheet with `Escape`.
   * 4. Hold `Meta+KeyN` past 180 ms → assert `workspace-launcher-overlay` enters
   *    `holding` phase and `[data-testid="workspace-launcher-target-zone"]` matches
   *    `<aside aria-label="Sidebar">` bounding rect, then blooms at 700 ms.
   */
  test("H2 tap-vs-hold: tap opens NewSheet, hold shows live-measured sidebar dial and blooms at 700ms", async ({ page }) => {
    await spoofMacShell(page);
    await mockBackend(page, "ready");
    await page.goto(`/workspace/${SERVER}/tab_7kf3m9x2qp4d`);
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible();

    // Quick tap (< 180ms) -> NewSheet
    await page.keyboard.press("Meta+KeyN");
    const newSheet = page.getByRole("dialog", { name: "New" });
    await expect(newSheet).toBeVisible({ timeout: 2_000 });
    await page.keyboard.press("Escape");
    await expect(newSheet).toBeHidden();

    // Hold -> radial dial -> bloom
    await page.keyboard.down("Meta");
    await page.keyboard.down("KeyN");
    const overlay = page.getByTestId("workspace-launcher-overlay");
    await expect(overlay).toHaveAttribute("data-phase", "holding", { timeout: 1_500 });

    const asideBox = await page.getByTestId("grid-sidebar").boundingBox();
    const zoneBox = await page.getByTestId("workspace-launcher-target-zone").boundingBox();
    expect(asideBox).not.toBeNull();
    expect(zoneBox).not.toBeNull();
    expect(Math.abs(zoneBox!.x - asideBox!.x)).toBeLessThan(2);
    expect(Math.abs(zoneBox!.y - asideBox!.y)).toBeLessThan(2);
    expect(Math.abs(zoneBox!.width - asideBox!.width)).toBeLessThan(2);

    await expect(overlay).toHaveAttribute("data-phase", "bloomed", { timeout: 2_000 });
    await page.keyboard.up("KeyN");
    await page.keyboard.up("Meta");
  });

  /**
   * Proves: bloomed `WorkspaceLauncherOverlay` auto-focuses the Smart Filter
   * input immediately (retiring bare `1–9` quick-launch), trims redundant row
   * pills, exposes only `Shell ↔ Agent` in the `Tab` boot toggle, clears or
   * dismisses cleanly on `Escape` (single `Esc` on empty filter dismisses
   * immediately), and detects typed git URLs for Grid terminal-first clone.
   *
   * Steps:
   * 1. Spoof macOS shell; mock backend (`ready`); navigate to `/workspace/hexokit/tab_1`.
   * 2. Hold `Meta+KeyN` to bloom `WorkspaceLauncherOverlay`.
   * 3. Verify the Smart Filter input is auto-focused immediately, `hexokit`
   *    omits `→ hexokit-2` and numbered keycaps, header toggle shows only
   *    `Shell` and `Agent` (`Tab` toggles `shell` → `agent`), typing `2` enters
   *    the filter input instead of launching row 2, first `Esc` clears text
   *    while keeping focus, and `ArrowDown` + `Enter` launches `fab-kit`.
   * 4. Re-open via palette (`Workspace: New Launcher`), verify the filter input
   *    is already focused without pressing `/`, verify single `Esc` on empty
   *    filter dismisses immediately, then re-open, type
   *    `git@github.com:acme/rocket.git`, and press `Enter` →
   *    Grid workspace tab creation fires with `hop clone --group 'sahil87'`.
   */
  test("auto-focused filter input, retired 1-9, Shell/Agent toggle, single-Esc dismiss, and Smart Filter C1 URL clone", async ({ page }) => {
    await spoofMacShell(page);
    const { createdServers, createdGridTabs } = await mockBackend(page, "ready");
    await page.goto(`/workspace/${SERVER}/tab_7kf3m9x2qp4d`);
    await expect(page.getByTestId("grid-v2-shell")).toBeVisible();

    await page.keyboard.down("Meta");
    await page.keyboard.down("KeyN");
    const overlay = page.getByTestId("workspace-launcher-overlay");
    await expect(overlay).toHaveAttribute("data-phase", "bloomed", { timeout: 2_000 });
    await page.keyboard.up("KeyN");
    await page.keyboard.up("Meta");

    const dialog = page.getByRole("dialog", { name: "New Workspace and Containers" });
    const filterInput = dialog.getByLabel("Filter workspaces and hop repos");
    await expect(filterInput).toBeFocused();
    await expect(dialog.getByTestId("launcher-repo-hexokit")).toContainText("1 open");
    await expect(dialog.getByTestId("launcher-repo-hexokit")).not.toContainText("→ hexokit-2");

    const bootToggle = dialog.getByTestId("workspace-boot-mode-toggle");
    await expect(bootToggle).toContainText("Shell");
    await expect(bootToggle).toContainText("Agent");
    await expect(bootToggle).not.toContainText("Operator");

    await page.keyboard.press("Tab");
    await expect(overlay).toHaveAttribute("data-boot-mode", "agent");

    // Typing "2" goes directly into the focused filter input instead of launching item 2
    await page.keyboard.type("2");
    await expect(filterInput).toHaveValue("2");
    expect(createdServers).toHaveLength(0);

    // First Esc clears filter and keeps focus in input
    await page.keyboard.press("Escape");
    await expect(filterInput).toHaveValue("");
    await expect(filterInput).toBeFocused();

    // ArrowDown + Enter launches fab-kit
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Enter");
    await expect.poll(() => createdServers.length).toBe(1);
    expect(createdServers[0]).toEqual({
      name: "fab-kit",
      cwd: "/home/u/code/sahil87/fab-kit",
    });

    // Re-open via palette (Meta+KeyK under Mac shell spoof): filter auto-focused, single Esc dismisses
    await page.keyboard.press("Meta+KeyK");
    const paletteInput = page.getByPlaceholder("Type a command");
    await expect(paletteInput).toBeVisible({ timeout: 3_000 });
    await paletteInput.fill("Workspace: New Launcher");
    await page.getByText("Workspace: New Launcher").first().click();
    await expect(dialog).toBeVisible();
    await expect(filterInput).toBeFocused();

    await page.keyboard.press("Escape");
    await expect(dialog).not.toBeVisible();

    // Re-open and type git URL directly without pressing / -> C1 clone-workspace
    await page.keyboard.press("Meta+KeyK");
    await expect(paletteInput).toBeVisible({ timeout: 3_000 });
    await paletteInput.fill("Workspace: New Launcher");
    await page.getByText("Workspace: New Launcher").first().click();
    await expect(filterInput).toBeFocused();
    await page.keyboard.type("git@github.com:acme/rocket.git");
    await expect(dialog.getByTestId("launcher-smart-url-action")).toBeVisible();
    await page.keyboard.press("Enter");

    await expect.poll(() => createdGridTabs.length).toBe(2);
    expect(createdGridTabs[1].argv).toEqual([
      "sh",
      "-lc",
      "hop clone --group 'sahil87' 'git@github.com:acme/rocket.git'; exec \"${SHELL:-sh}\"",
    ]);
  });

  /**
   * Proves: always-on `↻ Scan` (with `-p` preview + `-g` group), lazy `⑂ N`
   * worktrees, inline `×` → `Confirm rm`, and ephemeral Host Overview tab
   * `REPOS (HOP)` always-on `↻ Scan` all work cleanly.
   *
   * Steps:
   * 1. Mock backend (`ready`) in plain browser; navigate to `/` and open the
   *    ephemeral `<host> · Host` tab via `grid-v2-nav-host-overview`.
   * 2. Verify Host Overview `REPOS (HOP)` exposes `↻ Scan` toggle, click it,
   *    and run `Preview (-p)` → preview output renders without changing list.
   * 3. Open `Workspace: New Launcher` via `Cmd+K`, expand `⑂ 2` worktrees on
   *    `hexokit`, and run two-step `×` → `Confirm rm` on `planner` → `POST /api/hop/rm`
   *    removes `planner` in place.
   */
  test("always-on Scan (-p), lazy worktree expansion, inline rm, and Host Overview scan", async ({ page }) => {
    const { scanBodies, rmBodies } = await mockBackend(page, "ready");
    await page.goto("/");

    await page.getByTestId("grid-v2-nav-host-overview").click();
    const hopSection = page.getByTestId("host-hop-section");
    await expect(hopSection).toBeVisible();
    await hopSection.getByTestId("host-hop-scan-toggle").click();
    const hostScanBar = hopSection.getByTestId("host-hop-scan-bar");
    await hostScanBar.getByRole("button", { name: "Preview (-p)" }).click();
    await expect.poll(() => scanBodies.length).toBe(1);
    expect(scanBodies[0]).toMatchObject({ dir: "~/code", dryRun: true });
    await expect(hostScanBar).toContainText("+ would add: acme/rocket");

    const paletteInput = await openPalette(page);
    await paletteInput.fill("Workspace: New Launcher");
    await page.getByText("Workspace: New Launcher").first().click();

    const dialog = page.getByRole("dialog", { name: "New Workspace and Containers" });
    await expect(dialog.getByTestId("launcher-wt-toggle-hexokit")).toBeVisible();
    await dialog.getByTestId("launcher-wt-toggle-hexokit").click();
    await expect(dialog.getByTestId("launcher-wt-row-hexokit-bright-lagoon")).toBeVisible();

    await dialog.getByTestId("launcher-rm-planner").click();
    await dialog.getByTestId("launcher-rm-confirm-planner").click();
    await expect.poll(() => rmBodies.length).toBe(1);
    expect(rmBodies[0]).toEqual({ name: "planner" });
    await expect(dialog.getByTestId("launcher-repo-planner")).toBeHidden();
  });
});
