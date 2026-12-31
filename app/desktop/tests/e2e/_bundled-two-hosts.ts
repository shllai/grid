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
  chmodSync,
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
import { tmpdir, userInfo } from "node:os";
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
  private readonly extraEnv: Record<string, string>;

  constructor(
    binaryPath: string,
    port: number,
    label: string,
    extraArgs: string[] = [],
    extraEnv: Record<string, string> = {},
  ) {
    this.binaryPath = binaryPath;
    this.port = port;
    this.origin = `http://127.0.0.1:${port}`;
    this.extraArgs = extraArgs;
    this.extraEnv = extraEnv;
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
      ...this.extraEnv,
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
      const wsRes = await fetch(`${this.origin}/api/grid/workspace`, {
        signal: AbortSignal.timeout(1500),
      });
      if (wsRes.ok) {
        const wsDoc = (await wsRes.json()) as {
          workspace?: { rev?: number; page_order?: string[] };
        };
        let rev = wsDoc.workspace?.rev ?? 1;
        for (const pageId of wsDoc.workspace?.page_order ?? []) {
          const delRes = await fetch(
            `${this.origin}/api/grid/pages/${encodeURIComponent(pageId)}/close`,
            {
              method: "POST",
              headers: {
                "Content-Type": "application/json",
                "X-Grid-Api-Version": "2",
              },
              body: JSON.stringify({ expected_rev: rev }),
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

    // Terminate any remaining detached gmuxd process spawned inside this host's state dir.
    const muxRoot = join(this.stateDir, "grid", "mux");
    const tryKillPidFile = (pidFile: string) => {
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
    };
    tryKillPidFile(join(muxRoot, "gmuxd.pid"));
    try {
      for (const entry of readdirSync(muxRoot)) {
        tryKillPidFile(join(muxRoot, entry, "gmuxd.pid"));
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
): Promise<{ workspaceId: string; pageId: string; tabId: string; surfaceId: string; rev: number }> {
  const wsRes = await fetch(`${origin}/api/grid/workspace`);
  if (!wsRes.ok) throw new Error(`GET /api/grid/workspace failed: ${wsRes.status}`);
  const wsDoc = (await wsRes.json()) as { workspace: { host_id: string; rev: number } };

  const createRes = await fetch(`${origin}/api/grid/pages`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-Grid-Api-Version": "2",
    },
    body: JSON.stringify({
      expected_rev: wsDoc.workspace.rev,
      title: slug || name,
      tab: {
        kind: "terminal",
        title: "dev",
        terminal: { spawn: { cwd } },
      },
    }),
  });
  if (!createRes.ok) {
    throw new Error(`POST /api/grid/pages failed: ${createRes.status} ${await createRes.text()}`);
  }
  const created = (await createRes.json()) as {
    workspace: { host_id: string; rev: number };
    page: { id: string };
    tab: { id: string };
  };
  return {
    workspaceId: created.workspace.host_id,
    pageId: created.page.id,
    tabId: created.tab.id,
    surfaceId: created.tab.id,
    rev: created.workspace.rev,
  };
}

export async function addWebSurfaceViaApi(
  origin: string,
  _workspaceId: string,
  tabId: string,
  webUrl: string,
): Promise<string> {
  const wsRes = await fetch(`${origin}/api/grid/workspace`);
  if (!wsRes.ok) throw new Error(`GET /api/grid/workspace failed: ${wsRes.status}`);
  const wsBody = (await wsRes.json()) as {
    workspace: {
      rev: number;
      selected_page_id?: string;
      page_order: string[];
      tabs: Record<string, { page_id: string }>;
    };
  };
  const pageId =
    wsBody.workspace.tabs[tabId]?.page_id ??
    wsBody.workspace.selected_page_id ??
    wsBody.workspace.page_order[0];
  const addRes = await fetch(`${origin}/api/grid/tabs`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-Grid-Api-Version": "2",
    },
    body: JSON.stringify({
      expected_rev: wsBody.workspace.rev,
      placement: { mode: "top_left", page_id: pageId },
      tab: {
        kind: "webview",
        title: "Stub",
        webview: { url: webUrl },
      },
    }),
  });
  if (!addRes.ok) throw new Error(`POST /api/grid/tabs failed: ${addRes.status}`);
  const body = (await addRes.json()) as { tab: { id: string } };
  return body.tab.id;
}

export async function selectSurfaceViaApi(
  origin: string,
  _workspaceId: string,
  _tabId: string,
  surfaceId: string,
): Promise<void> {
  const wsRes = await fetch(`${origin}/api/grid/workspace`);
  if (!wsRes.ok) throw new Error(`GET /api/grid/workspace failed: ${wsRes.status}`);
  const wsBody = (await wsRes.json()) as { workspace: { rev: number } };
  const res = await fetch(
    `${origin}/api/grid/tabs/${encodeURIComponent(surfaceId)}/select`,
    {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Grid-Api-Version": "2",
      },
      body: JSON.stringify({ expected_rev: wsBody.workspace.rev }),
    },
  );
  if (!res.ok) throw new Error(`POST /api/grid/tabs/select failed: ${res.status}`);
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
      server.closeAllConnections?.();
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
            api: { current: 2, min: 2, max: 2, header: "X-Grid-Api-Version" },
          }),
        );
      }
      return;
    }
    if (req.url === "/api/grid/workspace" && req.method === "GET") {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(
        JSON.stringify({
          store_state: "ok",
          workspace: {
            schema_version: 3,
            host_id: "host_y8m4k2qx7n3p",
            rev: 1,
            updated_at: "2026-12-30T00:00:00Z",
            name: "strict-426-host",
            selected_page_id: "",
            page_order: [],
            pages: {},
            tabs: {},
            plan_bindings: [],
          },
          selection: { selected_page_id: "", focused_tab_id: "", visible_tab_ids: [] },
          tabs: {},
          engine: { reachable: true, status: "running" },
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
      server.closeAllConnections?.();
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
      server.closeAllConnections?.();
      await new Promise<void>((resolve) => server.close(() => resolve()));
    },
  };
}

export function seedBundledHostsFile(
  configHome: string,
  activeId: string | null,
  hosts: Array<{ id: string; name: string; url: string; sshTunnel?: { target: string; remotePort: number; sshPort?: number } }>,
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

/**
 * Start an isolated OpenSSH `sshd` on loopback with ephemeral host/user keys
 * and a `~/.ssh/config` alias inside `homeDir` (never touching the user's
 * `~/.ssh`). Falls back to a Node TCP forwarder `ssh` shim in `binDir` if
 * `/usr/sbin/sshd` is unavailable.
 */
export async function setupIsolatedSshFixture(homeDir: string): Promise<{
  target: string;
  sshPort: number;
  binDir: string;
  close: () => Promise<void>;
}> {
  const sshDir = join(homeDir, ".ssh");
  const binDir = join(homeDir, "ssh-bin");
  mkdirSync(sshDir, { recursive: true, mode: 0o700 });
  mkdirSync(binDir, { recursive: true });

  const sshdBin = existsSync("/usr/sbin/sshd") ? "/usr/sbin/sshd" : null;
  if (sshdBin) {
    const sshPort = await allocateFreePort();
    const hostKey = join(sshDir, "host_ed25519");
    const userKey = join(sshDir, "id_ed25519");
    const authKeys = join(sshDir, "authorized_keys");
    const knownHosts = join(sshDir, "known_hosts");
    const sshdCfg = join(sshDir, "sshd_config");
    const pidFile = join(sshDir, "sshd.pid");

    execFileSync("ssh-keygen", ["-t", "ed25519", "-N", "", "-f", hostKey, "-q"], { stdio: "pipe" });
    execFileSync("ssh-keygen", ["-t", "ed25519", "-N", "", "-f", userKey, "-q"], { stdio: "pipe" });
    copyFileSync(`${userKey}.pub`, authKeys);
    chmodSync(authKeys, 0o600);
    const hostPub = readFileSync(`${hostKey}.pub`, "utf8").trim();
    writeFileSync(knownHosts, `[127.0.0.1]:${sshPort} ${hostPub}\n`, { encoding: "utf8", mode: 0o600 });

    writeFileSync(
      sshdCfg,
      [
        `Port ${sshPort}`,
        "ListenAddress 127.0.0.1",
        `HostKey ${hostKey}`,
        `AuthorizedKeysFile ${authKeys}`,
        "StrictModes no",
        "UsePAM no",
        "PasswordAuthentication no",
        "PubkeyAuthentication yes",
        "AllowTcpForwarding yes",
        "Subsystem sftp internal-sftp",
        `PidFile ${pidFile}`,
        "",
      ].join("\n"),
      "utf8",
    );

    const user = userInfo().username;
    writeFileSync(
      join(sshDir, "config"),
      [
        "Host isolated-vm",
        "  HostName 127.0.0.1",
        `  Port ${sshPort}`,
        `  User ${user}`,
        `  IdentityFile ${userKey}`,
        `  UserKnownHostsFile ${knownHosts}`,
        "  StrictHostKeyChecking yes",
        "",
      ].join("\n"),
      { encoding: "utf8", mode: 0o600 },
    );

    const proc = spawn(sshdBin, ["-f", sshdCfg, "-e", "-D"], {
      stdio: ["ignore", "pipe", "pipe"],
    });
    const sshWrapper = join(binDir, "ssh");
    writeFileSync(
      sshWrapper,
      `#!/bin/sh\nexec /usr/bin/ssh -F ${JSON.stringify(join(sshDir, "config"))} "$@"\n`,
      { encoding: "utf8", mode: 0o755 },
    );
    chmodSync(sshWrapper, 0o755);
    const deadline = Date.now() + 8000;
    while (Date.now() < deadline) {
      const ok = await new Promise<boolean>((resolve) => {
        const s = net.createConnection({ host: "127.0.0.1", port: sshPort });
        s.once("connect", () => {
          s.destroy();
          resolve(true);
        });
        s.once("error", () => resolve(false));
      });
      if (ok) break;
      await new Promise((r) => setTimeout(r, 80));
    }

    return {
      target: "isolated-vm",
      sshPort,
      binDir,
      close: async () => {
        if (proc.exitCode === null) {
          proc.kill("SIGTERM");
          await new Promise<void>((resolve) => {
            const t = setTimeout(() => {
              try {
                proc.kill("SIGKILL");
              } catch {
                // ignore
              }
              resolve();
            }, 2000);
            proc.once("exit", () => {
              clearTimeout(t);
              resolve();
            });
          });
        }
      },
    };
  }

  // Fallback TCP forwarder shim when /usr/sbin/sshd is absent.
  const sshShim = join(binDir, "ssh");
  writeFileSync(
    sshShim,
    `#!/usr/bin/env node
const net = require("node:net");
const args = process.argv.slice(2);
const lIdx = args.indexOf("-L");
if (lIdx < 0 || !args[lIdx + 1]) process.exit(2);
const parts = args[lIdx + 1].split(":");
const localPort = Number(parts[1]);
const remotePort = Number(parts[3]);
const server = net.createServer((client) => {
  const upstream = net.createConnection({ host: "127.0.0.1", port: remotePort });
  client.pipe(upstream);
  upstream.pipe(client);
  client.on("error", () => upstream.destroy());
  upstream.on("error", () => client.destroy());
});
server.listen(localPort, "127.0.0.1");
process.on("SIGTERM", () => server.close(() => process.exit(0)));
`,
    { encoding: "utf8", mode: 0o755 },
  );
  return {
    target: "isolated-vm",
    sshPort: 22,
    binDir,
    close: async () => {},
  };
}

export async function startCodeServerStubOnPort(port: number): Promise<{ close: () => Promise<void> }> {
  const server = http.createServer((req, res) => {
    res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
    res.end(`<!doctype html><html><head><title>Code Stub</title></head><body><h1 id="code-stub-ok" data-url="${req.url ?? "/"}">CODE_SERVER_ROUTED</h1></body></html>`);
  });
  await new Promise<void>((resolve) => server.listen(port, "127.0.0.1", resolve));
  return {
    close: async () => {
      server.closeAllConnections?.();
      await new Promise<void>((resolve) => server.close(() => resolve()));
    },
  };
}

export async function startUpdateReleaseStub(version: string): Promise<{
  url: string;
  getRequestCount: () => number;
  close: () => Promise<void>;
}> {
  let reqCount = 0;
  const server = http.createServer((_req, res) => {
    reqCount += 1;
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(
      JSON.stringify({
        tag_name: `v${version}`,
        draft: false,
        prerelease: false,
        html_url: `https://github.com/shllai/grid/releases/tag/v${version}`,
        assets: [
          {
            name: `grid-desktop-${version}-arm64.dmg`,
            browser_download_url: `https://github.com/shllai/grid/releases/download/v${version}/grid-desktop-${version}-arm64.dmg`,
          },
          {
            name: `grid-desktop-${version}-x86_64.AppImage`,
            browser_download_url: `https://github.com/shllai/grid/releases/download/v${version}/grid-desktop-${version}-x86_64.AppImage`,
          },
          {
            name: `grid-desktop-${version}-arm64.AppImage`,
            browser_download_url: `https://github.com/shllai/grid/releases/download/v${version}/grid-desktop-${version}-arm64.AppImage`,
          },
        ],
      }),
    );
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const addr = server.address();
  if (!addr || typeof addr === "string") throw new Error("Update stub failed to bind");
  return {
    url: `http://127.0.0.1:${addr.port}/releases/latest`,
    getRequestCount: () => reqCount,
    close: async () => {
      server.closeAllConnections?.();
      await new Promise<void>((resolve) => server.close(() => resolve()));
    },
  };
}

/**
 * Simulated compatible older server omitting the `api` version object from
 * `/api/health` (pre-negotiation transition contract).
 */
export async function startLegacyCompatibleServer(): Promise<{
  origin: string;
  close: () => Promise<void>;
}> {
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
      res.end(
        JSON.stringify({
          status: "ok",
          hostname: "legacy-box",
          version: "0.0.9",
          api: { current: 2, min: 2, max: 2, header: "X-Grid-Api-Version" },
        }),
      );
      return;
    }
    if (req.url === "/api/grid/workspace") {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(
        JSON.stringify({
          store_state: "ok",
          workspace: {
            schema_version: 3,
            host_id: "host_9p3n7xq2k4m8",
            rev: 1,
            updated_at: "2026-12-30T00:00:00Z",
            name: "legacy-box",
            selected_page_id: "pg_3mx8k4qp9w2d",
            page_order: ["pg_3mx8k4qp9w2d"],
            pages: {
              pg_3mx8k4qp9w2d: {
                id: "pg_3mx8k4qp9w2d",
                title: "legacy-ws",
                focused_pane_id: "pane_01",
                focused_tab_id: "tab_7kf3m9x2qp4d",
                layout: {
                  type: "pane",
                  id: "pane_01",
                  active_tab_id: "tab_7kf3m9x2qp4d",
                  tab_ids: ["tab_7kf3m9x2qp4d"],
                },
                created_at: "2026-12-30T00:00:00Z",
                updated_at: "2026-12-30T00:00:00Z",
              },
            },
            tabs: {
              tab_7kf3m9x2qp4d: {
                id: "tab_7kf3m9x2qp4d",
                page_id: "pg_3mx8k4qp9w2d",
                kind: "terminal",
                title: "Shell",
                created_at: "2026-12-30T00:00:00Z",
                updated_at: "2026-12-30T00:00:00Z",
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
            tab_7kf3m9x2qp4d: { id: "tab_7kf3m9x2qp4d", kind: "terminal", state: "live" },
          },
          engine: { reachable: true, status: "running" },
        }),
      );
      return;
    }
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify({ plans: [], accounts: [], entries: [], status: "missing", repos: [] }));
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const addr = server.address();
  if (!addr || typeof addr === "string") throw new Error("Legacy server failed to bind");
  return {
    origin: `http://127.0.0.1:${addr.port}`,
    close: async () => {
      server.closeAllConnections?.();
      await new Promise<void>((resolve) => server.close(() => resolve()));
    },
  };
}
