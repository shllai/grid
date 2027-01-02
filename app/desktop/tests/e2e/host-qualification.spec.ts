/**
 * SHL-235 Packaged Desktop + CLI Shared-Node Qualification Spec:
 *
 * Exercises the REAL packaged Grid Desktop binary (e.g.
 * `app/desktop/release/linux-unpacked/grid-desktop` on Linux or `Grid.app` on
 * macOS, connected over standard CDP with zero loader-hook injection) alongside
 * the REAL compiled `grid` CLI binary, REAL staged Grid Pages `/link` script,
 * and isolated real `serverboot.Run` headless `gridd` OS processes with ZERO
 * system Tailscale invocations.
 *
 * Simulation boundary (explicitly identified):
 *   The embedded tsnet control-plane/WireGuard mesh (`tailnet.Backend`) uses
 *   an in-process local TCP mesh + synthetic test PKI CA for `*.tail1234.ts.net`
 *   because no approved disposable tailnet credentials exist on CI/local rigs.
 *   Everything above `tailnet.Backend` (packaged Electron app, `tailnet.Manager`,
 *   `TransportServer` HTTP CONNECT proxy, descriptor rotation, `WhoIsMiddleware`,
 *   real TLS/SNI, `hosts.yaml` v2 locking, `scripts/link.sh`, compiled `grid`
 *   CLI, and real `gmux` PTY shell processes) runs for real.
 */
import { chromium, expect, test, type Browser, type Page } from "@playwright/test";
import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";

const READY_TIMEOUT = process.env.CI ? 30_000 : 20_000;
const BUNDLED_ORIGIN = "grid-app://ui";
const DESKTOP_DIR = resolve(__dirname, "../..");
const BACKEND_DIR = resolve(__dirname, "../../../backend");
const EVIDENCE_DIR = process.env.GRID_QUALIFY_EVIDENCE_DIR?.trim() || "";

interface RigHandle<TReady> {
  ready: TReady;
  send: (cmd: string) => Promise<Record<string, unknown>>;
  close: () => void;
}

interface PackagedDesktopHandle {
  browser: Browser;
  isPackagedBinary: boolean;
  executablePath: string;
  pages: () => Page[];
  close: () => Promise<void>;
}

function resolvePackagedDesktopLaunch(): {
  executablePath: string;
  extraArgs: string[];
  isPackagedBinary: boolean;
} {
  const explicit = process.env.GRID_DESKTOP_EXECUTABLE?.trim();
  if (explicit) {
    if (!existsSync(explicit)) {
      throw new Error(`GRID_DESKTOP_EXECUTABLE does not exist: ${explicit}`);
    }
    return { executablePath: explicit, extraArgs: [], isPackagedBinary: true };
  }

  const candidates =
    process.platform === "darwin"
      ? [
          join(DESKTOP_DIR, "release", "mac-arm64", "Grid.app", "Contents", "MacOS", "Grid"),
          join(DESKTOP_DIR, "release", "mac", "Grid.app", "Contents", "MacOS", "Grid"),
        ]
      : [
          join(DESKTOP_DIR, "release", "linux-unpacked", "grid-desktop"),
          join(DESKTOP_DIR, "release", "linux-arm64-unpacked", "grid-desktop"),
        ];

  for (const candidate of candidates) {
    if (existsSync(candidate)) {
      return { executablePath: candidate, extraArgs: [], isPackagedBinary: true };
    }
  }

  if (process.env.GRID_DESKTOP_REQUIRE_PACKAGED === "1") {
    throw new Error(
      `GRID_DESKTOP_REQUIRE_PACKAGED=1 but no packaged desktop binary found (checked: ${candidates.join(", ")})`,
    );
  }

  // Fallback for standard `just test-desktop-e2e` runs where `electron-builder`
  // has not been executed beforehand.
  const req = createRequire(join(DESKTOP_DIR, "package.json"));
  const electronExe = req("electron") as string;
  return { executablePath: electronExe, extraArgs: [DESKTOP_DIR], isPackagedBinary: false };
}

