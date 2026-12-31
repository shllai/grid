/**
 * Isolated interactive keystroke->echo latency comparison:
 * Opt-in Bundled Electron UI (`grid-app://ui/`, --bundled-ui) vs.
 * Existing Remote-Origin Electron Viewer (`http://127.0.0.1:<port>`, --no-bundled-ui).
 *
 * Runs against ONE isolated `grid serve` daemon on an ephemeral port with
 * ephemeral XDG_STATE_HOME, GRID_CONFIG_DIR, HOME, and TMUX_TMPDIR.
 * Never touches live workspaces.
 */
import { _electron } from "@playwright/test";
import { execFileSync, spawn } from "node:child_process";
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import net from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";

const REPO_ROOT = join(import.meta.dirname, "..", "..", "..", "..");
const BACKEND_DIR = join(REPO_ROOT, "app", "backend");
const DESKTOP_DIR = join(REPO_ROOT, "app", "desktop");

const WARMUP_SAMPLES = 5;
const LATENCY_SAMPLES = 40;
const ALPHABET = "abcdefghijklmnopqrstuvwxyz0123456789";

function allocateFreePort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      if (!addr || typeof addr === "string") {
        srv.close(() => reject(new Error("failed to allocate port")));
        return;
      }
      const { port } = addr;
      srv.close((err) => (err ? reject(err) : resolve(port)));
    });
  });
}

function percentile(sorted, p) {
  if (sorted.length === 0) return 0;
  const idx = Math.min(sorted.length - 1, Math.max(0, Math.ceil((p / 100) * sorted.length) - 1));
  return sorted[idx];
}

function summarize(samples) {
  const sorted = [...samples].sort((a, b) => a - b);
  const sum = sorted.reduce((acc, v) => acc + v, 0);
  return {
    count: sorted.length,
    minMs: Number(sorted[0].toFixed(2)),
    p50Ms: Number(percentile(sorted, 50).toFixed(2)),
    p95Ms: Number(percentile(sorted, 95).toFixed(2)),
    p99Ms: Number(percentile(sorted, 99).toFixed(2)),
    maxMs: Number(sorted[sorted.length - 1].toFixed(2)),
    meanMs: Number((sum / sorted.length).toFixed(2)),
  };
}

async function waitForPage(app, match, timeoutMs = 15_000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    for (const p of app.windows()) {
      if (match(p.url())) return p;
    }
    await app.waitForEvent("window", { timeout: 150 }).catch(() => null);
  }
  throw new Error("Timed out waiting for Electron page");
}

