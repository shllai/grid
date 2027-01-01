/**
 * Shared isolated-rig helpers for bundled-UI two-host Electron E2E, latency
 * comparison, and shell demo specs.
 *
 * Every host instance runs in its own ephemeral `mkdtemp` root (`HOME`,
 * `XDG_STATE_HOME`, `GRID_CONFIG_DIR`, `TMUX_TMPDIR`) on an ephemeral loopback
 * port, never touching live workspaces, ambient `grid serve`, or user
 * `gmuxd`/tmux servers.
 *
 * Process ownership, bounded teardown, survivor reporting, and resource
 * inventories live in `_fixture-lifecycle.ts` and are re-exported here so
 * every desktop/frontend caller shares one teardown contract.
 */
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import http from "node:http";
import https from "node:https";
import { tmpdir } from "node:os";
import { join } from "node:path";

export {
  allocateFreePort,
  buildBackendBinary,
  closeElectronApp,
  collectFixtureInventory,
  createSupervisedGriddStub,
  findOwnedProcesses,
  FIXTURE_ID_ENV,
  fixtureRegistry,
  FixtureScope,
  IsolatedGridDaemon,
  isPidAlive,
  killIsolatedTmuxDir,
  setupIsolatedSshFixture,
  terminatePidsBounded,
  type ElectronAppLike,
  type FixtureInventory,
  type FixtureOwnershipSpec,
  type IsolatedSshFixture,
  type ListenerRecord,
  type ManagedFixture,
  type ProcessRecord,
  type SocketRecord,
  type SupervisedGriddStubHandle,
  type TeardownReport,
} from "./_fixture-lifecycle";

export async function createGridWorkspaceViaApi(
  origin: string,
  slug: string,
  name: string,
  cwd: string,
  token?: string,
): Promise<{ workspaceId: string; pageId: string; tabId: string; surfaceId: string; rev: number }> {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    "X-Grid-Api-Version": "2",
  };
  if (token) headers.Authorization = `Bearer ${token}`;

  const wsRes = await fetch(`${origin}/api/grid/workspace`, { headers });
  if (!wsRes.ok) throw new Error(`GET /api/grid/workspace failed: ${wsRes.status}`);
  const wsDoc = (await wsRes.json()) as { workspace: { host_id: string; rev: number } };

  const createRes = await fetch(`${origin}/api/grid/pages`, {
    method: "POST",
    headers,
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
    workspace: { rev: number };
  };
  const addRes = await fetch(`${origin}/api/grid/tabs/${encodeURIComponent(tabId)}/split`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-Grid-Api-Version": "2",
    },
    body: JSON.stringify({
      expected_rev: wsBody.workspace.rev,
      dir: "h",
      side: "after",
      tab: {
        kind: "webview",
        title: "Stub",
        webview: { url: webUrl },
      },
    }),
  });
  if (!addRes.ok) throw new Error(`POST /api/grid/tabs/${tabId}/split failed: ${addRes.status}`);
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
  const res = await fetch(`${origin}/api/grid/workspace/select`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-Grid-Api-Version": "2",
    },
    body: JSON.stringify({ expected_rev: wsBody.workspace.rev, tab_id: surfaceId }),
  });
  if (!res.ok) throw new Error(`POST /api/grid/workspace/select failed: ${res.status}`);
}