async function launchPackagedDesktop(
  profileDir: string,
  opts: { env?: Record<string, string>; args?: string[] } = {},
): Promise<PackagedDesktopHandle> {
  const { executablePath, extraArgs, isPackagedBinary } = resolvePackagedDesktopLaunch();
  const spawnArgs = [
    ...extraArgs,
    "--no-sandbox",
    "--remote-debugging-port=0",
    `--user-data-dir=${profileDir}`,
    "--bundled-ui",
    ...(opts.args ?? []),
  ];

  const env: NodeJS.ProcessEnv = {
    ...process.env,
    GRID_CONFIG_DIR: profileDir,
    XDG_CONFIG_HOME: profileDir,
    GRID_DESKTOP_SKIP_PROTOCOL_REGISTER: "1",
    ...opts.env,
  };

  const proc = spawn(executablePath, spawnArgs, {
    env,
    stdio: ["ignore", "pipe", "pipe"],
  });

  const stderrChunks: string[] = [];
  const wsUrl = await new Promise<string>((resolveUrl, rejectUrl) => {
    const timer = setTimeout(() => {
      rejectUrl(
        new Error(
          `Timed out waiting for DevTools URL from ${executablePath}.\nstderr:\n${stderrChunks.join("")}`,
        ),
      );
    }, READY_TIMEOUT);

    proc.stderr?.on("data", (chunk: Buffer) => {
      const text = chunk.toString("utf8");
      stderrChunks.push(text);
      const m = text.match(/DevTools listening on (ws:\/\/\S+)/);
      if (m) {
        clearTimeout(timer);
        resolveUrl(m[1]);
      }
    });
    proc.on("exit", (code, sig) => {
      clearTimeout(timer);
      rejectUrl(
        new Error(
          `Desktop binary exited early (code=${code}, signal=${sig}).\nstderr:\n${stderrChunks.join("")}`,
        ),
      );
    });
  });

  const browser = await chromium.connectOverCDP(wsUrl);

  return {
    browser,
    isPackagedBinary,
    executablePath,
    pages() {
      return browser.contexts().flatMap((c) => c.pages());
    },
    async close() {
      await browser.close().catch(() => {});
      if (proc.exitCode === null && !proc.killed) {
        proc.kill("SIGTERM");
        await new Promise<void>((res) => {
          const t = setTimeout(() => {
            if (proc.exitCode === null) proc.kill("SIGKILL");
            res();
          }, 3000);
          proc.once("exit", () => {
            clearTimeout(t);
            res();
          });
        });
      }
    },
  };
}

let cachedServerbootBinDir: string | null = null;
let cachedServerbootBin: string | null = null;

function ensureServerbootTestBinary(): string {
  if (cachedServerbootBin && existsSync(cachedServerbootBin)) {
    return cachedServerbootBin;
  }
  const dir = mkdtempSync(join(tmpdir(), "grid-shl235-sb-"));
  const binPath = join(dir, "serverboot.test");
  execFileSync("go", ["test", "-c", "-o", binPath, "./internal/serverboot"], {
    cwd: BACKEND_DIR,
    stdio: "inherit",
  });
  cachedServerbootBinDir = dir;
  cachedServerbootBin = binPath;
  return binPath;
}

test.afterAll(() => {
  if (cachedServerbootBinDir) {
    rmSync(cachedServerbootBinDir, { recursive: true, force: true });
    cachedServerbootBinDir = null;
    cachedServerbootBin = null;
  }
});

async function startServerbootRig<TReady extends { event: string }>(
  testName: string,
): Promise<RigHandle<TReady>> {
  const binPath = ensureServerbootTestBinary();
  const proc: ChildProcess = spawn(
    binPath,
    ["-test.v", "-test.run", `^${testName}$`],
    {
      cwd: join(BACKEND_DIR, "internal", "serverboot"),
      env: { ...process.env, GRID_RUN_QUALIFICATION_RIG: "1" },
      stdio: ["pipe", "pipe", "pipe"],
    },
  );

  const events: Record<string, unknown>[] = [];
  let waiter: ((ev: Record<string, unknown>) => void) | null = null;
  let rejectWaiter: ((err: Error) => void) | null = null;
  const outputChunks: string[] = [];
  proc.stderr?.on("data", (d: Buffer) => outputChunks.push(d.toString("utf8")));
  proc.on("exit", (code, sig) => {
    if (rejectWaiter) {
      const fn = rejectWaiter;
      waiter = null;
      rejectWaiter = null;
      fn(
        new Error(
          `${testName} exited early (code=${code}, signal=${sig}).\noutput:\n${outputChunks.join("")}`,
        ),
      );
    }
  });

  const rl = createInterface({ input: proc.stdout! });
  rl.on("line", (line) => {
    if (!line.startsWith("RIG_EVENT ")) {
      outputChunks.push(line + "\n");
      return;
    }
    const ev = JSON.parse(line.slice("RIG_EVENT ".length)) as Record<string, unknown>;
    if (waiter) {
      const fn = waiter;
      waiter = null;
      rejectWaiter = null;
      fn(ev);
    } else {
      events.push(ev);
    }
  });

  const nextEvent = (timeoutMs = 60_000): Promise<Record<string, unknown>> =>
    new Promise((resolvePromise, rejectPromise) => {
      if (events.length > 0) {
        resolvePromise(events.shift()!);
        return;
      }
      const timer = setTimeout(() => {
        waiter = null;
        rejectWaiter = null;
        rejectPromise(
          new Error(`Timed out waiting for ${testName} RIG_EVENT.\noutput:\n${outputChunks.join("")}`),
        );
      }, timeoutMs);
      waiter = (ev) => {
        clearTimeout(timer);
        resolvePromise(ev);
      };
      rejectWaiter = (err) => {
        clearTimeout(timer);
        rejectPromise(err);
      };
    });

  const ready = (await nextEvent(120_000)) as unknown as TReady;
  if (ready.event !== "ready") {
    throw new Error(`Unexpected initial rig event for ${testName}: ${JSON.stringify(ready)}`);
  }

  return {
    ready,
    async send(cmd: string) {
      proc.stdin!.write(`${cmd}\n`);
      return nextEvent(60_000);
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
      }, 1500).unref();
    },
  };
}

