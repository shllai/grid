/**
 * Demo: Self-hosted canonical HTTPS Tab links, headless `gridd` launch HTML
 * (Open in Grid + Download Grid remaining usable when launch is blocked),
 * SPA `/tab_<12>` focus, cross-host switching, missing Tab non-fallback error,
 * and Not Found invalid routes (`just demo grid-v2-tab-links`).
 */

import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import net from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { Page, Route } from "@playwright/test";
import { GridV2MockServer } from "../../src/test-utils/grid-v2-mock-server";
import {
  V2_HOST_A_ID,
  V2_HOST_A_ORIGIN,
  V2_HOST_B_ID,
  V2_HOST_B_ORIGIN,
} from "../e2e/_grid-v2-mock";
import { beat, expect, test } from "./_demo";

const REPO_ROOT = join(import.meta.dirname, "..", "..", "..", "..");
const BACKEND_DIR = join(REPO_ROOT, "app", "backend");

async function allocateFreePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      if (!addr || typeof addr === "string") {
        srv.close(() => reject(new Error("failed to allocate loopback port")));
        return;
      }
      const { port } = addr;
      srv.close((err) => {
        if (err) reject(err);
        else resolve(port);
      });
    });
  });
}

async function installMock(page: Page): Promise<GridV2MockServer> {
  const server = new GridV2MockServer({ richHarness: true });
  const handle = async (route: Route) => {
    const req = route.request();
    const reqOrigin = req.headers()["origin"];
    const method = req.method().toUpperCase();
    if (method === "OPTIONS") {
      await route.fulfill({
        status: 204,
        headers: {
          "Access-Control-Allow-Origin": reqOrigin || "*",
          "Access-Control-Allow-Methods": "GET, POST, OPTIONS",
          "Access-Control-Allow-Headers": "Content-Type, Authorization, X-Grid-Api-Version",
        },
      });
      return;
    }
    const url = new URL(req.url());
    const hostId = url.origin === V2_HOST_B_ORIGIN ? V2_HOST_B_ID : V2_HOST_A_ID;
    const headers = new Headers();
    for (const [k, v] of Object.entries(req.headers())) headers.set(k, v);
    let body: unknown;
    const rawPost = req.postData();
    if (rawPost) {
      try {
        body = JSON.parse(rawPost);
      } catch {
        body = undefined;
      }
    }
    const res = server.handleRequest(hostId, method, `${url.pathname}${url.search}`, headers, body);
    await route.fulfill({
      status: res.status,
      contentType: "application/json",
      headers: {
        "Access-Control-Allow-Origin": reqOrigin || "*",
        "Access-Control-Allow-Methods": "GET, POST, OPTIONS",
        "Access-Control-Allow-Headers": "Content-Type, Authorization, X-Grid-Api-Version",
      },
      body: JSON.stringify(res.body),
    });
  };
  await page.route("**/api/grid/**", handle);
  await page.route(`${V2_HOST_A_ORIGIN}/api/**`, handle);
  await page.route(`${V2_HOST_B_ORIGIN}/api/**`, handle);
  return server;
}

