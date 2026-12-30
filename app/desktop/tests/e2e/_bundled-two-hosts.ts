/**
 * Shared isolated-rig helpers for bundled-UI two-host Electron E2E, latency
 * comparison, and shell demo specs.
 *
 * Every host instance runs in its own ephemeral `mkdtemp` root (`HOME`,
 * `XDG_STATE_HOME`, `GRID_CONFIG_DIR`, `TMUX_TMPDIR`) on an ephemeral loopback
 * port, never touching live workspaces, ambient `grid serve`, or user
 * `gmuxd`/tmux servers.
 */
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import {
  copyFileSync,
  existsSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  mkdirSync,
  writeFileSync,
} from "node:fs";
import http from "node:http";
import https from "node:https";
import net from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";

const REPO_ROOT = join(__dirname, "..", "..", "..", "..");
const BACKEND_DIR = join(REPO_ROOT, "app", "backend");

export async function allocateFreePort(): Promise<number> {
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

function ensureTmuxConfForGoEmbed(): void {
  const src = join(REPO_ROOT, "configs", "tmux", "default.conf");
  const dst = join(BACKEND_DIR, "build", "tmux.conf");
  if (!existsSync(dst)) {
    mkdirSync(join(BACKEND_DIR, "build"), { recursive: true });
    copyFileSync(src, dst);
  }
}

export function buildBackendBinary(target: "gridd" | "grid", outDir: string): string {
  ensureTmuxConfForGoEmbed();
  mkdirSync(outDir, { recursive: true });
  const binPath = join(outDir, target);
  execFileSync("go", ["build", "-o", binPath, `./cmd/${target}`], {
    cwd: BACKEND_DIR,
    timeout: 90_000,
    stdio: "pipe",
  });
  return binPath;
}

export class IsolatedGridDaemon {
  readonly port: number;
  readonly origin: string;
  readonly rootDir: string;
  readonly stateDir: string;
  readonly configDir: string;
  readonly homeDir: string;
  readonly tmuxDir: string;
  private proc: ChildProcess | null = null;
  private readonly binaryPath: string;
  private readonly extraArgs: string[];

  constructor(
    binaryPath: string,
    port: number,
    label: string,
    extraArgs: string[] = [],
  ) {
    this.binaryPath = binaryPath;
    this.port = port;
    this.origin = `http://127.0.0.1:${port}`;
    this.extraArgs = extraArgs;
    this.rootDir = mkdtempSync(join(tmpdir(), `grid-isolated-${label}-`));
    this.stateDir = join(this.rootDir, "state");
    this.configDir = join(this.rootDir, "config");
    this.homeDir = join(this.rootDir, "home");
    this.tmuxDir = join(this.rootDir, "tmux");
    mkdirSync(this.stateDir, { recursive: true });
    mkdirSync(this.configDir, { recursive: true });
    mkdirSync(this.homeDir, { recursive: true });
    mkdirSync(this.tmuxDir, { recursive: true });
    // Prevent interactive first-run wizards (e.g. zsh-newuser-install) in isolated HOME.
    writeFileSync(join(this.homeDir, ".zshrc"), "PS1='$ '\n", "utf8");
    writeFileSync(join(this.homeDir, ".bashrc"), "PS1='$ '\n", "utf8");
  }

  async start(timeoutMs = 15_000): Promise<void> {
    if (this.proc) return;
    const env: NodeJS.ProcessEnv = {
      ...process.env,
      HOME: this.homeDir,
      XDG_STATE_HOME: this.stateDir,
      XDG_CONFIG_HOME: this.configDir,
      GRID_CONFIG_DIR: this.configDir,
      GRID_HOST: "127.0.0.1",
      GRID_PORT: String(this.port),
      GRID_CODE_SERVER_PORT: String(this.port + 100),
      TMUX_TMPDIR: this.tmuxDir,
    };
    const child = spawn(this.binaryPath, this.extraArgs, {
      cwd: this.homeDir,
      env,
      stdio: ["ignore", "pipe", "pipe"],
    });
    this.proc = child;

    let stderrTail = "";
    child.stderr?.on("data", (chunk: Buffer) => {
      stderrTail = (stderrTail + chunk.toString("utf8")).slice(-2000);
    });

    const deadline = Date.now() + timeoutMs;
    while (Date.now() < deadline) {
      if (child.exitCode !== null) {
        throw new Error(
          `Isolated daemon exited early (code ${child.exitCode}): ${stderrTail}`,
        );
      }
      try {
        const res = await fetch(`${this.origin}/api/health`, {
          signal: AbortSignal.timeout(1000),
        });
        if (res.ok) {
          const data = (await res.json()) as { status?: string };
          if (data.status === "ok") return;
        }
      } catch {
        // retry until deadline
      }
      await new Promise((r) => setTimeout(r, 100));
    }
    throw new Error(`Timed out waiting for ${this.origin}/api/health: ${stderrTail}`);
  }

  async stop(): Promise<void> {
    const child = this.proc;
    this.proc = null;
    if (!child || child.exitCode !== null) return;
    await new Promise<void>((resolve) => {
      const killTimer = setTimeout(() => {
        try {
          child.kill("SIGKILL");
        } catch {
          // ignore
        }
      }, 3000);
      child.once("exit", () => {
        clearTimeout(killTimer);
        resolve();
      });
      try {
        child.kill("SIGTERM");
      } catch {
        clearTimeout(killTimer);
        resolve();
      }
    });
  }

  async destroy(): Promise<void> {
    try {
      const hostRes = await fetch(`${this.origin}/api/grid/host`, {
        signal: AbortSignal.timeout(1500),
      });
      if (hostRes.ok) {
        const hostDoc = (await hostRes.json()) as {
          rev?: number;
          workspaces?: Array<{ id: string }>;
        };
        let rev = hostDoc.rev ?? 0;
        for (const ws of hostDoc.workspaces ?? []) {
          const delRes = await fetch(
            `${this.origin}/api/grid/workspaces/${encodeURIComponent(ws.id)}/delete`,
            {
              method: "POST",
              headers: {
                "Content-Type": "application/json",
                "X-Grid-Api-Version": "1",
              },
              body: JSON.stringify({ expected_rev: rev, force: true }),
              signal: AbortSignal.timeout(2000),
            },
          ).catch(() => null);
          if (delRes?.ok) rev += 1;
        }
      }
    } catch {
      // ignore cleanup API errors
    }

    await this.stop();

    // Terminate any remaining detached gmuxd processes spawned inside this host's state dir.
    const muxRoot = join(this.stateDir, "grid", "mux");
    try {
      for (const entry of readdirSync(muxRoot)) {
        const pidFile = join(muxRoot, entry, "gmuxd.pid");
        try {
          const pid = Number(readFileSync(pidFile, "utf8").trim());
          if (Number.isInteger(pid) && pid > 1) {
            try {
              process.kill(pid, "SIGTERM");
            } catch {
              // already exited
            }
          }
        } catch {
          // ignore missing pid file
        }
      }
    } catch {
      // ignore missing mux dir
    }

    rmSync(this.rootDir, { recursive: true, force: true });
  }
}

export async function createGridWorkspaceViaApi(
  origin: string,
  slug: string,
  name: string,
  cwd: string,
): Promise<{ workspaceId: string; tabId: string; surfaceId: string; muxId: string; rev: number }> {
  const hostRes = await fetch(`${origin}/api/grid/host`);
  if (!hostRes.ok) throw new Error(`GET /api/grid/host failed: ${hostRes.status}`);
  const hostDoc = (await hostRes.json()) as { rev: number };

  const createRes = await fetch(`${origin}/api/grid/workspaces`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-Grid-Api-Version": "1",
    },
    body: JSON.stringify({
      expected_rev: hostDoc.rev,
      slug,
      name,
      default_cwd: cwd,
    }),
  });
  if (!createRes.ok) {
    throw new Error(`POST /api/grid/workspaces failed: ${createRes.status} ${await createRes.text()}`);
  }
  const created = (await createRes.json()) as {
    workspace: {
      id: string;
      rev: number;
      mux_id: string;
    };
  };

  const tabRes = await fetch(
    `${origin}/api/grid/workspaces/${encodeURIComponent(created.workspace.id)}/tabs`,
    {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Grid-Api-Version": "1",
      },
      body: JSON.stringify({
        expected_rev: created.workspace.rev,
        title: "dev",
        surface: {
          kind: "terminal",
          title: "dev",
          terminal: { cwd, shell: true },
        },
      }),
    },
  );
  if (!tabRes.ok) {
    throw new Error(`POST /api/grid/workspaces/${created.workspace.id}/tabs failed: ${tabRes.status} ${await tabRes.text()}`);
  }
  const tabBody = (await tabRes.json()) as {
    workspace: {
      id: string;
      rev: number;
      mux_id: string;
      tab_order: string[];
      tabs: Record<string, { layout: { active_surface_id: string } }>;
    };
    tab: { id: string };
  };
  const tabId = tabBody.tab?.id ?? tabBody.workspace.tab_order[0];
  const surfaceId = tabBody.workspace.tabs[tabId].layout.active_surface_id;
  return {
    workspaceId: tabBody.workspace.id,
    tabId,
    surfaceId,
    muxId: tabBody.workspace.mux_id,
    rev: tabBody.workspace.rev,
  };
}