async function waitForBundledPage(
  app: PackagedDesktopHandle,
  predicate: (page: Page) => Promise<boolean>,
  timeoutMs = READY_TIMEOUT,
): Promise<Page> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    for (const p of app.pages()) {
      if (!p.url().startsWith(`${BUNDLED_ORIGIN}/`)) continue;
      const ok = await predicate(p).catch(() => false);
      if (ok) return p;
    }
    await new Promise((r) => setTimeout(r, 150));
  }
  throw new Error(`Timed out waiting for matching bundled page (${app.pages().map((p) => p.url()).join(", ")})`);
}

async function saveEvidence(page: Page, filename: string): Promise<void> {
  if (!EVIDENCE_DIR) return;
  mkdirSync(EVIDENCE_DIR, { recursive: true });
  await page.screenshot({ path: join(EVIDENCE_DIR, filename) }).catch(() => {});
}

interface CombinedRigReady {
  event: string;
  configDir: string;
  stateDir: string;
  homeDir: string;
  caPath: string;
  gridBin: string;
  trapDir: string;
  localAddr: string;
  localPort: string;
  localFqdn: string;
  localHostId: string;
  descriptor: { address: string; token: string };
  vmA: { url: string; fqdn: string; hostId: string; tabId: string; pidBefore: number };
  vmB: { url: string; fqdn: string; hostId: string; tabId: string; pidBefore: number };
  directHttpsUrl: string;
  indepHostId: string;
  badCertHost: string;
  pagesUrl: string;
}

interface LoopbackRigReady {
  event: string;
  loopbackUrl: string;
  hostId: string;
  canonicalUrl: string;
  tabId: string;
  pidBefore: number;
  configDir: string;
  stateDir: string;
}