async function measureMode({ mode, flag, origin, wsSlug, tabId, surfaceId }) {
  const profile = mkdtempSync(join(tmpdir(), `grid-bench-profile-${mode}-`));
  mkdirSync(profile, { recursive: true });
  writeFileSync(
    join(profile, "hosts.json"),
    JSON.stringify({
      version: 1,
      activeId: "bench-host",
      hosts: [{ id: "bench-host", name: "bench", url: origin, nameOverride: true }],
    }),
    "utf8",
  );

  const app = await _electron.launch({
    args: [".", "--no-sandbox", `--user-data-dir=${profile}`, flag],
    cwd: DESKTOP_DIR,
    env: {
      ...process.env,
      GRID_CONFIG_DIR: profile,
      XDG_CONFIG_HOME: profile,
    },
  });

  try {
    const expectedPrefix = mode === "bundled" ? "grid-app://ui/" : `${origin}/`;
    const page = await waitForPage(app, (url) => url.startsWith(expectedPrefix));
    const targetUrl =
      mode === "bundled"
        ? `grid-app://ui/workspace/${wsSlug}/${tabId}`
        : `${origin}/workspace/${wsSlug}/${tabId}`;
    await page.goto(targetUrl);

    const term = page.getByTestId(`grid-terminal-${surfaceId}`);
    await term.waitFor({ state: "visible", timeout: 15_000 });
    const deadline = Date.now() + 15_000;
    while (Date.now() < deadline) {
      const owner = await term.getAttribute("data-is-owner");
      if (owner === "true") break;
      await page.waitForTimeout(50);
    }
    await term.click();
    await term.getByTestId("grid-ime-input").focus();
    await page.waitForTimeout(300);

    const samples = [];
    const total = WARMUP_SAMPLES + LATENCY_SAMPLES;
    for (let i = 0; i < total; i++) {
      const ch = ALPHABET[i % ALPHABET.length];
      const beforeLen = await term
        .getByTestId("grid-accessible-layer")
        .evaluate((el) => (el.textContent ?? "").length);

      const t0 = performance.now();
      const waitEcho = term
        .getByTestId("grid-accessible-layer")
        .evaluate(
          (el, args) =>
            new Promise((resolve, reject) => {
              const check = () => {
                const text = el.textContent ?? "";
                if (text.length > args.beforeLen && text.slice(args.beforeLen).includes(args.ch)) {
                  obs.disconnect();
                  clearTimeout(timer);
                  resolve(true);
                  return true;
                }
                return false;
              };
              const timer = setTimeout(() => {
                obs.disconnect();
                reject(new Error(`Timed out waiting for keystroke echo '${args.ch}'`));
              }, 5000);
              const obs = new MutationObserver(() => {
                check();
              });
              obs.observe(el, { childList: true, subtree: true, characterData: true });
              check();
            }),
          { beforeLen, ch },
        );

      await page.keyboard.type(ch);
      await waitEcho;
      const elapsed = performance.now() - t0;
      if (i >= WARMUP_SAMPLES) {
        samples.push(elapsed);
      }
    }

    return summarize(samples);
  } finally {
    await app.close().catch(() => {});
    rmSync(profile, { recursive: true, force: true });
  }
}