export async function addWebSurfaceViaApi(
  origin: string,
  workspaceId: string,
  tabId: string,
  webUrl: string,
): Promise<string> {
  const wsRes = await fetch(`${origin}/api/grid/workspaces/${encodeURIComponent(workspaceId)}`);
  if (!wsRes.ok) throw new Error(`GET workspace failed: ${wsRes.status}`);
  const wsBody = (await wsRes.json()) as {
    workspace: { rev: number; tabs: Record<string, { focused_stack_id: string }> };
  };
  const stackId = wsBody.workspace.tabs[tabId].focused_stack_id;
  const addRes = await fetch(
    `${origin}/api/grid/workspaces/${encodeURIComponent(workspaceId)}/surfaces/add`,
    {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Grid-Api-Version": "1",
      },
      body: JSON.stringify({
        expected_rev: wsBody.workspace.rev,
        tab_id: tabId,
        target_stack_id: stackId,
        split_dir: "h",
        split_after: true,
        surface: {
          kind: "webview",
          title: "Stub",
          webview: { url: webUrl },
        },
      }),
    },
  );
  if (!addRes.ok) throw new Error(`POST surfaces/add failed: ${addRes.status}`);
  const body = (await addRes.json()) as {
    surface: { id: string };
    workspace: { rev: number; tabs: Record<string, { layout: { active_surface_id?: string } }> };
  };
  return body.surface.id;
}