export async function startSelfSignedHttpsServer(): Promise<{
  origin: string;
  close: () => Promise<void>;
}> {
  const dir = mkdtempSync(join(tmpdir(), "grid-selfsigned-"));
  try {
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
    await new Promise<void>((resolve, reject) => {
      server.once("error", reject);
      server.listen(0, "127.0.0.1", resolve);
    });
    const addr = server.address();
    if (!addr || typeof addr === "string") {
      server.close();
      throw new Error("HTTPS server failed to bind");
    }

    return {
      origin: `https://127.0.0.1:${addr.port}`,
      close: async () => {
        server.closeAllConnections?.();
        await new Promise<void>((resolve) => server.close(() => resolve()));
        rmSync(dir, { recursive: true, force: true });
      },
    };
  } catch (err) {
    rmSync(dir, { recursive: true, force: true });
    throw err;
  }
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
  hosts: Array<{
    id: string;
    name: string;
    url: string;
    canonicalUrl?: string;
    instanceColor?: string;
  }>,
  opts?: { defaultHostId?: string; localDaemonAutoStart?: boolean },
): Record<string, string> {
  mkdirSync(configHome, { recursive: true });
  const hostIdRe = /^host_[0123456789abcdefghjkmnpqrstvwxyz]{12}$/;
  const isLoopback = (raw: string): boolean => {
    try {
      const h = new URL(raw).hostname.toLowerCase();
      return h === "localhost" || h === "[::1]" || /^127\.\d+\.\d+\.\d+$/.test(h);
    } catch {
      return false;
    }
  };

  const localHosts: Array<{
    url: string;
    hostId?: string;
    name?: string;
    instanceColor?: string;
    canonicalUrl?: string;
  }> = [];
  const yamlEntries: Array<{ url: string; host_id?: string }> = [];
  const yamlCache: Record<string, { name?: string; instance_color?: string }> = {};
  const unverifiedLabels: Record<string, string> = {};
  const order: string[] = [];
  const idMap: Record<string, string> = {};

  for (const h of hosts) {
    const origin = new URL(h.url).origin;
    const validId = hostIdRe.test(h.id) ? h.id : undefined;
    if (isLoopback(origin)) {
      const key = validId ?? `local:${origin}`;
      idMap[h.id] = key;
      localHosts.push({
        url: origin,
        ...(validId ? { hostId: validId } : {}),
        ...(h.name ? { name: h.name } : {}),
        ...(h.instanceColor ? { instanceColor: h.instanceColor } : {}),
        ...(h.canonicalUrl ? { canonicalUrl: h.canonicalUrl } : {}),
      });
      order.push(key);
    } else if (origin.startsWith("https://")) {
      const key = validId ?? `unverified:${origin}`;
      idMap[h.id] = key;
      yamlEntries.push({ url: origin, ...(validId ? { host_id: validId } : {}) });
      if (validId && (h.name || h.instanceColor)) {
        yamlCache[validId] = {
          ...(h.name ? { name: h.name } : {}),
          ...(h.instanceColor ? { instance_color: h.instanceColor } : {}),
        };
      } else if (!validId && h.name) {
        unverifiedLabels[origin] = h.name;
      }
      order.push(key);
    }
  }

  if (yamlEntries.length > 0 || opts?.defaultHostId) {
    const lines = ["version: 2"];
    if (yamlEntries.length === 0) {
      lines.push("hosts: []");
    } else {
      lines.push("hosts:");
      for (const e of yamlEntries) {
        lines.push(`  - url: ${e.url}`);
        if (e.host_id) lines.push(`    host_id: ${e.host_id}`);
      }
    }
    if (opts?.defaultHostId) {
      lines.push(`default_host: ${opts.defaultHostId}`);
    }
    const cacheKeys = Object.keys(yamlCache).sort();
    if (cacheKeys.length > 0) {
      lines.push("cache:");
      for (const k of cacheKeys) {
        lines.push(`  ${k}:`);
        if (yamlCache[k].name) lines.push(`    name: ${JSON.stringify(yamlCache[k].name)}`);
        if (yamlCache[k].instance_color) lines.push(`    instance_color: ${yamlCache[k].instance_color}`);
      }
    }
    writeFileSync(join(configHome, "hosts.yaml"), `${lines.join("\n")}\n`, "utf8");
  }

  const mappedActive = activeId !== null ? (idMap[activeId] ?? null) : null;
  writeFileSync(
    join(configHome, "prefs.json"),
    JSON.stringify(
      {
        version: 1,
        strip: { effect: "glow", motion: "slide", glint: true },
        view: { zoomLevel: 0 },
        ui: { bundledUi: true },
        ...(opts?.localDaemonAutoStart !== undefined
          ? { localDaemon: { autoStart: opts.localDaemonAutoStart } }
          : {}),
        viewer: {},
        hosts: {
          activeKey: mappedActive,
          order,
          lastPaths: {},
          localHosts,
          migratedFromHostsJson: true,
          ...(Object.keys(unverifiedLabels).length > 0 ? { unverifiedLabels } : {}),
        },
      },
      null,
      2,
    ) + "\n",
    "utf8",
  );
  return idMap;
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
