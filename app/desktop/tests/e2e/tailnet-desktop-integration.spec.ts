/**
 * SHL-230 End-to-End Isolated-Rig Electron Verification:
 *
 * Launches the REAL packaged Grid Desktop shell (`dist/main.js` + staged React
 * bundle `dist/ui/` under `grid-app://ui/`) against a REAL Go `tailnet.Manager`
 * + `TransportServer` + local loopback control API (`TestTailnetDesktopIntegrationRig`):
 *   - Two remote tailnet HTTPS Grid v2 hosts (`vm-a.tail1234.ts.net`,
 *     `vm-b.tail1234.ts.net` with host-scoped Bearer token auth)
 *   - One direct independent HTTPS host (`127.0.0.1:<port>`, reachable with zero local gridd)
 *   - One bad-cert tailnet host (`badcert.tail1234.ts.net`, fail-closed TLS)
 *
 * Exercises and measures:
 *   1. Two tailnet hosts + background prefetch over isolated per-host sessions
 *   2. Per-host TLS SNI, cookie isolation, host-scoped Bearer auth, bad-cert fail-closed,
 *      and bounded temporary approval (`POST /api/tailscale/transport/approve`)
 *   3. Concurrent terminal streams on Host A and Host B + terminal RTT measurements
 *   4. Bound guest resource view (`/present/doc.html`) inside Host A's isolated session
 *   5. Canonical Tab URLs kept intact + paste-to-open (`Open link in Grid`) for
 *      registered links and fail-closed rejection for unregistered links
 *   6. Isolated single-host outage on Host B (no local transport failure banner;
 *      Host A terminals & bound resource stay live) + recovery
 *   7. Local gridd service restart (port + token rotation): ONE single local failure
 *      banner, direct independent HTTPS retained while local gridd is down, zero
 *      system Tailscale fallback, automatic reconnect of BOTH hosts without replaying
 *      disconnected input or duplicating remote workers, preserved focus / active Tab /
 *      unread state, and ZERO local terminal engines started.
 */
import { expect, test, type ElectronApplication, type Page } from "@playwright/test";
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { createInterface } from "node:readline";
import { join, resolve } from "node:path";
import { closeElectronApp } from "./_bundled-two-hosts";
import { launchShell } from "./_shell";

const READY_TIMEOUT = process.env.CI ? 25_000 : 15_000;
const BUNDLED_ORIGIN = "grid-app://ui";
const BACKEND_DIR = resolve(__dirname, "../../../backend");

interface RigReady {
  event: string;
  configDir: string;
  stateDir: string;
  descriptorPath: string;
  descriptor: { address: string; token: string };
  caPath: string;
  hostA: string;
  hostB: string;
  directHttpsUrl: string;
  badCertHost: string;
}

interface RigHandle {
  ready: RigReady;
  send: (cmd: string) => Promise<Record<string, unknown>>;
  close: () => void;
}

async function startDesktopTailnetRig(): Promise<RigHandle> {
  const binDir = mkdtempSync(join(tmpdir(), "grid-shl230-rig-"));
  const binPath = join(binDir, "tailnet.test");
  execFileSync("go", ["test", "-c", "-o", binPath, "./internal/tailnet"], {
    cwd: BACKEND_DIR,
    stdio: "inherit",
  });

  const proc: ChildProcess = spawn(
    binPath,
    ["-test.v", "-test.run", "^TestTailnetDesktopIntegrationRig$"],
    {
      cwd: BACKEND_DIR,
      env: { ...process.env, GRID_RUN_DESKTOP_RIG: "1" },
      stdio: ["pipe", "pipe", "pipe"],
    },
  );

  const events: Record<string, unknown>[] = [];
  let waiter: ((ev: Record<string, unknown>) => void) | null = null;
  const stderrChunks: string[] = [];
  proc.stderr?.on("data", (d: Buffer) => stderrChunks.push(d.toString("utf8")));

  const rl = createInterface({ input: proc.stdout! });
  rl.on("line", (line) => {
    if (!line.startsWith("RIG_EVENT ")) return;
    const ev = JSON.parse(line.slice("RIG_EVENT ".length)) as Record<string, unknown>;
    if (waiter) {
      const fn = waiter;
      waiter = null;
      fn(ev);
    } else {
      events.push(ev);
    }
  });

  const nextEvent = (timeoutMs = 20_000): Promise<Record<string, unknown>> =>
    new Promise((resolvePromise, rejectPromise) => {
      if (events.length > 0) {
        resolvePromise(events.shift()!);
        return;
      }
      const timer = setTimeout(() => {
        waiter = null;
        rejectPromise(new Error(`Timed out waiting for Go rig event. stderr:\n${stderrChunks.join("")}`));
      }, timeoutMs);
      waiter = (ev) => {
        clearTimeout(timer);
        resolvePromise(ev);
      };
    });

  const ready = (await nextEvent(30_000)) as unknown as RigReady;
  if (ready.event !== "ready") {
    throw new Error(`Unexpected initial rig event: ${JSON.stringify(ready)}`);
  }

  return {
    ready,
    async send(cmd: string) {
      proc.stdin!.write(`${cmd}\n`);
      return nextEvent(15_000);
    },
    close() {
      try {
        proc.stdin?.write("quit\n");
        proc.stdin?.end();
      } catch {
        // ignore
      }
      setTimeout(() => {
        if (!proc.killed) proc.kill("SIGTERM");
        rmSync(binDir, { recursive: true, force: true });
      }, 500).unref();
    },
  };
}

