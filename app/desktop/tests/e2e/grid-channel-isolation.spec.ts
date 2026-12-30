/**
 * Standalone Grid desktop isolation e2e:
 *   1. Grid launches with `userData` isolated to `<appData>/grid-desktop`,
 *      completely ignoring any pre-existing stable HexoKit (`hexokit-desktop`)
 *      or legacy `Run Kit` directories under the same `XDG_CONFIG_HOME`, and
 *      ignores `~/.config/hexokit/hosts.yaml`.
 *   2. Grid's welcome surface renders Grid branding (`Grid`, `grid`, `:6133`)
 *      and exposes `window.gridShell` (never `window.runkitShell`).
 *   3. A second Grid launch forwards `second-instance` to the running Grid
 *      instance and opens a second window in the first process.
 *   4. An explicit `--user-data-dir` switch is preserved without clobbering.
 */
import { test, expect, _electron, type ElectronApplication } from "@playwright/test";
import { spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { join } from "node:path";

const DESKTOP_DIR = join(__dirname, "..", "..");
const READY_TIMEOUT = process.env.CI ? 20_000 : 10_000;
const requireFromDesktop = createRequire(join(DESKTOP_DIR, "package.json"));
const ELECTRON_BIN: string = requireFromDesktop("electron");

const cleanupApps: ElectronApplication[] = [];
const cleanupDirs: string[] = [];

function makeTempDir(prefix: string): string {
  const dir = mkdtempSync(join(tmpdir(), prefix));
  cleanupDirs.push(dir);
  return dir;
}

async function launchGridApp(
  homeDir: string,
  xdgConfigHome: string,
  extraArgs: string[] = [],
): Promise<ElectronApplication> {
  const app = await _electron.launch({
    args: [".", "--no-sandbox", "--no-bundled-ui", ...extraArgs],
    cwd: DESKTOP_DIR,
    env: {
      ...process.env,
      HOME: homeDir,
      XDG_CONFIG_HOME: xdgConfigHome,
      GRID_CONFIG_DIR: join(homeDir, ".config", "grid"),
    },
  });
  cleanupApps.push(app);
  return app;
}

test.afterEach(async () => {
  while (cleanupApps.length > 0) {
    const app = cleanupApps.pop();
    await app?.close().catch(() => {});
  }
  while (cleanupDirs.length > 0) {
    const dir = cleanupDirs.pop();
    if (dir) rmSync(dir, { recursive: true, force: true });
  }
});

test("Grid isolates userData/hosts from stable HexoKit, renders Grid branding, and forwards second-instance", async () => {
  const homeDir = makeTempDir("grid-desktop-home-");
  const xdgConfigHome = makeTempDir("grid-desktop-appdata-");

  // Seed foreign stable HexoKit userData and ~/.config/hexokit/hosts.yaml.
  const hexokitUserData = join(xdgConfigHome, "hexokit-desktop");
  mkdirSync(hexokitUserData, { recursive: true });
  const hexokitSentinel = JSON.stringify({ sentinel: "stable-hexokit" });
  writeFileSync(join(hexokitUserData, "hosts.json"), hexokitSentinel);

  const hexokitConfigDir = join(homeDir, ".config", "hexokit");
  mkdirSync(hexokitConfigDir, { recursive: true });
  writeFileSync(
    join(hexokitConfigDir, "hosts.yaml"),
    "version: 1\nhosts:\n  - name: stable-box\n    url: http://127.0.0.1:6123\n",
  );

  const gridApp = await launchGridApp(homeDir, xdgConfigHome);
  const gridPage = await gridApp.firstWindow();
  await gridPage.waitForLoadState("domcontentloaded", { timeout: READY_TIMEOUT });

  // Verify userData resolved to <appData>/grid-desktop and app name is Grid.
  const gridInfo = await gridApp.evaluate(({ app }) => ({
    name: app.getName(),
    userData: app.getPath("userData"),
  }));
  expect(gridInfo.name).toBe("Grid");
  expect(gridInfo.userData).toBe(join(xdgConfigHome, "grid-desktop"));

  // Verify welcome branding + window.gridShell (and no window.runkitShell).
  const welcomeState = await gridPage.evaluate(() => {
    const gs = (window as unknown as { gridShell?: { productName?: string; cliName?: string; defaultPort?: number } }).gridShell;
    const hasLegacy = "runkitShell" in window;
    return {
      title: document.title,
      productName: gs?.productName,
      cliName: gs?.cliName,
      defaultPort: gs?.defaultPort,
      hasLegacy,
      bodyText: document.body.textContent ?? "",
    };
  });
  expect(welcomeState.title).toContain("Grid");
  expect(welcomeState.productName).toBe("Grid");
  expect(welcomeState.cliName).toBe("grid");
  expect(welcomeState.defaultPort).toBe(6133);
  expect(welcomeState.hasLegacy).toBe(false);
  expect(welcomeState.bodyText).not.toContain("stable-box");

  // Stable HexoKit's userData stays completely untouched.
  expect(readFileSync(join(hexokitUserData, "hosts.json"), "utf8")).toBe(hexokitSentinel);

  // Second Grid launch forwards second-instance to the first Grid process.
  const initialWindows = gridApp.windows().length;
  const secondProc = spawn(ELECTRON_BIN, [".", "--no-sandbox"], {
    cwd: DESKTOP_DIR,
    env: {
      ...process.env,
      HOME: homeDir,
      XDG_CONFIG_HOME: xdgConfigHome,
      GRID_CONFIG_DIR: join(homeDir, ".config", "grid"),
    },
    stdio: "ignore",
  });
  await new Promise<void>((resolve, reject) => {
    const timer = setTimeout(() => {
      secondProc.kill("SIGKILL");
      reject(new Error("second Grid instance did not exit after single-instance handoff"));
    }, READY_TIMEOUT);
    secondProc.on("exit", () => {
      clearTimeout(timer);
      resolve();
    });
  });

  await expect
    .poll(() => gridApp.windows().length, { timeout: READY_TIMEOUT })
    .toBe(initialWindows + 1);
});

test("explicit --user-data-dir override is preserved by Grid without clobbering", async () => {
  const homeDir = makeTempDir("grid-desktop-override-home-");
  const xdgConfigHome = makeTempDir("grid-desktop-override-appdata-");
  const customUserData = makeTempDir("grid-desktop-explicit-ud-");

  const gridApp = await launchGridApp(homeDir, xdgConfigHome, [`--user-data-dir=${customUserData}`]);
  const gridPage = await gridApp.firstWindow();
  await gridPage.waitForLoadState("domcontentloaded", { timeout: READY_TIMEOUT });

  const userData = await gridApp.evaluate(({ app }) => app.getPath("userData"));
  expect(userData).toBe(customUserData);
});