test.describe("SHL-235 Packaged Desktop + CLI Host Qualification", () => {
  test("shared node onboarding paths, settings & cache loss, concurrent hosts, Tab links, peer outage, local gridd restart, and independent HTTPS", async () => {
    test.setTimeout(180_000);
    const rig = await startServerbootRig<CombinedRigReady>("TestQualificationPackagedDesktopRig");
    const profileDir = mkdtempSync(join(tmpdir(), "grid-shl235-desktop-profile-"));
    let app: PackagedDesktopHandle | null = null;

    const runCli = (args: string[]): string =>
      execFileSync(rig.ready.gridBin, args, {
        encoding: "utf8",
        env: {
          HOME: rig.ready.homeDir,
          XDG_CONFIG_HOME: join(rig.ready.homeDir, ".config"),
          XDG_STATE_HOME: rig.ready.stateDir,
          GRID_CONFIG_DIR: rig.ready.configDir,
          GRID_HOST: "127.0.0.1",
          GRID_PORT: rig.ready.localPort,
          SSL_CERT_FILE: rig.ready.caPath,
          PATH: `${rig.ready.trapDir}:/usr/bin:/bin`,
        },
        timeout: 20_000,
      });

    try {
      // Seed prefs.json with local loopback host pointing at local-client gridd (empty hosts.yaml).
      const localOrigin = `http://${rig.ready.localAddr}`;
      writeFileSync(
        join(profileDir, "prefs.json"),
        JSON.stringify(
          {
            version: 1,
            strip: { effect: "glow", motion: "slide", glint: true },
            view: { zoomLevel: 0 },
            ui: { bundledUi: true },
            viewer: {},
            hosts: {
              activeKey: `local:${localOrigin}`,
              order: [`local:${localOrigin}`],
              lastPaths: {},
              localHosts: [
                {
                  url: localOrigin,
                  name: "Local Client",
                  canonicalUrl: `https://${rig.ready.localFqdn}`,
                },
              ],
              migratedFromHostsJson: true,
            },
          },
          null,
          2,
        ) + "\n",
        "utf8",
      );

      app = await launchPackagedDesktop(profileDir, {
        env: {
          GRID_CONFIG_DIR: rig.ready.configDir,
          XDG_STATE_HOME: rig.ready.stateDir,
          GRID_DESKTOP_TEST_CA_PATH: rig.ready.caPath,
          GRID_HOST: "127.0.0.1",
          GRID_PORT: rig.ready.localPort,
        },
      });

      const localPage = await waitForBundledPage(app, async (p) => {
        const hasShell = await p.evaluate(() => Boolean((window as { gridShell?: unknown }).gridShell));
        return hasShell;
      });

      // 1. Onboarding Path A (FRESH target VM-A via staged Pages /link):
      //    Packaged desktop detects the mutual registration live via fs.watch on hosts.yaml!
      const linkFresh = await rig.send("link_vm_a_fresh");
      expect(linkFresh.ok).toBe(true);

      await expect
        .poll(
          async () =>
            localPage.evaluate(async (wantId: string) => {
              const gs = (window as {
                gridShell?: { hosts?: { list?: () => Promise<{ hosts: Array<{ id: string; url: string }> }> } };
              }).gridShell;
              const res = await gs?.hosts?.list?.();
              return res?.hosts.some((h) => h.id === wantId) ?? false;
            }, rig.ready.vmA.hostId),
          { timeout: READY_TIMEOUT },
        )
        .toBe(true);

      // Repeat exact same command on already-installed VM-A -> zero duplicates!
      const linkRepeat = await rig.send("link_vm_a_repeat");
      expect(linkRepeat.ok).toBe(true);

      // CLI shares the exact same hosts.yaml + local gridd node; set default_host to VM-A.
      runCli(["hosts", "default", rig.ready.vmA.hostId, "--json"]);
      const cliList = JSON.parse(runCli(["hosts", "list", "--json"])) as {
        ok: boolean;
        result: { defaultHost: string; hosts: Array<{ hostId: string; url: string }> };
      };
      expect(cliList.ok).toBe(true);
      expect(cliList.result.defaultHost).toBe(rig.ready.vmA.hostId);
      expect(cliList.result.hosts).toHaveLength(1);

      // 2. Onboarding Path B (Add existing host by bare known URL in Packaged Desktop Settings -> Hosts):
      await localPage.getByRole("button", { name: "Open settings" }).click({ timeout: READY_TIMEOUT });
      const settings = localPage.getByTestId("grid-v2-client-pane");
      await expect(settings).toBeVisible({ timeout: READY_TIMEOUT });
      await settings.getByRole("tab", { name: "Hosts" }).click();

      await settings.getByRole("button", { name: "Add existing host" }).click();
      await settings.getByLabel("Host address").fill(rig.ready.vmB.fqdn);
      await settings.getByRole("button", { name: /^Save/ }).click();

      await expect(settings.getByTestId("other-host-row-VM Beta")).toBeVisible({ timeout: READY_TIMEOUT });
      await saveEvidence(localPage, "01-settings-hosts-linked.png");

      // Repeat add of existing host must NOT duplicate.
      await settings.getByRole("button", { name: "Add existing host" }).click();
      await settings.getByLabel("Host address").fill(rig.ready.vmB.url);
      await settings.getByRole("button", { name: /^Save/ }).click();
      await expect(settings.getByTestId("add-host-repeat-notice")).toBeVisible({ timeout: READY_TIMEOUT });

      // Close client-local Settings tab.
      await settings.getByTestId("grid-v2-client-toolbar-close-client:settings").click();

      // 3. Settings change from second computer + Cache loss on client -> BOTH Desktop and CLI agree!
      const upd = await rig.send("update_vm_a_settings");
      expect(upd.ok).toBe(true);
      const cleared = await rig.send("clear_client_cache");
      expect(cleared.ok).toBe(true);

      const desktopCheck = await localPage.evaluate(async () => {
        const gs = (window as {
          gridShell?: { hosts?: { check?: () => Promise<{ ok: boolean; results?: Array<{ hostId?: string; name?: string; instanceColor?: string }> }> } };
        }).gridShell;
        return gs?.hosts?.check?.() ?? null;
      });
      expect(desktopCheck?.ok).toBe(true);
      const desktopVmA = desktopCheck?.results?.find((r) => r.hostId === rig.ready.vmA.hostId);
      expect(desktopVmA?.name).toBe("Alpha Qualified");
      expect(desktopVmA?.instanceColor).toBe("teal-3");

      const cliCheck = JSON.parse(runCli(["hosts", "check", "--json"])) as {
        ok: boolean;
        result: { results: Array<{ hostId: string; name: string; instanceColor: string }> };
      };
      const cliVmA = cliCheck.result.results.find((r) => r.hostId === rig.ready.vmA.hostId);
      expect(cliVmA?.name).toBe("Alpha Qualified");
      expect(cliVmA?.instanceColor).toBe("teal-3");

      // 4. TLS fail-closed on untrusted bad-cert tailnet host.
      const badCertProbe = await localPage.evaluate(async (badUrl: string) => {
        const gs = (window as { gridShell?: { hosts?: { probe?: (u: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.probe?.(badUrl) ?? null;
      }, rig.ready.badCertHost);
      expect(badCertProbe?.ok).toBe(false);
      expect(badCertProbe?.certError).toBe(true);

      // 5. Switch to VM-A over private transport -> verify live Grid Workspace + real remote Tab!
      await localPage.evaluate(async (hostId: string) => {
        const gs = (window as { gridShell?: { hosts?: { switch?: (id: string) => Promise<unknown> } } }).gridShell;
        await gs?.hosts?.switch?.(hostId);
      }, rig.ready.vmA.hostId);

      const pageA = await waitForBundledPage(app, async (p) => {
        const binding = await p.evaluate(async () => {
          const gs = (window as { gridShell?: { host?: { get?: () => Promise<{ hostId?: string }> } } }).gridShell;
          return gs?.host?.get?.() ?? null;
        });
        return binding?.hostId === rig.ready.vmA.hostId;
      });
      await pageA.getByRole("button", { name: /VM-A Shell/ }).first().click({ timeout: READY_TIMEOUT });
      await expect(pageA.getByTestId("grid-v2-shell")).toBeVisible({ timeout: READY_TIMEOUT });
      await saveEvidence(pageA, "02-remote-workspace-connected.png");

      // 6. Canonical Tab Link paste-to-open: unregistered fails closed, registered VM-B link opens VM-B!
      const badLinkRes = await pageA.evaluate(async () => {
        const gs = (window as { gridShell?: { deeplink?: { open?: (u: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.deeplink?.open?.("https://unregistered.tail1234.ts.net/tab_999999999999") ?? null;
      });
      expect(badLinkRes?.ok).toBe(false);
      expect(badLinkRes?.reason).toBe("unregistered_origin");

      const vmBCanonicalTab = `${rig.ready.vmB.url}/${rig.ready.vmB.tabId}`;
      const goodLinkRes = await pageA.evaluate(async (u: string) => {
        const gs = (window as { gridShell?: { deeplink?: { open?: (url: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.deeplink?.open?.(u) ?? null;
      }, vmBCanonicalTab);
      expect(goodLinkRes?.ok).toBe(true);
      expect(goodLinkRes?.hostId).toBe(rig.ready.vmB.hostId);
      expect(goodLinkRes?.route).toBe(`/${rig.ready.vmB.tabId}`);

      const pageB = await waitForBundledPage(app, async (p) => {
        const binding = await p.evaluate(async () => {
          const gs = (window as { gridShell?: { host?: { get?: () => Promise<{ hostId?: string }> } } }).gridShell;
          return gs?.host?.get?.() ?? null;
        });
        return binding?.hostId === rig.ready.vmB.hostId;
      });
      await expect(pageB.getByTestId("grid-v2-shell")).toBeVisible({ timeout: READY_TIMEOUT });
      await expect(pageB.getByTestId(`grid-v2-tab-view-${rig.ready.vmB.tabId}`)).toHaveAttribute(
        "data-tab-address",
        vmBCanonicalTab,
      );

      // Switch back to VM-A to observe isolated VM-B outage and local gridd restart.
      await pageB.evaluate(async (hostId: string) => {
        const gs = (window as { gridShell?: { hosts?: { switch?: (id: string) => Promise<unknown> } } }).gridShell;
        await gs?.hosts?.switch?.(hostId);
      }, rig.ready.vmA.hostId);

      // 7. Isolated single-peer outage on VM-B: ZERO local transport banner, VM-A stays live!
      await rig.send("outage_vm_b");
      const prefetchBDown = await pageA.evaluate(async (id: string) => {
        const gs = (window as { gridShell?: { hosts?: { prefetch?: (h: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.prefetch?.(id) ?? null;
      }, rig.ready.vmB.hostId);
      expect(prefetchBDown?.ok).toBe(false);
      await expect(pageA.getByTestId("grid-local-transport-banner")).toHaveCount(0);

      // VM-A workspace fetch still works while VM-B is down.
      const cliVmAWhileBDown = JSON.parse(runCli(["grid", "workspace", "show", "--json"])) as {
        ok: boolean;
        result: { workspace: { host_id: string } };
      };
      expect(cliVmAWhileBDown.ok).toBe(true);
      expect(cliVmAWhileBDown.result.workspace.host_id).toBe(rig.ready.vmA.hostId);

      await rig.send("restore_vm_b");
      const prefetchBUp = await pageA.evaluate(async (id: string) => {
        const gs = (window as { gridShell?: { hosts?: { prefetch?: (h: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.prefetch?.(id) ?? null;
      }, rig.ready.vmB.hostId);
      expect(prefetchBUp?.ok).toBe(true);

      // 8. Local gridd stop -> ONE local banner, independent HTTPS works, offline CLI edit works,
      //    tailnet fails closed -> local gridd restart -> BOTH hosts reconnect with IDENTICAL remote shell PIDs!
      await rig.send("stop_local_gridd");
      await expect(pageA.getByTestId("grid-local-transport-banner")).toHaveCount(1, { timeout: READY_TIMEOUT });
      await expect(pageA.getByTestId("grid-local-transport-banner")).toHaveAttribute("data-affected-hosts", "2");
      await saveEvidence(pageA, "03-local-gridd-outage-banner.png");

      // Direct independent HTTPS host STILL probes OK with local gridd completely stopped!
      const directWhileDown = await pageA.evaluate(async (directUrl: string) => {
        const gs = (window as { gridShell?: { hosts?: { probe?: (u: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.probe?.(directUrl) ?? null;
      }, rig.ready.directHttpsUrl);
      expect(directWhileDown?.ok).toBe(true);

      // Tailnet probe fails closed with local_transport_unavailable (no system Tailscale fallback).
      const tailnetWhileDown = await pageA.evaluate(async (u: string) => {
        const gs = (window as { gridShell?: { hosts?: { probe?: (url: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.probe?.(u) ?? null;
      }, rig.ready.vmA.url);
      expect(tailnetWhileDown?.ok).toBe(false);
      expect(tailnetWhileDown?.errorCode).toBe("local_transport_unavailable");

      // Offline CLI edit succeeds while local gridd is completely stopped.
      runCli(["hosts", "add", "https://offline-desktop.tail1234.ts.net", "--no-probe", "--json"]);
      runCli(["hosts", "remove", "https://offline-desktop.tail1234.ts.net", "--json"]);

      // Restart local gridd -> rotated descriptor, banner clears, BOTH hosts reconnect!
      const restarted = await rig.send("start_local_gridd");
      expect(restarted.ok).toBe(true);
      const rotatedDesc = restarted.descriptor as { address: string; token: string };
      expect(rotatedDesc.token).not.toBe(rig.ready.descriptor.token);
      expect(rotatedDesc.address).not.toBe(rig.ready.descriptor.address);

      await expect(pageA.getByTestId("grid-local-transport-banner")).toHaveCount(0, { timeout: READY_TIMEOUT });
      const prefetchBAfter = await pageA.evaluate(async (id: string) => {
        const gs = (window as { gridShell?: { hosts?: { prefetch?: (h: string) => Promise<Record<string, unknown>> } } }).gridShell;
        return gs?.hosts?.prefetch?.(id) ?? null;
      }, rig.ready.vmB.hostId);
      expect(prefetchBAfter?.ok).toBe(true);
      await saveEvidence(pageA, "04-post-restart-reconnected.png");

      // Final invariants: identical remote shell PIDs, single local enrollment, zero local engines,
      // zero duplicates, known-URL add left VM-B untouched, zero system Tailscale invocations!
      const stats = await rig.send("probe_pids");
      expect(stats.pidA).toBe(rig.ready.vmA.pidBefore);
      expect(stats.pidB).toBe(rig.ready.vmB.pidBefore);
      expect(stats.localEnrollments).toBe(1);
      expect(stats.localGmuxSockets).toBe(0);
      expect(stats.clientHostCount).toBe(2);
      expect(stats.clientDefaultHost).toBe(rig.ready.vmA.hostId);
      expect(stats.vmBHostCount).toBe(0);
      expect(stats.systemTailscaleInvoked).toBe(false);

      console.log(
        "SHL_235_DESKTOP_QUALIFICATION",
        JSON.stringify({
          packagedBinary: app.isPackagedBinary,
          executablePath: app.executablePath,
          vmAHostId: rig.ready.vmA.hostId,
          vmBHostId: rig.ready.vmB.hostId,
          pidABefore: rig.ready.vmA.pidBefore,
          pidAAfter: stats.pidA,
          pidBBefore: rig.ready.vmB.pidBefore,
          pidBAfter: stats.pidB,
          localEnrollments: stats.localEnrollments,
          localGmuxSockets: stats.localGmuxSockets,
          systemTailscaleInvoked: stats.systemTailscaleInvoked,
        }),
      );
    } finally {
      if (app) await app.close().catch(() => {});
      rig.close();
      rmSync(profileDir, { recursive: true, force: true });
    }
  });

  test("keeps a loopback terminal open across Tailscale enable and disable with one sidebar entry and live Copy Link state", async () => {
    test.setTimeout(120_000);
    const rig = await startServerbootRig<LoopbackRigReady>("TestQualificationLoopbackTailscaleRig");
    const profileDir = mkdtempSync(join(tmpdir(), "grid-shl235-loopback-profile-"));
    let app: PackagedDesktopHandle | null = null;

    try {
      const localOrigin = rig.ready.loopbackUrl;
      writeFileSync(
        join(profileDir, "prefs.json"),
        JSON.stringify(
          {
            version: 1,
            strip: { effect: "glow", motion: "slide", glint: true },
            view: { zoomLevel: 0 },
            ui: { bundledUi: true },
            viewer: {},
            hosts: {
              activeKey: `local:${localOrigin}`,
              order: [`local:${localOrigin}`],
              lastPaths: {},
              localHosts: [{ url: localOrigin, name: "Loopback Local" }],
              migratedFromHostsJson: true,
            },
          },
          null,
          2,
        ) + "\n",
        "utf8",
      );

      app = await launchPackagedDesktop(profileDir, {
        env: {
          GRID_CONFIG_DIR: rig.ready.configDir,
          XDG_STATE_HOME: rig.ready.stateDir,
        },
      });

      const page = await waitForBundledPage(app, async (p) => {
        const hasShell = await p.evaluate(() => Boolean((window as { gridShell?: unknown }).gridShell));
        return hasShell;
      });

      // Enter Loopback Shell tab in the live Grid Workspace.
      await page.getByRole("button", { name: /Loopback Shell/ }).first().click({ timeout: READY_TIMEOUT });
      await expect(page.getByTestId("grid-v2-shell")).toBeVisible({ timeout: READY_TIMEOUT });

      // Attach a direct loopback terminal WebSocket watcher to prove ZERO disconnects across Tailscale changes!
      const wsReady = await page.evaluate(
        async ({ wsUrl, tabId }: { wsUrl: string; tabId: string }) => {
          const ws = new WebSocket(wsUrl);
          const state = { closes: 0, errors: 0 };
          ws.onclose = () => {
            state.closes += 1;
          };
          ws.onerror = () => {
            state.errors += 1;
          };
          await new Promise<void>((res, rej) => {
            const t = setTimeout(() => rej(new Error("loopback ws open timeout")), 10_000);
            ws.onopen = () => {
              clearTimeout(t);
              res();
            };
            ws.onerror = () => {
              clearTimeout(t);
              rej(new Error("loopback ws open error"));
            };
          });
          ws.send(JSON.stringify({ op: "subscribe", id: 1, target: tabId, priority: "high", takeOwnership: true }));
          await new Promise<void>((res, rej) => {
            const t = setTimeout(() => rej(new Error("loopback ws subscribe timeout")), 10_000);
            const onMsg = (ev: MessageEvent) => {
              if (typeof ev.data !== "string") return;
              const doc = JSON.parse(ev.data) as { op?: string };
              if (doc.op === "subscribed") {
                clearTimeout(t);
                ws.removeEventListener("message", onMsg);
                res();
              }
            };
            ws.addEventListener("message", onMsg);
          });
          (window as unknown as { __qualLoopbackWs?: { ws: WebSocket; state: { closes: number; errors: number } } }).__qualLoopbackWs = {
            ws,
            state,
          };
          return { open: ws.readyState === WebSocket.OPEN };
        },
        { wsUrl: `${localOrigin.replace("http://", "ws://")}/ws/grid/terminals`, tabId: rig.ready.tabId },
      );
      expect(wsReady.open).toBe(true);

      const sendLoopbackInputAndVerify = async (marker: string) => {
        await page.evaluate((m: string) => {
          const holder = (window as unknown as {
            __qualLoopbackWs?: { ws: WebSocket; state: { closes: number; errors: number } };
          }).__qualLoopbackWs;
          if (!holder || holder.ws.readyState !== WebSocket.OPEN) {
            throw new Error("loopback websocket not open");
          }
          holder.ws.send(JSON.stringify({ op: "inputText", id: 1, text: `echo ${m}=$$` }));
          holder.ws.send(JSON.stringify({ op: "inputKey", id: 1, key: "Enter", modifiers: 0, kind: "press" }));
        }, marker);

        const want = `${marker}=${rig.ready.pidBefore}`;
        await expect
          .poll(
            async () => {
              const resp = await fetch(`${localOrigin}/api/grid/terminals/capture`, {
                method: "POST",
                headers: { "Content-Type": "application/json", "X-Grid-Api-Version": "2" },
                body: JSON.stringify({ tab_id: rig.ready.tabId, lines: 80 }),
              });
              if (!resp.ok) return false;
              const doc = (await resp.json()) as { content?: string };
              return (doc.content ?? "").includes(want);
            },
            { timeout: READY_TIMEOUT },
          )
          .toBe(true);
      };

      const getHostCount = async () =>
        page.evaluate(async () => {
          const gs = (window as { gridShell?: { hosts?: { list?: () => Promise<{ hosts: unknown[] }> } } }).gridShell;
          const res = await gs?.hosts?.list?.();
          return res?.hosts.length ?? 0;
        });

      const copyLinkBtn = page.getByRole("button", { name: "Copy Link" }).first();

      // 1. Tailscale OFF: strictly ONE host entry, Copy Link disabled, continuous local input works!
      expect(await getHostCount()).toBe(1);
      await expect(copyLinkBtn).toBeDisabled({ timeout: READY_TIMEOUT });
      await sendLoopbackInputAndVerify("LOOPBACK_BEFORE_TS");

      // 2. Enable Tailscale -> Copy Link enables automatically with canonical HTTPS URL,
      //    loopback WebSocket stays open (0 closes), continuous local input works with SAME shell PID, strictly ONE host entry!
      const onAck = await rig.send("tailscale_on");
      expect(onAck.ok).toBe(true);

      await expect(copyLinkBtn).toBeEnabled({ timeout: READY_TIMEOUT });
      await expect(copyLinkBtn).toHaveAttribute(
        "title",
        `Copy Link (${rig.ready.canonicalUrl}/${rig.ready.tabId})`,
        { timeout: READY_TIMEOUT },
      );
      expect(await getHostCount()).toBe(1);
      await sendLoopbackInputAndVerify("LOOPBACK_TS_ON");
      await saveEvidence(page, "05-loopback-tailscale-enabled-copylink.png");

      const wsAfterOn = await page.evaluate(() => {
        const holder = (window as unknown as {
          __qualLoopbackWs?: { ws: WebSocket; state: { closes: number; errors: number } };
        }).__qualLoopbackWs;
        return {
          open: holder?.ws.readyState === WebSocket.OPEN,
          closes: holder?.state.closes ?? -1,
        };
      });
      expect(wsAfterOn).toEqual({ open: true, closes: 0 });

      const pidAfterOn = await rig.send("probe_pid");
      expect(pidAfterOn.pid).toBe(rig.ready.pidBefore);

      // 3. Disable Tailscale -> Copy Link disables again automatically,
      //    loopback WebSocket STILL stays open (0 closes), continuous local input works with SAME shell PID, strictly ONE host entry!
      const offAck = await rig.send("tailscale_off");
      expect(offAck.ok).toBe(true);

      await expect(copyLinkBtn).toBeDisabled({ timeout: READY_TIMEOUT });
      expect(await getHostCount()).toBe(1);
      await sendLoopbackInputAndVerify("LOOPBACK_TS_OFF");
      await saveEvidence(page, "06-loopback-tailscale-disabled.png");

      const wsAfterOff = await page.evaluate(() => {
        const holder = (window as unknown as {
          __qualLoopbackWs?: { ws: WebSocket; state: { closes: number; errors: number } };
        }).__qualLoopbackWs;
        return {
          open: holder?.ws.readyState === WebSocket.OPEN,
          closes: holder?.state.closes ?? -1,
        };
      });
      expect(wsAfterOff).toEqual({ open: true, closes: 0 });

      const pidAfterOff = await rig.send("probe_pid");
      expect(pidAfterOff.pid).toBe(rig.ready.pidBefore);
      expect(pidAfterOff.systemTailscaleInvoked).toBe(false);
    } finally {
      if (app) await app.close().catch(() => {});
      rig.close();
      rmSync(profileDir, { recursive: true, force: true });
    }
  });
});