async function waitForHostPage(
  app: ElectronApplication,
  expectedHostId: string,
  timeoutMs = READY_TIMEOUT,
): Promise<Page> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    for (const p of app.windows()) {
      if (!p.url().startsWith(`${BUNDLED_ORIGIN}/`)) continue;
      const binding = await p
        .evaluate(async () => {
          const gs = (window as { gridShell?: { host?: { get?: () => Promise<{ hostId?: string }> } } }).gridShell;
          return (await gs?.host?.get?.()) ?? null;
        })
        .catch(() => null);
      if (binding?.hostId === expectedHostId) return p;
    }
    await new Promise((r) => setTimeout(r, 150));
  }
  throw new Error(`Timed out waiting for bundled host page bound to ${expectedHostId}`);
}

test.describe("SHL-230 Desktop Private Tailnet Transport Integration", () => {
  test("two hosts, concurrent terminals, resource view, host-scoped auth, paste-to-open, isolated outage, and local restart", async () => {
    test.setTimeout(90_000);
    const rig = await startDesktopTailnetRig();
    const profileDir = mkdtempSync(join(tmpdir(), "grid-shl230-profile-"));
    let app: ElectronApplication | null = null;

    try {
      const tLaunch0 = performance.now();
      app = await launchShell(profileDir, {
        args: ["--bundled-ui", "--host-resolver-rules=MAP direct.grid.test 127.0.0.1"],
        env: {
          GRID_CONFIG_DIR: rig.ready.configDir,
          XDG_STATE_HOME: rig.ready.stateDir,
          GRID_DESKTOP_TEST_CA_PATH: rig.ready.caPath,
          GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
        },
      });

      // 1. Host A boots in its isolated persist:grid-host:host_aaaaaaaaaaaa session over private transport.
      const pageA = await waitForHostPage(app, "host_aaaaaaaaaaaa");
      // Enter VM Alpha's live Grid Workspace from Host Overview by clicking Alpha Shell 1 in the sidebar!
      await pageA.getByRole("button", { name: /Alpha Shell 1/ }).first().click({ timeout: READY_TIMEOUT });
      await expect(pageA.getByTestId("grid-v2-shell")).toBeVisible({ timeout: READY_TIMEOUT });
      await expect(pageA.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        "tab_aaaaaaaaaaa1",
        { timeout: READY_TIMEOUT },
      );
      const hostAConnectMs = Number((performance.now() - tLaunch0).toFixed(1));

      // Verify unread/waiting indicator exists on Host A's second Tab (tab_aaaaaaaaaaa2) and active Tab is tab_aaaaaaaaaaa1.
      await expect(pageA.getByTestId("grid-v2-tab-view-tab_aaaaaaaaaaa1")).toBeVisible();
      await expect(pageA.getByTestId("grid-v2-tab-view-tab_aaaaaaaaaaa2")).toBeVisible();
      await expect(pageA.getByRole("button", { name: "1 waiting" })).toBeVisible();

      // Verify transport status IPC exposed for SHL-234 (non-secret: never exposes descriptor token).
      const initialTransportStatus = await pageA.evaluate(async () => {
        const gs = (window as { gridShell?: { transport?: { getStatus?: () => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.transport?.getStatus?.() ?? null;
      });
      expect(initialTransportStatus).not.toBeNull();
      expect(initialTransportStatus?.phase).toBe("ready");
      expect(initialTransportStatus?.canReachHosts).toBe(true);
      expect(initialTransportStatus?.canReceiveLinks).toBe(false);
      expect(JSON.stringify(initialTransportStatus)).not.toContain(rig.ready.descriptor.token);

      // 2. Host A cookie isolation + outbound confinement (cannot fetch Host B directly from Host A's renderer).
      const hostACookieCheck = await pageA.evaluate(async (hostAUrl: string) => {
        const r1 = await fetch(`${hostAUrl}/api/cookie-check`, { credentials: "include" });
        await r1.json();
        const r2 = await fetch(`${hostAUrl}/api/cookie-check`, { credentials: "include" });
        return r2.json();
      }, rig.ready.hostA);
      expect(hostACookieCheck.cookie).toBe("cookie-alpha");
      expect(hostACookieCheck.sni).toBe("vm-a.tail1234.ts.net");
      expect(hostACookieCheck.saw_proxy_auth).toBe(false);

      const crossHostFetchBlocked = await pageA.evaluate(async (hostBUrl: string) => {
        try {
          await fetch(`${hostBUrl}/api/health`);
          return false;
        } catch {
          return true;
        }
      }, rig.ready.hostB);
      expect(crossHostFetchBlocked).toBe(true);

      // 3. Background prefetch of Host B through Host B's isolated session -> 401 before Bearer token.
      const preAuthPrefetch = await pageA.evaluate(async () => {
        const gs = (window as { gridShell?: { hosts?: { prefetch?: (id: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.prefetch?.("host_bbbbbbbbbbbb") ?? null;
      });
      expect(preAuthPrefetch?.ok).toBe(false);
      expect(preAuthPrefetch?.status).toBe(401);

      // 4. Bad-cert tailnet host probe exercises bounded temporary POST /api/tailscale/transport/approve and fails closed!
      const badCertProbe = await pageA.evaluate(async (badUrl: string) => {
        const gs = (window as { gridShell?: { hosts?: { probe?: (u: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.probe?.(badUrl) ?? null;
      }, rig.ready.badCertHost);
      expect(badCertProbe?.ok).toBe(false);
      expect(badCertProbe?.certError).toBe(true);

      // 5. Bound resource view (/present/doc.html) on Host A renders inside Host A's isolated session with preserved origin!
      const tRes0 = performance.now();
      await pageA.getByRole("button", { name: /Alpha Docs/ }).first().click();
      const boundIframe = pageA.getByTestId("grid-v2-bound-resource-tab_aaaaaaaaaaa3");
      await expect(boundIframe).toBeVisible({ timeout: READY_TIMEOUT });
      await expect(boundIframe).toHaveAttribute(
        "src",
        `${rig.ready.hostA}/present/doc.html`,
      );
      const frame = pageA.frameLocator('[data-testid="grid-v2-bound-resource-tab_aaaaaaaaaaa3"]');
      await expect(frame.locator("#bound-resource-marker")).toHaveText(
        "BOUND_RESOURCE_OK:vm-a.tail1234.ts.net",
        { timeout: READY_TIMEOUT },
      );
      const resourceLoadMs = Number((performance.now() - tRes0).toFixed(1));

      // Switch back to tab_aaaaaaaaaaa1 as the active focused Tab on Host A.
      await pageA.getByRole("button", { name: /Alpha Shell 1/ }).first().click();
      await expect(pageA.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        "tab_aaaaaaaaaaa1",
      );

      // 6. Exercise concurrent terminal streams on Host A and measure keystroke RTT over wss:// private transport!
      const terminalAProbe = await pageA.evaluate(async (wsUrl: string) => {
        const tAttach0 = performance.now();
        const ws = new WebSocket(wsUrl);
        await new Promise<void>((res, rej) => {
          ws.onopen = () => res();
          ws.onerror = () => rej(new Error("ws-a open failed"));
        });
        const sendAndWait = (payload: Record<string, unknown>, matchOp: string, matchId: number) =>
          new Promise<Record<string, unknown>>((res, rej) => {
            const timer = setTimeout(() => rej(new Error(`timeout waiting ${matchOp}`)), 5000);
            const onMsg = (ev: MessageEvent) => {
              const doc = JSON.parse(String(ev.data)) as Record<string, unknown>;
              if (doc.op === matchOp && doc.id === matchId) {
                clearTimeout(timer);
                ws.removeEventListener("message", onMsg);
                res(doc);
              }
            };
            ws.addEventListener("message", onMsg);
            ws.send(JSON.stringify(payload));
          });
        await sendAndWait({ op: "subscribe", id: 101, target: "tab_aaaaaaaaaaa1", priority: "high" }, "subscribed", 101);
        await sendAndWait({ op: "subscribe", id: 102, target: "tab_aaaaaaaaaaa2", priority: "high" }, "subscribed", 102);
        const attachMs = performance.now() - tAttach0;

        const tRtt0 = performance.now();
        const echo1 = await sendAndWait(
          { op: "inputText", id: 101, text: "ALPHA_TERM_1_BEFORE_RESTART" },
          "terminalEvent",
          101,
        );
        const rttMs = performance.now() - tRtt0;
        const echo2 = await sendAndWait(
          { op: "inputText", id: 102, text: "ALPHA_TERM_2_CONCURRENT" },
          "terminalEvent",
          102,
        );
        (window as unknown as { __shl230WsA?: WebSocket }).__shl230WsA = ws;
        return {
          attachMs: Number(attachMs.toFixed(1)),
          rttMs: Number(rttMs.toFixed(1)),
          echo1,
          echo2,
        };
      }, `${rig.ready.hostA.replace("https://", "wss://")}/ws/grid/terminals`);
      expect(terminalAProbe.attachMs).toBeGreaterThanOrEqual(0);
      expect(terminalAProbe.rttMs).toBeGreaterThanOrEqual(0);

      // 7. Paste-to-Open ("Open link in Grid"): paste Host B's canonical HTTPS Tab URL from Host A!
      // First verify unregistered link fails closed without switching away from Host A.
      const badOpenRes = await pageA.evaluate(async () => {
        const gs = (window as { gridShell?: { deeplink?: { open?: (u: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.deeplink?.open?.("https://unregistered.tail1234.ts.net/tab_999999999999") ?? null;
      });
      expect(badOpenRes?.ok).toBe(false);
      expect(badOpenRes?.reason).toBe("unregistered_origin");

      // Now paste Host B's registered canonical Tab URL -> switches to Host B & preserves exact canonical URL!
      const goodOpenRes = await pageA.evaluate(async (url: string) => {
        const gs = (window as { gridShell?: { deeplink?: { open?: (u: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.deeplink?.open?.(url) ?? null;
      }, `${rig.ready.hostB}/tab_bbbbbbbbbbbb`);
      expect(goodOpenRes?.ok).toBe(true);
      expect(goodOpenRes?.hostId).toBe("host_bbbbbbbbbbbb");
      expect(goodOpenRes?.route).toBe("/tab_bbbbbbbbbbbb");

      // 8. Host B requires host-scoped Bearer token -> shows auth_required -> sign in -> connects!
      const pageB = await waitForHostPage(app, "host_bbbbbbbbbbbb");
      await expect(pageB.getByTestId("host-recovery-auth-form")).toBeVisible({ timeout: READY_TIMEOUT });
      await pageB.getByTestId("host-recovery-auth-token-input").fill("secret-host-b");
      await pageB.getByTestId("host-recovery-auth-submit").click();
      await expect(pageB.getByTestId("grid-v2-shell")).toBeVisible({ timeout: READY_TIMEOUT });
      await expect(pageB.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        "tab_bbbbbbbbbbbb",
        { timeout: READY_TIMEOUT },
      );
      await expect(pageB.getByTestId("grid-v2-tab-view-tab_bbbbbbbbbbbb")).toHaveAttribute(
        "data-tab-address",
        `${rig.ready.hostB}/tab_bbbbbbbbbbbb`,
      );

      // Verify Host B's cookie isolation + Host B sees its own auth token and NEVER Host A's cookie!
      const hostBCookieCheck = await pageB.evaluate(async (hostBUrl: string) => {
        const r1 = await fetch(`${hostBUrl}/api/cookie-check`, { credentials: "include" });
        await r1.json();
        const r2 = await fetch(`${hostBUrl}/api/cookie-check`, { credentials: "include" });
        return r2.json();
      }, rig.ready.hostB);
      expect(hostBCookieCheck.cookie).toBe("cookie-beta");
      expect(hostBCookieCheck.sni).toBe("vm-b.tail1234.ts.net");
      expect(hostBCookieCheck.saw_auth_header).toBe(true);
      expect(hostBCookieCheck.saw_proxy_auth).toBe(false);

      // Verify Host A NEVER sees Host B's auth token!
      const hostAAuthLeakCheck = await pageA.evaluate(async (hostAUrl: string) => {
        const r = await fetch(`${hostAUrl}/api/cookie-check`, { credentials: "include" });
        return r.json();
      }, rig.ready.hostA);
      expect(hostAAuthLeakCheck.saw_auth_header).toBe(false);
      expect(hostAAuthLeakCheck.cookie).toBe("cookie-alpha");

      // Background prefetch from Host A for Host B now succeeds using Host B's isolated session & token!
      const postAuthPrefetch = await pageA.evaluate(async () => {
        const gs = (window as { gridShell?: { hosts?: { prefetch?: (id: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.prefetch?.("host_bbbbbbbbbbbb") ?? null;
      });
      expect(postAuthPrefetch?.ok).toBe(true);

      // Send live terminal input on Host B as well!
      await pageB.evaluate(async (wsUrl: string) => {
        const ws = new WebSocket(wsUrl);
        await new Promise<void>((res, rej) => {
          ws.onopen = () => res();
          ws.onerror = () => rej(new Error("ws-b open failed"));
        });
        ws.send(JSON.stringify({ op: "subscribe", id: 201, target: "tab_bbbbbbbbbbbb", priority: "high" }));
        await new Promise<void>((res) => {
          ws.onmessage = (ev) => {
            const doc = JSON.parse(String(ev.data)) as { op?: string };
            if (doc.op === "subscribed") res();
          };
        });
        ws.send(JSON.stringify({ op: "inputText", id: 201, text: "BETA_BEFORE_RESTART" }));
        await new Promise<void>((res) => {
          ws.onmessage = (ev) => {
            const doc = JSON.parse(String(ev.data)) as { op?: string };
            if (doc.op === "terminalEvent") res();
          };
        });
        (window as unknown as { __shl230WsB?: WebSocket }).__shl230WsB = ws;
      }, `${rig.ready.hostB.replace("https://", "wss://")}/ws/grid/terminals`);

      // Switch view back to Host A to observe isolated outage on Host B & local service restart.
      await pageB.evaluate(async () => {
        const gs = (window as { gridShell?: { hosts?: { switch?: (id: string) => Promise<unknown> } } }).gridShell;
        await gs?.hosts?.switch?.("host_aaaaaaaaaaaa");
      });

      // 9. ISOLATED OUTAGE on Host B ONLY -> Host B unreachable, ZERO local failure banner, Host A stays 100% live!
      const tOutage0 = performance.now();
      await rig.send("outage_host_b");
      const isolatedPrefetch = await pageA.evaluate(async () => {
        const gs = (window as { gridShell?: { hosts?: { prefetch?: (id: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.prefetch?.("host_bbbbbbbbbbbb") ?? null;
      });
      expect(isolatedPrefetch?.ok).toBe(false);

      const statusDuringOutage = await pageA.evaluate(async () => {
        const gs = (window as { gridShell?: { transport?: { getStatus?: () => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.transport?.getStatus?.() ?? null;
      });
      expect(statusDuringOutage?.phase).toBe("ready");
      expect(statusDuringOutage?.affectedHostCount).toBe(0);
      await expect(pageA.getByTestId("grid-local-transport-banner")).toHaveCount(0);

      // Host A's terminal continues uninterrupted during Host B's isolated outage!
      const hostALiveDuringBOutage = await pageA.evaluate(async () => {
        const ws = (window as unknown as { __shl230WsA?: WebSocket }).__shl230WsA;
        if (!ws || ws.readyState !== WebSocket.OPEN) return false;
        return new Promise<boolean>((res) => {
          const timer = setTimeout(() => res(false), 3000);
          ws.onmessage = (ev) => {
            const doc = JSON.parse(String(ev.data)) as { op?: string };
            if (doc.op === "terminalEvent") {
              clearTimeout(timer);
              res(true);
            }
          };
          ws.send(JSON.stringify({ op: "inputText", id: 101, text: "ALPHA_DURING_BETA_OUTAGE" }));
        });
      });
      expect(hostALiveDuringBOutage).toBe(true);

      await rig.send("restore_host_b");
      const restoredPrefetch = await pageA.evaluate(async () => {
        const gs = (window as { gridShell?: { hosts?: { prefetch?: (id: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.prefetch?.("host_bbbbbbbbbbbb") ?? null;
      });
      expect(restoredPrefetch?.ok).toBe(true);
      const isolatedOutageMs = Number((performance.now() - tOutage0).toFixed(1));

      // 10. LOCAL GRIDD SERVICE RESTART -> ONE single local failure banner, direct HTTPS stays reachable,
      //     tailnet fails closed, rotate port+token -> BOTH hosts reconnect without replaying input or duplicating workers!
      const tRestart0 = performance.now();
      await rig.send("stop_transport");

      // Single local transport failure banner appears ONCE on Host A without unmounting workspace/active Tab!
      await expect(pageA.getByTestId("grid-local-transport-banner")).toHaveCount(1, { timeout: READY_TIMEOUT });
      await expect(pageA.getByTestId("grid-local-transport-banner")).toHaveAttribute(
        "data-affected-hosts",
        "2",
      );
      await expect(pageA.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        "tab_aaaaaaaaaaa1",
      );

      // Direct independent HTTPS host STILL succeeds while local gridd is completely stopped!
      const directProbeWhileDown = await pageA.evaluate(async (directUrl: string) => {
        const gs = (window as { gridShell?: { hosts?: { probe?: (u: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.probe?.(directUrl) ?? null;
      }, rig.ready.directHttpsUrl);
      expect(directProbeWhileDown?.ok).toBe(true);

      // Tailnet probe fails closed with local_transport_unavailable (zero system Tailscale fallback!).
      const tailnetProbeWhileDown = await pageA.evaluate(async (url: string) => {
        const gs = (window as { gridShell?: { hosts?: { probe?: (u: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.probe?.(url) ?? null;
      }, rig.ready.hostA);
      expect(tailnetProbeWhileDown?.ok).toBe(false);
      expect(tailnetProbeWhileDown?.errorCode).toBe("local_transport_unavailable");

      // Typing into the focused terminal while local transport is down must NOT queue or replay on reconnect.
      await pageA.keyboard.type("DO_NOT_REPLAY_WHILE_DOWN");
      await pageA.keyboard.press("Enter");

      // Restart local gridd on rotated ephemeral port + rotated token!
      const startedAck = await rig.send("start_transport");
      const rotatedDesc = startedAck.descriptor as { address: string; token: string };
      expect(rotatedDesc.token).not.toBe(rig.ready.descriptor.token);
      expect(rotatedDesc.address).not.toBe(rig.ready.descriptor.address);

      // Banner clears automatically when local transport recovers; focus, active Tab, and unread/waiting state preserved!
      await expect(pageA.getByTestId("grid-local-transport-banner")).toHaveCount(0, { timeout: READY_TIMEOUT });
      await expect(pageA.getByTestId("grid-v2-shell")).toHaveAttribute(
        "data-focused-tab-id",
        "tab_aaaaaaaaaaa1",
      );
      await expect(pageA.getByTestId("grid-v2-tab-view-tab_aaaaaaaaaaa1")).toBeVisible();
      await expect(pageA.getByTestId("grid-v2-tab-view-tab_aaaaaaaaaaa2")).toBeVisible();
      await expect(pageA.getByRole("button", { name: "1 waiting" })).toBeVisible();

      // Reconnect BOTH Host A and Host B over the rotated private transport and verify fresh traffic!
      const reconnectPrefetchB = await pageA.evaluate(async () => {
        const gs = (window as { gridShell?: { hosts?: { prefetch?: (id: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.prefetch?.("host_bbbbbbbbbbbb") ?? null;
      });
      expect(reconnectPrefetchB?.ok).toBe(true);

      const postRestartTerminalA = await pageA.evaluate(async (wsUrl: string) => {
        const ws = new WebSocket(wsUrl);
        await new Promise<void>((res, rej) => {
          ws.onopen = () => res();
          ws.onerror = () => rej(new Error("ws-a post-restart failed"));
        });
        ws.send(JSON.stringify({ op: "subscribe", id: 101, target: "tab_aaaaaaaaaaa1", priority: "high" }));
        await new Promise<void>((res) => {
          ws.onmessage = (ev) => {
            if ((JSON.parse(String(ev.data)) as { op?: string }).op === "subscribed") res();
          };
        });
        const t0 = performance.now();
        ws.send(JSON.stringify({ op: "inputText", id: 101, text: "ALPHA_AFTER_LOCAL_RESTART" }));
        await new Promise<void>((res) => {
          ws.onmessage = (ev) => {
            if ((JSON.parse(String(ev.data)) as { op?: string }).op === "terminalEvent") res();
          };
        });
        const rttMs = performance.now() - t0;
        ws.close();
        return { ok: true, rttMs: Number(rttMs.toFixed(1)) };
      }, `${rig.ready.hostA.replace("https://", "wss://")}/ws/grid/terminals`);
      expect(postRestartTerminalA.ok).toBe(true);

      const localRestartReconnectMs = Number((performance.now() - tRestart0).toFixed(1));

      // Final Go rig invariants & measurements!
      const stats = await rig.send("stats");
      const statsA = stats.hostA as {
        sni: string;
        sawProxyAuth: boolean;
        totalWorkers: number;
        receivedInputs: string[];
        resourceLoads: number;
      };
      const statsB = stats.hostB as {
        sni: string;
        sawProxyAuth: boolean;
        totalWorkers: number;
        receivedInputs: string[];
        authRejections: number;
      };

      expect(statsA.sni).toBe("vm-a.tail1234.ts.net");
      expect(statsB.sni).toBe("vm-b.tail1234.ts.net");
      expect(statsA.sawProxyAuth).toBe(false);
      expect(statsB.sawProxyAuth).toBe(false);
      expect(statsA.totalWorkers).toBe(2); // tab_aaaaaaaaaaa1 + tab_aaaaaaaaaaa2 — ZERO duplicate workers!
      expect(statsB.totalWorkers).toBe(1); // tab_bbbbbbbbbbbb — ZERO duplicate workers!
      expect(statsA.resourceLoads).toBeGreaterThanOrEqual(1);
      expect(statsB.authRejections).toBeGreaterThanOrEqual(1);
      expect(statsA.receivedInputs).toContain("ALPHA_TERM_1_BEFORE_RESTART");
      expect(statsA.receivedInputs).toContain("ALPHA_TERM_2_CONCURRENT");
      expect(statsA.receivedInputs).toContain("ALPHA_DURING_BETA_OUTAGE");
      expect(statsA.receivedInputs).toContain("ALPHA_AFTER_LOCAL_RESTART");
      expect(statsA.receivedInputs.some((s) => s.includes("DO_NOT_REPLAY_WHILE_DOWN"))).toBe(false);
      expect(statsB.receivedInputs).toContain("BETA_BEFORE_RESTART");
      expect(stats.approvalCalls).toBeGreaterThanOrEqual(1);
      expect(stats.localEnginesStarted).toBe(0);

      console.log(
        "SHL_230_MEASUREMENTS",
        JSON.stringify({
          hostAConnectMs,
          terminalAttachMs: terminalAProbe.attachMs,
          terminalRttBeforeRestartMs: terminalAProbe.rttMs,
          terminalRttAfterRestartMs: postRestartTerminalA.rttMs,
          boundResourceLoadMs: resourceLoadMs,
          isolatedOutageRecoveryMs: isolatedOutageMs,
          localRestartReconnectMs,
          hostAWorkers: statsA.totalWorkers,
          hostBWorkers: statsB.totalWorkers,
          approvalCalls: stats.approvalCalls,
          localEnginesStarted: stats.localEnginesStarted,
          sawProxyAuth: statsA.sawProxyAuth || statsB.sawProxyAuth,
        }),
      );
    } finally {
      if (app) await closeElectronApp(app).catch(() => {});
      rig.close();
      rmSync(profileDir, { recursive: true, force: true });
    }
  });
});
