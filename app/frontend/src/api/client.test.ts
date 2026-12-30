import { afterEach, beforeAll, afterAll, describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import { server as mswServer } from "../../tests/msw/server";
import { resetMockSessions } from "../../tests/msw/handlers";
import {
  GRID_API_VERSION_HEADER,
  getActiveHostConnection,
  resetActiveHostConnectionForTest,
  setActiveHostConnection,
} from "@/lib/host-connection";
import {
  getHealth,
  getOperatorNotes,
  sendToWindow,
  sendOperatorRequest,
  startOperator,
  getHopRepos,
  scanHopRepos,
  addHopRepo,
  cloneHopRepo,
  removeHopRepo,
  ApiError,
  type GigPresetWrite,
  fetchGuiStatus,
  restartGui,
  saveOpenAIMCPKey,
  restartOpenAIMCP,
  getDirectories,
  getWorktrees,
  uploadFile,
  getInstanceColor,
  setInstanceName,
  getSettingsEntries,
  postSettings,
  getGigPresets,
  showGigPreset,
  getGigModels,
  refreshGigModels,
  putGigPreset,
  duplicateGigPreset,
  renameGigPreset,
  deleteGigPreset,
  setGigMachineDefault,
  getGigClisStatus,
  getGigQuota,
  getGigMcp,
  installGigMcp,
  removeGigMcp,
  installGigCli,
  upgradeGigCli,
  getFabConfig,
  postFabConfig,
  getRiffPresets,
  triggerUpdate,
  triggerForceUpdate,
  triggerRestart,
  checkForUpdates,
  DAEMON_SERVER,
  isInfraServer,
  compareServers,
  compareServersRanked,
  muteCron,
  editCron,
  getTailscaleStatus,
  postTailscaleLogout,
  postTailscaleRename,
  postTailscaleRetry,
  getHosts,
  addHost,
  removeHost,
  checkHosts,
  normalizeRemoteOrigin,
  probeRemoteHealth,
} from "./client";
import type { ServerInfo } from "./client";

beforeAll(() => mswServer.listen({ onUnhandledFrame: "error" }));
afterEach(() => {
  mswServer.resetHandlers();
  resetMockSessions();
  resetActiveHostConnectionForTest();
});
afterAll(() => mswServer.close());

describe("API client", () => {
  it("getHealth fetches GET /api/health with hostname", async () => {
    const health = await getHealth();
    expect(health.status).toBe("ok");
    expect(health.hostname).toBe("test-host");
  });

  it("getHealth surfaces the optional sshHost field when present", async () => {
    mswServer.use(
      http.get("/api/health", () =>
        HttpResponse.json({ status: "ok", hostname: "test-host", sshHost: "devbox" }),
      ),
    );
    const health = await getHealth();
    expect(health.sshHost).toBe("devbox");
  });

  it("sendToWindow POSTs /api/windows/:windowId/send with intent and server query", async () => {
    let capturedUrl = "";
    let capturedMethod = "";
    let capturedBody: { text?: string; mode?: string } = {};
    mswServer.use(
      http.post("/api/windows/:windowId/send", async ({ request }) => {
        capturedUrl = request.url;
        capturedMethod = request.method;
        const body: unknown = await request.json();
        if (typeof body === "object" && body !== null) capturedBody = body;
        return HttpResponse.json({ ok: true });
      }),
    );
    const result = await sendToWindow("runkit", "@0", "one\ntwo", "submit");
    expect(result.ok).toBe(true);
    expect(capturedMethod).toBe("POST");
    expect(capturedUrl).toMatch(/\/api\/windows\/%400\/send\?server=runkit$/);
    expect(capturedBody).toEqual({ text: "one\ntwo", mode: "submit" });
  });

  it("sendToWindow serializes target:\"agent\" and append:true only when set", async () => {
    const capturedBodies: unknown[] = [];
    mswServer.use(
      http.post("/api/windows/:windowId/send", async ({ request }) => {
        capturedBodies.push(await request.json());
        return HttpResponse.json({ ok: true });
      }),
    );
    await sendToWindow("runkit", "@0", "hello", "submit", "agent");
    await sendToWindow("runkit", "@0", "hello", "submit", "agent", { append: true });
    await sendToWindow("runkit", "@0", "hello", "insert-line", undefined, { append: true });
    await sendToWindow("runkit", "@0", "hello", "submit");
    expect(capturedBodies).toEqual([
      { text: "hello", mode: "submit", target: "agent" },
      { text: "hello", mode: "submit", target: "agent", append: true },
      { text: "hello", mode: "insert-line", append: true },
      { text: "hello", mode: "submit" },
    ]);
  });

  it("sendToWindow carries raw and enter modes without changing their text", async () => {
    const capturedBodies: unknown[] = [];
    mswServer.use(
      http.post("/api/windows/:windowId/send", async ({ request }) => {
        capturedBodies.push(await request.json());
        return HttpResponse.json({ ok: true });
      }),
    );
    await sendToWindow("runkit", "@0", "one\ntwo", "raw");
    await sendToWindow("runkit", "@0", "", "enter");
    expect(capturedBodies).toEqual([
      { text: "one\ntwo", mode: "raw" },
      { text: "", mode: "enter" },
    ]);
  });

  it("sendToWindow throws ApiError with the server message, status, and code", async () => {
    const probeError = "agent input not ready — message pasted but not echoed; Enter withheld.";
    mswServer.use(
      http.post("/api/windows/:windowId/send", () =>
        HttpResponse.json({ error: probeError, code: "probe_failure" }, { status: 409 }),
      ),
    );
    try {
      await sendToWindow("runkit", "@0", "a\nb", "submit");
      expect.fail("sendToWindow should reject");
    } catch (err) {
      expect(err).toBeInstanceOf(ApiError);
      if (!(err instanceof ApiError)) return;
      expect(err.message).toBe(probeError);
      expect(err.status).toBe(409);
      expect(err.code).toBe("probe_failure");
    }
  });

  it("ApiError tolerates a response without a code", async () => {
    mswServer.use(
      http.post("/api/windows/:windowId/send", () =>
        HttpResponse.json({ error: "plain failure" }, { status: 500 }),
      ),
    );
    try {
      await sendToWindow("runkit", "@0", "hello", "submit");
      expect.fail("sendToWindow should reject");
    } catch (err) {
      expect(err).toBeInstanceOf(ApiError);
      if (!(err instanceof ApiError)) return;
      expect(err.message).toBe("plain failure");
      expect(err.status).toBe(500);
      expect(err.code).toBeUndefined();
    }
  });

  it("getDirectories sends GET /api/directories?prefix=...", async () => {
    const dirs = await getDirectories("~/code/");
    expect(dirs).toHaveLength(2);
    expect(dirs[0]).toContain("project-a");
  });

  it("getWorktrees sends GET /api/worktrees?path=... and returns the payload", async () => {
    let capturedUrl = "";
    mswServer.use(
      http.get("/api/worktrees", ({ request }) => {
        capturedUrl = request.url;
        return HttpResponse.json({ repo: "proj", worktrees: [{ path: "/home/u/proj", branch: "main" }] });
      }),
    );
    const res = await getWorktrees("~/proj");
    expect(new URL(capturedUrl).searchParams.get("path")).toBe("~/proj");
    expect(res).toEqual({ repo: "proj", worktrees: [{ path: "/home/u/proj", branch: "main" }] });
  });

  it("getWorktrees reads an empty path and a failed request as no worktrees", async () => {
    expect(await getWorktrees("")).toEqual({ repo: "", worktrees: [] });
    mswServer.use(http.get("/api/worktrees", () => new HttpResponse(null, { status: 400 })));
    expect(await getWorktrees("~/bad")).toEqual({ repo: "", worktrees: [] });
  });

  it("uploadFile sends POST /api/sessions/:session/upload with server query", async () => {
    let capturedUrl = "";
    mswServer.use(
      http.post("/api/sessions/:session/upload", ({ request, params }) => {
        capturedUrl = request.url;
        const sess = params.session as string;
        return HttpResponse.json({ ok: true, path: `/tmp/uploads/${sess}/file.txt` });
      }),
    );
    const file = new File(["content"], "test.txt", { type: "text/plain" });
    const result = await uploadFile("runkit", "run-kit", file, "0");
    expect(result.ok).toBe(true);
    expect(result.path).toContain("run-kit");
    expect(capturedUrl).toContain("?server=runkit");
  });

  it("encodes server names with special characters", async () => {
    let capturedUrl = "";
    mswServer.use(
      http.post("/api/windows/:windowId/send", ({ request }) => {
        capturedUrl = request.url;
        return HttpResponse.json({ ok: true });
      }),
    );
    await sendToWindow("server with spaces", "@0", "", "enter");
    expect(capturedUrl).toContain("?server=server%20with%20spaces");
  });
});

describe("operator request outcomes", () => {
  it("distinguishes immediate window delivery from a queued response", async () => {
    let queued = false;
    mswServer.use(
      http.post("/api/windows/:windowId/operator-request", () =>
        queued
          ? HttpResponse.json({ queued: true }, { status: 202 })
          : HttpResponse.json({ ok: true }),
      ),
    );
    await expect(sendOperatorRequest("default", "@1", "fix-tab-name")).resolves.toEqual({
      outcome: "delivered",
    });
    queued = true;
    await expect(sendOperatorRequest("default", "@1", "fix-tab-name")).resolves.toEqual({
      outcome: "queued",
    });
  });

  it("carries the optional text only when non-empty", async () => {
    const bodies: unknown[] = [];
    mswServer.use(
      http.post("/api/windows/:windowId/operator-request", async ({ request }) => {
        bodies.push(await request.json());
        return HttpResponse.json({ ok: true });
      }),
    );
    await expect(sendOperatorRequest("default", "@1", "user-message", "hello operator")).resolves.toEqual({
      outcome: "delivered",
    });
    await expect(sendOperatorRequest("default", "@1", "fix-tab-name")).resolves.toEqual({
      outcome: "delivered",
    });
    expect(bodies).toEqual([
      { template: "user-message", text: "hello operator" },
      { template: "fix-tab-name" },
    ]);
  });
});

describe("startOperator", () => {
  it("posts an empty body to /api/operator/start and resolves the 202 receipt", async () => {
    const bodies: unknown[] = [];
    mswServer.use(
      http.post("/api/operator/start", async ({ request }) => {
        bodies.push(await request.json());
        expect(request.url).toContain("server=default");
        return HttpResponse.json({ windowId: "@7", server: "default" }, { status: 202 });
      }),
    );
    await expect(startOperator("default")).resolves.toEqual({ windowId: "@7", server: "default" });
    expect(bodies).toEqual([{}]);
  });

  it("posts the viewed window in the body when given", async () => {
    const bodies: unknown[] = [];
    mswServer.use(
      http.post("/api/operator/start", async ({ request }) => {
        bodies.push(await request.json());
        return HttpResponse.json({ windowId: "@7", server: "default" }, { status: 202 });
      }),
    );
    await expect(startOperator("default", "@1")).resolves.toEqual({ windowId: "@7", server: "default" });
    expect(bodies).toEqual([{ window: "@1" }]);
  });

  it("surfaces a 409 operator_exists as an ApiError carrying code and windowId", async () => {
    mswServer.use(
      http.post("/api/operator/start", () =>
        HttpResponse.json(
          { error: "operator already present", code: "operator_exists", windowId: "@3" },
          { status: 409 },
        ),
      ),
    );
    const err = await startOperator("default").catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    if (!(err instanceof ApiError)) throw new Error("expected ApiError");
    expect(err.status).toBe(409);
    expect(err.code).toBe("operator_exists");
    expect(err.windowId).toBe("@3");
  });

  it("rejects a 502 with the server's message", async () => {
    mswServer.use(
      http.post("/api/operator/start", () =>
        HttpResponse.json({ error: "run-kit operator: tmux list-windows failed: exit status 1" }, { status: 502 }),
      ),
    );
    await expect(startOperator("default")).rejects.toThrow(
      "run-kit operator: tmux list-windows failed: exit status 1",
    );
  });
});

describe("API request deduplication", () => {
  it("deduplicates concurrent GET requests to the same endpoint", async () => {
    let callCount = 0;
    mswServer.use(
      http.get("/api/health", () => {
        callCount++;
        return HttpResponse.json({ status: "ok", hostname: "test-host" });
      }),
    );

    const [a, b] = await Promise.all([getHealth(), getHealth()]);
    expect(callCount).toBe(1);
    expect(a.status).toBe("ok");
    expect(b.status).toBe("ok");
  });

  it("does not deduplicate POST requests", async () => {
    let callCount = 0;
    mswServer.use(
      http.post("/api/windows/:windowId/send", async ({ request }) => {
        callCount++;
        await request.json();
        return HttpResponse.json({ ok: true });
      }),
    );

    await Promise.all([
      sendToWindow("runkit", "@0", "", "enter"),
      sendToWindow("runkit", "@0", "", "enter"),
    ]);
    expect(callCount).toBe(2);
  });

  it("cleans up after resolve so sequential calls make fresh requests", async () => {
    let callCount = 0;
    mswServer.use(
      http.get("/api/health", () => {
        callCount++;
        return HttpResponse.json({ status: "ok", hostname: "test-host" });
      }),
    );

    await getHealth();
    expect(callCount).toBe(1);

    await getHealth();
    expect(callCount).toBe(2);
  });

  it("cleans up after reject so subsequent calls make fresh requests", async () => {
    let callCount = 0;
    mswServer.use(
      http.get("/api/health", () => {
        callCount++;
        return HttpResponse.json({ error: "boom" }, { status: 500 });
      }),
    );

    await expect(getHealth()).rejects.toThrow();
    expect(callCount).toBe(1);

    await expect(getHealth()).rejects.toThrow();
    expect(callCount).toBe(2);
  });

  it("concurrent GET calls to different URLs are not deduplicated", async () => {
    let healthCount = 0;
    let settingsCount = 0;
    mswServer.use(
      http.get("/api/health", () => {
        healthCount++;
        return HttpResponse.json({ status: "ok", hostname: "test-host" });
      }),
      http.get("/api/settings", () => {
        settingsCount++;
        return HttpResponse.json({ settings: [] });
      }),
    );

    await Promise.all([getHealth(), getSettingsEntries()]);
    expect(healthCount).toBe(1);
    expect(settingsCount).toBe(1);
  });

  it("concurrent callers both receive the same rejection on failure", async () => {
    mswServer.use(
      http.get("/api/health", () => {
        return HttpResponse.json({ error: "server down" }, { status: 500 });
      }),
    );

    const results = await Promise.allSettled([getHealth(), getHealth()]);
    expect(results[0].status).toBe("rejected");
    expect(results[1].status).toBe("rejected");
  });
});

describe("gig & fab settings endpoints", () => {
  it("getGigPresets GETs /api/gig/presets and returns the installed and not-installed documents as sent", async () => {
    const installed = {
      installed: true,
      presets: [
        {
          name: "claude",
          source: "shipped",
          description: "d",
          default: true,
          session: { cli: "claude", model: "opus", effort: "high" },
        },
      ],
      machine_default: "claude",
      roles: [{ name: "session", source: "shipped", by: [], about: "" }],
      clis: [
        {
          name: "claude",
          source: "shipped",
          can: { run: true, effort: ["low"], resume: true, fork: true, export: true, import: true, native: true },
        },
      ],
    };
    let installedFlag = true;
    mswServer.use(http.get("/api/gig/presets", () => HttpResponse.json(installedFlag ? installed : { installed: false })));
    expect(await getGigPresets()).toEqual(installed);
    installedFlag = false;
    expect(await getGigPresets()).toEqual({ installed: false });
  });

  it("showGigPreset GETs /api/gig/presets/show?name= with the name URL-encoded", async () => {
    let url = "";
    const def = { name: "my preset", source: "user", default: false, editable: true, roles: {}, applies: { review: { cli: "claude", model: "opus", effort: "high" } }, options: { review: { efforts: ["high"] } } };
    mswServer.use(
      http.get("/api/gig/presets/show", ({ request }) => {
        url = request.url;
        return HttpResponse.json(def);
      }),
    );
    expect(await showGigPreset("my preset")).toEqual(def);
    expect(new URL(url).searchParams.get("name")).toBe("my preset");
  });

  it("getGigModels GETs /api/gig/models", async () => {
    const doc = { models: [{ cli: "claude", models: [{ id: "opus", label: "Opus", efforts: ["low"] }] }], warnings: ["w"] };
    mswServer.use(http.get("/api/gig/models", () => HttpResponse.json(doc)));
    expect(await getGigModels()).toEqual(doc);
  });

  it("refreshGigModels POSTs /api/gig/models/refresh and returns gig's warnings", async () => {
    const doc = { models: [], warnings: ["codex: model discovery failed"] };
    mswServer.use(http.post("/api/gig/models/refresh", () => HttpResponse.json(doc)));
    expect(await refreshGigModels()).toEqual(doc);
  });

  it("the gig write functions POST their documented bodies and resolve to the write result", async () => {
    const list: GigPresetWrite = { presets: [], machine_default: "", warnings: ["w"] };
    const preset = { name: "mine", source: "user", default: false, editable: true, roles: {}, applies: {}, options: {} };
    const fresh: GigPresetWrite = { ...list, preset };
    const calls: Array<{ path: string; method: string; body: unknown }> = [];
    mswServer.use(
      http.post("/api/gig/presets/:op", async ({ request, params }) => {
        calls.push({ path: String(params.op), method: request.method, body: await request.json() });
        return HttpResponse.json(params.op === "delete" || params.op === "use" ? list : fresh);
      }),
    );
    expect(await putGigPreset("mine", { description: "d", extends: "claude", roles: { review: { cli: "codex" } } })).toEqual(fresh);
    expect(await duplicateGigPreset("mine", "mine-copy", "Copy")).toEqual(fresh);
    expect(await renameGigPreset("mine", "yours")).toEqual(fresh);
    expect(await deleteGigPreset("mine")).toEqual(list);
    expect(await setGigMachineDefault("mine")).toEqual(list);
    expect(await setGigMachineDefault(null)).toEqual(list);
    expect(calls.map((c) => c.method)).toEqual(Array(6).fill("POST"));
    expect(calls.map((c) => [c.path, c.body])).toEqual([
      ["put", { name: "mine", preset: { description: "d", extends: "claude", roles: { review: { cli: "codex" } } } }],
      ["duplicate", { from: "mine", to: "mine-copy", description: "Copy" }],
      ["rename", { from: "mine", to: "yours" }],
      ["delete", { name: "mine" }],
      ["use", { name: "mine" }],
      ["use", { name: null }],
    ]);
  });

  it("a refused gig write rejects with gig's message and field", async () => {
    const message = 'roles.review.effort: CLI "codex" does not offer effort "bogus" (offers: low, medium, high, xhigh)';
    mswServer.use(http.post("/api/gig/presets/put", () => HttpResponse.json({ error: message, field: "roles.review.effort" }, { status: 400 })));
    const error = await putGigPreset("mine", { roles: { review: { effort: "bogus" } } }).catch((err: unknown) => err);
    expect(error).toBeInstanceOf(ApiError);
    expect(error).toMatchObject({ message, field: "roles.review.effort" });
  });

  it("a partial-write 502 from rename rejects with the daemon's message", async () => {
    mswServer.use(
      http.post("/api/gig/presets/rename", () =>
        HttpResponse.json({ error: "repoint group dev failed. Already done: rename preset p to q", landed: ["rename preset p to q"], failed: "repoint group dev" }, { status: 502 }),
      ),
    );
    await expect(renameGigPreset("p", "q")).rejects.toThrow(/Already done: rename preset p to q/);
  });

  it("getGigClisStatus GETs /api/gig/clis/status for installed and not-installed hosts", async () => {
    const installed = {
      installed: true,
      clis: [
        {
          name: "claude",
          display_name: "Claude Code",
          homepage: "https://docs.anthropic.com/en/docs/claude-code",
          icon: "claude",
          installed: true,
          verified: "2.1.352",
          auth: { status: "ready", method: "file", login: ["claude", "auth", "login"] },
          install: {
            methods: [{ manager: "brew", install: ["brew", "install", "--cask", "claude-code"] }],
            acp_adapter: {
              binary: "claude-agent-acp",
              installed: false,
              methods: [{ manager: "npm", install: ["npm", "install", "-g", "@agentclientprotocol/claude-agent-acp"] }],
            },
          },
          can: { run: true, effort: ["low", "high"], approval: ["bypass", "ask", "plan"], resume: true, fork: true, export: true, import: true, acp: true, native: true },
        },
      ],
      warnings: [],
    };
    let flag = true;
    mswServer.use(http.get("/api/gig/clis/status", () => HttpResponse.json(flag ? installed : { installed: false })));
    expect(await getGigClisStatus()).toEqual(installed);
    flag = false;
    expect(await getGigClisStatus()).toEqual({ installed: false });
  });

  it("getGigQuota GETs /api/gig/quota for installed and not-installed hosts", async () => {
    const installed = {
      installed: true,
      quotas: [
        {
          cli: "codex",
          available: true,
          windows: [
            {
              name: "primary",
              used_percent: 12,
              window_minutes: 10080,
              reset_at: "2026-12-27T03:03:29Z",
            },
          ],
          reset_at: "2026-12-27T03:03:29Z",
          note: "plan: self_serve_business_prolite",
        },
      ],
      warnings: [],
    };
    let flag = true;
    mswServer.use(http.get("/api/gig/quota", () => HttpResponse.json(flag ? installed : { installed: false })));
    expect(await getGigQuota()).toEqual(installed);
    flag = false;
    expect(await getGigQuota()).toEqual({ installed: false });
  });

  it("installGigCli and upgradeGigCli POST to /api/gig/clis/{install,upgrade} and throw on error", async () => {
    const calls: Array<{ op: string; body: unknown }> = [];
    mswServer.use(
      http.post("/api/gig/clis/:op", async ({ request, params }) => {
        const body = await request.json();
        calls.push({ op: String(params.op), body });
        if ((body as { cli?: string }).cli === "bogus") {
          return HttpResponse.json({ error: 'unknown CLI "bogus"' }, { status: 400 });
        }
        return HttpResponse.json({
          cli: (body as { cli: string }).cli,
          target: (body as { acp?: boolean }).acp ? "acp" : "cli",
          binary: "codex",
          action: String(params.op),
          manager: (body as { method?: string }).method ?? "brew",
          argv: ["brew", String(params.op), "codex"],
          dry_run: Boolean((body as { dry_run?: boolean }).dry_run),
        });
      }),
    );

    const installed = await installGigCli({ cli: "codex", method: "brew", dry_run: true });
    expect(installed.action).toBe("install");
    expect(installed.dry_run).toBe(true);

    const upgraded = await upgradeGigCli({ cli: "claude", acp: true });
    expect(upgraded.action).toBe("upgrade");
    expect(upgraded.target).toBe("acp");

    expect(calls).toEqual([
      { op: "install", body: { cli: "codex", method: "brew", dry_run: true } },
      { op: "upgrade", body: { cli: "claude", acp: true } },
    ]);

    await expect(installGigCli({ cli: "bogus" })).rejects.toThrow('unknown CLI "bogus"');
  });

  it("getGigMcp, installGigMcp, and removeGigMcp talk to /api/gig/mcp* and surface 400 errors", async () => {
    const installedDoc = {
      installed: true,
      clis: [
        {
          cli: "claude",
          installed: true,
          installer: "json-map",
          path: "~/.claude.json",
          key: "mcpServers",
          found: true,
          servers: [{ name: "linear", transport: "stdio", owner: "hexokit", command: ["npx", "-y", "linear-mcp"], env_keys: ["LINEAR_API_KEY"] }],
        },
      ],
      status: [
        {
          cli: "claude",
          tool: "hexokit",
          server: "linear",
          present: true,
          current: true,
          runnable: true,
          state: "current",
        },
      ],
      warnings: [],
    };
    const calls: Array<{ op: string; body: unknown }> = [];
    let installed = true;
    mswServer.use(
      http.get("/api/gig/mcp", () => HttpResponse.json(installed ? installedDoc : { installed: false })),
      http.post("/api/gig/mcp/:op", async ({ request, params }) => {
        const body = (await request.json()) as Record<string, unknown>;
        calls.push({ op: String(params.op), body });
        if (params.op === "install" && (body.env as Record<string, string> | undefined)?.API_KEY === "raw-secret") {
          return HttpResponse.json({ error: "literal secrets are not allowed" }, { status: 400 });
        }
        if (params.op === "install") {
          return HttpResponse.json({
            by: "hexokit",
            name: String(body.name),
            spec: { transport: "stdio", argv: body.argv, env: body.env },
            dry_run: Boolean(body.dry_run),
            clis: [{ cli: "claude", action: "written", server: String(body.name) }],
          });
        }
        return HttpResponse.json({
          by: "hexokit",
          name: body.name,
          dry_run: Boolean(body.dry_run),
          record_removed: true,
          clis: [{ cli: "claude", action: "removed", server: String(body.name ?? "") }],
        });
      }),
    );

    expect(await getGigMcp()).toEqual(installedDoc);
    installed = false;
    expect(await getGigMcp()).toEqual({ installed: false });

    const installRes = await installGigMcp({
      name: "linear",
      clis: ["claude"],
      argv: ["npx", "-y", "linear-mcp"],
      env: { LINEAR_API_KEY: "$LINEAR_API_KEY" },
    });
    expect(installRes.name).toBe("linear");
    expect(installRes.clis[0].action).toBe("written");

    const rmRes = await removeGigMcp({ by: "hexokit", name: "linear" });
    expect(rmRes.record_removed).toBe(true);

    expect(calls).toEqual([
      {
        op: "install",
        body: { name: "linear", clis: ["claude"], argv: ["npx", "-y", "linear-mcp"], env: { LINEAR_API_KEY: "$LINEAR_API_KEY" } },
      },
      { op: "remove", body: { by: "hexokit", name: "linear" } },
    ]);

    await expect(
      installGigMcp({ name: "bad", argv: ["npx"], env: { API_KEY: "raw-secret" } }),
    ).rejects.toThrow("literal secrets are not allowed");
  });

  it("getFabConfig / postFabConfig keep serving /api/fab-config for Dispatch only", async () => {
    const bodies: unknown[] = [];
    mswServer.use(
      http.get("/api/fab-config", () => HttpResponse.json({ installed: true, systemPath: "/p", fields: {} })),
      http.post("/api/fab-config", async ({ request }) => {
        bodies.push(await request.json());
        return HttpResponse.json({ installed: true, systemPath: "/p", fields: {} });
      }),
    );
    expect(await getFabConfig()).toEqual({ installed: true, systemPath: "/p", fields: {} });
    await postFabConfig({ "dispatch.mode": "pane", "dispatch.column_width": null });
    expect(bodies).toEqual([{ "dispatch.mode": "pane", "dispatch.column_width": null }]);
  });


  it("getRiffPresets maps roles from gig, [] when absent", async () => {
    mswServer.use(
      http.get("/api/riff/presets", ({ request }) => {
        const session = new URL(request.url).searchParams.get("session");
        if (session === "none") return HttpResponse.json({ riff_presets: [] });
        return HttpResponse.json({ riff_presets: [], roles: ["session", "worker", "review", "fast"] });
      }),
    );
    expect((await getRiffPresets("s", "gig")).roles).toEqual(["session", "worker", "review", "fast"]);
    expect((await getRiffPresets("s", "none")).roles).toEqual([]);
  });

  it("getRiffPresets maps agent_presets and agent_preset_inherited; both stay absent for an older backend", async () => {
    mswServer.use(
      http.get("/api/riff/presets", ({ request }) => {
        const session = new URL(request.url).searchParams.get("session");
        if (session === "old") return HttpResponse.json({ riff_presets: [], roles: [] });
        return HttpResponse.json({
          riff_presets: [],
          roles: [],
          agent_presets: [{ name: "claude", source: "built-in" }],
          agent_preset_inherited: { name: "claude", from: "workspace" },
        });
      }),
    );
    const modern = await getRiffPresets("s", "new");
    expect(modern.agentPresets).toEqual([{ name: "claude", source: "built-in" }]);
    expect(modern.agentPresetInherited).toEqual({ name: "claude", from: "workspace" });
    const old = await getRiffPresets("s", "old");
    expect(old.agentPresets).toBeUndefined();
    expect(old.agentPresetInherited).toBeUndefined();
  });

});

describe("maintenance actions (force update + restart)", () => {
  it("triggerForceUpdate POSTs /api/update with {force:true}", async () => {
    let capturedMethod = "";
    let capturedBody: { force?: boolean; allowMajor?: boolean } = {};
    mswServer.use(
      http.post("/api/update", async ({ request }) => {
        capturedMethod = request.method;
        capturedBody = (await request.json()) as typeof capturedBody;
        return HttpResponse.json({ status: "updating" }, { status: 202 });
      }),
    );
    await triggerForceUpdate();
    expect(capturedMethod).toBe("POST");
    expect(capturedBody).toEqual({ force: true });
  });

  it("triggerUpdate and triggerForceUpdate send allowMajor: true only when requested", async () => {
    const bodies: unknown[] = [];
    mswServer.use(
      http.post("/api/update", async ({ request }) => {
        bodies.push(await request.json());
        return HttpResponse.json({ status: "updating" }, { status: 202 });
      }),
    );
    await triggerUpdate();
    await triggerUpdate({ allowMajor: false });
    await triggerUpdate({ allowMajor: true });
    await triggerForceUpdate({ allowMajor: false });
    await triggerForceUpdate({ allowMajor: true });
    expect(bodies).toEqual([
      {},
      {},
      { allowMajor: true },
      { force: true },
      { force: true, allowMajor: true },
    ]);
  });

  it("triggerForceUpdate rejects on a non-2xx (e.g. 409 not-brew)", async () => {
    mswServer.use(
      http.post("/api/update", () =>
        HttpResponse.json({ error: "not brew" }, { status: 409 }),
      ),
    );
    await expect(triggerForceUpdate()).rejects.toThrow();
  });

  it("triggerRestart POSTs /api/restart with an empty body", async () => {
    let capturedMethod = "";
    let capturedBody: Record<string, unknown> = {};
    mswServer.use(
      http.post("/api/restart", async ({ request }) => {
        capturedMethod = request.method;
        capturedBody = (await request.json()) as typeof capturedBody;
        return HttpResponse.json({ status: "restarting" }, { status: 202 });
      }),
    );
    await triggerRestart();
    expect(capturedMethod).toBe("POST");
    expect(capturedBody).toEqual({});
  });

  it("triggerRestart rejects on a non-2xx (e.g. 409 on a dev build)", async () => {
    mswServer.use(
      http.post("/api/restart", () =>
        HttpResponse.json({ error: "dev" }, { status: 409 }),
      ),
    );
    await expect(triggerRestart()).rejects.toThrow();
  });
});

describe("update trigger watch-target parse", () => {
  const WATCH = { server: "grid-daemon", session: "grid-jobs", window: "update", window_id: "@5" };

  it("triggerUpdate resolves the status + watch target from a 202", async () => {
    mswServer.use(
      http.post("/api/update", () =>
        HttpResponse.json({ status: "updating", watch: WATCH }, { status: 202 }),
      ),
    );
    const result = await triggerUpdate();
    expect(result).toEqual({ status: "updating", watch: WATCH });
  });

  it("a 200 already-running is a RESOLVED result carrying the existing window", async () => {
    mswServer.use(
      http.post("/api/update", () =>
        HttpResponse.json({ status: "already-running", watch: WATCH }, { status: 200 }),
      ),
    );
    const result = await triggerUpdate();
    expect(result.status).toBe("already-running");
    expect(result.watch).toEqual(WATCH);
  });

  it("an old-daemon body ({status} only) resolves with watch undefined", async () => {
    mswServer.use(
      http.post("/api/update", () => HttpResponse.json({ status: "updating" }, { status: 202 })),
    );
    const result = await triggerUpdate();
    expect(result).toEqual({ status: "updating", watch: undefined });
  });

  it("a malformed watch key resolves with watch undefined", async () => {
    mswServer.use(
      http.post("/api/update", () =>
        HttpResponse.json({ status: "updating", watch: { server: "grid-daemon" } }, { status: 202 }),
      ),
    );
    const result = await triggerUpdate();
    expect(result.status).toBe("updating");
    expect(result.watch).toBeUndefined();
  });

  it("triggerRestart parses the same shape", async () => {
    const restartWatch = { ...WATCH, window: "restart", window_id: "@9" };
    mswServer.use(
      http.post("/api/restart", () =>
        HttpResponse.json({ status: "restarting", watch: restartWatch }, { status: 202 }),
      ),
    );
    const result = await triggerRestart();
    expect(result).toEqual({ status: "restarting", watch: restartWatch });
  });

  it("triggerForceUpdate parses the same shape", async () => {
    mswServer.use(
      http.post("/api/update", () =>
        HttpResponse.json({ status: "updating", watch: WATCH }, { status: 202 }),
      ),
    );
    const result = await triggerForceUpdate();
    expect(result).toEqual({ status: "updating", watch: WATCH });
  });
});

describe("checkForUpdates source wiring", () => {
  function withCheckResponse(body: Record<string, unknown>) {
    let capturedBody: Record<string, unknown> = {};
    mswServer.use(
      http.post("/api/updates/check", async ({ request }) => {
        capturedBody = (await request.json()) as typeof capturedBody;
        return HttpResponse.json(body);
      }),
    );
    return () => capturedBody;
  }

  const githubRow = {
    tool: "run-kit",
    current: "3.8.0",
    latest: "3.9.1",
    updateAvailable: true,
    notable: false,
  };

  it("default check POSTs an empty body and parses the echoed source", async () => {
    const body = withCheckResponse({ tools: [], key: "", source: "released" });
    const result = await checkForUpdates();
    expect(body()).toEqual({});
    expect(result).toEqual({ tools: [], key: "", source: "released" });
  });

  it('checkForUpdates("github") POSTs {"source":"github"} and parses the echoed source', async () => {
    const body = withCheckResponse({ tools: [githubRow], key: "", source: "github" });
    const result = await checkForUpdates("github");
    expect(body()).toEqual({ source: "github" });
    expect(result.source).toBe("github");
    expect(result.tools).toEqual([githubRow]);
  });

  it("defaults source to an empty string when an old daemon omits it", async () => {
    withCheckResponse({ tools: [], key: "" });
    const result = await checkForUpdates();
    expect(result.source).toBe("");
  });
});

describe("infra-server identification", () => {
  const si = (name: string): ServerInfo => ({ name, sessionCount: 0 });

  it("DAEMON_SERVER is the daemon socket name", () => {
    expect(DAEMON_SERVER).toBe("grid-daemon");
  });

  it("isInfraServer matches the exact daemon socket", () => {
    expect(isInfraServer("grid-daemon")).toBe(true);
  });

  it("isInfraServer matches any grid-test- prefixed name", () => {
    expect(isInfraServer("grid-test-e2e")).toBe(true);
    expect(isInfraServer("grid-test-e2e-web-123-456")).toBe(true);
    expect(isInfraServer("grid-test-")).toBe(true);
  });

  it("isInfraServer rejects near-misses", () => {
    expect(isInfraServer("rk-daemon2")).toBe(false);
    expect(isInfraServer("my-rk-daemon")).toBe(false);
    expect(isInfraServer("rktest")).toBe(false);
    expect(isInfraServer("rk-tes")).toBe(false);
    expect(isInfraServer("default")).toBe(false);
    expect(isInfraServer("work")).toBe(false);
  });

  it("compareServers sorts regular servers before infra servers", () => {
    const sorted = [si("grid-daemon"), si("work"), si("default")]
      .sort(compareServers)
      .map((s) => s.name);
    expect(sorted).toEqual(["default", "work", "grid-daemon"]);
  });

  it("compareServers sorts alphabetically within the infra class (byte order)", () => {
    const sorted = [si("grid-test-b"), si("grid-daemon"), si("grid-test-a")]
      .sort(compareServers)
      .map((s) => s.name);
    // "grid-daemon" < "grid-test-a" < "grid-test-b" in byte order.
    expect(sorted).toEqual(["grid-daemon", "grid-test-a", "grid-test-b"]);
  });

  it("compareServers keeps an all-regular list byte-alphabetical (unchanged from backend order)", () => {
    const sorted = [si("charlie"), si("alpha"), si("bravo")]
      .sort(compareServers)
      .map((s) => s.name);
    expect(sorted).toEqual(["alpha", "bravo", "charlie"]);
  });

  it("compareServers interleaves regular and infra correctly from an already-alphabetical input", () => {
    // Mirrors the backend's alphabetical /api/servers response.
    const sorted = [
      si("alpha"),
      si("grid-daemon"),
      si("grid-test-e2e"),
      si("zeta"),
    ]
      .sort(compareServers)
      .map((s) => s.name);
    expect(sorted).toEqual(["alpha", "zeta", "grid-daemon", "grid-test-e2e"]);
  });
});

describe("rank-aware server ordering (compareServersRanked)", () => {
  const sr = (name: string, rank?: number | null): ServerInfo => ({
    name,
    sessionCount: 0,
    rank: rank ?? null,
  });

  it("sorts regular servers by rank ascending", () => {
    const sorted = [sr("b", 1), sr("a", 0), sr("c", 2)]
      .sort(compareServersRanked)
      .map((s) => s.name);
    expect(sorted).toEqual(["a", "b", "c"]);
  });

  it("sorts unranked regular servers after ranked ones (byte-alphabetical among themselves)", () => {
    const sorted = [sr("zebra"), sr("alpha"), sr("mid", 0)]
      .sort(compareServersRanked)
      .map((s) => s.name);
    // "mid" (rank 0) leads; the two unranked follow in byte order.
    expect(sorted).toEqual(["mid", "alpha", "zebra"]);
  });

  it("mixes ranked and unranked correctly", () => {
    // b:1, a:null, a2:0, rk-daemon:null(infra) → a2, b, a, rk-daemon
    const sorted = [sr("b", 1), sr("a"), sr("a2", 0), sr("grid-daemon")]
      .sort(compareServersRanked)
      .map((s) => s.name);
    expect(sorted).toEqual(["a2", "b", "a", "grid-daemon"]);
  });

  it("keeps infra servers pinned last and ignores their rank", () => {
    // Even if an infra server somehow carries a low rank, it stays in the
    // infra class (last), and intra-infra order is byte-alphabetical.
    const sorted = [sr("grid-test-b", 0), sr("work", 5), sr("grid-daemon", 1)]
      .sort(compareServersRanked)
      .map((s) => s.name);
    expect(sorted).toEqual(["work", "grid-daemon", "grid-test-b"]);
  });

  it("keeps an all-regular-unranked list byte-alphabetical (unchanged from compareServers)", () => {
    const input = [sr("charlie"), sr("alpha"), sr("bravo")];
    const ranked = [...input].sort(compareServersRanked).map((s) => s.name);
    const plain = [...input].sort(compareServers).map((s) => s.name);
    expect(ranked).toEqual(["alpha", "bravo", "charlie"]);
    expect(ranked).toEqual(plain);
  });

  it("sinks ephemeral servers among unranked regulars (byte order within each group)", () => {
    const input = [
      { name: "alpha", sessionCount: 0, rank: null, ephemeral: true },
      sr("beta"),
      { name: "zeta", sessionCount: 0, rank: null, ephemeral: true },
      sr("grid-daemon"),
    ];
    const sorted = input.sort(compareServersRanked).map((s) => s.name);
    expect(sorted).toEqual(["beta", "alpha", "zeta", "grid-daemon"]);
  });

  it("rank wins over the ephemeral key", () => {
    const input = [
      sr("plain", 1),
      { name: "scratch", sessionCount: 0, rank: 0, ephemeral: true },
    ];
    const sorted = input.sort(compareServersRanked).map((s) => s.name);
    expect(sorted).toEqual(["scratch", "plain"]);
  });

  it("ignores ephemeral on infra servers (intra-infra order stays byte-alphabetical)", () => {
    const input = [
      { name: "grid-test-b", sessionCount: 0, rank: null, ephemeral: true },
      sr("work"),
      sr("grid-daemon"),
    ];
    const sorted = input.sort(compareServersRanked).map((s) => s.name);
    expect(sorted).toEqual(["work", "grid-daemon", "grid-test-b"]);
  });
});

// settingsEntry builds one GET /api/settings payload row for the msw stubs —
// only the fields the client reads (key, value) need to be meaningful.
function settingsEntry(key: string, kind: string, value: unknown) {
  return { key, kind, default: "", description: "", category: "", ui: true, live: true, value };
}

describe("settings client (registry-driven GET/POST /api/settings)", () => {
  it("getHealth surfaces the optional instanceName field when present", async () => {
    mswServer.use(
      http.get("/api/health", () =>
        HttpResponse.json({ status: "ok", hostname: "test-host", instanceName: "my-box" }),
      ),
    );
    const health = await getHealth();
    expect(health.instanceName).toBe("my-box");
    expect(health.hostname).toBe("test-host");
  });

  it("setInstanceName patches, clears, and surfaces validation errors", async () => {
    const bodies: unknown[] = [];
    mswServer.use(
      http.post("/api/settings", async ({ request }) => {
        bodies.push(await request.json());
        return HttpResponse.json({ status: "ok" });
      }),
    );
    await setInstanceName("my-box");
    await setInstanceName(null);
    expect(bodies).toEqual([{ instance_name: "my-box" }, { instance_name: null }]);

    const error = "Instance name cannot contain control characters";
    mswServer.use(
      http.post("/api/settings", () => HttpResponse.json({ error }, { status: 400 })),
    );
    await expect(setInstanceName("bad")).rejects.toThrow(error);
  });

  it("concurrent getters collapse into one deduplicated GET /api/settings", async () => {
    let getCount = 0;
    mswServer.use(
      http.get("/api/settings", () => {
        getCount++;
        return HttpResponse.json({
          settings: [
            settingsEntry("instance_color", "color", "4"),
          ],
        });
      }),
    );
    const [color, entries] = await Promise.all([
      getInstanceColor(),
      getSettingsEntries(),
    ]);
    expect(getCount).toBe(1);
    expect(color).toBe("4");
    expect(entries).toHaveLength(1);
  });

  it("getSettingsEntries returns the raw registry rows, enum options included", async () => {
    mswServer.use(
      http.get("/api/settings", () =>
        HttpResponse.json({
          settings: [
            {
              key: "log_level",
              kind: "enum",
              default: "info",
              description: "Daemon log verbosity",
              category: "advanced",
              ui: true,
              live: false,
              options: ["info", "debug"],
              value: "debug",
            },
            settingsEntry("ssh_host", "string", null),
          ],
        }),
      ),
    );
    const entries = await getSettingsEntries();
    expect(entries).toHaveLength(2);
    expect(entries[0]).toMatchObject({
      key: "log_level",
      kind: "enum",
      live: false,
      options: ["info", "debug"],
      value: "debug",
    });
    // Non-enum rows carry no options key at all (omitempty on the wire).
    expect(entries[1]).not.toHaveProperty("options");
  });

  it("postSettings POSTs a partial-merge patch; a 400 rejects with the server message", async () => {
    const bodies: unknown[] = [];
    mswServer.use(
      http.post("/api/settings", async ({ request }) => {
        bodies.push(await request.json());
        return HttpResponse.json({ status: "ok" });
      }),
    );
    await postSettings({ auto_name: true, ssh_host: null });
    expect(bodies).toEqual([{ auto_name: true, ssh_host: null }]);

    mswServer.use(
      http.post("/api/settings", () =>
        HttpResponse.json({ error: "unknown settings key: nope" }, { status: 400 }),
      ),
    );
    await expect(postSettings({ nope: 1 })).rejects.toThrow("unknown settings key: nope");
  });
});

describe("getOperatorNotes", () => {
  it("GETs /api/operator/notes with the server then the url-encoded id and returns the notes", async () => {
    let capturedUrl = "";
    mswServer.use(
      http.get("/api/operator/notes", ({ request }) => {
        capturedUrl = request.url;
        return HttpResponse.json({
          id: "a b",
          notes: [
            { at: 1700000100, by: "user", text: "first" },
            { at: "bad", by: "run", text: "dropped" },
            { at: 1700000200, by: "run", text: "second" },
          ],
        });
      }),
    );
    const notes = await getOperatorNotes("s", "a b");
    expect(new URL(capturedUrl).search).toBe("?server=s&id=a%20b");
    expect(notes).toEqual([
      { at: 1700000100, by: "user", text: "first" },
      { at: 1700000200, by: "run", text: "second" },
    ]);
  });

  it("rejects with an ApiError on 404", async () => {
    mswServer.use(
      http.get("/api/operator/notes", () => HttpResponse.json({ error: "no tracked item with that id" }, { status: 404 })),
    );
    await expect(getOperatorNotes("s", "nope")).rejects.toBeInstanceOf(ApiError);
  });
});

describe("gui client (host-global /api/gui/*)", () => {
  const STATUS = {
    id: "host",
    enabled: true,
    backend: "Xtigervnc",
    reachable: false,
    display: ":10",
    width: 1920,
    height: 1080,
    viewers: 0,
    wm: "",
    geometry: "1920x1080",
    socket: "/run/host.sock",
    session: "rk-gui",
    reason: "no VNC backend: sudo apt install tigervnc-standalone-server openbox",
    apps: [{ name: "chromium", count: 3 }],
    uptime_seconds: 15120,
  };

  it("fetchGuiStatus GETs /api/gui/host and resolves the status document", async () => {
    let capturedUrl = "";
    mswServer.use(
      http.get("/api/gui/:id", ({ request }) => {
        capturedUrl = request.url;
        return HttpResponse.json(STATUS);
      }),
    );
    const result = await fetchGuiStatus();
    expect(capturedUrl).toContain("/api/gui/host");
    expect(result).toEqual(STATUS);
  });

  it("fetchGuiStatus throws on a non-ok response", async () => {
    mswServer.use(
      http.get("/api/gui/:id", () =>
        HttpResponse.json({ error: "invalid gui id" }, { status: 400 }),
      ),
    );
    await expect(fetchGuiStatus("nope")).rejects.toBeInstanceOf(ApiError);
  });

  it("restartGui POSTs and resolves { ok: true } on 200", async () => {
    let method = "";
    mswServer.use(
      http.post("/api/gui/:id/restart", ({ request }) => {
        method = request.method;
        return HttpResponse.json({ status: "ok" });
      }),
    );
    await expect(restartGui()).resolves.toEqual({ ok: true });
    expect(method).toBe("POST");
  });

  it("restartGui maps a 409 (gui disabled) to { ok: false, disabled: true }, never a throw", async () => {
    mswServer.use(
      http.post("/api/gui/:id/restart", () =>
        HttpResponse.json({ error: "gui disabled" }, { status: 409 }),
      ),
    );
    await expect(restartGui()).resolves.toEqual({ ok: false, disabled: true });
  });

  it("restartGui throws on other non-ok responses", async () => {
    mswServer.use(
      http.post("/api/gui/:id/restart", () =>
        HttpResponse.json({ error: "kill failed" }, { status: 500 }),
      ),
    );
    try {
      await restartGui();
      expect.fail("restartGui should reject");
    } catch (err) {
      expect(err).toBeInstanceOf(ApiError);
      if (!(err instanceof ApiError)) return;
      expect(err.status).toBe(500);
      expect(err.message).toBe("kill failed");
    }
  });

  it("muteCron POSTs {id, muted} to /api/cron/mute with the server query", async () => {
    let capturedUrl = "";
    let capturedBody: unknown = null;
    mswServer.use(
      http.post("/api/cron/mute", async ({ request }) => {
        capturedUrl = request.url;
        capturedBody = await request.json();
        return HttpResponse.json({ ok: true });
      }),
    );
    await expect(muteCron("runkit", "c_1", true)).resolves.toEqual({ ok: true });
    expect(capturedUrl).toContain("/api/cron/mute?server=runkit");
    expect(capturedBody).toEqual({ id: "c_1", muted: true });
  });

  it("muteCron omits `for` unless a duration is given", async () => {
    const bodies: unknown[] = [];
    mswServer.use(
      http.post("/api/cron/mute", async ({ request }) => {
        bodies.push(await request.json());
        return HttpResponse.json({ ok: true });
      }),
    );
    await muteCron("runkit", "c_1", true);
    await muteCron("runkit", "c_1", false);
    expect(bodies).toEqual([
      { id: "c_1", muted: true },
      { id: "c_1", muted: false },
    ]);
  });

  it("muteCron includes `for` when a duration is given", async () => {
    let capturedBody: unknown = null;
    mswServer.use(
      http.post("/api/cron/mute", async ({ request }) => {
        capturedBody = await request.json();
        return HttpResponse.json({ ok: true });
      }),
    );
    await muteCron("runkit", "c_1", true, "2h");
    expect(capturedBody).toEqual({ id: "c_1", muted: true, for: "2h" });
  });

  it("editCron POSTs the body to /api/cron/edit with the server query and resolves the entry", async () => {
    let capturedUrl = "";
    let capturedBody: unknown = null;
    const entry = {
      id: "c_1",
      name: "renamed",
      schedule: { kind: "every", interval: "30m" },
      target: { kind: "role", role: "operator" },
      payload: "ping",
      lastFired: 0,
    };
    mswServer.use(
      http.post("/api/cron/edit", async ({ request }) => {
        capturedUrl = request.url;
        capturedBody = await request.json();
        return HttpResponse.json(entry);
      }),
    );
    await expect(
      editCron("runkit", { id: "c_1", name: "renamed" }),
    ).resolves.toEqual(entry);
    expect(capturedUrl).toContain("/api/cron/edit?server=runkit");
    expect(capturedBody).toEqual({ id: "c_1", name: "renamed" });
  });

  it("editCron surfaces the server's 400 error text", async () => {
    mswServer.use(
      http.post("/api/cron/edit", () =>
        HttpResponse.json({ error: "unknown schedule kind" }, { status: 400 }),
      ),
    );
    await expect(
      editCron("runkit", { id: "c_1", schedule: { kind: "nope" } }),
    ).rejects.toThrow("unknown schedule kind");
  });
});

describe("ChatGPT connector client", () => {
  it("saveOpenAIMCPKey POSTs the key and resolves keySet, never the key", async () => {
    let body: unknown = null;
    mswServer.use(
      http.post("/api/openai-mcp/key", async ({ request }) => {
        body = await request.json();
        return HttpResponse.json({ ok: true, keySet: true });
      }),
    );
    await expect(saveOpenAIMCPKey("sk-proj-abcdefghijklmnopqrstuvwxyz")).resolves.toEqual({ keySet: true });
    expect(body).toEqual({ key: "sk-proj-abcdefghijklmnopqrstuvwxyz" });
  });

  it("saveOpenAIMCPKey with an empty key clears it", async () => {
    let body: unknown = null;
    mswServer.use(
      http.post("/api/openai-mcp/key", async ({ request }) => {
        body = await request.json();
        return HttpResponse.json({ ok: true, keySet: false });
      }),
    );
    await expect(saveOpenAIMCPKey("")).resolves.toEqual({ keySet: false });
    expect(body).toEqual({ key: "" });
  });

  it("saveOpenAIMCPKey throws the server's validation message", async () => {
    mswServer.use(
      http.post("/api/openai-mcp/key", () =>
        HttpResponse.json({ error: "API key must look like sk-…" }, { status: 400 }),
      ),
    );
    await expect(saveOpenAIMCPKey("nope")).rejects.toThrow("API key must look like sk-…");
  });

  it("restartOpenAIMCP resolves ok on 200, maps 409 to off, throws otherwise", async () => {
    mswServer.use(http.post("/api/openai-mcp/restart", () => HttpResponse.json({ status: "ok" })));
    await expect(restartOpenAIMCP()).resolves.toEqual({ ok: true });

    mswServer.use(
      http.post("/api/openai-mcp/restart", () =>
        HttpResponse.json({ error: "chatgpt connector is off" }, { status: 409 }),
      ),
    );
    await expect(restartOpenAIMCP()).resolves.toEqual({ ok: false, off: true });

    mswServer.use(
      http.post("/api/openai-mcp/restart", () =>
        HttpResponse.json({ error: "no API key saved" }, { status: 500 }),
      ),
    );
    await expect(restartOpenAIMCP()).rejects.toThrow("no API key saved");
  });
});

describe("Tailscale & Hosts client helpers", () => {
  it("getTailscaleStatus and POST control routes narrow TailscaleSignal and surface errors", async () => {
    mswServer.use(
      http.get("/api/tailscale/status", () =>
        HttpResponse.json({
          state: "waiting_cert",
          enabled: true,
          desiredHostname: "hk-loom2",
          fqdn: "hk-loom2.tail1234.ts.net",
        }),
      ),
      http.post("/api/tailscale/rename", async ({ request }) => {
        const body = (await request.json()) as { hostname: string | null };
        if (body.hostname === "Bad.Host") {
          return HttpResponse.json({ error: "hostname must be lowercase" }, { status: 400 });
        }
        return HttpResponse.json({ state: "ready", enabled: true, desiredHostname: body.hostname ?? "hk-host", canonicalUrl: "https://hk-custom.tail1234.ts.net" });
      }),
      http.post("/api/tailscale/retry", () =>
        HttpResponse.json({ state: "starting", enabled: true }),
      ),
      http.post("/api/tailscale/logout", () =>
        HttpResponse.json({ state: "off", enabled: false }),
      ),
    );

    const status = await getTailscaleStatus();
    expect(status.state).toBe("waiting_cert");
    expect(status.fqdn).toBe("hk-loom2.tail1234.ts.net");

    await expect(postTailscaleRename("Bad.Host")).rejects.toThrow("hostname must be lowercase");
    const renamed = await postTailscaleRename("hk-custom");
    expect(renamed.canonicalUrl).toBe("https://hk-custom.tail1234.ts.net");

    expect((await postTailscaleRetry()).state).toBe("starting");
    expect((await postTailscaleLogout()).state).toBe("off");
  });

  it("getHosts, addHost, removeHost, and checkHosts round-trip structured responses and errors", async () => {
    mswServer.use(
      http.get("/api/hosts", () =>
        HttpResponse.json({
          self: { hostname: "local-box", os: "linux" },
          hosts: [
            { name: "loom2", url: "https://hk-loom2.tail1234.ts.net", transport: "tailnet" },
          ],
        }),
      ),
      http.post("/api/hosts/add", async ({ request }) => {
        const body = (await request.json()) as { url: string; name?: string };
        return HttpResponse.json({
          host: { name: body.name ?? "loom2", url: body.url, transport: "tailnet" },
          probed: true,
          existing: false,
        });
      }),
      http.post("/api/hosts/remove", async ({ request }) => {
        const body = (await request.json()) as { name: string };
        if (body.name === "ghost") {
          return HttpResponse.json({ error: 'unknown host "ghost"' }, { status: 404 });
        }
        return HttpResponse.json({ removed: true, name: body.name });
      }),
      http.post("/api/hosts/check", () =>
        HttpResponse.json({
          results: [{ name: "loom2", url: "https://hk-loom2.tail1234.ts.net", transport: "tailnet", reachable: true, drift: false, latencyMs: 14 }],
        }),
      ),
    );

    const list = await getHosts();
    expect(list.self.hostname).toBe("local-box");
    expect(list.hosts).toHaveLength(1);

    const added = await addHost({ url: "https://hk-loom2.tail1234.ts.net" });
    expect(added.probed).toBe(true);
    expect(added.host.name).toBe("loom2");

    await expect(removeHost("ghost")).rejects.toThrow('unknown host "ghost"');
    await expect(removeHost("loom2")).resolves.toEqual({ removed: true, name: "loom2" });

    const checked = await checkHosts();
    expect(checked.results[0].reachable).toBe(true);
  });

  it("probeRemoteHealth rejects invalid origins before fetching and resolves valid /api/health", async () => {
    await expect(probeRemoteHealth("javascript:alert(1)")).rejects.toThrow("http:// or https://");
    await expect(probeRemoteHealth("https://user:pass@hk-loom2.tail1234.ts.net")).rejects.toThrow("credentials");
    await expect(probeRemoteHealth("not a url")).rejects.toThrow("valid http:// or https://");
    expect(normalizeRemoteOrigin("https://hk-loom2.tail1234.ts.net/foo?bar=1")).toBe("https://hk-loom2.tail1234.ts.net");

    mswServer.use(
      http.get("https://hk-loom2.tail1234.ts.net/api/health", () =>
        HttpResponse.json({
          status: "ok",
          hostname: "loom2",
          instanceName: "Loom 2",
          instanceColor: "teal-2",
          version: "3.26.0",
          os: "linux",
        }),
      ),
    );
    const health = await probeRemoteHealth("https://hk-loom2.tail1234.ts.net/some/path");
    expect(health).toMatchObject({
      status: "ok",
      hostname: "loom2",
      instanceName: "Loom 2",
      instanceColor: "teal-2",
    });

    mswServer.use(
      http.get("https://hk-bad.tail1234.ts.net/api/health", () =>
        HttpResponse.json({ status: "degraded", hostname: "bad" }),
      ),
    );
    await expect(probeRemoteHealth("https://hk-bad.tail1234.ts.net")).rejects.toThrow("Unexpected /api/health");
  });

});

describe("startOperator with dir option", () => {
  it("posts { dir } when given an options object with dir", async () => {
    const bodies: unknown[] = [];
    mswServer.use(
      http.post("/api/operator/start", async ({ request }) => {
        bodies.push(await request.json());
        return HttpResponse.json({ windowId: "@7", server: "fab-kit" }, { status: 202 });
      }),
    );
    await expect(startOperator("fab-kit", { dir: "/home/u/code/fab-kit" })).resolves.toEqual({
      windowId: "@7",
      server: "fab-kit",
    });
    expect(bodies).toEqual([{ dir: "/home/u/code/fab-kit" }]);
  });
});

describe("hop API client", () => {
  it("getHopRepos returns parsed repos and degrades to missing on 404/network error", async () => {
    mswServer.use(
      http.get("/api/hop/repos", () =>
        HttpResponse.json({
          status: "ready",
          configPath: "/home/u/.config/hop/hop.yaml",
          repos: [
            { name: "hexokit", path: "/home/u/code/sahil87/hexokit", url: "git@gh:u/h.git", group: "sahil87", cloned: true },
          ],
        }),
      ),
    );
    await expect(getHopRepos()).resolves.toEqual({
      status: "ready",
      configPath: "/home/u/.config/hop/hop.yaml",
      repos: [
        { name: "hexokit", path: "/home/u/code/sahil87/hexokit", url: "git@gh:u/h.git", group: "sahil87", cloned: true },
      ],
    });

    mswServer.use(http.get("/api/hop/repos", () => new HttpResponse(null, { status: 404 })));
    await expect(getHopRepos()).resolves.toEqual({ status: "missing", repos: [] });

    mswServer.use(http.get("/api/hop/repos", () => HttpResponse.error()));
    await expect(getHopRepos()).resolves.toEqual({ status: "missing", repos: [] });
  });

  it("scanHopRepos, addHopRepo, and cloneHopRepo POST expected payloads and throw on error", async () => {
    const calls: Array<{ url: string; body: unknown }> = [];
    mswServer.use(
      http.post("/api/hop/scan", async ({ request }) => {
        calls.push({ url: "/api/hop/scan", body: await request.json() });
        return HttpResponse.json({
          status: "ready",
          repos: [{ name: "hexokit", path: "/u/code/hexokit", url: "", group: "default", cloned: true }],
          output: "registered 1",
        });
      }),
      http.post("/api/hop/add", async ({ request }) => {
        calls.push({ url: "/api/hop/add", body: await request.json() });
        return HttpResponse.json({
          status: "ready",
          repos: [{ name: "proj", path: "/u/code/proj", url: "", group: "tools", cloned: true }],
          output: "added proj",
        });
      }),
      http.post("/api/hop/clone", async ({ request }) => {
        const body = (await request.json()) as { name?: string };
        calls.push({ url: "/api/hop/clone", body });
        if (body.name === "unknown") {
          return HttpResponse.json({ error: "repo not found" }, { status: 400 });
        }
        return HttpResponse.json({
          ok: true,
          repo: { name: "planner", path: "/u/code/planner", url: "git@gh:u/p.git", group: "sahil87", cloned: true },
        });
      }),
    );

    const scanRes = await scanHopRepos("~/code", 3);
    expect(scanRes.status).toBe("ready");
    expect(scanRes.output).toBe("registered 1");

    const addRes = await addHopRepo("/u/code/proj", "tools");
    expect(addRes.repos[0]?.group).toBe("tools");

    const cloneRes = await cloneHopRepo("planner");
    expect(cloneRes.ok).toBe(true);
    expect(cloneRes.repo.cloned).toBe(true);

    await expect(cloneHopRepo("unknown")).rejects.toThrow("repo not found");
    expect(calls).toEqual([
      { url: "/api/hop/scan", body: { dir: "~/code", depth: 3 } },
      { url: "/api/hop/add", body: { dir: "/u/code/proj", group: "tools" } },
      { url: "/api/hop/clone", body: { name: "planner" } },
      { url: "/api/hop/clone", body: { name: "unknown" } },
    ]);
  });

  it("supports ?trees=1, scan group/dryRun, ad-hoc clone url, and removeHopRepo", async () => {
    const calls: Array<{ url: string; body?: unknown }> = [];
    mswServer.use(
      http.get("/api/hop/repos", ({ request }) => {
        const url = new URL(request.url);
        if (url.searchParams.get("trees") === "1") {
          return HttpResponse.json({
            status: "ready",
            repos: [
              {
                name: "hexokit",
                path: "/u/code/hexokit",
                url: "git@gh:u/h.git",
                group: "sahil87",
                cloned: true,
                worktrees: [
                  { name: "main", path: "/u/code/hexokit", dirty: false, unpushed: 0 },
                  { name: "feat", path: "/u/code/hexokit.worktrees/feat", dirty: true, unpushed: 1 },
                ],
              },
            ],
          });
        }
        return HttpResponse.json({ status: "ready", repos: [] });
      }),
      http.post("/api/hop/scan", async ({ request }) => {
        calls.push({ url: "/api/hop/scan", body: await request.json() });
        return HttpResponse.json({ status: "unconfigured", repos: [], output: "+ would add rocket", dryRun: true });
      }),
      http.post("/api/hop/clone", async ({ request }) => {
        calls.push({ url: "/api/hop/clone", body: await request.json() });
        return HttpResponse.json({
          ok: true,
          repo: { name: "rocket", path: "/u/code/rocket", url: "git@github.com:acme/rocket.git", group: "work", cloned: true },
        });
      }),
      http.post("/api/hop/rm", async ({ request }) => {
        calls.push({ url: "/api/hop/rm", body: await request.json() });
        return HttpResponse.json({ status: "ready", repos: [] });
      }),
    );

    const treesRes = await getHopRepos({ trees: true });
    expect(treesRes.repos[0]?.worktrees).toHaveLength(2);
    expect(treesRes.repos[0]?.worktrees?.[1]?.dirty).toBe(true);

    const dryScan = await scanHopRepos("~/work", { depth: 2, group: "work", dryRun: true });
    expect(dryScan.dryRun).toBe(true);
    expect(dryScan.output).toBe("+ would add rocket");

    const urlClone = await cloneHopRepo({ url: "git@github.com:acme/rocket.git", group: "work" });
    expect(urlClone.repo.name).toBe("rocket");

    const rmRes = await removeHopRepo("outbox");
    expect(rmRes.repos).toEqual([]);

    expect(calls).toEqual([
      { url: "/api/hop/scan", body: { dir: "~/work", depth: 2, group: "work", dryRun: true } },
      { url: "/api/hop/clone", body: { url: "git@github.com:acme/rocket.git", group: "work" } },
      { url: "/api/hop/rm", body: { name: "outbox" } },
    ]);
  });

  it("routes bundled-mode GET/POST requests to host origin with X-Grid-Api-Version and isolates deduplicatedFetch across hosts", async () => {
    mswServer.use(
      http.get("http://host-a.test:6133/api/health", () =>
        HttpResponse.json({ status: "ok", hostname: "host-a" }),
      ),
      http.get("http://host-b.test:6133/api/health", () =>
        HttpResponse.json({ status: "ok", hostname: "host-b" }),
      ),
      http.post("http://host-a.test:6133/api/windows/%400/send", async ({ request }) => {
        expect(request.headers.get(GRID_API_VERSION_HEADER)).toBe("1");
        return HttpResponse.json(
          { error: "upgrade required", code: "incompatible_api_version" },
          { status: 426 },
        );
      }),
    );

    setActiveHostConnection({
      hostId: "hA",
      name: "host-a",
      origin: "http://host-a.test:6133",
      wsOrigin: "ws://host-a.test:6133",
      mode: "bundled",
      negotiatedApiVersion: 1,
      health: { status: "ok" },
      status: "connected",
      error: null,
      errorCode: null,
    });
    const pA = getHealth();

    setActiveHostConnection({
      hostId: "hB",
      name: "host-b",
      origin: "http://host-b.test:6133",
      wsOrigin: "ws://host-b.test:6133",
      mode: "bundled",
      negotiatedApiVersion: 1,
      health: { status: "ok" },
      status: "connected",
      error: null,
      errorCode: null,
    });
    const pB = getHealth();

    const [hA, hB] = await Promise.all([pA, pB]);
    expect(hA.hostname).toBe("host-a");
    expect(hB.hostname).toBe("host-b");

    setActiveHostConnection({
      hostId: "hA",
      name: "host-a",
      origin: "http://host-a.test:6133",
      wsOrigin: "ws://host-a.test:6133",
      mode: "bundled",
      negotiatedApiVersion: 1,
      health: { status: "ok" },
      status: "connected",
      error: null,
      errorCode: null,
    });
    await expect(sendToWindow("ws", "@0", "hi", "submit")).rejects.toMatchObject({
      status: 426,
      code: "incompatible_api_version",
    });
    expect(getActiveHostConnection().status).toBe("version_incompatible");
  });
});