test("canonical HTTPS tab links, headless handoff HTML, SPA /tab_<12> focus, and non-fallback errors", async ({
  page,
}) => {
  test.setTimeout(90_000);
  const buildDir = mkdtempSync(join(tmpdir(), "grid-demo-tab-links-bin-"));
  const rootDir = mkdtempSync(join(tmpdir(), "grid-demo-gridd-"));
  const stateDir = join(rootDir, "state");
  const configDir = join(rootDir, "config");
  const homeDir = join(rootDir, "home");
  const tmuxDir = join(rootDir, "tmux");
  mkdirSync(stateDir, { recursive: true });
  mkdirSync(configDir, { recursive: true });
  mkdirSync(homeDir, { recursive: true });
  mkdirSync(tmuxDir, { recursive: true });
  writeFileSync(join(homeDir, ".zshrc"), "PS1='$ '\n", "utf8");

  let proc: ChildProcess | null = null;
  const startGridd = async (binPath: string, port: number) => {
    const child = spawn(binPath, [], {
      cwd: homeDir,
      stdio: ["ignore", "pipe", "pipe"],
      env: {
        ...process.env,
        HOME: homeDir,
        XDG_STATE_HOME: stateDir,
        XDG_CONFIG_HOME: configDir,
        GRID_CONFIG_DIR: configDir,
        GRID_HOST: "127.0.0.1",
        GRID_PORT: String(port),
        GRID_CODE_SERVER_PORT: String(port + 2),
        TMUX_TMPDIR: tmuxDir,
      },
    });
    proc = child;
    const deadline = Date.now() + 15_000;
    while (Date.now() < deadline) {
      try {
        const res = await fetch(`http://127.0.0.1:${port}/api/health`);
        if (res.ok) return;
      } catch {
        // retry
      }
      await new Promise((r) => setTimeout(r, 100));
    }
    throw new Error("gridd failed to become healthy");
  };
  const stopGridd = async () => {
    const child = proc;
    proc = null;
    if (!child || child.exitCode !== null) return;
    child.kill("SIGTERM");
    await new Promise<void>((resolve) => {
      const timer = setTimeout(() => {
        try {
          child.kill("SIGKILL");
        } catch {
          // ignore
        }
        resolve();
      }, 2_000);
      child.once("exit", () => {
        clearTimeout(timer);
        resolve();
      });
    });
  };

  try {
    const tmuxConfSrc = join(REPO_ROOT, "configs", "tmux", "default.conf");
    const tmuxConfDst = join(BACKEND_DIR, "build", "tmux.conf");
    if (!existsSync(tmuxConfDst)) {
      mkdirSync(join(BACKEND_DIR, "build"), { recursive: true });
      copyFileSync(tmuxConfSrc, tmuxConfDst);
    }
    const binPath = join(buildDir, "gridd");
    execFileSync("go", ["build", "-o", binPath, "./cmd/gridd"], {
      cwd: BACKEND_DIR,
      timeout: 90_000,
      stdio: "pipe",
    });
    const port = await allocateFreePort();
    await startGridd(binPath, port);
    await stopGridd();
    execFileSync(
      "sqlite3",
      [
        join(stateDir, "grid", "grid", "state.db"),
        "UPDATE workspace SET canonical_origin = 'https://grid.example.org:8443' WHERE id = 1;",
      ],
      { stdio: "pipe", timeout: 5_000 },
    );
    await startGridd(binPath, port);

    // 1. Headless gridd GET /tab_<12> launch page (Open in Grid + Download Grid intact)
    await page.goto(`http://127.0.0.1:${port}/tab_7kf3m9x2qp4d`);
    await expect(page.getByTestId("tab-handoff-page")).toBeVisible();
    await expect(page.getByTestId("tab-handoff-open")).toBeVisible();
    await expect(page.getByTestId("tab-handoff-download")).toBeVisible();
    await beat(page, 900);

    // 2. SPA /tab_<12> focus
    await installMock(page);
    await page.goto("/tab_9fx2r6m3vw7b");
    const shell = page.getByTestId("grid-v2-shell");
    await expect(shell).toHaveAttribute("data-focused-tab-id", "tab_9fx2r6m3vw7b", {
      timeout: 15_000,
    });
    await beat(page, 900);

    // 3. Missing Tab non-fallback error
    await page.goto("/tab_000000000000");
    await expect(page.getByTestId("grid-v2-tab-resolve-error")).toHaveAttribute(
      "data-error-reason",
      "missing_tab",
      { timeout: 15_000 },
    );
    await beat(page, 900);

    // 4. Invalid /_grid/ prefix -> Not Found
    await page.goto("/_grid/tab_7kf3m9x2qp4d");
    await expect(page.getByRole("heading", { name: "Page not found" })).toBeVisible({
      timeout: 10_000,
    });
    await beat(page, 800);
  } finally {
    await stopGridd().catch(() => {});
    rmSync(rootDir, { recursive: true, force: true });
    rmSync(buildDir, { recursive: true, force: true });
  }
});