export async function selectSurfaceViaApi(
  origin: string,
  workspaceId: string,
  tabId: string,
  surfaceId: string,
): Promise<void> {
  const wsRes = await fetch(`${origin}/api/grid/workspaces/${encodeURIComponent(workspaceId)}`);
  if (!wsRes.ok) throw new Error(`GET workspace failed: ${wsRes.status}`);
  const wsBody = (await wsRes.json()) as { workspace: { rev: number } };
  const res = await fetch(
    `${origin}/api/grid/workspaces/${encodeURIComponent(workspaceId)}/layout`,
    {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Grid-Api-Version": "1",
      },
      body: JSON.stringify({
        expected_rev: wsBody.workspace.rev,
        tab_id: tabId,
        action: "select_surface",
        surface_id: surfaceId,
      }),
    },
  );
  if (!res.ok) throw new Error(`POST layout select_surface failed: ${res.status}`);
}

export async function startSelfSignedHttpsServer(): Promise<{
  origin: string;
  close: () => Promise<void>;
}> {
  const dir = mkdtempSync(join(tmpdir(), "grid-selfsigned-"));
  const keyPath = join(dir, "key.pem");
  const certPath = join(dir, "cert.pem");
  execFileSync(
    "openssl",
    [
      "req",
      "-x509",
      "-newkey",
      "rsa:2048",
      "-nodes",
      "-keyout",
      keyPath,
      "-out",
      certPath,
      "-days",
      "1",
      "-subj",
      "/CN=127.0.0.1",
    ],
    { timeout: 15_000, stdio: "pipe" },
  );

  const server = https.createServer(
    {
      key: readFileSync(keyPath),
      cert: readFileSync(certPath),
    },
    (req, res) => {
      if (req.url === "/api/health") {
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ status: "ok", hostname: "self-signed-host" }));
        return;
      }
      res.writeHead(404);
      res.end();
    },
  );
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const addr = server.address();
  if (!addr || typeof addr === "string") throw new Error("HTTPS server failed to bind");

  return {
    origin: `https://127.0.0.1:${addr.port}`,
    close: async () => {
      await new Promise<void>((resolve) => server.close(() => resolve()));
      rmSync(dir, { recursive: true, force: true });
    },
  };
}