async function main() {
  const rootTmp = mkdtempSync(join(tmpdir(), "grid-bench-desktop-"));
  const stateDir = join(rootTmp, "state");
  const configDir = join(rootTmp, "config");
  const homeDir = join(rootTmp, "home");
  const tmuxDir = join(rootTmp, "tmux");
  mkdirSync(stateDir, { recursive: true });
  mkdirSync(configDir, { recursive: true });
  mkdirSync(homeDir, { recursive: true });
  mkdirSync(tmuxDir, { recursive: true });
  writeFileSync(join(homeDir, ".zshrc"), "PS1='$ '\n", "utf8");
  writeFileSync(join(homeDir, ".bashrc"), "PS1='$ '\n", "utf8");

  const tmuxConfDst = join(BACKEND_DIR, "build", "tmux.conf");
  if (!existsSync(tmuxConfDst)) {
    mkdirSync(join(BACKEND_DIR, "build"), { recursive: true });
    copyFileSync(join(REPO_ROOT, "configs", "tmux", "default.conf"), tmuxConfDst);
  }

  const gridBin = join(rootTmp, "grid");
  execFileSync("go", ["build", "-o", gridBin, "./cmd/grid"], {
    cwd: BACKEND_DIR,
    timeout: 90_000,
    stdio: "pipe",
  });

  const port = await allocateFreePort();
  const origin = `http://127.0.0.1:${port}`;
  const server = spawn(gridBin, ["serve"], {
    cwd: homeDir,
    env: {
      ...process.env,
      HOME: homeDir,
      XDG_STATE_HOME: stateDir,
      XDG_CONFIG_HOME: configDir,
      GRID_CONFIG_DIR: configDir,
      GRID_HOST: "127.0.0.1",
      GRID_PORT: String(port),
      GRID_CODE_SERVER_PORT: String(port + 100),
      TMUX_TMPDIR: tmuxDir,
    },
    stdio: ["ignore", "pipe", "pipe"],
  });

  try {
    const deadline = Date.now() + 15_000;
    while (Date.now() < deadline) {
      try {
        const r = await fetch(`${origin}/api/health`);
        if (r.ok) break;
      } catch {
        // retry
      }
      await new Promise((r) => setTimeout(r, 100));
    }

    const hostDoc = await (await fetch(`${origin}/api/grid/host`)).json();
    const wsCreated = await (
      await fetch(`${origin}/api/grid/workspaces`, {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Grid-Api-Version": "1" },
        body: JSON.stringify({
          expected_rev: hostDoc.rev,
          slug: "bench-ws",
          name: "Bench",
          default_cwd: homeDir,
        }),
      })
    ).json();
    const tabCreated = await (
      await fetch(`${origin}/api/grid/workspaces/${wsCreated.workspace.id}/tabs`, {
        method: "POST",
        headers: { "Content-Type": "application/json", "X-Grid-Api-Version": "1" },
        body: JSON.stringify({
          expected_rev: wsCreated.workspace.rev,
          title: "bench",
          surface: { kind: "terminal", title: "bench", terminal: { cwd: homeDir, shell: true } },
        }),
      })
    ).json();

    const wsSlug = "bench-ws";
    const tabId = tabCreated.tab?.id ?? tabCreated.workspace.tab_order[0];
    const surfaceId = tabCreated.workspace.tabs[tabId].layout.active_surface_id;

    const viewerStats = await measureMode({
      mode: "viewer",
      flag: "--no-bundled-ui",
      origin,
      wsSlug,
      tabId,
      surfaceId,
    });
    const bundledStats = await measureMode({
      mode: "bundled",
      flag: "--bundled-ui",
      origin,
      wsSlug,
      tabId,
      surfaceId,
    });

    const report = {
      samples: LATENCY_SAMPLES,
      warmup: WARMUP_SAMPLES,
      viewer: viewerStats,
      bundled: bundledStats,
      deltaMs: {
        p50: Number((bundledStats.p50Ms - viewerStats.p50Ms).toFixed(2)),
        p95: Number((bundledStats.p95Ms - viewerStats.p95Ms).toFixed(2)),
        p99: Number((bundledStats.p99Ms - viewerStats.p99Ms).toFixed(2)),
      },
    };

    const benchDir = join(REPO_ROOT, ".bench");
    mkdirSync(benchDir, { recursive: true });
    writeFileSync(join(benchDir, "desktop-latency.json"), JSON.stringify(report, null, 2) + "\n");

    console.log("\n### Desktop Interactive Keystroke->Echo Latency (Isolated Rig)");
    console.log("| Mode | Samples | min (ms) | p50 (ms) | p95 (ms) | p99 (ms) | mean (ms) |");
    console.log("|---|---:|---:|---:|---:|---:|---:|");
    console.log(
      `| Existing Viewer (\`--no-bundled-ui\`) | ${viewerStats.count} | ${viewerStats.minMs} | ${viewerStats.p50Ms} | ${viewerStats.p95Ms} | ${viewerStats.p99Ms} | ${viewerStats.meanMs} |`,
    );
    console.log(
      `| Bundled UI (\`--bundled-ui\`, \`grid-app://ui/\`) | ${bundledStats.count} | ${bundledStats.minMs} | ${bundledStats.p50Ms} | ${bundledStats.p95Ms} | ${bundledStats.p99Ms} | ${bundledStats.meanMs} |`,
    );
    console.log(
      `\nDelta (Bundled - Viewer): p50=${report.deltaMs.p50}ms, p95=${report.deltaMs.p95}ms, p99=${report.deltaMs.p99}ms\n`,
    );
  } finally {
    try {
      server.kill("SIGTERM");
    } catch {
      // ignore
    }
    const muxRoot = join(stateDir, "grid", "mux");
    try {
      const pid = Number(readFileSync(join(muxRoot, "gmuxd.pid"), "utf8").trim());
      if (Number.isInteger(pid) && pid > 1) process.kill(pid, "SIGTERM");
    } catch {
      // ignore
    }
    try {
      for (const entry of readdirSync(muxRoot)) {
        try {
          const pid = Number(readFileSync(join(muxRoot, entry, "gmuxd.pid"), "utf8").trim());
          if (Number.isInteger(pid) && pid > 1) process.kill(pid, "SIGTERM");
        } catch {
          // ignore
        }
      }
    } catch {
      // ignore
    }
    rmSync(rootTmp, { recursive: true, force: true });
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