export async function startVersionFaultServer(): Promise<{
  origin: string;
  setMode: (mode: "incompatible_health" | "reject_426_writes") => void;
  getWsAttemptCount: () => number;
  close: () => Promise<void>;
}> {
  let mode: "incompatible_health" | "reject_426_writes" = "incompatible_health";
  let wsAttempts = 0;

  const server = http.createServer((req, res) => {
    res.setHeader("Access-Control-Allow-Origin", "*");
    res.setHeader("Access-Control-Allow-Methods", "GET, POST, OPTIONS");
    res.setHeader("Access-Control-Allow-Headers", "Content-Type, X-Grid-Api-Version");

    if (req.method === "OPTIONS") {
      res.writeHead(204);
      res.end();
      return;
    }
    if (req.url === "/api/health") {
      res.writeHead(200, { "Content-Type": "application/json" });
      if (mode === "incompatible_health") {
        res.end(
          JSON.stringify({
            status: "ok",
            hostname: "future-host",
            serverMode: "headless",
            api: { current: 99, min: 99, max: 99, header: "X-Grid-Api-Version" },
          }),
        );
      } else {
        res.end(
          JSON.stringify({
            status: "ok",
            hostname: "strict-426-host",
            serverMode: "headless",
            api: { current: 1, min: 1, max: 1, header: "X-Grid-Api-Version" },
          }),
        );
      }
      return;
    }
    if (req.url === "/api/grid/host" && req.method === "GET") {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(
        JSON.stringify({
          store_state: "ok",
          host: {
            schema_version: 1,
            rev: 1,
            updated_at: "2026-12-30T00:00:00Z",
            workspace_order: [],
            workspaces: {},
          },
          workspaces: [],
        }),
      );
      return;
    }
    if (req.url?.startsWith("/api/plans")) {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ configured: false, plans: [] }));
      return;
    }
    if (req.url?.startsWith("/api/hop/repos")) {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ status: "missing", repos: [] }));
      return;
    }
    if (req.url?.startsWith("/api/linear/auth/status")) {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ accounts: [] }));
      return;
    }
    if (req.url?.startsWith("/api/settings/instance-color")) {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ color: null }));
      return;
    }
    if (req.url?.startsWith("/api/settings")) {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ entries: [] }));
      return;
    }
    if (req.url?.startsWith("/api/servers")) {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify([]));
      return;
    }
    if (req.url?.startsWith("/api/announcements")) {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({}));
      return;
    }
    if (req.url?.startsWith("/api/daemon/autostart")) {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ supported: false, summary: "unsupported" }));
      return;
    }
    if (req.method === "POST" && req.url?.startsWith("/api/")) {
      res.writeHead(426, { "Content-Type": "application/json" });
      res.end(
        JSON.stringify({
          error: "incompatible client API version 1 (server requires 99)",
          code: "incompatible_api_version",
          api: { current: 99, min: 99, max: 99, header: "X-Grid-Api-Version" },
        }),
      );
      return;
    }
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify([]));
  });

  server.on("upgrade", (_req, socket) => {
    wsAttempts += 1;
    socket.destroy();
  });

  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const addr = server.address();
  if (!addr || typeof addr === "string") throw new Error("Fault server failed to bind");

  return {
    origin: `http://127.0.0.1:${addr.port}`,
    setMode: (next) => {
      mode = next;
    },
    getWsAttemptCount: () => wsAttempts,
    close: async () => {
      await new Promise<void>((resolve) => server.close(() => resolve()));
    },
  };
}

export async function startGuestIsolationStub(label: string): Promise<{
  url: string;
  close: () => Promise<void>;
}> {
  const server = http.createServer((_req, res) => {
    res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
    res.end(`<!doctype html>
<html>
<head><title>Guest ${label}</title></head>
<body>
  <h1 id="guest-label">Guest ${label}</h1>
  <script>
    document.cookie = "guest_cookie=${label}; path=/";
    try { localStorage.setItem("guest_store", "${label}"); } catch (e) {}
    window.__guestProbe = {
      hasBridge: typeof window.gridShell !== "undefined",
      cookie: document.cookie,
      storage: (() => { try { return localStorage.getItem("guest_store"); } catch (e) { return null; } })(),
    };
  </script>
</body>
</html>`);
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const addr = server.address();
  if (!addr || typeof addr === "string") throw new Error("Guest stub failed to bind");
  return {
    url: `http://127.0.0.1:${addr.port}/`,
    close: async () => {
      await new Promise<void>((resolve) => server.close(() => resolve()));
    },
  };
}

export function seedBundledHostsFile(
  configHome: string,
  activeId: string | null,
  hosts: Array<{ id: string; name: string; url: string }>,
): void {
  mkdirSync(configHome, { recursive: true });
  writeFileSync(
    join(configHome, "hosts.json"),
    JSON.stringify({
      version: 1,
      activeId,
      hosts: hosts.map((h) => ({ ...h, nameOverride: true })),
    }),
    "utf8",
  );
}
